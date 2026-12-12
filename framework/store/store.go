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

// Package store defines the pluggable database connector seam for Pit Officer.
// The seam is built around the Realm choke-point: a Store opens a backend, and
// every table operation hangs off a realm-scoped RealmStore obtained through
// Store.ForRealm. One schema or database holds exactly one realm, so business
// uniqueness is per realm automatically and the realm is never a per-row column.
//
// Concrete connectors can live outside this module. The seam is kept narrow and
// backend-agnostic. framework/store/schema owns the canonical DDL and isolates
// the few per-backend SQL tokens behind its Dialect interface, so a different
// backend can slot in without touching the node or backend layers.
//
// Identity model surfaced by this interface: dictionaries (accounts, groups,
// assets, principals, market-data instances, signing keys) are addressed by
// their public code; machine records (orders, trades, order events,
// adjustments, audit rows) are addressed by their opaque external id. The
// internal surrogate key never crosses the interface boundary. The engine ids
// are internal too: they are populated on the entity the engine layer rebuilds
// its tree from (and read back for that internal use), but they are never
// serialized (json:"-") and are never a public handle.
package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
)

// AuditEntry is the input to AppendAudit: the fields the caller supplies for a
// new audit record. The store assigns the surrogate key, the external id, and
// the timestamp. Account and Actor are optional dictionary references by code,
// snapshot strings, preserved unchanged when dictionaries are later deleted.
type AuditEntry struct {
	// AccountIdentity and GroupIdentity snapshot the actual target at the
	// authoritative operation. Zero marks an unavailable identity, not an
	// unowned target. Readers must never infer these values from codes.
	AccountIdentity domain.EngineAccountID
	GroupIdentity   domain.EngineGroupID
	// OrderID is the opaque public order handle for a trading decision.
	// It is empty for actions that do not describe an order decision.
	OrderID string
	// Verdict is accept, reject or review for a decision, empty otherwise.
	Verdict domain.Verdict
	// RejectCode is the primary engine reject code; empty for accepted decisions.
	RejectCode string
	// Actor is the code of the principal who initiated the action; empty for a
	// system-initiated action.
	Actor string
	// ActorTitle is the actor title captured at write time.
	ActorTitle string
	// Action is the category of the recorded action.
	Action domain.AuditAction
	// Account is the code of the account the action targeted, if any.
	Account domain.AccountID
	// AccountTitle is the account title captured at write time.
	AccountTitle string
	// Asset is the code of the asset the action targeted, if any.
	Asset string
	// Group is the code of the account group the action targeted, if any. Group
	// actions carry no account, so this is the only structured handle a reader
	// can select them by; without it a group's rows are only reachable through
	// a substring match on Detail, which a crafted code can spoof.
	Group string
	// Detail is the description of the action, built with
	// domain.NewAuditDetail; the store rejects one that does not render.
	Detail domain.AuditDetail
	// Source is the channel that initiated the action.
	Source domain.Source
}

// AccountStatusAudit records a transition using the destination identity.
func AccountStatusAudit(account domain.Account, archived bool) AuditEntry {
	detail := domain.AuditDetailReactivateAccount
	if archived {
		detail = domain.AuditDetailArchiveAccount
	}
	return AuditEntry{
		Action:          domain.AuditActionUpdateAccount,
		AccountIdentity: account.EngineAccountID,
		Account:         account.Code,
		AccountTitle:    account.Title,
		Detail:          domain.NewAuditDetail(detail, domain.AuditDetailParams{"account": account.Code.String()}),
	}
}

// EventAttestor signs or intentionally skips one just-appended order event
// before the surrounding store transaction commits.
type EventAttestor func(
	ctx context.Context, event domain.OrderEvent,
) (domain.EventAttestation, bool, error)

// AccountAdjustmentPersistence records exactly one accepted or rejected
// outcome. Only an acceptance changes balances, as in RecordAccountAdjustment.
type AccountAdjustmentPersistence struct {
	Adjustment domain.AccountAdjustmentRecord
	Audit      AuditEntry
}

// TextMatcher is a parsed user text pattern. Fragments are literal text
// fragments that must appear in order. AnchorStart requires the first fragment
// to match from the value start; AnchorEnd requires the final fragment to end
// at the value end.
type TextMatcher struct {
	Fragments   []string
	AnchorStart bool
	AnchorEnd   bool
}

// LikeEscape is the escape character LikePattern writes before a literal
// '%', '_' or itself. A store names it in its LIKE clause's ESCAPE.
const LikeEscape = '\\'

// LikePattern returns a SQL-dialect-independent pattern: non-empty literal
// fragments are escaped and joined by '%', with a leading '%' unless AnchorStart
// and a trailing '%' unless AnchorEnd. Empty fragments are skipped. If no
// non-empty fragment remains, it returns ("", false): the matcher restricts
// nothing and the store adds no clause.
//
// The LIKE operator, ESCAPE clause, case handling and placeholders stay with
// each store. SQLite's LIKE folds ASCII case; PostgreSQL's does not.
func (m TextMatcher) LikePattern() (string, bool) {
	fragments := make([]string, 0, len(m.Fragments))
	for _, fragment := range m.Fragments {
		if fragment != "" {
			fragments = append(fragments, escapeLike(fragment))
		}
	}
	if len(fragments) == 0 {
		return "", false
	}
	var b strings.Builder
	if !m.AnchorStart {
		b.WriteByte('%')
	}
	for i, fragment := range fragments {
		if i > 0 {
			b.WriteByte('%')
		}
		b.WriteString(fragment)
	}
	if !m.AnchorEnd {
		b.WriteByte('%')
	}
	return b.String(), true
}

func escapeLike(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case LikeEscape, '%', '_':
			b.WriteRune(LikeEscape)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// The bounds TextMatcher.Validate holds a list filter's matcher to.
const (
	// TextMatcherMaxFragments is the most fragments a TextMatcher takes. It
	// bounds the wildcards of the LIKE pattern the store matches rows against.
	TextMatcherMaxFragments = 16
	// TextMatcherMaxRunes is the most code points a TextMatcher's fragments
	// hold together: the longest text the domain stores. No stored code, title,
	// notes or block reason is longer, so a longer filter can match nothing.
	TextMatcherMaxRunes = max(domain.MaxNotesRunes, domain.MaxReasonRunes)
)

// Empty reports whether the matcher has no literal fragments or anchors.
func (m TextMatcher) Empty() bool {
	return len(m.Fragments) == 0 && !m.AnchorStart && !m.AnchorEnd
}

// Validate reports whether the matcher is within the list-filter bounds: at
// most TextMatcherMaxFragments fragments, holding at most TextMatcherMaxRunes
// code points together, with no NUL byte in any fragment, so the store never
// matches rows against an unbounded or truncated pattern. field names the
// filter in the returned error. It is the core rule
// the MCP list tools and REST apply, through their list filter's Validate,
// before the read; REST does not check it while it parses the query.
func (m TextMatcher) Validate(field string) error {
	if len(m.Fragments) > TextMatcherMaxFragments {
		return fmt.Errorf(
			"%s: %d fragments, at most %d: %w",
			field, len(m.Fragments), TextMatcherMaxFragments, domain.ErrInvalid,
		)
	}
	runes := 0
	for _, fragment := range m.Fragments {
		if strings.ContainsRune(fragment, '\x00') {
			return fmt.Errorf("%s: fragment contains a NUL byte: %w", field, domain.ErrInvalid)
		}
		runes += utf8.RuneCountInString(fragment)
	}
	if runes > TextMatcherMaxRunes {
		return fmt.Errorf(
			"%s: %d code points, at most %d: %w",
			field, runes, TextMatcherMaxRunes, domain.ErrInvalid,
		)
	}
	return nil
}

// ExactTextMatcher returns a matcher that requires value verbatim, anchored at
// both ends. An empty value yields the empty (unrestricted) matcher. It is the
// single constructor for an exact text filter, so connectors and the backend
// merge never re-derive one from a raw string.
func ExactTextMatcher(value string) TextMatcher {
	if value == "" {
		return TextMatcher{}
	}
	return TextMatcher{
		Fragments:   []string{value},
		AnchorStart: true,
		AnchorEnd:   true,
	}
}

// ExactLiteral returns the sole nonempty fragment of a fully anchored matcher,
// or an empty string when the matcher names no single value.
func (m TextMatcher) ExactLiteral() string {
	if !m.AnchorStart || !m.AnchorEnd {
		return ""
	}
	var literal string
	for _, fragment := range m.Fragments {
		if fragment == "" {
			continue
		}
		if literal != "" {
			return ""
		}
		literal = fragment
	}
	return literal
}

// StatusFilter narrows rows by blocked state.
type StatusFilter string

const (
	// StatusFilterAll leaves blocked state unrestricted.
	StatusFilterAll StatusFilter = ""
	// StatusFilterActive selects rows that are not blocked.
	StatusFilterActive StatusFilter = "active"
	// StatusFilterBlocked selects rows that are blocked.
	StatusFilterBlocked StatusFilter = "blocked"
)

// validateStatus reports whether status is one of the StatusFilter constants.
// The list filters that carry a status call it from their Validate; REST
// checks the same value while it parses the query, so a rule change has to
// reach both.
func validateStatus(status StatusFilter) error {
	switch status {
	case StatusFilterAll, StatusFilterActive, StatusFilterBlocked:
		return nil
	default:
		return fmt.Errorf("status: unknown value %q: %w", status, domain.ErrInvalid)
	}
}

// CountFilter narrows rows by whether an aggregate count is zero or non-zero.
type CountFilter string

const (
	// CountFilterAll leaves the aggregate unrestricted.
	CountFilterAll CountFilter = ""
	// CountFilterHas selects rows with at least one aggregate member.
	CountFilterHas CountFilter = "has"
	// CountFilterNone selects rows with no aggregate members.
	CountFilterNone CountFilter = "none"
)

// VenueFilterMode selects how rows are narrowed by their trading connection
// link: an order's or a trade's order's venue link, or an account's or a
// group's access grant.
type VenueFilterMode string

const (
	// VenueFilterAll leaves the connection link unrestricted.
	VenueFilterAll VenueFilterMode = ""
	// VenueFilterAny selects rows linked to at least one connection.
	VenueFilterAny VenueFilterMode = "any"
	// VenueFilterNone selects rows linked to no connection.
	VenueFilterNone VenueFilterMode = "none"
	// VenueFilterConnection selects rows linked to the given connection.
	VenueFilterConnection VenueFilterMode = "connection"
)

// VenueFilter narrows list rows by the trading connections they are linked to;
// each list defines its link. Connection mode requires ConnectionID; other
// modes require it to be zero.
type VenueFilter struct {
	Mode VenueFilterMode
	// ConnectionID is the connection's external id, set only in connection mode.
	ConnectionID domain.ExternalID
}

// Validate reports whether the filter is well formed: connection mode names a
// connection id, every other mode names none, and the mode is one of the
// VenueFilterMode constants. It is the one place these rules are decided: a
// protocol calls it, through its list filter's Validate, before the read, and
// a connector calls it before it builds its query.
func (f VenueFilter) Validate() error {
	if f.Mode != VenueFilterConnection && !f.ConnectionID.IsZero() {
		return fmt.Errorf("store: venue connection id requires connection mode: %w", domain.ErrInvalid)
	}
	switch f.Mode {
	case VenueFilterAll, VenueFilterAny, VenueFilterNone:
		return nil
	case VenueFilterConnection:
		if f.ConnectionID.IsZero() {
			return fmt.Errorf("store: venue connection mode requires a connection id: %w", domain.ErrInvalid)
		}
		return nil
	default:
		return fmt.Errorf("store: unknown venue filter mode %q: %w", f.Mode, domain.ErrInvalid)
	}
}

// CountRangeFilter narrows rows by an aggregate count value.
type CountRangeFilter struct {
	Min          *int
	Max          *int
	Equal        *int
	NotEqual     *int
	MinExclusive bool
	MaxExclusive bool
}

// Empty returns true when the aggregate count is unrestricted.
func (f CountRangeFilter) Empty() bool {
	return f.Min == nil && f.Max == nil && f.Equal == nil && f.NotEqual == nil
}

// Validate reports whether the bounds can select a count: every set bound is
// not negative, and Min does not exceed Max when both are set. field names the
// filter in the returned error. It is the core rule the MCP list tools and
// REST apply, through their list filter's Validate, before the read; REST also
// checks the same values while it parses the query, so a rule change has to
// reach both.
func (f CountRangeFilter) Validate(field string) error {
	for _, bound := range []struct {
		name  string
		value *int
	}{{"min", f.Min}, {"max", f.Max}, {"equal", f.Equal}, {"notEqual", f.NotEqual}} {
		if bound.value != nil && *bound.value < 0 {
			return fmt.Errorf("%s.%s: %d is negative: %w", field, bound.name, *bound.value, domain.ErrInvalid)
		}
	}
	if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		return fmt.Errorf("%s: min %d is greater than max %d: %w", field, *f.Min, *f.Max, domain.ErrInvalid)
	}
	return nil
}

