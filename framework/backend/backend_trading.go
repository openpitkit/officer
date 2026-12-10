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

package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/secret"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
)

// TradingProvider exposes capabilities without the connector factory.
type TradingProvider struct {
	ExecutionPolicy                                 bool
	Type, Title                                     string
	VenueAccounts, VerifiesSymbols, SearchesSymbols bool
	UnlinkedFees                                    bool
	LiveOnly                                        bool
}

// TradingConnectionStatus contains configuration without credential values.
type TradingConnectionStatus struct {
	ExecutionPolicy bool
	ExternalID      domain.ExternalID
	Provider        string
	Label           string
	VenueIdentity   string
	Mode            domain.TradingMode
	Enabled         bool
	// FeeAccount is the connection's fee account; empty when it has none or
	// when the account scope does not show it to the caller.
	FeeAccount domain.AccountID
	// State is running, degraded, unavailable or stopped, independently of
	// Enabled.
	State string
	// Error is the runtime's failure text for a degraded or unavailable
	// connection; the runtime keeps it empty while running, and it is empty
	// when stopped. Credential values in it are redacted.
	Error string
	// Diagnostics is the runtime's diagnostic buffer, oldest first, empty
	// when stopped. Credential values in every human-readable text of a
	// diagnostic and in each action target are redacted.
	Diagnostics []health.Diagnostic
	Secrets     map[string]bool
	// Settings holds connection settings; credential values in its string
	// values are redacted.
	Settings    map[string]any
	Instruments []domain.TradingInstrument
	// Access lists the connection's grants the account scope shows the caller,
	// each with the granted account's current group.
	Access []store.TradingAccessListRow
}

// TradingConnectionSettings reports raw settings for edit forms: IB host, port
// and clientId, OKX site, and OpenAlgo url and wsUrl. A caller displaying them
// passes string values through the connection's tradingCredentialRedactor,
// as GetTrading does. Every key reported is excluded from secret presence
// (Secrets and CredentialStorage.PlaintextTradingKeys) and credential redaction
// through tradingCredentialRedactor; adding a key removes it from both.
// OpenAlgo addresses must be non-blank absolute URLs with a scheme and host
// and without userinfo, query (even a bare '?') or fragment. It is nil for
// other providers, whose credentials it never reads, and when the stored
// credentials are not a JSON object or hold no such settings.
func TradingConnectionSettings(c domain.TradingConnection) map[string]any {
	settings := make(map[string]any)
	switch c.Provider {
	case domain.TradingProviderIB:
		credentials := credentialsObject(c.Credentials)
		copyStringSetting(settings, credentials, "host")
		copyNumberSetting(settings, credentials, "port")
		copyNumberSetting(settings, credentials, "clientId")
	case domain.TradingProviderOKX:
		credentials := credentialsObject(c.Credentials)
		copyStringSetting(settings, credentials, "site")
	case domain.TradingProviderOpenAlgo:
		credentials := credentialsObject(c.Credentials)
		copyAddressSetting(settings, credentials, "url")
		copyAddressSetting(settings, credentials, "wsUrl")
	default:
		return nil
	}
	if len(settings) == 0 {
		return nil
	}
	return settings
}

func copyAddressSetting(dst, src map[string]any, key string) {
	value, ok := src[key].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return
	}
	if _, ok := secret.CredentialFreeURL(value); !ok {
		return
	}
	dst[key] = value
}

// TradingStatus is the credential-free control-plane view of trading.
type TradingStatus struct {
	Providers   []TradingProvider
	Connections []TradingConnectionStatus
}

// TradingDestinationStatus joins an account's effective grant, its own or its
// group's, with the granted connection's state.
type TradingDestinationStatus struct {
	Connection   domain.ExternalID
	Label        string
	Provider     string
	Mode         domain.TradingMode
	Enabled      bool
	VenueAccount string
	State        string
	// Error follows TradingConnectionStatus.Error: set for degraded and
	// unavailable, redacted.
	Error string
}

// SendDestination selects a connection and its connector-read route JSON.
type SendDestination struct {
	// Connection may be omitted when exactly one enabled binding has the mode.
	Connection domain.ExternalID
	// VenueAccount defaults to the binding; a different value is forbidden.
	VenueAccount string
	// Route is required JSON object text without surrounding whitespace.
	Route string
}

// VenueSendResult preserves the pre-trade approval even if sending is unknown.
type VenueSendResult struct {
	Approval SignedApproval
	// Send is populated only for an accepted trading order.
	Send *VenueSend
}

// VenueSend describes the outcome after an order has been held.
type VenueSend struct {
	// Status is acknowledged, refused, or unknown.
	Status string
	Error  string
	// Order is the stored venue link; nil when no link exists.
	Order *domain.VenueOrder
	// Refusal carries a test provider's immediate, typed Send refusal.
	Refusal *trading.TestExecutionRefusal
}

// DestinationAmbiguousError lists eligible destinations, as returned by
// ListTradingDestinations, so the caller can name a connection explicitly.
type DestinationAmbiguousError struct {
	Candidates []TradingDestinationStatus
}

func (e *DestinationAmbiguousError) Error() string {
	return domain.ErrDestinationAmbiguous.Error()
}

func (e *DestinationAmbiguousError) Unwrap() error {
	return domain.ErrDestinationAmbiguous
}

