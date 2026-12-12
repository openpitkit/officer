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

// These tests exercise reservation settlement against a real OpenPit engine and
// so require the native runtime dylib at run time (set
// OPENPIT_RUNTIME_LIBRARY_PATH or build the workspace dylib first, as documented
// for the Go bindings). They build one real engine through buildEngine, seed an
// account balance, and drive order and execution-report paths through the adapter.

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"go.openpit.dev/openpit"
	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/pretrade/policies"
	"go.openpit.dev/openpit/reject"
	"go.openpit.dev/openpit/tx"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/store/sqlite"
)

const (
	testAccount   = "1"
	testQuote     = "USD"
	testBase      = "AAPL"
	testQuoteFund = "1000"
	testQty       = "5"
	testLimit     = "100" // 5 * 100 = 500 quote, leaves 500 after one hold
)

// testOrderXID returns a deterministic non-zero external id for a reservation
// test order, standing in for the store-assigned handle so the intent carries a
// real order ref. seed is folded into the bytes so distinct orders differ.
func testOrderXID(seed byte) domain.ExternalID {
	var raw [domain.ExternalIDByteLen]byte
	raw[0] = seed
	raw[domain.ExternalIDByteLen-1] = 0x5a
	id, err := domain.ExternalIDFromBytes(raw[:])
	if err != nil {
		panic(err)
	}
	return id
}

func testAsyncEngine(t *testing.T, eng *openpit.Engine) *asyncengine.AsyncEngine {
	t.Helper()
	async, err := asyncengine.NewBuilder(eng).
		WithStopUnderlying(eng.Stop).
		Dynamic().
		Build()
	if err != nil {
		t.Fatalf("build async engine: %v", err)
	}
	return async
}

func newTestSharedMarketDataService(t *testing.T) *sharedMarketDataService {
	t.Helper()
	service, err := openpit.NewEngineBuilder().FullSync().
		MarketData(defaultQuoteTTL).
		Build()
	if err != nil {
		t.Fatalf("build market-data service: %v", err)
	}
	return &sharedMarketDataService{service: service}
}

// newTestEngine builds a real engine adapter with one account ("1") that carries
// a stored engine id and is seeded with testQuoteFund of the quote asset, enough
// to reserve exactly two test orders. Each reviewModes entry adds a broker
// order-size limit of 4. The adapter is stopped via t.Cleanup.
func newTestEngine(t *testing.T, reviewModes ...domain.RuleMode) *openPitEngine {
	t.Helper()
	snap := fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Accounts:           []domain.Account{account(testAccount)},
		Assets:             []domain.Asset{testAsset(testBase), testAsset(testQuote)},
	}
	for _, mode := range reviewModes {
		snap.OrderSizeLimits = append(snap.OrderSizeLimits, domain.LimitOrderSize{
			Mode: mode, Scope: domain.ScopeBroker, MaxQuantity: "4",
		})
	}
	adapter, eng := newSnapshotTestEngine(t, snap)
	if err := seedBalances(eng, []domain.Balance{{
		Account:   domain.AccountID(testAccount),
		Asset:     testQuote,
		Available: testQuoteFund,
	}}, adapter.res); err != nil {
		t.Fatalf("seed balance: %v", err)
	}
	return adapter
}

func newSnapshotTestEngine(t *testing.T, snap fwengine.Snapshot) (*openPitEngine, *openpit.Engine) {
	t.Helper()
	res, err := newIDResolver(snap.Accounts, snap.Groups, snap.Assets)
	if err != nil {
		t.Fatalf("newIDResolver: %v", err)
	}
	eng, service, registered, _, _, err := buildEngine(snap, res, nil)
	if err != nil {
		t.Fatalf("build engine: %v", err)
	}
	shared := &sharedMarketDataService{service: service}
	t.Cleanup(shared.Close)
	// Until the dispatcher takes ownership, the native engine needs cleanup.
	stop := eng.Stop
	t.Cleanup(func() { stop() })
	adapter := newOpenPitEngine(
		testAsyncEngine(t, eng),
		eng.Configure(),
		shared,
		registered,
		nil,
		res,
		make(map[accountAssetKey]positionLimitValue),
		make(map[string]map[orderSizeLimitKey]orderSizeLimitValue),
	).(*openPitEngine)
	stop = adapter.Stop
	return adapter, eng
}

// newUnpricedTestEngine builds the adapter with validation only, deliberately
// omitting SpotFunds and every other policy that could contribute a lock price.
func newUnpricedTestEngine(t *testing.T) *openPitEngine {
	t.Helper()
	snap := fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Accounts:           []domain.Account{account(testAccount)},
		Assets:             []domain.Asset{testAsset(testBase), testAsset(testQuote)},
	}
	res, err := newIDResolver(snap.Accounts, snap.Groups, snap.Assets)
	if err != nil {
		t.Fatalf("newIDResolver: %v", err)
	}
	eng, err := openpit.NewEngineBuilder().AccountSync().
		Builtin(policies.BuildOrderValidation()).
		Build()
	if err != nil {
		t.Fatalf("build unpriced engine: %v", err)
	}
	adapter := newOpenPitEngine(
		testAsyncEngine(t, eng),
		eng.Configure(),
		newTestSharedMarketDataService(t),
		map[string]struct{}{},
		nil,
		res,
		make(map[accountAssetKey]positionLimitValue),
		make(map[string]map[orderSizeLimitKey]orderSizeLimitValue),
	).(*openPitEngine)
	t.Cleanup(func() {
		adapter.Stop()
		adapter.CloseMarketDataService()
	})
	return adapter
}

// testOrder is a limit buy that costs 500 quote, so a 1000-quote balance funds
// exactly two of them. A limit price keeps the estimate source "limit" and
// avoids needing a live market quote.
func testOrder() domain.Order {
	return domain.Order{
		Account:     domain.AccountID(testAccount),
		BaseAsset:   testBase,
		QuoteAsset:  testQuote,
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: testQty,
		Price:       testLimit,
	}
}

type testDropCopyResult struct {
	*asyncengine.AsyncDropCopyOperation
}

// asyncengine.OperationResult specifies that drop-copy exposes no review marks.
func (testDropCopyResult) Reviews() ([]reject.Reject, error) {
	return nil, nil
}

func executeReviewReservation(t *testing.T, e *openPitEngine, order domain.Order, flags fwengine.ReviewFlags) *asyncengine.AsyncReservation {
	t.Helper()
	source, err := e.OrderModel(order, flags)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	reservation, rejects, err := e.AsyncEngine().ExecutePreTrade(ctx, source).Await(ctx)
	if err != nil || len(rejects) != 0 || reservation == nil {
		t.Fatalf("ExecutePreTrade = %v, %+v, %v; want reservation", reservation, rejects, err)
	}
	t.Cleanup(func() { _, _ = reservation.RollbackAndClose(ctx).Await(ctx) })
	return reservation
}

func assertReviewBalances(t *testing.T, e *openPitEngine, available, held, incoming string) {
	t.Helper()
	quote, base := readReviewBalances(t, e, testOrder())
	if quote.BalanceResult != available || quote.HeldResult != held || base.IncomingResult != incoming {
		t.Fatalf("balances = available %q held %q incoming %q, want %q %q %q", quote.BalanceResult, quote.HeldResult, base.IncomingResult, available, held, incoming)
	}
}

// Read both committed SDK legs, including those omitted from a report.
func readReviewBalances(t *testing.T, e fwengine.Engine, order domain.Order) (*domain.AdjustmentOutcomeAccepted, *domain.AdjustmentOutcomeAccepted) {
	t.Helper()
	zero := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}
	reqs := []domain.AdjustmentRequest{
		{Asset: order.QuoteAsset, Balance: zero, Held: zero},
		{Asset: order.BaseAsset, Incoming: zero},
	}
	batch := rawRequestBatch(t, e, order.Account, reqs...)
	results, rejected, err := e.AppliedAccountAdjustmentBatch(order.Account, reqs, batch)
	if err != nil || rejected != nil || len(results) != 2 || results[0].Accepted == nil || results[1].Accepted == nil {
		t.Fatalf("balance read = %+v, %+v, %v", results, rejected, err)
	}
	return results[0].Accepted, results[1].Accepted
}

func rawRequestBatch(t *testing.T, e fwengine.Engine, account domain.AccountID, reqs ...domain.AdjustmentRequest) accountadjustment.BatchResult {
	t.Helper()
	ops, err := e.AccountAdjustmentModels(reqs)
	if err != nil {
		t.Fatal(err)
	}
	id, err := e.AccountID(account)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := e.AsyncEngine().ApplyAccountAdjustment(t.Context(), id, ops).Await(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func equalReservation(got, want string) bool {
	actual, err := domain.ParseOpenQuantity(got)
	expected, wantErr := domain.ParseOpenQuantity(want)
	return err == nil && wantErr == nil && actual.Equal(expected)
}

func requireReportAmount(t *testing.T, report model.ExecutionReport, kind domain.OrderAmountKind, want string) {
	t.Helper()
	fill, ok := report.Fill().Get()
	if !ok {
		t.Fatal("missing fill context")
	}
	before, ok := fill.ReservedAmountBefore().Get()
	quantity := kind == domain.OrderAmountKindQuantity && before.IsQuantity() && before.MustQuantity().String() == want
	volume := kind == domain.OrderAmountKindVolume && before.IsVolume() && equalReservation(before.MustVolume().String(), want)
	if !ok || !quantity && !volume {
		t.Fatalf("reservation before report = %v, want %s %s", before, kind, want)
	}
}

// Apply the report checked above and replay only trades the SDK has seen.
func applyReservedReport(t *testing.T, e *openPitEngine, d *domain.OrderDetail, in domain.ExecutionReportInput, want string) fwengine.ExecutionReportResult {
	t.Helper()
	result, _ := settleReservedReport(t, e, *d, in, want)
	if trade := result.Persistence.Trade; trade != nil {
		d.Trades = append(d.Trades, *trade)
	}
	return result
}

func settleReservedReport(
	t *testing.T, e *openPitEngine, d domain.OrderDetail, in domain.ExecutionReportInput, want string,
) (fwengine.ExecutionReportResult, pretrade.PostTradeResult) {
	t.Helper()
	o := d.Order
	in.Account, in.BaseAsset, in.QuoteAsset, in.Side, in.Lock = o.Account, o.BaseAsset, o.QuoteAsset, o.Side, o.Lock
	report, err := e.ExecutionReportModel(in, d)
	if err != nil {
		t.Fatal(err)
	}
	requireReportAmount(t, report, o.AmountKind, want)
	ctx := context.Background()
	raw, err := e.AsyncEngine().ApplyExecutionReport(ctx, report).Await(ctx)
	if err != nil {
		t.Fatal(err)
	}
	accountID, err := e.AccountID(o.Account)
	if err != nil {
		t.Fatal(err)
	}
	result, err := e.SettledExecutionReport(in, accountID, snapshotPostTrade(raw))
	if err != nil {
		t.Fatal(err)
	}
	return result, raw
}

func reserveForReports(t *testing.T, e *openPitEngine, kind domain.OrderAmountKind, amount, price, base string) domain.OrderDetail {
	t.Helper()
	o := testOrder()
	o.AmountKind, o.AmountValue, o.Price = kind, amount, price
	result, err := materializeOrderResult(e, o)
	if err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("reserve: %v, rejects %v", err, result.Rejects)
	}
	o.ReservedQuantity, o.Lock = base, result.Lock
	return domain.OrderDetail{Order: o}
}

func requireReserveLegs(t *testing.T, e *openPitEngine, held, incoming string) {
	t.Helper()
	quote, base := readReviewBalances(t, e, testOrder())
	if !equalReservation(quote.HeldResult, held) || !equalReservation(base.IncomingResult, incoming) {
		t.Fatalf("SDK held/incoming = %s/%s, want %s/%s", quote.HeldResult, base.IncomingResult, held, incoming)
	}
}

func TestReservationSettlement(t *testing.T) {
	const quantity, volume = domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume
	const dust = "0.0000000000000000000000000001"
	const maxDecimal = "79228162514264337593543950335"
	for _, tc := range []struct {
		name                     string
		kind                     domain.OrderAmountKind
		amount, lock, opening    string
		stored, before           string
		qty, price               string
		held, incoming           string
		next, cancel             string
		finalHeld, finalIncoming string
	}{
		{"partial", quantity, "5", "100", "5", "5", "5", "2", "80", "300", "3", "3", "3", "0", "0"},
		{"overfill", quantity, "5", "100", "5", "5", "5", "6", "90", "0", "0", "0", "0", "0", "0"},
		{"volume", volume, "500", "100", "5", "5", "500", "2", "80", "340", "3.4", "3.4", "340", "0", "0"},
		{"cap", volume, "500", "100", "5", "3", "300", "2", "80", "340", "3.4", "1.4", "140", "200", "2"},
		{"dust", volume, "1", "10", "0.1", "0.1", "1", "0.9999999999999999999999999999", "1", dust, "0", "0", "0", dust, "0"},
		{"zero", volume, "500", "100", "5", "5", "500", "1", "0", "500", "5", "5", "500", "0", "0"},
		{"negative", volume, "500", "100", "5", "5", "500", "1", "-80", "420", "4.2", "4.2", "420", "0", "0"},
		{"overflow", volume, "500", "100", "5", "5", "500", "2", maxDecimal, "500", "5", "5", "0", "500", "5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEngine(t)
			d := reserveForReports(t, e, tc.kind, tc.amount, tc.lock, tc.opening)
			openingHeld := tc.amount
			if tc.kind == quantity {
				openingHeld = "500"
			}
			requireReserveLegs(t, e, openingHeld, tc.opening)
			d.Order.ReservedQuantity = tc.stored
			fill := domain.ExecutionReportInput{FillPrice: tc.price, FillQuantity: tc.qty, LeavesQuantity: "0", OrderStatus: domain.OrderStatusPartiallyFilled}
			result := applyReservedReport(t, e, &d, fill, tc.before)
			if (len(result.Blocks) != 0) != (tc.name == "overflow") {
				t.Fatalf("unexpected fill blocks: %+v", result.Blocks)
			}
			requireReserveLegs(t, e, tc.held, tc.incoming)
			d.Order.ReservedQuantity = tc.next
			cancel := domain.ExecutionReportInput{OrderStatus: domain.OrderStatusCancelled}
			result = applyReservedReport(t, e, &d, cancel, tc.cancel)
			if len(result.Blocks) != 0 {
				t.Fatalf("cancel blocks: %+v", result.Blocks)
			}
			requireReserveLegs(t, e, tc.finalHeld, tc.finalIncoming)
		})
	}
}

// Track quote in whole units and check both legs when base hundredths
// represent every projection exactly.
func FuzzReservationSequences(f *testing.F) {
	for _, volume := range []bool{false, true} {
		for _, price := range []int{-80, 0, 60, 110} {
			f.Add(volume, false, byte(6), byte(0), byte(2), []byte{byte(price), 0, 70, 0, 90, 0})
		}
	}
	f.Add(true, false, byte(6), byte(1), byte(0), []byte{60, 2, 0, 1, 120, 0, 10, 0})
	f.Add(false, false, byte(5), byte(0), byte(1), []byte{1, 2, 1, 2, 10, 0})
	f.Add(false, false, byte(5), byte(2), byte(1), []byte{1, 1, 0, 0})
	f.Add(true, false, byte(2), byte(0), byte(1), []byte{80, 0, 60, 0})
	f.Add(true, false, byte(0), byte(0), byte(1), []byte{80, 0, 60, 0})
	f.Add(false, false, byte(2), byte(0), byte(1), []byte{80, 0, 60, 0})
	f.Add(true, true, byte(5), byte(0), byte(1), []byte{80, 0, 60, 0})
	f.Add(true, false, byte(6), byte(9), byte(0), []byte{7, 0, 3, 0})
	f.Add(true, false, byte(6), byte(10), byte(1), []byte{3, 0, 1, 0})
	f.Fuzz(func(t *testing.T, volume, forceBlock bool, stored, lockIndex, feeIndex byte, data []byte) {
		steps := min(len(data)/2, 8)
		if steps == 0 {
			return
		}
		locks := [...]int{100, 25, 50, 20, 10, 5, 4, 2, 1, 7, 3}
		lock := locks[int(lockIndex)%len(locks)]
		base := func(quote int) string {
			units := quote * 100 / lock
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%02d", units/100, units%100), "0"), ".")
		}
		e := newTestEngine(t)
		reserveForReports(t, e, domain.OrderAmountKindQuantity, "1", strconv.Itoa(lock), "1")
		kind, amount := domain.OrderAmountKindQuantity, "5"
		remaining := 5 * lock
		if volume {
			if 100%lock != 0 {
				remaining++
			}
			kind, amount = domain.OrderAmountKindVolume, strconv.Itoa(remaining)
		}
		d := reserveForReports(t, e, kind, amount, strconv.Itoa(lock), "5")
		feeAt := int(feeIndex) % steps
		// Track the actual hold separately from the replay budget: a
		// reduced stored cap can leave funds held on the final report.
		held := remaining
		storedBase := int(stored % 8)
		capAtLock := storedBase * lock
		for i := 0; i <= steps; i++ {
			d.Order.ReservedQuantity = strconv.Itoa(storedBase)
			before := strconv.Itoa(storedBase)
			limit := capAtLock
			if volume {
				limit = min(remaining, capAtLock)
				before = strconv.Itoa(limit)
			}
			var in domain.ExecutionReportInput
			if i == feeAt {
				in = domain.ExecutionReportInput{OrderStatus: domain.OrderStatusCommitted, Commission: &domain.Commission{Currency: testQuote, Amount: "1"}}
			} else {
				price, qty := int(int8(data[0])), 1+int(data[1]%3)
				data = data[2:]
				in = domain.ExecutionReportInput{OrderStatus: domain.OrderStatusPartiallyFilled, FillQuantity: strconv.Itoa(qty), FillPrice: strconv.Itoa(price), LeavesQuantity: "7"}
				if forceBlock {
					in.FillPrice, in.FillQuantity = "79228162514264337593543950335", "2"
					if result := applyReservedReport(t, e, &d, in, before); len(result.Blocks) == 0 {
						t.Fatal("expected a block on notional overflow")
					}
					return
				}
				cost := qty * lock
				if volume {
					cost = qty * max(price, -price)
					held -= min(limit, cost)
				} else {
					// Quantity overfills debit the entire fill at the lock.
					held -= cost
				}
				remaining = max(0, remaining-cost)
				if i == steps {
					in.OrderStatus = domain.OrderStatusFilled
					held -= max(0, limit-cost)
				}
			}
			result := applyReservedReport(t, e, &d, in, before)
			if len(result.Blocks) != 0 {
				t.Fatalf("unexpected block at step %d: %+v", i, result.Blocks)
			}
			if held >= 0 && (!volume || 100%lock == 0) {
				requireReserveLegs(t, e, strconv.Itoa(held+lock), base(held+lock))
			}
		}
	})
}