// DecimalRangeFilter narrows rows by a plain decimal value. Bounds are exact
// decimal strings that Validate checks; the connector compares them
// numerically (the column carries a numeric collation), never an encoded key.
type DecimalRangeFilter struct {
	Min          *string
	Max          *string
	Equal        *string
	NotEqual     *string
	MinExclusive bool
	MaxExclusive bool
}

// Empty returns true when the decimal value is unrestricted.
func (f DecimalRangeFilter) Empty() bool {
	return f.Min == nil && f.Max == nil && f.Equal == nil && f.NotEqual == nil
}

// Validate reports whether the bounds form a decimal range: every set bound is
// a decimal the engine can hold, written in at most 64 characters
// (domain.ParseEngineDecimal), and Min does not exceed Max numerically when
// both are set. field names the filter in the returned error. It is the core
// rule the MCP list tools and REST apply, through their list filter's
// Validate, before the read. REST checks the same bounds while parsing the
// query to identify the invalid field.
func (f DecimalRangeFilter) Validate(field string) error {
	var minValue, maxValue decimal.Decimal
	for _, bound := range []struct {
		name  string
		value *string
		into  *decimal.Decimal
	}{
		{"min", f.Min, &minValue}, {"max", f.Max, &maxValue},
		{"equal", f.Equal, nil}, {"notEqual", f.NotEqual, nil},
	} {
		if bound.value == nil {
			continue
		}
		parsed, err := domain.ParseEngineDecimal(*bound.value)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", field, bound.name, err)
		}
		if bound.into != nil {
			*bound.into = parsed
		}
	}
	if f.Min != nil && f.Max != nil && minValue.GreaterThan(maxValue) {
		return fmt.Errorf("%s: min %s is greater than max %s: %w", field, *f.Min, *f.Max, domain.ErrInvalid)
	}
	return nil
}

// DenominatedDecimalRangeFilter narrows rows by a decimal value that is only
// comparable within a single denomination. Currency is the asset code the
// bounds are expressed in; a row denominated in any other asset is excluded
// rather than compared across denominations, and so is a row with no
// denomination at all. Currency carries no default: a bare number cannot be
// compared against a denominated column, so Validate rejects a non-empty Range
// without one.
type DenominatedDecimalRangeFilter struct {
	Range    DecimalRangeFilter
	Currency string
}

// Empty returns true when the decimal value is unrestricted.
func (f DenominatedDecimalRangeFilter) Empty() bool { return f.Range.Empty() }

// Validate reports whether the filter carries the denomination its bounds need.
// field names the filter for the returned error.
func (f DenominatedDecimalRangeFilter) Validate(field string) error {
	if !f.Range.Empty() && f.Currency == "" {
		return fmt.Errorf("%s: %w", field, ErrCurrencyRequired)
	}
	return nil
}

// ErrCurrencyRequired reports a threshold on a denominated value that names no
// currency to compare in.
var ErrCurrencyRequired = fmt.Errorf(
	"currency is required to compare this value: %w", domain.ErrInvalid,
)

// TimeRangeFilter narrows rows by RFC3339Nano UTC text timestamps.
type TimeRangeFilter struct {
	Min          *time.Time
	Max          *time.Time
	MinExclusive bool
	MaxExclusive bool
}

// Empty returns true when the timestamp is unrestricted.
func (f TimeRangeFilter) Empty() bool {
	return f.Min == nil && f.Max == nil
}

// Validate reports whether the bounds form a time range: Min is not after Max
// when both are set. field names the filter in the returned error. It is the
// core rule the MCP list tools and REST apply, through their list filter's
// Validate, before the read; REST also checks the same values while it parses
// the query, so a rule change has to reach both.
func (f TimeRangeFilter) Validate(field string) error {
	if f.Min != nil && f.Max != nil && f.Min.After(*f.Max) {
		return fmt.Errorf(
			"%s: min %s is after max %s: %w", field,
			f.Min.Format(time.RFC3339Nano), f.Max.Format(time.RFC3339Nano), domain.ErrInvalid,
		)
	}
	return nil
}

// SortSpec describes a whitelisted table sort key.
type SortSpec struct {
	Column     string
	Descending bool
}

// Empty returns true when the natural table order should be used.
func (s SortSpec) Empty() bool {
	return s.Column == ""
}

// Validate reports whether the sort names a column the list read accepts: an
// empty Column keeps the natural order, and any other must be in keys, the
// list's closed key set (AccountSortKeys and its siblings). It is the core
// rule the MCP list tools and REST apply, through their list filter's
// Validate, before the read; REST also checks the same column while it parses
// the query, so a rule change has to reach both.
func (s SortSpec) Validate(keys map[string]struct{}) error {
	if s.Column == "" {
		return nil
	}
	if _, ok := keys[s.Column]; !ok {
		return fmt.Errorf("sort: unknown column %q: %w", s.Column, domain.ErrInvalid)
	}
	return nil
}

// AssetSortKeys returns the supported sort columns for the asset list.
func AssetSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"assetClass": {},
		"code":       {},
		"title":      {},
	}
}

// AssetClassSortKeys returns the supported sort columns for the assetclass list.
func AssetClassSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"assetCount": {},
		"code":       {},
		"title":      {},
	}
}

// PolicySortKeys returns the supported sort columns for the policy list.
func PolicySortKeys() map[string]struct{} {
	return map[string]struct{}{
		"account":      {},
		"accountGroup": {},
		"asset":        {},
		"lowerBound":   {},
		"maxNotional":  {},
		"maxOrders":    {},
		"maxPosition":  {},
		"maxQuantity":  {},
		"policy":       {},
		"scope":        {},
		"upperBound":   {},
	}
}

// AdjustmentSortKeys returns the supported sort columns for the adjustment list.
func AdjustmentSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"account":   {},
		"asset":     {},
		"at":        {},
		"principal": {},
		"source":    {},
		"status":    {},
		"type":      {},
	}
}

// PageSpec describes a server-side page window.
type PageSpec struct {
	Limit  int
	Offset int
}

// Empty returns true when no LIMIT/OFFSET should be applied.
func (p PageSpec) Empty() bool {
	return p.Limit <= 0 && p.Offset <= 0
}

// Validate reports whether the page window is not negative: Limit and Offset
// are both zero or more. It is the core rule the MCP list tools and REST
// apply, through their list filter's Validate, before the read; REST also
// checks the same values while it parses the query, so a rule change has to
// reach both.
func (p PageSpec) Validate() error {
	if p.Limit < 0 {
		return fmt.Errorf("page.limit: %d is negative: %w", p.Limit, domain.ErrInvalid)
	}
	if p.Offset < 0 {
		return fmt.Errorf("page.offset: %d is negative: %w", p.Offset, domain.ErrInvalid)
	}
	return nil
}

// PageAt returns the window of the 1-based page of limit rows: Offset is
// (page-1)*limit. Both arguments must be positive, and a page whose offset
// would overflow int is invalid. It is the page-to-offset rule that REST's page
// query parameter and the MCP list tools' page argument share; each caller
// keeps its own defaults and cap and settles limit before the call.
func PageAt(limit, page int) (PageSpec, error) {
	if limit <= 0 {
		return PageSpec{}, fmt.Errorf("limit: %d is not positive: %w", limit, domain.ErrInvalid)
	}
	if page <= 0 {
		return PageSpec{}, fmt.Errorf("page: %d is not positive: %w", page, domain.ErrInvalid)
	}
	if page-1 > math.MaxInt/limit {
		return PageSpec{}, fmt.Errorf("page: too large: %w", domain.ErrInvalid)
	}
	return PageSpec{Limit: limit, Offset: (page - 1) * limit}, nil
}

// AccountListFilter narrows account-list reads in the store.
type AccountListFilter struct {
	// GroupCode narrows accounts to one exact group code. A non-nil empty
	// string selects accounts with no assigned group.
	GroupCode        *string
	Code             TextMatcher
	BlockReason      TextMatcher
	Status           StatusFilter
	Position         CountRangeFilter
	Pnl              DenominatedDecimalRangeFilter
	IncludeUnsetPnl  bool
	IncludeHaltedPnl bool
	// Venue narrows accounts by the trading connections they can use, through
	// their own grant or their current group's.
	Venue VenueFilter
	Sort  SortSpec
	Page  PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// It keeps the restricted account itself; IncludeUnowned adds no rows. The
	// zero value restricts nothing. The control plane sets it from its account
	// scope and replaces any value the caller supplies.
	Restriction domain.AccountRestriction
}

