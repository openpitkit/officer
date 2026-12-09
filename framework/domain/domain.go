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

// Package domain holds the transport-agnostic value types shared across the
// Pit Officer control plane. These types are Pit Officer's own vocabulary; they
// are deliberately independent of the OpenPit binding's param types so that the
// store, node, and backend layers never depend on cgo or the native runtime.
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// Realm-setting keys. Each key is a code constant owned by exactly one
// consumer, never client input.
const (
	// SettingKeyNoESign holds the global eSign-off flag ("0" or "1"). Signing
	// owns it and writes it only through the signing configuration, so the
	// generic realm-setting writer refuses it (ValidateSettingWriteKey).
	SettingKeyNoESign = "no_esign"
	// SettingKeySpotFundsLimitMode holds the global Spot Funds limit mode; its
	// values are the SpotFundsLimitMode wire values. An absent key means the
	// mode was never set and is SpotFundsLimitModeEnforce, the documented
	// default and the SDK's zero value. The Spot Funds limit-mode configuration
	// owns it and writes it only through its dedicated path, so the generic
	// realm-setting writer refuses it (ValidateSettingWriteKey).
	SettingKeySpotFundsLimitMode = "spot_funds_limit_mode"
)

// ValidateSettingKey returns an error wrapping ErrInvalid when key cannot name
// a realm-wide setting: the key is required.
func ValidateSettingKey(key string) error {
	if key == "" {
		return invalidField("/key", "required", fmt.Errorf("setting key is empty: %w", ErrInvalid))
	}
	return nil
}

// ValidateSettingWriteKey returns an error wrapping ErrInvalid when key cannot
// be written through the generic realm-setting writer: it must pass
// ValidateSettingKey and must not be a key reserved for its owner's dedicated
// write path. SettingKeyNoESign is reserved for the signing configuration and
// SettingKeySpotFundsLimitMode for the Spot Funds limit-mode configuration.
func ValidateSettingWriteKey(key string) error {
	if err := ValidateSettingKey(key); err != nil {
		return err
	}
	var path string
	switch key {
	case SettingKeyNoESign:
		path = "the signing configuration"
	case SettingKeySpotFundsLimitMode:
		path = "the Spot Funds limit-mode configuration"
	default:
		// Every key no owner reserves belongs to the generic writer.
		return nil
	}
	return invalidField("/key", "reserved", fmt.Errorf(
		"setting key %q is written only through %s: %w", key, path, ErrInvalid,
	))
}

var sentinelErrors []error

func registerSentinel(err error) error {
	sentinelErrors = append(sentinelErrors, err)
	return err
}

