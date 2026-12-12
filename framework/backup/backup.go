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

// Package backup defines Pit Officer's realm-portable backup archive contract.
//
// An archive represents exactly one realm and is restored through the store's
// realm handle, independent of the database it came from. Identity in the
// archive is strictly portable: dictionaries are addressed by their immutable
// code (plus a mutable title); machine records by their opaque external id;
// every cross-row link is expressed by the referenced row's code or external
// id, never by a surrogate key or an engine id. Engine ids are not serialized
// at all - they are re-assigned, collision-free, when the archive is restored,
// while code and external id values are preserved verbatim.
//
// The archive format carries an explicit version. Restore accepts the current
// version and the previous released version through its one upgrade step;
// every other version is rejected.
package backup

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/scheduler"
)

// FormatVersion is the current portable archive shape.
const FormatVersion = 7

const (
	// CredentialFormPlaintext declares that archived credentials are plaintext.
	CredentialFormPlaintext = "plaintext"
	// CredentialFormSealed declares that archived credentials are sealed database values.
	CredentialFormSealed = "sealed"
)

// Section identifies a logical backup/restore group. A scope is a set of
// sections plus the entity selectors that narrow account-addressed rows.
type Section string

const (
	// SectionAccountsGroups carries the account-group and account dictionaries.
	SectionAccountsGroups Section = "accounts_groups"
	// SectionPositions carries per-(account, asset) balance snapshots.
	SectionPositions Section = "positions"
	// SectionRiskLimits carries the per-policy limit barriers.
	SectionRiskLimits Section = "risk_limits"
	// SectionMarketData carries market-data instances and their instruments.
	SectionMarketData Section = "market_data_settings"
	// SectionGeneralSettings carries the MCP access overrides and the realm
	// settings.
	SectionGeneralSettings Section = "general_settings"
	// SectionActivityHistory carries adjustments, orders (with approvals),
	// order events, trades, and open actionable alerts with personal/delivery state.
	SectionActivityHistory Section = "activity_history"
	// SectionTrading carries trading connections, instruments, access, and venue
	// order links.
	SectionTrading Section = "trading"
	// SectionAuditLog carries the append-only audit trail.
	SectionAuditLog Section = "audit_log"
)

// AllSections is the full ordered section list. The order is the restore order
// too: dictionaries first (assets and principals always travel so foreign keys
// resolve), then account-addressed facts, so a machine record never references a
// dictionary row that has not been inserted yet.
var AllSections = []Section{
	SectionAccountsGroups,
	SectionPositions,
	SectionRiskLimits,
	SectionMarketData,
	SectionGeneralSettings,
	SectionActivityHistory,
	SectionTrading,
	SectionAuditLog,
}

// RestoreMode defines how incoming rows interact with the rows already in the
// target realm. The modes are retargeted to the portable identity model: a row
// "exists" when the target already holds a row with the same code (dictionaries)
// or external id (machine records).
type RestoreMode string

const (
	// RestoreModeReplaceAll clears the included sections in the target realm and
	// re-creates them from the archive. It is the move/round-trip mode: after a
	// replace-all restore the target realm holds exactly the archive's rows for
	// the included sections, with fresh surrogate and engine ids.
	RestoreModeReplaceAll RestoreMode = "replace_all"
	// RestoreModeOverwrite inserts archive rows, overwriting any target row that
	// shares the same portable identity (code or external id) and leaving the
	// rest of the target realm untouched.
	RestoreModeOverwrite RestoreMode = "overwrite"
	// RestoreModeInsertMissing inserts only the archive rows whose portable
	// identity is not already present in the target realm; existing rows are
	// skipped.
	RestoreModeInsertMissing RestoreMode = "insert_missing"
)

// EntitySelector narrows account-addressed data by account code and group code.
// An empty (or All) selector matches every account. Selectors address accounts
// and groups by their portable codes, never by surrogate or engine ids.
type EntitySelector struct {
	// Accounts is the set of account codes to include; empty matches all.
	Accounts []string `json:"accounts,omitempty"`
	// Groups is the set of group codes to include (an account in one of these
	// groups matches); empty matches all.
	Groups []string `json:"groups,omitempty"`
	// All forces every account-addressed row to match regardless of the code
	// sets.
	All bool `json:"all"`
}

// Scope describes which sections an archive carries and which account-addressed
// rows within them. The selectors are evaluated against the portable codes.
type Scope struct {
	// Sections is the explicit section set; ignored when All is set.
	Sections []Section `json:"sections,omitempty"`
	// Accounts narrows the account-addressed rows of every section except
	// positions. Trading is all-or-nothing and ignores this selector; selecting
	// activity history also selects trading.
	Accounts EntitySelector `json:"accounts,omitempty"`
	// Positions narrows the balance rows of the positions section independently.
	Positions EntitySelector `json:"positions,omitempty"`
	// All includes every section; non-all account selectors still narrow the
	// account-addressed rows selected above.
	All bool `json:"all"`
}

// BalanceSeedCheck validates final balances against the referenced account
// and asset identities, including proceeds currencies. Each dictionary
// contains one entry per code and engine id. Return an error wrapping
// domain.ErrInvalid only for a seed refusal.
// A direct online restore that changes active short-sale proceeds, or clears
// the average price or P&L halt of an open position and leaves neither, also
// requires the check for every remaining active balance, even untouched
// ones. Status changes require the check even for an empty set.
type BalanceSeedCheck func([]domain.Balance, []domain.Account, []domain.Asset) error

// RestoreOptions configures a restore operation.
type RestoreOptions struct {
	// CheckBalanceSeed is required for balance writes and account status
	// changes. SDK refusal is validation failure. A missing check or failure
	// to run it is internal. It runs synchronously on nonempty input inside
	// the open transaction, with SQLite's single connection held. Use only
	// the supplied values. Never re-enter the store or touch a live engine.
	// A direct online restore that changes active short-sale proceeds, or clears
	// the average price or P&L halt of an open position and leaves neither, also
	// requires the check for every remaining active balance, even untouched
	// ones. Status changes require the check even for an empty set.
	CheckBalanceSeed BalanceSeedCheck `json:"-"`
	// OnlineCaller identifies a live restore. Offline imports are system actions.
	OnlineCaller *domain.Caller `json:"-"`
	// CurrentDefault remains in use until the next start.
	CurrentDefault domain.AccountID `json:"-"`
	// Scope selects the sections and entities of the archive to restore.
	Scope Scope `json:"scope"`
	// Mode is how incoming rows interact with existing rows.
	Mode RestoreMode `json:"mode"`
	// ValidateMarketDataInstance applies the provider registry's validation after
	// the store has opened archived credentials and before it commits an enabled
	// instance. It is an in-process restore seam and never part of the wire form.
	ValidateMarketDataInstance func(domain.MarketDataInstance) error `json:"-"`
	// TradingProviderRequiresFeeAccount reports whether a trading provider
	// needs a connection fee account (its unlinked-fees capability) and fails
	// for an unknown provider. The store asks it for every connection that
	// ends the restore without a fee account holding grants the node's
	// fee-account rule refuses (a group grant, or grants to more than one
	// subject), and fails closed when it is nil. It is an in-process restore
	// seam and never part of the wire form.
	TradingProviderRequiresFeeAccount func(provider string) (bool, error) `json:"-"`
	// DisableTradingConnections restores trading connections disabled for a
	// non-release host. It applies only to this restore, never its rollback.
	DisableTradingConnections bool `json:"-"`
}