func TestReservationReplay(t *testing.T) {
	e := newTestEngine(t)
	const dust = "0.0000000000000000000000000001"
	const maxDecimal = "79228162514264337593543950335"
	order := testOrder()
	order.AmountKind, order.AmountValue, order.ReservedQuantity = domain.OrderAmountKindVolume, "10", "1"
	order.ExternalID = "replay"
	lock, err := marshalLock(lockFromPrices(t, "10"))
	if err != nil {
		t.Fatal(err)
	}
	order.Lock = lock
	in := domain.ExecutionReportInput{Account: order.Account, Side: order.Side, BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset, OrderStatus: domain.OrderStatusCancelled, Lock: lock}
	for _, tc := range []struct {
		name, first, second, want string
	}{
		{"absolute", "-2", "1", "7"},
		{"sequential", "9", dust, "0.9999999999999999999999999999"},
		{"reversed", dust, "9", "1"},
		{"sum overflow", maxDecimal, maxDecimal, "0"},
		{"clamp", "11", "2", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := domain.OrderDetail{Order: order, Trades: []domain.Trade{
				{Quantity: "1", Price: tc.first}, {Quantity: "1", Price: tc.second},
			}}
			report, err := e.ExecutionReportModel(in, d)
			if err != nil {
				t.Fatal(err)
			}
			requireReportAmount(t, report, order.AmountKind, tc.want)
		})
	}
	for _, field := range []string{"price", "quantity", "lock", "duplicate", "reserved quantity", "amount", "kind"} {
		t.Run(field, func(t *testing.T) {
			input := in
			d := domain.OrderDetail{Order: order, Trades: []domain.Trade{
				{Quantity: "1", Price: "10"}, {ExternalID: "last", Quantity: "1", Price: "1"},
			}}
			want := field
			switch field {
			case "price":
				d.Trades[1].Price = "1e2"
			case "quantity":
				d.Trades[1].Quantity = "bad"
			case "lock", "duplicate":
				bad := pretrade.NewLock()
				if field == "duplicate" {
					bad = lockFromPrices(t, "10", "20")
				}
				payload, err := marshalLock(bad)
				if err != nil {
					t.Fatal(err)
				}
				input.Lock, d.Order.Lock, want = nil, payload, "lock price"
			case "reserved quantity":
				d.Order.ReservedQuantity = "-1"
			case "amount":
				d.Order.AmountValue = "junk"
			case "kind":
				d.Order.AmountKind = ""
			}
			_, err := e.ExecutionReportModel(input, d)
			if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "replay") || !strings.Contains(err.Error(), want) ||
				(field == "price" || field == "quantity") && !strings.Contains(err.Error(), "last") {
				t.Fatalf("stored %s error = %v", field, err)
			}
		})
	}
}

func TestReservationLockOrigin(t *testing.T) {
	e := newTestEngine(t)
	for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
		t.Run(string(kind), func(t *testing.T) {
			order := testOrder()
			order.ExternalID, order.AmountKind, order.ReservedQuantity = "bad-lock", kind, "5"
			order.Lock = storedExecutionReportLock(t)
			in := domain.ExecutionReportInput{Account: order.Account, BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset,
				Side: order.Side, OrderStatus: domain.OrderStatusCancelled, Lock: []byte("bad")}
			if _, err := e.ExecutionReportModel(in, domain.OrderDetail{Order: order}); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("caller lock = %v, want invalid", err)
			}
			order.Lock, in.Lock = in.Lock, []byte{}
			if _, err := e.ExecutionReportModel(in, domain.OrderDetail{Order: order}); !internalFailureAnswer(err) || !strings.Contains(err.Error(), "bad-lock") {
				t.Errorf("stored lock = %v, want internal with order id", err)
			}
		})
	}
}

func TestReservationProjectionLockOrigin(t *testing.T) {
	e := newTestEngine(t)
	order := testOrder()
	order.ExternalID, order.AmountKind = "tiny-lock", domain.OrderAmountKindVolume
	order.AmountValue, order.ReservedQuantity, order.Lock = "500", "5", storedExecutionReportLock(t)
	tiny, err := marshalLock(lockFromPrices(t, "0.0000000000000000000000000001"))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.ExecutionReportInput{Account: order.Account, BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset,
		Side: order.Side, OrderStatus: domain.OrderStatusCancelled, Lock: tiny}
	_, err = e.ExecutionReportModel(in, domain.OrderDetail{Order: order})
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "request lock") || !strings.Contains(err.Error(), "project reserved budget") {
		t.Errorf("caller projection = %v, want invalid request lock", err)
	}
	order.Lock, in.Lock = tiny, nil
	_, err = e.ExecutionReportModel(in, domain.OrderDetail{Order: order})
	if !internalFailureAnswer(err) || !strings.Contains(err.Error(), "tiny-lock") || !strings.Contains(err.Error(), "project reserved budget") {
		t.Errorf("stored projection = %v, want internal with order id", err)
	}
}

func TestReservationHeldCancelScale(t *testing.T) {
	e := newTestEngine(t)
	o := testOrder()
	o.AmountValue, o.Price = "1.00", "101"
	result, err := materializeOrderResult(e, o)
	if err != nil {
		t.Fatal(err)
	}
	for _, leg := range result.Outcomes {
		if leg.Asset == testBase {
			o.ReservedQuantity = leg.Outcome.IncomingDelta
		}
	}
	o.Lock = result.Lock
	report, err := e.ExecutionReportModel(domain.ExecutionReportInput{
		Account: o.Account, BaseAsset: o.BaseAsset, QuoteAsset: o.QuoteAsset, Side: o.Side,
		Lock: o.Lock, OrderStatus: domain.OrderStatusCancelled,
	}, domain.OrderDetail{Order: o})
	if err != nil {
		t.Fatal(err)
	}
	requireReportAmount(t, report, o.AmountKind, "1.00")
}

func TestReservationGroupAndHeldCap(t *testing.T) {
	e := newTestEngine(t)
	o := testOrder()
	o.AmountKind, o.AmountValue, o.ReservedQuantity = domain.OrderAmountKindVolume, "500", "2"
	o.ExternalID = "held"
	price, err := param.NewPriceFromString("100")
	if err != nil {
		t.Fatal(err)
	}
	other, err := param.NewPriceFromString("200")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := pretrade.NewLockFromEntries([]pretrade.Entry{{Price: price}, {PolicyGroupID: 1, Price: other}})
	if err != nil {
		t.Fatal(err)
	}
	o.Lock, err = marshalLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := e.PrepareHeldImmediate(o, fwengine.HeldReservation{Lock: o.Lock, Quantity: o.ReservedQuantity})
	if err != nil {
		t.Fatal(err)
	}
	requireReportAmount(t, prepared.ExecutionReport, o.AmountKind, "200")
	different, err := marshalLock(lockFromPrices(t, "75"))
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.ExecutionReportModel(domain.ExecutionReportInput{
		Account: o.Account, BaseAsset: o.BaseAsset, QuoteAsset: o.QuoteAsset, Side: o.Side,
		Lock: different, OrderStatus: domain.OrderStatusCancelled,
	}, domain.OrderDetail{Order: o})
	if err != nil {
		t.Fatal(err)
	}
	requireReportAmount(t, report, o.AmountKind, "150")
	o.Lock, err = marshalLock(pretrade.NewLock())
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.OrderModel(o, fwengine.ReviewFlags{AlreadyHeld: true, Confirmed: true})
	if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "lock price") {
		t.Fatalf("confirmed held order missing group price: %v", err)
	}
}

func TestImmediateReviewAmounts(t *testing.T) {
	for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
		for _, held := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/held=%t", kind, held), func(t *testing.T) {
				mode := domain.RuleModeReviewWithoutHold
				if held {
					mode = domain.RuleModeReviewWithHold
				}
				e := newTestEngine(t, mode)
				o := testOrder()
				o.ReservedQuantity = "0"
				if kind == domain.OrderAmountKindVolume {
					o.AmountKind, o.AmountValue = kind, "500"
				}
				first := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
				review, err := e.PrepareImmediateReservation(o, first)
				if err != nil || review.Verdict != domain.VerdictReview || review.Held != held {
					t.Fatalf("review = %+v, %v", review, err)
				}
				if held {
					o.ReservedQuantity, o.Lock = testQty, review.Lock
					_, err = first.CommitAndClose(context.Background()).Await(context.Background())
				} else {
					_, err = first.RollbackAndClose(context.Background()).Await(context.Background())
				}
				if err != nil {
					t.Fatal(err)
				}
				rerun := executeReviewReservation(t, e, o, fwengine.ReviewFlags{Confirmed: true, AlreadyHeld: held})
				var prepared fwengine.ImmediatePreparation
				if held {
					if err := e.ValidateHeldRerun(rerun); err != nil {
						t.Fatal(err)
					}
					prepared, err = e.PrepareHeldImmediate(o, fwengine.HeldReservation{Lock: o.Lock, Quantity: o.ReservedQuantity})
				} else {
					prepared, err = e.PrepareImmediateReservation(o, rerun)
				}
				if err != nil {
					t.Fatal(err)
				}
				requireReportAmount(t, prepared.ExecutionReport, kind, o.AmountValue)
			})
		}
	}
}

func TestHeldReviewLifecycle(t *testing.T) {
	e := newTestEngine(t, domain.RuleModeReviewWithHold)
	order := testOrder()
	ctx := context.Background()
	reservation := executeReviewReservation(t, e, order, fwengine.ReviewFlags{})
	first, err := e.ReservedOrder(order, reservation)
	if err != nil {
		t.Fatal(err)
	}
	if first.Verdict != domain.VerdictReview || !first.Held || len(first.Lock) == 0 || first.SettlementLockPrice != testLimit || len(first.Reviews) != 1 || first.Reviews[0].Mode != domain.RuleModeReviewWithHold {
		t.Fatalf("held first run = %+v, want review with held lock", first)
	}
	var heldFunds bool
	for _, outcome := range first.Outcomes {
		if outcome.Asset == testQuote && outcome.Outcome.HeldDelta == "500" {
			heldFunds = true
		}
	}
	if !heldFunds {
		t.Fatalf("held review outcomes = %+v, want held delta 500", first.Outcomes)
	}
	if _, err := reservation.CommitAndClose(ctx).Await(ctx); err != nil {
		t.Fatal(err)
	}
	assertReviewBalances(t, e, "500", "500", testQty)
	order.Lock = first.Lock
	rerun := executeReviewReservation(t, e, order, fwengine.ReviewFlags{Confirmed: true, AlreadyHeld: true})
	accepted, err := e.ReservedHeldOrder(order, rerun, fwengine.HeldReservation{Lock: first.Lock, Quantity: testQty})
	if err != nil {
		t.Fatal(err)
	}
	if accepted.Verdict != domain.VerdictAccept || !bytes.Equal(accepted.Lock, first.Lock) || accepted.SettlementLockPrice != testLimit || accepted.Outcomes != nil || accepted.Held || len(accepted.Reviews) != 0 {
		t.Fatalf("held rerun = %+v, want accept with first lock and no outcomes", accepted)
	}
	if _, err := rerun.CommitAndClose(ctx).Await(ctx); err != nil {
		t.Fatal(err)
	}
	assertReviewBalances(t, e, "500", "500", testQty)
	cancelled, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset: testBase, QuoteAsset: testQuote, LeavesQuantity: "0",
		Lock: first.Lock, Account: testAccount, Side: order.Side,
		OrderStatus: domain.OrderStatusCancelled,
	}, testQty)
	if err != nil || len(cancelled.Blocks) != 0 {
		t.Fatalf("held cancel = %+v, %v; want no blocks", cancelled, err)
	}
	assertReviewBalances(t, e, testQuoteFund, "0", "0")
}

func TestHeldReviewMixed(t *testing.T) {
	e := newTestEngine(t, domain.RuleModeReviewWithHold, domain.RuleModeReviewWithoutHold)
	ctx := context.Background()
	for _, immediate := range []bool{false, true} {
		reservation := executeReviewReservation(t, e, testOrder(), fwengine.ReviewFlags{})
		if immediate {
			result, err := e.PrepareImmediateReservation(testOrder(), reservation)
			if err != nil || result.Verdict != domain.VerdictReview || result.Held || len(result.Reviews) != 2 || len(result.Lock) != 0 || len(result.Outcomes) != 0 || result.SettlementLockPrice != "" || result.ReportInput.FillQuantity != "" || !reflect.DeepEqual(result.ExecutionReport, model.ExecutionReport{}) {
				t.Fatalf("mixed immediate review = %+v, %v; want marks only", result, err)
			}
		} else {
			result, err := e.ReservedOrder(testOrder(), reservation)
			if err != nil || result.Verdict != domain.VerdictReview || result.Held || len(result.Reviews) != 2 || len(result.Lock) != 0 || len(result.Outcomes) != 0 || result.SettlementLockPrice != "" {
				t.Fatalf("mixed review = %+v, %v; want marks only", result, err)
			}
		}
		if _, err := reservation.RollbackAndClose(ctx).Await(ctx); err != nil {
			t.Fatal(err)
		}
		assertReviewBalances(t, e, testQuoteFund, "0", "0")
	}
}

func TestForcedHeldReservation(t *testing.T) {
	for _, volume := range []bool{false, true} {
		name := "quantity"
		if volume {
			name = "volume"
		}
		t.Run(name, func(t *testing.T) {
			e := newTestEngine(t, domain.RuleModeReviewWithHold)
			order := testOrder()
			if volume {
				order.AmountKind, order.AmountValue = domain.OrderAmountKindVolume, "500"
			}
			reservation := executeReviewReservation(t, e, order, fwengine.ReviewFlags{})
			first, err := e.ReservedOrder(order, reservation)
			if err != nil {
				t.Fatal(err)
			}
			quantity, err := immediateFillQuantity(order, first.Outcomes)
			if err != nil || quantity != testQty {
				t.Fatalf("stored quantity = %q, %v", quantity, err)
			}
			ctx := context.Background()
			if _, err := reservation.CommitAndClose(ctx).Await(ctx); err != nil {
				t.Fatal(err)
			}
			held := fwengine.HeldReservation{Lock: first.Lock, Quantity: quantity}
			order.Price = "200"
			accepted, err := e.ForcedHeldOrder(order, held)
			if err != nil || accepted.Verdict != domain.VerdictAccept || !bytes.Equal(accepted.Lock, first.Lock) || accepted.SettlementLockPrice != testLimit || len(accepted.Outcomes) != 0 {
				t.Fatalf("forced hold = %+v, %v", accepted, err)
			}
			prepared, err := e.PrepareHeldImmediate(order, held)
			if err != nil || prepared.Verdict != domain.VerdictAccept || prepared.ReportInput.FillQuantity != quantity || prepared.ReportInput.LeavesQuantity != "0" || prepared.ReportInput.OrderStatus != domain.OrderStatusFilled || !bytes.Equal(prepared.ReportInput.Lock, first.Lock) || prepared.ReportInput.LockPrice != testLimit || prepared.ReportInput.FillPrice != "200" || prepared.ReconciliationState != "held reservation committed" {
				t.Fatalf("forced immediate = %+v, %v", prepared, err)
			}
			requireReportAmount(t, prepared.ExecutionReport, order.AmountKind, order.AmountValue)
			postTrade, err := e.AsyncEngine().ApplyExecutionReport(ctx, prepared.ExecutionReport).Await(ctx)
			if err != nil {
				t.Fatal(err)
			}
			settled, err := e.SettleImmediate(order, prepared, postTrade)
			if err != nil || settled.FillQuantity != quantity || settled.TradePrice != "200" {
				t.Fatalf("forced fill = %+v, %v", settled, err)
			}
		})
	}
}