// Sentinel errors returned by all layers; callers check with errors.Is.
var (
	// ErrAuditIdentityUnavailable refuses an identity-restricted audit read
	// whose candidate records contain a target without a captured identity.
	ErrAuditIdentityUnavailable = registerSentinel(errors.New("audit target identity unavailable"))
	ErrNotFound                 = registerSentinel(errors.New("not found"))
	// ErrMarketDataNotConfigured reports that no configured price source is enabled.
	ErrMarketDataNotConfigured = registerSentinel(errors.New("no enabled market data source"))
	ErrAlreadyExists           = registerSentinel(errors.New("already exists"))
	// ErrLimitExists marks a barrier add at an occupied key (409 limit_exists).
	ErrLimitExists = registerSentinel(errors.New("limit already exists"))
	ErrInvalid     = registerSentinel(errors.New("invalid"))
	// ErrForbidden marks a request whose caller is known but not authorized for
	// the requested route or command.
	ErrForbidden = registerSentinel(errors.New("forbidden"))
	// ErrHostNotAllowed marks an HTTP request whose Host names a host the server
	// does not answer to, such as a page on a domain re-bound to its address.
	ErrHostNotAllowed = registerSentinel(errors.New("request host is not allowed"))
	// ErrOriginNotAllowed marks a state-changing HTTP request that a browser sent
	// from another origin.
	ErrOriginNotAllowed = registerSentinel(errors.New("cross-origin request is not allowed"))
	// ErrUnsupportedMediaType marks a state-changing HTTP request whose body is
	// not declared as JSON.
	ErrUnsupportedMediaType = registerSentinel(errors.New("request body must be application/json"))
	// ErrLoosening marks a request of a tighten-only caller (see
	// Caller.TightenOnly) that would loosen risk state or widen what the caller
	// may do. The concrete error names what the request would loosen.
	ErrLoosening = registerSentinel(errors.New(
		"an agent may only tighten, never loosen",
	))
	// ErrUnauthorized marks a request without accepted credentials: no token or
	// panel session, or one that is unknown or expired.
	ErrUnauthorized = registerSentinel(errors.New("missing or invalid token or session"))
	// ErrInvalidPassword marks a panel sign-in with a wrong password.
	ErrInvalidPassword = registerSentinel(errors.New("invalid password"))
	// ErrInvalidRecoveryCode marks a password recovery with a wrong or expired
	// recovery code.
	ErrInvalidRecoveryCode = registerSentinel(errors.New("invalid or expired recovery code"))
	// ErrCurrentPasswordInvalid marks a password change whose current password
	// is wrong. The session itself is valid, so it is a refusal, not a missing
	// authentication.
	ErrCurrentPasswordInvalid = registerSentinel(errors.New("current password is invalid"))
	// ErrWrongToken marks a valid token presented on a surface it was not issued
	// for. The surface layer answers with the full error text, so the wrapper
	// names the surface the token belongs to and never carries the token.
	ErrWrongToken = registerSentinel(errors.New("token issued for another surface"))
	// ErrTooManyAttempts marks a credential check refused because too many
	// recent attempts failed.
	ErrTooManyAttempts = registerSentinel(errors.New("too many attempts"))
	// ErrSetupRequired marks a request refused because first-run setup has not
	// been completed.
	ErrSetupRequired = registerSentinel(errors.New( //nolint:staticcheck // ST1005: client-facing text from the first-run contract.
		"Pit Officer is not set up yet. Open the panel in a browser on this computer and finish the first-run setup.",
	))
	// ErrSetupComplete marks a first-run setup operation refused because setup
	// has already completed.
	ErrSetupComplete = registerSentinel(errors.New("first-run setup is already complete"))
	// ErrTooLarge marks an input that exceeds a hard server-side size limit.
	// HTTP surfaces map it to 413 so callers can split bulk payloads instead of
	// retrying the same request.
	ErrTooLarge = registerSentinel(errors.New("too large"))
	// ErrConflict marks an operation that cannot proceed because the target is
	// already in a terminal or incompatible state. The surface layer maps it to
	// an HTTP 409.
	ErrConflict = registerSentinel(errors.New("conflict"))
	// ErrCurrencyValuedLimit identifies a currency change blocked by an armed
	// currency-denominated limit, independently of balances.
	ErrCurrencyValuedLimit = registerSentinel(errors.New("currency-valued limit prevents currency change"))
	// ErrExecutionReportRequired marks an order whose recorded execution-report
	// activity makes an inferred lifecycle shortcut unsafe. The caller must submit
	// a complete execution report instead.
	ErrExecutionReportRequired = registerSentinel(errors.New(
		"order has execution-report activity; submit an explicit execution report",
	))
	// ErrVenueOrderManaged refuses operator-driven venue order lifecycle changes.
	ErrVenueOrderManaged = registerSentinel(errors.New(
		"the order is managed by its trading venue",
	))
	// ErrApprovalRequired marks a confirm or cancel shortcut on an order that
	// carries no verifiable signed hold-mode accept approval recorded by Officer:
	// a drop-copy order, pre-trade reject, immediate-mode order, or a recorded
	// approval that fails verification.
	ErrApprovalRequired = registerSentinel(errors.New(
		"order has no verifiable signed hold approval recorded by Officer",
	))
	// ErrHasDependents marks a delete that would cascade-delete dependent rows
	// without an explicit force flag. The concrete error carries the blockers.
	ErrHasDependents = registerSentinel(errors.New("has dependents"))
	// ErrAccountMissing marks a request that named an account code Officer does
	// not know and asked to reject rather than create it (see
	// MissingAccountPolicy). It is deliberately not an ErrNotFound: the account
	// is a request parameter the same call could have created, not an addressed
	// resource that turned out to be absent. The concrete error carries the code.
	ErrAccountMissing = registerSentinel(errors.New("account does not exist"))
	// ErrAssetMissing marks a request that named an asset code Officer does not
	// know where Officer never creates the asset on its own. Like
	// ErrAccountMissing it is not an ErrNotFound: the asset is a request
	// parameter, not the addressed resource. The concrete error carries the code.
	ErrAssetMissing = registerSentinel(errors.New("asset does not exist"))
	// ErrPnlBoundCurrencyMismatch marks an account P&L bound whose currency
	// differs from the account's effective currency or cannot be resolved.
	ErrPnlBoundCurrencyMismatch = registerSentinel(errors.New("P&L bound currency differs from the account's currency"))
	// ErrAccountsNotManaged marks a request to change the account set itself -
	// its accounts or its account groups - in a composition that does not let
	// clients change it. The surface layer maps it to an HTTP 409.
	ErrAccountsNotManaged = registerSentinel(errors.New("accounts and groups are not managed by clients"))
	// ErrTerminalOrder marks the remaining Officer safety net for terminal
	// orders; callers can bypass it with force and route straight to the engine.
	ErrTerminalOrder = registerSentinel(errors.New("order in terminal status"))
	// ErrNonReleaseArchive refuses disposable non-release data in a release build.
	ErrNonReleaseArchive = registerSentinel(errors.New(
		"this archive was exported by a non-release (edge, dev or local) build " +
			"of Officer; a release build does not restore it; its data is " +
			"disposable and restores only into a non-release build",
	))
	// ErrNonReleaseConfirmation requires panel confirmation before enabling
	// trading against disposable non-release data.
	ErrNonReleaseConfirmation = registerSentinel(errors.New(
		"this is a non-release (edge, dev or local) build of Officer; " +
			"it enables a trading connection only after the operator confirms " +
			"it in the panel, because its data is disposable and the build " +
			"may corrupt it",
	))
	// ErrTradingModeMismatch marks a send whose mode differs from its connection.
	ErrTradingModeMismatch = registerSentinel(errors.New("trading mode mismatch"))
	// ErrDestinationAmbiguous requires an explicit connection for the send.
	ErrDestinationAmbiguous = registerSentinel(errors.New("several destinations; name one"))
	// ErrNoDestination marks an account without an eligible send destination.
	ErrNoDestination = registerSentinel(errors.New("no destination for the account in this mode"))
	// ErrFeeAccountRequired prevents ambiguous attribution of unlinked fees.
	ErrFeeAccountRequired = registerSentinel(errors.New("the connection's fee account must be set: the venue's fees cannot be split between Officer accounts"))
	// ErrNoChange marks a successful engine command that produced no account
	// modifications for Officer to persist.
	ErrNoChange = registerSentinel(errors.New("no change"))
	// ErrNotImplemented marks an operation that needs an engine SDK capability
	// that is not available yet and cannot be represented as a full engine
	// rebuild from persisted state.
	ErrNotImplemented = registerSentinel(errors.New("not implemented"))
	// ErrEngineRestarting marks a short administrative restart window where the
	// live engine is being rebuilt from persisted state. Mutating surfaces reject
	// new requests during that window instead of queuing work behind the restart.
	ErrEngineRestarting = registerSentinel(errors.New("engine restarting"))
	// ErrUpstream marks a failure to reach or get a usable answer from an
	// external provider (e.g. a market-data REST call returning 403/429 or
	// timing out). It is an expected operational condition, not a server bug, so
	// handlers surface it as a 502 with a plain message instead of a 500
	// "unhandled internal error".
	ErrUpstream = registerSentinel(errors.New("upstream provider error"))
)

// IsSentinel reports whether err is one of the domain sentinel values.
// It compares identity and does not inspect wrapped causes.
func IsSentinel(err error) bool {
	for _, sentinel := range sentinelErrors {
		if err == sentinel {
			return true
		}
	}
	return false
}

// internalError is terminal so its domain causes cannot be reclassified as
// caller errors. A custom Is cannot stop errors.Is from unwrapping after it
// returns false, so this type deliberately has no Unwrap or As method.
type internalError struct {
	err error
}

func (e internalError) Error() string {
	return e.err.Error()
}

func (e internalError) Is(target error) bool {
	if IsSentinel(target) {
		return false
	}
	return errors.Is(e.err, target)
}

// Internal returns nil for nil and returns an error it previously returned
// unchanged. Otherwise it wraps err so errors.Is returns false for domain
// sentinels and delegates other matches to errors.Is on err. errors.As and
// errors.Unwrap cannot see through the wrapper.
func Internal(err error) error {
	if err == nil {
		return nil
	}
	switch err.(type) {
	case internalError:
		return err
	default:
		return internalError{err: err}
	}
}

// DependentCount names one dependent row kind that blocks a destructive delete.
type DependentCount struct {
	Kind  string
	Count int
}

// HasDependentsError carries the blockers for a destructive delete.
type HasDependentsError struct {
	Dependents []DependentCount
}

// CurrencyChangeBlockedError carries the target whose currency cannot change
// while its current economic state is non-empty.
type CurrencyChangeBlockedError struct {
	Scope    LimitScope
	TargetID string
	Cause    error
	Reasons  []CurrencyChangeReason
}

// CurrencyChangeReason identifies a fact observed by the currency-change guard.
// Decimal values are exact stored strings. Order is an external order ID;
// scope, group, axis and mode identify a P&L limit without exposing database IDs.
type CurrencyChangeReason struct {
	Account    AccountID  `json:"account"`
	Kind       string     `json:"kind"`
	Asset      string     `json:"asset,omitempty"`
	Value      string     `json:"value,omitempty"`
	Order      string     `json:"order,omitempty"`
	Status     string     `json:"status,omitempty"`
	Scope      LimitScope `json:"scope,omitempty"`
	Group      string     `json:"group,omitempty"`
	Axis       string     `json:"axis,omitempty"`
	Mode       RuleMode   `json:"mode,omitempty"`
	Currency   string     `json:"currency,omitempty"`
	LowerBound string     `json:"lowerBound,omitempty"`
	UpperBound string     `json:"upperBound,omitempty"`
}