// TradingSymbolVerification distinguishes unsupported verification from absence.
type TradingSymbolVerification struct {
	Supported, Exists, Tradable bool
	Details                     string
}

// TradingSymbolSearch distinguishes unsupported search from an empty result.
type TradingSymbolSearch struct {
	Supported bool
	Matches   []trading.SymbolMatch
}

// GetTrading returns stored configuration and the current runtime states,
// narrowed to what the account scope shows the caller: a connection keeps the
// account grants whose account is visible and the group grants of the groups
// the caller sees, by visibleGroups, and reports its fee account only when that
// account is visible, otherwise exactly as a connection with no fee account.
func (s *Service) GetTrading(ctx context.Context) (TradingStatus, error) {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return TradingStatus{}, err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return TradingStatus{}, err
	}
	groupVisible, err := s.visibleGroups(ctx, caller)
	if err != nil {
		return TradingStatus{}, err
	}
	hidden := func(row store.TradingAccessListRow) bool {
		if row.Access.AccountGroup != "" {
			return !groupVisible(row.Access.AccountGroup)
		}
		return s.scope.Visible(caller, row.Access.Account) != nil
	}
	connections, err := s.node.ListTradingConnections(ctx)
	if err != nil {
		return TradingStatus{}, err
	}
	status := TradingStatus{
		Connections: make([]TradingConnectionStatus, 0, len(connections)),
	}
	for _, p := range s.trading.Providers() {
		status.Providers = append(status.Providers, TradingProvider{
			ExecutionPolicy: p.ExecutionPolicy,
			Type:            p.Type, Title: p.Title, VenueAccounts: p.VenueAccounts,
			VerifiesSymbols: p.VerifiesSymbols, SearchesSymbols: p.SearchesSymbols,
			UnlinkedFees: p.UnlinkedFees, LiveOnly: p.LiveOnly,
		})
	}
	states := s.trading.ConnectionStatuses()
	for _, c := range connections {
		var executionPolicy bool
		for _, provider := range status.Providers {
			if provider.Type == c.Provider {
				executionPolicy = provider.ExecutionPolicy
				break
			}
		}
		instruments, err := s.node.ListTradingInstruments(ctx, c.ExternalID)
		if err != nil {
			return TradingStatus{}, err
		}
		access, err := s.node.ListTradingAccessForConnection(ctx, c.ExternalID)
		if err != nil {
			return TradingStatus{}, err
		}
		access = slices.DeleteFunc(slices.Clone(access), hidden)
		feeAccount := c.FeeAccount
		if feeAccount != "" && s.scope.Visible(caller, feeAccount) != nil {
			feeAccount = ""
		}
		state, reason := tradingConnectionState(c.ExternalID, states)
		secrets, redact, err := tradingCredentialRedactor(c)
		if err != nil {
			return TradingStatus{}, err
		}
		settings := TradingConnectionSettings(c)
		for key, value := range settings {
			if text, ok := value.(string); ok {
				settings[key] = redact.Replace(text)
			}
		}
		status.Connections = append(status.Connections, TradingConnectionStatus{
			ExecutionPolicy: executionPolicy,
			ExternalID:      c.ExternalID, Provider: c.Provider, Label: c.Label,
			VenueIdentity: c.VenueIdentity, Mode: c.Mode, Enabled: c.Enabled,
			FeeAccount: feeAccount, State: state,
			Error: redact.Replace(reason),
			Diagnostics: redactTradingDiagnostics(
				redact, states[c.ExternalID].Diagnostics),
			Secrets: secrets, Settings: settings,
			Instruments: instruments, Access: access,
		})
	}
	return status, nil
}

func (s *Service) requireNonReleaseTradingConfirmation(caller domain.Caller, confirmed bool) error {
	if s.nonReleaseBuild && !caller.TightenOnly() &&
		(caller.Source != domain.SourcePanel || !confirmed) {
		return domain.ErrNonReleaseConfirmation
	}
	return nil
}