// RestoreSummary reports the restore outcome per section. RestartRequired is
// true only when the node actually replaced the engine because the restored
// delta crossed a lifecycle boundary the live adapter cannot publish online.
// A change to active short-sale proceeds, or an open position losing its
// average price or P&L halt and keeping neither, causes replacement unless
// refused under tighten-only rights with pre-existing rate limits. It resets
// all windows, seeds stored averages including halted open positions, can
// relatch a cleared P&L breach and resume halted P&L on another account's
// closed position.
// Restarting the market-data manager is a separate control-plane concern and
// does not set this field.
type RestoreSummary struct {
	// Applied counts the rows written per section.
	Applied map[Section]int `json:"applied"`
	// Skipped counts the rows skipped per section (insert-missing collisions).
	Skipped map[Section]int `json:"skipped"`
	// MarketDataCredentialsUnavailable names instances restored disabled because
	// their archived credentials could not be opened by this installation.
	MarketDataCredentialsUnavailable []string `json:"marketDataCredentialsUnavailable,omitempty"`
	// TradingCredentialsUnavailable names connections restored disabled because
	// their archived credentials could not be opened by this installation.
	TradingCredentialsUnavailable []string `json:"tradingCredentialsUnavailable,omitempty"`
	// TradingDisabledNonRelease names enabled connections restored disabled
	// because the host is a non-release build, excluding unavailable credentials.
	TradingDisabledNonRelease []string `json:"tradingDisabledNonRelease,omitempty"`
	// RestartRequired reports that this restore actually replaced the engine.
	RestartRequired bool `json:"restartRequired"`
}

// NewSummary returns an initialized restore summary with non-nil count maps.
func NewSummary() RestoreSummary {
	return RestoreSummary{
		Applied: make(map[Section]int),
		Skipped: make(map[Section]int),
	}
}

// AddApplied increments the applied count for section by n (n <= 0 is a no-op).
// The receiver is a pointer so a zero-value summary lazily allocates its count
// map instead of panicking on a nil-map write.
func (s *RestoreSummary) AddApplied(section Section, n int) {
	if n <= 0 {
		return
	}
	if s.Applied == nil {
		s.Applied = make(map[Section]int)
	}
	s.Applied[section] += n
}

// AddSkipped increments the skipped count for section by n (n <= 0 is a no-op).
// The receiver is a pointer so a zero-value summary lazily allocates its count
// map instead of panicking on a nil-map write.
func (s *RestoreSummary) AddSkipped(section Section, n int) {
	if n <= 0 {
		return
	}
	if s.Skipped == nil {
		s.Skipped = make(map[Section]int)
	}
	s.Skipped[section] += n
}

// RealmLabel is the portable identity of the realm an archive represents,
// carried for labelling only. The archive holds exactly one realm; on restore
// the rows land into whichever realm the store handle is bound to, so this label
// records the source realm's code and title without forcing the target realm's
// identity. The realm's own external id is deliberately omitted: it is the realm
// row's machine identity in the source schema and is re-established by the target
// connector, not transplanted.
type RealmLabel struct {
	// Code is the source realm's immutable code.
	Code string `json:"code"`
	// Title is the source realm's mutable display title; may be empty.
	Title string `json:"title,omitempty"`
}

// Manifest carries archive metadata independent of any concrete database.
type Manifest struct {
	// FormatVersion is the portable archive shape version.
	FormatVersion int `json:"formatVersion"`
	// CreatedAt is when the archive was produced (UTC).
	CreatedAt time.Time `json:"createdAt"`
	// Source names the producing installation, for operator context only.
	Source string `json:"source"`
	// Realm is the portable identity of the realm this archive represents.
	Realm RealmLabel `json:"realm"`
	// Sections is the ordered list of sections the archive carries.
	Sections []Section `json:"sections"`
	// NonRelease marks disposable data exported by a non-release build.
	NonRelease bool `json:"nonRelease,omitempty"`
}

// Account is the portable archive form of an account dictionary row. It carries
// the immutable code, the mutable title, the optional group link by group code,
// and the operator fields. The engine account id is intentionally absent: the
// target connector assigns a fresh, collision-free engine id on restore while
// this code is preserved.
type Account struct {
	// Archived excludes the account from hydration independently of Blocked.
	Archived bool `json:"archived,omitempty"`
	// Code is the immutable, operator-chosen account code.
	Code string `json:"code"`
	// Title is the mutable display name; may be empty.
	Title string `json:"title,omitempty"`
	// Pnl is the latest SpotFunds account-currency P&L snapshot.
	Pnl string `json:"pnl"`
	// PnlHaltReason records why the engine could not calculate account P&L.
	PnlHaltReason domain.PnlHaltReason `json:"pnlHaltReason,omitempty"`
	// Currency is the account-level realized P&L currency asset code.
	Currency string `json:"currency,omitempty"`
	// GroupCode links to the account's group by the group's code; empty means no
	// group.
	GroupCode string `json:"groupCode,omitempty"`
	// Notes is a free-form reference string.
	Notes string `json:"notes,omitempty"`
	// BlockReason is the reason the account was blocked; empty when not blocked.
	BlockReason string `json:"blockReason,omitempty"`
	// BlockPolicy is the engine policy that produced the block.
	BlockPolicy string `json:"blockPolicy,omitempty"`
	// BlockCode is the stable engine reject code that produced the block.
	BlockCode string `json:"blockCode,omitempty"`
	// BlockDetails is the engine's case-specific block detail.
	BlockDetails string `json:"blockDetails,omitempty"`
	// Blocked reports whether the account is kill-switched.
	Blocked bool `json:"blocked,omitempty"`
}

// ValidateAccountBlock rejects inconsistent or unrestorable account-block
// archive state. Reason-only blocked accounts are operator-authored and valid;
// typed causes require a known reject code.
func ValidateAccountBlock(account Account) error {
	if err := domain.ValidateBlockText(account.BlockPolicy); err != nil {
		return fmt.Errorf("account %q blockPolicy: %w", account.Code, err)
	}
	if err := domain.ValidateBlockText(account.BlockDetails); err != nil {
		return fmt.Errorf("account %q blockDetails: %w", account.Code, err)
	}
	hasCause := account.BlockReason != "" || account.BlockPolicy != "" ||
		account.BlockCode != "" || account.BlockDetails != ""
	if !account.Blocked && hasCause {
		return fmt.Errorf(
			"account %q has block cause while not blocked: %w",
			account.Code, domain.ErrInvalid,
		)
	}
	if account.BlockCode == "" {
		if account.BlockPolicy != "" || account.BlockDetails != "" {
			return fmt.Errorf(
				"account %q has typed block fields without blockCode: %w",
				account.Code, domain.ErrInvalid,
			)
		}
		return nil
	}
	if !domain.KnownRejectCode(account.BlockCode) {
		return fmt.Errorf(
			"account %q has unknown blockCode %q: %w",
			account.Code, account.BlockCode, domain.ErrInvalid,
		)
	}
	return nil
}

// ValidateAccountBlocks validates every portable account block before a store
// restore starts its transaction.
func ValidateAccountBlocks(accounts []Account) error {
	for _, account := range accounts {
		if account.Pnl != "" && account.PnlHaltReason != "" {
			return fmt.Errorf("account %q has both P&L and a halt reason: %w", account.Code, domain.ErrInvalid)
		}
		if err := ValidateAccountBlock(account); err != nil {
			return err
		}
	}
	return nil
}

// AccountGroup is the portable archive form of an account-group dictionary row.
// The engine group id is intentionally absent: the target connector assigns a
// fresh, collision-free engine id on restore while this code is preserved.
type AccountGroup struct {
	// Code is the immutable, operator-chosen group code.
	Code string `json:"code"`
	// Title is the mutable display name; may be empty.
	Title string `json:"title,omitempty"`
	// Currency is the group-level realized P&L currency asset code.
	Currency string `json:"currency,omitempty"`
	// Notes is a free-form reference string.
	Notes string `json:"notes,omitempty"`
	// BlockReason is the reason the group was blocked; empty when not blocked.
	BlockReason string `json:"blockReason,omitempty"`
	// Blocked reports whether the group is kill-switched.
	Blocked bool `json:"blocked,omitempty"`
}