// Error returns the guard's human-readable explanation.
func (e CurrencyChangeBlockedError) Error() string { return e.Cause.Error() }

// Unwrap preserves the generic conflict contract for non-HTTP callers.
func (e CurrencyChangeBlockedError) Unwrap() error { return e.Cause }

// NewCurrencyChangeBlockedError creates a structured currency guard error.
func NewCurrencyChangeBlockedError(
	scope LimitScope, targetID string, cause error,
) error {
	var details interface {
		CurrencyChangeReasons() []CurrencyChangeReason
	}
	var reasons []CurrencyChangeReason
	if errors.As(cause, &details) {
		reasons = details.CurrencyChangeReasons()
	}
	return CurrencyChangeBlockedError{
		Scope:    scope,
		TargetID: targetID,
		Cause:    cause,
		Reasons:  reasons,
	}
}

// Error returns the stable delete-policy error text.
func (e HasDependentsError) Error() string { return ErrHasDependents.Error() }

// Unwrap lets callers match the typed error with errors.Is.
func (e HasDependentsError) Unwrap() error { return ErrHasDependents }

// NewHasDependentsError creates a typed delete-policy error.
func NewHasDependentsError(dependents []DependentCount) error {
	return HasDependentsError{Dependents: dependents}
}

// AccountMissingError carries the account code a rejecting request named, so a
// surface can report it as a structured field instead of parsing the message.
type AccountMissingError struct {
	Account AccountID
}

// Error names the account the request could not resolve.
func (e AccountMissingError) Error() string {
	return fmt.Sprintf("account %q does not exist", e.Account)
}

// Unwrap lets callers match the typed error with errors.Is.
func (e AccountMissingError) Unwrap() error { return ErrAccountMissing }

// NewAccountMissingError creates a typed missing-account error.
func NewAccountMissingError(account AccountID) error {
	return AccountMissingError{Account: account}
}

// AssetMissingError carries the asset code a request named and Officer does
// not know, so a surface can report it as a structured field instead of
// parsing the message.
type AssetMissingError struct {
	Asset string
}

// Error names the asset the request could not resolve.
func (e AssetMissingError) Error() string {
	return fmt.Sprintf("asset %q does not exist", e.Asset)
}

// Unwrap lets callers match the typed error with errors.Is.
func (e AssetMissingError) Unwrap() error { return ErrAssetMissing }

// NewAssetMissingError creates a typed missing-asset error.
func NewAssetMissingError(asset string) error {
	return AssetMissingError{Asset: asset}
}

// PnlBoundCurrencyMismatchError carries the account and currencies of a
// refused account-scoped P&L bound.
type PnlBoundCurrencyMismatchError struct {
	Account         AccountID
	AccountCurrency string
	BoundCurrency   string
}

// Error names the conflicting currencies or the missing account currency.
func (e PnlBoundCurrencyMismatchError) Error() string {
	if e.AccountCurrency == "" {
		return fmt.Sprintf("account %q has no currency: set one on the account, its group or the default group before setting a P&L bound", e.Account)
	}
	return fmt.Sprintf("P&L bound currency %q differs from account %q currency %q", e.BoundCurrency, e.Account, e.AccountCurrency)
}

// Unwrap lets callers match the typed error with errors.Is.
func (e PnlBoundCurrencyMismatchError) Unwrap() error { return ErrPnlBoundCurrencyMismatch }

// NewPnlBoundCurrencyMismatchError creates a typed P&L bound currency error.
func NewPnlBoundCurrencyMismatchError(account AccountID, accountCurrency, boundCurrency string) error {
	return PnlBoundCurrencyMismatchError{
		Account: account, AccountCurrency: accountCurrency, BoundCurrency: boundCurrency,
	}
}

// MissingAccountPolicy is the caller's explicit choice for a request that names
// an account code Officer does not know yet. Officer can register the account on
// the spot, which is what an integration bootstrapping itself wants, or refuse
// the request, which is what an operator guarding against a typo wants. Neither
// is safe as a silent default, so every mutation that supports on-demand
// account registration makes the choice explicit.
type MissingAccountPolicy string

// MissingAssetPolicy is the registration decision for an asset named by a write.
type MissingAssetPolicy string

const (
	// MissingAssetCreate authorizes registering the asset with an audit entry.
	MissingAssetCreate MissingAssetPolicy = "create"
	// MissingAssetReject requires an existing asset.
	MissingAssetReject MissingAssetPolicy = "reject"
)

// ValidateFor requires an explicit policy whenever the operation names an asset.
func (p MissingAssetPolicy) ValidateFor(asset string) error {
	switch p {
	case MissingAssetCreate, MissingAssetReject:
		return nil
	case "":
		if asset == "" {
			return nil
		}
		return invalidField("/missingAsset", "required", fmt.Errorf("missingAsset is required: %w", ErrInvalid))
	default:
		return invalidField("/missingAsset", "unsupported_value",
			fmt.Errorf("missingAsset %q must be %q or %q: %w", p, MissingAssetCreate, MissingAssetReject, ErrInvalid))
	}
}

const (
	// MissingAccountCreate registers the named account with default settings (no
	// group, no currency) before the request is applied.
	MissingAccountCreate MissingAccountPolicy = "create"
	// MissingAccountReject fails the request with ErrAccountMissing when the
	// named account does not exist.
	MissingAccountReject MissingAccountPolicy = "reject"
)

// ValidateMissingAccountPolicy returns an error wrapping ErrInvalid when policy
// is empty or is not a recognised MissingAccountPolicy value.
func ValidateMissingAccountPolicy(policy MissingAccountPolicy) error {
	switch policy {
	case MissingAccountCreate, MissingAccountReject:
		return nil
	case "":
		return invalidField("/missingAccount", "required", fmt.Errorf("missingAccount is required: %w", ErrInvalid))
	default:
		return invalidField(
			"/missingAccount", "unsupported_value",
			fmt.Errorf(
				"missingAccount %q must be %q or %q: %w",
				string(policy), MissingAccountCreate, MissingAccountReject, ErrInvalid,
			),
		)
	}
}

// ParseMissingAccountPolicy validates a wire value of the missingAccount request
// parameter and returns the typed policy.
func ParseMissingAccountPolicy(value string) (MissingAccountPolicy, error) {
	policy := MissingAccountPolicy(value)
	if err := ValidateMissingAccountPolicy(policy); err != nil {
		return "", err
	}
	return policy, nil
}

// ValidateDropCopyMissingAccountPolicy enforces the drop-copy exception: a
// report describes an execution that already happened, so an unknown account
// must be registered rather than used to reject the report.
func ValidateDropCopyMissingAccountPolicy(policy MissingAccountPolicy) error {
	if err := ValidateMissingAccountPolicy(policy); err != nil {
		return err
	}
	if policy != MissingAccountCreate {
		return invalidField(
			"/missingAccount", "unsupported_value",
			fmt.Errorf(
				"drop-copy reports an execution that already happened and cannot reject a missing account; use missingAccount=%s: %w",
				MissingAccountCreate, ErrInvalid,
			),
		)
	}
	return nil
}