// CreateTradingConnection checks the connection with its provider in paper or
// live mode before storing it with the venue identity returned by CheckAccount.
// The returned value omits credentials. A tighten-only caller is
// refused with domain.ErrLoosening before anything is checked or the venue is
// called: a new connection widens what can be sent. In single-account mode the
// create also writes the scope account's grant (see grantScopeAccountLocked).
// In a non-release build, enabling requires the operator's confirmation through
// the panel.
// A live-only provider refuses paper mode before any venue call or storage write.
func (s *Service) CreateTradingConnection(ctx context.Context, c domain.TradingConnection, nonReleaseConfirmed bool) (result domain.TradingConnection, resultErr error) {
	ctx, finish := node.PostCommitNotifications(ctx)
	defer func() {
		if err := finish(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return domain.TradingConnection{}, err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return domain.TradingConnection{}, err
	}
	if caller.TightenOnly() {
		return domain.TradingConnection{}, fmt.Errorf(
			"create trading connection: a new connection widens what can be sent: %w",
			domain.ErrLoosening,
		)
	}
	if c.Enabled {
		if err := s.requireNonReleaseTradingConfirmation(caller, nonReleaseConfirmed); err != nil {
			return domain.TradingConnection{}, fmt.Errorf("create trading connection: %w", err)
		}
	}
	c.Provider = strings.TrimSpace(c.Provider)
	c.Label = strings.TrimSpace(c.Label)
	c.Mode = domain.TradingMode(strings.TrimSpace(string(c.Mode)))
	c.Credentials = strings.TrimSpace(c.Credentials)
	c.FeeAccount = domain.AccountID(strings.TrimSpace(string(c.FeeAccount)))
	c.VenueIdentity = ""
	if !domain.TradingModeSupported(c.Mode) {
		return domain.TradingConnection{}, domain.ErrInvalid
	}
	provider, err := s.tradingProvider(c.Provider)
	if err != nil {
		return domain.TradingConnection{}, err
	}
	if c.Mode == domain.TradingModePaper && provider.LiveOnly {
		return domain.TradingConnection{}, domain.NewValidationError(
			"/mode", "unsupported_value", "trading provider supports live mode only")
	}
	if err := domain.ValidateTradingConnectionSettings(c.Label, c.Credentials); err != nil {
		return domain.TradingConnection{}, err
	}
	if c.FeeAccount != "" {
		return domain.TradingConnection{}, fmt.Errorf(
			"set the fee account after creating the connection: %w", domain.ErrInvalid)
	}
	info, err := s.trading.CheckAccount(ctx, c)
	if errors.Is(err, trading.ErrUnsupported) {
		return domain.TradingConnection{}, fmt.Errorf(
			"trading provider cannot identify its venue account: %w: %w", domain.ErrInvalid, trading.ErrUnsupported)
	}
	if err != nil {
		return domain.TradingConnection{}, tradingAccountCheckError("check account for create", c, err)
	}
	c.VenueIdentity = info.Identity
	if err := domain.ValidateTradingConnection(c); err != nil {
		return domain.TradingConnection{}, err
	}
	created, err := s.node.CreateTradingConnection(ctx, node.NewMutationKey(), c, caller)
	if err != nil {
		return domain.TradingConnection{}, err
	}
	// The grant goes first, so a failed restart cannot leave the connection
	// stored without it; a refused grant still starts what the create stored.
	err = s.grantScopeAccountLocked(ctx, created.ExternalID.String())
	if created.Enabled {
		err = errors.Join(err, s.restartTradingLocked())
	}
	if err != nil {
		return domain.TradingConnection{}, err
	}
	created.Credentials = ""
	return created, nil
}

// UpdateTradingConnectionSettings merges credentials without allowing a change
// of venue account. Empty labels and credential values keep stored settings. A
// tighten-only caller is refused a credential change with domain.ErrLoosening
// before the venue is called, since the change restarts the trading runtime
// and so brings unavailable connections back; a label-only update passes.
func (s *Service) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	c, err := s.tradingConnection(ctx, id)
	if err != nil {
		return err
	}
	label = strings.TrimSpace(label)
	if label != "" {
		c.Label = label
	}
	credentials = strings.TrimSpace(credentials)
	if credentials != "" {
		if err := domain.ValidateTradingConnectionSettings(c.Label, credentials); err != nil {
			return err
		}
	}
	var storedValues, mergedValues map[string]any
	if err := json.Unmarshal([]byte(c.Credentials), &storedValues); err != nil || storedValues == nil {
		return fmt.Errorf("stored trading credentials are not a JSON object")
	}
	// The market-data merger emits an empty string for two empty objects;
	// trading must retain its stored JSON object when no fields change.
	if credentials != "" && len(storedValues) == 0 {
		var updates map[string]any
		if err := decodeCredentialsJSON(credentials, &updates); err != nil {
			return fmt.Errorf("trading credentials are not a JSON object: %w", domain.ErrInvalid)
		}
		if len(updates) == 0 {
			credentials = ""
		}
	}
	merged, err := mergeMarketDataCredentials(c.Credentials, credentials)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(merged), &mergedValues); err != nil || mergedValues == nil {
		return fmt.Errorf("merged trading credentials are not a JSON object")
	}
	changed := !reflect.DeepEqual(storedValues, mergedValues)
	if caller.TightenOnly() {
		// The refusal compares the members exactly: changed takes two integers
		// above 2^53 that differ only past float64 precision for one value,
		// while the merged text stores them apart.
		var storedExact, mergedExact map[string]any
		if err := decodeCredentialsJSON(c.Credentials, &storedExact); err != nil {
			return fmt.Errorf("stored trading credentials are not a JSON object")
		}
		if err := decodeCredentialsJSON(merged, &mergedExact); err != nil {
			return fmt.Errorf("merged trading credentials are not a JSON object")
		}
		if !reflect.DeepEqual(storedExact, mergedExact) {
			return fmt.Errorf(
				"update trading connection %s: a credential change restarts the "+
					"trading runtime and so brings unavailable connections back: %w",
				c.ExternalID, domain.ErrLoosening,
			)
		}
	}
	if c.Provider == domain.TradingProviderOpenAlgo {
		urlChanged, wsURLChanged, hasAPIKey, err := openAlgoAddressChanges(c.Credentials, merged, credentials)
		if err != nil {
			return err
		}
		if urlChanged {
			return fmt.Errorf("openalgo: the REST address of an existing connection cannot change; to use another address, create a new connection: %w", domain.ErrConflict)
		}
		if wsURLChanged && !hasAPIKey {
			return domain.NewValidationError("/credentials/apiKey", "required", "openalgo: a changed wsUrl requires apiKey; Officer does not send a stored key to a new address")
		}
	}
	c.Credentials = merged
	if err := domain.ValidateTradingConnection(c); err != nil {
		return err
	}
	if changed {
		info, err := s.trading.CheckAccount(ctx, c)
		if err != nil {
			return tradingAccountCheckError("check account for update", c, err)
		}
		if info.Identity != c.VenueIdentity {
			return fmt.Errorf("the keys reach a different venue account; create a new connection: %w", domain.ErrConflict)
		}
	}
	if err := s.node.UpdateTradingConnectionSettings(ctx, node.NewMutationKey(), c.ExternalID, c.Label, c.Credentials, caller); err != nil {
		return err
	}
	if changed {
		return s.restartTradingLocked()
	}
	return nil
}

