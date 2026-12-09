// Copyright The Pit Project Owners. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Please see https://officer.openpit.dev and the OWNERS file for details.

// Package accountmode defines the account mode of one realm: whether
// control-plane clients see and choose accounts (multi-account mode) or
// every client request acts on one default account (single-account mode), so
// a client may omit the account from request bodies, query parameters and MCP
// inputs; a REST route that carries the account in its path still takes the
// default account's code there.
//
// Load reads the stored mode through the realm's node and builds its strategy
// with NewStrategy over backend.EveryAccount. A composition with its own inner
// scope, for example one that narrows the realm per caller, builds the
// strategy with NewStrategy from the realm's effective features. Officer
// serves one realm and calls Load once at process start. Apply stores a change
// that takes effect when the composition next loads the realm (in Officer, at
// the next start). Until the first-run setup is complete, ApplyDuringSetup
// puts a stored change into effect at once.
package accountmode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/internal/store/relational/modesetting"
)

// The realm setting that holds the account mode, and the modes.
const (
	// SettingKeyMode holds the chosen mode: ModeMulti, or ModeSingle followed
	// by ":" and the code of the default account it acts on ("single:desk").
	// One value keeps the mode and its account in one write, so no reader and
	// no other writer ever sees one without the other. It is absent until a
	// mode is chosen, which behaves as ModeMulti.
	SettingKeyMode = modesetting.Key

	// ModeSingle fixes every client request to the default account.
	ModeSingle = modesetting.Single
	// ModeMulti lets clients see and choose every account and group.
	ModeMulti = modesetting.Multi
)

// singlePrefix opens a stored ModeSingle choice; the default account's code
// follows it.
const singlePrefix = modesetting.Prefix

// defaultAccount is the code of the account Apply creates when single-account
// mode is chosen while no account exists.
const defaultAccount domain.AccountID = "default"

// Load reads the stored account mode through the realm's node n. Each call
// returns an independent Scope for that realm, which the composition installs
// when it builds the realm's service. Load builds the strategy with
// NewStrategy over backend.EveryAccount. A composition with its own inner
// scope builds its strategy with NewStrategy from the realm's effective
// features. Officer calls Load at process start for its one realm. The scope
// answers as backend.EveryAccount when no mode is chosen or the mode is
// ModeMulti, and as the single-account scope of the stored default account
// when it is ModeSingle. An unknown stored mode or single-account mode
// without a valid account code fails the load and, in Officer, the start.
//
// In single-account mode a default account that no longer exists (a backup
// restore or a database edit removed it) is recreated through the node,
// audited as a system action. Nothing else is ever created implicitly.
// The node must implement node.AccountModeHost to protect both defaults.
func Load(ctx context.Context, n node.Node) (*Scope, error) {
	host, ok := n.(node.AccountModeHost)
	if !ok {
		return nil, fmt.Errorf("accountmode: node must implement node.AccountModeHost")
	}
	_, features, err := readStored(ctx, n)
	if err != nil {
		return nil, err
	}
	if !features.Accounts() {
		if err := ensureDefaultAccount(ctx, n, features.Account); err != nil {
			return nil, err
		}
	}
	strategy, err := NewStrategy(features, backend.EveryAccount{})
	if err != nil {
		return nil, fmt.Errorf("accountmode: build strategy: %w", err)
	}
	scope := &Scope{}
	scope.set(strategy)
	if err := host.SetAccountModeGuard(node.AccountModeGuard{
		Key:             SettingKeyMode,
		Default:         modesetting.Default,
		Current:         func() domain.AccountID { return scope.Features().Account },
		ArchivedDefault: modesetting.ArchivedDefault,
	}); err != nil {
		return nil, err
	}
	return scope, nil
}

// ensureDefaultAccount recreates account, the stored default account of
// single-account mode, when it no longer exists.
func ensureDefaultAccount(
	ctx context.Context, n node.Node, account domain.AccountID,
) error {
	row, _, err := n.GetAccountState(ctx, account)
	if err == nil && row.Archived {
		return modesetting.ArchivedDefault(account)
	}
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf(
				"accountmode: read default account %q: %w", account, err,
			)
		}
		// fallback(approved): the stored default account is recreated, as a
		// system action the node audits, so single-account mode keeps the
		// account it acts on.
		if _, err := n.CreateAccount(
			ctx, node.NewMutationKey(), domain.Account{Code: account}, auth.SystemCaller(), domain.MissingAssetReject,
		); err != nil {
			return fmt.Errorf(
				"accountmode: recreate default account %q: %w", account, err,
			)
		}
	}
	return nil
}