// Asset is the portable archive form of an asset dictionary row. The engine
// asset id is intentionally absent: the target connector assigns a fresh,
// collision-free engine id on restore while this code is preserved.
type Asset struct {
	// Code is the immutable, operator-chosen asset code.
	Code string `json:"code"`
	// Title is the mutable display name; may be empty.
	Title string `json:"title,omitempty"`
	// AssetClass is the optional asset-class link by code.
	AssetClass string `json:"assetClass,omitempty"`
}

// Balance is the portable archive form of a spot-funds balance snapshot. The
// target derives AccountCurrency from its own account-group currency cascade on
// read, so the archive carries only persisted balance state.
type Balance struct {
	// ShortProceeds carries the amounts and optional costs by currency code.
	ShortProceeds []domain.ShortProceeds `json:"shortProceeds,omitempty"`
	// UpdatedAt is the wall-clock time this snapshot was last written.
	UpdatedAt time.Time `json:"updatedAt"`
	// Available is the portion freely available for new orders.
	Available string `json:"available"`
	// Held is the amount currently reserved by open orders.
	Held string `json:"held"`
	// Incoming is funds in-flight (e.g. pending settlement).
	Incoming string `json:"incoming"`
	// RealizedPnl is the cumulative realized P&L in the account currency.
	RealizedPnl string `json:"realizedPnl"`
	// RealizedPnlHaltReason explains why the engine stopped calculating P&L.
	RealizedPnlHaltReason domain.PnlHaltReason `json:"realizedPnlHaltReason,omitempty"`
	// AverageEntryPrice is optional; empty when not applicable.
	AverageEntryPrice string `json:"averageEntryPrice,omitempty"`
	// Asset is the code of the asset this balance holds.
	Asset string `json:"asset"`
	// Account is the code of the account that owns this balance.
	Account domain.AccountID `json:"account"`
}

// MarketDataInstance is the portable archive form of a configured market-data
// source. Credentials are raw bytes so sealed values survive JSON base64
// encoding without UTF-8 conversion. Archive.CredentialForm declares whether
// every row holds the database's sealed or plaintext form.
type MarketDataInstance struct {
	// ExternalID is the instance's opaque public handle.
	ExternalID domain.ExternalID `json:"externalId"`
	// Provider is the hardcoded provider type.
	Provider string `json:"provider"`
	// Label is the unique operator-facing instance name.
	Label string `json:"label"`
	// Credentials is the database value exactly as stored.
	Credentials []byte `json:"credentials"`
	// Enabled reports whether the instance participates at runtime.
	Enabled bool `json:"enabled"`
}

// MarketDataInstrument is the portable archive form of a configured market-data
// instrument. Asset codes identify its pair: the target connector resolves and
// assigns fresh, collision-free engine asset ids on restore.
type MarketDataInstrument struct {
	// Instance is the owning instance's opaque public handle.
	Instance domain.ExternalID `json:"instance"`
	// ExternalSymbol is the source-side symbol.
	ExternalSymbol string `json:"externalSymbol"`
	// BaseAsset is the code of the instrument underlying asset.
	BaseAsset string `json:"baseAsset"`
	// QuoteAsset is the code of the instrument settlement asset.
	QuoteAsset string `json:"quoteAsset"`
	// ManualPrice is the operator-set mark price as an exact decimal string.
	ManualPrice string `json:"manualPrice,omitempty"`
	// Enabled reports whether this instrument is subscribed at runtime.
	Enabled bool `json:"enabled"`
}

// TradingConnection is the portable archive form of a venue connection.
// Credentials are the database value exactly as stored, while account and
// connection identities are portable codes and external ids.
type TradingConnection struct {
	// ExternalID is the connection's opaque public handle.
	ExternalID domain.ExternalID `json:"externalId"`
	// Provider is the trading-provider discriminator.
	Provider string `json:"provider"`
	// Label is the unique operator-facing connection name.
	Label string `json:"label"`
	// Mode identifies whether the venue environment is paper or live.
	Mode domain.TradingMode `json:"mode"`
	// VenueIdentity identifies the venue-side account reached by the credentials.
	VenueIdentity string `json:"venueIdentity"`
	// FeeAccount is the code of the account receiving unlinked venue fees.
	FeeAccount domain.AccountID `json:"feeAccount,omitempty"`
	// Credentials is the database value exactly as stored.
	Credentials []byte `json:"credentials"`
	// Enabled reports whether new orders may use the connection.
	Enabled bool `json:"enabled"`
}

// TradingInstrument is the portable archive form of a connection instrument.
type TradingInstrument struct {
	// Connection is the owning connection's opaque public handle.
	Connection domain.ExternalID `json:"connection"`
	// ExternalSymbol is the venue-side symbol.
	ExternalSymbol string `json:"externalSymbol"`
	// BaseAsset is the code of the instrument underlying asset.
	BaseAsset string `json:"baseAsset"`
	// QuoteAsset is the code of the instrument settlement asset.
	QuoteAsset string `json:"quoteAsset"`
	// Enabled reports whether new orders may use this instrument mapping.
	Enabled bool `json:"enabled"`
}

// TradingAccess is one portable grant of a connection to an account or an
// account group; exactly one of Account and AccountGroup is set.
type TradingAccess struct {
	// Account is the Officer account code receiving access; empty for a group
	// grant.
	Account domain.AccountID `json:"account,omitempty"`
	// AccountGroup is the account group code receiving access; empty for an
	// account grant.
	AccountGroup string `json:"accountGroup,omitempty"`
	// Connection is the trading connection's opaque public handle.
	Connection domain.ExternalID `json:"connection"`
	// VenueAccount is the optional bound venue-side account.
	VenueAccount string `json:"venueAccount,omitempty"`
}

// TestExecutionPolicy is the complete stored policy of an Execution connection.
type TestExecutionPolicy struct {
	Connection domain.ExternalID `json:"connection"`
	Revision   uint64            `json:"revision"`
	// Rules is the stored shared DTO array, validated by the receiving store.
	Rules json.RawMessage `json:"rules"`
}

// VenueOrder is one portable Officer-order-to-venue-order link.
type VenueOrder struct {
	// Order is the Officer order's opaque public handle.
	Order domain.ExternalID `json:"order"`
	// Connection is the trading connection used for the order.
	Connection domain.ExternalID `json:"connection"`
	// VenueAccount is the provider-specific venue-side account identifier.
	VenueAccount string `json:"venueAccount,omitempty"`
	// Route is the connector-read per-order JSON used for the send.
	Route string `json:"route"`
	// ClientOrderID is the idempotency identifier sent to the venue.
	ClientOrderID string `json:"clientOrderId"`
	// SendAttempted reports whether the venue call has been started.
	SendAttempted bool `json:"sendAttempted"`
	// VenueOrderID is the venue-assigned identifier, empty until acknowledged.
	VenueOrderID string `json:"venueOrderId,omitempty"`
	// CreatedAt is when the durable link was created.
	CreatedAt time.Time `json:"createdAt"`
}

// OrderReview carries the submit settings of an order waiting for review.
type OrderReview struct {
	Order domain.ExternalID `json:"order"`
	Mode  string            `json:"mode"`
	// Held must be present, including false; nil is an invalid archive row.
	Held         *bool             `json:"held"`
	Connection   domain.ExternalID `json:"connection,omitempty"`
	VenueAccount string            `json:"venueAccount,omitempty"`
	Route        string            `json:"route,omitempty"`
}

// SigningKey is the portable archive form of a signing public key. The key_id
// UUID is the key's own external handle and is preserved. Private key material
// never enters the archive, and the surrogate id is never carried.
type SigningKey struct {
	// CreatedAt is when the key was generated or imported (UTC).
	CreatedAt time.Time `json:"createdAt"`
	// KeyID is the key's own UUID handle.
	KeyID string `json:"keyId"`
	// Alg is the signing algorithm.
	Alg string `json:"alg"`
	// PublicKey is the raw public key.
	PublicKey []byte `json:"publicKey,omitempty"`
	// Active reports whether this was the source installation's current signing
	// key. It is informational; restore never activates an archived key.
	Active bool `json:"active,omitempty"`
}