// SetTradingConnectionEnabled starts enabled connections; disabling leaves
// runtime reconciliation of existing venue orders active. In single-account
// mode an enable also writes the scope account's grant (see
// grantScopeAccountLocked), so a connection stored before it trades too.
func (s *Service) SetTradingConnectionEnabled(ctx context.Context, id string, enabled, nonReleaseConfirmed bool) (resultErr error) {
	ctx, finish := node.PostCommitNotifications(ctx)
	defer func() {
		if err := finish(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	connection, err := domain.ParseExternalID(strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if enabled {
		if err := s.requireNonReleaseTradingConfirmation(caller, nonReleaseConfirmed); err != nil {
			return fmt.Errorf("enable trading connection %s: %w", connection, err)
		}
	}
	if err := s.node.SetTradingConnectionEnabled(ctx, node.NewMutationKey(), connection, enabled, caller); err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	// As in the create: the grant before the restart, and a refused grant still
	// starts the stored enable.
	return errors.Join(s.grantScopeAccountLocked(ctx, connection.String()), s.restartTradingLocked())
}

// grantScopeAccountLocked keeps single-account mode's own grant: there the
// scope's one account trades through a connection without an operator grant,
// so the service writes that account's grant, attributed to the system, when
// the account holds none to the connection, its own or its group's. A provider
// binding a venue account per grant is left to the operator, who names that
// account; multi-account mode writes nothing. The provider's fee policy still
// applies: with unlinked fees, no fee account and another account's grant the
// node refuses it with domain.ErrFeeAccountRequired. Callers refuse a
// tighten-only caller before reaching it. Multi-account mode reads nothing.
func (s *Service) grantScopeAccountLocked(ctx context.Context, id string) error {
	account := s.scope.Features().Account
	if account == "" {
		return nil
	}
	c, err := s.tradingConnection(ctx, id)
	if err != nil {
		return err
	}
	p, err := s.tradingProvider(c.Provider)
	if err != nil {
		return domain.Internal(err)
	}
	if p.VenueAccounts {
		return nil
	}
	access, err := s.node.ListTradingAccess(ctx, account)
	if err != nil {
		return fmt.Errorf("read trading access of %s: %w", account, err)
	}
	for _, a := range access {
		if a.Connection == c.ExternalID {
			return nil
		}
	}
	grant := domain.TradingAccess{Account: account, Connection: c.ExternalID}
	if err := s.node.PutTradingAccess(ctx, node.NewMutationKey(), grant, p.UnlinkedFees, auth.SystemCaller()); err != nil {
		return fmt.Errorf("grant %s access to trading connection %s: %w", account, c.ExternalID, err)
	}
	return nil
}

// CheckTradingConnection checks the stored keys against their venue account.
func (s *Service) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	if err := s.requireTradingRuntime(); err != nil {
		return trading.AccountInfo{}, err
	}
	c, err := s.tradingConnection(ctx, id)
	if err != nil {
		return trading.AccountInfo{}, err
	}
	info, err := s.trading.CheckAccount(ctx, c)
	if err != nil {
		return trading.AccountInfo{}, tradingUpstreamError("check account", c, err)
	}
	return info, nil
}

// UpsertTradingInstrument stores a venue-symbol mapping to local assets.
// Changes apply to subsequent orders without restarting the connection.
func (s *Service) UpsertTradingInstrument(ctx context.Context, inst domain.TradingInstrument, missingAsset domain.MissingAssetPolicy) error {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	inst.ExternalSymbol = strings.TrimSpace(inst.ExternalSymbol)
	inst.BaseAsset = strings.TrimSpace(inst.BaseAsset)
	inst.QuoteAsset = strings.TrimSpace(inst.QuoteAsset)
	if err := domain.ValidateTradingInstrument(inst); err != nil {
		return err
	}
	return s.node.UpsertTradingInstrument(ctx, node.NewMutationKey(), inst, caller, missingAsset)
}

// DeleteTradingInstrument removes a venue-symbol mapping from a connection.
// Stored venue links for existing orders remain intact.
func (s *Service) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	id, err := domain.ParseExternalID(strings.TrimSpace(connection))
	if err != nil {
		return err
	}
	externalSymbol = strings.TrimSpace(externalSymbol)
	if externalSymbol == "" {
		return domain.ErrInvalid
	}
	return s.node.DeleteTradingInstrument(ctx, node.NewMutationKey(), id, externalSymbol, caller)
}

// DeleteTradingConnection removes a connection with no venue orders and no
// order reviews, enabled or not. When the running runtime holds a worker for
// it, the runtime restarts so that worker and its venue session stop.
func (s *Service) DeleteTradingConnection(ctx context.Context, connection string) error {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	id, err := domain.ParseExternalID(strings.TrimSpace(connection))
	if err != nil {
		return err
	}
	_, running := s.trading.ConnectionStatuses()[id]
	if err := s.node.DeleteTradingConnection(ctx, node.NewMutationKey(), id, caller); err != nil {
		return err
	}
	if !running {
		return nil
	}
	return s.restartTradingLocked()
}

// VerifyTradingSymbol asks the venue whether a symbol exists and is tradable.
// Unsupported providers return Supported=false without changing mappings.
func (s *Service) VerifyTradingSymbol(ctx context.Context, id, external string) (TradingSymbolVerification, error) {
	if err := s.requireTradingRuntime(); err != nil {
		return TradingSymbolVerification{}, err
	}
	external = strings.TrimSpace(external)
	if external == "" {
		return TradingSymbolVerification{}, domain.ErrInvalid
	}
	c, err := s.tradingConnection(ctx, id)
	if err != nil {
		return TradingSymbolVerification{}, err
	}
	result, err := s.trading.VerifySymbol(ctx, c, external)
	if errors.Is(err, trading.ErrUnsupported) {
		return TradingSymbolVerification{Supported: false}, nil
	}
	if err != nil {
		return TradingSymbolVerification{}, tradingUpstreamError("verify symbol", c, err)
	}
	return TradingSymbolVerification{Supported: true, Exists: result.Exists, Tradable: result.Tradable, Details: result.Details}, nil
}

// SearchTradingSymbols asks the venue for symbols matching a non-empty query.
// Unsupported providers return Supported=false without changing mappings.
func (s *Service) SearchTradingSymbols(ctx context.Context, id, query string) (TradingSymbolSearch, error) {
	if err := s.requireTradingRuntime(); err != nil {
		return TradingSymbolSearch{}, err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return TradingSymbolSearch{}, domain.ErrInvalid
	}
	c, err := s.tradingConnection(ctx, id)
	if err != nil {
		return TradingSymbolSearch{}, err
	}
	matches, err := s.trading.SearchSymbols(ctx, c, query)
	if errors.Is(err, trading.ErrUnsupported) {
		return TradingSymbolSearch{Supported: false}, nil
	}
	if err != nil {
		return TradingSymbolSearch{}, tradingUpstreamError("search symbols", c, err)
	}
	return TradingSymbolSearch{Supported: true, Matches: matches}, nil
}

// PutTradingAccess grants an Officer account or an account group access to a
// connection and venue account. On a provider with unlinked fees, a connection
// without a fee account refuses a group grant, and an account grant while it
// holds any other grant, with domain.ErrFeeAccountRequired. After the subject,
// connection and provider checks, the node refuses a tighten-only caller's
// grant with domain.ErrLoosening.
func (s *Service) PutTradingAccess(ctx context.Context, access domain.TradingAccess) (resultErr error) {
	ctx, finish := node.PostCommitNotifications(ctx)
	defer func() {
		if err := finish(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	access.Account, err = s.scopeTradingSubject(caller, access.Account, access.AccountGroup)
	if err != nil {
		return err
	}
	if err := domain.ValidateTradingAccess(access); err != nil {
		return err
	}
	c, err := s.tradingConnection(ctx, access.Connection.String())
	if err != nil {
		return err
	}
	p, err := s.tradingProvider(c.Provider)
	if err != nil {
		return domain.Internal(err)
	}
	return s.node.PutTradingAccess(ctx, node.NewMutationKey(), access, p.UnlinkedFees, caller)
}

// RemoveTradingAccess revokes the grant of a trading connection to exactly one
// subject: account or accountGroup, the other empty. A malformed subject
// returns domain.ErrInvalid before any lookup. Existing venue-managed orders
// continue through their stored venue links. On a provider with unlinked fees,
// a tighten-only caller is refused with domain.ErrLoosening the revoke after
// which no account can send through a connection without a fee account while
// exactly one could before, as the connection's venue fees would then be
// skipped instead of debited. Only a tighten-only caller's revoke resolves the
// connection and its provider for that rule; when either cannot be resolved,
// the revoke returns that error and changes nothing. Any other caller's revoke
// makes no such lookup and reaches the node as it always did.
func (s *Service) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	account, err = s.scopeTradingSubject(caller, account, accountGroup)
	if err != nil {
		return err
	}
	if err := domain.ValidateTradingAccess(domain.TradingAccess{
		Account: account, AccountGroup: accountGroup, Connection: connection,
	}); err != nil {
		return err
	}
	// The node reads the provider's fee policy only for a tighten-only caller,
	// so only that caller's revoke resolves the connection and its provider.
	var requireFeeAccount bool
	if caller.TightenOnly() {
		c, err := s.tradingConnection(ctx, connection.String())
		if err != nil {
			return err
		}
		p, err := s.tradingProvider(c.Provider)
		if err != nil {
			return domain.Internal(err)
		}
		requireFeeAccount = p.UnlinkedFees
	}
	return s.node.RemoveTradingAccess(ctx, node.NewMutationKey(), connection, account, accountGroup, requireFeeAccount, caller)
}

// scopeTradingSubject passes the subject of a trading grant through the account
// scope: a named group is checked and the account is kept as sent, otherwise
// the account is resolved, so a request naming neither acts on the scope's
// account.
func (s *Service) scopeTradingSubject(
	caller domain.Caller, account domain.AccountID, group string,
) (domain.AccountID, error) {
	if group != "" {
		if err := s.scope.Group(caller, group); err != nil {
			return "", err
		}
		return account, nil
	}
	return s.scope.Account(caller, account)
}

// SetTradingFeeAccount accepts an empty account to clear the fee target.
// Providers without unlinked fees refuse both setting and clearing.
func (s *Service) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return err
	}
	// An empty account clears the fee account and names none to resolve.
	if account != "" {
		if account, err = s.scope.Account(caller, account); err != nil {
			return err
		}
	}
	c, err := s.tradingConnection(ctx, connection.String())
	if err != nil {
		return err
	}
	p, err := s.tradingProvider(c.Provider)
	if err != nil {
		return domain.Internal(err)
	}
	if !p.UnlinkedFees {
		return fmt.Errorf("trading provider has no unlinked fees: %w", domain.ErrInvalid)
	}
	return s.node.SetTradingConnectionFeeAccount(ctx, node.NewMutationKey(), connection, account, caller)
}