// NewStrategy returns an account scope that enforces features over inner.
// When features.Accounts() is true (multi-account mode), it returns inner
// itself. In single-account mode, the mode's rule runs first and then inner,
// while the system caller goes straight to inner. Lists intersect the account
// sets allowed by the mode and by inner.
//
// Inner must be a usable non-nil strategy. The constructor checks only for
// a nil interface, so a typed nil is the caller's responsibility.
//
// A composition whose scope narrows a realm per caller passes it as inner.
// Officer's Load passes backend.EveryAccount{}.
func NewStrategy(
	features backend.AccountFeatures, inner backend.AccountScope,
) (backend.AccountScope, error) {
	if inner == nil {
		return nil, errors.New("accountmode: nil inner account scope")
	}
	return scopeOf(features, inner), nil
}

// scopeOf is the account scope that enforces features over a usable inner.
func scopeOf(features backend.AccountFeatures, inner backend.AccountScope) backend.AccountScope {
	if features.Accounts() {
		return inner
	}
	return singleAccount{account: features.Account, inner: inner}
}

// Scope is the account scope of one loaded realm. It answers as the scope of
// the mode it holds. Load builds it, and only ApplyDuringSetup switches it,
// so it holds one mode for the life of that load once setup is complete.
type Scope struct {
	current atomic.Pointer[heldScope]
}

// heldScope boxes the scope Scope holds: the scopes of the two modes are
// different types, which one atomic.Pointer stores only behind a box.
type heldScope struct {
	backend.AccountScope
}

var _ backend.AccountScope = (*Scope)(nil)

func (s *Scope) held() backend.AccountScope {
	return s.current.Load().AccountScope
}

func (s *Scope) set(scope backend.AccountScope) {
	s.current.Store(&heldScope{AccountScope: scope})
}

// Features answers as the held scope.
func (s *Scope) Features() backend.AccountFeatures {
	return s.held().Features()
}

// Account answers as the held scope.
func (s *Scope) Account(
	caller domain.Caller, requested domain.AccountID,
) (domain.AccountID, error) {
	return s.held().Account(caller, requested)
}

// MissingAccount answers as the held scope.
func (s *Scope) MissingAccount(
	caller domain.Caller, requested domain.MissingAccountPolicy,
) (domain.MissingAccountPolicy, error) {
	return s.held().MissingAccount(caller, requested)
}

// List answers as the held scope.
func (s *Scope) List(
	caller domain.Caller, requested domain.AccountID,
) (domain.AccountRestriction, error) {
	return s.held().List(caller, requested)
}

// Visible answers as the held scope.
func (s *Scope) Visible(caller domain.Caller, owner domain.AccountID) error {
	return s.held().Visible(caller, owner)
}

// Group answers as the held scope.
func (s *Scope) Group(caller domain.Caller, requested string) error {
	return s.held().Group(caller, requested)
}

// ManageAccounts answers as the held scope.
func (s *Scope) ManageAccounts(caller domain.Caller) error {
	return s.held().ManageAccounts(caller)
}

// settings reads one realm's settings, through its node or through the realm
// composition's control plane.
type settings interface {
	Setting(ctx context.Context, key string) (string, bool, error)
}

// Chosen reports whether the realm has a valid stored account mode, without
// creating the default account a single-account mode may need. A choice no
// load accepts returns an error.
func Chosen(ctx context.Context, s settings) (bool, error) {
	state, _, err := readStored(ctx, s)
	return state.Mode != nil, err
}

// readStored reads the stored mode choice into a State's Mode and, under
// ModeSingle, Account, and returns it with the account features a realm loaded
// with that choice enforces: every account when no mode is chosen or the mode
// is ModeMulti, the stored default account when it is ModeSingle. A choice no
// load accepts returns an error naming its setting.
func readStored(
	ctx context.Context, s settings,
) (State, backend.AccountFeatures, error) {
	value, chosen, err := s.Setting(ctx, SettingKeyMode)
	if err != nil {
		return State{}, backend.AccountFeatures{}, fmt.Errorf(
			"accountmode: read setting %s: %w", SettingKeyMode, err,
		)
	}
	if !chosen {
		return State{}, backend.AccountFeatures{}, nil
	}
	account, err := modesetting.Default(value)
	if err != nil {
		return State{}, backend.AccountFeatures{}, err
	}
	mode := ModeMulti
	if account != "" {
		mode = ModeSingle
	}
	return State{Mode: &mode, Account: account.String()}, backend.AccountFeatures{Account: account}, nil
}

