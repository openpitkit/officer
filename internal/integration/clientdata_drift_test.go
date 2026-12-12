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

package integration_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/businesscsv"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/store/schema"
	"go.openpit.dev/officer/internal/store/sqlite"
)

const (
	driftBackup      = "backup"
	driftBusinessCSV = "business-csv"
	driftSchema      = "schema"
)

func clientDataDriftLock(t *testing.T, value string) []byte {
	t.Helper()
	price, err := param.NewPriceFromString(value)
	if err != nil {
		t.Fatalf("lock price %q: %v", value, err)
	}
	lock, err := pretrade.NewLockFromEntries([]pretrade.Entry{{
		PolicyGroupID: model.DefaultPolicyGroupID,
		Price:         price,
	}})
	if err != nil {
		t.Fatalf("NewLockFromEntries: %v", err)
	}
	payload, err := lock.MarshalMsgpack()
	if err != nil {
		t.Fatalf("MarshalMsgpack: %v", err)
	}
	return payload
}

type clientDataDrift struct {
	Surface string
	Entity  string
	Field   string
	Kind    string
	Detail  string
}

type clientDataAllow struct {
	Surface string
	Entity  string
	Field   string
	Kind    string
	Why     string
}

var clientDataAllowlist = []clientDataAllow{
	{
		Surface: driftBackup,
		Entity:  "orders",
		Field:   "PrincipalTitle",
		Kind:    "uncovered",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "orders",
		Field:   "PrincipalTitle",
		Kind:    "uncovered",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "trades",
		Field:   "PrincipalTitle",
		Kind:    "uncovered",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBackup,
		Entity:  "orders",
		Field:   "orders.Order.PrincipalTitle",
		Kind:    "excluded-sentinel",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.PrincipalTitle",
		Kind:    "excluded-sentinel",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBackup,
		Entity:  "trades",
		Field:   "trades.PrincipalTitle",
		Kind:    "excluded-sentinel",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBackup,
		Entity:  "adjustments",
		Field:   "adjustments.PrincipalTitle",
		Kind:    "excluded-sentinel",
		Why:     "history resolves the current display name from the principal at read time",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "EffectiveCurrency",
		Kind:    "uncovered",
		Why:     "derived from account, group, and default currency cascade",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "CurrencyOrigin",
		Kind:    "uncovered",
		Why:     "derived label for the winning currency cascade tier",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "GroupCurrency",
		Kind:    "uncovered",
		Why:     "derived from the linked group row during account reads",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "DefaultCurrency",
		Kind:    "uncovered",
		Why:     "derived from the reserved default group row during reads",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "EngineAccountID",
		Kind:    "uncovered",
		Why:     "engine runtime id is reallocated by the target store",
	},
	{
		Surface: driftBackup,
		Entity:  "account-groups",
		Field:   "EngineGroupID",
		Kind:    "uncovered",
		Why:     "engine runtime id is reallocated by the target store",
	},
	{
		Surface: driftBackup,
		Entity:  "assets",
		Field:   "EngineAssetID",
		Kind:    "uncovered",
		Why:     "engine runtime id is reallocated by the target store",
	},
	{
		Surface: driftBackup,
		Entity:  "positions",
		Field:   "AccountCurrency",
		Kind:    "uncovered",
		Why:     "derived from the target account-group currency cascade on read",
	},
	{
		Surface: driftBackup,
		Entity:  "market-data-instruments",
		Field:   "BaseAssetID",
		Kind:    "uncovered",
		Why:     "engine runtime id is resolved from the target asset dictionary",
	},
	{
		Surface: driftBackup,
		Entity:  "market-data-instruments",
		Field:   "QuoteAssetID",
		Kind:    "uncovered",
		Why:     "engine runtime id is resolved from the target asset dictionary",
	},
	{
		Surface: driftBackup,
		Entity:  "market-data-instances",
		Field:   "Credentials",
		Kind:    "type-mismatch",
		Why:     "archive credentials are bytes so sealed values remain byte-exact",
	},
	{
		Surface: driftBackup,
		Entity:  "trading-connections",
		Field:   "Credentials",
		Kind:    "type-mismatch",
		Why:     "archive credentials are bytes so sealed values remain byte-exact",
	},
	{
		Surface: driftBackup,
		Entity:  "signing-keys",
		Field:   "PrivateKey",
		Kind:    "uncovered",
		Why:     "private signing material is intentionally omitted from archives",
	},
	{
		Surface: driftSchema,
		Entity:  "signing_key",
		Field:   "private_key",
		Kind:    "backup-uncovered",
		Why:     "private signing material is intentionally omitted from archives",
	},
	{
		Surface: driftBackup,
		Entity:  "archive",
		Field:   "SigningKeys[0].Active",
		Kind:    "dropped",
		Why:     "restored public-only signing keys are always inactive",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "accounts",
		Field:   "EffectiveCurrency",
		Kind:    "uncovered",
		Why:     "derived from account, group, and default currency cascade",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "accounts",
		Field:   "CurrencyOrigin",
		Kind:    "uncovered",
		Why:     "derived label for the winning currency cascade tier",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "accounts",
		Field:   "GroupCurrency",
		Kind:    "uncovered",
		Why:     "derived from the linked group row during account reads",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "accounts",
		Field:   "DefaultCurrency",
		Kind:    "uncovered",
		Why:     "derived from the reserved default group row during reads",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "accounts",
		Field:   "EngineAccountID",
		Kind:    "uncovered",
		Why:     "engine runtime id is not a portable business CSV column",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "account-groups",
		Field:   "EngineGroupID",
		Kind:    "uncovered",
		Why:     "engine runtime id is not a portable business CSV column",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "account_groups",
		Field:   "EngineGroupID",
		Kind:    "uncovered",
		Why:     "engine runtime id is not a portable business CSV column",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "positions",
		Field:   "UpdatedAt",
		Kind:    "uncovered",
		Why:     "position update timestamps are not part of the business export",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "positions",
		Field:   "AccountCurrency",
		Kind:    "uncovered",
		Why: "derived from the account's currency cascade, not independent " +
			"position state; the account row carries the currency it denominates in",
	},
	{
		Surface: driftBackup,
		Entity:  "orders",
		Field:   "CommissionSubtotals",
		Kind:    "uncovered",
		Why:     "derived read model aggregated from trades, not an independent backup field",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "orders",
		Field:   "CommissionSubtotals",
		Kind:    "uncovered",
		Why:     "derived read model aggregated from trades, not an independent CSV field",
	},
	{
		Surface: driftBusinessCSV,
		Entity:  "trades",
		Field:   "Commission",
		Kind:    "uncovered",
		Why:     "structured commission is split into commission_amount and commission_currency columns",
	},
	{
		Surface: driftSchema,
		Entity:  "*",
		Field:   "id",
		Kind:    "internal",
		Why:     "SQLite surrogate primary key is not a portable client field",
	},
	{
		Surface: driftSchema,
		Entity:  "*",
		Field:   "realm_id",
		Kind:    "internal",
		Why:     "single-realm store binding supplies the realm identity",
	},
	{
		Surface: driftSchema,
		Entity:  "audit",
		Field:   "account_identity",
		Kind:    "backup-uncovered",
		Why: "engine account id is local to the source store; the archive has no " +
			"portable target identity, so restore marks it unavailable",
	},
	{
		Surface: driftSchema,
		Entity:  "audit",
		Field:   "group_identity",
		Kind:    "backup-uncovered",
		Why: "engine group id is local to the source store; the archive has no " +
			"portable target identity, so restore marks it unavailable",
	},
	{
		Surface: driftSchema,
		Entity:  "balance",
		Field:   "updated_at",
		Kind:    "business-csv-uncovered",
		Why:     "the export omits the internal snapshot timestamp",
	},
	{
		Surface: driftSchema,
		Entity:  "account",
		Field:   "block_policy",
		Kind:    "business-csv-uncovered",
		Why:     "the export omits the engine policy that caused an account block",
	},
	{
		Surface: driftSchema,
		Entity:  "account",
		Field:   "block_code",
		Kind:    "business-csv-uncovered",
		Why:     "the export omits the engine reject code that caused an account block",
	},
	{
		Surface: driftSchema,
		Entity:  "account",
		Field:   "block_details",
		Kind:    "business-csv-uncovered",
		Why:     "the export omits engine-specific account block details",
	},
	{
		Surface: driftSchema,
		Entity:  "order_record",
		Field:   "leaves_quantity",
		Kind:    "business-csv-uncovered",
		Why:     "orders are export-only business CSV rows and omit runtime leaves",
	},
	{
		Surface: driftSchema,
		Entity:  "order_record",
		Field:   "reserved_quantity",
		Kind:    "business-csv-uncovered",
		Why:     "orders are export-only business CSV rows and omit internal reservation state",
	},
	{
		Surface: driftSchema,
		Entity:  "order_record",
		Field:   "lock",
		Kind:    "business-csv-uncovered",
		Why:     "orders are export-only business CSV rows and omit opaque engine locks",
	},
	{
		Surface: driftBackup,
		Entity:  "adjustments",
		Field:   "adjustments.Accepted",
		Kind:    "optional-sentinel",
		Why:     "accepted/rejected adjustment variants are covered by separate sentinel rows",
	},
	{
		Surface: driftBackup,
		Entity:  "adjustments",
		Field:   "adjustments.Rejected",
		Kind:    "optional-sentinel",
		Why:     "accepted/rejected adjustment variants are covered by separate sentinel rows",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "accounts.Archived",
		Kind:    "optional-sentinel",
		Why:     "accounts with open reservations stay active, acc-archived covers the archived state",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "accounts.Pnl",
		Kind:    "optional-sentinel",
		Why:     "a halted account carries no P&L number; the pair is covered by separate sentinel accounts",
	},
	{
		Surface: driftBackup,
		Entity:  "accounts",
		Field:   "accounts.PnlHaltReason",
		Kind:    "optional-sentinel",
		Why:     "an account with a P&L number is not halted; the pair is covered by separate sentinel accounts",
	},
	{
		Surface: driftBackup,
		Entity:  "positions",
		Field:   "positions.ShortProceeds",
		Kind:    "optional-sentinel",
		Why:     "a non-negative position holds no proceeds; the negative sentinel covers the field",
	},

	{
		Surface: driftBackup,
		Entity:  "positions",
		Field:   "positions.RealizedPnl",
		Kind:    "optional-sentinel",
		Why:     "a halted realized P&L carries no number; the pair is covered by separate sentinel positions",
	},
	{
		Surface: driftBackup,
		Entity:  "positions",
		Field:   "positions.RealizedPnlHaltReason",
		Kind:    "optional-sentinel",
		Why:     "an authoritative realized P&L number is not halted; the pair is covered by separate sentinel positions",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.RejectCode",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "orders",
		Field:   "orders.Order.Lock",
		Kind:    "optional-sentinel",
		Why:     "a waiting review order has no reservation; the filled sentinel covers the lock",
	},
	{
		Surface: driftBackup,
		Entity:  "orders",
		Field:   "orders.Order.CommissionSubtotals",
		Kind:    "optional-sentinel",
		Why:     "a waiting review order has no fills; the filled sentinel covers commission subtotals",
	},
	{
		Surface: driftBackup,
		Entity:  "orders",
		Field:   "orders.Order.DropCopy",
		Kind:    "optional-sentinel",
		Why:     "the review sentinel is a regular submission; the filled sentinel covers drop-copy",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.RejectScope",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.RejectPolicy",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.RejectReason",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.RejectDetails",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.FillQuantity",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.FillPrice",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.FillLockPrice",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.LeavesQuantity",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.OrderStatus",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.Commission",
		Kind:    "optional-sentinel",
		Why:     "event payload variants populate only fields owned by their event type",
	},
	{
		Surface: driftBackup,
		Entity:  "order-events",
		Field:   "order-events.Payload.ExecutionReport",
		Kind:    "optional-sentinel",
		Why:     "only execution-report events carry the audit-safe original request",
	},
	{
		Surface: driftBackup,
		Entity:  "order-size-limits",
		Field:   "order-size-limits.MaxQuantity",
		Kind:    "optional-sentinel",
		Why:     "underlying and settlement scopes carry mutually exclusive cap fields across separate sentinel rows",
	},
	{
		Surface: driftBackup,
		Entity:  "order-size-limits",
		Field:   "order-size-limits.MaxNotional",
		Kind:    "optional-sentinel",
		Why:     "underlying and settlement scopes carry mutually exclusive cap fields across separate sentinel rows",
	},
	{
		Surface: driftBackup,
		Entity:  "spot-funds-pnl-bounds-limits",
		Field:   "spot-funds-pnl-bounds-limits.Account",
		Kind:    "optional-sentinel",
		Why:     "account and group scopes populate their own identity axis",
	},
	{
		Surface: driftBackup,
		Entity:  "spot-funds-pnl-bounds-limits",
		Field:   "spot-funds-pnl-bounds-limits.AccountGroup",
		Kind:    "optional-sentinel",
		Why:     "account and group scopes populate their own identity axis",
	},
	{
		Surface: driftBackup,
		Entity:  "trading-access",
		Field:   "trading-access.Account",
		Kind:    "optional-sentinel",
		Why:     "account and group grants populate their own subject; separate sentinel rows cover both",
	},
	{
		Surface: driftBackup,
		Entity:  "trading-connections",
		Field:   "trading-connections.FeeAccount",
		Kind:    "optional-sentinel",
		Why:     "the test connection has no venue fee account; the venue sentinel covers the non-empty field",
	},
	{
		Surface: driftBackup,
		Entity:  "trading-access",
		Field:   "trading-access.AccountGroup",
		Kind:    "optional-sentinel",
		Why:     "account and group grants populate their own subject; separate sentinel rows cover both",
	},
}