// ListTradingDestinations includes disabled and unavailable connections among
// the account's effective grants, its own or its group's. Empty mode lists both
// paper and live connections, ordered by label.
func (s *Service) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]TradingDestinationStatus, error) {
	s.tradingMu.Lock()
	defer s.tradingMu.Unlock()
	if err := s.requireTradingRuntime(); err != nil {
		return nil, err
	}
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if account, err = s.scope.Account(caller, account); err != nil {
		return nil, err
	}
	if mode != "" && !domain.TradingModeSupported(mode) {
		return nil, domain.ErrInvalid
	}
	if _, _, err := s.node.GetAccountState(ctx, account); err != nil {
		return nil, err
	}
	access, err := s.node.ListTradingAccess(ctx, account)
	if err != nil {
		return nil, err
	}
	states := s.trading.ConnectionStatuses()
	destinations := make([]TradingDestinationStatus, 0, len(access))
	for _, a := range access {
		c, err := s.tradingConnection(ctx, a.Connection.String())
		if err != nil {
			return nil, err
		}
		if mode != "" && c.Mode != mode {
			continue
		}
		state, reason := tradingConnectionState(c.ExternalID, states)
		reason, err = redactTradingCredentials(c, reason)
		if err != nil {
			return nil, err
		}
		destinations = append(destinations, TradingDestinationStatus{
			Connection: c.ExternalID, Label: c.Label, Provider: c.Provider,
			Mode: c.Mode, Enabled: c.Enabled, VenueAccount: a.VenueAccount,
			State: state, Error: reason,
		})
	}
	sort.Slice(destinations, func(i, j int) bool { return destinations[i].Label < destinations[j].Label })
	return destinations, nil
}