// singleAccount applies single-account mode before the inner scope. A client
// acts on the default account, and lists intersect the mode's account set with
// the inner scope's restriction. Resources owned by another account appear
// absent. The mode refuses named groups and changes to the account set. The
// system caller (venue processing) goes straight to the inner scope.
type singleAccount struct {
	account domain.AccountID
	inner   backend.AccountScope
}

var _ backend.AccountScope = singleAccount{}

// isSystem reports whether caller goes straight to the inner scope.
func isSystem(caller domain.Caller) bool {
	return caller.Source == domain.SourceSystem
}

// Features fixes the default account for every client.
func (s singleAccount) Features() backend.AccountFeatures {
	return backend.AccountFeatures{Account: s.account}
}

// Account resolves an omitted or default account to the default and requires
// the inner scope to accept it as is. The mode refuses any other client account.
func (s singleAccount) Account(
	caller domain.Caller, requested domain.AccountID,
) (domain.AccountID, error) {
	if isSystem(caller) {
		return s.inner.Account(caller, requested)
	}
	if err := s.accepts(requested); err != nil {
		return "", err
	}
	got, err := s.inner.Account(caller, s.account)
	if err != nil {
		return "", err
	}
	if got != s.account {
		return "", errors.New("accountmode: inner account scope changed the default account")
	}
	return s.account, nil
}

// MissingAccount keeps the client's policy for the backend to validate and
// uses reject when the client omits it, as the default account always exists.
// The inner scope must accept that policy as is.
func (s singleAccount) MissingAccount(
	caller domain.Caller, requested domain.MissingAccountPolicy,
) (domain.MissingAccountPolicy, error) {
	if isSystem(caller) {
		return s.inner.MissingAccount(caller, requested)
	}
	policy := requested
	if policy == "" {
		policy = domain.MissingAccountReject
	}
	got, err := s.inner.MissingAccount(caller, policy)
	if err != nil {
		return "", err
	}
	if got != policy {
		return "", errors.New("accountmode: inner account scope changed the missing-account policy")
	}
	return policy, nil
}

// List refuses other named accounts and passes the original request to the
// inner scope. It intersects that restriction with the default account and
// returns rows of no account only if the inner scope allows them.
func (s singleAccount) List(
	caller domain.Caller, requested domain.AccountID,
) (domain.AccountRestriction, error) {
	if isSystem(caller) {
		return s.inner.List(caller, requested)
	}
	if err := s.accepts(requested); err != nil {
		return domain.AccountRestriction{}, err
	}
	r, err := s.inner.List(caller, requested)
	if err != nil {
		return domain.AccountRestriction{}, err
	}
	selection := r.Selection
	if r.Account != "" && r.Account != s.account {
		selection = &domain.AccountSelection{}
	}
	return domain.AccountRestriction{
		Account:        s.account,
		Selection:      selection,
		IncludeUnowned: !r.Restricted() || r.IncludeUnowned,
	}, nil
}

// Visible asks the inner scope about resources of the default account and of
// no account. Other resources appear absent, without naming their account.
func (s singleAccount) Visible(caller domain.Caller, owner domain.AccountID) error {
	if isSystem(caller) {
		return s.inner.Visible(caller, owner)
	}
	if owner == "" || owner == s.account {
		return s.inner.Visible(caller, owner)
	}
	return domain.ErrNotFound
}

// Group refuses every account group a client names and passes an omitted
// group to the inner scope.
func (s singleAccount) Group(caller domain.Caller, requested string) error {
	if isSystem(caller) {
		return s.inner.Group(caller, requested)
	}
	if requested == "" {
		return s.inner.Group(caller, requested)
	}
	return domain.NewValidationError(
		"/accountGroup", "single_account_mode",
		"account groups are not accepted in single-account mode",
	)
}

// ManageAccounts refuses every client change of the account set before the
// inner scope is consulted.
func (s singleAccount) ManageAccounts(caller domain.Caller) error {
	if isSystem(caller) {
		return s.inner.ManageAccounts(caller)
	}
	return fmt.Errorf(
		"the account set cannot be changed in single-account mode: %w",
		domain.ErrAccountsNotManaged,
	)
}