func TestImmediateHeldReviewVolume(t *testing.T) {
	e := newTestEngine(t, domain.RuleModeReviewWithHold)
	order := testOrder()
	order.AmountKind, order.AmountValue = domain.OrderAmountKindVolume, "500"
	ctx := context.Background()
	reservation := executeReviewReservation(t, e, order, fwengine.ReviewFlags{})
	first, err := e.PrepareImmediateReservation(order, reservation)
	if err != nil || first.Verdict != domain.VerdictReview || !first.Held || len(first.Lock) == 0 || first.SettlementLockPrice != testLimit || len(first.Outcomes) == 0 || first.ReportInput.FillQuantity != "" || len(first.Reviews) != 1 || !reflect.DeepEqual(first.ExecutionReport, model.ExecutionReport{}) {
		t.Fatalf("immediate held review = %+v, %v; want held reservation without report", first, err)
	}
	quantity, err := immediateFillQuantity(order, first.Outcomes)
	if err != nil || quantity != testQty {
		t.Fatalf("stored quantity = %q, %v; want %q", quantity, err, testQty)
	}
	if _, err := reservation.CommitAndClose(ctx).Await(ctx); err != nil {
		t.Fatal(err)
	}
	// A new request price must not replace the stored opening leaves or lock.
	order.Price = "200"
	order.Lock = first.Lock
	rerun := executeReviewReservation(t, e, order, fwengine.ReviewFlags{Confirmed: true, AlreadyHeld: true})
	if err := e.ValidateHeldRerun(rerun); err != nil {
		t.Fatal(err)
	}
	prepared, err := e.PrepareHeldImmediate(order, fwengine.HeldReservation{Lock: first.Lock, Quantity: quantity})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Verdict != domain.VerdictAccept || prepared.ReportInput.FillQuantity != quantity || !bytes.Equal(prepared.ReportInput.Lock, first.Lock) || prepared.ReportInput.LockPrice != testLimit || prepared.ReportInput.FillPrice != "200" || prepared.Outcomes != nil {
		t.Fatalf("immediate held rerun = %+v, want stored quantity %q and first lock", prepared, quantity)
	}
	if prepared.ReconciliationState != "held reservation committed" {
		t.Fatalf("immediate held reconciliation state = %q, want %q", prepared.ReconciliationState, "held reservation committed")
	}
	if _, err := rerun.CommitAndClose(ctx).Await(ctx); err != nil {
		t.Fatal(err)
	}
	postTrade, err := e.AsyncEngine().ApplyExecutionReport(ctx, prepared.ExecutionReport).Await(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settled, err := e.SettleImmediate(order, prepared, postTrade)
	if err != nil || len(settled.Blocks) != 0 || settled.FillQuantity != quantity {
		t.Fatalf("immediate held settlement = %+v, %v", settled, err)
	}
	assertReviewBalances(t, e, "0", "0", "0")
}

func materializeOrderResult(
	eng fwengine.Engine, order domain.Order,
) (fwengine.OrderResult, error) {
	e, ok := eng.(*openPitEngine)
	if !ok {
		return fwengine.OrderResult{}, fmt.Errorf("test engine type %T is not native", eng)
	}
	source, err := e.OrderModel(order, fwengine.ReviewFlags{})
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	ctx := context.Background()
	if order.DropCopy {
		operation, rejects, applyErr := e.AsyncEngine().ApplyDropCopy(
			ctx, source,
		).Await(ctx)
		if applyErr != nil {
			return fwengine.OrderResult{}, applyErr
		}
		if len(rejects) > 0 {
			return e.RejectedOrder(order, rejects)
		}
		if operation == nil {
			return fwengine.OrderResult{}, errors.New("drop-copy operation missing")
		}
		result, materializeErr := e.AppliedDropCopyOrder(order, testDropCopyResult{operation})
		if materializeErr != nil {
			_, rollbackErr := operation.RollbackAndClose(ctx).Await(ctx)
			return fwengine.OrderResult{}, errors.Join(materializeErr, rollbackErr)
		}
		_, commitErr := operation.CommitAndClose(ctx).Await(ctx)
		return result, commitErr
	}
	reservation, rejects, executeErr := e.AsyncEngine().ExecutePreTrade(
		ctx, source,
	).Await(ctx)
	if executeErr != nil {
		return fwengine.OrderResult{}, executeErr
	}
	if len(rejects) > 0 {
		return e.RejectedOrder(order, rejects)
	}
	if reservation == nil {
		return fwengine.OrderResult{}, errors.New("reservation missing")
	}
	result, materializeErr := e.ReservedOrder(order, reservation)
	if materializeErr != nil {
		_, rollbackErr := reservation.RollbackAndClose(ctx).Await(ctx)
		return fwengine.OrderResult{}, errors.Join(materializeErr, rollbackErr)
	}
	_, commitErr := reservation.CommitAndClose(ctx).Await(ctx)
	return result, commitErr
}

func materializeImmediateResult(
	eng fwengine.Engine, order domain.Order,
) (fwengine.ImmediateResult, error) {
	result, _, err := materializeImmediateWithRaw(eng, order)
	return result, err
}

func materializeImmediateWithRaw(
	eng fwengine.Engine, order domain.Order,
) (fwengine.ImmediateResult, pretrade.PostTradeResult, error) {
	var prepared fwengine.ImmediatePreparation
	return materializeImmediateWithPreparation(eng, order, &prepared)
}

func materializeImmediateWithPreparation(
	eng fwengine.Engine, order domain.Order, prepared *fwengine.ImmediatePreparation,
) (fwengine.ImmediateResult, pretrade.PostTradeResult, error) {
	e, ok := eng.(*openPitEngine)
	if !ok {
		return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, fmt.Errorf("test engine type %T is not native", eng)
	}
	source, err := e.OrderModel(order, fwengine.ReviewFlags{})
	if err != nil {
		return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, err
	}
	ctx := context.Background()
	if order.DropCopy {
		operation, rejects, applyErr := e.AsyncEngine().ApplyDropCopy(
			ctx, source,
		).Await(ctx)
		if applyErr != nil {
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, applyErr
		}
		if len(rejects) > 0 {
			result, err := e.RejectedImmediate(order, rejects)
			return result, pretrade.PostTradeResult{}, err
		}
		if operation == nil {
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, errors.New("drop-copy operation missing")
		}
		*prepared, err = e.PrepareImmediateDropCopy(order, testDropCopyResult{operation})
		if err != nil {
			_, rollbackErr := operation.RollbackAndClose(ctx).Await(ctx)
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, errors.Join(err, rollbackErr)
		}
		if _, err := operation.CommitAndClose(ctx).Await(ctx); err != nil {
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, err
		}
	} else {
		reservation, rejects, executeErr := e.AsyncEngine().ExecutePreTrade(
			ctx, source,
		).Await(ctx)
		if executeErr != nil {
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, executeErr
		}
		if len(rejects) > 0 {
			result, err := e.RejectedImmediate(order, rejects)
			return result, pretrade.PostTradeResult{}, err
		}
		if reservation == nil {
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, errors.New("reservation missing")
		}
		*prepared, err = e.PrepareImmediateReservation(order, reservation)
		if err != nil {
			_, rollbackErr := reservation.RollbackAndClose(ctx).Await(ctx)
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, errors.Join(err, rollbackErr)
		}
		if _, err := reservation.CommitAndClose(ctx).Await(ctx); err != nil {
			return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, err
		}
	}
	postTrade, err := e.AsyncEngine().ApplyExecutionReport(
		ctx, prepared.ExecutionReport,
	).Await(ctx)
	if err != nil {
		return fwengine.ImmediateResult{}, pretrade.PostTradeResult{}, err
	}
	raw := snapshotPostTrade(postTrade)
	result, err := e.SettleImmediate(order, *prepared, postTrade)
	return result, raw, err
}

func snapshotPostTrade(raw pretrade.PostTradeResult) pretrade.PostTradeResult {
	raw.AccountBlocks = slices.Clone(raw.AccountBlocks)
	raw.AccountAdjustments = slices.Clone(raw.AccountAdjustments)
	return raw
}

func materializeExecutionReport(
	eng fwengine.Engine,
	in domain.ExecutionReportInput,
	reservedQuantity string,
) (fwengine.ExecutionReportResult, error) {
	e, ok := eng.(*openPitEngine)
	if !ok {
		return fwengine.ExecutionReportResult{}, fmt.Errorf(
			"test engine type %T is not native", eng,
		)
	}
	accountID, err := e.AccountID(in.Account)
	if err != nil {
		return fwengine.ExecutionReportResult{}, err
	}
	report, err := e.ExecutionReportModel(in, domain.OrderDetail{Order: domain.Order{
		ReservedQuantity: reservedQuantity, AmountKind: domain.OrderAmountKindQuantity, AmountValue: reservedQuantity,
		Side: in.Side, BaseAsset: in.BaseAsset, Lock: in.Lock,
	}})
	if err != nil {
		return fwengine.ExecutionReportResult{}, err
	}
	ctx := context.Background()
	postTrade, err := e.AsyncEngine().ApplyExecutionReport(ctx, report).Await(ctx)
	if err != nil {
		return fwengine.ExecutionReportResult{}, fmt.Errorf(
			"engine: apply execution report: %w", err,
		)
	}
	return e.SettledExecutionReport(in, accountID, postTrade)
}

func setTestAccountPnlState(
	ctx context.Context,
	e *openPitEngine,
	pnl string,
	haltReason domain.PnlHaltReason,
) ([]domain.AccountBlock, error) {
	accountID, err := e.AccountID(testAccount)
	if err != nil {
		return nil, err
	}
	assignment, err := e.SpotFundsAccountPnlAssignment(pnl, haltReason)
	if err != nil {
		return nil, err
	}
	result, err := fwengine.SetSpotFundsAccountPnl(
		ctx, e.AsyncEngine(), accountID, assignment,
	)
	if err != nil {
		return nil, err
	}
	return e.AppliedSpotFundsAccountPnl(
		testAccount, pnl, haltReason, result,
	)
}

func TestSpotFundsAccountPnlAssignmentRejectsInvalidState(t *testing.T) {
	t.Parallel()
	e := &openPitEngine{}
	for _, test := range []struct {
		name       string
		pnl        string
		haltReason domain.PnlHaltReason
	}{
		{name: "both", pnl: "1", haltReason: domain.PnlHaltReasonMissingFx},
		{name: "empty"},
		{name: "unknown reason", haltReason: "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := e.SpotFundsAccountPnlAssignment(
				test.pnl,
				test.haltReason,
			)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf(
					"SpotFundsAccountPnlAssignment() error = %v, want ErrInvalid",
					err,
				)
			}
		})
	}
}

func materializeCheckedOrder(
	eng fwengine.Engine, probe domain.OrderProbe,
) (domain.CheckResult, error) {
	e, ok := eng.(*openPitEngine)
	if !ok {
		return domain.CheckResult{}, fmt.Errorf("test engine type %T is not native", eng)
	}
	source, err := e.CheckOrderModel(probe)
	if err != nil {
		return domain.CheckResult{}, err
	}
	ctx := context.Background()
	var result domain.CheckResult
	chain := asyncengine.Chain(source, func(context.Context) (struct{}, error) {
		return struct{}{}, nil
	}).CheckOrder(func(
		_ context.Context, _ struct{}, checked asyncengine.OrderCheckResult,
	) error {
		var checkedErr error
		result, checkedErr = e.CheckedOrder(probe, checked)
		return checkedErr
	})
	_, err = chain.Run(ctx, e.AsyncEngine()).Await(ctx)
	return result, err
}

func TestSubmitImmediate_NetsHeldToZero(t *testing.T) {
	e := newTestEngine(t)

	res, err := materializeImmediateResult(e, testOrder())
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if res.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitImmediate rejected: %+v", res.Rejects)
	}
	if res.Persistence == nil || res.Persistence.Leaves != "0" {
		t.Fatalf("immediate leaves persistence = %+v, want zero", res.Persistence)
	}
	if res.SettlementLockPrice == "" {
		t.Fatal("SubmitImmediate: empty settlement lock price")
	}
	if len(res.Lock) == 0 {
		t.Fatal("SubmitImmediate: empty serialized lock")
	}
	seen := make(map[string]struct{}, len(res.Outcomes))
	var quote *domain.AdjustmentOutcomeAccepted
	for i := range res.Outcomes {
		outcome := &res.Outcomes[i]
		if _, duplicate := seen[outcome.Asset]; duplicate {
			t.Fatalf("SubmitImmediate returned duplicate final asset %q: %+v",
				outcome.Asset, res.Outcomes)
		}
		seen[outcome.Asset] = struct{}{}
		if outcome.Asset == testQuote {
			quote = &outcome.Outcome
		}
	}
	if quote == nil || quote.HeldDelta != "0" || quote.HeldResult != "0" {
		t.Fatalf("quote outcome = %+v, want reservation and settlement held effects netted to zero",
			quote)
	}
	if res.AccountPnl != "" || res.AccountPnlHaltReason != "" {
		t.Fatalf(
			"account pnl outcome = (%q, %q), want no opening-fill P&L outcome",
			res.AccountPnl,
			res.AccountPnlHaltReason,
		)
	}
}

func TestSubmitImmediate_DropCopySettlesWhileAccountIsBlocked(t *testing.T) {
	acct := blockedAccount(testAccount, "account block")
	acct.Currency = testQuote
	eng, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
	})
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	e := eng.(*openPitEngine)
	t.Cleanup(e.Stop)

	order := testOrder()
	order.DropCopy = true
	result, err := materializeImmediateResult(e, order)
	if err != nil {
		t.Fatalf("SubmitImmediate(drop copy): %v", err)
	}
	if result.Verdict != domain.VerdictAccept || len(result.Rejects) != 0 {
		t.Fatalf("drop-copy immediate result = %+v, want accepted", result)
	}
	if result.FillQuantity != testQty {
		t.Fatalf("fill quantity = %q, want %q", result.FillQuantity, testQty)
	}
}

// lockSpyPolicyGroupID tags the extra lock leg executionLockSpy contributes. It
// is deliberately not the default policy group: SpotFunds owns that one, and a
// lock rebuilt from a single settlement price carries the default group alone,
// so a non-default leg is what tells the engine's own lock apart from a
// reconstruction.
const lockSpyPolicyGroupID model.PolicyGroupID = 42

// executionLockSpy is a pre-trade policy that records one lock price under
// lockSpyPolicyGroupID and captures the pre-trade lock of every execution report
// the engine receives, so a test can assert which lock the adapter handed back.
// It mirrors the order's limit price so the settlement estimate - the last lock
// price - stays the price the fill settles at.
type executionLockSpy struct {
	price         param.Price
	pushErr       error
	reportLocks   [][]byte
	reportAmounts []string
	guard         sync.Mutex
}

func (*executionLockSpy) Close() {}

func (*executionLockSpy) Name() string { return "execution-lock-spy" }

func (*executionLockSpy) PolicyGroupID() model.PolicyGroupID {
	return lockSpyPolicyGroupID
}

func (*executionLockSpy) CheckPreTradeStart(
	pretrade.Context, model.Order,
) []reject.Reject {
	return nil
}

func (s *executionLockSpy) PerformPreTradeCheck(
	_ pretrade.Context,
	_ model.Order,
	_ tx.Mutations,
	result pretrade.Result,
) []reject.Reject {
	if err := result.PushLockPrice(s.price); err != nil {
		s.guard.Lock()
		s.pushErr = err
		s.guard.Unlock()
	}
	return nil
}

func (s *executionLockSpy) ApplyExecutionReport(
	_ pretrade.PostTradeContext,
	report model.ExecutionReport,
	_ pretrade.PostTradeAdjustments,
	_ pretrade.PostTradePnls,
) []reject.AccountBlock {
	// Copy: the report and its lock belong to the binding for this call only.
	var lock []byte
	var amount string
	if fill, ok := report.Fill().Get(); ok {
		lock = append([]byte(nil), fill.Lock()...)
		if before, ok := fill.ReservedAmountBefore().Get(); ok {
			amount = before.String()
		}
	}
	s.guard.Lock()
	defer s.guard.Unlock()
	s.reportLocks = append(s.reportLocks, lock)
	s.reportAmounts = append(s.reportAmounts, amount)
	return nil
}

func (*executionLockSpy) ApplyAccountAdjustment(
	accountadjustment.Context,
	param.AccountID,
	model.AccountAdjustment,
	tx.Mutations,
	pretrade.AccountOutcomes,
) (pretrade.PolicyAccountAdjustmentResult, []reject.Reject) {
	return pretrade.PolicyAccountAdjustmentResult{}, nil
}

func (s *executionLockSpy) recordedReportLocks() [][]byte {
	s.guard.Lock()
	defer s.guard.Unlock()
	return append([][]byte(nil), s.reportLocks...)
}

func (s *executionLockSpy) recordedReportAmounts() []string {
	s.guard.Lock()
	defer s.guard.Unlock()
	return append([]string(nil), s.reportAmounts...)
}

func (s *executionLockSpy) pushError() error {
	s.guard.Lock()
	defer s.guard.Unlock()
	return s.pushErr
}

// newLockSpyTestEngine builds the adapter over a real engine carrying the
// ordinary Officer policy set plus spy, so every accepted order produces a
// pre-trade lock with one default-group leg (SpotFunds) and one non-default leg.
func newLockSpyTestEngine(t *testing.T, spy *executionLockSpy) *openPitEngine {
	t.Helper()
	snap := fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Accounts:           []domain.Account{account(testAccount)},
		Assets:             []domain.Asset{testAsset(testBase), testAsset(testQuote)},
	}
	res, err := newIDResolver(snap.Accounts, snap.Groups, snap.Assets)
	if err != nil {
		t.Fatalf("newIDResolver: %v", err)
	}
	eng, err := openpit.NewEngineBuilder().AccountSync().
		Builtin(policies.BuildOrderValidation()).
		Builtin(policies.BuildSpotFunds().PolicyGroupID(0)).
		PreTrade(spy).
		Build()
	if err != nil {
		t.Fatalf("build lock spy engine: %v", err)
	}
	adapter := newOpenPitEngine(
		testAsyncEngine(t, eng),
		eng.Configure(),
		newTestSharedMarketDataService(t),
		map[string]struct{}{nameSpotFunds: {}},
		nil,
		res,
		make(map[accountAssetKey]positionLimitValue),
		make(map[string]map[orderSizeLimitKey]orderSizeLimitValue),
	).(*openPitEngine)
	t.Cleanup(func() {
		adapter.Stop()
		adapter.CloseMarketDataService()
	})

	if err := seedBalances(eng, []domain.Balance{{
		Account:   domain.AccountID(testAccount),
		Asset:     testQuote,
		Available: testQuoteFund,
	}}, res); err != nil {
		t.Fatalf("seed balance: %v", err)
	}
	return adapter
}

// TestSubmitImmediate_ReportCarriesLockAndOpeningAmount pins the pre-trade lock
// and opening amount that the immediate execution report hands back to
// the engine. A lock is an opaque engine artifact, so the report must carry the
// one this very operation produced; rebuilding it from the settlement price
// yields a single default-group entry and silently drops every other policy
// group's leg. The spy reads the report the engine actually received, so the
// assertions hold for both the regular pre-trade and drop-copy branches.
func TestSubmitImmediate_ReportCarriesLockAndOpeningAmount(t *testing.T) {
	for _, test := range []struct {
		name     string
		dropCopy bool
		volume   bool
	}{
		{name: "pre trade"},
		{name: "drop copy", dropCopy: true},
		{name: "volume", volume: true},
		{name: "volume drop copy", dropCopy: true, volume: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			price, err := param.NewPriceFromString(testLimit)
			if err != nil {
				t.Fatalf("lock spy price: %v", err)
			}
			spy := &executionLockSpy{price: price}
			e := newLockSpyTestEngine(t, spy)

			order := testOrder()
			order.DropCopy = test.dropCopy
			expected := "qty: 5"
			if test.volume {
				order.AmountKind, order.AmountValue = domain.OrderAmountKindVolume, "500"
				expected = "vol: 500"
			}
			res, err := materializeImmediateResult(e, order)
			if err != nil {
				t.Fatalf("SubmitImmediate: %v", err)
			}
			if res.Verdict != domain.VerdictAccept {
				t.Fatalf("SubmitImmediate rejected: %+v", res.Rejects)
			}
			if err := spy.pushError(); err != nil {
				t.Fatalf("lock spy PushLockPrice: %v", err)
			}

			locks := spy.recordedReportLocks()
			if len(locks) != 1 {
				t.Fatalf("execution reports reaching the engine = %d, want 1", len(locks))
			}
			amounts := spy.recordedReportAmounts()
			if len(amounts) != 1 || amounts[0] != expected {
				t.Fatalf("opening amount = %q, want %s", amounts, expected)
			}
			// The result carries the same serialized lock the report was built
			// from, so the report's in-process lock must decode from it.
			want, err := unmarshalLock(res.Lock)
			if err != nil {
				t.Fatalf("unmarshal returned lock: %v", err)
			}
			if !bytes.Equal(locks[0], want.Bytes()) {
				t.Fatal("execution report did not carry the engine's own pre-trade lock")
			}
			prices, err := pretrade.NewLockFromBytes(locks[0]).
				PricesOf(lockSpyPolicyGroupID)
			if err != nil {
				t.Fatalf("read report lock spy-group prices: %v", err)
			}
			if len(prices) != 1 {
				t.Fatalf(
					"report lock spy-group prices = %d, want the engine lock's own leg",
					len(prices),
				)
			}
		})
	}
}