// Policy identifiers.
const (
	PolicyRateLimit                    = "rate_limit"
	PolicyOrderSizeLimit               = "order_size_limit"
	PolicyPositionLimit                = "position_limit"
	PolicySpotFundsPnlBoundsKillSwitch = "spot_funds_pnl_bounds_kill_switch"
	// PolicySpotFundsUnrealizedPnlBoundsKillSwitch bounds the account's
	// unrealized P&L at current prices; see SpotFundsPnlAxisUnrealized.
	PolicySpotFundsUnrealizedPnlBoundsKillSwitch = "spot_funds_unrealized_pnl_bounds_kill_switch"
	// PolicySpotFundsTotalPnlBoundsKillSwitch bounds the account's realized
	// plus unrealized P&L; see SpotFundsPnlAxisTotal.
	PolicySpotFundsTotalPnlBoundsKillSwitch = "spot_funds_total_pnl_bounds_kill_switch"
	// PolicySpotFundsLimitMode is an Officer-level meta-policy, not an engine
	// (SDK) policy: it tells Officer whether Spot Funds checks the funds limit.
	// Its one global value is the SpotFundsLimitMode stored under
	// SettingKeySpotFundsLimitMode; no stored value means
	// SpotFundsLimitModeEnforce.
	PolicySpotFundsLimitMode = "spot_funds_limit_mode"
)

// Scope identifiers.
const (
	ScopeBroker                 LimitScope = "broker"
	ScopeGlobal                 LimitScope = "global"
	ScopeAsset                  LimitScope = "asset"
	ScopeAccount                LimitScope = "account"
	ScopeAccountGroup           LimitScope = "account_group"
	ScopeAccountAsset           LimitScope = "account_asset"
	ScopeUnderlyingAsset        LimitScope = "underlying_asset"
	ScopeSettlementAsset        LimitScope = "settlement_asset"
	ScopeAccountUnderlyingAsset LimitScope = "account_underlying_asset"
	ScopeAccountSettlementAsset LimitScope = "account_settlement_asset"
)

// Kind identifiers.
const (
	KindMaxOrders   = "max_orders"
	KindWindow      = "window"
	KindMaxQuantity = "max_quantity"
	KindMaxNotional = "max_notional"
	KindLowerBound  = "lower_bound"
	KindUpperBound  = "upper_bound"
)

// AccountID is the operator-chosen account code: the human handle a dictionary
// account is addressed by. It is unique per realm and does not leak record
// counts the way an autoincrement would. The engine id and the internal
// surrogate key are separate and never travel as this code.
type AccountID string

// String returns the raw account code.
func (id AccountID) String() string { return string(id) }

// AccountRestriction is the mandatory account restriction of a list. The zero
// value restricts nothing; a non-empty Account restricts rows to that account,
// plus rows with no account when IncludeUnowned.
type AccountRestriction struct {
	// Account is the account rows are restricted to; empty restricts nothing.
	Account AccountID
	// IncludeUnowned also keeps the rows that belong to no account. It applies
	// only with a non-empty Account.
	IncludeUnowned bool
	// Selection restricts by immutable identities. Nil preserves the legacy
	// contract; a non-nil empty selection allows no accounts. Its slices are
	// immutable for the lifetime of the restriction.
	Selection *AccountSelection `json:",omitempty"`
}

// AccountStatus describes engine membership independently of blocking.
type AccountStatus string

const (
	AccountStatusActive   AccountStatus = "active"
	AccountStatusArchived AccountStatus = "archived"
)

// ValidateAccountStatus checks the exact wire value.
func ValidateAccountStatus(status AccountStatus) error {
	if status != AccountStatusActive && status != AccountStatusArchived {
		return fmt.Errorf("status must be active or archived: %w", ErrInvalid)
	}
	return nil
}

// Status reports the administrative state independently of the risk block.
func (a Account) Status() AccountStatus {
	if a.Archived {
		return AccountStatusArchived
	}
	return AccountStatusActive
}

// RequireActive rejects runtime operations on an account outside the engine.
func (a Account) RequireActive() error {
	if a.Archived {
		return fmt.Errorf("account %q is archived: %w", a.Code, ErrConflict)
	}
	return nil
}

// Account is the control-plane view of an engine account: a dictionary entity
// addressed by its public Code, displayed under a mutable Title, and run on the
// engine under EngineAccountID. The surrogate key never appears here.
type Account struct {
	// Code is the operator-chosen account code, unique per realm.
	Code AccountID
	// Title is the mutable human-readable display name; may be empty.
	Title string
	// Pnl is the latest SpotFunds account-currency P&L snapshot. It is empty
	// whenever the account has no P&L value: while PnlHaltReason is set, because
	// a halted accumulator has no numeric value, and on an account the engine has
	// not reported on yet. Empty is the absence of a value, never zero. Its
	// currency is EffectiveCurrency and is deliberately not repeated here.
	Pnl string
	// PnlHaltReason explains why the engine could not calculate account P&L on
	// its latest reported operation. Empty means the latest P&L is authoritative.
	PnlHaltReason PnlHaltReason
	// Currency is the account-level realized P&L currency asset code. Empty
	// means the account inherits from its group, then from the reserved default
	// group, and finally disables realized P&L tracking when all tiers are empty.
	Currency string
	// EffectiveCurrency is the displayed currency after resolving the account,
	// account-group, and reserved default-group tiers. Empty means no tier is set.
	EffectiveCurrency string
	// CurrencyOrigin names the tier that supplied EffectiveCurrency: "account",
	// "group", "default", or empty when no tier is set.
	CurrencyOrigin string
	// GroupCurrency is the currency set on GroupCode, when any.
	GroupCurrency string
	// DefaultCurrency is the currency set on the reserved default group, when any.
	DefaultCurrency string
	// GroupCode links the account to its group by the group's public code;
	// empty means the account belongs to no group. The store resolves it to the
	// group's surrogate key; the engine group id is derived from the group.
	GroupCode string
	// Notes is a free-form reference string. Never forwarded to the engine.
	// Max 4096 bytes; validated by ValidateNotes.
	Notes string
	// BlockReason is the human-readable reason the account was blocked.
	// Empty when the account is not blocked.
	BlockReason string
	// BlockPolicy is the engine policy that produced the account block. It is
	// empty for operator-authored blocks and while the account is not blocked.
	BlockPolicy string
	// BlockCode is the stable reject code that produced the account block. It is
	// empty for operator-authored blocks and while the account is not blocked.
	BlockCode string
	// BlockDetails is the engine's case-specific block detail. It is empty for
	// operator-authored blocks and while the account is not blocked.
	BlockDetails string
	// Archived keeps this account in history and out of the running engine.
	Archived bool
	// EngineAccountID is the integer id the engine runs this account on: the
	// account row's surrogate id. It is internal and never serialized on the wire
	// (json:"-"); zero means unassigned. The engine layer consumes it on read
	// paths, but it is never a public handle.
	EngineAccountID EngineAccountID `json:"-"`
	// Blocked reports whether the account is currently kill-switched.
	Blocked bool
}