type paritySpec struct {
	surface string
	entity  string
	source  reflect.Type
	target  reflect.Type
	fields  map[string]string
}

type csvColumnSpec struct {
	entity  string
	source  reflect.Type
	fields  map[string]string
	omitted map[string]string
}

type csvSentinelSpec struct {
	keyColumns      []string
	keyValues       []string
	requiredColumns []string
}

type schemaSurfaceSpec struct {
	backup      map[string]string
	businessCSV map[string]string
}

func (s schemaSurfaceSpec) hasPortableSpec() bool {
	return s.backup != nil || s.businessCSV != nil
}

type businessCSVEntityContract struct {
	entity     string
	table      string
	source     reflect.Type
	keyColumns []string
	keyValues  []string
	// omitColumns names business-CSV columns the primary sentinel row cannot
	// carry because another row in extraRows owns them. Only for genuinely
	// mutually exclusive columns; every column must stay required on some row,
	// which TestClientDataBusinessCSVSentinelRowsCoverEveryColumn enforces.
	omitColumns []string
	// extraRows are further sentinel rows for a table whose columns cannot all
	// be non-empty at once.
	extraRows []csvSentinelRow
}

// csvSentinelRow is one additional keyed sentinel row of an entity, identified
// by the contract's keyColumns, that deliberately leaves omitColumns empty.
type csvSentinelRow struct {
	keyValues   []string
	omitColumns []string
}

var backupParitySpecs = []paritySpec{
	{
		surface: driftBackup,
		entity:  "asset-classes",
		source:  reflect.TypeOf(domain.AssetClass{}),
		target:  reflect.TypeOf(domain.AssetClass{}),
	},
	{
		surface: driftBackup,
		entity:  "assets",
		source:  reflect.TypeOf(domain.Asset{}),
		target:  reflect.TypeOf(backup.Asset{}),
	},
	{
		surface: driftBackup,
		entity:  "principals",
		source:  reflect.TypeOf(domain.Principal{}),
		target:  reflect.TypeOf(domain.Principal{}),
	},
	{
		surface: driftBackup,
		entity:  "account-groups",
		source:  reflect.TypeOf(domain.AccountGroup{}),
		target:  reflect.TypeOf(backup.AccountGroup{}),
	},
	{
		surface: driftBackup,
		entity:  "accounts",
		source:  reflect.TypeOf(domain.Account{}),
		target:  reflect.TypeOf(backup.Account{}),
	},
	{
		surface: driftBackup,
		entity:  "positions",
		source:  reflect.TypeOf(domain.Balance{}),
		target:  reflect.TypeOf(backup.Balance{}),
	},
	{
		surface: driftBackup,
		entity:  "rate-limits",
		source:  reflect.TypeOf(domain.LimitRate{}),
		target:  reflect.TypeOf(domain.LimitRate{}),
	},
	{
		surface: driftBackup,
		entity:  "order-size-limits",
		source:  reflect.TypeOf(domain.LimitOrderSize{}),
		target:  reflect.TypeOf(domain.LimitOrderSize{}),
	},
	{
		surface: driftBackup,
		entity:  "position-limits",
		source:  reflect.TypeOf(domain.LimitPosition{}),
		target:  reflect.TypeOf(domain.LimitPosition{}),
	},
	{
		surface: driftBackup,
		entity:  "spot-funds-pnl-bounds-limits",
		source:  reflect.TypeOf(domain.LimitSpotFundsPnlBounds{}),
		target:  reflect.TypeOf(domain.LimitSpotFundsPnlBounds{}),
	},
	{
		surface: driftBackup,
		entity:  "adjustments",
		source:  reflect.TypeOf(domain.AccountAdjustmentRecord{}),
		target:  reflect.TypeOf(domain.AccountAdjustmentRecord{}),
	},
	{
		surface: driftBackup,
		entity:  "adjustment-requests",
		source:  reflect.TypeOf(domain.AdjustmentRequest{}),
		target:  reflect.TypeOf(domain.AdjustmentRequest{}),
	},
	{
		surface: driftBackup,
		entity:  "adjustment-accepted-outcomes",
		source:  reflect.TypeOf(domain.AdjustmentOutcomeAccepted{}),
		target:  reflect.TypeOf(domain.AdjustmentOutcomeAccepted{}),
	},
	{
		surface: driftBackup,
		entity:  "adjustment-rejected-outcomes",
		source:  reflect.TypeOf(domain.AdjustmentOutcomeRejected{}),
		target:  reflect.TypeOf(domain.AdjustmentOutcomeRejected{}),
	},
	{
		surface: driftBackup,
		entity:  "orders",
		source:  reflect.TypeOf(domain.Order{}),
		target:  reflect.TypeOf(backup.OrderRecord{}),
		fields: map[string]string{
			"At":               "Order.At",
			"ExternalID":       "Order.ExternalID",
			"AmountValue":      "Order.AmountValue",
			"Leaves":           "Order.Leaves",
			"ReservedQuantity": "Order.ReservedQuantity",
			"Price":            "Order.Price",
			"Principal":        "Order.Principal",
			"BaseAsset":        "Order.BaseAsset",
			"QuoteAsset":       "Order.QuoteAsset",
			"Lock":             "Order.Lock",
			"Account":          "Order.Account",
			"Source":           "Order.Source",
			"Side":             "Order.Side",
			"AmountKind":       "Order.AmountKind",
			"Status":           "Order.Status",
			"DropCopy":         "Order.DropCopy",
		},
	},
	{
		surface: driftBackup,
		entity:  "order-events",
		source:  reflect.TypeOf(domain.OrderEvent{}),
		target:  reflect.TypeOf(domain.OrderEvent{}),
	},
	{
		surface: driftBackup,
		entity:  "order-event-payloads",
		source:  reflect.TypeOf(domain.OrderEventPayload{}),
		target:  reflect.TypeOf(domain.OrderEventPayload{}),
	},
	{
		surface: driftBackup,
		entity:  "event-attestations",
		source:  reflect.TypeOf(domain.EventAttestation{}),
		target:  reflect.TypeOf(domain.EventAttestation{}),
	},
	{
		surface: driftBackup,
		entity:  "trades",
		source:  reflect.TypeOf(domain.Trade{}),
		target:  reflect.TypeOf(domain.Trade{}),
	},
	{
		surface: driftBackup,
		entity:  "audit",
		source:  reflect.TypeOf(domain.AuditRow{}),
		target:  reflect.TypeOf(domain.AuditRow{}),
	},
	{
		surface: driftBackup,
		entity:  "market-data-instances",
		source:  reflect.TypeOf(domain.MarketDataInstance{}),
		target:  reflect.TypeOf(backup.MarketDataInstance{}),
	},
	{
		surface: driftBackup,
		entity:  "market-data-instruments",
		source:  reflect.TypeOf(domain.MarketDataInstrument{}),
		target:  reflect.TypeOf(backup.MarketDataInstrument{}),
	},
	{
		surface: driftBackup,
		entity:  "trading-connections",
		source:  reflect.TypeOf(domain.TradingConnection{}),
		target:  reflect.TypeOf(backup.TradingConnection{}),
	},
	{
		surface: driftBackup,
		entity:  "trading-instruments",
		source:  reflect.TypeOf(domain.TradingInstrument{}),
		target:  reflect.TypeOf(backup.TradingInstrument{}),
	},
	{
		surface: driftBackup,
		entity:  "trading-access",
		source:  reflect.TypeOf(domain.TradingAccess{}),
		target:  reflect.TypeOf(backup.TradingAccess{}),
	},
	{
		surface: driftBackup,
		entity:  "venue-orders",
		source:  reflect.TypeOf(domain.VenueOrder{}),
		target:  reflect.TypeOf(backup.VenueOrder{}),
	},
	{
		surface: driftBackup,
		entity:  "market-data-quotes",
		source:  reflect.TypeOf(domain.MarketDataQuote{}),
		target:  reflect.TypeOf(domain.MarketDataQuote{}),
	},
	{
		surface: driftBackup,
		entity:  "signing-keys",
		source:  reflect.TypeOf(domain.SigningKey{}),
		target:  reflect.TypeOf(backup.SigningKey{}),
	},
	{
		surface: driftBackup,
		entity:  "settings",
		source:  reflect.TypeOf(backup.SettingEntry{}),
		target:  reflect.TypeOf(backup.SettingEntry{}),
	},
}

var businessCSVEntityContracts = []businessCSVEntityContract{
	{
		entity:     string(businesscsv.EntityAccountGroups),
		table:      "account_group",
		source:     reflect.TypeOf(domain.AccountGroup{}),
		keyColumns: []string{"code"},
		keyValues:  []string{"grp-1"},
	},
	{
		entity:     string(businesscsv.EntityAccounts),
		table:      "account",
		source:     reflect.TypeOf(domain.Account{}),
		keyColumns: []string{"code"},
		keyValues:  []string{"acc-1"},
		// A halted account carries no P&L number and an account with a number
		// is not halted, so the two columns are covered by one row each.
		omitColumns: []string{"pnl_halt_reason", "archived"},
		extraRows: []csvSentinelRow{{
			keyValues:   []string{"acc-archived"},
			omitColumns: []string{"pnl_halt_reason"},
		}, {
			keyValues:   []string{"acc-halted"},
			omitColumns: []string{"pnl", "archived"},
		}},
	},
	{
		entity:     string(businesscsv.EntityPositions),
		table:      "balance",
		source:     reflect.TypeOf(domain.Balance{}),
		keyColumns: []string{"account_code", "asset"},
		keyValues:  []string{"acc-1", "AAPL"},
		// Realized P&L and its halt reason are mutually exclusive, like the
		// account-level accumulator above.
		omitColumns: []string{"realized_pnl_halt_reason"},
		extraRows: []csvSentinelRow{{
			keyValues:   []string{"acc-halted", "AAPL"},
			omitColumns: []string{"realized_pnl", "short_proceeds"},
		}},
	},
	{
		entity:     string(businesscsv.EntityOrders),
		table:      "order_record",
		source:     reflect.TypeOf(domain.Order{}),
		keyColumns: []string{"id"},
		keyValues:  []string{"order-sentinel-1"},
	},
	{
		entity:     string(businesscsv.EntityTrades),
		table:      "trade",
		source:     reflect.TypeOf(domain.Trade{}),
		keyColumns: []string{"order_id"},
		keyValues:  []string{"order-sentinel-1"},
	},
}

var expectedSchemaTableNames = []string{
	"account",
	"account_group",
	"account_pnl_reset_receipt",
	"actionable_alert",
	"adjustment",
	"adjustment_status",
	"adjustment_type",
	"alert_delivery",
	"alert_read_state",
	"asset",
	"asset_class",
	"attestation_alg",
	"attestation_mode",
	"attestation_request_type",
	"audit",
	"audit_action",
	"balance",
	"balance_short_proceeds",
	"event_attestation",
	"execution_report",
	"execution_report_event",
	"limit_order_size",
	"limit_position",
	"limit_rate",
	"limit_spot_funds_pnl_bound",
	"market_data_instance",
	"market_data_instrument",
	"mcp_access",
	"order_amount_kind",
	"order_event",
	"order_event_type",
	"order_record",
	"order_review",
	"order_side",
	"order_status",
	"principal",
	"realm",
	"scheduler_execution",
	"scheduler_job",
	"secret_state",
	"setting",
	"signing_key",
	"source_kind",
	"trade",
	"trading_access",
	"trading_connection",
	"trading_instrument",
	"trading_test_policy",
	"venue_order",
}