func (s *Service) requireTradingRuntime() error {
	if s.trading == nil {
		return fmt.Errorf("trading runtime is not configured: %w", domain.ErrNotImplemented)
	}
	return nil
}

// SendPaperOrder pre-checks at the venue before taking a pre-trade hold. Once
// held, its approval and order id are returned even for an unknown send outcome.
func (s *Service) SendPaperOrder(ctx context.Context, o domain.Order, dest SendDestination) (VenueSendResult, error) {
	return s.sendOrder(ctx, o, dest, domain.TradingModePaper)
}

// SendLiveOrder is SendPaperOrder for live connections: the same pre-check,
// hold and send, through a connection whose mode is live.
func (s *Service) SendLiveOrder(ctx context.Context, o domain.Order, dest SendDestination) (VenueSendResult, error) {
	return s.sendOrder(ctx, o, dest, domain.TradingModeLive)
}

func (s *Service) sendOrder(ctx context.Context, o domain.Order, dest SendDestination, mode domain.TradingMode) (result VenueSendResult, err error) {
	var redact *strings.Replacer
	defer func() {
		err = redactTradingSend(redact, result.Send, err)
	}()
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return VenueSendResult{}, err
	}
	if o.Account, err = s.scope.Account(caller, o.Account); err != nil {
		return VenueSendResult{}, err
	}
	if err := domain.ValidateAccountID(o.Account); err != nil {
		return VenueSendResult{}, err
	}
	if err := domain.ValidateTradingRoute(dest.Route); err != nil {
		return VenueSendResult{}, err
	}
	if err := s.requireTradingRuntime(); err != nil {
		return VenueSendResult{}, err
	}
	var venueAccount string
	var connection domain.TradingConnection
	if !dest.Connection.IsZero() {
		connection, venueAccount, redact, err = s.resolveTradingConnection(ctx, o.Account, dest.Connection)
		if err != nil {
			return VenueSendResult{}, err
		}
		if connection.Mode != mode {
			return VenueSendResult{}, fmt.Errorf("trading connection mode is %s, send requires %s: %w", connection.Mode, mode, domain.ErrTradingModeMismatch)
		}
		dest.Connection = connection.ExternalID
	} else {
		destinations, err := s.ListTradingDestinations(ctx, o.Account, mode)
		if err != nil {
			return VenueSendResult{}, err
		}
		candidates := destinations[:0]
		for _, destination := range destinations {
			if destination.Enabled {
				candidates = append(candidates, destination)
			}
		}
		switch len(candidates) {
		case 0:
			return VenueSendResult{}, fmt.Errorf("trading: %w", domain.ErrNoDestination)
		case 1:
			dest.Connection, venueAccount = candidates[0].Connection, candidates[0].VenueAccount
		default:
			return VenueSendResult{}, &DestinationAmbiguousError{Candidates: candidates}
		}
		connection, err = s.tradingConnection(ctx, dest.Connection.String())
		if err != nil {
			return VenueSendResult{}, err
		}
		_, redact, err = tradingCredentialRedactor(connection)
		if err != nil {
			return VenueSendResult{}, err
		}
	}
	if dest.VenueAccount != "" && dest.VenueAccount != venueAccount {
		return VenueSendResult{}, fmt.Errorf("trading venue account differs from the binding: %w", domain.ErrForbidden)
	}
	destination := domain.TradingDestination{Connection: dest.Connection, VenueAccount: venueAccount, Route: dest.Route}
	if err := s.preCheckTradingOrder(ctx, o, destination); err != nil {
		return VenueSendResult{}, err
	}
	approval, err := s.submitOrder(ctx, o, SubmitModeHold, domain.MissingAccountReject, &destination)
	if err != nil {
		return VenueSendResult{}, err
	}
	result = VenueSendResult{Approval: approval}
	switch approval.Verdict {
	case domain.VerdictAccept:
	case domain.VerdictReject, domain.VerdictReview:
		return result, nil
	default:
		return VenueSendResult{}, fmt.Errorf("backend: unknown order verdict %q", approval.Verdict)
	}
	orderID := domain.ExternalID(approval.OrderExternalID)
	result.Send = s.sendTradingOrder(ctx, orderID, destination, redact)
	return result, nil
}