type reservationDriver struct {
	asyncengine.Driver
	adapter    fwengine.Engine
	repeatHold bool
	preTrades  int
	amounts    []param.TradeAmount
}

func (d *reservationDriver) ExecutePreTrade(order model.Order) (*pretrade.Reservation, []reject.Reject, error) {
	d.preTrades++
	if d.repeatHold {
		// Make the SDK take a second hold so rollback has a visible effect.
		review := order.EnsureReviewView()
		review.SetAlreadyHeld(false)
	}
	return d.Driver.ExecutePreTrade(order)
}

func (d *reservationDriver) ApplyExecutionReport(report model.ExecutionReport) (pretrade.PostTradeResult, error) {
	fill, _ := report.Fill().Get()
	before, _ := fill.ReservedAmountBefore().Get()
	d.amounts = append(d.amounts, before)
	return d.Driver.ApplyExecutionReport(report)
}

func newReservationNode(t *testing.T, review bool) (node.Node, store.RealmStore, *reservationDriver, domain.Caller) {
	t.Helper()
	driver := &reservationDriver{}
	build := func(snap fwengine.Snapshot) (fwengine.Engine, error) {
		res, err := newIDResolver(snap.Accounts, snap.Groups, snap.Assets)
		if err != nil {
			return nil, err
		}
		if review {
			snap.OrderSizeLimits = []domain.LimitOrderSize{{Mode: domain.RuleModeReviewWithHold, Scope: domain.ScopeBroker, MaxQuantity: "4"}}
		}
		eng, service, registered, _, _, err := buildEngine(snap, res, nil)
		if err != nil {
			return nil, err
		}
		driver.Driver = eng
		async, err := asyncengine.NewBuilder(driver).WithStopUnderlying(eng.Stop).Dynamic().Build()
		if err != nil {
			eng.Stop()
			return nil, err
		}
		driver.adapter = newOpenPitEngine(async, eng.Configure(), &sharedMarketDataService{service: service},
			registered, nil, res, make(map[accountAssetKey]positionLimitValue), make(map[string]map[orderSizeLimitKey]orderSizeLimitValue))
		return driver.adapter, nil
	}
	n, realm, caller := fundedReservationNode(t, build)
	return n, realm, driver, caller
}

func fundedReservationNode(t *testing.T, build fwengine.BuildFunc) (node.Node, store.RealmStore, domain.Caller) {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.New(t.TempDir()+"/officer.db", domain.DefaultRealm)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.BindExecutionPolicyProviders(fwtrading.NewRegistry().SupportsExecutionPolicy); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	n, _, err := node.NewLocalNode(
		ctx,
		domain.DefaultRealm,
		store,
		build,
		func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) },
	)
	if err != nil {
		t.Fatalf("NewLocalNode: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })

	accountID := domain.AccountID("my3")
	caller := domain.Caller{
		Source:    domain.SourcePanel,
		Principal: domain.PrincipalOperator,
	}
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{
		Code:     accountID,
		Currency: "USDT",
	}, caller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := n.ApplyAdjustment(
		ctx, node.NewMutationKey(),
		accountID,
		testOrderXID(0x01),
		domain.AdjustmentRequest{
			Type:              domain.AdjustmentTypeDeposit,
			Asset:             "USDT",
			AverageEntryPrice: "1",
			RealizedPnl:       "0",
			Balance: &domain.AdjustmentAmount{
				Mode:  domain.AdjustmentModeAbsolute,
				Value: "1000000",
			},
		},
		domain.MissingAccountCreate,
		caller, domain.MissingAssetCreate,
	); err != nil {
		t.Fatalf("ApplyAdjustment: %v", err)
	}

	realm, err := store.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	return n, realm, caller
}

func TestNodeHeldImmediateRerunRollback(t *testing.T) {
	ctx := context.Background()
	n, _, driver, caller := newReservationNode(t, true)
	order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "5", Price: "100"}
	waiting, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
	if err != nil || waiting.Status != domain.OrderStatusAwaitingReview || waiting.ReservedQuantity != "5" {
		t.Fatalf("first hold = %s %s, %v", waiting.Status, waiting.ReservedQuantity, err)
	}
	before, err := n.GetOrder(ctx, waiting.ExternalID)
	if err != nil {
		t.Fatal(err)
	}
	balances, err := n.ListBalances(ctx, waiting.Account, "")
	if err != nil {
		t.Fatal(err)
	}
	checkHold := func() {
		t.Helper()
		quote, base := readReviewBalances(t, driver.adapter, order)
		if quote.BalanceResult != "999500" || quote.HeldResult != "500" || base.IncomingResult != "5" {
			t.Fatalf("SDK available/held/incoming = %s/%s/%s, want 999500/500/5", quote.BalanceResult, quote.HeldResult, base.IncomingResult)
		}
	}
	checkHold()
	driver.repeatHold = true
	_, _, err = n.ConfirmImmediateReview(ctx, node.NewMutationKey(), waiting.ExternalID, caller)
	if err == nil || !strings.Contains(err.Error(), "already-held rerun returned a non-empty lock") || len(driver.amounts) != 0 {
		t.Errorf("second hold = %v, reports %d, want refusal before report", err, len(driver.amounts))
	}
	checkHold()
	after, err := n.GetOrder(ctx, waiting.ExternalID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("failed rerun changed the order: %v", err)
	}
	current, err := n.ListBalances(ctx, waiting.Account, "")
	if err != nil || !reflect.DeepEqual(balances, current) {
		t.Fatalf("failed rerun changed persisted balances: %v", err)
	}
	rows, err := n.ListAuditFiltered(ctx, domain.AuditFilter{Actions: []domain.AuditAction{domain.AuditActionConfirmOrderReview}}, 1)
	if err != nil || len(rows) != 0 {
		t.Fatalf("confirmation audit = %v, %v", rows, err)
	}
}

func TestVolumeCheckAndReviewConfirmation(t *testing.T) {
	for _, mode := range []string{domain.SubmitModeHold, domain.SubmitModeImmediate} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var live fwengine.Engine
			n, realm, caller := fundedReservationNode(t, func(snap fwengine.Snapshot) (fwengine.Engine, error) {
				var err error
				live, err = NewOpenPitEngineBuildFunc()(snap)
				return live, err
			})
			order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindVolume, AmountValue: "0.0000000000000000000000000002", Price: "1000"}
			limit := domain.LimitOrderSize{Scope: domain.ScopeUnderlyingAsset, Asset: order.BaseAsset, Mode: domain.RuleModeReject, MaxQuantity: "1"}
			if _, _, err := n.PutOrderSizeLimit(ctx, node.NewMutationKey(), limit, domain.LimitWriteAdd, domain.MissingAccountReject, caller, domain.MissingAssetCreate); err != nil {
				t.Fatal(err)
			}
			probe := domain.OrderProbe{Account: order.Account, BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset,
				Side: order.Side, AmountKind: order.AmountKind, AmountValue: order.AmountValue, Price: order.Price}
			checkFunds := func() {
				t.Helper()
				quote, base := readReviewBalances(t, live, order)
				if !equalReservation(quote.BalanceResult, "1000000") || !equalReservation(quote.HeldResult, "0") || !equalReservation(base.IncomingResult, "0") {
					t.Fatalf("engine balances: %+v, %+v", quote, base)
				}
			}
			check, err := n.CheckOrder(ctx, probe)
			if err != nil {
				t.Fatal(err)
			}
			checkFunds()
			first, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil || first.Verdict != domain.VerdictReject || len(first.Rejects) != 1 || first.Rejects[0].Code != domain.RejectCodeInvalidFieldValue {
				t.Fatalf("first order: %+v, %v", first, err)
			}
			if check.Passed || check.Verdict != first.Verdict || !reflect.DeepEqual(check.Rejects, first.Rejects) || check.WouldLockPrice != "" {
				t.Errorf("check: %+v, submission: %+v", check, first.Rejects)
			}
			review := domain.LimitOrderSize{Scope: domain.ScopeBroker, Mode: domain.RuleModeReviewWithoutHold, MaxNotional: "0.0000000000000000000000000001"}
			if _, _, err := n.PutOrderSizeLimit(ctx, node.NewMutationKey(), review, domain.LimitWriteAdd, domain.MissingAccountReject, caller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			check, err = n.CheckOrder(ctx, probe)
			if err != nil || !check.Passed || check.Verdict != domain.VerdictReview || check.Held {
				t.Fatalf("check without hold: %+v, %v", check, err)
			}
			checkFunds()
			node.ConfigureLocalOrderAttestor(n, func(_ context.Context, _ node.Node, op node.OrderOperation) (node.OrderAttestor, error) {
				return func(_ domain.Order, decision node.OrderDecision) store.EventAttestor {
					if op.RequestType == domain.AttestationRequestReviewConfirm && (decision.Verdict != domain.VerdictReject || !reflect.DeepEqual(decision.Rejects, first.Rejects)) {
						t.Errorf("attested decision: %+v", decision)
					}
					return func(_ context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
						return domain.EventAttestation{Alg: "none", IssuedAt: "2026-11-19T10:00:00Z", RequestType: op.RequestType, Mode: op.Mode, SignedEnvelope: "proof/" + event.ExternalID.String()}, true, nil
					}
				}, nil
			})
			var waiting node.OrderOutcome
			if mode == domain.SubmitModeImmediate {
				waiting, _, err = n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			} else {
				waiting, err = n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			}
			if err != nil || waiting.Status != domain.OrderStatusAwaitingReview {
				t.Fatalf("review: %+v, %v", waiting, err)
			}
			var out node.OrderOutcome
			var reasons []domain.OrderReject
			if mode == domain.SubmitModeImmediate {
				var result fwengine.ImmediateResult
				out, result, err = n.ConfirmImmediateReview(ctx, node.NewMutationKey(), waiting.ExternalID, caller)
				reasons = result.Rejects
			} else {
				var result fwengine.OrderResult
				out, result, err = n.ConfirmOrderReview(ctx, node.NewMutationKey(), waiting.ExternalID, caller)
				reasons = result.Rejects
			}
			if err != nil || out.Status != domain.OrderStatusAwaitingReview || !reflect.DeepEqual(reasons, first.Rejects) || out.AttestedEvent == nil {
				t.Fatalf("confirmation: %+v, %v, %v", out, reasons, err)
			}
			detail, err := realm.GetOrder(ctx, waiting.ExternalID)
			if err != nil || detail.Order.Status != out.Status || detail.Review == nil || detail.Review.Held || len(detail.Trades) != 0 || len(detail.Events) != 3 {
				t.Fatalf("review state: %+v, %v", detail, err)
			}
			event := detail.Events[2]
			if event.Type != domain.OrderEventPreTradeRejected || event.Attestation == nil || event.Attestation.RequestType != domain.AttestationRequestReviewConfirm ||
				event.ExternalID != out.AttestedEvent.ExternalID || !reflect.DeepEqual(event.Payload.Rejects, first.Rejects) {
				t.Fatalf("rejection event: %+v", event)
			}
			rows, err := n.ListAuditFiltered(ctx, domain.AuditFilter{Actions: []domain.AuditAction{domain.AuditActionConfirmOrderReview}}, 2)
			if err != nil || len(rows) != 1 || rows[0].Verdict != domain.VerdictReject || rows[0].RejectCode != first.Rejects[0].Code {
				t.Fatalf("confirmation audit: %+v, %v", rows, err)
			}
			checkFunds()
		})
	}
}

func TestNodeVolumeRoundingToZeroIsRejected(t *testing.T) {
	for _, immediate := range []bool{false, true} {
		for _, side := range []domain.OrderSide{domain.OrderSideBuy, domain.OrderSideSell} {
			for _, base := range []string{"BTC", "USDT"} {
				t.Run(fmt.Sprintf("%t/%s/%s", immediate, side, base), func(t *testing.T) {
					ctx := t.Context()
					n, realm, caller := fundedReservationNode(t, NewOpenPitEngineBuildFunc())
					order := domain.Order{Account: "my3", BaseAsset: base, QuoteAsset: "USDT", Side: side,
						AmountKind: domain.OrderAmountKindVolume, AmountValue: "0.0000000000000000000000000001", Price: "1000"}
					limit := domain.LimitRate{Scope: domain.ScopeBroker, Mode: domain.RuleModeReject, Window: time.Hour, MaxOrders: 1}
					if _, _, err := n.PutRateLimit(ctx, node.NewMutationKey(), limit, domain.LimitWriteAdd, domain.MissingAccountReject, caller, domain.MissingAssetReject); err != nil {
						t.Fatal(err)
					}
					before, err := n.ListBalances(ctx, order.Account, "")
					if err != nil {
						t.Fatal(err)
					}
					var out node.OrderOutcome
					if immediate {
						out, _, err = n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
					} else {
						out, err = n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
					}
					if err != nil || out.Verdict != domain.VerdictReject || len(out.Rejects) != 1 || out.Rejects[0].Code != domain.RejectCodeInvalidFieldValue {
						t.Fatalf("outcome = %s %+v, %v", out.Verdict, out.Rejects, err)
					}
					detail, err := realm.GetOrder(ctx, out.ExternalID)
					if err != nil || detail.Order.Status != domain.OrderStatusRejected || len(detail.Trades) != 0 || len(detail.Events) != 2 || detail.Events[1].Type != domain.OrderEventPreTradeRejected {
						t.Fatalf("recorded refusal = %+v, %v", detail, err)
					}
					after, err := n.ListBalances(ctx, order.Account, "")
					if err != nil || !reflect.DeepEqual(before, after) {
						t.Fatalf("balances after refusal: %v, %v", after, err)
					}
					order.AmountKind, order.AmountValue = domain.OrderAmountKindQuantity, "1"
					next, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
					if err != nil || next.Verdict != domain.VerdictReject || len(next.Rejects) != 1 || next.Rejects[0].Code != domain.RejectCodeRateLimitExceeded {
						t.Fatalf("attempt after a rounded volume: %v, %v", next.Rejects, err)
					}
				})
			}
		}
	}
}

func TestNodeCancelVolumeReservation(t *testing.T) {
	ctx := context.Background()
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held=%t", held), func(t *testing.T) {
			n, realm, driver, caller := newReservationNode(t, held)
			order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindVolume, AmountValue: "500", Price: "100"}
			out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil || out.Leaves != "5" {
				t.Fatalf("opening leaves = %s, %v", out.Leaves, err)
			}
			cancel := func() error {
				if held {
					_, err := n.CancelOrderReview(ctx, node.NewMutationKey(), out.ExternalID, caller)
					return err
				}
				_, _, err := n.CancelOrder(ctx, node.NewMutationKey(), out.ExternalID, "0", "", caller)
				return err
			}
			quote, ok, err := realm.GetAsset(ctx, order.QuoteAsset)
			if err != nil || !ok {
				t.Fatalf("quote asset = %v, %v", ok, err)
			}
			if err := driver.adapter.RemoveAssetResolverEntry(quote); err != nil {
				t.Fatal(err)
			}
			if err := cancel(); !internalFailureAnswer(err) || !strings.Contains(err.Error(), "unknown asset resolver alias") || len(driver.amounts) != 0 {
				t.Fatalf("unpublished quote = %v, reports %d, want internal before report", err, len(driver.amounts))
			}
			if err := driver.adapter.AddAssetResolverEntry(quote); err != nil {
				t.Fatal(err)
			}
			if err := cancel(); err != nil || len(driver.amounts) != 1 || !driver.amounts[0].IsVolume() || !equalReservation(driver.amounts[0].MustVolume().String(), "500") {
				t.Fatalf("cancellation = %v, sent %v, want volume 500", err, driver.amounts)
			}
		})
	}
}

func TestNodeReportLockOrigin(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
		order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
			AmountKind: kind, AmountValue: "5", Price: "1"}
		t.Run(string(kind)+"/rejected", func(t *testing.T) {
			n, _, driver, caller := newReservationNode(t, false)
			large := order
			large.AmountValue = "2000000"
			out, err := n.SubmitOrder(ctx, node.NewMutationKey(), large, domain.MissingAccountReject, caller, nil)
			if err != nil || out.Status != domain.OrderStatusRejected || len(out.Lock) != 0 {
				t.Fatalf("pre-trade reject = %s, lock %x, %v", out.Status, out.Lock, err)
			}
			_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
				Order: out.ExternalID, Force: true, OrderStatus: domain.OrderStatusCancelled,
			}, caller)
			if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "execution report carries no request or stored order lock") || len(driver.amounts) != 0 {
				t.Fatalf("forced cancellation without lock = %v, reports %d, want invalid", err, len(driver.amounts))
			}
		})
		t.Run(string(kind)+"/empty", func(t *testing.T) {
			n, _, driver, caller := newReservationNode(t, false)
			out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
				Order: out.ExternalID, OrderStatus: domain.OrderStatusCancelled, Lock: []byte{},
			}, caller)
			if err != nil || len(driver.amounts) != 1 {
				t.Fatalf("empty caller lock = %v, reports %d, want stored lock", err, len(driver.amounts))
			}
		})
		for _, held := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/held=%t", kind, held), func(t *testing.T) {
				n, realm, driver, caller := newReservationNode(t, held)
				out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
				if err != nil || len(out.Lock) == 0 {
					t.Fatalf("submit = %s, %v", out.Status, err)
				}
				if !held {
					_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
						Order: out.ExternalID, OrderStatus: domain.OrderStatusCancelled, Lock: []byte("bad"),
					}, caller)
					if !errors.Is(err, domain.ErrInvalid) || strings.HasSuffix(err.Error(), ": invalid: invalid") || len(driver.amounts) != 0 {
						t.Fatalf("caller lock = %v, reports %d, want invalid once", err, len(driver.amounts))
					}
				}
				_, err = realm.RecordOrderSettlement(ctx, domain.OrderSettlement{
					Order: out.ExternalID, Account: order.Account, OrderStatus: out.Status, SetLock: true, Lock: []byte("bad"),
				})
				if err != nil {
					t.Fatal(err)
				}
				if held {
					_, err = n.CancelOrderReview(ctx, node.NewMutationKey(), out.ExternalID, caller)
				} else {
					_, _, err = n.CancelOrder(ctx, node.NewMutationKey(), out.ExternalID, "0", "", caller)
				}
				if !internalFailureAnswer(err) || !strings.Contains(err.Error(), out.ExternalID.String()) || !strings.Contains(err.Error(), "unmarshal lock") || len(driver.amounts) != 0 {
					t.Fatalf("stored lock = %v, reports %d, want internal with order id", err, len(driver.amounts))
				}
			})
		}
	}
}