// accepts refuses an account a client named other than the default account.
func (s singleAccount) accepts(requested domain.AccountID) error {
	if requested == "" || requested == s.account {
		return nil
	}
	return domain.NewValidationError(
		"/account", "single_account_mode", fmt.Sprintf(
			"single-account mode acts only on the default account %q: "+
				"another account is not accepted", s.account,
		),
	)
}

// Request is a mode change a client asks for.
type Request struct {
	// Mode is the mode to store: ModeSingle or ModeMulti.
	Mode string `json:"mode"`
	// Account names the default account for ModeSingle; empty leaves the
	// choice to Apply. ModeMulti takes none.
	Account string `json:"account"`
}

// State is a realm's stored mode choice and the account features its
// composition currently enforces.
type State struct {
	// Mode is the stored mode; nil when none is chosen yet, which behaves as
	// ModeMulti.
	Mode *string
	// Account is the stored default account; empty unless the stored mode is
	// ModeSingle.
	Account string
	// Features is the account features the realm's composition enforces now.
	Features backend.AccountFeatures
	// RestartRequired reports that the stored choice enforces different
	// account features from the realm's composition now. The choice takes
	// effect when the composition next loads the realm (in Officer, after
	// a restart).
	RestartRequired bool
	// Live reports that the realm's composition puts a choice stored now
	// into effect at once. This requires first-run setup to be open and a
	// scope ApplyDuringSetup can switch. Read leaves it false.
	Live bool
}

// mu serialises Apply and ApplyDuringSetup, including the state each returns,
// across every realm this process serves. Both can read the account set and
// create the default account before storing the choice. Two concurrent
// single-account requests could otherwise both find no account and try to
// create it. A process-local lock suffices for Officer, whose one serving
// process alone changes the mode. No MCP tool switches it.
//
// Load does not take mu. A composition that changes one realm's mode from
// several processes, or reloads a realm while its mode may change, must order
// those calls itself.
var mu sync.Mutex

// Read returns a realm's stored mode choice and compares it with the account
// features cp enforces now. cp must be the realm composition's control plane,
// carrying the realm's current account scope and covering the whole realm.
func Read(ctx context.Context, cp backend.ControlPlane) (State, error) {
	state, stored, err := readStored(ctx, cp)
	if err != nil {
		return State{}, err
	}
	state.Features = cp.AccountFeatures()
	state.RestartRequired = stored != state.Features
	return state, nil
}

// Apply stores the mode choice req asks for through cp under the caller in
// ctx. cp must be the realm composition's control plane, carrying the realm's
// current account scope and no narrower restriction of its own, so that in
// multi-account mode it lists every account of the realm. A control plane
// narrowed to part of the realm can pick the wrong default account.
//
// The choice takes effect when the composition next loads the realm (in
// Officer, at the next start). Apply returns the stored state and leaves the
// current scope in place. A refused request stores nothing.
//
// ModeMulti stores no default account. ModeSingle, in a realm running
// multi-account mode, takes the named account, which must exist (else
// domain.AccountMissingError). With none named it takes the one existing
// account, creates the account "default" when there is none, or refuses to
// choose among several. A realm already running single-account mode accepts
// only its own default account. Changing it needs multi-account mode in
// effect first.
func Apply(ctx context.Context, cp backend.ControlPlane, req Request) (State, error) {
	mu.Lock()
	defer mu.Unlock()
	if _, err := store(ctx, cp, req); err != nil {
		return State{}, err
	}
	return Read(ctx, cp)
}

// store stores the mode choice req asks for, as Apply describes, and returns
// the account features the stored choice enforces. The caller holds mu.
func store(
	ctx context.Context, cp backend.ControlPlane, req Request,
) (backend.AccountFeatures, error) {
	switch req.Mode {
	case "":
		return backend.AccountFeatures{}, domain.NewValidationError(
			"/mode", "required", fmt.Sprintf(
				"account mode is required: use %q or %q", ModeSingle, ModeMulti,
			),
		)
	case ModeMulti:
		if req.Account != "" {
			return backend.AccountFeatures{}, domain.NewValidationError(
				"/account", "unsupported_value",
				"multi-account mode takes no account",
			)
		}
		if err := cp.SetSetting(ctx, SettingKeyMode, ModeMulti); err != nil {
			return backend.AccountFeatures{}, err
		}
		return backend.AccountFeatures{}, nil
	case ModeSingle:
		account, err := singleModeAccount(ctx, cp, domain.AccountID(req.Account))
		if err != nil {
			return backend.AccountFeatures{}, err
		}
		if err := cp.SetSetting(ctx, SettingKeyMode, singlePrefix+string(account)); err != nil {
			return backend.AccountFeatures{}, err
		}
		return backend.AccountFeatures{Account: account}, nil
	default:
		return backend.AccountFeatures{}, domain.NewValidationError(
			"/mode", "enum", fmt.Sprintf(
				"account mode %q is not supported: use %q or %q",
				req.Mode, ModeSingle, ModeMulti,
			),
		)
	}
}