// SettingEntry is one portable realm-setting key/value pair. The key is a
// hardcoded enum stored as text, owned by the code that reads it.
type SettingEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// OrderRecord is a portable order row. It is the domain order, already
// portable (external id, code/external-id links and the opaque SDK lock blob; no
// surrogate or engine id). Signed attestations travel per-event: each portable
// OrderEvent carries its own 1:1 attestation, so they restore with the event
// they belong to.
type OrderRecord struct {
	// Order is the portable order row.
	Order domain.Order `json:"order"`
}

// ExecutionReportRecord is one portable execution-report request identity.
type ExecutionReportRecord struct {
	// ExternalID is the report's caller-visible ID.
	ExternalID domain.ExternalID `json:"id"`
	// Order is the caller-visible ID of the parent order.
	Order domain.ExternalID `json:"orderId"`
	// At is when Officer persisted the report.
	At time.Time `json:"at"`
}

// ExecutionReportEventLink preserves one report-to-event relationship without
// serializing either table's surrogate key.
type ExecutionReportEventLink struct {
	// Report is the caller-visible report ID.
	Report domain.ExternalID `json:"reportId"`
	// Event is the caller-visible event ID.
	Event domain.ExternalID `json:"eventId"`
}

// Data carries the portable rows of an archive. Dictionary sections are listed
// first so foreign keys resolve on import: assets and principals are always
// carried (every machine-record reference resolves against them), then groups
// and accounts, then the account-addressed facts. Every list uses portable
// identity; no list carries a surrogate key or an engine id.
type Data struct {
	// Alerts are realm-wide open events and their personal/delivery state,
	// carried with activity_history independently of account selectors.
	Alerts []ActionableAlert `json:"alerts,omitempty"`
	// AssetClasses is the asset-class dictionary (by code). Always carried so the
	// asset->class foreign key resolves on import.
	AssetClasses []domain.AssetClass `json:"assetClasses,omitempty"`
	// Assets is the asset dictionary (by code). Always carried so fact foreign
	// keys resolve.
	Assets []Asset `json:"assets,omitempty"`
	// Principals is the principal dictionary (by code). Always carried so
	// optional principal references resolve.
	Principals []domain.Principal `json:"principals,omitempty"`
	// Groups is the account-group dictionary (by code).
	Groups []AccountGroup `json:"groups,omitempty"`
	// DefaultGroupCurrency is the fallback tier in the account -> group ->
	// default currency cascade.
	DefaultGroupCurrency string `json:"defaultGroupCurrency,omitempty"`
	// Accounts is the account dictionary (by code).
	Accounts []Account `json:"accounts,omitempty"`
	// Balances are per-(account, asset) snapshots, linked by codes.
	Balances []Balance `json:"balances,omitempty"`
	// RateLimits are rate-limit barriers, linked by scope+codes.
	RateLimits []domain.LimitRate `json:"rateLimits,omitempty"`
	// OrderSizeLimits are order-size barriers, linked by scope+codes.
	OrderSizeLimits []domain.LimitOrderSize `json:"orderSizeLimits,omitempty"`
	// PositionLimits are position barriers, linked by account and asset codes.
	// An unset ceiling is omitted; an absent, null or empty one reads as unset.
	PositionLimits []domain.LimitPosition `json:"positionLimits,omitempty"`
	// SpotFundsPnlBoundsLimits are currency-valued SpotFunds realized
	// P&L-bounds barriers, linked by scope+codes. Each P&L axis has a list of
	// its own and the list carries the axis, so a barrier in a list holds no
	// axis of its own (see SpotFundsPnlBounds).
	SpotFundsPnlBoundsLimits []domain.LimitSpotFundsPnlBounds `json:"spotFundsPnlBoundsLimits,omitempty"`
	// SpotFundsUnrealizedPnlBoundsLimits and SpotFundsTotalPnlBoundsLimits are
	// the unrealized and total P&L-bounds barriers. An archive written before
	// these axes existed has neither list, and it restores with none of these
	// bounds: that is the exact state it recorded, not a default.
	SpotFundsUnrealizedPnlBoundsLimits []domain.LimitSpotFundsPnlBounds `json:"spotFundsUnrealizedPnlBoundsLimits,omitempty"`
	SpotFundsTotalPnlBoundsLimits      []domain.LimitSpotFundsPnlBounds `json:"spotFundsTotalPnlBoundsLimits,omitempty"`
	// Adjustments are spot-funds adjustment records (by external id).
	Adjustments []domain.AccountAdjustmentRecord `json:"adjustments,omitempty"`
	// Orders are order records with their optional approvals (by external id).
	Orders []OrderRecord `json:"orders,omitempty"`
	// OrderReviews are waiting-order settings in the activity_history section.
	OrderReviews []OrderReview `json:"orderReviews,omitempty"`
	// OrderEvents are order lifecycle events (by external id, linked to their
	// order's external id).
	OrderEvents []domain.OrderEvent `json:"orderEvents,omitempty"`
	// ExecutionReports are request identities linked to their parent orders.
	ExecutionReports []ExecutionReportRecord `json:"executionReports,omitempty"`
	// ExecutionReportEvents link reports to all events they produced.
	ExecutionReportEvents []ExecutionReportEventLink `json:"executionReportEvents,omitempty"`
	// Trades are per-fill trade rows (by external id, linked to their order's
	// external id).
	Trades []domain.Trade `json:"trades,omitempty"`
	// TradingConnections are configured venue connections (by external id).
	TradingConnections []TradingConnection `json:"tradingConnections,omitempty"`
	// TradingInstruments are per-connection venue symbol mappings.
	TradingInstruments []TradingInstrument `json:"tradingInstruments,omitempty"`
	// TradingAccess is the set of account and group grants of connections.
	TradingAccess []TradingAccess `json:"tradingAccess,omitempty"`
	// TestExecutionPolicies are per-connection revisioned execution rule sets.
	TestExecutionPolicies []TestExecutionPolicy `json:"testExecutionPolicies,omitempty"`
	// VenueOrders link Officer orders to the venue orders sent for them.
	VenueOrders []VenueOrder `json:"venueOrders,omitempty"`
	// Audit is the append-only audit trail (by external id). Restore preserves
	// the history but marks target identities unavailable: source database IDs
	// are not receiver identities and are never remapped by mutable codes.
	// Identity-restricted reads of restored target-owned records consequently
	// return domain.ErrAuditIdentityUnavailable; unrestricted reads retain them.
	Audit []domain.AuditRow `json:"audit,omitempty"`
	// MarketDataInstances are configured market-data sources (by external id).
	MarketDataInstances []MarketDataInstance `json:"marketDataInstances,omitempty"`
	// MarketDataInstruments are per-instance instruments, linked by the instance
	// external id and asset codes.
	MarketDataInstruments []MarketDataInstrument `json:"marketDataInstruments,omitempty"`
	// SigningKeys are the signing public keys (by key_id).
	SigningKeys []SigningKey `json:"signingKeys,omitempty"`
	// Settings are the realm-wide settings (enum keys).
	Settings []SettingEntry `json:"settings,omitempty"`
	// ScheduledJobs are task definitions and progress, carried with general
	// settings. Last carries the last immutable outcome needed for status.
	ScheduledJobs []scheduler.Job `json:"scheduledJobs,omitempty"`
	// ScheduledExecutions are past task attempts, carried with the audit log.
	ScheduledExecutions []scheduler.Execution `json:"scheduledExecutions,omitempty"`
	// AccountPnlResetReceipts are completed account effects, carried with accounts.
	AccountPnlResetReceipts []AccountPnlResetReceipt `json:"accountPnlResetReceipts,omitempty"`
	// McpAccess is the per-command MCP enable/disable overrides.
	McpAccess map[string]bool `json:"mcpAccess,omitempty"`
}

