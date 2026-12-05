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
// A composition calls Load each time it builds a realm's service. Load reads
// the stored mode through that realm's node and builds the account scope the
// composition installs for that service. Officer serves one realm and calls
// Load once at process start. Apply stores a change that takes effect when the
// composition next loads the realm (in Officer, at the next start). Until the
// first-run setup is complete, ApplyDuringSetup puts a stored change into
// effect at once.
package accountmode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
)

// The realm setting that holds the account mode, and the modes.
const (
	// SettingKeyMode holds the chosen mode: ModeMulti, or ModeSingle followed
	// by ":" and the code of the default account it acts on ("single:desk").
	// One value keeps the mode and its account in one write, so no reader and
	// no other writer ever sees one without the other. It is absent until a
	// mode is chosen, which behaves as ModeMulti.
	SettingKeyMode = "account_mode"

	// ModeSingle fixes every client request to the default account.
	ModeSingle = "single"
	// ModeMulti lets clients see and choose every account and group.
	ModeMulti = "multi"
)

// singlePrefix opens a stored ModeSingle choice; the default account's code
// follows it.
const singlePrefix = ModeSingle + ":"

// defaultAccount is the code of the account Apply creates when single-account
// mode is chosen while no account exists.
const defaultAccount domain.AccountID = "default"

// Load reads the stored account mode through the realm's node n. Each call
// returns an independent Scope for that realm, which the composition installs
// when it builds the realm's service. Officer calls Load at process start for
// its one realm. The scope answers as backend.EveryAccount when no mode is
// chosen or the mode is ModeMulti, and as the single-account scope of the
// stored default account when it is ModeSingle. A stored choice no load
// accepts - an unknown mode or single-account mode without a valid account
// code - fails the load and, in Officer, the start.
//
// In single-account mode a default account that no longer exists (a backup
// restore or a database edit removed it) is recreated through the node,
// audited as a system action. Nothing else is ever created implicitly.
func Load(ctx context.Context, n node.Node) (*Scope, error) {
	_, features, err := readStored(ctx, n)
	if err != nil {
		return nil, err
	}
	if !features.Accounts() {
		if err := ensureDefaultAccount(ctx, n, features.Account); err != nil {
			return nil, err
		}
	}
	scope := &Scope{}
	scope.set(scopeOf(features))
	return scope, nil
}

// ensureDefaultAccount recreates account, the stored default account of
// single-account mode, when it no longer exists.
func ensureDefaultAccount(
	ctx context.Context, n node.Node, account domain.AccountID,
) error {
	if _, _, err := n.GetAccountState(ctx, account); err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf(
				"accountmode: read default account %q: %w", account, err,
			)
		}
		// fallback(approved): the stored default account is recreated, as a
		// system action the node audits, so single-account mode keeps the
		// account it acts on.
		if _, err := n.CreateAccount(
			ctx, node.NewMutationKey(), domain.Account{Code: account}, auth.SystemCaller(),
		); err != nil {
			return fmt.Errorf(
				"accountmode: recreate default account %q: %w", account, err,
			)
		}
	}
	return nil
}

// scopeOf is the account scope that enforces features.
func scopeOf(features backend.AccountFeatures) backend.AccountScope {
	if features.Accounts() {
		return backend.EveryAccount{}
	}
	return singleAccount{account: features.Account}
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
	account, single := strings.CutPrefix(value, singlePrefix)
	switch {
	case value == ModeMulti:
		mode := ModeMulti
		return State{Mode: &mode}, backend.AccountFeatures{}, nil
	case single:
		// The cause is kept as text: a stored setting is not a client's
		// invalid input.
		if err := domain.ValidateAccountID(domain.AccountID(account)); err != nil {
			return State{}, backend.AccountFeatures{}, fmt.Errorf(
				"accountmode: setting %s does not hold the default account "+
					"single-account mode needs: %v", SettingKeyMode, err,
			)
		}
		mode := ModeSingle
		return State{Mode: &mode, Account: account},
			backend.AccountFeatures{Account: domain.AccountID(account)}, nil
	default:
		return State{}, backend.AccountFeatures{}, fmt.Errorf(
			"accountmode: setting %s holds unknown mode %q", SettingKeyMode, value,
		)
	}
}