// resolveTradingConnection returns the connection, bound venue account, and
// credential redactor. Unbound connections return domain.ErrForbidden.
// The redactor is retained on binding errors so callers can redact them too.
func (s *Service) resolveTradingConnection(ctx context.Context, account domain.AccountID, connectionID domain.ExternalID) (domain.TradingConnection, string, *strings.Replacer, error) {
	connection, err := s.tradingConnection(ctx, connectionID.String())
	if err != nil {
		return domain.TradingConnection{}, "", nil, err
	}
	_, redact, err := tradingCredentialRedactor(connection)
	if err != nil {
		return connection, "", redact, err
	}
	access, err := s.node.ListTradingAccess(ctx, account)
	if err != nil {
		return connection, "", redact, err
	}
	for _, binding := range access {
		if binding.Connection == connection.ExternalID {
			return connection, binding.VenueAccount, redact, nil
		}
	}
	return connection, "", redact, fmt.Errorf("trading connection is not bound to the account: %w", domain.ErrForbidden)
}

// preCheckTradingOrder checks the order at the venue for the destination and
// returns the mapped domain error, if any. Call requireTradingRuntime first.
func (s *Service) preCheckTradingOrder(ctx context.Context, o domain.Order, destination domain.TradingDestination) error {
	if err := s.trading.PreCheck(ctx, o, destination); err != nil {
		if errors.Is(err, trading.ErrRejected) || errors.Is(err, trading.ErrUnsupported) {
			return fmt.Errorf("trading pre-check: %w: %w", err, domain.ErrInvalid)
		}
		if tradingHasDomainSentinel(err) {
			return err
		}
		return fmt.Errorf("trading pre-check: %w", err)
	}
	return nil
}

// sendTradingOrder sends an accepted order, returning its outcome and venue
// link. Call requireTradingRuntime first. On trading.ErrNotSent it calls
// CancelOrder; on a venue refusal it re-reads the order. Redact errors with
// redactTradingSend.
func (s *Service) sendTradingOrder(ctx context.Context, orderID domain.ExternalID, destination domain.TradingDestination, redact *strings.Replacer) *VenueSend {
	_, sendErr := s.trading.Send(ctx, orderID, destination)
	send := &VenueSend{Status: "acknowledged"}
	if sendErr != nil {
		send.Status, send.Error = "unknown", sendErr.Error()
		errors.As(sendErr, &send.Refusal)
		if errors.Is(sendErr, trading.ErrNotSent) {
			text := redact.Replace(sendErr.Error())
			reason := domain.NormalizeReason(redact.Replace(domain.NormalizeReason(text)))
			if _, _, cancelErr := s.CancelOrder(context.WithoutCancel(ctx), string(orderID), "0", reason); cancelErr != nil {
				send.Error = errors.Join(sendErr, cancelErr).Error()
			} else {
				send.Status, send.Error = "refused", text
			}
			return send
		} else if errors.Is(sendErr, trading.ErrRejected) || errors.Is(sendErr, trading.ErrUnsupported) {
			order, readErr := node.ReadOrderState(context.WithoutCancel(ctx), s.node, orderID)
			if readErr == nil && order.Status == domain.OrderStatusCancelled {
				send.Status = "refused"
			} else if readErr != nil {
				send.Error = errors.Join(sendErr,
					errors.New("venue refused; cancellation could not be confirmed"),
					readErr).Error()
			} else {
				send.Error = errors.Join(sendErr,
					errors.New("venue refused; cancellation is not recorded yet; runtime retries it")).Error()
			}
		}
	}
	// Send may stop waiting when ctx is cancelled while the worker still sends.
	link, found, err := s.node.GetVenueOrder(context.WithoutCancel(ctx), orderID)
	if err != nil {
		send.Status = "unknown"
		if send.Error != "" {
			send.Error += "\n"
		}
		send.Error += fmt.Errorf("trading: read venue order: %w", err).Error()
	} else if found {
		send.Order = &link
	}
	return send
}