// AccountPnlResetReceipt identifies a completed reset by current account code.
// The receiver resolves it to its live account identity, never an audit identity.
type AccountPnlResetReceipt struct {
	RunID   string           `json:"runId"`
	Account domain.AccountID `json:"account"`
}

// ValidatePnlResetScope prevents restoring job progress without its completed
// account effects. Settings-only archives without reset progress remain valid.
func ValidatePnlResetScope(data Data, scope Scope) error {
	scope = scope.Normalize()
	if !scope.Included(SectionGeneralSettings) {
		return nil
	}
	selected := make(map[domain.AccountID]bool)
	if scope.Included(SectionAccountsGroups) {
		for _, a := range filterAccounts(data.Accounts, scope.Accounts) {
			selected[domain.AccountID(a.Code)] = true
		}
	}
	for _, job := range data.ScheduledJobs {
		for _, receipt := range data.AccountPnlResetReceipts {
			if strings.HasPrefix(receipt.RunID, job.ID+":") && !selected[receipt.Account] {
				return fmt.Errorf("scheduled reset progress requires accounts_groups including account %q: %w", receipt.Account, domain.ErrInvalid)
			}
		}
	}
	return nil
}

// Archive is the single JSON document copied between Officer realms. It is one
// realm's portable form: a labelling manifest plus the portable rows.
type Archive struct {
	// CredentialForm explicitly declares the form of every archived credential.
	CredentialForm string `json:"credentialForm"`
	// Manifest carries the metadata and the realm label.
	Manifest Manifest `json:"manifest"`
	// Data carries the portable rows.
	Data Data `json:"data"`
}

// Upgrade brings an accepted archive to the current shape. Version 6 is the
// previous released shape: barriers of policies identified by
// domain.LimitPolicyHasMode always reject and have no mode.
func (a *Archive) Upgrade() error {
	// Each list supplies the axis. Check it before an upgrade can overwrite
	// a conflicting or unrecognized value supplied in the archive itself.
	for _, list := range []struct {
		axis   domain.SpotFundsPnlAxis
		limits []domain.LimitSpotFundsPnlBounds
	}{
		{domain.SpotFundsPnlAxisRealized, a.Data.SpotFundsPnlBoundsLimits},
		{domain.SpotFundsPnlAxisUnrealized, a.Data.SpotFundsUnrealizedPnlBoundsLimits},
		{domain.SpotFundsPnlAxisTotal, a.Data.SpotFundsTotalPnlBoundsLimits},
	} {
		for i, limit := range list.limits {
			if limit.Axis != "" && limit.Axis != list.axis {
				return fmt.Errorf("backup %s bound %d has conflicting axis %q: %w",
					list.axis.Policy(), i, limit.Axis, domain.ErrInvalid)
			}
		}
	}
	switch a.Manifest.FormatVersion {
	case FormatVersion:
		// Version 7 also covers 0.4's simulator connections.
		a.Data.TradingConnections = slices.Clone(a.Data.TradingConnections)
		for i := range a.Data.TradingConnections {
			connection := &a.Data.TradingConnections[i]
			if connection.Provider != "test" || connection.Mode != domain.TradingModePaper ||
				!strings.HasPrefix(connection.VenueIdentity, "test:") ||
				utf8.RuneCountInString(connection.VenueIdentity) != len("test:")+domain.ExternalIDStringLen {
				continue
			}
			for _, policy := range a.Data.TestExecutionPolicies {
				if policy.Connection == connection.ExternalID {
					connection.Provider = "execution"
					break
				}
			}
		}
		return nil
	case 6:
		for _, rec := range a.Data.Adjustments {
			if rec.HasProceedsFields() {
				return fmt.Errorf("backup format version 6 adjustment %q carries short_proceeds: %w",
					rec.ExternalID, domain.ErrInvalid)
			}
		}
		for _, balance := range a.Data.Balances {
			if balance.ShortProceeds != nil {
				return fmt.Errorf("backup format version 6 balance %q/%q carries shortProceeds: %w",
					balance.Account, balance.Asset, domain.ErrInvalid)
			}
		}
		pnlBounds := a.Data.SpotFundsPnlBounds()
		for _, limit := range pnlBounds {
			if limit.Mode != "" {
				return fmt.Errorf("backup format version 6 %s carries mode %q: %w", limit.Axis.Policy(), limit.Mode, domain.ErrInvalid)
			}
		}
		for _, limit := range a.Data.RateLimits {
			if limit.Mode != "" {
				return fmt.Errorf("backup format version 6 rate_limit carries mode %q: %w", limit.Mode, domain.ErrInvalid)
			}
		}
		// The decoder accepts positionLimits in a version-6 archive too.
		for _, limit := range a.Data.PositionLimits {
			if limit.Mode != "" {
				return fmt.Errorf("backup format version 6 position_limit carries mode %q: %w", limit.Mode, domain.ErrInvalid)
			}
			if limit.MaxShort != "" {
				return fmt.Errorf("backup format version 6 position_limit %q/%q carries MaxShort %q: %w",
					limit.Account, limit.Asset, limit.MaxShort, domain.ErrInvalid)
			}
			if limit.MaxPosition == "" {
				return fmt.Errorf("backup format version 6 position_limit %q/%q has no MaxPosition: %w",
					limit.Account, limit.Asset, domain.ErrInvalid)
			}
		}
		for _, limit := range a.Data.OrderSizeLimits {
			if limit.Mode != "" {
				return fmt.Errorf("backup format version 6 order_size_limit carries mode %q: %w", limit.Mode, domain.ErrInvalid)
			}
		}
		for i := range pnlBounds {
			pnlBounds[i].Mode = domain.RuleModeReject
		}
		if err := a.Data.SetSpotFundsPnlBounds(pnlBounds); err != nil {
			return err
		}
		a.Data.OrderSizeLimits = slices.Clone(a.Data.OrderSizeLimits)
		a.Data.RateLimits = slices.Clone(a.Data.RateLimits)
		for i := range a.Data.RateLimits {
			a.Data.RateLimits[i].Mode = domain.RuleModeReject
		}
		a.Data.PositionLimits = slices.Clone(a.Data.PositionLimits)
		for i := range a.Data.PositionLimits {
			a.Data.PositionLimits[i].Mode = domain.RuleModeReject
		}
		for i := range a.Data.OrderSizeLimits {
			a.Data.OrderSizeLimits[i].Mode = domain.RuleModeReject
		}
		a.Manifest.FormatVersion = FormatVersion
		return nil
	default:
		return fmt.Errorf("backup format version %d unsupported, want %d or 6: %w", a.Manifest.FormatVersion, FormatVersion, domain.ErrInvalid)
	}
}

// NewArchive builds an archive from data and metadata, restricting the data to
// the rows the scope includes. There is no version field to stamp.
func NewArchive(
	createdAt time.Time,
	source string,
	realm RealmLabel,
	scope Scope,
	data Data,
	credentialForm string,
) Archive {
	scope = scope.Normalize()
	return Archive{
		CredentialForm: credentialForm,
		Manifest: Manifest{
			FormatVersion: FormatVersion,
			CreatedAt:     createdAt.UTC(),
			Source:        source,
			Realm:         realm,
			Sections:      scope.IncludedSections(),
		},
		Data: FilterData(data, scope),
	}
}

// ValidateCredentialForm rejects an absent, null-decoded or unknown archive
// credential form. Restore never infers the form from credential bytes.
func ValidateCredentialForm(form string) error {
	switch form {
	case CredentialFormPlaintext, CredentialFormSealed:
		return nil
	default:
		return domain.ErrInvalid
	}
}