var nonClientDataSchemaTables = map[string]string{
	"adjustment_status":        "closed-domain reference dictionary, not portable client data",
	"adjustment_type":          "closed-domain reference dictionary, not portable client data",
	"attestation_alg":          "closed-domain reference dictionary, not portable client data",
	"attestation_mode":         "closed-domain reference dictionary, not portable client data",
	"attestation_request_type": "closed-domain reference dictionary, not portable client data",
	"audit_action":             "closed-domain reference dictionary, not portable client data",
	"order_amount_kind":        "closed-domain reference dictionary, not portable client data",
	"order_event_type":         "closed-domain reference dictionary, not portable client data",
	"order_side":               "closed-domain reference dictionary, not portable client data",
	"order_status":             "closed-domain reference dictionary, not portable client data",
	"realm":                    "single-row realm identity metadata, not portable realm contents",
	"secret_state":             "single-row installation cryptographic state, tied to its master key and not portable",
	"source_kind":              "closed-domain reference dictionary, not portable client data",
}

// schemaClientTables is the canonical client-data contract. Each SQLite column
// must be listed here exactly once for its table. A non-empty backup or
// businessCSV value names the portable field/column carrying it; an empty value
// means the surface intentionally does not carry that column and must be covered
// by an allowlist entry when the table participates in that surface.
var schemaClientTables = map[string]schemaSurfaceSpec{
	"account_pnl_reset_receipt": {backup: map[string]string{"run_id": "AccountPnlResetReceipts[].RunID", "account_id": "AccountPnlResetReceipts[].Account"}},
	"scheduler_job": {
		backup: map[string]string{
			"job_id": "ID", "spec": "Spec", "state": "State",
			"next_at": "Next.At", "next_day": "Next.Day", "next_skip": "Next.Skip",
			"completed_runs": "CompletedRuns", "run_id": "Active.ID",
			"run_started_at": "Active.StartedAt", "run_attempt": "Active.Attempt",
			"last_run_id": "Last.ID", "last_attempt": "Last.Attempt",
			"error": "Error", "revision": "Revision",
		},
	},
	"scheduler_execution": {
		backup: map[string]string{
			"run_id": "Run.ID", "attempt": "Run.Attempt", "job_id": "Run.JobID",
			// The immutable JSON record is the complete portable Execution.
			"record": "ScheduledExecutions[]",
		},
	},
	"actionable_alert": {backup: map[string]string{"external_id": "ID", "type": "Type", "at": "At", "source": "Source", "payload": "Payload"}},
	"alert_read_state": {backup: map[string]string{"alert_id": "Alerts.ID", "principal": "ReadStates key", "is_read": "ReadStates value"}},
	"alert_delivery":   {backup: map[string]string{"alert_id": "Alerts.ID", "channel": "Deliveries key", "failed": "Deliveries value"}},
	"asset": {
		backup: map[string]string{
			"code":     "Code",
			"title":    "Title",
			"class_id": "AssetClass",
		},
	},
	"asset_class": {
		backup: map[string]string{
			"code":  "Code",
			"title": "Title",
			"notes": "Notes",
		},
	},
	"principal": {
		backup: map[string]string{
			"code":  "Code",
			"title": "Title",
		},
	},
	"account_group": {
		backup: map[string]string{
			"code":              "Code",
			"title":             "Title",
			"currency_asset_id": "Currency",
			"notes":             "Notes",
			"blocked":           "Blocked",
			"block_reason":      "BlockReason",
		},
		businessCSV: map[string]string{
			"code":              "code",
			"title":             "title",
			"currency_asset_id": "currency",
			"notes":             "notes",
			"blocked":           "blocked",
			"block_reason":      "block_reason",
		},
	},
	"account": {
		backup: map[string]string{
			"code":              "Code",
			"title":             "Title",
			"group_id":          "GroupCode",
			"currency_asset_id": "Currency",
			"pnl":               "Pnl",
			"pnl_halt_reason":   "PnlHaltReason",
			"notes":             "Notes",
			"blocked":           "Blocked",
			"block_reason":      "BlockReason",
			"block_policy":      "BlockPolicy",
			"block_code":        "BlockCode",
			"block_details":     "BlockDetails",
			"archived":          "Archived",
		},
		businessCSV: map[string]string{
			"code":              "code",
			"title":             "title",
			"group_id":          "group_code",
			"currency_asset_id": "currency",
			"pnl":               "pnl",
			"pnl_halt_reason":   "pnl_halt_reason",
			"notes":             "notes",
			"blocked":           "blocked",
			"block_reason":      "block_reason",
			"block_policy":      "",
			"block_code":        "",
			"block_details":     "",
			"archived":          "archived",
		},
	},
	"balance_short_proceeds": {
		backup: map[string]string{
			"account_id": "Account", "asset_id": "Asset",
			"currency_asset_id": "ShortProceeds[].Currency", "amount": "ShortProceeds[].Amount", "cost_basis": "ShortProceeds[].CostBasis",
		},
	},
	"balance": {
		backup: map[string]string{
			"account_id":               "Account",
			"asset_id":                 "Asset",
			"available":                "Available",
			"held":                     "Held",
			"incoming":                 "Incoming",
			"average_entry_price":      "AverageEntryPrice",
			"realized_pnl":             "RealizedPnl",
			"realized_pnl_halt_reason": "RealizedPnlHaltReason",
			"updated_at":               "UpdatedAt",
		},
		businessCSV: map[string]string{
			"account_id":               "account_code",
			"asset_id":                 "asset",
			"available":                "available",
			"held":                     "held",
			"incoming":                 "incoming",
			"average_entry_price":      "average_entry_price",
			"realized_pnl":             "realized_pnl",
			"realized_pnl_halt_reason": "realized_pnl_halt_reason",
		},
	},
	"limit_rate": {
		backup: map[string]string{
			"mode":       "Mode",
			"scope":      "Scope",
			"account_id": "Account",
			"asset_id":   "Asset",
			"max_orders": "MaxOrders",
			"window":     "Window",
		},
	},
	"limit_order_size": {
		backup: map[string]string{
			"mode":         "Mode",
			"scope":        "Scope",
			"account_id":   "Account",
			"asset_id":     "Asset",
			"max_quantity": "MaxQuantity",
			"max_notional": "MaxNotional",
		},
	},
	"limit_position": {
		backup: map[string]string{
			"mode":         "Mode",
			"scope":        "Scope",
			"account_id":   "Account",
			"asset_id":     "Asset",
			"max_position": "MaxPosition",
			"max_short":    "MaxShort",
		},
	},
	"limit_spot_funds_pnl_bound": {
		backup: map[string]string{
			"mode":              "Mode",
			"axis":              "Axis",
			"scope":             "Scope",
			"account_id":        "Account",
			"account_group_id":  "AccountGroup",
			"currency_asset_id": "Currency",
			"lower_bound":       "LowerBound",
			"upper_bound":       "UpperBound",
		},
	},
	"adjustment": {
		backup: map[string]string{
			"external_id":  "ExternalID",
			"account_id":   "Account",
			"asset_id":     "Asset",
			"principal_id": "Principal",
			"at":           "At",
			"source_id":    "Source",
			"status_id":    "Accepted/Rejected",
			"type_id":      "Request.Type",
			"request":      "Request",
			"outcome":      "Accepted/Rejected",
		},
	},
	"order_record": {
		backup: map[string]string{
			"external_id":       "ExternalID",
			"account_id":        "Account",
			"base_asset_id":     "BaseAsset",
			"quote_asset_id":    "QuoteAsset",
			"principal_id":      "Principal",
			"at":                "At",
			"source_id":         "Source",
			"side_id":           "Side",
			"amount_kind_id":    "AmountKind",
			"amount_value":      "AmountValue",
			"leaves_quantity":   "Leaves",
			"reserved_quantity": "ReservedQuantity",
			"price":             "Price",
			"status_id":         "Status",
			"drop_copy":         "DropCopy",
			"lock":              "Lock",
		},
		businessCSV: map[string]string{
			"external_id":       "id",
			"account_id":        "account_code",
			"base_asset_id":     "base_asset",
			"quote_asset_id":    "quote_asset",
			"principal_id":      "principal",
			"at":                "at",
			"source_id":         "source",
			"side_id":           "side",
			"amount_kind_id":    "amount_kind",
			"amount_value":      "amount_value",
			"leaves_quantity":   "",
			"reserved_quantity": "",
			"price":             "price",
			"status_id":         "status",
			"drop_copy":         "drop_copy",
			"lock":              "",
		},
	},
	"order_event": {
		backup: map[string]string{
			"external_id":  "ExternalID",
			"order_id":     "Order",
			"principal_id": "Principal",
			"at":           "At",
			"type_id":      "Type",
			"source_id":    "Source",
			"payload":      "Payload",
		},
	},
	"event_attestation": {
		backup: map[string]string{
			"event_id":        "OrderEvents.Attestation",
			"signed_envelope": "Attestation.SignedEnvelope",
			"signing_key_id":  "Attestation.KeyID",
			"alg_id":          "Attestation.Alg",
			"request_type_id": "Attestation.RequestType",
			"mode_id":         "Attestation.Mode",
			"issued_at":       "Attestation.IssuedAt",
		},
	},
	"execution_report": {
		backup: map[string]string{
			"external_id": "ExternalID",
			"order_id":    "Order",
			"at":          "At",
		},
	},
	"execution_report_event": {
		backup: map[string]string{
			"report_id": "Report",
			"event_id":  "Event",
		},
	},
	"trade": {
		backup: map[string]string{
			"venue_trade_id":      "VenueTradeID",
			"external_id":         "ExternalID",
			"order_id":            "Order",
			"account_id":          "Account",
			"base_asset_id":       "BaseAsset",
			"quote_asset_id":      "QuoteAsset",
			"principal_id":        "Principal",
			"at":                  "At",
			"source_id":           "Source",
			"side_id":             "Side",
			"quantity":            "Quantity",
			"price":               "Price",
			"lock_price":          "LockPrice",
			"commission_amount":   "Commission.Amount",
			"commission_currency": "Commission.Currency",
		},
		businessCSV: map[string]string{
			"external_id":         "id",
			"order_id":            "order_id",
			"account_id":          "account_code",
			"base_asset_id":       "base_asset",
			"quote_asset_id":      "quote_asset",
			"principal_id":        "principal",
			"at":                  "at",
			"source_id":           "source",
			"side_id":             "side",
			"quantity":            "quantity",
			"price":               "price",
			"lock_price":          "lock_price",
			"commission_amount":   "commission_amount",
			"commission_currency": "commission_currency",
			"venue_trade_id":      "venue_trade_id",
		},
	},
	"audit": {
		backup: map[string]string{
			"order_id":         "OrderID",
			"verdict":          "Verdict",
			"reject_code":      "RejectCode",
			"external_id":      "ExternalID",
			"account_code":     "Account",
			"account_title":    "AccountTitle",
			"asset_code":       "Asset",
			"group_code":       "Group",
			"actor_code":       "Actor",
			"actor_title":      "ActorTitle",
			"at":               "At",
			"action_id":        "Action",
			"source_id":        "Source",
			"detail":           "Detail.Text",
			"detail_code":      "Detail.Code",
			"detail_params":    "Detail.Params",
			"detail_fields":    "Detail.Fields",
			"account_identity": "",
			"group_identity":   "",
		},
	},
	"market_data_instance": {
		backup: map[string]string{
			"external_id": "ExternalID",
			"provider":    "Provider",
			"label":       "Label",
			"credentials": "Credentials",
			"enabled":     "Enabled",
		},
	},
	"market_data_instrument": {
		backup: map[string]string{
			"instance_id":     "Instance",
			"external_symbol": "ExternalSymbol",
			"base_asset_id":   "BaseAsset",
			"quote_asset_id":  "QuoteAsset",
			"enabled":         "Enabled",
			"manual_price":    "ManualPrice",
		},
	},
	"trading_connection": {
		backup: map[string]string{
			"external_id":    "ExternalID",
			"provider":       "Provider",
			"label":          "Label",
			"mode":           "Mode",
			"venue_identity": "VenueIdentity",
			"credentials":    "Credentials",
			"enabled":        "Enabled",
			"fee_account_id": "FeeAccount",
		},
	},
	"trading_instrument": {
		backup: map[string]string{
			"connection_id":   "Connection",
			"external_symbol": "ExternalSymbol",
			"base_asset_id":   "BaseAsset",
			"quote_asset_id":  "QuoteAsset",
			"enabled":         "Enabled",
		},
	},
	"trading_access": {
		backup: map[string]string{
			"account_id":       "Account",
			"account_group_id": "AccountGroup",
			"connection_id":    "Connection",
			"venue_account":    "VenueAccount",
		},
	},
	"trading_test_policy": {
		backup: map[string]string{
			"connection_id": "Connection",
			"revision":      "Revision",
			"rules":         "Rules",
		},
	},
	"order_review": {
		backup: map[string]string{
			"order_id":      "Order",
			"mode_id":       "Mode",
			"held":          "Held",
			"connection_id": "Connection",
			"venue_account": "VenueAccount",
			"route":         "Route",
		},
	},
	"venue_order": {
		backup: map[string]string{
			"order_id":        "Order",
			"connection_id":   "Connection",
			"venue_account":   "VenueAccount",
			"route":           "Route",
			"client_order_id": "ClientOrderID",
			"send_attempted":  "SendAttempted",
			"venue_order_id":  "VenueOrderID",
			"created_at":      "CreatedAt",
		},
	},
	"signing_key": {
		backup: map[string]string{
			"key_id":      "KeyID",
			"alg":         "Alg",
			"private_key": "",
			"public_key":  "PublicKey",
			"created_at":  "CreatedAt",
			"active":      "Active",
		},
	},
	"setting": {
		backup: map[string]string{
			"key":   "Key",
			"value": "Value",
		},
	},
	"mcp_access": {
		backup: map[string]string{
			"command": "map key",
			"enabled": "map value",
		},
	},
}