// Validate reports whether the filter is one the account list read accepts:
// P&L selection names its denomination and its bounds form a decimal range,
// status is a StatusFilter constant, the position and venue filters are well
// formed, the sort column is in AccountSortKeys, the page window is not
// negative, and the code and block reason matchers are within the TextMatcher
// bounds. The currency rules come first, so a filter that breaks one of them
// reports it whatever else it breaks. It is the core rule set the MCP list
// tool, REST and the store's account list read apply before the read; REST
// also checks the same values while it parses the query, except the engine
// decimal range and the TextMatcher bounds, which it leaves to this rule set,
// so a change to a shared rule has to reach both.
func (f AccountListFilter) Validate() error {
	if err := f.Pnl.Validate("pnl"); err != nil {
		return err
	}
	if (f.IncludeUnsetPnl || f.IncludeHaltedPnl) && f.Pnl.Currency == "" {
		return fmt.Errorf("pnl: %w", ErrCurrencyRequired)
	}
	if err := f.Pnl.Range.Validate("pnl"); err != nil {
		return err
	}
	if err := validateStatus(f.Status); err != nil {
		return err
	}
	if err := f.Position.Validate("position"); err != nil {
		return err
	}
	if err := f.Venue.Validate(); err != nil {
		return err
	}
	if err := f.Sort.Validate(AccountSortKeys()); err != nil {
		return err
	}
	if err := f.Page.Validate(); err != nil {
		return err
	}
	if err := f.Code.Validate("code"); err != nil {
		return err
	}
	return f.BlockReason.Validate("blockReason")
}

// AccountSortKeys returns the closed set of SortSpec columns that the account
// list read accepts, the one set every protocol validates against. Each call
// returns a fresh map.
func AccountSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"blockReason":   {},
		"code":          {},
		"group":         {},
		"positionCount": {},
		"status":        {},
		"title":         {},
		"venueAccess":   {},
	}
}

// AccountListRow is an account row plus list-only aggregates.
type AccountListRow struct {
	Account       domain.Account
	PositionCount int
	// VenueAccess reports a grant on at least one trading connection, the
	// account's own or its current group's.
	VenueAccess bool
}

// AccountListPage is a paged account-list result.
type AccountListPage struct {
	Rows  []AccountListRow
	Total int
}

// AssetListFilter narrows asset-list reads in the store.
type AssetListFilter struct {
	Code  TextMatcher
	Class TextMatcher
	Sort  SortSpec
	Page  PageSpec
}

// AssetListPage is a paged asset-list result.
type AssetListPage struct {
	Rows  []domain.Asset
	Total int
}

// OrderListFilter narrows order-list reads in the store.
type OrderListFilter struct {
	Venue      VenueFilter
	Account    domain.AccountID
	Source     domain.Source
	ExternalID TextMatcher
	Side       *domain.OrderSide
	Status     []domain.OrderStatus
	BaseAsset  TextMatcher
	QuoteAsset TextMatcher
	Amount     DecimalRangeFilter
	Price      DecimalRangeFilter
	At         TimeRangeFilter
	Sort       SortSpec
	Page       PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// Every order has an account, so IncludeUnowned adds no rows. The zero
	// value restricts nothing. The control plane sets it from its account
	// scope and replaces any value the caller supplies.
	Restriction domain.AccountRestriction
}

// Validate reports whether the filter is one the order list read accepts: the
// venue filter is well formed, side is unset or an order side, every status is
// an order lifecycle state named once, the amount, price and time ranges are
// well formed, the sort column is in OrderSortKeys, the page window is not
// negative, and the base and quote asset matchers are within the TextMatcher
// bounds (ExternalID is not bounded: the order list read does not apply it).
// It is the core rule set the MCP list tool and REST apply before the read;
// REST also checks the same values while it parses the query, except a
// repeated status, the engine decimal range and the TextMatcher bounds, which
// it leaves to this rule set, so a change to a shared rule has to reach both.
func (f OrderListFilter) Validate() error {
	if err := f.Venue.Validate(); err != nil {
		return err
	}
	if err := validateSide(f.Side); err != nil {
		return err
	}
	// Only supported statuses enter seen and a repeat ends the loop, so the
	// set never outgrows the supported statuses, however long the list is.
	seen := map[domain.OrderStatus]struct{}{}
	for _, status := range f.Status {
		if !domain.OrderStatusSupported(status) {
			return fmt.Errorf("status: unknown value %q: %w", status, domain.ErrInvalid)
		}
		if _, repeated := seen[status]; repeated {
			return fmt.Errorf("status: %q is repeated: %w", status, domain.ErrInvalid)
		}
		seen[status] = struct{}{}
	}
	if err := f.Amount.Validate("amount"); err != nil {
		return err
	}
	if err := f.Price.Validate("price"); err != nil {
		return err
	}
	if err := f.At.Validate("at"); err != nil {
		return err
	}
	if err := f.Sort.Validate(OrderSortKeys()); err != nil {
		return err
	}
	if err := f.Page.Validate(); err != nil {
		return err
	}
	if err := f.BaseAsset.Validate("baseAsset"); err != nil {
		return err
	}
	return f.QuoteAsset.Validate("quoteAsset")
}

// validateSide reports whether side is unset or one of the domain order sides.
// The order and trade list filters call it from their Validate; REST checks
// the same value while it parses the query, so a rule change has to reach
// both.
func validateSide(side *domain.OrderSide) error {
	if side == nil {
		return nil
	}
	switch *side {
	case domain.OrderSideBuy, domain.OrderSideSell:
		return nil
	default:
		return fmt.Errorf("side: unknown value %q: %w", *side, domain.ErrInvalid)
	}
}

// OrderSortKeys returns the closed set of SortSpec columns that the order list
// read accepts, the one set every protocol validates against. Each call returns
// a fresh map.
func OrderSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"account":     {},
		"amountValue": {},
		"at":          {},
		"baseAsset":   {},
		"price":       {},
		"quoteAsset":  {},
		"side":        {},
		"source":      {},
		"status":      {},
	}
}

// OrderListRow is an order row plus list-only data.
type OrderListRow struct {
	Order domain.Order
	// Signed reports whether the order carries a persisted Ed25519-signed
	// approval envelope (alg "ed25519"); false when unsigned or eSign-off.
	Signed bool
	// VenueConnection is the linked connection's external id; zero when unlinked.
	VenueConnection domain.ExternalID
}

// OrderListPage is a paged order-list result.
type OrderListPage struct {
	Rows  []OrderListRow
	Total int
}

// BalanceListFilter narrows balance-list reads in the store. Available, Held
// and Incoming are quantities of the row's own asset, so the Asset matcher
// already denominates them. AverageEntryPrice and RealizedPnl are denominated
// in the account currency instead, which varies per row, so each carries the
// currency its own bounds are expressed in.
type BalanceListFilter struct {
	// ScopeExactAccount treats an exact Account match as a named account
	// for the scope's List decision. Otherwise Account only filters rows
	// within the scope's restriction.
	ScopeExactAccount bool

	// IncludeUnrealizedPnl asks the node to value the served rows at read
	// time. The store ignores it; it affects no query, sort or page.
	IncludeUnrealizedPnl     bool
	Account                  TextMatcher
	GroupCode                *string
	Asset                    TextMatcher
	Available                DecimalRangeFilter
	Held                     DecimalRangeFilter
	Incoming                 DecimalRangeFilter
	AverageEntryPrice        DenominatedDecimalRangeFilter
	RealizedPnl              DenominatedDecimalRangeFilter
	IncludeUnsetRealizedPnl  bool
	IncludeHaltedRealizedPnl bool
	UpdatedAt                TimeRangeFilter
	Sort                     SortSpec
	Page                     PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// Every balance has an account, so IncludeUnowned adds no rows. The zero
	// value restricts nothing. The control plane sets it from its account
	// scope and replaces any value the caller supplies.
	Restriction domain.AccountRestriction
}

// Validate checks the balance list bounds, denominations, sort and page.
func (f BalanceListFilter) Validate() error {
	if err := f.AverageEntryPrice.Validate("averageEntryPrice"); err != nil {
		return err
	}
	if err := f.RealizedPnl.Validate("realizedPnl"); err != nil {
		return err
	}
	if (f.Sort.Column == "realizedPnl" || f.IncludeUnsetRealizedPnl ||
		f.IncludeHaltedRealizedPnl) && f.RealizedPnl.Currency == "" {
		return fmt.Errorf("realizedPnl: %w", ErrCurrencyRequired)
	}
	for _, field := range []struct {
		name   string
		bounds DecimalRangeFilter
	}{
		{"available", f.Available},
		{"held", f.Held},
		{"incoming", f.Incoming},
		{"averageEntryPrice", f.AverageEntryPrice.Range},
		{"realizedPnl", f.RealizedPnl.Range},
	} {
		if err := field.bounds.Validate(field.name); err != nil {
			return err
		}
	}
	if err := f.Sort.Validate(BalanceSortKeys()); err != nil {
		return err
	}
	if err := f.UpdatedAt.Validate("updatedAt"); err != nil {
		return err
	}
	if err := f.Account.Validate("account"); err != nil {
		return err
	}
	if err := f.Asset.Validate("asset"); err != nil {
		return err
	}
	return f.Page.Validate()
}

// BalanceSortKeys returns the supported balance row sort columns.
func BalanceSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"account":     {},
		"asset":       {},
		"available":   {},
		"held":        {},
		"incoming":    {},
		"realizedPnl": {},
		"updatedAt":   {},
	}
}

// BalanceListRow is a balance row plus list-only data.
type BalanceListRow struct {
	Balance domain.Balance
	// AccountArchived reports an account the engine does not hold.
	AccountArchived            bool
	UnrealizedPnl              string
	UnrealizedPnlHaltReason    domain.PnlHaltReason
	UnrealizedPnlMissingQuotes []string
}

// BalanceListPage is a paged balance-list result.
type BalanceListPage struct {
	Rows  []BalanceListRow
	Total int
}

// CurrencyChange is one currency edit with everything that commits with it.
type CurrencyChange struct {
	// Currency is the new currency asset code; empty clears the currency.
	Currency string
	// PnlResets are the accounts whose realized P&L becomes zero and whose P&L
	// halt is cleared.
	PnlResets []domain.AccountID
	// Audit are the records of the edit, in the order they are appended.
	Audit []AuditEntry
}

// CurrencyChangeBlocker describes the independent reasons one account blocks
// an effective-currency change.
type CurrencyChangeBlocker struct {
	// Account is the account whose current state prevents the change.
	Account domain.AccountID
	// CurrencyValuedLimit reports whether an armed currency-denominated limit
	// applies to the account.
	CurrencyValuedLimit bool
	// Other reports whether economic state, a halt, or an active order also
	// prevents the change.
	Other bool
	// Reasons preserves the facts from the same read that decided the refusal.
	Reasons []domain.CurrencyChangeReason
}

// GroupListFilter narrows account-group list reads in the store.
type GroupListFilter struct {
	Code        TextMatcher
	Notes       TextMatcher
	BlockReason TextMatcher
	Status      StatusFilter
	Position    CountRangeFilter
	Account     CountRangeFilter
	// Venue narrows groups by the trading connections granted to the group
	// itself. The default group is never granted, so only all and none
	// select it.
	Venue VenueFilter
	Sort  SortSpec
	Page  PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// It keeps only the groups the restricted account is a member of, and the
	// account and position counts, their filters and their sort count that
	// member alone. The synthetic default group is no membership group, so a
	// restriction omits it. IncludeUnowned adds no rows. The zero value
	// restricts nothing. The control plane sets it from its account scope and
	// replaces any value the caller supplies.
	Restriction domain.AccountRestriction
}