const (
	// CurrencyOriginAccount means the account tier supplied the effective currency.
	CurrencyOriginAccount = "account"
	// CurrencyOriginGroup means the account group tier supplied the effective
	// currency.
	CurrencyOriginGroup = "group"
	// CurrencyOriginDefault means the reserved default group supplied the
	// effective currency.
	CurrencyOriginDefault = "default"
)

// ResolveCurrencyCascade resolves the three account-currency tiers.
func ResolveCurrencyCascade(
	accountCurrency string,
	groupCurrency string,
	defaultCurrency string,
) (string, string) {
	switch {
	case accountCurrency != "":
		return accountCurrency, CurrencyOriginAccount
	case groupCurrency != "":
		return groupCurrency, CurrencyOriginGroup
	case defaultCurrency != "":
		return defaultCurrency, CurrencyOriginDefault
	default:
		return "", ""
	}
}

// AuditAction classifies a control-plane action recorded in the audit trail.
type AuditAction string

const (
	AuditActionAlertDelivery AuditAction = "alert_delivery"
	AuditActionResolveAlert  AuditAction = "resolve_alert"
)

const (
	AuditActionHydrate                    AuditAction = "hydrate"
	AuditActionCreateAsset                AuditAction = "create_asset"
	AuditActionUpdateAsset                AuditAction = "update_asset"
	AuditActionDeleteAsset                AuditAction = "delete_asset"
	AuditActionCreateAccount              AuditAction = "create_account"
	AuditActionUpdateAccount              AuditAction = "update_account"
	AuditActionDeleteAccount              AuditAction = "delete_account"
	AuditActionBlock                      AuditAction = "block"
	AuditActionUnblock                    AuditAction = "unblock"
	AuditActionSetLimit                   AuditAction = "set_limit"
	AuditActionDeleteLimit                AuditAction = "delete_limit"
	AuditActionSetGroupNotes              AuditAction = "set_group_notes"
	AuditActionBlockGroup                 AuditAction = "block_group"
	AuditActionUnblockGroup               AuditAction = "unblock_group"
	AuditActionSetNotes                   AuditAction = "set_notes"
	AuditActionSetGroup                   AuditAction = "set_group"
	AuditActionSetAccountCurrency         AuditAction = "set_account_currency"
	AuditActionResetAccountPnl            AuditAction = "reset_account_pnl"
	AuditActionSetGroupCurrency           AuditAction = "set_group_currency"
	AuditActionAdjustment                 AuditAction = "adjustment"
	AuditActionCreateGroup                AuditAction = "create_group"
	AuditActionUpdateGroup                AuditAction = "update_group"
	AuditActionDeleteGroup                AuditAction = "delete_group"
	AuditActionCreateAssetClass           AuditAction = "create_asset_class"
	AuditActionUpdateAssetClass           AuditAction = "update_asset_class"
	AuditActionDeleteAssetClass           AuditAction = "delete_asset_class"
	AuditActionSubmitOrder                AuditAction = "submit_order"
	AuditActionSubmitDropCopy             AuditAction = "submit_drop_copy_order"
	AuditActionExecutionReport            AuditAction = "execution_report"
	AuditActionSetMcpAccess               AuditAction = "set_mcp_access"
	AuditActionSetSetting                 AuditAction = "set_setting"
	AuditActionSetMarketData              AuditAction = "set_market_data"
	AuditActionSetTrading                 AuditAction = "set_trading"
	AuditActionVenueFeeSkipped            AuditAction = "venue_fee_skipped"
	AuditActionExportBackup               AuditAction = "export_backup"
	AuditActionRestoreBackup              AuditAction = "restore_backup"
	AuditActionExportBusinessCSV          AuditAction = "export_business_csv"
	AuditActionResetDatabase              AuditAction = "reset_database"
	AuditActionDownloadPreMigrationBackup AuditAction = "download_pre_migration_backup"
	AuditActionDeletePreMigrationBackup   AuditAction = "delete_pre_migration_backup"
	AuditActionRestartService             AuditAction = "restart_service"
	AuditActionStopService                AuditAction = "stop_service"

	// Signing-key lifecycle.
	AuditActionGenerateSigningKey AuditAction = "generate_signing_key"
	AuditActionImportSigningKey   AuditAction = "import_signing_key"
	AuditActionSetSigningConfig   AuditAction = "set_signing_config"

	// Signed approval lifecycle.
	AuditActionApprovalIssued     AuditAction = "approval_issued"
	AuditActionApprovalFailed     AuditAction = "approval_failed"
	AuditActionApprovalConfirmed  AuditAction = "approval_confirmed"
	AuditActionApprovalCancelled  AuditAction = "approval_cancelled"
	AuditActionConfirmOrderReview AuditAction = "confirm_order_review"
	AuditActionCancelOrderReview  AuditAction = "cancel_order_review"
	AuditActionForceOrderReview   AuditAction = "force_order_review"

	// Access control.
	AuditActionSetAccessMode      AuditAction = "set_access_mode"
	AuditActionIssueAccessToken   AuditAction = "issue_access_token"
	AuditActionSetPanelPassword   AuditAction = "set_panel_password"
	AuditActionIssueRecoveryCode  AuditAction = "issue_recovery_code"
	AuditActionUseRecoveryCode    AuditAction = "use_recovery_code"
	AuditActionSaveRole           AuditAction = "save_role"
	AuditActionSetPrincipalAccess AuditAction = "set_principal_access"
	AuditActionSetPrincipalState  AuditAction = "set_principal_state"
	AuditActionRemovePrincipal    AuditAction = "remove_principal"
)

// AuditCategory groups audit actions by operator relevance. Trading actions are
// the high-volume order/fill stream; control actions are everything else
// (account administration, limits, blocks, keys, backups), which an operator
// usually wants to read without trading noise.
type AuditCategory string

const (
	// AuditCategoryControl is the control-plane administration stream.
	AuditCategoryControl AuditCategory = "control"
	// AuditCategoryTrading is the high-volume order/execution stream.
	AuditCategoryTrading AuditCategory = "trading"
)

// Category classifies an audit action. Order submissions and execution reports
// are trading activity; every other action is control-plane.
func (a AuditAction) Category() AuditCategory {
	switch a {
	case AuditActionSubmitOrder, AuditActionSubmitDropCopy, AuditActionExecutionReport:
		return AuditCategoryTrading
	case AuditActionConfirmOrderReview, AuditActionCancelOrderReview, AuditActionForceOrderReview:
		return AuditCategoryControl
	default:
		return AuditCategoryControl
	}
}