// singleAccount is the account scope of single-account mode. A client request
// acts on the default account alone: an omitted account is that account and
// another one is refused, lists return only its rows and the rows of no
// account, a resource of another account is reported as absent, account
// groups are not accepted, and the account set cannot change. The system
// caller (venue processing) acts on any account exactly as under
// backend.EveryAccount.
type singleAccount struct {
	account domain.AccountID
}

var _ backend.AccountScope = singleAccount{}

// isSystem reports whether caller is the system caller, which the scope
// answers exactly as backend.EveryAccount does.
func isSystem(caller domain.Caller) bool {
	return caller.Source == domain.SourceSystem
}

// Features fixes the default account for every client.
func (s singleAccount) Features() backend.AccountFeatures {
	return backend.AccountFeatures{Account: s.account}
}

// Account resolves an omitted account and the default account itself to the
// default account, and refuses any other.
func (s singleAccount) Account(
	caller domain.Caller, requested domain.AccountID,
) (domain.AccountID, error) {
	if isSystem(caller) {
		return backend.EveryAccount{}.Account(caller, requested)
	}
	if err := s.accepts(requested); err != nil {
		return "", err
	}
	return s.account, nil
}

// MissingAccount keeps a policy the client sent, which the backend validates;
// an omitted one is reject, as the default account always exists.
func (s singleAccount) MissingAccount(
	caller domain.Caller, requested domain.MissingAccountPolicy,
) (domain.MissingAccountPolicy, error) {
	if isSystem(caller) {
		return backend.EveryAccount{}.MissingAccount(caller, requested)
	}
	if requested != "" {
		return requested, nil
	}
	return domain.MissingAccountReject, nil
}

// List restricts every client list to the default account and the rows of no
// account; a list narrowed to another account is refused.
func (s singleAccount) List(
	caller domain.Caller, requested domain.AccountID,
) (domain.AccountRestriction, error) {
	if isSystem(caller) {
		return backend.EveryAccount{}.List(caller, requested)
	}
	if err := s.accepts(requested); err != nil {
		return domain.AccountRestriction{}, err
	}
	return domain.AccountRestriction{Account: s.account, IncludeUnowned: true}, nil
}

// Visible shows a client the resources of the default account and of no
// account. Any other is reported as absent, without naming its account.
func (s singleAccount) Visible(caller domain.Caller, owner domain.AccountID) error {
	if isSystem(caller) {
		return backend.EveryAccount{}.Visible(caller, owner)
	}
	if owner == "" || owner == s.account {
		return nil
	}
	return domain.ErrNotFound
}

// Group refuses every account group a client names.
func (s singleAccount) Group(caller domain.Caller, requested string) error {
	if isSystem(caller) {
		return backend.EveryAccount{}.Group(caller, requested)
	}
	if requested == "" {
		return nil
	}
	return domain.NewValidationError(
		"/accountGroup", "single_account_mode",
		"account groups are not accepted in single-account mode",
	)
}

// ManageAccounts refuses every client change of the account set.
func (s singleAccount) ManageAccounts(caller domain.Caller) error {
	if isSystem(caller) {
		return backend.EveryAccount{}.ManageAccounts(caller)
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
		scope.set(scopeOf(stored))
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
	if running := cp.AccountFeatures(); !running.Accounts() {
		if requested != "" && requested != running.Account {
			return "", fmt.Errorf(
				"single-account mode runs with its default account: to choose "+
					"another one, put multi-account mode into effect first: %w",
				domain.ErrAccountsNotManaged,
			)
		}
		return running.Account, nil
	}
	if requested != "" {
		if _, _, err := cp.GetAccountState(ctx, requested); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return "", domain.NewAccountMissingError(requested)
			}
			return "", err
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
		created, err := cp.CreateAccount(ctx, domain.Account{Code: defaultAccount})
		if err != nil {
			return "", err
		}
		return created.Code, nil
	case 1:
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