// Validate reports whether the filter is one the account-group list read
// accepts: status is a StatusFilter constant, the position, account and venue
// filters are well formed, the sort column is in GroupSortKeys, the page
// window is not negative, and the code, notes and block reason matchers are
// within the TextMatcher bounds. It is the core rule set the MCP list tool and
// REST apply before the read; REST also checks the same values while it
// parses the query, except the TextMatcher bounds, which it leaves to this
// rule set, so a change to a shared rule has to reach both.
func (f GroupListFilter) Validate() error {
	if err := validateStatus(f.Status); err != nil {
		return err
	}
	if err := f.Position.Validate("position"); err != nil {
		return err
	}
	if err := f.Account.Validate("account"); err != nil {
		return err
	}
	if err := f.Venue.Validate(); err != nil {
		return err
	}
	if err := f.Sort.Validate(GroupSortKeys()); err != nil {
		return err
	}
	if err := f.Page.Validate(); err != nil {
		return err
	}
	if err := f.Code.Validate("code"); err != nil {
		return err
	}
	if err := f.Notes.Validate("notes"); err != nil {
		return err
	}
	return f.BlockReason.Validate("blockReason")
}

// GroupSortKeys returns the closed set of SortSpec columns that the
// account-group list read accepts, the one set every protocol validates
// against. Each call returns a fresh map.
func GroupSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"accountCount":  {},
		"blockReason":   {},
		"code":          {},
		"notes":         {},
		"positionCount": {},
		"status":        {},
		"title":         {},
		"venueAccess":   {},
	}
}

// GroupListRow is a group row plus list-only aggregates.
type GroupListRow struct {
	Group         domain.AccountGroup
	AccountCount  int
	PositionCount int
	// VenueAccess reports a grant on at least one trading connection to the
	// group itself; always false for the default group.
	VenueAccess bool
}

// GroupListPage is a paged group-list result. Total counts the real groups
// matching the filter; the synthetic default group is not part of Total.
type GroupListPage struct {
	Rows  []GroupListRow
	Total int
}

// AssetClassListFilter narrows asset-class list reads in the store.
type AssetClassListFilter struct {
	Code  TextMatcher
	Notes TextMatcher
	Sort  SortSpec
	Page  PageSpec
}

// AssetClassListRow is an asset-class row plus list-only aggregates.
type AssetClassListRow struct {
	Class      domain.AssetClass
	AssetCount int
}

// AssetClassListPage is a paged asset-class list result. Total counts the
// classes matching the filter before paging.
type AssetClassListPage struct {
	Rows  []AssetClassListRow
	Total int
}

// PolicyKind discriminates the policies flattened into the unified policy
// list: the typed engine barriers and the Officer meta-policy. Its string
// values match the policy constants in the domain package
// (domain.PolicyRateLimit and siblings).
type PolicyKind string

const (
	// PolicyKindRate is the rate-limit barrier.
	PolicyKindRate PolicyKind = "rate_limit"
	// PolicyKindOrderSize is the order-size barrier.
	PolicyKindOrderSize PolicyKind = "order_size_limit"
	// PolicyKindPosition is the per-account, per-asset position barrier.
	PolicyKindPosition PolicyKind = "position_limit"
	// PolicyKindSpotFundsPnlBounds is the SpotFunds self-computed P&L-bounds
	// kill-switch barrier.
	PolicyKindSpotFundsPnlBounds PolicyKind = "spot_funds_pnl_bounds_kill_switch"
	// PolicyKindSpotFundsUnrealizedPnlBounds is the SpotFunds unrealized P&L
	// bounds kill-switch barrier.
	PolicyKindSpotFundsUnrealizedPnlBounds PolicyKind = "spot_funds_unrealized_pnl_bounds_kill_switch"
	// PolicyKindSpotFundsTotalPnlBounds is the SpotFunds total P&L bounds
	// kill-switch barrier.
	PolicyKindSpotFundsTotalPnlBounds PolicyKind = "spot_funds_total_pnl_bounds_kill_switch"
	// PolicyKindSpotFundsLimitMode is the Officer meta-policy that decides
	// whether Spot Funds checks the funds limit, not an engine policy. Its one
	// global row is listed only while domain.SettingKeySpotFundsLimitMode holds
	// a value.
	PolicyKindSpotFundsLimitMode PolicyKind = "spot_funds_limit_mode"
)

// PolicyListFilter narrows the unified policy-list read. Account mirrors the
// Limits UI account filter; Scope and Kind restrict the barrier identity.
type PolicyListFilter struct {
	Account      TextMatcher
	AccountGroup TextMatcher
	Asset        TextMatcher
	Scope        domain.LimitScope
	Kind         *PolicyKind
	// Mode narrows policies carrying a rule mode to barriers of this mode; zero means no filter.
	Mode domain.RuleMode
	Sort SortSpec
	Page PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// It keeps the barriers of the restricted account and, with
	// IncludeUnowned, the barriers that name no account: broker, global and
	// asset scopes, and the account-group barriers of a group the restricted
	// account is a member of; a barrier of any other group stays out. The zero
	// value restricts nothing. The control plane sets it from its account scope and replaces
	// any value the caller supplies.
	Restriction domain.AccountRestriction
}

// PolicyListRow is one policy flattened into the common policy shape: the kind
// discriminator, the (scope, account, asset) composite every kind shares, and
// exactly one populated typed value matching Kind. The money and size fields
// stay on the domain value types, never collapsed to a float.
type PolicyListRow struct {
	Kind               PolicyKind
	Scope              domain.LimitScope
	Account            domain.AccountID
	AccountGroup       string
	Asset              string
	Rate               *domain.LimitRate
	OrderSize          *domain.LimitOrderSize
	Position           *domain.LimitPosition
	SpotFundsPnlBounds *domain.LimitSpotFundsPnlBounds
	SpotFundsLimitMode *domain.LimitSpotFundsLimitMode
}

// PolicyListPage is a paged policy-list result with the total matching count
// before paging.
type PolicyListPage struct {
	Rows  []PolicyListRow
	Total int
}

// AdjustmentListFilter narrows the append-only adjustment list.
type AdjustmentListFilter struct {
	Account    TextMatcher
	Asset      TextMatcher
	ExternalID domain.ExternalID
	Source     domain.Source
	Type       domain.AdjustmentType
	Status     *domain.AdjustmentStatus
	At         TimeRangeFilter
	Sort       SortSpec
	Page       PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// Every adjustment has an account, so IncludeUnowned adds no rows. The
	// zero value restricts nothing. The control plane sets it from its account
	// scope and replaces any value the caller supplies.
	Restriction domain.AccountRestriction
}

// AdjustmentListPage is a paged adjustment-list result.
type AdjustmentListPage struct {
	Rows  []domain.AccountAdjustmentRecord
	Total int
}

// TradeListFilter narrows the append-only trade list.
type TradeListFilter struct {
	Venue      VenueFilter
	Account    TextMatcher
	ExternalID domain.ExternalID
	BaseAsset  TextMatcher
	QuoteAsset TextMatcher
	Side       *domain.OrderSide
	Source     domain.Source
	At         TimeRangeFilter
	Quantity   DecimalRangeFilter
	Price      DecimalRangeFilter
	LockPrice  DecimalRangeFilter
	Sort       SortSpec
	Page       PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// Every trade has an account, so IncludeUnowned adds no rows. The zero
	// value restricts nothing. The control plane sets it from its account
	// scope and replaces any value the caller supplies.
	Restriction domain.AccountRestriction
}

// Validate reports whether the filter is one the trade list read accepts: the
// venue filter is well formed, side is unset or an order side, the time,
// quantity, price and lock price ranges are well formed, the sort column is in
// TradeSortKeys, the page window is not negative, and the account, base asset
// and quote asset matchers are within the TextMatcher bounds. It is the core
// rule set the MCP list tool and REST apply before the read; REST also checks
// the same values while it parses the query, except the engine decimal range
// and the TextMatcher bounds, which it leaves to this rule set, so a change to
// a shared rule has to reach both.
func (f TradeListFilter) Validate() error {
	if err := f.Venue.Validate(); err != nil {
		return err
	}
	if err := validateSide(f.Side); err != nil {
		return err
	}
	if err := f.At.Validate("at"); err != nil {
		return err
	}
	if err := f.Quantity.Validate("quantity"); err != nil {
		return err
	}
	if err := f.Price.Validate("price"); err != nil {
		return err
	}
	if err := f.LockPrice.Validate("lockPrice"); err != nil {
		return err
	}
	if err := f.Sort.Validate(TradeSortKeys()); err != nil {
		return err
	}
	if err := f.Page.Validate(); err != nil {
		return err
	}
	if err := f.Account.Validate("account"); err != nil {
		return err
	}
	if err := f.BaseAsset.Validate("baseAsset"); err != nil {
		return err
	}
	return f.QuoteAsset.Validate("quoteAsset")
}

// TradeSortKeys returns the closed set of SortSpec columns that the trade list
// read accepts, the one set every protocol validates against. Each call returns
// a fresh map.
func TradeSortKeys() map[string]struct{} {
	return map[string]struct{}{
		"account":    {},
		"at":         {},
		"baseAsset":  {},
		"lockPrice":  {},
		"price":      {},
		"quantity":   {},
		"quoteAsset": {},
		"side":       {},
		"source":     {},
	}
}

// TradeListRow is a trade row plus list-only data.
type TradeListRow struct {
	Trade domain.Trade
	// VenueConnection is the linked connection's external id; zero when unlinked.
	VenueConnection domain.ExternalID
}

// TradeListPage is a paged trade-list result.
type TradeListPage struct {
	Rows  []TradeListRow
	Total int
}

// AuditListFilter narrows the append-only audit list.
type AuditListFilter struct {
	Account    TextMatcher
	Asset      TextMatcher
	Group      TextMatcher
	ExternalID domain.ExternalID
	Actor      TextMatcher
	Source     domain.Source
	Actions    []domain.AuditAction
	Category   domain.AuditCategory
	At         TimeRangeFilter
	Page       PageSpec

	// Restriction is the list's mandatory account restriction, applied in the
	// query with the filters above before the total and the page are taken.
	// It matches the account snapshot; with IncludeUnowned it also keeps the
	// rows recorded with no account. The zero value restricts nothing. The
	// control plane sets it from its account scope and replaces any value the
	// caller supplies.
	Restriction domain.AccountRestriction
}

// AuditListPage is a paged audit-list result.
type AuditListPage struct {
	Rows  []domain.AuditRow
	Total int
}

// TradingAccessListRow is a connection grant plus the granted account's group
// membership.
type TradingAccessListRow struct {
	Access domain.TradingAccess
	// Group is the granted account's current group code; empty for a group
	// grant and for an account outside any group.
	Group string
}