// AllAuditActions returns every audit action constant, control actions first.
// It is the source of truth for the audit filter catalogue; new actions must be
// added here so the default control-only listing keeps excluding trading noise.
func AllAuditActions() []AuditAction {
	return []AuditAction{
		AuditActionAlertDelivery,
		AuditActionResolveAlert,
		AuditActionHydrate,
		AuditActionCreateAsset,
		AuditActionUpdateAsset,
		AuditActionDeleteAsset,
		AuditActionCreateAccount,
		AuditActionUpdateAccount,
		AuditActionDeleteAccount,
		AuditActionBlock,
		AuditActionUnblock,
		AuditActionSetLimit,
		AuditActionDeleteLimit,
		AuditActionSetGroupNotes,
		AuditActionBlockGroup,
		AuditActionUnblockGroup,
		AuditActionSetNotes,
		AuditActionSetGroup,
		AuditActionSetAccountCurrency,
		AuditActionResetAccountPnl,
		AuditActionSetGroupCurrency,
		AuditActionAdjustment,
		AuditActionCreateGroup,
		AuditActionUpdateGroup,
		AuditActionDeleteGroup,
		AuditActionCreateAssetClass,
		AuditActionUpdateAssetClass,
		AuditActionDeleteAssetClass,
		AuditActionSetMcpAccess,
		AuditActionSetSetting,
		AuditActionSetMarketData,
		AuditActionSetTrading,
		AuditActionVenueFeeSkipped,
		AuditActionExportBackup,
		AuditActionRestoreBackup,
		AuditActionExportBusinessCSV,
		AuditActionResetDatabase,
		AuditActionDownloadPreMigrationBackup,
		AuditActionDeletePreMigrationBackup,
		AuditActionRestartService,
		AuditActionStopService,
		AuditActionGenerateSigningKey,
		AuditActionImportSigningKey,
		AuditActionSetSigningConfig,
		AuditActionApprovalIssued,
		AuditActionApprovalFailed,
		AuditActionApprovalConfirmed,
		AuditActionApprovalCancelled,
		AuditActionConfirmOrderReview,
		AuditActionCancelOrderReview,
		AuditActionForceOrderReview,
		AuditActionSetAccessMode,
		AuditActionIssueAccessToken,
		AuditActionSetPanelPassword,
		AuditActionIssueRecoveryCode,
		AuditActionUseRecoveryCode,
		AuditActionSaveRole,
		AuditActionSetPrincipalAccess,
		AuditActionSetPrincipalState,
		AuditActionRemovePrincipal,
		AuditActionSubmitOrder,
		AuditActionSubmitDropCopy,
		AuditActionExecutionReport,
	}
}

// ValidateAuditDecision enforces the metadata contract for order-decision audit
// rows. Submit actions require an order id and an accept, reject or review
// verdict. confirm_order_review requires an order id and an accept or reject
// verdict, with a reject code allowed only for reject. Other actions must not
// carry decision metadata.
func ValidateAuditDecision(
	action AuditAction, orderID string, verdict Verdict, rejectCode string,
) error {
	decisionAction := action == AuditActionSubmitOrder ||
		action == AuditActionSubmitDropCopy || action == AuditActionConfirmOrderReview
	if !decisionAction {
		if orderID != "" || verdict != "" || rejectCode != "" {
			return fmt.Errorf(
				"store: audit action %q has decision metadata: %w",
				action,
				ErrInvalid,
			)
		}
		return nil
	}
	if orderID == "" {
		return fmt.Errorf(
			"store: audit action %q decision order id is required: %w",
			action,
			ErrInvalid,
		)
	}
	switch verdict {
	case VerdictAccept:
		if rejectCode != "" {
			return fmt.Errorf(
				"store: audit action %q accept verdict has reject code: %w",
				action,
				ErrInvalid,
			)
		}
	case VerdictReject:
	case VerdictReview:
		if action == AuditActionConfirmOrderReview {
			return fmt.Errorf("store: audit action %q refuses review verdict: %w", action, ErrInvalid)
		}
	default:
		return fmt.Errorf(
			"store: audit action %q decision verdict %q is invalid: %w",
			action,
			verdict,
			ErrInvalid,
		)
	}
	return nil
}

// AuditActionsByCategory returns every audit action in the given category,
// in the canonical order of AllAuditActions.
func AuditActionsByCategory(category AuditCategory) []AuditAction {
	var out []AuditAction
	for _, action := range AllAuditActions() {
		if action.Category() == category {
			out = append(out, action)
		}
	}
	return out
}

// AuditActionsForCategory resolves a category query value to an action
// include-set. "" and "control" select the control plane; "trading" selects the
// trading stream; "all" disables the action filter (nil). known is false for any
// other value, so callers can choose to reject or default it. A nil action slice
// means no filter (all actions).
func AuditActionsForCategory(category string) (actions []AuditAction, known bool) {
	switch category {
	case "", string(AuditCategoryControl):
		return AuditActionsByCategory(AuditCategoryControl), true
	case string(AuditCategoryTrading):
		return AuditActionsByCategory(AuditCategoryTrading), true
	case "all":
		return nil, true
	default:
		return nil, false
	}
}

// AuditFilter narrows an audit listing. A zero value disables every filter and
// matches all rows: an empty Account or Source matches any, and a nil/empty
// Actions matches any action; otherwise only the listed actions are returned.
type AuditFilter struct {
	Account AccountID
	Source  Source
	Actions []AuditAction

	// Restriction is the listing's mandatory account restriction, applied in
	// the query with the filters above before count bounds the rows. It
	// matches the account snapshot; with IncludeUnowned it also keeps the rows
	// recorded with no account. The zero value restricts nothing. The control
	// plane sets it from its account scope and replaces any value the caller
	// supplies.
	Restriction AccountRestriction
}

// AuditRow is the persisted, immutable record of a single control-plane action.
// It is a machine record: its public handle is ExternalID, the surrogate key
// never appears here. Account and Actor are immutable snapshot strings, so
// deleting the dictionaries they named does not mutate audit history.
type AuditRow struct {
	// OrderID is the opaque public order handle for a trading decision.
	// It is empty for actions that do not describe an order decision.
	OrderID string
	// Verdict is accept, reject or review for a decision, empty otherwise.
	Verdict Verdict
	// RejectCode is the primary engine reject code; empty for accepted decisions.
	RejectCode string
	// At is the wall-clock time the action was recorded, in UTC.
	At time.Time
	// ExternalID is the opaque public handle of this audit row.
	ExternalID ExternalID
	// Actor is the code of the principal who initiated the action; empty when
	// the action was system-initiated.
	Actor string
	// ActorTitle is the actor title captured when the row was written.
	ActorTitle string
	// Action is the category of the recorded action.
	Action AuditAction
	// Account is the code of the account the action targeted; empty when none.
	Account AccountID
	// AccountTitle is the account title captured when the row was written.
	AccountTitle string
	// Asset is the code of the asset the action targeted; empty when none.
	Asset string
	// Group is the code of the account group the action targeted; empty when
	// none. It is a structured snapshot so a reader selects a group's rows by
	// identity instead of matching the free-form detail text.
	Group string
	// Detail is the description of the action: its template code and values
	// and the English text written with them.
	Detail AuditDetail
	// Source is the channel through which the action was initiated.
	Source Source
}