func TestNodeHeldConfirmationLockError(t *testing.T) {
	ctx := context.Background()
	n, realm, driver, caller := newReservationNode(t, true)
	order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "5", Price: "100"}
	waiting, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
	if err != nil || waiting.Status != domain.OrderStatusAwaitingReview {
		t.Fatalf("held order = %s, %v", waiting.Status, err)
	}
	_, err = realm.RecordOrderSettlement(ctx, domain.OrderSettlement{
		Order: waiting.ExternalID, Account: order.Account, OrderStatus: waiting.Status, SetLock: true, Lock: []byte("bad"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = n.ConfirmImmediateReview(ctx, node.NewMutationKey(), waiting.ExternalID, caller)
	if !internalFailureAnswer(err) || strings.Count(err.Error(), waiting.ExternalID.String()) != 1 ||
		!strings.Contains(err.Error(), "held lock") || driver.preTrades != 1 || len(driver.amounts) != 0 {
		t.Fatalf("confirmation = %v, pre-trades %d, reports %d, want held lock error with order id once", err, driver.preTrades, len(driver.amounts))
	}
}

func TestConfirmedOrderMappingErrors(t *testing.T) {
	e := newTestEngine(t)
	for _, held := range []bool{false, true} {
		order := testOrder()
		order.ExternalID = "confirmed-check"
		if held {
			order.Lock = storedExecutionReportLock(t)
		}
		check := func(want string) {
			t.Helper()
			_, err := e.OrderModel(order, fwengine.ReviewFlags{Confirmed: true, AlreadyHeld: held})
			if !internalFailureAnswer(err) || strings.Count(err.Error(), order.ExternalID.String()) != 1 || !strings.Contains(err.Error(), want) {
				t.Errorf("held %t: mapping = %v, want internal error with order id once and %q", held, err, want)
			}
		}
		order.AmountValue = "-1"
		check(`order quantity "-1"`)
		order.AmountValue = testQty
		order.Account = "missing"
		check("unknown account resolver alias")
	}
}

func TestHeldOrderLockValidation(t *testing.T) {
	e := newTestEngine(t)
	order := testOrder()
	order.ExternalID = "held-check"
	check := func(want string) {
		t.Helper()
		_, err := e.OrderModel(order, fwengine.ReviewFlags{Confirmed: true, AlreadyHeld: true})
		if !internalFailureAnswer(err) || strings.Count(err.Error(), "held-check") != 1 || !strings.Contains(err.Error(), want) {
			t.Fatalf("held validation = %v, want order id once and %q", err, want)
		}
	}
	order.Lock = []byte("bad")
	check("held lock: engine: unmarshal lock")
	order.AmountKind = domain.OrderAmountKindVolume
	lock, err := marshalLock(pretrade.NewLock())
	if err != nil {
		t.Fatal(err)
	}
	order.Lock = lock
	check("expected one Spot Funds lock price")
}

func TestReportReservationPrecision(t *testing.T) {
	e := newTestEngine(t)
	order := testOrder()
	order.ExternalID = "precision"
	order.ReservedQuantity = "10"
	lock, err := marshalLock(lockFromPrices(t, "1"))
	if err != nil {
		t.Fatal(err)
	}
	order.Lock = lock
	const dust = "0.0000000000000000000000000001"
	order.AmountKind, order.AmountValue = domain.OrderAmountKindQuantity, "10"
	in := domain.ExecutionReportInput{Account: order.Account, BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset,
		Side: order.Side, OrderStatus: domain.OrderStatusPartiallyFilled, FillQuantity: dust, FillPrice: "1"}
	_, err = e.ExecutionReportModel(in, domain.OrderDetail{Order: order})
	if !internalFailureAnswer(err) || !strings.Contains(err.Error(), "order precision post-fill reservation 9.9999999999999999999999999999") {
		t.Fatalf("quantity precision = %v, want internal with exact remainder", err)
	}

	order.AmountKind, order.AmountValue = domain.OrderAmountKindVolume, dust
	in.OrderStatus, in.FillQuantity, in.FillPrice = domain.OrderStatusCancelled, "", ""
	report, err := e.ExecutionReportModel(in, domain.OrderDetail{Order: order})
	if err != nil {
		t.Fatal(err)
	}
	requireReportAmount(t, report, order.AmountKind, dust)
}

func TestNodeFinalVolumeReservation(t *testing.T) {
	ctx := context.Background()
	for _, path := range []string{"direct", "confirm", "force"} {
		t.Run(path, func(t *testing.T) {
			n, _, driver, caller := newReservationNode(t, path != "direct")
			order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindVolume, AmountValue: "100", Price: "7"}
			var id domain.ExternalID
			if path == "direct" {
				out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
				if err != nil || !equalReservation(out.ReservedQuantity, "14.285714285714285714285714286") {
					t.Fatalf("opening = %s, %v", out.ReservedQuantity, err)
				}
				id = out.ExternalID
				result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
					Order: id, OrderStatus: domain.OrderStatusFilled, FillQuantity: "14", FillPrice: "7", LeavesQuantity: "0",
				}, caller)
				if err != nil || len(result.Blocks) != 0 {
					t.Fatalf("final fill = %v, blocks %v", err, result.Blocks)
				}
			} else {
				order.AmountValue, order.Price = "400", "3"
				out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
				if err != nil || out.Status != domain.OrderStatusAwaitingReview || !equalReservation(out.ReservedQuantity, "133.33333333333333333333333333") {
					t.Fatalf("held = %s %s, %v", out.Status, out.ReservedQuantity, err)
				}
				id = out.ExternalID
				confirm := n.ConfirmImmediateReview
				if path == "force" {
					confirm = n.ForceImmediateReview
				}
				_, result, err := confirm(ctx, node.NewMutationKey(), id, caller)
				if err != nil || len(result.Blocks) != 0 {
					t.Fatalf("held confirmation = %v, blocks %v", err, result.Blocks)
				}
			}
			if len(driver.amounts) != 1 || !driver.amounts[0].IsVolume() || !equalReservation(driver.amounts[0].MustVolume().String(), order.AmountValue) {
				t.Fatalf("sent %v, want volume %s", driver.amounts, order.AmountValue)
			}
			detail, err := n.GetOrder(ctx, id)
			if err != nil || detail.Order.Status != domain.OrderStatusFilled || detail.Order.ReservedQuantity != "0" {
				t.Fatalf("persisted = %s %s, %v, want filled 0", detail.Order.Status, detail.Order.ReservedQuantity, err)
			}
		})
	}
}

func fundMaximum(t *testing.T, n node.Node, caller domain.Caller, asset string) {
	t.Helper()
	_, err := n.ApplyAdjustment(context.Background(), node.NewMutationKey(), "my3", testOrderXID(2), domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: asset, AverageEntryPrice: "1", RealizedPnl: "0",
		Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "79228162514264337593543950335"},
	}, domain.MissingAccountReject, caller, domain.MissingAssetCreate)
	if err != nil {
		t.Fatal(err)
	}
}

func openReservationPair(t *testing.T, n node.Node, caller domain.Caller, order domain.Order) domain.ExternalID {
	t.Helper()
	submit := func(o domain.Order) domain.ExternalID {
		t.Helper()
		out, err := n.SubmitOrder(context.Background(), node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
		if err != nil || out.Status != domain.OrderStatusCommitted {
			t.Fatalf("reserve %s %s at %s = %s, %v", o.AmountKind, o.AmountValue, o.Price, out.Status, err)
		}
		return out.ExternalID
	}
	id := submit(order)
	order.AmountKind, order.AmountValue = domain.OrderAmountKindQuantity, "2"
	submit(order)
	return id
}

func TestNodeQuantityReportAmount(t *testing.T) {
	for _, path := range []string{"partial", "commission", "cancel", "held cancel", "immediate", "force"} {
		t.Run(path, func(t *testing.T) {
			ctx := context.Background()
			n, _, driver, caller := newReservationNode(t, path == "held cancel" || path == "force")
			order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindQuantity, AmountValue: "5", Price: "100"}
			action, want := domain.AuditActionExecutionReport, "5"
			reports := 1
			var out node.OrderOutcome
			var err error
			if path == "immediate" || path == "force" {
				out, _, err = n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			} else {
				out, err = n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			switch path {
			case "partial":
				_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
					Order: out.ExternalID, FillQuantity: "3.5", FillPrice: "100",
					LeavesQuantity: "7", OrderStatus: domain.OrderStatusPartiallyFilled,
				}, caller)
				if err != nil {
					t.Fatal(err)
				}
				want, reports = "1.5", 2
				_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
					Order: out.ExternalID, OrderStatus: domain.OrderStatusCancelled,
				}, caller)
			case "commission":
				_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
					Order: out.ExternalID, OrderStatus: domain.OrderStatusCommitted, LeavesQuantity: "6.500",
					Commission: &domain.Commission{Currency: order.QuoteAsset, Amount: "-0.30"},
				}, caller)
			case "cancel":
				_, _, err = n.CancelOrder(ctx, node.NewMutationKey(), out.ExternalID, "0", "", caller)
			case "held cancel":
				action = domain.AuditActionCancelOrderReview
				_, err = n.CancelOrderReview(ctx, node.NewMutationKey(), out.ExternalID, caller)
			case "force":
				_, _, err = n.ForceImmediateReview(ctx, node.NewMutationKey(), out.ExternalID, caller)
			}
			if err != nil || len(driver.amounts) != reports {
				t.Fatalf("report = %v, amounts %v, want %d reports", err, driver.amounts, reports)
			}
			got := driver.amounts[len(driver.amounts)-1]
			if !got.IsQuantity() || !equalReservation(got.MustQuantity().String(), want) {
				t.Fatalf("sent %v, want quantity %s", got, want)
			}
			rows, err := n.ListAuditFiltered(ctx, domain.AuditFilter{Actions: []domain.AuditAction{action}}, 1)
			if err != nil || len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "reservedAmountBefore="+want+" reservedAmountKind=quantity") {
				t.Fatalf("audit = %+v, %v, want quantity %s", rows, err, want)
			}
		})
	}
}

func TestNodeQuantityExactRemainder(t *testing.T) {
	for _, tc := range []struct{ opening, fill, want string }{
		{"9", "1.0000000000000000000000000000", "8"},
		{"8", "0.0100000000000000000000000000", "7.99"},
		{"8", "0.01", "7.99"},
	} {
		t.Run(tc.fill, func(t *testing.T) {
			ctx := context.Background()
			n, _, _, caller := newReservationNode(t, false)
			order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindQuantity, AmountValue: tc.opening, Price: "1"}
			id := openReservationPair(t, n, caller, order)
			result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
				Order: id, OrderStatus: domain.OrderStatusPartiallyFilled, FillQuantity: tc.fill, FillPrice: "1", LeavesQuantity: tc.want,
			}, caller)
			if err != nil || len(result.Blocks) != 0 {
				t.Fatalf("exact fill = %v, blocks %v", err, result.Blocks)
			}
			detail, err := n.GetOrder(ctx, id)
			if err != nil || !equalReservation(detail.Order.ReservedQuantity, tc.want) {
				t.Fatalf("stored reserve = %s, %v, want %s", detail.Order.ReservedQuantity, err, tc.want)
			}
		})
	}
}

func TestNodeQuantityRoundingRefused(t *testing.T) {
	ctx := context.Background()
	n, _, driver, caller := newReservationNode(t, false)
	const large = "8000000000000000000000000000"
	order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: large, Price: "0.5"}
	fundMaximum(t, n, caller, order.QuoteAsset)
	id := openReservationPair(t, n, caller, order)
	// Five rounded base debits would consume the neighbour's entire quote hold.
	_, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
		Order: id, OrderStatus: domain.OrderStatusPartiallyFilled, FillQuantity: "0.4", FillPrice: "0.5", LeavesQuantity: "1",
	}, caller)
	const remainder = "7999999999999999999999999999.6"
	if !internalFailureAnswer(err) || len(driver.amounts) != 0 {
		t.Fatalf("first fractional fill = %v, reports %d, want refusal before settlement", err, len(driver.amounts))
	}
	if !strings.Contains(err.Error(), "post-fill reservation "+remainder) ||
		strings.Count(err.Error(), remainder) != 1 || strings.Contains(err.Error(), "order quantity") {
		t.Fatalf("first fractional fill = %v, want post-fill reservation %s once without order quantity", err, remainder)
	}
	detail, err := n.GetOrder(ctx, id)
	if err != nil || len(detail.Trades) != 0 || !equalReservation(detail.Order.ReservedQuantity, large) {
		t.Fatalf("refused fill left %d trades, reserve %s, %v", len(detail.Trades), detail.Order.ReservedQuantity, err)
	}
	_, _, err = n.CancelOrder(ctx, node.NewMutationKey(), id, "0", "", caller)
	if err != nil || len(driver.amounts) != 1 || !driver.amounts[0].IsQuantity() || !equalReservation(driver.amounts[0].MustQuantity().String(), large) {
		t.Fatalf("cancel = %v, sent %v, want quantity %s", err, driver.amounts, large)
	}
	quote, base := readReviewBalances(t, driver.adapter, order)
	if !equalReservation(quote.HeldResult, "1") || !equalReservation(base.IncomingResult, "2") {
		t.Fatalf("neighbour held/incoming = %s/%s, want 1/2", quote.HeldResult, base.IncomingResult)
	}
}

func FuzzNodeReservationSequences(f *testing.F) {
	for _, volume := range []bool{false, true} {
		f.Add(volume, false, byte(1), []byte{2, 9, 0, 17})
		f.Add(volume, true, byte(2), []byte{0, 1, 128, 3})
	}
	f.Add(true, false, byte(129), []byte{255, 0, 7})
	f.Add(true, false, byte(194), []byte{255, 0, 17, 83})
	f.Fuzz(func(t *testing.T, volume, large bool, scenario byte, data []byte) {
		if len(data) == 0 {
			return
		}
		ctx := context.Background()
		n, _, driver, caller := newReservationNode(t, false)
		order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
			AmountKind: domain.OrderAmountKindQuantity, AmountValue: "100", Price: "2"}
		if volume {
			order.AmountKind = domain.OrderAmountKindVolume
		}
		rounding := volume && !large && scenario >= 128
		if rounding {
			// Keep spends and remainders exact at scale 28 while the base
			// projection can round at either lock.
			order.AmountValue, order.Price = "7.2", "3"
			if scenario >= 192 {
				order.Price = "0.4"
			}
		}
		if large {
			fundMaximum(t, n, caller, order.QuoteAsset)
			order.AmountValue = "79228162514264337593543950300"
			order.Price = "1"
		}
		id := openReservationPair(t, n, caller, order)
		parse := func(value string) decimal.Decimal {
			t.Helper()
			d, err := domain.ParseOpenQuantity(value)
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		remaining := parse(order.AmountValue)
		lock := parse(order.Price)
		steps := min(len(data), 4)
		feeAt := int(scenario) % (steps + 1)
		for i := 0; i <= steps+1; i++ {
			in := domain.ExecutionReportInput{Order: id}
			next := remaining
			refuse, backwards := false, false
			fee := &domain.Commission{Currency: order.QuoteAsset, Amount: "1"}
			switch i {
			case steps + 1:
				in.OrderStatus = domain.OrderStatusCancelled
				next = decimal.Zero
				if feeAt != 0 {
					in.Commission = fee
				}
			case feeAt:
				// After a fill committed moves the order back, so the fee
				// waits for the terminal report.
				in.OrderStatus = domain.OrderStatusCommitted
				in.Commission = fee
				backwards = i != 0
			default:
				b := data[0]
				data = data[1:]
				in.OrderStatus, in.LeavesQuantity = domain.OrderStatusPartiallyFilled, "7"
				in.FillQuantity, in.FillPrice = strconv.Itoa(1+int(b%5)), "1"
				if rounding {
					in.FillQuantity = "1"
					in.FillPrice = decimal.New(int64(b), -3).Add(decimal.New(1, -28)).String()
					if i == 0 && b == 255 {
						in.FillPrice = "4.0308734994294264962582419866"
					}
				} else if large && b >= 128 {
					// Leave room for three further fills of at most 15.
					in.FillQuantity = remaining.Sub(parse(strconv.Itoa(64 + int(b%64)))).String()
					large = false
				} else if b%4 == 0 && (!large || !volume) {
					in.FillQuantity = "0.4"
					refuse = large
				} else if !large {
					in.FillPrice = strconv.Itoa(1 + int(b%3))
				}
				spend := parse(in.FillQuantity)
				if volume {
					spend = spend.Mul(parse(in.FillPrice))
				}
				next = remaining.Sub(spend)
			}
			count := len(driver.amounts)
			result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), in, caller)
			if backwards {
				if !errors.Is(err, domain.ErrConflict) || len(driver.amounts) != count {
					t.Fatalf("step %d: backward report = %v, sent %v", i, err, driver.amounts[count:])
				}
			} else if refuse {
				if !internalFailureAnswer(err) || !strings.Contains(err.Error(), "post-fill reservation") || len(driver.amounts) != count {
					t.Fatalf("step %d: inexact fill = %v, sent %v", i, err, driver.amounts[count:])
				}
			} else {
				if err != nil || len(result.Blocks) != 0 || len(driver.amounts) != count+1 {
					t.Fatalf("step %d: report = %v, blocks %v, amounts %v", i, err, result.Blocks, driver.amounts)
				}
				got := driver.amounts[count]
				if rounding {
					limit := remaining.Add(decimal.New(5, -29))
					if !got.IsVolume() || got.MustVolume().Decimal().GreaterThan(limit) {
						t.Fatalf("step %d: sent %v, want volume at most %s", i, got, limit)
					}
				} else if volume && (!got.IsVolume() || !equalReservation(got.MustVolume().String(), remaining.String())) ||
					!volume && (!got.IsQuantity() || !equalReservation(got.MustQuantity().String(), remaining.String())) {
					t.Fatalf("step %d: sent %v, want %s %s", i, got, order.AmountKind, remaining)
				}
				remaining = next
			}
			if rounding {
				continue
			}
			reserved := remaining
			if volume && order.Price == "2" {
				reserved = remaining.Mul(parse("0.5"))
			}
			detail, err := n.GetOrder(ctx, id)
			if err != nil || !equalReservation(detail.Order.ReservedQuantity, reserved.String()) {
				t.Fatalf("step %d: stored %s, %v, want %s", i, detail.Order.ReservedQuantity, err, reserved)
			}
			quote, base := readReviewBalances(t, driver.adapter, order)
			incoming := reserved.Add(parse("2"))
			held := incoming.Mul(lock)
			if !equalReservation(quote.HeldResult, held.String()) || !equalReservation(base.IncomingResult, incoming.String()) {
				t.Fatalf("step %d: held/incoming %s/%s, want %s/%s including neighbour", i, quote.HeldResult, base.IncomingResult, held, incoming)
			}
		}
	})
}