// Filename returns the conventional backup filename for createdAt.
func Filename(createdAt time.Time) string {
	return "pit-officer-backup-" +
		createdAt.UTC().Format("20060102T150405Z") + ".json"
}

// RuntimeSection reports whether section participates in runtime restore
// classification and engine restart reservation. The accounts+groups,
// positions, risk-limits and market-data sections project into the live engine.
// A runtime delta can usually be published online without replacing the engine.
//
// General settings remain outside this classification and use store rollback
// on failure. They carry the Spot Funds limit mode
// (domain.SettingKeySpotFundsLimitMode), which the node applies online after
// commit with account lanes excluded. Activity history and the audit log are
// observational.
//
// The shared support dictionaries (asset classes, assets, principals) are NOT a
// runtime section: they travel with every restore for foreign-key resolution.
// Asset classes and principals are not part of the engine snapshot. Assets carry
// live resolver aliases and are in engine.Snapshot, so a restore that adds one
// is an identity publication even though assets are not a runtime section.
func RuntimeSection(section Section) bool {
	switch section {
	case SectionAccountsGroups,
		SectionPositions,
		SectionRiskLimits,
		SectionMarketData:
		return true
	default:
		return false
	}
}

// TouchesRuntime reports whether scope includes a RuntimeSection.
// The node uses this for gate selection and runtime classification. General
// settings reserve no engine restart and retain store rollback on failure;
// their Spot Funds limit mode is applied online after commit with account
// lanes excluded. The backend plans any market-data-manager lifecycle separately
// from the actual configuration delta.
//
// It evaluates the sections carried in scope as given. Passed the caller's raw
// requested scope it answers "did the caller ask for a runtime section"; passed
// scope.Normalize() it answers "could this restore write a runtime dictionary",
// since Normalize force-includes the accounts+groups (and market-data) parent
// sections an account-addressed restore lands to keep foreign keys resolving. The
// node decides the restore lock from the normalized scope so any runtime write
// runs under the exclusive gate. It then classifies the actual delta and replaces
// the engine only for residual lifecycle gaps.
func TouchesRuntime(scope Scope) bool {
	if scope.All {
		return true
	}
	for _, section := range normalizeSections(scope.Sections) {
		if RuntimeSection(section) {
			return true
		}
	}
	return false
}

// Included reports whether section is included by scope.
func (s Scope) Included(section Section) bool {
	if s.All {
		return true
	}
	return slices.Contains(s.Sections, section)
}

// IncludedSections returns the ordered section list represented by scope.
func (s Scope) IncludedSections() []Section {
	if s.All {
		return append([]Section(nil), AllSections...)
	}
	out := make([]Section, 0, len(AllSections))
	for _, section := range AllSections {
		if s.Included(section) {
			out = append(out, section)
		}
	}
	return out
}

// accountAddressedSections are the sections whose rows resolve against the
// accounts+groups dictionary; including any of them forces that dictionary to
// travel so the parent rows the facts reference always exist on restore.
var accountAddressedSections = []Section{
	SectionPositions,
	SectionRiskLimits,
	SectionActivityHistory,
	SectionAuditLog,
}

// Validate rejects a scope that names a section outside AllSections, All or not,
// with a validation error naming that section. Normalize keeps only known
// sections, so a caller validates first: a mixed set must fail, not narrow.
// A blank entry names no section and is left to Normalize.
func (s Scope) Validate() error {
	for i, section := range s.Sections {
		name := Section(strings.TrimSpace(string(section)))
		if name != "" && !slices.Contains(AllSections, name) {
			return domain.NewValidationError(
				fmt.Sprintf("/sections/%d", i), "enum",
				fmt.Sprintf("unknown backup section %q", name),
			)
		}
	}
	return nil
}

// ValidateScope refuses unknown sections and an empty scope before an export
// or restore. operation names the operation in an empty-scope error.
func ValidateScope(scope Scope, operation string) error {
	if err := scope.Validate(); err != nil {
		return domain.WithValidationPointer("/scope"+domain.ValidationPointer(err), err)
	}
	if normalized := scope.Normalize(); !normalized.All && len(normalized.Sections) == 0 {
		return domain.NewValidationError(
			"/scope", "required",
			operation+" scope must include all or at least one section",
		)
	}
	return nil
}

// Normalize trims and deduplicates the scope's section list and selectors, then
// force-includes the parent dictionary sections a scoped archive's rows resolve
// against: any account-addressed section pulls in accounts+groups, while
// activity history and trading pull in each other. Trading remains
// all-or-nothing and ignores account selectors. All already carries every
// section, but its selectors are still normalized and applied. A section
// outside AllSections is dropped; Validate rejects it first.
func (s Scope) Normalize() Scope {
	s.Sections = normalizeSections(s.Sections)
	s.Accounts = s.Accounts.Normalize()
	s.Positions = s.Positions.Normalize()
	if !s.All {
		s.Sections = forceParentSections(s.Sections)
	}
	return s
}

// forceParentSections appends, in canonical AllSections order, the parent
// dictionary sections required by the included account-addressed sections.
// Activity history and all-or-nothing trading are coupled: selecting either
// selects both, and trading ignores account selectors.
func forceParentSections(sections []Section) []Section {
	has := make(map[Section]bool, len(sections))
	for _, section := range sections {
		has[section] = true
	}
	if !has[SectionAccountsGroups] {
		for _, section := range accountAddressedSections {
			if has[section] {
				has[SectionAccountsGroups] = true
				break
			}
		}
	}
	if has[SectionTrading] {
		has[SectionAccountsGroups] = true
		has[SectionActivityHistory] = true
	}
	if has[SectionActivityHistory] {
		has[SectionGeneralSettings] = true
		has[SectionTrading] = true
	}
	out := make([]Section, 0, len(has))
	for _, section := range AllSections {
		if has[section] {
			out = append(out, section)
		}
	}
	return out
}

// Normalize trims and deduplicates the selector's code sets.
func (s EntitySelector) Normalize() EntitySelector {
	s.Accounts = normalizeStrings(s.Accounts)
	s.Groups = normalizeStrings(s.Groups)
	return s
}

// Empty reports whether no explicit account or group code filter is set.
func (s EntitySelector) Empty() bool {
	return len(s.Accounts) == 0 && len(s.Groups) == 0
}