var businessCSVColumnSpecs = buildBusinessCSVColumnSpecs()

var businessCSVSentinelSpecs = buildBusinessCSVSentinelSpecs()

func TestClientDataBackupRoundTripDrift(t *testing.T) {
	ctx := systemCtx()
	_, source := newClientDataDriftRealm(t, ctx)
	seedClientDataDriftRealm(t, ctx, source)

	sourceArchive, err := source.ExportBackup(ctx, backup.Scope{All: true})
	if err != nil {
		t.Fatalf("ExportBackup source: %v", err)
	}

	var findings []clientDataDrift
	findings = append(findings, nonZeroBackupFindings(sourceArchive.Data)...)

	_, target := newClientDataDriftRealm(t, ctx)
	_, err = target.RestoreBackup(ctx, sourceArchive, backup.RestoreOptions{
		CheckBalanceSeed: engine.CheckBalanceSeed,
		Scope:            backup.Scope{All: true},
		Mode:             backup.RestoreModeReplaceAll,
	})
	if err != nil {
		t.Fatalf("RestoreBackup target: %v", err)
	}
	targetArchive, err := target.ExportBackup(ctx, backup.Scope{All: true})
	if err != nil {
		t.Fatalf("ExportBackup target: %v", err)
	}
	findings = append(findings, diffValue(
		driftBackup, "archive", "", sourceArchive.Data, targetArchive.Data,
	)...)
	reportClientDataDrift(t, findings)
}

func TestClientDataBusinessCSVExportDrift(t *testing.T) {
	ctx := systemCtx()
	_, source := newClientDataDriftRealm(t, ctx)
	seedClientDataDriftRealm(t, ctx, source)

	var findings []clientDataDrift
	for _, entity := range []businesscsv.Entity{
		businesscsv.EntityAccountGroups,
		businesscsv.EntityAccounts,
		businesscsv.EntityPositions,
		businesscsv.EntityOrders,
		businesscsv.EntityTrades,
	} {
		body, err := encodeBusinessCSVFromStore(ctx, source, entity)
		if err != nil {
			t.Fatalf("encode business CSV %s: %v", entity, err)
		}
		findings = append(findings, csvNonZeroFindings(string(entity), body)...)
	}
	reportClientDataDrift(t, findings)
}

// TestClientDataBusinessCSVSentinelRowsCoverEveryColumn keeps the per-row
// omitColumns escape hatch honest: splitting a mutually exclusive pair across
// two sentinel rows is allowed, dropping a column from every row is not, since
// that would leave the column unexercised while the export drift check still
// passed.
func TestClientDataBusinessCSVSentinelRowsCoverEveryColumn(t *testing.T) {
	for _, contract := range businessCSVEntityContracts {
		surface := schemaClientTables[contract.table]
		if surface.businessCSV == nil {
			continue
		}
		covered := map[string]bool{}
		for _, spec := range businessCSVSentinelSpecs[contract.entity] {
			for _, column := range spec.requiredColumns {
				covered[column] = true
			}
		}
		for _, column := range surface.businessCSV {
			if column == "" || covered[column] {
				continue
			}
			t.Errorf(
				"business CSV %s column %q is required by no sentinel row",
				contract.entity, column,
			)
		}
	}
}

func encodeBusinessCSVFromStore(
	ctx context.Context,
	realm store.RealmStore,
	entity businesscsv.Entity,
) ([]byte, error) {
	const delimiter = businesscsv.DelimiterSemicolon
	switch entity {
	case businesscsv.EntityAccountGroups:
		groups, err := realm.ListGroups(ctx)
		if err != nil {
			return nil, err
		}
		filtered := groups[:0]
		for _, group := range groups {
			if group.Code != "" {
				filtered = append(filtered, group)
			}
		}
		return businesscsv.EncodeGroups(filtered, delimiter)
	case businesscsv.EntityAccounts:
		rows, err := realm.ListAccounts(ctx)
		if err != nil {
			return nil, err
		}
		return businesscsv.EncodeAccounts(rows, delimiter)
	case businesscsv.EntityPositions:
		rows, err := realm.ListBalances(ctx, "", "")
		if err != nil {
			return nil, err
		}
		return businesscsv.EncodePositions(rows, delimiter)
	case businesscsv.EntityOrders:
		rows, err := realm.ListAllOrders(ctx, "", "")
		if err != nil {
			return nil, err
		}
		return businesscsv.EncodeOrders(rows, delimiter, storedLockPrice)
	case businesscsv.EntityTrades:
		rows, err := realm.ListAllTrades(ctx, "", "")
		if err != nil {
			return nil, err
		}
		return businesscsv.EncodeTrades(rows, delimiter)
	default:
		return nil, fmt.Errorf("unknown business CSV entity %q", entity)
	}
}

func storedLockPrice(order domain.Order) (string, error) {
	return engine.LockSettlementPrice(order.Lock, order)
}

func TestClientDataStructParityDrift(t *testing.T) {
	var findings []clientDataDrift
	for _, spec := range backupParitySpecs {
		findings = append(findings, compareStructParity(spec)...)
	}
	for _, spec := range businessCSVColumnSpecs {
		findings = append(findings, compareCSVColumnParity(spec)...)
	}
	reportClientDataDrift(t, findings)
}

func TestClientDataSchemaCoverageDrift(t *testing.T) {
	tables, err := parseClientDataSchema()
	if err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	findings := clientDataTableCompletenessFindings(tables)
	for table, columns := range tables {
		spec, ok := schemaClientTables[table]
		if !ok {
			continue
		}
		for _, column := range columns {
			if isAllowed(driftSchema, table, column, "internal") {
				continue
			}
			if isAllowed(driftSchema, table, column, "business-csv-uncovered") {
				continue
			}
			if spec.backup == nil || spec.backup[column] == "" {
				findings = append(findings, clientDataDrift{
					Surface: driftSchema,
					Entity:  table,
					Field:   column,
					Kind:    "backup-uncovered",
					Detail:  "schema column has no backup representation",
				})
			}
			if spec.businessCSV != nil && spec.businessCSV[column] == "" {
				findings = append(findings, clientDataDrift{
					Surface: driftSchema,
					Entity:  table,
					Field:   column,
					Kind:    "business-csv-uncovered",
					Detail:  "schema column has no business CSV representation",
				})
			}
		}
	}
	reportClientDataDrift(t, findings)
}

func TestClientDataSchemaParserVariants(t *testing.T) {
	tables, err := parseClientDataSchemaSQL(`
CREATE TABLE IF NOT EXISTS account (
    id INTEGER,
    code TEXT NOT NULL,
    PRIMARY KEY (id)
);
CREATE TABLE "quoted_table" (
    "quoted_column" TEXT,
    [display name] TEXT,
    ` + "`tick_column`" + ` TEXT,
    CHECK (quoted_column <> '')
);
CREATE TABLE [bracketed_table] (
    id INTEGER
);
CREATE TABLE ` + "`backtick_table`" + ` (
    id INTEGER
);
`)
	if err != nil {
		t.Fatalf("parse variant schema: %v", err)
	}
	want := map[string][]string{
		"account":         {"id", "code"},
		"quoted_table":    {"quoted_column", "display name", "tick_column"},
		"bracketed_table": {"id"},
		"backtick_table":  {"id"},
	}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("tables mismatch:\nwant %#v\ngot  %#v", want, tables)
	}
}

func TestClientDataSchemaParserRejectsMalformedCreateTable(t *testing.T) {
	_, err := parseClientDataSchemaSQL("CREATE TABLE (\n    id INTEGER\n);\n")
	if err == nil {
		t.Fatalf("expected malformed CREATE TABLE to fail")
	}
}

func TestClientDataSchemaParserMigrations(t *testing.T) {
	const initial = `
CREATE TABLE limit_order_size (
    id INTEGER,
    max_quantity TEXT
);
CREATE TABLE limit_spot_funds_pnl_bound (
    id INTEGER,
    threshold TEXT
);
CREATE TABLE audit (id INTEGER PRIMARY KEY);
`
	const upgrade = `
ALTER TABLE limit_order_size ADD COLUMN mode TEXT NOT NULL DEFAULT 'reject'
    CHECK (mode IN ('reject', 'review_without_hold', 'review_with_hold'));
ALTER TABLE audit ADD account_identity BIGINT NOT NULL DEFAULT 0;
ALTER TABLE limit_spot_funds_pnl_bound
    RENAME TO limit_spot_funds_pnl_bound_v1;
CREATE TABLE limit_spot_funds_pnl_bound (
    id INTEGER,
    axis TEXT NOT NULL,
    lower_bound TEXT,
    upper_bound TEXT
);
INSERT INTO limit_spot_funds_pnl_bound (id, axis, lower_bound)
    SELECT id, 'realized', threshold FROM limit_spot_funds_pnl_bound_v1;
DROP TABLE IF EXISTS limit_spot_funds_pnl_bound_v1;
`
	tables := map[string][]string{}
	for _, migration := range []string{initial, upgrade} {
		if err := applyClientDataSchemaSQL(tables, migration); err != nil {
			t.Fatalf("parse schema migration: %v", err)
		}
	}
	want := map[string][]string{
		"audit":                      {"id", "account_identity"},
		"limit_order_size":           {"id", "max_quantity", "mode"},
		"limit_spot_funds_pnl_bound": {"id", "axis", "lower_bound", "upper_bound"},
	}
	if !reflect.DeepEqual(tables, want) {
		t.Fatalf("migrated tables mismatch:\nwant %#v\ngot  %#v", want, tables)
	}
}

func TestClientDataSchemaParserRejectsUnsupportedAlter(t *testing.T) {
	const initial = "CREATE TABLE limit_order_size (\n    max_quantity TEXT\n);\n"
	const alter = "ALTER TABLE limit_order_size DROP COLUMN max_quantity"
	_, err := parseClientDataSchemaSQL(initial + "/* unsupported schema change */ " + alter + ";\n")
	if err == nil || !strings.Contains(err.Error(), alter) {
		t.Fatalf("expected error naming unsupported statement %q, got %v", alter, err)
	}
}

func TestClientDataSchemaParserRejectsMissingTables(t *testing.T) {
	for _, statement := range []string{
		"ALTER TABLE audit ADD COLUMN account_identity BIGINT",
		"ALTER TABLE audit RENAME TO audit_v1",
		"DROP TABLE IF EXISTS audit",
	} {
		t.Run(statement, func(t *testing.T) {
			_, err := parseClientDataSchemaSQL(statement + ";")
			if err == nil || !strings.Contains(err.Error(), statement) {
				t.Fatalf("expected error naming statement for a missing table, got %v", err)
			}
		})
	}
}

func TestClientDataSchemaParserRejectsUnplacedCreate(t *testing.T) {
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS audit (id INTEGER)",
		"CREATE VIRTUAL TABLE audit_search USING fts5(detail)",
	} {
		t.Run(statement, func(t *testing.T) {
			_, err := parseClientDataSchemaSQL("CREATE TABLE audit (id INTEGER);\n" + statement + ";")
			if err == nil || !strings.Contains(err.Error(), statement) {
				t.Fatalf("expected error naming statement %q, got %v", statement, err)
			}
		})
	}
}

func TestClientDataTableCompletenessFindings(t *testing.T) {
	tables := map[string][]string{
		"asset":              {"id", "code"},
		"realm":              {"id", "code"},
		"unregistered_table": {"id", "client_value"},
	}

	findings := clientDataTableCompletenessFindings(tables)
	if len(findings) != 1 {
		t.Fatalf("expected one finding, got %#v", findings)
	}
	finding := findings[0]
	if finding.Entity != "unregistered_table" ||
		finding.Kind != "table-uncovered" {
		t.Fatalf("unexpected finding: %#v", finding)
	}
}