// StoreHealth reports the observable condition of the store.
type StoreHealth struct {
	// Path is the on-disk location of the database.
	Path string
	// SchemaVersion is the applied schema version.
	SchemaVersion int
	// Reachable reports whether the most recent Ping succeeded.
	Reachable bool
}

// ErrResetCommitted marks a Reset failure after the replacement database became
// durable. The previous contents cannot be recovered by continuing to use the
// old engine; callers must stop serving it and recover from the committed store.
var ErrResetCommitted = errors.New("store: database reset committed")

// Store is the backend handle for the Pit Officer control plane. It owns the
// connection lifecycle and the schema; all data access goes through a
// realm-scoped RealmStore from ForRealm.
//
// The bundled SQLite connector is single-realm: it serves one fixed realm and
// rejects a non-matching realm id as an internal host binding error.
type Store interface {
	// BindExecutionPolicyProviders installs the capability lookup once for every realm handle.
	// Nil and repeated bindings are rejected; Reset preserves the binding.
	BindExecutionPolicyProviders(domain.ExecutionPolicyProviderLookup) error
	// ForRealm returns the data-access handle bound to realm. The single-realm
	// connector accepts only its bound realm id and returns an internal host
	// binding error for any other id.
	ForRealm(ctx context.Context, realm domain.RealmID) (RealmStore, error)

	// Migrate brings the database schema up to the version this build expects.
	Migrate(ctx context.Context) error

	// SchemaVersion returns the schema version currently applied to the database.
	SchemaVersion(ctx context.Context) (int, error)

	// Ping verifies that the database is reachable and responsive.
	Ping(ctx context.Context) error

	// Path returns the on-disk location of the database.
	Path() string

	// Reset replaces the backing database contents with a freshly migrated
	// database. An error wrapping ErrResetCommitted means replacement succeeded
	// but a later operation failed; callers must not keep serving the old engine.
	Reset(ctx context.Context) error

	// Close releases the database connection. It is idempotent.
	Close() error
}

// TradingJournal stores orders, execution reports, trades and audit records for
// one realm. Records refer to dictionary entries by identifier. Settlement and
// submission must commit the journal and the associated account state atomically.
type TradingJournal interface {
	// --- Orders (machine record, addressed by external id) ---

	// CreateOrder inserts a new order, assigning its external id. It returns the
	// order with ExternalID and At populated. Unknown account/asset codes are an
	// error wrapping domain.ErrInvalid.
	CreateOrder(ctx context.Context, o domain.Order) (domain.Order, error)

	// UpdateOrderStatus updates the status of the identified order. Returns
	// domain.ErrNotFound when absent.
	UpdateOrderStatus(ctx context.Context, id domain.ExternalID, status domain.OrderStatus) error

	// SetOrderLock replaces the persisted SDK-serialized lock blob of the
	// identified order. The lock is captured after the pre-trade reservation
	// commits, so it cannot be set at CreateOrder time. A nil lock clears the
	// column. Returns domain.ErrNotFound when absent.
	SetOrderLock(ctx context.Context, id domain.ExternalID, lock []byte) error

	// PutEventAttestation stamps the signed attestation envelope onto the
	// identified order-history event, write-once: it inserts the 1:1
	// event_attestation row only when the event carries none yet, so a retry or a
	// later write never clobbers an already-issued envelope. An already-stamped
	// event is a no-op; a missing event returns domain.ErrNotFound so callers
	// cannot silently commit an unsigned event.
	PutEventAttestation(
		ctx context.Context, eventID domain.ExternalID, att domain.EventAttestation,
	) error

	// GetOrderState reads the persisted order without loading its events,
	// trades or derived commission subtotals. Routing and settlement use
	// this bounded read. A missing order returns domain.ErrNotFound.
	GetOrderState(ctx context.Context, id domain.ExternalID) (domain.Order, error)

	// GetOrderWithSubmitMode reads the same state and the mode of the first
	// submit attestation in journal order, in one snapshot. An empty mode
	// means the order has no submit attestation. Drop copies skip the lookup.
	// Do not infer it from status
	// or a later report. A missing order returns domain.ErrNotFound.
	GetOrderWithSubmitMode(ctx context.Context, id domain.ExternalID) (domain.Order, string, error)

	// GetOrder returns the order with its events (each carrying its 1:1
	// attestation when present) and trades. Returns domain.ErrNotFound when
	// absent.
	GetOrder(ctx context.Context, id domain.ExternalID) (domain.OrderDetail, error)

	// ListOrders returns the most recent n orders for an account, newest first.
	// An empty source returns all sources; a non-positive n returns an empty
	// slice.
	ListOrders(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.Order, error)

	// ListOrderRows returns orders matching filter, with total count before
	// paging.
	ListOrderRows(
		ctx context.Context, filter OrderListFilter,
	) (OrderListPage, error)

	// ListAllOrders returns every order for an account, newest first. It is used
	// by exports that must not inherit UI display limits.
	ListAllOrders(
		ctx context.Context, account domain.AccountID, source domain.Source,
	) ([]domain.Order, error)

	// CountOrders returns the total number of orders recorded in the realm
	// within restriction, the mandatory account restriction the order list
	// applies; every order has an account, so IncludeUnowned adds none. The zero
	// restriction counts every order.
	CountOrders(ctx context.Context, restriction domain.AccountRestriction) (int, error)

	// CountActiveOrders returns orders in the working lifecycle set within
	// restriction, as CountOrders applies it.
	CountActiveOrders(
		ctx context.Context, restriction domain.AccountRestriction,
	) (int, error)

	// CountOrdersSince returns the number of orders whose at timestamp is at or
	// after since, within restriction as CountOrders applies it. Timestamps are
	// compared as RFC3339Nano UTC text.
	CountOrdersSince(
		ctx context.Context, since time.Time, restriction domain.AccountRestriction,
	) (int, error)

	// ExecutionReportExists reports whether id is already bound to a persisted
	// execution-report request in this realm.
	ExecutionReportExists(ctx context.Context, id domain.ExternalID) (bool, error)

	// RecordOrderSettlement persists one fill/settlement atomically in a single
	// transaction: the optional execution-report identity and all of its event
	// links, per-asset engine results, the optional trade, the
	// engine-applied account blocks, the optional
	// lock rewrite, the fill event(s),
	// and the order status advance commit or roll back together. When AllowedFrom
	// is non-empty the status UPDATE is guarded and a disallowed current status
	// yields domain.ErrConflict with nothing written; otherwise a missing order
	// yields domain.ErrNotFound. The block-audit row is NOT part of this tx;
	// callers write it separately after a successful commit.
	// Apply the operation results as for RecordAccountAdjustment. Reject a
	// repeated (asset, currency) across all entries before writing any balance.
	// Executions also clear an omitted average on a flat balance.
	RecordOrderSettlement(
		ctx context.Context, st domain.OrderSettlement,
	) (domain.ExternalID, error)

	// RecordOrderSettlementWithAttestation records st exactly as
	// RecordOrderSettlement does and, before the transaction commits, offers
	// every appended event to attest, stamping the returned attestation onto
	// that event as PutEventAttestation would. An attestor error rolls the whole
	// settlement back; an event the attestor skips and a settlement carrying no
	// event at all yield an internal error with nothing written.
	RecordOrderSettlementWithAttestation(
		ctx context.Context,
		st domain.OrderSettlement,
		attest EventAttestor,
	) (domain.ExternalID, error)

	// RecordOrderSubmission persists the submitted order and submitted event,
	// invokes apply with the persisted order while the same SQL transaction is
	// open, and then persists the returned settlement in that transaction.
	// Implementations roll the transaction back when apply returns an error.
	RecordOrderSubmission(
		ctx context.Context,
		order domain.Order,
		submitted domain.OrderEvent,
		apply func(domain.Order) (domain.OrderSettlement, error),
	) (domain.Order, error)

	// RecordOrderSubmissionWithAttestation records the submission exactly as
	// RecordOrderSubmission does and, once apply has returned, offers the
	// submitted event and then every settlement event to attest inside the same
	// transaction, stamping each returned attestation onto its event. An
	// attestor error rolls the whole submission back; an event the attestor
	// skips, or a settlement apply returned without events, yields
	// an internal error with nothing written.
	RecordOrderSubmissionWithAttestation(
		ctx context.Context,
		o domain.Order,
		submitted domain.OrderEvent,
		apply func(domain.Order) (domain.OrderSettlement, error),
		attest EventAttestor,
	) (domain.Order, error)

	// --- Order events (machine record, addressed by external id) ---

	// AppendOrderEvent adds an event to an order's event stream. The store assigns
	// the external id and timestamp.
	AppendOrderEvent(ctx context.Context, ev domain.OrderEvent) (domain.OrderEvent, error)

	// ListOrderEvents returns all events for the identified order, oldest first.
	ListOrderEvents(ctx context.Context, order domain.ExternalID) ([]domain.OrderEvent, error)

	// --- Trades (machine record, addressed by external id) ---

	// CreateTrade records a fill as a standalone trade row. The store assigns the
	// external id and timestamp.
	CreateTrade(ctx context.Context, t domain.Trade) (domain.Trade, error)

	// ListTrades returns the most recent n trades for an account, newest first.
	// An empty source returns all sources; a non-positive n returns an empty
	// slice.
	ListTrades(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.Trade, error)

	// ListAllTrades returns every trade for an account, newest first. It is used
	// by exports that must not inherit UI display limits.
	ListAllTrades(
		ctx context.Context, account domain.AccountID, source domain.Source,
	) ([]domain.Trade, error)

	// ListTradeRows returns trades matching filter, with total count before
	// paging.
	ListTradeRows(ctx context.Context, filter TradeListFilter) (TradeListPage, error)

	// --- Audit trail (machine record, addressed by external id) ---

	// AppendAudit persists a new append-only audit record.
	AppendAudit(ctx context.Context, entry AuditEntry) error

	// AppendAuditBatch persists all audit records atomically. An empty batch is a
	// no-op; any validation or write failure leaves every entry unapplied.
	AppendAuditBatch(ctx context.Context, entries []AuditEntry) error

	// ListAudit returns the most recent n audit rows, newest first. A non-positive
	// n returns an empty slice.
	ListAudit(ctx context.Context, n int) ([]domain.AuditRow, error)

	// ListAuditFiltered returns the most recent n audit rows matching the filter,
	// newest first, applying the account restriction and the account, source,
	// and action filters in the query so the limit bounds the filtered set. A
	// zero-value filter matches all rows; a non-positive n returns an empty
	// slice.
	ListAuditFiltered(
		ctx context.Context, filter domain.AuditFilter, n int,
	) ([]domain.AuditRow, error)

	// ListAuditRows returns audit entries matching filter, with total count
	// before paging.
	ListAuditRows(ctx context.Context, filter AuditListFilter) (AuditListPage, error)
}