// SetupGate holds the first-run setup open.
type SetupGate interface {
	// WhileInSetup runs fn while setup is not complete and keeps it from
	// completing until fn returns, returning fn's error. Once setup is
	// complete it runs nothing and returns an error wrapping
	// domain.ErrSetupComplete.
	WhileInSetup(fn func() error) error
}

// ApplyDuringSetup is Apply with a live switch while gate holds the realm's
// first-run setup open. It switches scope and answers with State.Live set.
// Once setup is complete it is Apply alone.
//
// As for Apply, cp must be the realm composition's control plane, carrying
// its current account scope and no narrower restriction of its own. scope
// must be the scope installed in cp from Load over that realm's node, and
// gate must be that composition's setup gate. Mixing realms could store the
// choice in one realm and switch the scope in another.
//
// Switching while a request runs is safe only because setup refuses every
// client of the realm. The system caller still acts on any account in the
// realm under either mode's scope. The gate serialises each switch. The
// scope and the answer both take the choice as it was written, with no read
// back that could fail after the write, so the scope and the stored choice
// never part and the answer describes this request's own switch.
func ApplyDuringSetup(
	ctx context.Context, cp backend.ControlPlane, scope *Scope, gate SetupGate,
	req Request,
) (State, error) {
	var state State
	err := gate.WhileInSetup(func() error {
		mu.Lock()
		defer mu.Unlock()
		stored, err := store(ctx, cp, req)
		if err != nil {
			return err
		}
		scope.set(scopeOf(stored, backend.EveryAccount{}))
		mode := req.Mode
		state = State{
			Mode:     &mode,
			Account:  string(stored.Account),
			Features: cp.AccountFeatures(),
			Live:     true,
		}
		state.RestartRequired = stored != state.Features
		return nil
	})
	if errors.Is(err, domain.ErrSetupComplete) {
		return Apply(ctx, cp, req)
	}
	return state, err
}

// live reports whether a choice stored now through ApplyDuringSetup with scope
// and gate takes effect at once: scope is set and gate holds setup open.
func live(scope *Scope, gate SetupGate) (bool, error) {
	if scope == nil {
		return false, nil
	}
	switch err := gate.WhileInSetup(func() error { return nil }); {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrSetupComplete):
		return false, nil
	default:
		return false, err
	}
}

// singleModeAccount resolves the default account a ModeSingle request stores
// (see Apply).
func singleModeAccount(
	ctx context.Context, cp backend.ControlPlane, requested domain.AccountID,
) (domain.AccountID, error) {
	running := cp.AccountFeatures()
	if !running.Accounts() {
		if requested != "" && requested != running.Account {
			return "", fmt.Errorf(
				"single-account mode runs with its default account: to choose "+
					"another one, put multi-account mode into effect first: %w",
				domain.ErrAccountsNotManaged,
			)
		}
		requested = running.Account
	}
	if requested != "" {
		row, _, err := cp.GetAccountState(ctx, requested)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				if !running.Accounts() {
					// Load recreates a running default removed by restore.
					return requested, nil
				}
				return "", domain.NewAccountMissingError(requested)
			}
			return "", err
		}
		if row.Archived {
			return "", modesetting.ArchivedDefault(requested)
		}
		return requested, nil
	}
	accounts, err := cp.ListAccounts(ctx)
	if err != nil {
		return "", err
	}
	switch len(accounts) {
	case 0:
		// The client chose single-account mode, so creating its account is
		// the explicit, audited action of this request.
		created, err := cp.CreateAccount(ctx, domain.Account{Code: defaultAccount}, domain.MissingAssetReject)
		if err != nil {
			return "", err
		}
		return created.Code, nil
	case 1:
		if accounts[0].Archived {
			return "", modesetting.ArchivedDefault(accounts[0].Code)
		}
		return accounts[0].Code, nil
	default:
		return "", domain.NewValidationError(
			"/account", "required", fmt.Sprintf(
				"%d accounts exist: name the one single-account mode acts on",
				len(accounts),
			),
		)
	}
}