func newClientDataDriftRealm(
	t *testing.T, ctx context.Context,
) (store.Store, store.RealmStore) {
	t.Helper()
	st, err := sqlite.New(t.TempDir()+"/client-data-drift.db", domain.DefaultRealm)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.BindExecutionPolicyProviders(func(provider string) (bool, error) {
		switch provider {
		case "drift-test":
			return true, nil
		case domain.TradingProviderAlpaca, domain.TradingProviderBinance, domain.TradingProviderIB, domain.TradingProviderEtoro:
			return false, nil
		default:
			return false, fmt.Errorf("drift provider %q: %w", provider, domain.ErrTradingProviderUnavailable)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	realm, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm: %v", err)
	}
	validator, ok := realm.(interface {
		BindAlertValidator(func(alerts.Event) error) error
	})
	if !ok {
		t.Fatal("SQLite realm must accept the host alert validator")
	}
	if err := validator.BindAlertValidator(func(event alerts.Event) error {
		if event.Type != "archive-sentinel" || string(event.Payload) != `{"reference":"sentinel"}` {
			return fmt.Errorf("unrecognized archive sentinel: %w", domain.ErrInvalid)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return st, realm
}

func seedClientDataDriftRealm(
	t *testing.T, ctx context.Context, rs store.RealmStore,
) {
	t.Helper()
	alertScope := backup.Scope{Sections: []backup.Section{backup.SectionActivityHistory}}
	alertArchive := backup.NewArchive(time.Now(), "sentinel", backup.RealmLabel{Code: string(domain.DefaultRealm)}, alertScope, backup.Data{Alerts: []backup.ActionableAlert{{ID: "alert-sentinel", Type: "archive-sentinel", At: time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC), Source: domain.SourceSystem, Payload: json.RawMessage(`{"reference":"sentinel"}`), ReadStates: map[string]bool{"operator": true}, Deliveries: map[string]bool{"sentinel": true}}}}, backup.CredentialFormPlaintext)
	_, alertErr := rs.RestoreBackup(ctx, alertArchive, backup.RestoreOptions{Scope: alertScope, Mode: backup.RestoreModeInsertMissing})
	must(t, "restore alert sentinel", alertErr)
	must(t, "CreateAssetClass equity", rs.CreateAssetClass(ctx, domain.AssetClass{
		Code:  "equity",
		Title: "Equity Sentinel",
		Notes: "asset class notes sentinel",
	}))
	if _, err := rs.CreateAsset(ctx, domain.Asset{
		Code:       "USD",
		Title:      "US Dollar Sentinel",
		AssetClass: "equity",
	}); err != nil {
		t.Fatalf("CreateAsset USD: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{
		Code:       "AAPL",
		Title:      "Apple Sentinel",
		AssetClass: "equity",
	}); err != nil {
		t.Fatalf("CreateAsset AAPL: %v", err)
	}
	mustAllowExists(t, "CreatePrincipal", rs.CreatePrincipal(ctx, domain.Principal{
		Code:  "operator",
		Title: "Operator Sentinel",
	}))
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{
		Code:        "grp-1",
		Title:       "Desk Sentinel",
		Currency:    "USD",
		Notes:       "group notes sentinel",
		BlockReason: "group block sentinel",
		Blocked:     true,
	}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	must(t, "SetGroupCurrency default", rs.SetGroupCurrency(ctx, "", store.CurrencyChange{Currency: "USD"}))
	// Pnl and PnlHaltReason are mutually exclusive by design: a halted
	// accumulator has no numeric value, so the store writes pnl = NULL whenever
	// a halt reason is set. One account cannot carry both sentinels, so the
	// pair is split across two accounts and each surface covers the union.
	sentinelAccount := domain.Account{
		Code:         "acc-1",
		Title:        "Account Sentinel",
		Currency:     "USD",
		Pnl:          "12.34",
		GroupCode:    "grp-1",
		Notes:        "account notes sentinel",
		BlockReason:  "account block sentinel",
		BlockPolicy:  domain.PolicySpotFundsPnlBoundsKillSwitch,
		BlockCode:    domain.RejectCodePnlKillSwitchTriggered,
		BlockDetails: "account block details sentinel",
		Blocked:      true,
	}
	if _, err := rs.CreateAccount(ctx, sentinelAccount); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	sentinelAccount.Code = "acc-archived"
	if _, err := rs.CreateAccount(ctx, sentinelAccount); err != nil {
		t.Fatalf("CreateAccount archived: %v", err)
	}
	must(t, "archive sentinel", rs.SetAccountArchived(ctx, sentinelAccount.Code, true, nil))
	if _, err := rs.CreateAccount(ctx, domain.Account{
		Code:          "acc-halted",
		Title:         "Halted Account Sentinel",
		Currency:      "USD",
		PnlHaltReason: domain.PnlHaltReasonMissingFx,
		GroupCode:     "grp-1",
		Notes:         "halted account notes sentinel",
		BlockReason:   "halted account block sentinel",
		BlockPolicy:   domain.PolicySpotFundsPnlBoundsKillSwitch,
		BlockCode:     domain.RejectCodePnlKillSwitchTriggered,
		BlockDetails:  "halted account block details sentinel",
		Blocked:       true,
	}); err != nil {
		t.Fatalf("CreateAccount halted: %v", err)
	}
	must(t, "UpsertBalance", rs.UpsertBalance(ctx, domain.Balance{
		Account:           "acc-1",
		Asset:             "USD",
		Available:         "123.45",
		Held:              "6.78",
		Incoming:          "9.01",
		RealizedPnl:       "2.34",
		AverageEntryPrice: "101.23",
		UpdatedAt:         time.Date(2026, 7, 8, 10, 11, 12, 0, time.UTC),
	}))
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "EUR", Title: "Euro Sentinel", AssetClass: "equity"}); err != nil {
		t.Fatal(err)
	}
	must(t, "UpsertBalance short", rs.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "AAPL", Available: "-9", Held: "1", Incoming: "2",
		RealizedPnl: "3", AverageEntryPrice: "107", UpdatedAt: time.Date(2026, 7, 8, 10, 12, 10, 0, time.UTC),
		ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "200", CostBasis: "-17.00"}, {Currency: "USD", Amount: "656", CostBasis: "0"}},
	}))
	must(t, "UpsertBalance halted", rs.UpsertBalance(ctx, domain.Balance{
		Account:               "acc-halted",
		Asset:                 "AAPL",
		Available:             "223.45",
		Held:                  "16.78",
		Incoming:              "19.01",
		RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		AverageEntryPrice:     "201.23",
		UpdatedAt:             time.Date(2026, 7, 8, 10, 12, 12, 0, time.UTC),
	}))
	must(t, "PutRateLimit", rs.PutRateLimit(ctx, domain.LimitRate{Mode: domain.RuleModeReject,
		Scope:     domain.ScopeAccountAsset,
		Account:   "acc-1",
		Asset:     "AAPL",
		MaxOrders: 17,
		Window:    3 * time.Minute,
	}))
	must(t, "PutOrderSizeLimit", rs.PutOrderSizeLimit(ctx, domain.LimitOrderSize{
		Mode:        domain.RuleModeReject,
		Scope:       domain.ScopeAccountUnderlyingAsset,
		Account:     "acc-1",
		Asset:       "AAPL",
		MaxQuantity: "18.5",
	}))
	must(t, "PutOrderSizeLimit notional", rs.PutOrderSizeLimit(ctx, domain.LimitOrderSize{
		Mode:        domain.RuleModeReject,
		Scope:       domain.ScopeAccountSettlementAsset,
		Account:     "acc-1",
		Asset:       "AAPL",
		MaxNotional: "2500.75",
	}))
	must(t, "PutPositionLimit", rs.PutPositionLimit(ctx, domain.LimitPosition{Mode: domain.RuleModeReject,
		Scope: domain.ScopeAccountAsset, Account: "acc-1", Asset: "AAPL", MaxPosition: "10.00000001", MaxShort: "4.5",
	}))
	must(t, "PutSpotFundsPnlBoundsLimit", rs.PutSpotFundsPnlBoundsLimit(
		ctx,
		domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeAccount,
			Account:    "acc-1",
			Currency:   "USD",
			LowerBound: "-50.25",
			UpperBound: "100.75",
		},
	))
	must(t, "PutSpotFundsPnlBoundsLimit unrealized group", rs.PutSpotFundsPnlBoundsLimit(
		ctx,
		domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:         domain.SpotFundsPnlAxisUnrealized,
			Scope:        domain.ScopeAccountGroup,
			AccountGroup: "grp-1",
			Currency:     "USD",
			LowerBound:   "-25.00",
			UpperBound:   "75.00",
		},
	))
	must(t, "PutSpotFundsPnlBoundsLimit total", rs.PutSpotFundsPnlBoundsLimit(
		ctx,
		domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisTotal,
			Scope:      domain.ScopeAccount,
			Account:    "acc-1",
			Currency:   "USD",
			LowerBound: "-80.50",
			UpperBound: "120.25",
		},
	))
	order, err := rs.CreateOrder(ctx, domain.Order{
		ExternalID:       "order-sentinel-1",
		Account:          "acc-1",
		BaseAsset:        "AAPL",
		QuoteAsset:       "USD",
		Principal:        "operator",
		Source:           domain.SourcePanel,
		Side:             domain.OrderSideBuy,
		AmountKind:       domain.OrderAmountKindQuantity,
		AmountValue:      "11.25",
		Leaves:           "4.25",
		ReservedQuantity: "0",
		Price:            "151.25",
		Status:           domain.OrderStatusFilled,
		DropCopy:         true,
		Lock:             clientDataDriftLock(t, "151.00"),
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	event, err := rs.AppendOrderEvent(ctx, domain.OrderEvent{
		Order:     order.ExternalID,
		Principal: "operator",
		Source:    domain.SourcePanel,
		Type:      domain.OrderEventFill,
		Payload: domain.OrderEventPayload{
			FillQuantity:   "7.00",
			FillPrice:      "151.25",
			FillLockPrice:  "151.00",
			LeavesQuantity: "4.25",
			OrderStatus:    string(domain.OrderStatusFilled),
			Commission:     &domain.Commission{Amount: "-0.30", Currency: "USDT"},
			Rejects: []domain.OrderReject{{
				Code:    "sentinel_reject",
				Scope:   "account",
				Policy:  "sentinel_policy",
				Reason:  "sentinel reject",
				Details: "sentinel reject details",
			}},
			ExecutionReport: domain.ExecutionReportRequestFromInput(
				domain.ExecutionReportInput{
					ExternalID:     "sentinel-report-id",
					BaseAsset:      "SENTINEL_BASE",
					QuoteAsset:     "SENTINEL_QUOTE",
					FillQuantity:   "7.00",
					FillPrice:      "151.25",
					LeavesQuantity: "4.25",
					LockPrice:      "151.00",
					Lock:           []byte{0x04, 0x05, 0x06},
					Commission:     &domain.Commission{Amount: "-0.30", Currency: "USDT"},
					Order:          order.ExternalID,
					Account:        "sentinel-account",
					Side:           domain.OrderSideBuy,
					OrderStatus:    domain.OrderStatusFilled,
					Force:          true,
				},
			),
		},
	})
	if err != nil {
		t.Fatalf("AppendOrderEvent: %v", err)
	}
	rejectEvent, err := rs.AppendOrderEvent(ctx, domain.OrderEvent{
		Order:     order.ExternalID,
		Principal: "operator",
		Source:    domain.SourcePanel,
		Type:      domain.OrderEventPreTradeRejected,
		Payload: domain.OrderEventPayload{
			RejectCode:    "limit_exceeded",
			RejectScope:   "account",
			RejectPolicy:  "order_size",
			RejectReason:  "order too large",
			RejectDetails: "sentinel reject details",
			Rejects: []domain.OrderReject{{
				Code:    "limit_exceeded",
				Scope:   "account",
				Policy:  "order_size",
				Reason:  "order too large",
				Details: "sentinel reject details",
			}},
		},
	})
	if err != nil {
		t.Fatalf("AppendOrderEvent(reject): %v", err)
	}
	signingKeySeed := []byte("00000000000000000000000000000002")
	ed25519Key := ed25519.NewKeyFromSeed(signingKeySeed)
	signingKeyPublic := ed25519Key.Public().(ed25519.PublicKey)
	// The realm stays unsealed so archived credentials compare byte-exact.
	// Export must strip the active seed from the archive.
	must(t, "RotateSigningKey", rs.RotateSigningKey(ctx, domain.SigningKey{
		PrivateKey: signingKeySeed,
		CreatedAt:  time.Date(2026, 7, 8, 10, 0, 0, 0, time.UTC),
		KeyID:      "key-sentinel-1",
		Alg:        "ed25519",
		PublicKey:  signingKeyPublic,
		Active:     true,
	}))
	must(t, "PutEventAttestation", rs.PutEventAttestation(
		ctx, event.ExternalID, domain.EventAttestation{
			SignedEnvelope: "token-sentinel",
			KeyID:          "key-sentinel-1",
			Alg:            "ed25519",
			RequestType:    domain.AttestationRequestSubmit,
			Mode:           "immediate",
			IssuedAt:       "2026-07-08T10:01:00Z",
		},
	))
	must(t, "PutEventAttestation reject", rs.PutEventAttestation(
		ctx, rejectEvent.ExternalID, domain.EventAttestation{
			SignedEnvelope: "token-reject-sentinel",
			KeyID:          "key-sentinel-1",
			Alg:            "ed25519",
			RequestType:    domain.AttestationRequestSubmit,
			Mode:           "immediate",
			IssuedAt:       "2026-07-08T10:01:30Z",
		},
	))
	if _, err := rs.CreateTrade(ctx, domain.Trade{
		VenueTradeID: "venue-trade-sentinel-1",
		Order:        order.ExternalID,
		Account:      "acc-1",
		BaseAsset:    "AAPL",
		QuoteAsset:   "USD",
		Principal:    "operator",
		Source:       domain.SourcePanel,
		Side:         domain.OrderSideBuy,
		Quantity:     "7.00",
		Price:        "151.25",
		LockPrice:    "151.00",
		Commission:   &domain.Commission{Amount: "-0.42", Currency: "USD"},
	}); err != nil {
		t.Fatalf("CreateTrade: %v", err)
	}
	if _, err := rs.AppendAdjustment(ctx, domain.AccountAdjustmentRecord{
		ExternalID: "adjustment-sentinel-1",
		Account:    "acc-1",
		Asset:      "USD",
		Principal:  "operator",
		Source:     domain.SourcePanel,
		Request: domain.AdjustmentRequest{
			Type:                  domain.AdjustmentTypeDeposit,
			Asset:                 "USD",
			AverageEntryPrice:     "101.23",
			ShortProceeds:         &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: *adjustmentAmount(domain.AdjustmentModeDelta, "-3.00"), CostBasis: "-23.50"},
			Balance:               adjustmentAmount(domain.AdjustmentModeDelta, "5.50"),
			BalanceBounds:         adjustmentBounds("1", "200"),
			Held:                  adjustmentAmount(domain.AdjustmentModeDelta, "1.25"),
			HeldBounds:            adjustmentBounds("1", "20"),
			Incoming:              adjustmentAmount(domain.AdjustmentModeDelta, "2.25"),
			IncomingBounds:        adjustmentBounds("1", "30"),
			RealizedPnl:           "2.84",
			RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		},
		Accepted: &domain.AdjustmentOutcomeAccepted{
			BalanceDelta:          "5.50",
			ShortProceeds:         []domain.ShortProceedsOutcome{{Currency: "EUR", Delta: "-3", Absolute: "8", CostBasis: "-23.50"}},
			BalanceResult:         "128.95",
			HeldDelta:             "1.25",
			HeldResult:            "8.03",
			IncomingDelta:         "2.25",
			IncomingResult:        "11.26",
			RealizedPnlDelta:      "0.50",
			RealizedPnlResult:     "2.84",
			RealizedPnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency,
			AverageEntryPrice:     "99.5",
		},
	}); err != nil {
		t.Fatalf("AppendAdjustment: %v", err)
	}
	if _, err := rs.AppendAdjustment(ctx, domain.AccountAdjustmentRecord{
		ExternalID: "adjustment-reject-sentinel-1",
		Account:    "acc-1",
		Asset:      "USD",
		Principal:  "operator",
		Source:     domain.SourceAPI,
		Request: domain.AdjustmentRequest{
			Type:                  domain.AdjustmentTypeWithdrawal,
			Asset:                 "USD",
			AverageEntryPrice:     "102.34",
			ShortProceeds:         &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: *adjustmentAmount(domain.AdjustmentModeAbsolute, "-5"), CostBasis: "-31.00"},
			Balance:               adjustmentAmount(domain.AdjustmentModeDelta, "6.50"),
			BalanceBounds:         adjustmentBounds("1", "200"),
			Held:                  adjustmentAmount(domain.AdjustmentModeDelta, "2.25"),
			HeldBounds:            adjustmentBounds("1", "20"),
			Incoming:              adjustmentAmount(domain.AdjustmentModeDelta, "3.25"),
			IncomingBounds:        adjustmentBounds("1", "30"),
			RealizedPnl:           "3.84",
			RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis,
		},
		Rejected: &domain.AdjustmentOutcomeRejected{
			Code:                  "limit_exceeded",
			Scope:                 "account",
			Policy:                "manual_adjustment",
			Reason:                "sentinel rejected adjustment",
			Details:               "rejected adjustment details sentinel",
			FailedAdjustmentIndex: 1,
		},
	}); err != nil {
		t.Fatalf("AppendAdjustment(rejected): %v", err)
	}
	must(t, "AppendAudit", rs.AppendAudit(ctx, store.AuditEntry{
		OrderID:      order.ExternalID.String(),
		Verdict:      "reject",
		RejectCode:   "order_qty_exceeds_limit",
		Actor:        "operator",
		ActorTitle:   "Operator Sentinel",
		Action:       domain.AuditActionSubmitOrder,
		Account:      "acc-1",
		AccountTitle: "Account Sentinel",
		Asset:        "USD",
		Group:        "grp-1",
		Detail: domain.NewAuditDetail(domain.AuditDetailSubmitOrderRejected, domain.AuditDetailParams{
			"order":   order.ExternalID.String(),
			"account": "acc-1",
			"base":    "AAPL",
			"quote":   "USD",
			"side":    string(domain.OrderSideBuy),
		}, domain.AuditDetailField{Name: "account_group", Value: "grp-1"}),
		Source: domain.SourcePanel,
	}))
	inst, err := rs.CreateMarketDataInstance(ctx, domain.MarketDataInstance{
		ExternalID:  "md-instance-sentinel-1",
		Provider:    domain.MarketDataProviderBYO,
		Label:       "Manual Sentinel",
		Credentials: `{"token":"sentinel"}`,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateMarketDataInstance: %v", err)
	}
	must(t, "UpsertMarketDataInstrument", rs.UpsertMarketDataInstrument(
		ctx, domain.MarketDataInstrument{
			Instance:       inst.ExternalID,
			ExternalSymbol: "AAPL/USD",
			BaseAsset:      "AAPL",
			QuoteAsset:     "USD",
			ManualPrice:    "151.50",
			Enabled:        true,
		},
	))
	connection, err := rs.CreateTradingConnection(ctx, domain.TradingConnection{
		Provider:      domain.TradingProviderAlpaca,
		Label:         "Alpaca Sentinel",
		Mode:          domain.TradingModePaper,
		VenueIdentity: "venue-account-sentinel",
		Credentials:   `{"key":"trading-sentinel"}`,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("CreateTradingConnection: %v", err)
	}
	must(t, "SetTradingConnectionFeeAccount", rs.SetTradingConnectionFeeAccount(
		ctx, connection.ExternalID, "acc-1",
	))
	must(t, "UpsertTradingInstrument", rs.UpsertTradingInstrument(
		ctx, domain.TradingInstrument{
			Connection:     connection.ExternalID,
			ExternalSymbol: "AAPL",
			BaseAsset:      "AAPL",
			QuoteAsset:     "USD",
			Enabled:        true,
		},
	))
	must(t, "PutTradingAccess", rs.PutTradingAccess(ctx, domain.TradingAccess{
		Account:      "acc-1",
		Connection:   connection.ExternalID,
		VenueAccount: "venue-account-sentinel",
	}))
	must(t, "PutTradingAccess group", rs.PutTradingAccess(ctx, domain.TradingAccess{
		AccountGroup: "grp-1",
		Connection:   connection.ExternalID,
		VenueAccount: "venue-group-sentinel",
	}))
	if _, err := rs.CreateVenueOrder(ctx, domain.VenueOrder{
		Order:         order.ExternalID,
		Connection:    connection.ExternalID,
		VenueAccount:  "venue-account-sentinel",
		Route:         `{"strategy":"sentinel"}`,
		ClientOrderID: "client-order-sentinel",
	}, nil); err != nil {
		t.Fatalf("CreateVenueOrder: %v", err)
	}
	must(t, "MarkVenueOrderSendAttempted", rs.MarkVenueOrderSendAttempted(
		ctx, order.ExternalID,
	))
	must(t, "SetVenueOrderID", rs.SetVenueOrderID(
		ctx, order.ExternalID, "venue-order-sentinel",
	))
	reviewOrder, err := rs.CreateOrder(ctx, domain.Order{
		ExternalID:       "order-review-sentinel-1",
		Account:          "acc-1",
		BaseAsset:        "AAPL",
		QuoteAsset:       "USD",
		Principal:        "operator",
		Source:           domain.SourcePanel,
		Side:             domain.OrderSideBuy,
		AmountKind:       domain.OrderAmountKindQuantity,
		AmountValue:      "3.25",
		Leaves:           "3.25",
		ReservedQuantity: "0",
		Price:            "151.25",
		Status:           domain.OrderStatusSubmitted,
	})
	if err != nil {
		t.Fatalf("CreateOrder review: %v", err)
	}
	_, err = rs.RecordOrderSettlement(ctx, domain.OrderSettlement{
		Order:       reviewOrder.ExternalID,
		Account:     reviewOrder.Account,
		OrderStatus: domain.OrderStatusAwaitingReview,
		AllowedFrom: []domain.OrderStatus{domain.OrderStatusSubmitted},
		Review: &domain.OrderReview{
			Mode: "immediate",
			Held: true,
			Destination: &domain.TradingDestination{
				Connection:   connection.ExternalID,
				VenueAccount: "venue-account-sentinel",
				Route:        `{"strategy":"review-sentinel"}`,
			},
		},
	})
	must(t, "RecordOrderSettlement review", err)
	must(t, "SetSetting", rs.SetSetting(ctx, "no_esign", "0"))
	must(t, "SetMcpAccess", rs.SetMcpAccess(ctx, "submit_order", true))
	testConnection, err := rs.CreateTradingConnection(ctx, domain.TradingConnection{
		Provider: "drift-test", Label: "Test Sentinel", VenueIdentity: "test-sentinel",
		Mode: domain.TradingModePaper, Credentials: "{}", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	mask, err := domain.ParseInstrumentMask("*", "USD")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = rs.ReplaceTestExecutionPolicy(ctx, testConnection.ExternalID, domain.TestExecutionPolicy{Rules: []domain.TestExecutionRule{
		{Mask: mask, Mode: "execute", PriceVariant: "normal"},
	}})
	must(t, "ReplaceTestExecutionPolicy", err)
}

func buildBusinessCSVColumnSpecs() []csvColumnSpec {
	out := make([]csvColumnSpec, 0, len(businessCSVEntityContracts))
	for _, contract := range businessCSVEntityContracts {
		surface := schemaClientTables[contract.table]
		if surface.businessCSV == nil {
			continue
		}
		spec := csvColumnSpec{
			entity:  contract.entity,
			source:  contract.source,
			fields:  make(map[string]string),
			omitted: make(map[string]string),
		}
		for column, field := range surface.backup {
			if field == "" {
				continue
			}
			csvColumn, ok := surface.businessCSV[column]
			if ok && csvColumn != "" {
				spec.fields[field] = csvColumn
				continue
			}
			spec.omitted[field] = "not carried by the business CSV contract"
		}
		if contract.entity == string(businesscsv.EntityPositions) {
			spec.fields["ShortProceeds"] = "short_proceeds"
		}
		out = append(out, spec)
	}
	return out
}

func buildBusinessCSVSentinelSpecs() map[string][]csvSentinelSpec {
	out := make(map[string][]csvSentinelSpec, len(businessCSVEntityContracts))
	for _, contract := range businessCSVEntityContracts {
		surface := schemaClientTables[contract.table]
		if surface.businessCSV == nil {
			continue
		}
		columns := make([]string, 0, len(surface.businessCSV))
		for _, column := range surface.businessCSV {
			if column != "" {
				columns = append(columns, column)
			}
		}
		if contract.entity == string(businesscsv.EntityPositions) {
			columns = append(columns, "short_proceeds")
		}
		sort.Strings(columns)
		rows := append(
			[]csvSentinelRow{{
				keyValues:   contract.keyValues,
				omitColumns: contract.omitColumns,
			}},
			contract.extraRows...,
		)
		specs := make([]csvSentinelSpec, 0, len(rows))
		for _, row := range rows {
			specs = append(specs, csvSentinelSpec{
				keyColumns:      contract.keyColumns,
				keyValues:       row.keyValues,
				requiredColumns: withoutColumns(columns, row.omitColumns),
			})
		}
		out[contract.entity] = specs
	}
	return out
}

func withoutColumns(columns, omit []string) []string {
	if len(omit) == 0 {
		return columns
	}
	out := make([]string, 0, len(columns))
	for _, column := range columns {
		if !slices.Contains(omit, column) {
			out = append(out, column)
		}
	}
	return out
}

func compareStructParity(spec paritySpec) []clientDataDrift {
	targetFields := exportedFieldMap(spec.target)
	var findings []clientDataDrift
	for _, field := range exportedFields(spec.source) {
		if isAllowed(spec.surface, spec.entity, field.Name, "uncovered") {
			continue
		}
		targetName := field.Name
		var target reflect.StructField
		var ok bool
		if len(spec.fields) > 0 {
			targetName = spec.fields[field.Name]
			if targetName != "" {
				target, ok = fieldByPath(spec.target, targetName)
			}
		} else {
			target, ok = targetFields[field.Name]
		}
		if !ok {
			findings = append(findings, clientDataDrift{
				Surface: spec.surface,
				Entity:  spec.entity,
				Field:   field.Name,
				Kind:    "uncovered",
				Detail:  "domain/store field has no portable struct field",
			})
			continue
		}
		if !typesCompatible(field.Type, target.Type) {
			findings = append(findings, clientDataDrift{
				Surface: spec.surface,
				Entity:  spec.entity,
				Field:   field.Name,
				Kind:    "type-mismatch",
				Detail: fmt.Sprintf(
					"%s -> %s (%s)",
					field.Type,
					target.Type,
					targetName,
				),
			})
		}
	}
	return findings
}

func compareCSVColumnParity(spec csvColumnSpec) []clientDataDrift {
	var findings []clientDataDrift
	for _, field := range exportedFields(spec.source) {
		if isAllowed(driftBusinessCSV, spec.entity, field.Name, "uncovered") {
			continue
		}
		if spec.fields[field.Name] == "" {
			if spec.omitted[field.Name] != "" {
				continue
			}
			findings = append(findings, clientDataDrift{
				Surface: driftBusinessCSV,
				Entity:  spec.entity,
				Field:   field.Name,
				Kind:    "uncovered",
				Detail:  "domain/store field has no business CSV column",
			})
		}
	}
	return findings
}

func nonZeroBackupFindings(data backup.Data) []clientDataDrift {
	checks := []struct {
		entity string
		value  any
	}{
		{"asset-classes", data.AssetClasses},
		{"alerts", data.Alerts},
		{"assets", data.Assets},
		{"principals", data.Principals},
		{"account-groups", data.Groups},
		{"accounts", data.Accounts},
		{"positions", data.Balances},
		{"rate-limits", data.RateLimits},
		{"order-size-limits", data.OrderSizeLimits},
		{"position-limits", data.PositionLimits},
		// The archive files P&L bounds in one list per axis; the accessor
		// stamps each with the axis of its list.
		{"spot-funds-pnl-bounds-limits", data.SpotFundsPnlBounds()},
		{"adjustments", data.Adjustments},
		{"orders", data.Orders},
		{"order-events", data.OrderEvents},
		{"trades", data.Trades},
		{"audit", data.Audit},
		{"market-data-instances", data.MarketDataInstances},
		{"market-data-instruments", data.MarketDataInstruments},
		{"trading-connections", data.TradingConnections},
		{"trading-instruments", data.TradingInstruments},
		{"trading-access", data.TradingAccess},
		{"test-execution-policies", data.TestExecutionPolicies},
		{"venue-orders", data.VenueOrders},
		{"order-reviews", data.OrderReviews},
		{"signing-keys", data.SigningKeys},
		{"settings", data.Settings},
		{"mcp-access", data.McpAccess},
	}
	var findings []clientDataDrift
	for _, check := range checks {
		findings = append(findings, nonZeroFindings(
			driftBackup, check.entity, check.entity, reflect.ValueOf(check.value),
		)...)
	}
	return findings
}

func nonZeroFindings(
	surface, entity, path string, value reflect.Value,
) []clientDataDrift {
	walk := sentinelNonZeroWalk{
		surface: surface,
		entity:  entity,
		nonZero: map[string]bool{},
	}
	walk.visit(path, value)

	var findings []clientDataDrift
	for _, finding := range walk.zeros {
		normalized := normalizeSentinelPath(finding.Field)
		if isAllowed(surface, entity, normalized, "excluded-sentinel") {
			continue
		}
		if isAllowed(surface, entity, normalized, "optional-sentinel") &&
			walk.nonZero[normalized] {
			continue
		}
		findings = append(findings, finding)
	}
	return findings
}

type sentinelNonZeroWalk struct {
	surface string
	entity  string
	nonZero map[string]bool
	zeros   []clientDataDrift
}

func (w *sentinelNonZeroWalk) visit(path string, value reflect.Value) {
	if !value.IsValid() {
		w.recordZero(path, "invalid reflected value")
		return
	}
	for value.Kind() == reflect.Interface {
		if value.IsNil() {
			w.recordZero(path, "sentinel value is nil")
			return
		}
		value = value.Elem()
	}

	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			w.recordZero(path, "sentinel pointer is nil")
			return
		}
		w.recordNonZero(path)
		w.visit(path, value.Elem())
	case reflect.Struct:
		if value.Type() == reflect.TypeOf(time.Time{}) {
			w.recordLeaf(path, value)
			return
		}
		if value.IsZero() {
			w.recordZero(path, "sentinel struct is zero/default")
		} else {
			w.recordNonZero(path)
		}
		valueType := value.Type()
		for i := 0; i < value.NumField(); i++ {
			field := valueType.Field(i)
			if field.IsExported() {
				w.visit(joinField(path, field.Name), value.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		if value.Len() == 0 {
			w.recordZero(path, "sentinel collection is empty")
			return
		}
		w.recordNonZero(path)
		for i := 0; i < value.Len(); i++ {
			w.visit(fmt.Sprintf("%s[%d]", path, i), value.Index(i))
		}
	case reflect.Map:
		if value.Len() == 0 {
			w.recordZero(path, "sentinel map is empty")
			return
		}
		w.recordNonZero(path)
		for _, key := range value.MapKeys() {
			keyPath := joinField(path, fmt.Sprintf("%v", key.Interface()))
			w.recordLeaf(joinField(path, "<key>"), key)
			w.visit(keyPath, value.MapIndex(key))
		}
	default:
		w.recordLeaf(path, value)
	}
}

func (w *sentinelNonZeroWalk) recordLeaf(path string, value reflect.Value) {
	if value.IsZero() {
		w.recordZero(path, "sentinel field is zero/default")
		return
	}
	w.recordNonZero(path)
}

func (w *sentinelNonZeroWalk) recordZero(path, detail string) {
	w.zeros = append(w.zeros, clientDataDrift{
		Surface: w.surface,
		Entity:  w.entity,
		Field:   path,
		Kind:    "uncovered",
		Detail:  detail,
	})
}

func (w *sentinelNonZeroWalk) recordNonZero(path string) {
	w.nonZero[normalizeSentinelPath(path)] = true
}

func csvNonZeroFindings(entity string, body []byte) []clientDataDrift {
	header, rows, err := readBusinessCSVRows(body)
	if err != nil {
		return []clientDataDrift{{
			Surface: driftBusinessCSV,
			Entity:  entity,
			Field:   "body",
			Kind:    "parse-error",
			Detail:  err.Error(),
		}}
	}
	specs := businessCSVSentinelSpecs[entity]
	if len(specs) == 0 {
		return nil
	}
	if len(rows) == 0 {
		return []clientDataDrift{{
			Surface: driftBusinessCSV,
			Entity:  entity,
			Field:   "rows",
			Kind:    "uncovered",
			Detail:  "CSV sentinel export has no data rows",
		}}
	}
	headerIndex := csvHeaderIndex(header)
	var findings []clientDataDrift
	for _, spec := range specs {
		row, ok := findCSVSentinelRow(rows, headerIndex, spec)
		if !ok {
			findings = append(findings, clientDataDrift{
				Surface: driftBusinessCSV,
				Entity:  entity,
				Field:   strings.Join(spec.keyColumns, "+"),
				Kind:    "uncovered",
				Detail:  "seeded sentinel row is missing from export",
			})
			continue
		}
		for _, column := range spec.requiredColumns {
			colIdx, ok := headerIndex[column]
			if !ok {
				findings = append(findings, clientDataDrift{
					Surface: driftBusinessCSV,
					Entity:  entity,
					Field:   column,
					Kind:    "uncovered",
					Detail:  "expected CSV column is missing",
				})
				continue
			}
			if colIdx >= len(row) || row[colIdx] == "" {
				findings = append(findings, clientDataDrift{
					Surface: driftBusinessCSV,
					Entity:  entity,
					Field:   column,
					Kind:    "uncovered",
					Detail:  "seeded sentinel row exported a zero/default value",
				})
			}
		}
	}
	return findings
}

func readBusinessCSVRows(body []byte) ([]string, [][]string, error) {
	reader := csv.NewReader(bytes.NewReader(body))
	reader.Comma = ';'
	records, err := reader.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	if len(records) == 0 {
		return nil, nil, fmt.Errorf("empty CSV")
	}
	return records[0], records[1:], nil
}

func csvHeaderIndex(header []string) map[string]int {
	out := make(map[string]int, len(header))
	for idx, column := range header {
		out[column] = idx
	}
	return out
}

func findCSVSentinelRow(
	rows [][]string,
	headerIndex map[string]int,
	spec csvSentinelSpec,
) ([]string, bool) {
	for _, row := range rows {
		matches := true
		for i, column := range spec.keyColumns {
			colIdx, ok := headerIndex[column]
			if !ok || colIdx >= len(row) || row[colIdx] != spec.keyValues[i] {
				matches = false
				break
			}
		}
		if matches {
			return row, true
		}
	}
	return nil, false
}

func diffValue(
	surface, entity, path string, want, got any,
) []clientDataDrift {
	if reflect.DeepEqual(want, got) {
		return nil
	}
	return diffReflect(
		surface, entity, path, reflect.ValueOf(want), reflect.ValueOf(got),
	)
}

func diffReflect(
	surface, entity, path string, want, got reflect.Value,
) []clientDataDrift {
	if !want.IsValid() || !got.IsValid() {
		if want.IsValid() == got.IsValid() {
			return nil
		}
		return []clientDataDrift{{
			Surface: surface, Entity: entity, Field: path, Kind: "dropped",
			Detail: fmt.Sprintf("want valid=%v got valid=%v", want.IsValid(), got.IsValid()),
		}}
	}
	if want.Type() != got.Type() {
		return []clientDataDrift{{
			Surface: surface, Entity: entity, Field: path, Kind: "type-mismatch",
			Detail: fmt.Sprintf("%s -> %s", want.Type(), got.Type()),
		}}
	}
	if reflect.DeepEqual(want.Interface(), got.Interface()) {
		return nil
	}
	for want.Kind() == reflect.Pointer || want.Kind() == reflect.Interface {
		if want.IsNil() || got.IsNil() {
			return []clientDataDrift{{
				Surface: surface, Entity: entity, Field: path, Kind: "dropped",
				Detail: fmt.Sprintf("want nil=%v got nil=%v", want.IsNil(), got.IsNil()),
			}}
		}
		want = want.Elem()
		got = got.Elem()
	}
	switch want.Kind() {
	case reflect.Struct:
		var findings []clientDataDrift
		for i := 0; i < want.NumField(); i++ {
			field := want.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			next := joinField(path, field.Name)
			findings = append(findings, diffReflect(
				surface, entity, next, want.Field(i), got.Field(i),
			)...)
		}
		return findings
	case reflect.Slice, reflect.Array:
		if want.Len() != got.Len() {
			return []clientDataDrift{{
				Surface: surface, Entity: entity, Field: path, Kind: "dropped",
				Detail: fmt.Sprintf("want len=%d got len=%d", want.Len(), got.Len()),
			}}
		}
		var findings []clientDataDrift
		for i := 0; i < want.Len(); i++ {
			findings = append(findings, diffReflect(
				surface, entity, fmt.Sprintf("%s[%d]", path, i),
				want.Index(i), got.Index(i),
			)...)
		}
		return findings
	case reflect.Map:
		var findings []clientDataDrift
		for _, key := range want.MapKeys() {
			gotValue := got.MapIndex(key)
			if !gotValue.IsValid() {
				findings = append(findings, clientDataDrift{
					Surface: surface,
					Entity:  entity,
					Field:   joinField(path, fmt.Sprintf("%v", key.Interface())),
					Kind:    "dropped",
					Detail:  "map key missing after round-trip",
				})
				continue
			}
			findings = append(findings, diffReflect(
				surface, entity, joinField(path, fmt.Sprintf("%v", key.Interface())),
				want.MapIndex(key), gotValue,
			)...)
		}
		return findings
	default:
		return []clientDataDrift{{
			Surface: surface, Entity: entity, Field: path, Kind: "dropped",
			Detail: fmt.Sprintf("want=%v got=%v", want.Interface(), got.Interface()),
		}}
	}
}

func parseClientDataSchema() (map[string][]string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return nil, fmt.Errorf("resolve test file path")
	}
	paths, err := filepath.Glob(filepath.Join(
		filepath.Dir(file), "..", "..", "framework", "store", "schema", "migrations", "*.sql",
	))
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)
	tables := map[string][]string{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		sql := strings.ReplaceAll(string(raw), "{{PRINCIPAL}}",
			schema.PrincipalTableSQL("{{PRIMARY_KEY}}", "principal"))
		if err := applyClientDataSchemaSQL(tables, sql); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
	}
	if err := checkExpectedSchemaTables(tables); err != nil {
		return nil, err
	}
	return tables, nil
}

func parseClientDataSchemaSQL(raw string) (map[string][]string, error) {
	tables := map[string][]string{}
	if err := applyClientDataSchemaSQL(tables, raw); err != nil {
		return nil, err
	}
	return tables, nil
}

func applyClientDataSchemaSQL(tables map[string][]string, raw string) error {
	for _, statement := range splitClientDataSQL(raw, ';') {
		if rest, ok := trimSQLKeywords(statement, "CREATE", "TABLE"); ok {
			if table, ok := trimSQLKeywords(rest, "IF", "NOT", "EXISTS"); ok {
				rest = table
			}
			name, definition, ok := readSQLIdentifier(rest)
			if !ok {
				return fmt.Errorf("extract table name from CREATE TABLE: %q", statement)
			}
			if _, exists := tables[name]; exists {
				return fmt.Errorf("table %q already exists: %q", name, statement)
			}
			definitions, hasOpen := strings.CutPrefix(definition, "(")
			end := strings.LastIndexByte(definitions, ')')
			if !hasOpen || end < 0 {
				return fmt.Errorf("extract column list from CREATE TABLE: %q", statement)
			}
			var columns []string
			for _, definition := range splitClientDataSQL(definitions[:end], ',') {
				if column, ok := readSQLColumnName(definition); ok {
					columns = append(columns, column)
				}
			}
			tables[name] = columns
		} else if rest, ok := trimSQLKeywords(statement, "ALTER", "TABLE"); ok {
			name, action, ok := readSQLIdentifier(rest)
			if !ok {
				return fmt.Errorf("extract table name from ALTER TABLE: %q", statement)
			}
			columns, exists := tables[name]
			if !exists {
				return fmt.Errorf("table %q does not exist: %q", name, statement)
			}
			if definition, ok := trimSQLKeywords(action, "ADD"); ok {
				if column, ok := trimSQLKeywords(definition, "COLUMN"); ok {
					definition = column
				}
				if column, ok := readSQLColumnName(definition); ok {
					tables[name] = append(columns, column)
					continue
				}
			} else if target, ok := trimSQLKeywords(action, "RENAME", "TO"); ok {
				if newName, tail, ok := readSQLIdentifier(target); ok && tail == "" {
					delete(tables, name)
					tables[newName] = columns
					continue
				}
			}
			return fmt.Errorf("unsupported ALTER TABLE: %q", statement)
		} else if rest, ok := trimSQLKeywords(statement, "DROP", "TABLE"); ok {
			if table, ok := trimSQLKeywords(rest, "IF", "EXISTS"); ok {
				rest = table
			}
			name, tail, ok := readSQLIdentifier(rest)
			if !ok || tail != "" {
				return fmt.Errorf("unsupported DROP TABLE: %q", statement)
			}
			if _, exists := tables[name]; !exists {
				return fmt.Errorf("table %q does not exist: %q", name, statement)
			}
			delete(tables, name)
		} else if _, ok := trimSQLKeywords(statement, "CREATE", "VIRTUAL", "TABLE"); ok {
			return fmt.Errorf("unsupported CREATE VIRTUAL TABLE: %q", statement)
		}
	}
	return nil
}

// splitClientDataSQL separates statements or top-level column definitions.
func splitClientDataSQL(input string, separator byte) []string {
	var parts []string
	var part strings.Builder
	var quoteEnd byte
	var depth int
	for i := 0; i < len(input); i++ {
		char := input[i]
		if quoteEnd != 0 {
			part.WriteByte(char)
			if char == quoteEnd {
				quoteEnd = 0
			}
			continue
		}
		if strings.HasPrefix(input[i:], "--") {
			end := strings.IndexByte(input[i:], '\n')
			if end < 0 {
				break
			}
			i += end - 1
			continue
		}
		if strings.HasPrefix(input[i:], "/*") {
			end := strings.Index(input[i+2:], "*/")
			if end < 0 {
				break
			}
			part.WriteByte(' ')
			i += end + 3
			continue
		}
		if char == separator && (separator == ';' || depth == 0) {
			parts = append(parts, strings.TrimSpace(part.String()))
			part.Reset()
			continue
		}
		switch char {
		case '\'', '"', '`':
			quoteEnd = char
		case '[':
			quoteEnd = ']'
		case '(':
			depth++
		case ')':
			depth--
		}
		part.WriteByte(char)
	}
	if tail := strings.TrimSpace(part.String()); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func trimSQLKeywords(input string, keywords ...string) (string, bool) {
	for _, keyword := range keywords {
		end := strings.IndexAny(input, " \t\r\n(")
		if end < 0 {
			end = len(input)
		}
		if !strings.EqualFold(input[:end], keyword) {
			return "", false
		}
		input = strings.TrimSpace(input[end:])
	}
	return input, true
}

func readSQLColumnName(definition string) (string, bool) {
	name, _, ok := readSQLIdentifier(definition)
	if !ok {
		return "", false
	}
	if !strings.ContainsAny(definition[:1], "\"`[") {
		switch strings.ToUpper(name) {
		case "CONSTRAINT", "PRIMARY", "UNIQUE", "CHECK", "FOREIGN":
			return "", false
		}
	}
	return name, true
}

func readSQLIdentifier(input string) (string, string, bool) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", "", false
	}
	switch input[0] {
	case '"', '`':
		end := strings.IndexByte(input[1:], input[0])
		if end < 0 {
			return "", "", false
		}
		end++
		name := input[1:end]
		return name, strings.TrimSpace(input[end+1:]), name != ""
	case '[':
		end := strings.IndexByte(input[1:], ']')
		if end < 0 {
			return "", "", false
		}
		end++
		name := input[1:end]
		return name, strings.TrimSpace(input[end+1:]), name != ""
	case '(':
		return "", "", false
	}
	end := len(input)
	for idx, r := range input {
		if r == '(' || r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			end = idx
			break
		}
	}
	name := input[:end]
	return name, strings.TrimSpace(input[end:]), name != ""
}