func TestNodeBlockedImmediateReservation(t *testing.T) {
	ctx := context.Background()
	n, _, driver, caller := newReservationNode(t, false)
	order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindVolume, AmountValue: "400", Price: "3"}
	fundMaximum(t, n, caller, order.BaseAsset)
	out, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
	if err != nil || len(result.Blocks) == 0 || len(driver.amounts) != 1 {
		t.Fatalf("blocked immediate = %v, blocks %v, reports %d", err, result.Blocks, len(driver.amounts))
	}
	const want = "133.33333333333333333333333333"
	after, err := n.GetOrder(ctx, out.ExternalID)
	if err != nil || !equalReservation(after.Order.ReservedQuantity, want) {
		t.Fatalf("blocked immediate reserve = %s, %v, want %s", after.Order.ReservedQuantity, err, want)
	}
	base, ok, err := n.GetBalance(ctx, order.Account, order.BaseAsset)
	if err != nil || !ok || !equalReservation(base.Incoming, want) {
		t.Fatalf("blocked immediate incoming = %s, %v, want %s", base.Incoming, err, want)
	}
	// The quote debit settles before the base credit overflows. The
	// terminal release clears the last 1e-26 still held in quote.
	quote, ok, err := n.GetBalance(ctx, order.Account, order.QuoteAsset)
	if err != nil || !ok || !equalReservation(quote.Held, "0") || !equalReservation(quote.Available, "999600") {
		t.Fatalf("blocked immediate available/held = %s/%s, %v, want 999600/0", quote.Available, quote.Held, err)
	}
}

func TestNodeTerminalReservation(t *testing.T) {
	ctx := context.Background()
	n, _, driver, caller := newReservationNode(t, false)
	order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindVolume, AmountValue: "5", Price: "0.5"}
	fundMaximum(t, n, caller, order.QuoteAsset)
	out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
	if err != nil || out.Status != domain.OrderStatusCommitted || !equalReservation(out.ReservedQuantity, "10") {
		t.Fatalf("opening = %s %s, %v", out.Status, out.ReservedQuantity, err)
	}
	// Quote credit overflows. Only the release settles.
	in := domain.ExecutionReportInput{Order: out.ExternalID, OrderStatus: domain.OrderStatusFilled,
		FillQuantity: "1.0000000000000000000000000001", FillPrice: "-4", LeavesQuantity: "0"}
	result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), in, caller)
	if err != nil || len(result.Blocks) == 0 || len(driver.amounts) != 1 {
		t.Fatalf("representable blocked fill = %v, blocks %v, reports %d", err, result.Blocks, len(driver.amounts))
	}
	after, err := n.GetOrder(ctx, out.ExternalID)
	const rounded = "8.000000000000000000000000001"
	if err != nil || !equalReservation(after.Order.ReservedQuantity, rounded) {
		t.Fatalf("release-only reserve = %s, %v, want %s", after.Order.ReservedQuantity, err, rounded)
	}
}

func TestVolumeReportOverfill(t *testing.T) {
	for _, tc := range []struct {
		budget, lock, stored, before, price, qty string
		over                                     bool
	}{
		{"600", "100", "5", "500", "80", "6", false},
		{"600", "100", "5", "500", "-130", "4", true},
		{"600", "100", "5", "500", "0", "9", false},
		{"600", "100", "5", "500", "125", "4", false},
		{"600", "100", "5", "500", "79228162514264337593543950335", "2", true},
		{"1", "3", "0.3333333333333333333333333333", "1", "1", "1", false},
	} {
		t.Run(tc.price, func(t *testing.T) {
			ctx := context.Background()
			n, realm, _, caller := newReservationNode(t, false)
			out, err := n.SubmitOrder(ctx, node.NewMutationKey(), domain.Order{
				Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindVolume, AmountValue: tc.budget, Price: tc.lock,
			}, domain.MissingAccountReject, caller, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = realm.RecordOrderSettlement(ctx, domain.OrderSettlement{
				Account: out.Account, Order: out.ExternalID, OrderStatus: out.Status, ReservedQuantity: tc.stored,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
				Order: out.ExternalID, FillQuantity: tc.qty, FillPrice: tc.price,
				LeavesQuantity: "3", OrderStatus: domain.OrderStatusPartiallyFilled,
			}, caller)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := n.ListAuditFiltered(ctx, domain.AuditFilter{Actions: []domain.AuditAction{domain.AuditActionExecutionReport}}, 10)
			if err != nil || len(rows) != 1 {
				t.Fatalf("audit: %v, %v", rows, err)
			}
			line := rows[0].Detail.Text
			if !strings.Contains(line, "reservedAmountBefore="+tc.before+" reservedAmountKind=volume") ||
				strings.Contains(line, "overfill=true") != tc.over || strings.Contains(line, "preReportReserveQty="+tc.stored) != tc.over {
				t.Fatalf("audit %q, want volume %s, overfill %t", line, tc.before, tc.over)
			}
		})
	}
}

func TestNodeVolumeReservation(t *testing.T) {
	const dust = "0.0000000000000000000000000001"
	for _, test := range []struct{ name, budget, price, opening string }{
		{"cap", "500", "100", "5"},
		{"zero spend", "500", "100", "5"},
		{"rounded spend", "500", "100", "5"},
		{"dust", "1", "10", "0.1"},
		{"precision", "7.2", "0.4", "18"},
		{"replay", "3", "3", "1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			n, realm, driver, caller := newReservationNode(t, false)
			order := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindVolume, AmountValue: test.budget, Price: test.price}
			out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil || out.Status != domain.OrderStatusCommitted || !equalReservation(out.ReservedQuantity, test.opening) {
				t.Fatalf("opening = %s %s, %v", out.Status, out.ReservedQuantity, err)
			}
			check := func(want string) {
				t.Helper()
				d, err := n.GetOrder(ctx, out.ExternalID)
				if err != nil || !equalReservation(d.Order.ReservedQuantity, want) {
					t.Fatalf("stored reserve = %s, %v, want %s", d.Order.ReservedQuantity, err, want)
				}
			}
			apply := func(qty, px, before, stored string, force bool) {
				t.Helper()
				in := domain.ExecutionReportInput{Order: out.ExternalID, OrderStatus: domain.OrderStatusCancelled, Force: force}
				if qty != "" {
					in.OrderStatus, in.FillQuantity, in.FillPrice, in.LeavesQuantity = domain.OrderStatusPartiallyFilled, qty, px, "7"
				}
				count := len(driver.amounts)
				result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), in, caller)
				if err != nil || len(result.Blocks) != 0 || len(driver.amounts) != count+1 {
					t.Fatalf("report: %v, blocks %v, amounts %v", err, result.Blocks, driver.amounts)
				}
				if got := driver.amounts[count]; !got.IsVolume() || !equalReservation(got.MustVolume().String(), before) {
					t.Fatalf("sent %v, want volume %s", got, before)
				}
				check(stored)
			}
			switch test.name {
			case "zero spend":
				apply("1", "0", "500", "5", false)
				apply("", "", "500", "0", false)
			case "rounded spend":
				apply("1", dust, "500", "0", false)
				apply("", "", "0", "0", false)
			case "cap":
				apply("2", "80", "500", "3.4", false)
				// Reduce only the recorded upper bound before the next fill.
				_, err := realm.RecordOrderSettlement(ctx, domain.OrderSettlement{
					Account: order.Account, Order: out.ExternalID, OrderStatus: domain.OrderStatusPartiallyFilled, ReservedQuantity: "3",
				})
				if err != nil {
					t.Fatal(err)
				}
				check("3")
				apply("1", "70", "300", "2.3", false)
				apply("1", "90", "230", "1.4", false)
				apply("", "", "140", "0", false)
			case "replay":
				// Multiplying the rounded base by three would lose one ulp.
				apply("1", "2", "3", "0.3333333333333333333333333333", false)
				apply("", "", "1", "0", false)
			case "dust":
				apply("0.9999999999999999999999999999", "1", "1", "0", false)
				apply("", "", "0", "0", false)
				next, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
				if err != nil || next.Status != domain.OrderStatusCommitted {
					t.Fatalf("neighbour: %v, %v", next.Status, err)
				}
				apply("", "", "0", "0", true)
				balance, ok, err := n.GetBalance(ctx, order.Account, order.QuoteAsset)
				if err != nil || !ok || !equalReservation(balance.Held, "1.0000000000000000000000000001") {
					t.Fatalf("neighbour plus dust held = %s, %v", balance.Held, err)
				}
			case "precision":
				const remaining = "7.922816251426433759354395034"
				apply("1", "4.0308734994294264962582419866", "7.2", remaining, false)
				apply("1", dust, "3.1691265005705735037417580134", remaining, false)
				apply("", "", "3.1691265005705735037417580133", "0", false)
			}
		})
	}
}

func TestHeldVolumeProjectionBeforeTrading(t *testing.T) {
	ctx := context.Background()
	n, realm, driver, caller := newReservationNode(t, true)
	o := domain.Order{Account: "my3", BaseAsset: "BTC", QuoteAsset: "USDT", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindVolume, AmountValue: "500", Price: "100"}
	waiting, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
	if err != nil || waiting.Status != domain.OrderStatusAwaitingReview || waiting.ReservedQuantity != "5" {
		t.Fatalf("held review = %s %s, %v", waiting.Status, waiting.ReservedQuantity, err)
	}
	lock, err := marshalLock(lockFromPrices(t, "0.0000000000000000000000000001"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = realm.RecordOrderSettlement(ctx, domain.OrderSettlement{Order: waiting.ExternalID, Account: o.Account,
		OrderStatus: waiting.Status, SetLock: true, Lock: lock})
	if err != nil {
		t.Fatal(err)
	}
	driver.preTrades = 0
	for _, confirm := range []func(context.Context, node.MutationKey, domain.ExternalID, domain.Caller) (node.OrderOutcome, fwengine.ImmediateResult, error){
		n.ConfirmImmediateReview, n.ForceImmediateReview,
	} {
		_, _, err := confirm(ctx, node.NewMutationKey(), waiting.ExternalID, caller)
		if !internalFailureAnswer(err) || !strings.Contains(err.Error(), "project reserved budget") || driver.preTrades != 0 || len(driver.amounts) != 0 {
			t.Errorf("held projection = %v, pre-trades %d, reports %d", err, driver.preTrades, len(driver.amounts))
		}
	}
}

func TestSubmitImmediate_SellCarriesReservationBaseBalance(t *testing.T) {
	ctx := context.Background()
	n, _, caller := fundedReservationNode(t, NewOpenPitEngineBuildFunc())
	accountID := domain.AccountID("my3")
	buy := domain.Order{
		Account:     accountID,
		BaseAsset:   "BTC",
		QuoteAsset:  "USDT",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "1",
		Price:       "73406.8115",
	}
	if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("buy SubmitImmediate: %v result=%+v", err, result)
	}

	sell := buy
	sell.Side = domain.OrderSideSell
	sell.Price = "54268.522"
	_, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), sell, domain.MissingAccountCreate, caller, nil)
	if err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("sell SubmitImmediate: %v result=%+v", err, result)
	}
	balance, ok, err := n.GetBalance(ctx, accountID, "BTC")
	if err != nil || !ok {
		t.Fatalf("GetBalance BTC: ok=%v err=%v", ok, err)
	}
	if balance.Available != "0" || balance.Held != "0" || balance.Incoming != "0" {
		t.Fatalf("BTC balance = %+v, want no open position", balance)
	}
	if balance.AverageEntryPrice != "" {
		t.Fatalf("BTC average entry price = %q, want empty", balance.AverageEntryPrice)
	}
	if balance.RealizedPnl != "-19138.2895" {
		t.Fatalf("BTC realized PnL = %q, want -19138.2895", balance.RealizedPnl)
	}
}

func TestSubmitImmediate_OpeningFillDoesNotEmitNoopAccountPnl(t *testing.T) {
	acct := account(testAccount)
	acct.Currency = testQuote
	acct.EffectiveCurrency = testQuote
	acct.Pnl = "7.25"
	engine, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
		Balances: []domain.Balance{{
			Account: domain.AccountID(testAccount), Asset: testQuote,
			Available: testQuoteFund,
		}},
	})
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	e := engine.(*openPitEngine)
	t.Cleanup(e.Stop)

	res, err := materializeImmediateResult(e, testOrder())
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if res.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitImmediate rejected: %+v", res.Rejects)
	}
	if res.AccountPnl != "" || res.AccountPnlHaltReason != "" {
		t.Fatalf(
			"account pnl outcome = (%q, %q), want no opening-fill P&L outcome",
			res.AccountPnl,
			res.AccountPnlHaltReason,
		)
	}
}

// TestApplyExecutionReport_SettlesFillNoBlock drives a fill end to end through
// the real engine. Missing the reservation or final flag blocks settlement.
func TestApplyExecutionReport_SettlesFillNoBlock(t *testing.T) {
	e := newTestEngine(t)

	submitted, err := materializeOrderResult(e, testOrder())
	if err != nil || submitted.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitOrder: %v accepted=%v", err, (submitted.Verdict == domain.VerdictAccept))
	}

	// A full fill of the 5-unit order at the reservation's settlement lock price
	// nets the held quote to zero: leaves is 0 and the fill is final.
	result, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset:      testBase,
		QuoteAsset:     testQuote,
		FillQuantity:   testQty,
		FillPrice:      submitted.SettlementLockPrice,
		LeavesQuantity: "0",
		LockPrice:      submitted.SettlementLockPrice,
		Lock:           submitted.Lock,
		Account:        domain.AccountID(testAccount),
		Side:           domain.OrderSideBuy,
		OrderStatus:    domain.OrderStatusFilled,
	}, testQty)
	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(result.Blocks) != 0 {
		t.Fatalf("fill must not block the account, got blocks=%+v", result.Blocks)
	}
	// Both spot legs settle: the base (AAPL) and the quote (USD).
	outcomes := map[string]domain.AdjustmentOutcomeAccepted{}
	for _, o := range result.Outcomes {
		outcomes[o.Asset] = o.Outcome
	}
	if _, ok := outcomes[testBase]; !ok {
		t.Fatalf("want outcomes for %s and %s, got %+v", testBase, testQuote, result.Outcomes)
	}
	if _, ok := outcomes[testQuote]; !ok {
		t.Fatalf("want outcomes for %s and %s, got %+v", testBase, testQuote, result.Outcomes)
	}
	if base := outcomes[testBase]; base.BalanceDelta != testQty || base.BalanceResult != testQty {
		t.Fatalf("base outcome = %+v, want balance +%s result %s", base, testQty, testQty)
	}
	if quote := outcomes[testQuote]; quote.BalanceDelta != "" ||
		quote.HeldDelta != "-500" || quote.HeldResult != "0" {
		t.Fatalf("quote outcome = %+v, want held-only release without balance double count", quote)
	}
}

// TestApplyExecutionReport_UsesSeededRealizedPnlFromSDK reproduces a complete
// position close. Officer seeds average price and realized PnL into OpenPit,
// forwards the fill, and exposes the SDK outcome unchanged. Commission mapping
// is covered independently so this test does not assume how SDK versions assign
// fees to PnL.
func TestApplyExecutionReport_UsesSeededRealizedPnlFromSDK(t *testing.T) {
	acct := account(testAccount)
	acct.Currency = testQuote
	engine, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
		Balances: []domain.Balance{
			{
				Account: domain.AccountID(testAccount), Asset: testBase,
				Available: "1", AverageEntryPrice: "99000", RealizedPnl: "7",
			},
			{
				Account: domain.AccountID(testAccount), Asset: testQuote,
				Available: "1000000", RealizedPnl: "0",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	e := engine.(*openPitEngine)
	t.Cleanup(e.Stop)

	order := domain.Order{
		Account: domain.AccountID(testAccount), BaseAsset: testBase, QuoteAsset: testQuote,
		Side: domain.OrderSideSell, AmountKind: domain.OrderAmountKindQuantity,
		AmountValue: "1", Price: "50000",
	}
	submitted, err := materializeOrderResult(e, order)
	if err != nil || submitted.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitOrder: %v accepted=%v rejects=%+v", err, (submitted.Verdict == domain.VerdictAccept), submitted.Rejects)
	}

	result, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset: testBase, QuoteAsset: testQuote,
		FillQuantity: "1", FillPrice: "50000", LeavesQuantity: "0",
		LockPrice: submitted.SettlementLockPrice,
		Lock:      submitted.Lock,
		Account:   domain.AccountID(testAccount), Side: domain.OrderSideSell,
		OrderStatus: domain.OrderStatusFilled,
	}, "1")
	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	var base *domain.AdjustmentOutcomeAccepted
	for i := range result.Outcomes {
		if result.Outcomes[i].Asset == testBase {
			base = &result.Outcomes[i].Outcome
			break
		}
	}
	if base == nil {
		t.Fatalf("base outcome missing: %+v", result.Outcomes)
	}
	if base.RealizedPnlDelta != "-49000" || base.RealizedPnlResult != "-48993" {
		t.Fatalf("base PnL outcome = %+v, want SDK delta -49000 absolute -48993", base)
	}
}

func TestOpenPitEngineBuilder_SeedsAccountPnlWithoutPnlBounds(t *testing.T) {
	acct := account(testAccount)
	acct.Currency = testQuote
	acct.EffectiveCurrency = testQuote
	acct.Pnl = "7.25"
	eng, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
	})
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	eng.Stop()
}

func TestOpenPitEngineBuilder_PersistedPnlKeepsBoundsClear(t *testing.T) {
	acct := account(testAccount)
	acct.Currency = testQuote
	acct.Pnl = "5"
	limits := []domain.LimitSpotFundsPnlBounds{{Mode: domain.RuleModeReject,
		Axis:       domain.SpotFundsPnlAxisRealized,
		Scope:      domain.ScopeAccount,
		Account:    testAccount,
		Currency:   testQuote,
		LowerBound: "-3",
	}}
	built, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{
		SpotFundsLimitMode:       domain.SpotFundsLimitModeEnforce,
		Assets:                   testAssets(),
		Accounts:                 []domain.Account{acct},
		SpotFundsPnlBoundsLimits: limits,
	})
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	eng := built.(*openPitEngine)
	t.Cleanup(eng.Stop)
	if blocks := eng.SeedAccountBlocks(); len(blocks) != 0 {
		t.Fatalf("seed blocks = %+v, want persisted +5 to stay clear of -3", blocks)
	}
	result, err := eng.ConfigurePolicy(
		context.Background(),
		domain.PolicySpotFundsPnlBoundsKillSwitch,
		fwengine.LimitSet{SpotFundsPnlBoundsLimits: limits},
	)
	if err != nil {
		t.Fatalf("ConfigurePolicy unchanged after restart: %v", err)
	}
	if len(result.AccountBlocks) != 0 {
		t.Fatalf("unchanged restart config blocks = %+v, want none", result.AccountBlocks)
	}
}