// redactTradingSend redacts the send error text and returns an error
// preserving its cause.
func redactTradingSend(redact *strings.Replacer, send *VenueSend, err error) error {
	if redact == nil {
		return err
	}
	if err != nil {
		if text := redact.Replace(err.Error()); text != err.Error() {
			err = &redactedTradingError{text: text, cause: err}
		}
	}
	if send != nil {
		send.Error = redact.Replace(send.Error)
	}
	return err
}

func tradingHasDomainSentinel(err error) bool {
	if domain.IsSentinel(err) {
		return true
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		for _, cause := range wrapped.Unwrap() {
			if tradingHasDomainSentinel(cause) {
				return true
			}
		}
	case interface{ Unwrap() error }:
		return tradingHasDomainSentinel(wrapped.Unwrap())
	}
	return false
}

func (s *Service) tradingConnection(ctx context.Context, id string) (domain.TradingConnection, error) {
	connection, err := domain.ParseExternalID(strings.TrimSpace(id))
	if err != nil {
		return domain.TradingConnection{}, err
	}
	c, found, err := s.node.GetTradingConnection(ctx, connection)
	if err != nil {
		return domain.TradingConnection{}, err
	}
	if !found {
		return domain.TradingConnection{}, fmt.Errorf("trading connection %s: %w", connection, domain.ErrNotFound)
	}
	return c, nil
}

func (s *Service) tradingProvider(provider string) (trading.Provider, error) {
	for _, p := range s.trading.Providers() {
		if p.Type == provider {
			return p, nil
		}
	}
	return trading.Provider{}, fmt.Errorf("unknown trading provider: %w", domain.ErrInvalid)
}

func (s *Service) restartTradingLocked() error {
	if err := s.trading.Restart(); err != nil {
		return fmt.Errorf("backend: restart trading runtime after configuration was saved: %w", err)
	}
	return nil
}

func tradingAccountCheckError(operation string, connection domain.TradingConnection, cause error) error {
	// A provider can reject local settings before contacting its venue.
	var validation interface{ ValidationPointer() string }
	if errors.Is(cause, domain.ErrInvalid) && errors.As(cause, &validation) {
		message, err := redactTradingCredentials(connection, cause.Error())
		if err != nil {
			return err
		}
		return &redactedTradingError{text: message, cause: cause}
	}
	return tradingUpstreamError(operation, connection, cause)
}

func tradingUpstreamError(operation string, connection domain.TradingConnection, cause error) error {
	message, err := redactTradingCredentials(connection, cause.Error())
	if err != nil {
		return err
	}
	return fmt.Errorf("trading: %s failed: %s: %w", operation, message, domain.ErrUpstream)
}

func tradingConnectionState(id domain.ExternalID, statuses map[domain.ExternalID]trading.ConnectionStatus) (string, string) {
	status, held := statuses[id]
	if !held {
		return "stopped", ""
	}
	return string(status.State), status.Error
}

// redactTradingDiagnostics returns copies of diags, actions included, with
// redact applied to every human-readable text and action target. It never
// writes diags. No diagnostics give an empty non-nil slice.
func redactTradingDiagnostics(redact *strings.Replacer, diags []health.Diagnostic) []health.Diagnostic {
	out := make([]health.Diagnostic, 0, len(diags))
	for _, d := range diags {
		d.Title = redact.Replace(d.Title)
		d.Detail = redact.Replace(d.Detail)
		d.Remediation = redact.Replace(d.Remediation)
		d.Instrument = redact.Replace(d.Instrument)
		if len(d.Actions) > 0 {
			actions := make([]health.DiagnosticAction, 0, len(d.Actions))
			for _, a := range d.Actions {
				a.Target = redact.Replace(a.Target)
				actions = append(actions, a)
			}
			d.Actions = actions
		}
		out = append(out, d)
	}
	return out
}

type redactedTradingError struct {
	text  string
	cause error
}

func (e *redactedTradingError) Error() string { return e.text }
func (e *redactedTradingError) Unwrap() error { return e.cause }

// tradingCredentialRedactor takes its exclusions from
// TradingConnectionSettings.
func tradingCredentialRedactor(c domain.TradingConnection) (map[string]bool, *strings.Replacer, error) {
	settings := TradingConnectionSettings(c)
	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	return secret.CredentialRedactor(c.Credentials, keys...)
}

func redactTradingCredentials(c domain.TradingConnection, text string) (string, error) {
	_, redact, err := tradingCredentialRedactor(c)
	if err != nil {
		return "", err
	}
	return redact.Replace(text), nil
}