func checkExpectedSchemaTables(tables map[string][]string) error {
	got := sortedMapKeys(tables)
	if slices.Equal(got, expectedSchemaTableNames) {
		return nil
	}
	return fmt.Errorf(
		"parsed schema tables changed: got %d %v, want %d %v",
		len(got),
		got,
		len(expectedSchemaTableNames),
		expectedSchemaTableNames,
	)
}

func clientDataTableCompletenessFindings(
	tables map[string][]string,
) []clientDataDrift {
	var findings []clientDataDrift
	for table := range tables {
		if reason := nonClientDataSchemaTables[table]; reason != "" {
			continue
		}
		if spec, ok := schemaClientTables[table]; ok && spec.hasPortableSpec() {
			continue
		}
		findings = append(findings, clientDataDrift{
			Surface: driftSchema,
			Entity:  table,
			Field:   "*",
			Kind:    "table-uncovered",
			Detail:  "schema table has no backup/CSV spec or non-client-data reason",
		})
	}
	return findings
}

func sortedMapKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func exportedFieldMap(t reflect.Type) map[string]reflect.StructField {
	fields := map[string]reflect.StructField{}
	for _, field := range exportedFields(t) {
		fields[field.Name] = field
	}
	return fields
}

func exportedFields(t reflect.Type) []reflect.StructField {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var fields []reflect.StructField
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.IsExported() {
			fields = append(fields, field)
		}
	}
	return fields
}