// RealmStore is the realm-scoped data-access seam: every table operation for one
// realm goes through it. The realm is bound by the connector when the handle is
// created and never appears as a method parameter.
//
// Method contract: every method that takes a context.Context honors
// cancellation and deadlines. Read methods return a non-nil empty slice when
// there is nothing to return. Methods that address a specific row map internal
// not-found/conflict conditions onto domain.ErrNotFound, domain.ErrAlreadyExists
// and domain.ErrConflict. An unknown dictionary code supplied by a caller is
// domain.ErrInvalid; an inconsistent internally generated reference is internal.
type RealmStore interface {
	TradingJournal

	// CountOrderAttempts counts matching non-drop-copy submissions, including
	// rejects, made in (since, through]. Stop at limit matches (limit must be
	// positive). Price and amount compare numerically.
	CountOrderAttempts(ctx context.Context, probe domain.OrderProbe, since, through time.Time, limit int) (int, error)

	// GetTestExecutionPolicy reads and validates an Execution connection's stored
	// policy.
	// An unbound lookup, an unavailable provider, an unsupported policy or a missing
	// policy is an explicit error; an unknown connection wraps domain.ErrNotFound.
	GetTestExecutionPolicy(context.Context, domain.ExternalID) (domain.TestExecutionPolicyState, error)
	// ReplaceTestExecutionPolicy replaces the complete validated rule set and
	// increments its revision. Both states come from the write transaction.
	ReplaceTestExecutionPolicy(context.Context, domain.ExternalID, domain.TestExecutionPolicy) (oldState, newState domain.TestExecutionPolicyState, err error)
	// --- Assets (dictionary, addressed by code) ---

	// CreateAsset persists a new asset, assigning a collision-free engine asset
	// id. It returns the stored asset with EngineAssetID populated so the engine
	// layer can build its resolver. Returns domain.ErrAlreadyExists when the code
	// already exists.
	CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error)

	// GetAsset returns the asset with the given code. The bool is false when no
	// such asset exists.
	GetAsset(ctx context.Context, code string) (domain.Asset, bool, error)

	// ListAssets returns every asset, ordered by code.
	ListAssets(ctx context.Context) ([]domain.Asset, error)

	// ListAssetRows returns persisted assets matching filter, with total count
	// before paging.
	ListAssetRows(ctx context.Context, filter AssetListFilter) (AssetListPage, error)

	// UpdateAsset replaces the public code and mutable fields (title, asset class)
	// of the asset identified by oldCode. A code rename is safe because balances
	// and other rows reference the asset by its surrogate id. Returns
	// domain.ErrNotFound when oldCode is absent, or domain.ErrAlreadyExists when
	// asset.Code already exists.
	UpdateAsset(
		ctx context.Context, oldCode string, asset domain.Asset,
	) (domain.Asset, error)

	// DeleteAsset removes the asset and cascades its dependent rows when force is
	// true. Without force, cascade-destroying dependents return ErrHasDependents.
	DeleteAsset(ctx context.Context, code string, force bool) error

	// --- Asset classes (dictionary, addressed by code) ---

	// CreateAssetClass persists a new asset-class dictionary row. Returns
	// domain.ErrAlreadyExists when the code already exists.
	CreateAssetClass(ctx context.Context, class domain.AssetClass) error

	// GetAssetClass returns the asset class with the given code. The bool is false
	// when no such class exists.
	GetAssetClass(ctx context.Context, code string) (domain.AssetClass, bool, error)

	// ListAssetClasses returns every asset class, ordered by code.
	ListAssetClasses(ctx context.Context) ([]domain.AssetClass, error)

	// ListAssetClassRows returns asset classes matching filter, with the aggregate
	// count of assets referencing each class and the total count before paging.
	ListAssetClassRows(
		ctx context.Context, filter AssetClassListFilter,
	) (AssetClassListPage, error)

	// UpdateAssetClass replaces the public code, title and notes of the class
	// identified by oldCode. On a code rename the referenced class row is updated
	// under the store's asset-class relationship so existing assets keep their
	// class. Returns domain.ErrNotFound when oldCode is absent, or
	// domain.ErrAlreadyExists when class.Code already exists.
	UpdateAssetClass(
		ctx context.Context, oldCode string, class domain.AssetClass,
	) (domain.AssetClass, error)

	// DeleteAssetClass removes the class. When assets still reference it, force
	// clears their class relationship in the same transaction; without force the
	// referencing assets are reported as ErrHasDependents. Returns
	// domain.ErrNotFound when absent.
	DeleteAssetClass(ctx context.Context, code string, force bool) error

	// --- Principals (dictionary, addressed by code) ---

	// CreatePrincipal persists a new principal dictionary row. Returns
	// domain.ErrAlreadyExists when the code already exists.
	CreatePrincipal(ctx context.Context, principal domain.Principal) error

	// GetPrincipal returns the principal with the given code. The bool is false
	// when no such principal exists.
	GetPrincipal(ctx context.Context, code string) (domain.Principal, bool, error)

	// ListPrincipals returns every principal, ordered by code.
	ListPrincipals(ctx context.Context) ([]domain.Principal, error)

	// UpdatePrincipal replaces the mutable title of the principal identified by
	// code. Returns domain.ErrNotFound when absent.
	UpdatePrincipal(ctx context.Context, principal domain.Principal) error

	// DeletePrincipal removes the principal; references to it are cleared
	// (SET NULL). Returns domain.ErrNotFound when absent.
	DeletePrincipal(ctx context.Context, code string) error

	// --- Account groups (dictionary, addressed by code) ---

	// CreateGroup persists a new account group, assigning a collision-free engine
	// group id. It returns the stored group with EngineGroupID populated so the
	// engine layer can build its tree. Returns domain.ErrAlreadyExists when the
	// code already exists.
	CreateGroup(ctx context.Context, group domain.AccountGroup) (domain.AccountGroup, error)

	// GetGroup returns the group with the given code. The bool is false when no
	// such group exists.
	GetGroup(ctx context.Context, code string) (domain.AccountGroup, bool, error)

	// ListGroups returns every group, ordered by code.
	ListGroups(ctx context.Context) ([]domain.AccountGroup, error)

	// ListGroupRows returns groups matching filter, with aggregate account and
	// position counts, the venue access flag, and the total count of real groups
	// before paging. The list
	// surface includes the synthetic default group (code empty) for accounts
	// without a group; persisted dictionary reads through ListGroups do not. The
	// default group is pinned first on the first page (offset zero) and excluded
	// from the real-group sort, paging window, and Total; a non-zero
	// filter.Restriction omits it.
	ListGroupRows(ctx context.Context, filter GroupListFilter) (GroupListPage, error)

	// SetGroupNotes replaces the notes of the identified group. Returns
	// domain.ErrNotFound when absent.
	SetGroupNotes(ctx context.Context, code, notes string) error

	// SetGroupCurrency commits change for the identified group in one
	// transaction. The empty code addresses the reserved default group tier.
	// Returns domain.ErrNotFound when the group or a reset account is absent.
	SetGroupCurrency(ctx context.Context, code string, change CurrencyChange) error

	// UpdateGroup replaces the public code and mutable title of the identified
	// group. Returns domain.ErrNotFound when oldCode is absent, or
	// domain.ErrAlreadyExists when group.Code already exists.
	UpdateGroup(
		ctx context.Context, oldCode string, group domain.AccountGroup,
	) (domain.AccountGroup, error)

	// SetGroupBlocked updates the blocked flag and block reason of the identified
	// group. Returns domain.ErrNotFound when absent.
	SetGroupBlocked(ctx context.Context, code string, blocked bool, reason string) error

	// DeleteGroup removes the group and clears its members' group links. Accounts
	// and their operational and compliance history survive. Group-owned
	// cascade-destroying dependents require force; otherwise it returns
	// domain.ErrHasDependents. Returns domain.ErrNotFound when absent.
	DeleteGroup(ctx context.Context, code string, force bool) error

	// ListGroupAccounts returns every account whose group is code, ordered by
	// account code.
	ListGroupAccounts(ctx context.Context, code string) ([]domain.Account, error)

	// --- Accounts (dictionary, addressed by code) ---

	// CreateAccount persists a new account, assigning a collision-free engine
	// account id. It returns the stored account with EngineAccountID populated so
	// the engine layer can build its tree. The group link, when set, resolves the
	// account's group code to an existing group. Returns domain.ErrAlreadyExists
	// when the code already exists, or an error wrapping domain.ErrInvalid when
	// the referenced group code is unknown.
	CreateAccount(ctx context.Context, account domain.Account) (domain.Account, error)

	// GetAccount returns the account with the given code. The bool is false when
	// no such account exists.
	GetAccount(ctx context.Context, code domain.AccountID) (domain.Account, bool, error)

	// ListAccounts returns every account, ordered by code.
	ListAccounts(ctx context.Context) ([]domain.Account, error)

	// ListAccountRows returns accounts matching filter, with aggregate position
	// counts, the venue access flag, and total count before paging.
	ListAccountRows(ctx context.Context, filter AccountListFilter) (AccountListPage, error)

	// SetAccountArchived changes administrative status without altering the block.
	// An archive with outstanding obligations returns domain.ErrConflict.
	SetAccountArchived(ctx context.Context, code domain.AccountID, archived bool, requiresFees func(string) (bool, error)) error

	// SetAccountBlocked applies an operator-authored reason-only block or clears
	// an account block. Re-blocking replaces an operator reason and returns
	// domain.ErrConflict for a typed cause; unblocking clears the reason and all
	// typed-cause fields together. Returns domain.ErrNotFound when absent.
	SetAccountBlocked(
		ctx context.Context, code domain.AccountID, blocked bool, reason string,
	) error

	// SetAccountBlock mirrors an engine-authored typed account block. Re-blocking
	// keeps the first stored cause. Returns domain.ErrNotFound when absent.
	SetAccountBlock(ctx context.Context, block domain.AccountBlock) error

	// SetAccountGroup sets the group link of the identified account to the group
	// with groupCode; an empty groupCode clears it. Returns domain.ErrNotFound
	// when the account is absent, or an error wrapping domain.ErrInvalid when the
	// group code is unknown.
	SetAccountGroup(ctx context.Context, code domain.AccountID, groupCode string) error

	// SetAccountCurrency commits change for the account-level currency in one
	// transaction. Returns domain.ErrNotFound when the account or a reset account
	// is absent.
	SetAccountCurrency(ctx context.Context, code domain.AccountID, change CurrencyChange) error

	// SetAccountPnl replaces the account-currency P&L snapshot and its halt
	// reason together, mirroring an assignment the engine already applied. An
	// empty haltReason records that a non-empty pnl is authoritative. A non-empty
	// haltReason stores no numeric value even if pnl is also supplied. Returns
	// domain.ErrNotFound when the account is absent. A malformed engine-produced
	// pnl or halt reason is an internal error.
	SetAccountPnl(
		ctx context.Context,
		code domain.AccountID,
		pnl string,
		haltReason domain.PnlHaltReason,
	) error

	// SetAccountNotes replaces the notes of the identified account. Returns
	// domain.ErrNotFound when absent.
	SetAccountNotes(ctx context.Context, code domain.AccountID, notes string) error

	// UpdateAccount replaces the public code and mutable title of the identified
	// account. Returns domain.ErrNotFound when oldCode is absent, or
	// domain.ErrAlreadyExists when account.Code already exists.
	UpdateAccount(
		ctx context.Context, oldCode domain.AccountID, account domain.Account,
	) (domain.Account, error)

	// DeleteAccount removes the account and cascades its dependent rows when
	// force is true. Without force, cascade-destroying dependents return
	// ErrHasDependents.
	DeleteAccount(ctx context.Context, code domain.AccountID, force bool) error

	// --- Spot-funds balances (addressed by account+asset code) ---

	// UpsertBalance inserts or replaces the balance snapshot for the
	// (account, asset) the balance names. An unknown account or asset code is an
	// error wrapping domain.ErrInvalid. AccountCurrency is read-only and derived
	// from account settings when the balance is read.
	// Replace all proceeds, clearing omitted currencies. Each currency must
	// be nonempty, known and unique, with a positive engine decimal amount.
	// Keep even a zero balance.
	UpsertBalance(ctx context.Context, balance domain.Balance) error

	// GetBalance returns the balance for (account, asset). The bool is false when
	// no row exists. Read proceeds in currency order in the same snapshot.
	GetBalance(
		ctx context.Context, account domain.AccountID, asset string,
	) (domain.Balance, bool, error)

	// ListBalances returns balance rows matching the non-empty filter fields. An
	// empty account and asset returns every balance.
	// Read proceeds in currency order in the same snapshot, including
	// archived accounts. An unreadable stored amount or currency is an error.
	ListBalances(
		ctx context.Context, account domain.AccountID, asset string,
	) ([]domain.Balance, error)

	// ListAccountsBlockingCurrencyChange returns candidate accounts and the
	// independent conditions that prevent changing their effective currency.
	// Unset and numeric-zero amounts do not count. Empty accounts means all
	// accounts.
	ListAccountsBlockingCurrencyChange(
		ctx context.Context, accounts []domain.AccountID,
	) ([]CurrencyChangeBlocker, error)

	// ListBalanceRows returns balances matching filter, with total count before
	// paging. It returns filter validation errors, including a denominated range
	// whose bounds do not name a currency.
	// Count, page and proceeds (ordered by currency) share one snapshot.
	ListBalanceRows(
		ctx context.Context, filter BalanceListFilter,
	) (BalanceListPage, error)

	// DeleteBalance removes the balance and all its proceeds. Returns
	// domain.ErrNotFound when absent.
	DeleteBalance(ctx context.Context, account domain.AccountID, asset string) error

	// --- Per-policy limits (addressed by the scope+account+asset composite) ---

	// ListPolicyRows returns the three typed barrier tables flattened into one
	// sorted, paged list, with the total matching count before paging. It is the
	// list surface behind the Limits page; the per-kind reads below stay for the
	// engine-reconfigure and backup paths.
	ListPolicyRows(ctx context.Context, filter PolicyListFilter) (PolicyListPage, error)

	// ListRateLimits returns every rate-limit barrier. When account is non-empty
	// only barriers carrying that account are returned.
	ListRateLimits(ctx context.Context, account domain.AccountID) ([]domain.LimitRate, error)

	// PutRateLimit upserts one rate-limit barrier keyed by its
	// (scope, account, asset) composite. Unknown account/asset codes are an error
	// wrapping domain.ErrInvalid.
	PutRateLimit(ctx context.Context, limit domain.LimitRate) error

	// DeleteLimit removes the barrier addressed by key from its policy's table.
	// It returns domain.ErrNotFound when the barrier is absent. The zero key
	// or a key of a policy with no barrier table returns an internal error
	// before any storage access.
	DeleteLimit(ctx context.Context, key domain.LimitKey) error

	// ListOrderSizeLimits returns every order-size barrier, optionally narrowed to
	// the given account.
	ListOrderSizeLimits(
		ctx context.Context, account domain.AccountID,
	) ([]domain.LimitOrderSize, error)

	// PutOrderSizeLimit upserts one order-size barrier keyed by
	// (scope, account, asset, mode).
	PutOrderSizeLimit(ctx context.Context, limit domain.LimitOrderSize) error

	// ListPositionLimits returns every position barrier, optionally narrowed to
	// the given account. An unset ceiling is stored as NULL and read as "";
	// a stored barrier carries at least one ceiling, and an empty stored text or
	// a ceiling domain.LimitPosition.Validate refuses is an internal error.
	ListPositionLimits(ctx context.Context, account domain.AccountID) ([]domain.LimitPosition, error)

	// PutPositionLimit replaces the whole position barrier keyed by (account,
	// asset, mode): both ceilings are written, an unset one as NULL, never as
	// an empty text, so a ceiling the limit leaves unset is removed. A limit
	// with neither ceiling, and unknown account or asset codes, are an error
	// wrapping domain.ErrInvalid.
	PutPositionLimit(ctx context.Context, limit domain.LimitPosition) error

	// ListSpotFundsPnlBoundsLimits returns every SpotFunds self-computed P&L
	// barrier of every axis, optionally narrowed to the given account.
	ListSpotFundsPnlBoundsLimits(
		ctx context.Context, account domain.AccountID,
	) ([]domain.LimitSpotFundsPnlBounds, error)

	// PutSpotFundsPnlBoundsLimit upserts one SpotFunds self-computed P&L
	// barrier keyed by its composite, the axis included.
	PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds) error

	// --- Account adjustments (machine record, addressed by external id) ---

	// AppendAdjustment records an adjustment outcome. The store assigns the
	// external id and timestamp and returns the record with them populated.
	AppendAdjustment(
		ctx context.Context, rec domain.AccountAdjustmentRecord,
	) (domain.AccountAdjustmentRecord, error)

	// RecordAccountAdjustment writes history and audit in one transaction.
	// Exactly one of Accepted and Rejected must be set. Rejection writes
	// only history and audit. In the same transaction apply Adjustment.Accepted
	// to (Adjustment.Account, Adjustment.Asset). Keep omitted fields, but clear
	// the average when BalanceSettlement.AverageDropped. A halt clears realized
	// P&L. Each reported
	// proceeds currency must be nonempty, known and unique per asset across
	// the operation. Require a signed delta (zero allowed) and nonnegative
	// absolute. Replace by absolute, delete at zero and keep unreported
	// currencies. Prune only if ordinary amounts and proceeds are empty.
	RecordAccountAdjustment(
		ctx context.Context, in AccountAdjustmentPersistence,
	) (domain.AccountAdjustmentRecord, error)

	// ListAdjustments returns the most recent n adjustments for an account,
	// newest first. An empty source returns all sources; a non-positive n returns
	// an empty slice.
	ListAdjustments(
		ctx context.Context,
		account domain.AccountID,
		source domain.Source,
		n int,
	) ([]domain.AccountAdjustmentRecord, error)

	// ListAdjustmentRows returns adjustments matching filter, with total count
	// before paging.
	ListAdjustmentRows(
		ctx context.Context, filter AdjustmentListFilter,
	) (AdjustmentListPage, error)

	// --- Market-data instances (dictionary, addressed by external id) ---

	// CreateMarketDataInstance persists a new instance, assigning its external id,
	// and returns it with ExternalID populated. Returns domain.ErrAlreadyExists on
	// a duplicate label.
	CreateMarketDataInstance(
		ctx context.Context, instance domain.MarketDataInstance,
	) (domain.MarketDataInstance, error)

	// GetMarketDataInstance returns the instance with the given external id. The
	// bool is false when absent.
	GetMarketDataInstance(
		ctx context.Context, id domain.ExternalID,
	) (domain.MarketDataInstance, bool, error)

	// ListMarketDataInstances returns every instance, ordered by external id.
	ListMarketDataInstances(ctx context.Context) ([]domain.MarketDataInstance, error)

	// ListEnabledMarketDataInstances returns the enabled instances, ordered by
	// external id.
	ListEnabledMarketDataInstances(ctx context.Context) ([]domain.MarketDataInstance, error)

	// SetMarketDataInstanceEnabled toggles the enabled flag of an instance.
	// Returns domain.ErrNotFound when absent.
	SetMarketDataInstanceEnabled(ctx context.Context, id domain.ExternalID, enabled bool) error

	// UpdateMarketDataInstanceSettings replaces the editable settings (label,
	// credentials) of an instance. Returns domain.ErrNotFound when absent, or
	// domain.ErrAlreadyExists on a duplicate label.
	UpdateMarketDataInstanceSettings(
		ctx context.Context, id domain.ExternalID, label, credentials string,
	) error

	// DeleteMarketDataInstance removes the source and its feed-owned
	// instruments and quotes. Global assets referenced by those instruments
	// are preserved.
	DeleteMarketDataInstance(ctx context.Context, id domain.ExternalID) error

	// --- Market-data instruments and quotes ---

	// UpsertMarketDataInstrument inserts or replaces one instrument of an
	// instance, keyed by (instance, external symbol). Unknown asset codes are an
	// error wrapping domain.ErrInvalid.
	UpsertMarketDataInstrument(ctx context.Context, instrument domain.MarketDataInstrument) error

	// ListMarketDataInstruments returns every instrument of the instance, ordered
	// by external symbol.
	ListMarketDataInstruments(
		ctx context.Context, instance domain.ExternalID,
	) ([]domain.MarketDataInstrument, error)

	// ListEnabledMarketDataInstruments returns the enabled instruments of the
	// instance, ordered by external symbol.
	ListEnabledMarketDataInstruments(
		ctx context.Context, instance domain.ExternalID,
	) ([]domain.MarketDataInstrument, error)

	// SetMarketDataInstrumentEnabled toggles the enabled flag of one instrument.
	// Returns domain.ErrNotFound when absent.
	SetMarketDataInstrumentEnabled(
		ctx context.Context, instance domain.ExternalID, externalSymbol string, enabled bool,
	) error

	// DeleteMarketDataInstrument removes one instrument of an instance. Returns
	// domain.ErrNotFound when absent.
	DeleteMarketDataInstrument(
		ctx context.Context, instance domain.ExternalID, externalSymbol string,
	) error

	// --- Trading connections and venue orders ---

	// CredentialsSealed reports whether credentials written now are sealed
	// under a master key.
	CredentialsSealed() bool

	// CreateTradingConnection persists a new connection, assigning its external
	// id, and returns it with ExternalID populated. A duplicate external id,
	// case-insensitive label, or provider/venue identity returns
	// domain.ErrAlreadyExists.
	// A non-empty FeeAccount returns domain.ErrInvalid; set it separately.
	CreateTradingConnection(
		ctx context.Context, connection domain.TradingConnection,
	) (domain.TradingConnection, error)

	// GetTradingConnection returns the connection with the given external id.
	// The bool is false when absent.
	GetTradingConnection(
		ctx context.Context, id domain.ExternalID,
	) (domain.TradingConnection, bool, error)

	// GetTradingFeeAccounts atomically reads the connection's fee account and
	// the distinct accounts that can send through it - direct grantees and the
	// current members of granted groups - ordered by code. An unknown
	// connection returns domain.ErrNotFound.
	GetTradingFeeAccounts(
		ctx context.Context, connection domain.ExternalID,
	) (domain.AccountID, []domain.AccountID, error)

	// ListTradingConnections returns every connection, ordered by external id.
	ListTradingConnections(ctx context.Context) ([]domain.TradingConnection, error)

	// DeleteTradingConnection removes a connection, enabled or not, and its
	// configuration. Any venue-order or order-review history prevents deletion
	// with domain.ErrConflict.
	DeleteTradingConnection(ctx context.Context, id domain.ExternalID) error

	// UpdateTradingConnectionSettings replaces label and credentials, sealing
	// credentials when a master key is configured, storing plaintext otherwise.
	// Returns domain.ErrNotFound when absent and domain.ErrAlreadyExists on a
	// duplicate case-insensitive label. Provider, mode, identity and enabled
	// remain unchanged.
	// Returns domain.ErrInvalid for an invalid label or credentials. Callers must
	// ensure new credentials reach the connection's stored VenueIdentity; the
	// store cannot check it.
	UpdateTradingConnectionSettings(
		ctx context.Context, id domain.ExternalID, label, credentials string,
	) error

	// SetTradingConnectionEnabled toggles whether new sends may use a connection.
	// Returns domain.ErrNotFound when absent.
	SetTradingConnectionEnabled(
		ctx context.Context, id domain.ExternalID, enabled bool,
	) error

	// SetTradingConnectionFeeAccount sets the account receiving unlinked fees.
	// Empty clears it; unknown connections or accounts return ErrNotFound.
	SetTradingConnectionFeeAccount(
		ctx context.Context, connection domain.ExternalID, account domain.AccountID,
	) error

	// RequireTradingInstrumentChange checks that a change preserves pending mappings.
	// The write transaction repeats this check before changing the mapping.
	RequireTradingInstrumentChange(
		ctx context.Context, connection domain.ExternalID, symbol string, replacement *domain.TradingInstrument,
	) error

	// UpsertTradingInstrument inserts or replaces a connection instrument keyed
	// by (connection, external symbol). An unknown connection returns
	// domain.ErrNotFound; an unknown base or quote asset returns
	// domain.AssetMissingError naming it and never creates the asset. A
	// base/quote pair already mapped to another symbol returns
	// domain.ErrAlreadyExists.
	UpsertTradingInstrument(
		ctx context.Context, instrument domain.TradingInstrument,
	) error

	// ListTradingInstruments returns every instrument of the connection, ordered
	// by external symbol, with asset codes populated.
	ListTradingInstruments(
		ctx context.Context, connection domain.ExternalID,
	) ([]domain.TradingInstrument, error)

	// FindTradingInstrument returns the connection instrument for the base and
	// quote asset pair. The bool is false when absent.
	FindTradingInstrument(
		ctx context.Context,
		connection domain.ExternalID,
		baseAsset string,
		quoteAsset string,
	) (domain.TradingInstrument, bool, error)

	// PutTradingAccess inserts the grant of a connection to one subject - an
	// account or an account group, resolved by code - or replaces its optional
	// bound venue account. An invalid grant returns domain.ErrInvalid before
	// any lookup, so no group code resolves to the default group; an unknown
	// account, group or connection returns domain.ErrNotFound.
	PutTradingAccess(ctx context.Context, access domain.TradingAccess) error

	// RemoveTradingAccess removes the grant of a connection to exactly one
	// subject, account or accountGroup with the other empty; anything else
	// returns domain.ErrInvalid. Returns domain.ErrNotFound when the grant is
	// absent.
	RemoveTradingAccess(
		ctx context.Context, connection domain.ExternalID,
		account domain.AccountID, accountGroup string,
	) error

	// DeleteTradingInstrument removes one mapping. Returns domain.ErrNotFound
	// when the connection or mapping is absent.
	DeleteTradingInstrument(
		ctx context.Context, connection domain.ExternalID, externalSymbol string,
	) error

	// ListTradingAccess returns an account's effective grants, at most one per
	// connection, ordered by connection external id: the account's own grant
	// whole when it has one, otherwise its current group's grant whole, which
	// carries AccountGroup and an empty Account. The own grant wins even when
	// only the group's grant binds a venue account.
	ListTradingAccess(
		ctx context.Context, account domain.AccountID,
	) ([]domain.TradingAccess, error)

	// ListTradingAccessForConnection returns every grant of a connection with
	// the granted account's current group: group grants first, then account
	// grants, each ordered by code and then venue-side account.
	ListTradingAccessForConnection(
		ctx context.Context, connection domain.ExternalID,
	) ([]TradingAccessListRow, error)

	// EarliestVenueOrderTime returns the creation time of the connection's first
	// venue-order link, including terminal orders. The bool is false when the
	// connection has no links.
	EarliestVenueOrderTime(
		ctx context.Context, connection domain.ExternalID,
	) (time.Time, bool, error)

	// CreateVenueOrder creates a pre-send venue-order link and stamps CreatedAt.
	// A non-nil expected mapping must still exist, be enabled and match in the
	// same transaction, or creation returns domain.ErrConflict.
	// A send-attempted or acknowledged link is an internal error. Unknown
	// orders or connections return domain.ErrNotFound; a duplicate order link or
	// client order id returns domain.ErrAlreadyExists.
	CreateVenueOrder(
		ctx context.Context, order domain.VenueOrder, expected *domain.TradingInstrument,
	) (domain.VenueOrder, error)

	// SetVenueOrderID records the venue acknowledgement once. An empty or padded
	// venue id is an internal error, a missing link domain.ErrNotFound, and
	// changing an already recorded id domain.ErrConflict. Repeating the same id
	// is a no-op.
	SetVenueOrderID(
		ctx context.Context, order domain.ExternalID, venueOrderID string,
	) error

	// MarkVenueOrderSendAttempted durably records that the venue call is about to
	// start. Repeating it is a no-op; a missing link returns domain.ErrNotFound.
	MarkVenueOrderSendAttempted(
		ctx context.Context, order domain.ExternalID,
	) error

	// DeleteVenueOrder removes a link whose send never started. A missing link
	// returns domain.ErrNotFound; a send-attempted or acknowledged link returns
	// domain.ErrConflict.
	DeleteVenueOrder(ctx context.Context, order domain.ExternalID) error

	// GetVenueOrder returns the link for the Officer order. The bool is false
	// when absent.
	GetVenueOrder(
		ctx context.Context, order domain.ExternalID,
	) (domain.VenueOrder, bool, error)

	// FindVenueOrderByClientID returns a connection's link for the client order
	// id. The bool is false when absent.
	FindVenueOrderByClientID(
		ctx context.Context,
		connection domain.ExternalID,
		clientOrderID string,
	) (domain.VenueOrder, bool, error)

	// ListOpenVenueOrders returns links whose Officer order status is not
	// terminal, ordered by creation time and Officer order id.
	ListOpenVenueOrders(
		ctx context.Context, connection domain.ExternalID,
	) ([]domain.VenueOrder, error)

	// --- Signing keys and config (key_id is the key's own UUID handle) ---

	// RotateSigningKey inserts a fresh active key and destroys the previous
	// private material in the same transaction. A malformed key returns
	// domain.ErrInvalid and a reused ID returns domain.ErrAlreadyExists.
	// On failure the previous identity remains available.
	RotateSigningKey(ctx context.Context, key domain.SigningKey) error

	// GetActiveSigningKey returns the currently active key with PrivateKey
	// populated. The bool is false when no active key exists.
	GetActiveSigningKey(ctx context.Context) (domain.SigningKey, bool, error)

	// GetSigningKey returns the key with the given key id, PrivateKey populated.
	// Returns domain.ErrNotFound when absent.
	GetSigningKey(ctx context.Context, keyID string) (domain.SigningKey, error)

	// ListSigningKeys returns all keys ordered by created_at DESC. PrivateKey is
	// NOT populated; use GetSigningKey/GetActiveSigningKey for private-key access.
	ListSigningKeys(ctx context.Context) ([]domain.SigningKey, error)

	// --- Realm settings ---

	// GetSetting returns the value of the realm-wide setting stored under key.
	// The bool is false when the setting is absent.
	GetSetting(ctx context.Context, key string) (string, bool, error)

	// SetSetting upserts the value of the realm-wide setting stored under key.
	SetSetting(ctx context.Context, key, value string) error

	// DeleteSetting removes the realm-wide setting stored under key. Returns
	// domain.ErrNotFound when absent.
	DeleteSetting(ctx context.Context, key string) error

	// --- MCP access control ---

	// ListMcpAccess returns the stored per-command MCP enable/disable overrides,
	// keyed by command name. An empty store returns a non-nil empty map.
	ListMcpAccess(ctx context.Context) (map[string]bool, error)

	// SetMcpAccess upserts the enabled state for one command.
	SetMcpAccess(ctx context.Context, command string, enabled bool) error

	// --- Backup / restore (realm-portable) ---

	// ExportBackup reads the bound realm and emits a portable archive holding
	// only the rows the scope includes. Identity in the archive is portable:
	// dictionaries carry their code (plus title), machine records their external
	// id, and every cross-row link is expressed by code or external id. No
	// surrogate key and no engine id is serialized; the realm round-trips between
	// databases with its public identity intact.
	ExportBackup(ctx context.Context, scope backup.Scope) (backup.Archive, error)

	// RestoreBackup imports a portable archive into the bound realm under opts.
	// Dictionaries are inserted first so foreign keys resolve, letting the
	// connector assign fresh surrogate and engine ids in the target database
	// while preserving the archive's code and external id values; machine records
	// then resolve their cross-row links through those preserved identities. The
	// restore honors opts.Mode (replace-all, overwrite, insert-missing) and the
	// scope selectors, and reports per-section counts. The store does not decide
	// whether an engine replacement is required; the node classifies and publishes
	// the committed runtime delta online, setting RestoreSummary.RestartRequired
	// only if it actually replaces the engine.
	//
	// SQL restores that write balances or change account status require
	// opts.CheckBalanceSeed (backup.BalanceSeedCheck). The check runs
	// synchronously inside the transaction holding SQLite's single connection.
	// The check must use only its arguments and must never call the store
	// or a running engine.
	// SDK refusal is a validation error. A missing or failed check is internal.
	//
	// A direct online restore that changes active short-sale proceeds, or clears
	// the average price or P&L halt of an open position and leaves neither, also
	// requires the check for every remaining active balance, even untouched
	// ones. Status changes require the check even for an empty set.
	RestoreBackup(
		ctx context.Context, archive backup.Archive, opts backup.RestoreOptions,
	) (backup.RestoreSummary, error)
}