// OrderProbe carries the submit-order inputs for a non-mutating order check.
// It mirrors the SubmitOrder request fields exactly; the engine runs the same
// pre-trade pipeline as a dry-run, mutating nothing. All monetary/size values
// are exact decimal strings.
type OrderProbe struct {
	// Account is the account the order would be placed for.
	Account AccountID
	// BaseAsset is the asset that would be bought or sold.
	BaseAsset string
	// QuoteAsset is the asset used for pricing.
	QuoteAsset string
	// AmountValue is the size of the order (exact decimal string).
	AmountValue string
	// Price is the limit price (exact decimal string); empty means
	// market/unpriced.
	Price string
	// Side is buy or sell.
	Side OrderSide
	// AmountKind distinguishes quantity-based from volume-based sizing.
	AmountKind OrderAmountKind
}

// CheckResult is the outcome of a non-mutating order check (pre-trade dry-run).
// On pass WouldLockPrice holds the settlement price the engine would lock at reservation
// time; on reject Rejects holds the structured engine rejects and WouldBlock,
// when non-nil, is the account block the engine would record.
type CheckResult struct {
	// Verdict is the engine decision for this preview.
	Verdict Verdict
	// WouldBlock is the account block the engine would record; nil when none.
	WouldBlock *AccountBlock
	// Rejects are the engine pre-trade rejects; empty when the check passed.
	Rejects []OrderReject
	// Reviews are the engine's ordered operator-review marks.
	Reviews []ReviewMark
	// WouldLockPrice is the settlement lock price (exact decimal string); empty
	// when nothing would be locked.
	WouldLockPrice string
	// Passed reports that pre-trade produced no rejects; reviews may remain.
	Passed bool
	// Held reports whether submission with this review verdict would hold funds.
	Held bool
}

// ValidateAccountID returns an error wrapping ErrInvalid when id is not a
// well-formed account identifier: non-empty, not a relative path segment, at
// most 64 code points, valid UTF-8, printable, no leading or trailing
// whitespace.
func ValidateAccountID(id AccountID) error {
	s := string(id)
	if s == "" {
		return invalidField("/account", "required", fmt.Errorf("account id is empty: %w", ErrInvalid))
	}
	if !utf8.ValidString(s) {
		return invalidField("/account", "format", fmt.Errorf("account id contains invalid UTF-8: %w", ErrInvalid))
	}
	if isPathDotSegment(s) {
		return invalidField(
			"/account", "format",
			fmt.Errorf(
				"account id %q is a reserved path segment: %w", s, ErrInvalid,
			),
		)
	}
	if utf8.RuneCountInString(s) > 64 {
		return invalidField("/account", "max_length", fmt.Errorf("account id exceeds 64 code points: %w", ErrInvalid))
	}
	if strings.TrimSpace(s) != s {
		return invalidField(
			"/account", "format",
			fmt.Errorf(
				"account id has leading or trailing whitespace: %w", ErrInvalid,
			),
		)
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return invalidField(
				"/account", "format",
				fmt.Errorf(
					"account id contains non-printable character: %w", ErrInvalid,
				),
			)
		}
	}
	return nil
}

// ValidateAsset returns an error wrapping ErrInvalid when asset is not a
// well-formed asset identifier (non-empty, not a relative path segment,
// valid UTF-8, printable, no whitespace, at most 32 chars). It is the boundary
// format check the spot-funds and trading surfaces apply to an asset id; it
// never checks existence.
func ValidateAsset(asset string) error {
	return validateAsset(asset)
}

// ValidateDecimal is a decimal-syntax pre-filter. It bounds neither magnitude
// nor notation and does not establish that the engine will accept value. Empty
// strings are invalid; callers with optional fields must handle their empty
// meaning before calling.
func ValidateDecimal(value string) error {
	if _, err := decimal.NewFromString(value); err != nil {
		return fmt.Errorf("%q is not a valid decimal: %w", value, ErrInvalid)
	}
	return nil
}

// The engine holds a decimal as rust_decimal's Decimal (OpenPit depends on
// rust_decimal 1.41): a 96-bit unsigned mantissa with a scale of at most 28
// fractional digits, so its largest magnitude is 2^96 - 1,
// 79228162514264337593543950335.
const (
	// engineDecimalMaxScale is the most fractional digits an engine decimal
	// holds.
	engineDecimalMaxScale = 28
	// engineDecimalMantissaBits is the width of an engine decimal's mantissa.
	engineDecimalMantissaBits = 96
	// engineDecimalMaxLength is the longest value, in characters, that
	// ParseEngineDecimal accepts. Any engine decimal is written in at most 31
	// characters in plain notation (sign, 29 digits, point); 64 leaves room
	// for exponent notation and a few redundant zeros, so every later parse
	// of an accepted value - the store's DECIMAL collation re-parses a list
	// bound for each row it compares - is bounded by a constant.
	engineDecimalMaxLength = 64
)

// ParseEngineDecimal parses value as a decimal the engine can hold and returns
// it for the caller to compare. It fails with an error wrapping ErrInvalid when
// value is written in more than 64 characters, when it is not a decimal (the
// syntax ValidateDecimal accepts), when it has more than 28 fractional digits
// once trailing fractional zeros are dropped, when its digits at that scale,
// read as one integer, exceed 79228162514264337593543950335, or when it is a
// zero written with an exponent outside [-(28 + 64), 28], the exponents an
// accepted non-zero value can be written with. Its work is bounded by the
// length of value, never by its exponent. A caller may keep an accepted value
// as written, as the store keeps a list bound, so the value is bounded as
// written and not only as a number, and every later parse of it is bounded by
// a constant. The decimal it returns carries the scale above (a zero carries
// none), so comparing two results never rescales either by more than the
// engine's own scale range.
func ParseEngineDecimal(value string) (decimal.Decimal, error) {
	if length := utf8.RuneCountInString(value); length > engineDecimalMaxLength {
		return decimal.Decimal{}, fmt.Errorf(
			"%d code points, at most %d: %w", length, engineDecimalMaxLength, ErrInvalid,
		)
	}
	parsed, err := decimal.NewFromString(value)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("%q is not a valid decimal: %w", value, ErrInvalid)
	}
	outside := fmt.Errorf("%q is outside the engine decimal range: %w", value, ErrInvalid)
	mantissa, exponent := parsed.Coefficient(), parsed.Exponent()
	if mantissa.Sign() == 0 {
		// Every zero fits the engine, but comparing a zero as written rescales
		// by its written exponent, so a zero is held to the exponents a
		// non-zero value that passes can be written with: none above 28, and
		// none below -(28 + 64), as such a value reaches a scale of 28 by
		// dropping trailing zeros, fewer than the characters it is written in.
		const minExponent = -(engineDecimalMaxScale + engineDecimalMaxLength)
		if exponent < minExponent || exponent > engineDecimalMaxScale {
			return decimal.Decimal{}, fmt.Errorf(
				"%q has written exponent %d, outside [%d, %d]: %w",
				value, exponent, minExponent, engineDecimalMaxScale, ErrInvalid,
			)
		}
		return decimal.New(0, 0), nil
	}
	if exponent > engineDecimalMaxScale {
		return decimal.Decimal{}, outside
	}
	// The length bounds the digits, so the trailing fractional zeros drop one
	// by one in a few steps.
	ten := big.NewInt(10)
	for exponent < 0 {
		quotient, digit := new(big.Int).QuoRem(mantissa, ten, new(big.Int))
		if digit.Sign() != 0 {
			break
		}
		mantissa, exponent = quotient, exponent+1
	}
	if exponent < -engineDecimalMaxScale {
		return decimal.Decimal{}, outside
	}
	if exponent > 0 {
		mantissa.Mul(mantissa, new(big.Int).Exp(ten, big.NewInt(int64(exponent)), nil))
		exponent = 0
	}
	if mantissa.BitLen() > engineDecimalMantissaBits {
		return decimal.Decimal{}, outside
	}
	return decimal.NewFromBigInt(mantissa, exponent), nil
}