func fieldByPath(t reflect.Type, path string) (reflect.StructField, bool) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	parts := strings.Split(path, ".")
	for idx, part := range parts {
		field, ok := t.FieldByName(part)
		if !ok || !field.IsExported() {
			return reflect.StructField{}, false
		}
		if idx == len(parts)-1 {
			return field, true
		}
		t = field.Type
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return reflect.StructField{}, false
		}
	}
	return reflect.StructField{}, false
}

func typesCompatible(source, target reflect.Type) bool {
	if source == target {
		return true
	}
	if source.Kind() == target.Kind() {
		return true
	}
	if source.Kind() == reflect.Slice && target.Kind() == reflect.Slice &&
		source.Elem().Kind() == target.Elem().Kind() {
		return true
	}
	return false
}

func isAllowed(surface, entity, field, kind string) bool {
	for _, allowed := range clientDataAllowlist {
		if allowed.Surface != surface || allowed.Kind != kind {
			continue
		}
		if allowed.Entity != "*" && allowed.Entity != entity {
			continue
		}
		if allowed.Field == "*" || allowed.Field == field {
			return true
		}
	}
	return false
}

func reportClientDataDrift(t *testing.T, findings []clientDataDrift) {
	t.Helper()
	filtered := findings[:0]
	for _, finding := range findings {
		if isAllowed(finding.Surface, finding.Entity, finding.Field, finding.Kind) {
			continue
		}
		filtered = append(filtered, finding)
	}
	if len(filtered) == 0 {
		return
	}
	sort.Slice(filtered, func(i, j int) bool {
		return slices.Compare(
			[]string{
				filtered[i].Surface,
				filtered[i].Entity,
				filtered[i].Field,
				filtered[i].Kind,
			},
			[]string{
				filtered[j].Surface,
				filtered[j].Entity,
				filtered[j].Field,
				filtered[j].Kind,
			},
		) < 0
	})
	t.Errorf("client-data export/import drift detected:")
	for _, finding := range filtered {
		t.Errorf(
			"%s -> %s -> %s -> %s: %s",
			finding.Surface,
			finding.Entity,
			finding.Field,
			finding.Kind,
			finding.Detail,
		)
	}
}