func TestSpotFundsAccountPnlSeeds_RestoresHaltedAccountPnl(t *testing.T) {
	acct := account(testAccount)
	acct.Currency = testQuote
	acct.EffectiveCurrency = testQuote
	acct.Pnl = "not-a-number"
	acct.PnlHaltReason = domain.PnlHaltReasonMissingFx
	seeds, err := spotFundsAccountPnlSeeds(
		[]domain.Account{acct, {Code: "no-override"}},
		testResolver(testAccount, "no-override"),
	)
	if err != nil {
		t.Fatalf("spotFundsAccountPnlSeeds: %v", err)
	}
	if len(seeds) != 1 {
		t.Fatalf("seed count = %d, want 1 halted database state", len(seeds))
	}
	reason, halted := seeds[0].state.HaltReason()
	if !halted || reason != model.PnlHaltReasonMissingFx {
		t.Fatalf("seed state = (%v, %v), want restored missing-fx halt", reason, halted)
	}
	if seeds[0].account.Handle() != 1 {
		t.Fatalf("seed account = %d, want %d", seeds[0].account.Handle(), 1)
	}
}

func TestSpotFundsAccountPnlSeeds_RestoresPersistedNumericAccountPnl(t *testing.T) {
	acct := account(testAccount)
	acct.Pnl = "7.25"
	seeds, err := spotFundsAccountPnlSeeds(
		[]domain.Account{acct}, testResolver(testAccount),
	)
	if err != nil {
		t.Fatalf("spotFundsAccountPnlSeeds: %v", err)
	}
	if len(seeds) != 1 {
		t.Fatalf("seed count = %d, want one authoritative seed", len(seeds))
	}
	amount, ok := seeds[0].state.Value()
	if !ok || amount.String() != "7.25" {
		t.Fatalf("seed state = %+v, want persisted 7.25", seeds[0].state)
	}
}

func TestApplyExecutionReport_NoTradeFinalReleasesStoredLeaves(t *testing.T) {
	e := newTestEngine(t)

	submitted, err := materializeOrderResult(e, testOrder())
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if submitted.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitOrder rejected: %+v", submitted.Rejects)
	}

	result, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset:      testBase,
		QuoteAsset:     testQuote,
		LeavesQuantity: "0",
		Lock:           submitted.Lock,
		Account:        domain.AccountID(testAccount),
		Side:           domain.OrderSideBuy,
		OrderStatus:    domain.OrderStatusCancelled,
	}, testQty)
	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(result.Blocks) != 0 {
		t.Fatalf("cancel must not block the account, got blocks=%+v", result.Blocks)
	}

	outcomes := map[string]domain.AdjustmentOutcomeAccepted{}
	for _, outcome := range result.Outcomes {
		outcomes[outcome.Asset] = outcome.Outcome
	}
	base := outcomes[testBase]
	if base.IncomingDelta != "" && base.IncomingDelta != "-"+testQty {
		t.Fatalf("base incoming delta = %q, want empty or -%s", base.IncomingDelta, testQty)
	}
	quote := outcomes[testQuote]
	if quote.BalanceDelta != "500" || quote.HeldDelta != "-500" {
		t.Fatalf("quote outcome = %+v, want available +500 held -500", quote)
	}
}

// Raw leaves presence remains an intake rule. Native mapping derives terminal
// release from the reservation supplied by the node.

func newTestEngineWithSpotFundsPnlBounds(t *testing.T) *openPitEngine {
	t.Helper()
	acct := account(testAccount)
	acct.Currency = testQuote
	acct.GroupCode = "desk-a"
	acct.Pnl = "-5"
	snap := fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
		Groups: []domain.AccountGroup{{
			Code:          "desk-a",
			EngineGroupID: 7,
			Currency:      testQuote,
		}},
		Balances: []domain.Balance{
			{
				Account:   domain.AccountID(testAccount),
				Asset:     testQuote,
				Available: "2000",
			},
			{
				Account:   domain.AccountID(testAccount),
				Asset:     testBase,
				Available: "10",
			},
		},
		SpotFundsPnlBoundsLimits: []domain.LimitSpotFundsPnlBounds{
			{Mode: domain.RuleModeReject,
				Axis:       domain.SpotFundsPnlAxisRealized,
				Scope:      domain.ScopeGlobal,
				Currency:   testQuote,
				LowerBound: "-1000000",
			},
			{Mode: domain.RuleModeReject,
				Axis:         domain.SpotFundsPnlAxisRealized,
				Scope:        domain.ScopeAccountGroup,
				AccountGroup: "desk-a",
				Currency:     testQuote,
				LowerBound:   "-1000000",
			},
			{Mode: domain.RuleModeReject,
				Axis:       domain.SpotFundsPnlAxisRealized,
				Scope:      domain.ScopeAccount,
				Account:    domain.AccountID(testAccount),
				Currency:   testQuote,
				LowerBound: "-6",
			},
		},
	}
	engine, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	adapter := engine.(*openPitEngine)
	t.Cleanup(adapter.Stop)
	return adapter
}

func TestSpotFundsPnlBoundsBuildConfiguresBasePolicyAndAccountPnl(t *testing.T) {
	e := newTestEngineWithSpotFundsPnlBounds(t)

	if _, ok := e.registered[nameSpotFunds]; !ok || len(e.registered) != 1 {
		t.Fatalf("registered policies = %+v, want only %s", e.registered, nameSpotFunds)
	}
	if err := e.sink.Push(marketdata.QuoteUpdate{
		Base: testMarketDataAssetID(testBase), Quote: testMarketDataAssetID(testQuote), Mark: "100",
	}); err != nil {
		t.Fatalf("Push quote: %v", err)
	}
	market := testOrder()
	market.Price = ""
	market.AmountValue = "1"
	if result, err := materializeOrderResult(e, market); err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("market SubmitOrder: err=%v result=%+v", err, result)
	}

	feeOrder := testOrder()
	feeOrder.AmountValue = "1"
	submitted, err := materializeOrderResult(e, feeOrder)
	if err != nil {
		t.Fatalf("SubmitOrder fee order: %v", err)
	}
	if submitted.Verdict != domain.VerdictAccept {
		t.Fatalf("fee order rejected before fill: %+v", submitted.Rejects)
	}

	result, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset:      testBase,
		QuoteAsset:     testQuote,
		FillQuantity:   "1",
		FillPrice:      submitted.SettlementLockPrice,
		LeavesQuantity: "0",
		LockPrice:      submitted.SettlementLockPrice,
		Lock:           submitted.Lock,
		Commission:     &domain.Commission{Amount: "2", Currency: testQuote},
		Account:        domain.AccountID(testAccount),
		Side:           domain.OrderSideBuy,
		OrderStatus:    domain.OrderStatusFilled,
	}, "1")
	if err != nil {
		t.Fatalf("ApplyExecutionReport fee order: %v", err)
	}
	if len(result.Blocks) == 0 {
		t.Fatalf("fee fill did not block account; outcomes=%+v", result.Outcomes)
	}
	if result.Blocks[0].Account != domain.AccountID(testAccount) {
		t.Fatalf("block account = %q, want %q", result.Blocks[0].Account, testAccount)
	}
}

func TestConfigurePolicy_SpotFundsPnlBoundsClearsGlobalBarrierOnline(t *testing.T) {
	for _, axis := range []domain.SpotFundsPnlAxis{
		domain.SpotFundsPnlAxisRealized,
		domain.SpotFundsPnlAxisUnrealized,
		domain.SpotFundsPnlAxisTotal,
	} {
		t.Run(string(axis), func(t *testing.T) {
			t.Parallel()
			e := newSpotFundsLimitModeTestEngine(t, domain.SpotFundsLimitModeTrackOnly, domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis: axis, Scope: domain.ScopeGlobal, Currency: testQuote, LowerBound: "-5",
			})
			control := newSpotFundsLimitModeTestEngine(t, domain.SpotFundsLimitModeTrackOnly, domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis: axis, Scope: domain.ScopeGlobal, Currency: testQuote, LowerBound: "-5",
			})
			buy := testOrder()
			buy.AmountValue = "1"
			for _, eng := range []*openPitEngine{e, control} {
				if err := eng.sink.Push(marketdata.QuoteUpdate{
					Base: testMarketDataAssetID(testBase), Quote: testMarketDataAssetID(testQuote), Mark: "100",
				}); err != nil {
					t.Fatalf("Push initial mark: %v", err)
				}
				if result, err := materializeImmediateResult(eng, buy); err != nil || result.Verdict != domain.VerdictAccept || len(result.Blocks) != 0 {
					t.Fatalf("buy at initial mark: err=%v result=%+v", err, result)
				}
			}

			asyncBefore := e.async
			if _, err := e.ConfigurePolicy(context.Background(), axis.Policy(), fwengine.LimitSet{}); err != nil {
				t.Fatalf("ConfigurePolicy clear global barrier: %v", err)
			}
			if e.async != asyncBefore {
				t.Fatal("clearing global barrier replaced engine handle")
			}
			for _, eng := range []*openPitEngine{e, control} {
				if err := eng.sink.Push(marketdata.QuoteUpdate{
					Base: testMarketDataAssetID(testBase), Quote: testMarketDataAssetID(testQuote), Mark: "90",
				}); err != nil {
					t.Fatalf("Push losing mark: %v", err)
				}
			}
			sell := buy
			sell.Side = domain.OrderSideSell
			sell.Price = "90"
			if result, err := materializeImmediateResult(e, sell); err != nil || result.Verdict != domain.VerdictAccept || len(result.Blocks) != 0 {
				t.Fatalf("cleared global barrier still applies: err=%v result=%+v", err, result)
			}
			result, err := materializeImmediateResult(control, sell)
			if err != nil {
				t.Fatalf("sell without clearing global barrier: %v", err)
			}
			if axis == domain.SpotFundsPnlAxisRealized {
				if result.Verdict != domain.VerdictAccept || len(result.Blocks) != 1 {
					t.Fatalf("uncleared realized barrier: result=%+v, want one account block", result)
				}
				block := result.Blocks[0]
				wantDetails := fmt.Sprintf("lower bound breached: realized pnl -10, lower bound -5, currency %q", testQuote)
				if block.Account != domain.AccountID(testAccount) || block.Code != "pnl_kill_switch_triggered" || block.Details != wantDetails {
					t.Fatalf("uncleared realized barrier block = %+v, want realized loss -10 on %q", block, testAccount)
				}
			} else if result.Verdict != domain.VerdictReject || !hasRejectCode(result.Rejects, "pnl_kill_switch_triggered") {
				t.Fatalf("uncleared global barrier: result=%+v, want pnl_kill_switch_triggered", result)
			}
		})
	}
}

func TestConfigurePolicy_SpotFundsPnlBoundsClearsLastBarrierOnline(t *testing.T) {
	e := newTestEngineWithSpotFundsPnlBounds(t)
	ctx := context.Background()

	asyncBefore := e.async
	if _, err := e.ConfigurePolicy(
		ctx,
		domain.PolicySpotFundsPnlBoundsKillSwitch,
		fwengine.LimitSet{},
	); err != nil {
		t.Fatalf("ConfigurePolicy clear spot funds pnl bounds: %v", err)
	}
	if e.async != asyncBefore {
		t.Fatal("ConfigurePolicy replaced engine handle, want online reconfigure")
	}

	feeOrder := testOrder()
	feeOrder.AmountValue = "1"
	submitted, err := materializeOrderResult(e, feeOrder)
	if err != nil {
		t.Fatalf("SubmitOrder fee order: %v", err)
	}
	if submitted.Verdict != domain.VerdictAccept {
		t.Fatalf("fee order rejected before fill: %+v", submitted.Rejects)
	}

	result, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset:      testBase,
		QuoteAsset:     testQuote,
		FillQuantity:   "1",
		FillPrice:      submitted.SettlementLockPrice,
		LeavesQuantity: "0",
		LockPrice:      submitted.SettlementLockPrice,
		Lock:           submitted.Lock,
		Commission:     &domain.Commission{Amount: "2", Currency: testQuote},
		Account:        domain.AccountID(testAccount),
		Side:           domain.OrderSideBuy,
		OrderStatus:    domain.OrderStatusFilled,
	}, "1")
	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(result.Blocks) != 0 {
		t.Fatalf("cleared spot funds bound still blocked fill: %+v", result.Blocks)
	}
}

// newTestEngineGlobalSpotFundsPnlBounds builds a real engine whose SpotFunds P&L
// bounds carry only permissive global and account-group barriers - no
// account-scope barrier. A global or group barrier is enough for the policy to
// accumulate per-account P&L, so an account-scope barrier introduced later at
// runtime observes whatever P&L has already accrued.
func newTestEngineGlobalSpotFundsPnlBounds(t *testing.T) *openPitEngine {
	t.Helper()
	acct := account(testAccount)
	acct.Currency = testQuote
	acct.GroupCode = "desk-a"
	snap := fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
		Groups: []domain.AccountGroup{{
			Code:          "desk-a",
			EngineGroupID: 7,
			Currency:      testQuote,
		}},
		Balances: []domain.Balance{
			{
				Account:   domain.AccountID(testAccount),
				Asset:     testQuote,
				Available: "2000",
			},
			{
				Account:   domain.AccountID(testAccount),
				Asset:     testBase,
				Available: "10",
			},
		},
		SpotFundsPnlBoundsLimits: []domain.LimitSpotFundsPnlBounds{
			{Mode: domain.RuleModeReject,
				Axis:       domain.SpotFundsPnlAxisRealized,
				Scope:      domain.ScopeGlobal,
				Currency:   testQuote,
				LowerBound: "-1000000",
			},
			{Mode: domain.RuleModeReject,
				Axis:         domain.SpotFundsPnlAxisRealized,
				Scope:        domain.ScopeAccountGroup,
				AccountGroup: "desk-a",
				Currency:     testQuote,
				LowerBound:   "-1000000",
			},
		},
	}
	engine, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	adapter := engine.(*openPitEngine)
	t.Cleanup(adapter.Stop)
	return adapter
}

// commitSpotFundsFeeFill runs one buy fill of the base asset carrying a 2 quote
// commission, so the SpotFunds policy accrues -2 of realized account-currency
// P&L. It returns the execution result so a caller can assert the kill-switch
// block state.
func commitSpotFundsFeeFill(t *testing.T, e *openPitEngine) fwengine.ExecutionReportResult {
	t.Helper()
	order := testOrder()
	order.AmountValue = "1"
	submitted, err := materializeOrderResult(e, order)
	if err != nil {
		t.Fatalf("SubmitOrder fee order: %v", err)
	}
	if submitted.Verdict != domain.VerdictAccept {
		t.Fatalf("fee order rejected before fill: %+v", submitted.Rejects)
	}
	result, err := materializeExecutionReport(e, domain.ExecutionReportInput{
		BaseAsset:      testBase,
		QuoteAsset:     testQuote,
		FillQuantity:   "1",
		FillPrice:      submitted.SettlementLockPrice,
		LeavesQuantity: "0",
		LockPrice:      submitted.SettlementLockPrice,
		Lock:           submitted.Lock,
		Commission:     &domain.Commission{Amount: "2", Currency: testQuote},
		Account:        domain.AccountID(testAccount),
		Side:           domain.OrderSideBuy,
		OrderStatus:    domain.OrderStatusFilled,
	}, "1")
	if err != nil {
		t.Fatalf("ApplyExecutionReport fee order: %v", err)
	}
	return result
}

// TestConfigurePolicy_SpotFundsPnlBoundsNewAccountBarrierReportsLivePnlBlock
// proves an account barrier added at runtime observes the account's accumulated
// P&L and returns its newly inserted block rather than silently discarding it.
func TestConfigurePolicy_SpotFundsPnlBoundsNewAccountBarrierReportsLivePnlBlock(t *testing.T) {
	e := newTestEngineGlobalSpotFundsPnlBounds(t)
	ctx := context.Background()

	// The first fill accrues -2 of account P&L under the permissive global/group
	// barriers; nothing breaches yet.
	if first := commitSpotFundsFeeFill(t, e); len(first.Blocks) != 0 {
		t.Fatalf("first fill blocked unexpectedly: %+v", first.Blocks)
	}

	// Introduce an account-scope barrier. It must observe the -2 already
	// accrued and return the newly inserted block with its account identity.
	limits := fwengine.LimitSet{SpotFundsPnlBoundsLimits: []domain.LimitSpotFundsPnlBounds{
		{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeGlobal,
			Currency:   testQuote,
			LowerBound: "-1000000",
		},
		{Mode: domain.RuleModeReject,
			Axis:         domain.SpotFundsPnlAxisRealized,
			Scope:        domain.ScopeAccountGroup,
			AccountGroup: "desk-a",
			Currency:     testQuote,
			LowerBound:   "-1000000",
		},
		{Mode: domain.RuleModeReject,
			Axis:       domain.SpotFundsPnlAxisRealized,
			Scope:      domain.ScopeAccount,
			Account:    domain.AccountID(testAccount),
			Currency:   testQuote,
			LowerBound: "-1",
		},
	}}
	result, err := e.ConfigurePolicy(
		ctx, domain.PolicySpotFundsPnlBoundsKillSwitch, limits,
	)
	if err != nil {
		t.Fatalf("ConfigurePolicy add account barrier: %v", err)
	}
	if len(result.AccountBlocks) != 1 {
		t.Fatalf("configuration blocks = %+v, want one", result.AccountBlocks)
	}
	if result.AccountBlocks[0].Account != domain.AccountID(testAccount) {
		t.Fatalf("block account = %q, want %q", result.AccountBlocks[0].Account, testAccount)
	}
}

// TestSubmitOrder_AcceptCapturesSettlement checks SubmitOrder returns the
// durable lock and the canonical settlement inputs a later report needs.
func TestSubmitOrder_AcceptCapturesSettlement(t *testing.T) {
	e := newTestEngine(t)

	res, err := materializeOrderResult(e, testOrder())
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if res.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitOrder rejected: %+v", res.Rejects)
	}
	if len(res.Lock) == 0 {
		t.Fatal("SubmitOrder: empty serialized lock on accept")
	}
	price, err := LockSettlementPrice(res.Lock, testOrder())
	if err != nil {
		t.Fatal(err)
	}
	if price == "" || res.SettlementLockPrice != price {
		t.Fatalf("settlement lock price = %q, stored price = %q", res.SettlementLockPrice, price)
	}
}