// FilterData returns a copy of data holding only the rows scope includes.
// Dictionaries (assets, principals) always travel so machine-record foreign keys
// resolve; account-addressed rows are narrowed by the relevant selector.
func FilterData(data Data, scope Scope) Data {
	scope = scope.Normalize()
	groupByAccount := accountGroupMap(data.Accounts)
	out := Data{}

	// Asset classes, assets and principals are dictionaries every fact may
	// reference; they always travel so foreign keys resolve on import, regardless
	// of section.
	out.AssetClasses = append([]domain.AssetClass(nil), data.AssetClasses...)
	out.Assets = append([]Asset(nil), data.Assets...)
	out.Principals = append([]domain.Principal(nil), data.Principals...)

	if scope.Included(SectionAccountsGroups) {
		out.Accounts = filterAccounts(data.Accounts, scope.Accounts)
		out.Groups = filterGroups(data.Groups, out.Accounts, scope.Accounts)
		out.DefaultGroupCurrency = data.DefaultGroupCurrency
		for _, receipt := range data.AccountPnlResetReceipts {
			if selectorMatchesAccount(scope.Accounts, receipt.Account, groupByAccount) {
				out.AccountPnlResetReceipts = append(out.AccountPnlResetReceipts, receipt)
			}
		}
	}
	if scope.Included(SectionPositions) {
		out.Balances = filterBalances(data.Balances, scope.Positions, groupByAccount)
	}
	if scope.Included(SectionRiskLimits) {
		out.RateLimits = filterRateLimits(data.RateLimits, scope.Accounts, groupByAccount)
		out.OrderSizeLimits = filterOrderSizeLimits(data.OrderSizeLimits, scope.Accounts, groupByAccount)
		out.PositionLimits = filterPositionLimits(data.PositionLimits, scope.Accounts, groupByAccount)
		out.SpotFundsPnlBoundsLimits = filterSpotFundsPnlBoundsLimits(
			data.SpotFundsPnlBoundsLimits,
			scope.Accounts,
			groupByAccount,
		)
		out.SpotFundsUnrealizedPnlBoundsLimits = filterSpotFundsPnlBoundsLimits(
			data.SpotFundsUnrealizedPnlBoundsLimits,
			scope.Accounts,
			groupByAccount,
		)
		out.SpotFundsTotalPnlBoundsLimits = filterSpotFundsPnlBoundsLimits(
			data.SpotFundsTotalPnlBoundsLimits,
			scope.Accounts,
			groupByAccount,
		)
	}
	if scope.Included(SectionMarketData) {
		out.MarketDataInstances = append([]MarketDataInstance(nil),
			data.MarketDataInstances...)
		out.MarketDataInstruments = append([]MarketDataInstrument(nil),
			data.MarketDataInstruments...)
	}
	if scope.Included(SectionGeneralSettings) {
		if data.McpAccess != nil {
			out.McpAccess = make(map[string]bool, len(data.McpAccess))
			for command, enabled := range data.McpAccess {
				out.McpAccess[command] = enabled
			}
		}
		out.Settings = append([]SettingEntry(nil), data.Settings...)
		out.SigningKeys = append([]SigningKey(nil), data.SigningKeys...)
		out.ScheduledJobs = make([]scheduler.Job, len(data.ScheduledJobs))
		for i, job := range data.ScheduledJobs {
			out.ScheduledJobs[i] = job.Clone()
		}
	}
	if scope.Included(SectionActivityHistory) {
		out.Alerts = make([]ActionableAlert, len(data.Alerts))
		for i, a := range data.Alerts {
			a.Payload = append(json.RawMessage(nil), a.Payload...)
			a.ReadStates = cloneAlertMarks(a.ReadStates)
			a.Deliveries = cloneAlertMarks(a.Deliveries)
			out.Alerts[i] = a
		}
		out.Adjustments = filterAdjustments(data.Adjustments, scope.Accounts, groupByAccount)
		out.Orders = filterOrders(data.Orders, scope.Accounts, groupByAccount)
		orderIDs := make(map[domain.ExternalID]bool, len(out.Orders))
		for _, rec := range out.Orders {
			orderIDs[rec.Order.ExternalID] = true
		}
		out.OrderEvents = filterOrderEvents(data.OrderEvents, orderIDs)
		for _, review := range data.OrderReviews {
			if orderIDs[review.Order] {
				out.OrderReviews = append(out.OrderReviews, review)
			}
		}
		out.ExecutionReports = filterExecutionReports(data.ExecutionReports, orderIDs)
		reportIDs := make(map[domain.ExternalID]bool, len(out.ExecutionReports))
		for _, report := range out.ExecutionReports {
			reportIDs[report.ExternalID] = true
		}
		eventIDs := make(map[domain.ExternalID]bool, len(out.OrderEvents))
		for _, event := range out.OrderEvents {
			eventIDs[event.ExternalID] = true
		}
		out.ExecutionReportEvents = filterExecutionReportEvents(
			data.ExecutionReportEvents,
			reportIDs,
			eventIDs,
		)
		out.Trades = filterTrades(data.Trades, orderIDs)
	}
	if scope.Included(SectionTrading) {
		out.TradingConnections = append([]TradingConnection(nil),
			data.TradingConnections...)
		out.TradingInstruments = append([]TradingInstrument(nil),
			data.TradingInstruments...)
		out.TradingAccess = append([]TradingAccess(nil), data.TradingAccess...)
		out.TestExecutionPolicies = make([]TestExecutionPolicy, 0, len(data.TestExecutionPolicies))
		for _, policy := range data.TestExecutionPolicies {
			policy.Rules = append(json.RawMessage(nil), policy.Rules...)
			out.TestExecutionPolicies = append(out.TestExecutionPolicies, policy)
		}
		out.VenueOrders = append([]VenueOrder(nil), data.VenueOrders...)
	}
	if scope.Included(SectionAuditLog) {
		out.Audit = filterAudit(data.Audit, scope.Accounts, groupByAccount)
		if scope.Accounts.All {
			out.ScheduledExecutions = make([]scheduler.Execution, len(data.ScheduledExecutions))
			for i, execution := range data.ScheduledExecutions {
				out.ScheduledExecutions[i] = execution.Clone()
			}
		}
	}
	return out
}

// ActionableAlert is a portable open event. ReadStates is keyed by the trusted
// principal code; Deliveries maps a channel name to its failure status. Neither
// map contains local session identities or internal database keys.
type ActionableAlert struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	At         time.Time       `json:"at"`
	Source     domain.Source   `json:"source"`
	Payload    json.RawMessage `json:"payload"`
	ReadStates map[string]bool `json:"readStates"`
	Deliveries map[string]bool `json:"deliveries"`
}