// ValidateMarketDataInstance validates the context-independent shape of a
// market-data instance. Provider registration and provider-specific
// credentials remain the registry's responsibility.
func ValidateMarketDataInstance(instance MarketDataInstance) error {
	if instance.Label != strings.TrimSpace(instance.Label) {
		return fmt.Errorf("market-data source label %q is not canonical: %w",
			instance.Label, ErrInvalid)
	}
	if instance.Provider != strings.TrimSpace(instance.Provider) {
		return fmt.Errorf("market-data provider %q is not canonical: %w",
			instance.Provider, ErrInvalid)
	}
	if instance.Credentials != strings.TrimSpace(instance.Credentials) {
		return fmt.Errorf("market-data credentials are not canonical: %w", ErrInvalid)
	}
	if instance.Label == "" {
		return fmt.Errorf("market-data source label: %w", ErrInvalid)
	}
	if instance.Provider == "" {
		return fmt.Errorf("market-data provider %q: %w", instance.Provider, ErrInvalid)
	}
	if instance.Credentials != "" && !json.Valid([]byte(instance.Credentials)) {
		return fmt.Errorf("market-data credentials: %w", ErrInvalid)
	}
	return nil
}

// ValidateMarketDataInstrument validates the persistent, engine-facing shape
// of a configured market-data instrument.
func ValidateMarketDataInstrument(instrument MarketDataInstrument) error {
	if instrument.ExternalSymbol != strings.TrimSpace(instrument.ExternalSymbol) {
		return fmt.Errorf("market-data external symbol %q is not canonical: %w",
			instrument.ExternalSymbol, ErrInvalid)
	}
	if instrument.BaseAsset != strings.TrimSpace(instrument.BaseAsset) {
		return fmt.Errorf("market-data base asset %q is not canonical: %w",
			instrument.BaseAsset, ErrInvalid)
	}
	if instrument.QuoteAsset != strings.TrimSpace(instrument.QuoteAsset) {
		return fmt.Errorf("market-data quote asset %q is not canonical: %w",
			instrument.QuoteAsset, ErrInvalid)
	}
	if instrument.ManualPrice != strings.TrimSpace(instrument.ManualPrice) {
		return fmt.Errorf("market-data manual price %q is not canonical: %w",
			instrument.ManualPrice, ErrInvalid)
	}
	if instrument.Instance.IsZero() || instrument.ExternalSymbol == "" {
		return fmt.Errorf("market-data instrument: %w", ErrInvalid)
	}
	if err := ValidateAsset(instrument.BaseAsset); err != nil {
		return err
	}
	if err := ValidateAsset(instrument.QuoteAsset); err != nil {
		return err
	}
	if err := ValidateMarketDataMark(instrument.ManualPrice); err != nil {
		return err
	}
	return nil
}

// ValidateMarketDataMark returns an error wrapping ErrInvalid when mark is a
// non-empty, non-decimal mark price. An empty string is valid and means "no
// manual price". The mark maps to the engine Quote mark, a signed Option<Price>,
// so sign and zero are accepted; only decimal syntax is checked here.
func ValidateMarketDataMark(mark string) error {
	if mark == "" {
		return nil
	}
	if err := ValidateDecimal(mark); err != nil {
		return fmt.Errorf("mark %w", err)
	}
	return nil
}

// ValidateMarketDataStrike returns an error wrapping ErrInvalid when strike is a
// non-empty, non-decimal search criterion (e.g. "abc", "NaN", "Inf"). An empty
// string is valid and applies no constraint. Unlike a mark, a strike is a search
// filter rather than a price, so it is checked for decimal syntax only; zero and
// negative values are not rejected here, mirroring the connector's accepted form.
func ValidateMarketDataStrike(strike string) error {
	if strike == "" {
		return nil
	}
	if err := ValidateDecimal(strike); err != nil {
		return fmt.Errorf("strike %w", err)
	}
	return nil
}

// validateAsset returns an error when the asset string is not well-formed:
// non-empty, not a relative path segment, valid UTF-8, no whitespace,
// printable, at most 32 chars. The asset code is the one dictionary string that
// crosses the FFI verbatim, so a control character must not survive the
// boundary.
func validateAsset(asset string) error {
	if asset == "" {
		return fmt.Errorf("asset is empty: %w", ErrInvalid)
	}
	if !utf8.ValidString(asset) {
		return fmt.Errorf("asset contains invalid UTF-8: %w", ErrInvalid)
	}
	if isPathDotSegment(asset) {
		return fmt.Errorf("asset %q is a reserved path segment: %w", asset, ErrInvalid)
	}
	if len(asset) > 32 {
		return fmt.Errorf("asset exceeds 32 chars: %w", ErrInvalid)
	}
	for _, r := range asset {
		if unicode.IsSpace(r) {
			return fmt.Errorf("asset contains whitespace: %w", ErrInvalid)
		}
		if !unicode.IsPrint(r) {
			return fmt.Errorf("asset contains non-printable character: %w", ErrInvalid)
		}
	}
	return nil
}

// AddDecimals returns the exact decimal sum of base and delta as a string. An
// empty operand is treated as zero. It is used for exact decimal validation and
// normalization at API/import boundaries. Returns ErrInvalid when either
// operand is a non-empty, non-decimal string.
func AddDecimals(base, delta string) (string, error) {
	baseD := decimal.Zero
	deltaD := decimal.Zero
	var err error
	if base != "" {
		baseD, err = decimal.NewFromString(base)
		if err != nil {
			return "", fmt.Errorf("base %q is not a valid decimal: %w", base, ErrInvalid)
		}
	}
	if delta != "" {
		deltaD, err = decimal.NewFromString(delta)
		if err != nil {
			return "", fmt.Errorf("delta %q is not a valid decimal: %w", delta, ErrInvalid)
		}
	}
	return baseD.Add(deltaD).String(), nil
}

// validatePositiveDecimal returns an error when s is not a positive decimal.
func validatePositiveDecimal(s string) error {
	d, err := decimal.NewFromString(s)
	if err != nil || !d.IsPositive() {
		return fmt.Errorf("%q is not a positive decimal: %w", s, ErrInvalid)
	}
	return nil
}

// Live adjustment field formats (asset, amount mode/value, bounds) are
// validated by the engine seam: NewAsset rejects an empty asset,
// param.NewPositionSizeFromString rejects a non-decimal amount or bound, and an
// unrecognised amount mode is rejected there too - all as domain.ErrInvalid.
// Backup restore additionally syntax-checks persisted adjustment amounts with
// ValidateDecimal; that pre-filter does not reproduce the engine's bounds or
// notation rules.