func joinField(prefix, field string) string {
	if prefix == "" {
		return field
	}
	return prefix + "." + field
}

func normalizeSentinelPath(path string) string {
	var out strings.Builder
	inIndex := false
	for _, r := range path {
		switch r {
		case '[':
			inIndex = true
		case ']':
			inIndex = false
		default:
			if !inIndex {
				out.WriteRune(r)
			}
		}
	}
	return out.String()
}

func must(t *testing.T, label string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func mustAllowExists(t *testing.T, label string, err error) {
	t.Helper()
	if err != nil && !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("%s: %v", label, err)
	}
}

func adjustmentAmount(mode domain.AdjustmentAmountMode, value string) *domain.AdjustmentAmount {
	return &domain.AdjustmentAmount{Mode: mode, Value: value}
}

func adjustmentBounds(lower, upper string) *domain.AdjustmentBounds {
	return &domain.AdjustmentBounds{Lower: lower, Upper: upper}
}

func TestShortProceedsHistoryJSON(t *testing.T) {
	const request = `{"type":"correction","asset":"AAPL","balance":{"mode":"delta","value":"1"}}`
	const accepted = `{"balance_delta":"1","balance_result":"2","held_delta":"","held_result":"","incoming_delta":"","incoming_result":"","realized_pnl_delta":"","realized_pnl_result":""}`
	for _, with := range []bool{false, true} {
		req, result := request, accepted
		if with {
			req = `{"short_proceeds":{"currency":"USD","amount":{"mode":"delta","value":"-3.00"},"cost_basis":"-7"},` + request[1:]
			result = `{"short_proceeds":[{"currency":"USD","delta":"-3","result":"8","cost_basis":"-7"}],` + accepted[1:]
		}
		var r domain.AdjustmentRequest
		var a domain.AdjustmentOutcomeAccepted
		for want, value := range map[string]any{req: &r, result: &a} {
			if err := json.Unmarshal([]byte(want), value); err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(value)
			if err != nil || string(got) != want {
				t.Fatalf("history JSON %s, %v, want %s", got, err, want)
			}
		}
		if with && (r.ShortProceeds == nil || r.ShortProceeds.Amount.Value != "-3.00" || len(a.ShortProceeds) != 1 || a.ShortProceeds[0].Absolute != "8") {
			t.Fatal("lost history fields")
		}
	}
}