func TestSubmitOrder_DropCopyIgnoresBlocksAndKeepsNegativeAvailable(t *testing.T) {
	acct := blockedAccount(testAccount, "account block")
	acct.Currency = testQuote
	acct.GroupCode = "desk-a"
	eng, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{acct},
		Groups: []domain.AccountGroup{{
			Code: "desk-a", EngineGroupID: 7,
			Blocked: true, BlockReason: "group block",
		}},
	})
	if err != nil {
		t.Fatalf("NewOpenPitEngineBuildFunc: %v", err)
	}
	e := eng.(*openPitEngine)
	t.Cleanup(e.Stop)

	order := testOrder()
	order.DropCopy = true
	result, err := materializeOrderResult(e, order)
	if err != nil {
		t.Fatalf("SubmitOrder(drop copy): %v", err)
	}
	if result.Verdict != domain.VerdictAccept || len(result.Rejects) != 0 {
		t.Fatalf("drop-copy result = %+v, want accepted without rejects", result)
	}
	var quote *domain.AdjustmentOutcomeAccepted
	for i := range result.Outcomes {
		if result.Outcomes[i].Asset == testQuote {
			quote = &result.Outcomes[i].Outcome
			break
		}
	}
	if quote == nil {
		t.Fatalf("quote outcome missing: %+v", result.Outcomes)
	}
	if quote.BalanceResult != "-500" || quote.HeldResult != "500" {
		t.Fatalf(
			"quote outcome = %+v, want available -500 and held 500",
			quote,
		)
	}

	ordinary := testOrder()
	ordinaryResult, err := materializeOrderResult(e, ordinary)
	if err != nil {
		t.Fatalf("SubmitOrder(ordinary): %v", err)
	}
	if (ordinaryResult.Verdict == domain.VerdictAccept) || len(ordinaryResult.Rejects) == 0 {
		t.Fatalf("ordinary blocked order = %+v, want reject", ordinaryResult)
	}
}

// A drop-copy order never reports policy rejects, but an account block a
// policy derives while it runs must still reach the caller so Officer can
// mirror it. The halted PnL state already latches the block when it is set, so
// this pins the surfacing, not the moment of latching.
func TestSubmitOrder_DropCopySurfacesHaltedPnlAccountBlock(t *testing.T) {
	// A PnL barrier must be configured for a halted PnL state to matter.
	e := newTestEngineWithSpotFundsPnlBounds(t)
	ctx := context.Background()
	setupBlocks, err := setTestAccountPnlState(
		ctx, e, "", domain.PnlHaltReasonMissingFx,
	)
	if err != nil {
		t.Fatalf("SetAccountPnlState: %v", err)
	}
	// The precondition remains the live registry state. The historical
	// drop-copy result below must instead expose the PnL policy's request-local
	// block.
	if len(setupBlocks) != 1 {
		t.Fatalf("setup blocks = %+v, want exactly one", setupBlocks)
	}

	order := testOrder()
	order.DropCopy = true
	result, err := materializeOrderResult(e, order)
	if err != nil {
		t.Fatalf("SubmitOrder(drop copy): %v", err)
	}
	if result.Verdict != domain.VerdictAccept || len(result.Rejects) != 0 {
		t.Fatalf("drop-copy result = %+v, want accepted without rejects", result)
	}
	if len(result.Blocks) != 1 {
		t.Fatalf("drop-copy blocks = %+v, want exactly one", result.Blocks)
	}
	block := result.Blocks[0]
	if block.Account != domain.AccountID(testAccount) {
		t.Fatalf("block account = %q, want %q", block.Account, testAccount)
	}
	if block.Code != "account_blocked" {
		t.Fatalf("block code = %q, want account_blocked", block.Code)
	}
	if block.Policy == "" || block.Reason == "" {
		t.Fatalf("block = %+v, want policy and reason", block)
	}
}

// SubmitImmediate settles the drop-copy fill in the same call, so its pre-trade
// account block has to survive the merge with the settlement blocks. The
// drop-copy block comes first; the settlement of a halted account may add its
// own kill-switch block behind it.
func TestSubmitImmediate_DropCopySurfacesHaltedPnlAccountBlock(t *testing.T) {
	// A PnL barrier must be configured for a halted PnL state to matter.
	e := newTestEngineWithSpotFundsPnlBounds(t)
	ctx := context.Background()
	setupBlocks, err := setTestAccountPnlState(
		ctx, e, "", domain.PnlHaltReasonMissingFx,
	)
	if err != nil {
		t.Fatalf("SetAccountPnlState: %v", err)
	}
	if len(setupBlocks) != 1 {
		t.Fatalf("setup blocks = %+v, want exactly one", setupBlocks)
	}

	order := testOrder()
	order.DropCopy = true
	result, err := materializeImmediateResult(e, order)
	if err != nil {
		t.Fatalf("SubmitImmediate(drop copy): %v", err)
	}
	if result.Verdict != domain.VerdictAccept || len(result.Rejects) != 0 {
		t.Fatalf("drop-copy immediate result = %+v, want accepted without rejects", result)
	}
	if len(result.Blocks) == 0 {
		t.Fatal("drop-copy immediate result carries no account block")
	}
	block := result.Blocks[0]
	if block.Account != domain.AccountID(testAccount) {
		t.Fatalf("block account = %q, want %q", block.Account, testAccount)
	}
	if block.Code != "account_blocked" {
		t.Fatalf("first block = %+v, want the drop-copy pre-trade block", block)
	}
	if block.Policy == "" || block.Reason == "" {
		t.Fatalf("block = %+v, want policy and reason", block)
	}
}

func TestSubmitOrder_DropCopyVolumeDoesNotDeriveQuantity(t *testing.T) {
	e := newTestEngine(t)
	order := testOrder()
	order.DropCopy = true
	order.AmountKind = domain.OrderAmountKindVolume
	order.AmountValue = "500.00"

	res, err := materializeOrderResult(e, order)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if res.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitOrder rejected: %+v", res.Rejects)
	}
	if res.SettlementLockPrice == "" {
		t.Fatal("SubmitOrder: empty settlement lock price")
	}
}

func TestSubmitOrder_DropCopyVolumeAtZeroPriceLeavesBaseInflowEmpty(t *testing.T) {
	for _, base := range []string{testBase, testQuote} {
		t.Run(base, func(t *testing.T) {
			e := newTestEngine(t)
			order := testOrder()
			order.BaseAsset = base
			order.DropCopy = true
			order.AmountKind = domain.OrderAmountKindVolume
			order.AmountValue = "500"
			order.Price = "0"

			result, err := materializeOrderResult(e, order)
			if err != nil {
				t.Fatalf("SubmitOrder(drop-copy volume at zero price): %v", err)
			}
			if result.Verdict != domain.VerdictAccept {
				t.Fatalf(
					"SubmitOrder(drop-copy volume at zero price) rejected: %+v",
					result.Rejects,
				)
			}
			for _, outcome := range result.Outcomes {
				if outcome.Asset == base && outcome.Outcome.IncomingDelta != "" {
					t.Fatalf(
						"drop-copy zero-price base inflow = %q, want empty",
						outcome.Outcome.IncomingDelta,
					)
				}
			}
		})
	}
}

func TestSubmitOrder_MissingSpotFundsPriceIsAnAdapterError(t *testing.T) {
	e := newUnpricedTestEngine(t)
	order := testOrder()
	order.AmountKind = domain.OrderAmountKindVolume
	order.AmountValue = "500"
	order.Price = ""

	res, err := materializeOrderResult(e, order)
	if !internalFailureAnswer(err) || res.Verdict != "" || len(res.Rejects) != 0 {
		t.Fatalf("SubmitOrder volume = %+v, %v, want internal error without a verdict", res, err)
	}
}

func TestSubmitImmediate_UnpricedVolumeWithoutLockIsInvalid(t *testing.T) {
	e := newUnpricedTestEngine(t)
	order := testOrder()
	order.AmountKind = domain.OrderAmountKindVolume
	order.AmountValue = "500"
	order.Price = ""

	_, err := materializeImmediateResult(e, order)
	if !internalFailureAnswer(err) {
		t.Fatalf("SubmitImmediate(volume without price) = %v, want internal error", err)
	}
}

func TestSubmitImmediate_VolumeUsesEngineDelta(t *testing.T) {
	t.Run("limit", func(t *testing.T) {
		e := newTestEngine(t)
		order := testOrder()
		order.AmountKind = domain.OrderAmountKindVolume
		order.AmountValue = "500"

		result, err := materializeImmediateResult(e, order)
		if err != nil {
			t.Fatalf("SubmitImmediate(volume limit): %v", err)
		}
		if result.Verdict != domain.VerdictAccept {
			t.Fatalf("SubmitImmediate(volume limit) rejected: %+v", result.Rejects)
		}
		if result.TradePrice != testLimit || result.FillQuantity != testQty {
			t.Fatalf(
				"volume limit fill = (%q, %q), want price %q and engine delta %q",
				result.TradePrice,
				result.FillQuantity,
				testLimit,
				testQty,
			)
		}
	})

	t.Run("zero limit price", func(t *testing.T) {
		e := newTestEngine(t)
		order := testOrder()
		order.AmountKind = domain.OrderAmountKindVolume
		order.AmountValue = "500"
		order.Price = "0"

		result, err := materializeImmediateResult(e, order)
		if err != nil {
			t.Fatalf("SubmitImmediate(volume at zero price): %v", err)
		}
		if (result.Verdict == domain.VerdictAccept) || len(result.Rejects) != 1 ||
			result.Rejects[0].Code != "order_value_calculation_failed" {
			t.Fatalf(
				"SubmitImmediate(volume at zero price) = %+v, want order_value_calculation_failed",
				result,
			)
		}
	})

	t.Run("market order refused despite a lock", func(t *testing.T) {
		e := newTestEngine(t)
		if err := e.MarketDataSink().Push(marketdata.QuoteUpdate{
			Base: testMarketDataAssetID(testBase), Quote: testMarketDataAssetID(testQuote), Mark: testLimit,
		}); err != nil {
			t.Fatalf("push market quote: %v", err)
		}
		order := testOrder()
		order.AmountKind = domain.OrderAmountKindVolume
		order.AmountValue = "500"
		order.Price = ""

		// The pushed mark gives the reservation a lock price; the fill still
		// does not settle at it.
		if _, err := materializeImmediateResult(e, order); !internalFailureAnswer(err) {
			t.Fatalf("SubmitImmediate(volume market) = %v, want internal error", err)
		}
	})
}

func TestImmediateFillQuantity_UsesEngineDelta(t *testing.T) {
	for _, test := range []struct {
		name     string
		order    domain.Order
		outcomes []fwengine.BalanceOutcome
		want     string
		wantErr  bool
	}{
		{
			name: "quantity remains unchanged",
			order: domain.Order{
				AmountKind:  domain.OrderAmountKindQuantity,
				AmountValue: "5.00",
			},
			outcomes: []fwengine.BalanceOutcome{{
				Asset: "AAPL",
				Outcome: domain.AdjustmentOutcomeAccepted{
					IncomingDelta: "999",
				},
			}},
			want: "5.00",
		},
		{
			name: "volume uses applied base delta instead of amount and price",
			order: domain.Order{
				BaseAsset:   "AAPL",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindVolume,
				AmountValue: "500",
				Price:       "100",
			},
			outcomes: []fwengine.BalanceOutcome{{
				Asset: "AAPL",
				Outcome: domain.AdjustmentOutcomeAccepted{
					IncomingDelta: "3.75",
				},
			}},
			want: "3.75",
		},
		{
			name: "volume without an applied base delta fails",
			order: domain.Order{
				BaseAsset:   "AAPL",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindVolume,
				AmountValue: "500",
			},
			outcomes: []fwengine.BalanceOutcome{{
				Asset: "USD",
				Outcome: domain.AdjustmentOutcomeAccepted{
					BalanceDelta: "-500",
				},
			}},
			wantErr: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := immediateFillQuantity(test.order, test.outcomes)
			if test.wantErr {
				if err == nil {
					t.Fatal("immediateFillQuantity succeeded without an engine base delta")
				}
				return
			}
			if err != nil {
				t.Fatalf("immediateFillQuantity: %v", err)
			}
			if got != test.want {
				t.Fatalf("immediateFillQuantity = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSubmitImmediate_DropCopyVolumeUsesEngineDelta(t *testing.T) {
	e := newTestEngine(t)
	order := testOrder()
	order.DropCopy = true
	order.AmountKind = domain.OrderAmountKindVolume
	order.AmountValue = "500"

	result, err := materializeImmediateResult(e, order)
	if err != nil {
		t.Fatalf("SubmitImmediate(drop-copy volume): %v", err)
	}
	if result.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitImmediate(drop-copy volume) rejected: %+v", result.Rejects)
	}
	if result.FillQuantity != testQty {
		t.Fatalf("drop-copy volume fill quantity = %q, want engine delta %q", result.FillQuantity, testQty)
	}
	if result.Persistence == nil || result.Persistence.Leaves != "0" {
		t.Fatalf("drop-copy volume persistence = %+v, want zero leaves", result.Persistence)
	}
}

func TestImmediateStoredOrderFailuresAreInternal(t *testing.T) {
	for _, defect := range []string{"account", "base asset", "quote asset", "side", "held quantity"} {
		t.Run(defect, func(t *testing.T) {
			engine := newTestEngine(t)
			order := testOrder()
			held := fwengine.HeldReservation{Lock: storedExecutionReportLock(t), Quantity: "1"}
			switch defect {
			case "account":
				order.Account = "missing"
			case "base asset":
				order.BaseAsset = "missing"
			case "quote asset":
				order.QuoteAsset = "missing"
			case "side":
				order.Side = "unknown"
			case "held quantity":
				held.Quantity = "broken"
			}
			_, err := engine.PrepareHeldImmediate(order, held)
			if err == nil {
				t.Fatal("corrupt stored order was accepted")
			}
			for _, sentinel := range []error{domain.ErrInvalid, domain.ErrNotFound, domain.ErrConflict, domain.ErrAlreadyExists, domain.ErrForbidden, domain.ErrLoosening, domain.ErrUpstream} {
				if errors.Is(err, sentinel) {
					t.Errorf("stored order error %v matches %v", err, sentinel)
				}
			}
		})
	}
}

func TestImmediateTradePrice_UsesRequestPriceOnly(t *testing.T) {
	limit, err := immediateTradePrice(domain.Order{Price: "99"})
	if err != nil || limit != "99" {
		t.Fatalf("limit trade price = (%q, %v), want request price 99", limit, err)
	}

	if market, err := immediateTradePrice(domain.Order{}); !internalFailureAnswer(err) {
		t.Fatalf("market trade price = (%q, %v), want internal error", market, err)
	}
}

func TestSameAssetNegativeSellReservation(t *testing.T) {
	for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
		t.Run(string(kind), func(t *testing.T) {
			e := newTestEngine(t)
			o := testOrder()
			o.BaseAsset, o.Side, o.Price, o.AmountKind, o.AmountValue = testQuote, domain.OrderSideSell, "-3", kind, "2"
			if kind == domain.OrderAmountKindVolume {
				o.AmountValue = "6"
			}
			other := o
			other.AmountKind, other.AmountValue = domain.OrderAmountKindQuantity, "1"
			if _, err := materializeOrderResult(e, other); err != nil {
				t.Fatal(err)
			}
			result, err := materializeOrderResult(e, o)
			if err != nil || result.Verdict != domain.VerdictAccept {
				t.Fatalf("reservation: %+v, %v", result, err)
			}
			if len(result.Outcomes) != 1 || result.Outcomes[0].BaseQuantity != "2" || result.Outcomes[0].Outcome.HeldDelta != "8" {
				t.Fatalf("reservation legs: %+v", result.Outcomes)
			}
			fill, err := immediateFillQuantity(o, result.Outcomes)
			if err != nil || fill != "2" {
				t.Fatalf("fill quantity %q, %v", fill, err)
			}
			o.ReservedQuantity, o.Lock = result.Outcomes[0].BaseQuantity, result.Lock
			cancelled := applyReservedReport(t, e, &domain.OrderDetail{Order: o}, domain.ExecutionReportInput{OrderStatus: domain.OrderStatusCancelled}, o.AmountValue)
			if len(cancelled.Persistence.Balances) != 1 {
				t.Fatalf("cancel balances: %+v", cancelled.Persistence.Balances)
			}
			balance := cancelled.Persistence.Balances[0]
			if balance.Asset != testQuote || balance.Outcome.HeldResult != "4" || balance.Outcome.HeldDelta != "-8" {
				t.Fatalf("remaining hold: %+v", balance)
			}
			immediate, err := materializeImmediateResult(e, o)
			if err != nil || immediate.FillQuantity != "2" {
				t.Fatalf("immediate: %+v, %v", immediate, err)
			}
		})
	}
}

func TestSameAssetSingleReservationLeg(t *testing.T) {
	for _, side := range []domain.OrderSide{domain.OrderSideBuy, domain.OrderSideSell} {
		for _, price := range []string{"0", "-3", "3"} {
			for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
				if price == "0" && kind == domain.OrderAmountKindVolume {
					continue
				}
				t.Run(string(side)+"/"+price+"/"+string(kind), func(t *testing.T) {
					e := newTestEngine(t)
					o := testOrder()
					o.BaseAsset, o.Side, o.Price, o.AmountKind, o.AmountValue = testQuote, side, price, kind, "2"
					if kind == domain.OrderAmountKindVolume {
						o.AmountValue = "6"
					}
					result, err := materializeOrderResult(e, o)
					if err != nil || result.Verdict != domain.VerdictAccept {
						t.Fatalf("reserve: %+v, %v", result, err)
					}
					if len(result.Outcomes) != 1 || result.Outcomes[0].BaseQuantity != "2" {
						t.Fatalf("base leg: %+v", result.Outcomes)
					}
				})
			}
		}
	}
}

func TestSameAssetReservationLegShapes(t *testing.T) {
	e := newTestEngine(t)
	o := testOrder()
	o.BaseAsset = testQuote
	reservation := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
	entries, err := reservation.AccountAdjustments()
	if err != nil || len(entries) != 2 {
		t.Fatalf("legs: %+v, %v", entries, err)
	}
	if _, err := e.reservationOutcomes(o, heldOperationResult{adjustments: []accountadjustment.Outcome{entries[1], entries[0]}}); err != nil {
		t.Fatalf("base leg first: %v", err)
	}
	for name, entries := range map[string][]accountadjustment.Outcome{
		"missing base":   {entries[0]},
		"duplicate base": {entries[1], entries[1]},
		"third leg":      {entries[0], entries[1], entries[0]},
		"both fields":    {entries[1]},
		"foreign asset":  {entries[1]},
	} {
		t.Run(name, func(t *testing.T) {
			entries = slices.Clone(entries)
			if name == "both fields" {
				entries[0].Entry.Held = entries[0].Entry.Incoming
			}
			if name == "foreign asset" {
				asset, err := e.res.asset(testBase)
				if err != nil {
					t.Fatal(err)
				}
				entries[0].Entry.Asset = asset
			}
			if _, err := e.reservationOutcomes(o, heldOperationResult{adjustments: entries}); err == nil {
				t.Fatal("accepted invalid reservation legs")
			}
		})
	}
}