func cloneAlertMarks(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func normalizeSections(in []Section) []Section {
	seen := make(map[Section]bool, len(in))
	out := make([]Section, 0, len(in))
	for _, section := range in {
		section = Section(strings.TrimSpace(string(section)))
		if section == "" || seen[section] {
			continue
		}
		seen[section] = true
		out = append(out, section)
	}
	return out
}

func normalizeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, value := range in {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// accountGroupMap maps each account code to its group code so a selector can
// match an account by the group it belongs to.
func accountGroupMap(accounts []Account) map[domain.AccountID]string {
	out := make(map[domain.AccountID]string, len(accounts))
	for _, account := range accounts {
		out[domain.AccountID(account.Code)] = account.GroupCode
	}
	return out
}

// selectorMatchesAccount reports whether the account code is included by the
// selector, by direct code match or by its group code.
func selectorMatchesAccount(
	selector EntitySelector,
	account domain.AccountID,
	groupByAccount map[domain.AccountID]string,
) bool {
	if selector.All || selector.Empty() {
		return true
	}
	if slices.Contains(selector.Accounts, account.String()) {
		return true
	}
	group := groupByAccount[account]
	return group != "" && slices.Contains(selector.Groups, group)
}

func filterAccounts(accounts []Account, selector EntitySelector) []Account {
	groupByAccount := accountGroupMap(accounts)
	out := make([]Account, 0, len(accounts))
	for _, account := range accounts {
		if selectorMatchesAccount(selector, domain.AccountID(account.Code), groupByAccount) {
			out = append(out, account)
		}
	}
	return out
}

// filterGroups keeps the groups referenced by the selected accounts (and any
// group named directly in the selector), so a restored account's group link
// always resolves.
func filterGroups(
	groups []AccountGroup,
	accounts []Account,
	selector EntitySelector,
) []AccountGroup {
	if selector.All || selector.Empty() {
		return append([]AccountGroup(nil), groups...)
	}
	needed := make(map[string]bool, len(selector.Groups)+len(accounts))
	for _, code := range selector.Groups {
		needed[code] = true
	}
	for _, account := range accounts {
		if account.GroupCode != "" {
			needed[account.GroupCode] = true
		}
	}
	out := make([]AccountGroup, 0, len(groups))
	for _, group := range groups {
		if needed[group.Code] {
			out = append(out, group)
		}
	}
	return out
}

func filterBalances(
	balances []Balance,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []Balance {
	out := make([]Balance, 0, len(balances))
	for _, balance := range balances {
		if selectorMatchesAccount(selector, balance.Account, groupByAccount) {
			balance.ShortProceeds = slices.Clone(balance.ShortProceeds)
			out = append(out, balance)
		}
	}
	return out
}

func filterRateLimits(
	limits []domain.LimitRate,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []domain.LimitRate {
	out := make([]domain.LimitRate, 0, len(limits))
	for _, limit := range limits {
		if matchLimitAccount(selector, limit.Account, groupByAccount) {
			out = append(out, limit)
		}
	}
	return out
}

func filterOrderSizeLimits(
	limits []domain.LimitOrderSize,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []domain.LimitOrderSize {
	out := make([]domain.LimitOrderSize, 0, len(limits))
	for _, limit := range limits {
		if matchLimitAccount(selector, limit.Account, groupByAccount) {
			out = append(out, limit)
		}
	}
	return out
}

func filterPositionLimits(
	limits []domain.LimitPosition,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []domain.LimitPosition {
	out := make([]domain.LimitPosition, 0, len(limits))
	for _, limit := range limits {
		if selectorMatchesAccount(selector, limit.Account, groupByAccount) {
			out = append(out, limit)
		}
	}
	return out
}

// SpotFundsPnlBounds returns the P&L-bounds barriers of every axis, in
// domain.SpotFundsPnlAxes order, each stamped with the axis of its list.
func (d Data) SpotFundsPnlBounds() []domain.LimitSpotFundsPnlBounds {
	out := make([]domain.LimitSpotFundsPnlBounds, 0,
		len(d.SpotFundsPnlBoundsLimits)+
			len(d.SpotFundsUnrealizedPnlBoundsLimits)+
			len(d.SpotFundsTotalPnlBoundsLimits))
	out = appendSpotFundsPnlBounds(
		out, domain.SpotFundsPnlAxisRealized, d.SpotFundsPnlBoundsLimits,
	)
	out = appendSpotFundsPnlBounds(
		out, domain.SpotFundsPnlAxisUnrealized, d.SpotFundsUnrealizedPnlBoundsLimits,
	)
	return appendSpotFundsPnlBounds(
		out, domain.SpotFundsPnlAxisTotal, d.SpotFundsTotalPnlBoundsLimits,
	)
}

func appendSpotFundsPnlBounds(
	out []domain.LimitSpotFundsPnlBounds,
	axis domain.SpotFundsPnlAxis,
	limits []domain.LimitSpotFundsPnlBounds,
) []domain.LimitSpotFundsPnlBounds {
	for _, limit := range limits {
		limit.Axis = axis
		out = append(out, limit)
	}
	return out
}

// SetSpotFundsPnlBounds files limits into the per-axis lists by their axis,
// replacing what the lists held. A listed barrier keeps no axis of its own,
// as after decoding an archive. A barrier of an unknown axis is an error
// wrapping domain.ErrInvalid.
func (d *Data) SetSpotFundsPnlBounds(limits []domain.LimitSpotFundsPnlBounds) error {
	var realized, unrealized, total []domain.LimitSpotFundsPnlBounds
	for _, limit := range limits {
		axis := limit.Axis
		limit.Axis = ""
		switch axis {
		case domain.SpotFundsPnlAxisRealized:
			realized = append(realized, limit)
		case domain.SpotFundsPnlAxisUnrealized:
			unrealized = append(unrealized, limit)
		case domain.SpotFundsPnlAxisTotal:
			total = append(total, limit)
		default:
			return fmt.Errorf(
				"backup: unknown spot funds pnl axis %q: %w", axis, domain.ErrInvalid,
			)
		}
	}
	d.SpotFundsPnlBoundsLimits = realized
	d.SpotFundsUnrealizedPnlBoundsLimits = unrealized
	d.SpotFundsTotalPnlBoundsLimits = total
	return nil
}

func filterSpotFundsPnlBoundsLimits(
	limits []domain.LimitSpotFundsPnlBounds,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []domain.LimitSpotFundsPnlBounds {
	out := make([]domain.LimitSpotFundsPnlBounds, 0, len(limits))
	for _, limit := range limits {
		if matchSpotFundsPnlBoundsLimit(selector, limit, groupByAccount) {
			out = append(out, limit)
		}
	}
	return out
}

func matchSpotFundsPnlBoundsLimit(
	selector EntitySelector,
	limit domain.LimitSpotFundsPnlBounds,
	groupByAccount map[domain.AccountID]string,
) bool {
	if limit.Account != "" {
		return selectorMatchesAccount(selector, limit.Account, groupByAccount)
	}
	if limit.AccountGroup != "" {
		return selectorMatchesGroup(selector, limit.AccountGroup, groupByAccount)
	}
	return selector.All || selector.Empty()
}

func selectorMatchesGroup(
	selector EntitySelector,
	group string,
	groupByAccount map[domain.AccountID]string,
) bool {
	if selector.All || selector.Empty() {
		return true
	}
	if slices.Contains(selector.Groups, group) {
		return true
	}
	for _, account := range selector.Accounts {
		if groupByAccount[domain.AccountID(account)] == group {
			return true
		}
	}
	return false
}

// matchLimitAccount keeps scope-wide barriers (empty account axis) whenever the
// selector imposes no narrowing, and account-bound barriers when the account
// matches. This mirrors the old EAV behaviour on the typed barriers.
func matchLimitAccount(
	selector EntitySelector,
	account domain.AccountID,
	groupByAccount map[domain.AccountID]string,
) bool {
	if account == "" {
		return selector.All || selector.Empty()
	}
	return selectorMatchesAccount(selector, account, groupByAccount)
}

func filterAdjustments(
	adjustments []domain.AccountAdjustmentRecord,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []domain.AccountAdjustmentRecord {
	out := make([]domain.AccountAdjustmentRecord, 0, len(adjustments))
	for _, adjustment := range adjustments {
		if selectorMatchesAccount(selector, adjustment.Account, groupByAccount) {
			out = append(out, adjustment)
		}
	}
	return out
}

func filterOrders(
	orders []OrderRecord,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []OrderRecord {
	out := make([]OrderRecord, 0, len(orders))
	for _, rec := range orders {
		if selectorMatchesAccount(selector, rec.Order.Account, groupByAccount) {
			out = append(out, rec)
		}
	}
	return out
}

func filterOrderEvents(
	events []domain.OrderEvent,
	orderIDs map[domain.ExternalID]bool,
) []domain.OrderEvent {
	out := make([]domain.OrderEvent, 0, len(events))
	for _, event := range events {
		if orderIDs[event.Order] {
			out = append(out, event)
		}
	}
	return out
}

func filterExecutionReports(
	reports []ExecutionReportRecord,
	orderIDs map[domain.ExternalID]bool,
) []ExecutionReportRecord {
	out := make([]ExecutionReportRecord, 0, len(reports))
	for _, report := range reports {
		if orderIDs[report.Order] {
			out = append(out, report)
		}
	}
	return out
}

func filterExecutionReportEvents(
	links []ExecutionReportEventLink,
	reportIDs map[domain.ExternalID]bool,
	eventIDs map[domain.ExternalID]bool,
) []ExecutionReportEventLink {
	out := make([]ExecutionReportEventLink, 0, len(links))
	for _, link := range links {
		if reportIDs[link.Report] && eventIDs[link.Event] {
			out = append(out, link)
		}
	}
	return out
}

func filterTrades(
	trades []domain.Trade,
	orderIDs map[domain.ExternalID]bool,
) []domain.Trade {
	out := make([]domain.Trade, 0, len(trades))
	for _, trade := range trades {
		if orderIDs[trade.Order] {
			out = append(out, trade)
		}
	}
	return out
}

func filterAudit(
	rows []domain.AuditRow,
	selector EntitySelector,
	groupByAccount map[domain.AccountID]string,
) []domain.AuditRow {
	out := make([]domain.AuditRow, 0, len(rows))
	for _, row := range rows {
		if row.Account == "" {
			if selector.All || selector.Empty() {
				out = append(out, row)
			}
			continue
		}
		if selectorMatchesAccount(selector, row.Account, groupByAccount) {
			out = append(out, row)
		}
	}
	return out
}
