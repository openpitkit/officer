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

package node

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/openpit/asyncengine"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

type failingOrderStateRealm struct {
	store.RealmStore
	err error
}

func (r failingOrderStateRealm) GetOrderState(context.Context, domain.ExternalID) (domain.Order, error) {
	return domain.Order{}, r.err
}

func TestRouteOrderPropagatesProjectionFailure(t *testing.T) {
	n, realm := newTestNode(t, newFakeEngine())
	failure := errors.New("state read failed")
	n.realm = failingOrderStateRealm{RealmStore: realm, err: failure}
	if _, err := ReadOrderState(t.Context(), n, "AAAAAAAAAAAAAAAAAAAAAA"); !errors.Is(err, failure) {
		t.Fatalf("local read = %v, want state read failure", err)
	}
	_, err := n.routeOrder(t.Context(), "AAAAAAAAAAAAAAAAAAAAAA", domain.AttestationRequestExecutionReport, domain.Caller{})
	if !errors.Is(err, failure) {
		t.Fatalf("route error = %v, want state read failure", err)
	}
}

type scopedOrderNode struct {
	Node
	err error
}

func (n scopedOrderNode) GetOrder(context.Context, domain.ExternalID) (domain.OrderDetail, error) {
	return domain.OrderDetail{}, n.err
}

func TestReadOrderStateHonorsWrapperScope(t *testing.T) {
	n, realm := newTestNode(t, newFakeEngine())
	order := testOrder(t, realm, "acc-1")
	wrapped := scopedOrderNode{Node: n, err: domain.ErrForbidden}
	if _, err := ReadOrderState(t.Context(), wrapped, order.ExternalID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("read through restricted node = %v, want forbidden", err)
	}
}

type venueLinkedRealm struct {
	store.RealmStore
	link domain.VenueOrder
}

func (r *venueLinkedRealm) GetVenueOrder(_ context.Context, order domain.ExternalID) (domain.VenueOrder, bool, error) {
	return r.link, order == r.link.Order, nil
}

func TestLocalNode_VenueManagedReports(t *testing.T) {
	for _, status := range []domain.OrderStatus{domain.OrderStatusFilled, domain.OrderStatusSubmitted} {
		for _, source := range []domain.Source{domain.SourceAPI, domain.SourceSystem} {
			t.Run(string(status)+"/"+string(source), func(t *testing.T) {
				eng := newFakeEngine()
				n, realm := newTestNode(t, eng)
				ctx := context.Background()
				order := testOrder(t, realm, "acc-1")
				n.realm = &venueLinkedRealm{RealmStore: realm, link: domain.VenueOrder{Order: order.ExternalID}}
				caller := domain.Caller{Source: source}
				if source == domain.SourceAPI {
					caller = testCaller
				}
				in := domain.ExecutionReportInput{Order: order.ExternalID, OrderStatus: status}
				if status == domain.OrderStatusFilled {
					in.FillQuantity, in.FillPrice, in.LeavesQuantity = "2", "400", "0"
				}
				_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), in, caller)
				if source == domain.SourceAPI {
					if !errors.Is(err, domain.ErrVenueOrderManaged) {
						t.Fatalf("manual report = %v", err)
					}
					detail, readErr := realm.GetOrder(ctx, order.ExternalID)
					if readErr != nil || detail.Order.Status != order.Status || len(detail.Events) != 0 || len(detail.Trades) != 0 || len(eng.execReportCalls) != 0 {
						t.Fatalf("refused report changed order or reached engine: %v", readErr)
					}
				} else if err != nil {
					t.Fatalf("system report = %v", err)
				}
			})
		}
	}
}

func testOrder(t *testing.T, st store.RealmStore, id domain.AccountID) domain.Order {
	t.Helper()
	return testOrderInStatus(t, st, id, domain.OrderStatusCommitted)
}

func testOrderInStatus(t *testing.T, st store.RealmStore, id domain.AccountID, status domain.OrderStatus) domain.Order {
	t.Helper()
	seedTestAccount(t, st, id)
	order, err := st.CreateOrder(context.Background(), domain.Order{
		Account:          id,
		Source:           domain.SourceAPI,
		Principal:        "operator",
		BaseAsset:        "AAPL",
		QuoteAsset:       "USD",
		Side:             domain.OrderSideBuy,
		AmountKind:       domain.OrderAmountKindQuantity,
		AmountValue:      "2",
		Leaves:           "2",
		ReservedQuantity: "2",
		Price:            "400",
		Status:           status,
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	return order
}

type failExecutionReportExistsRealm struct {
	store.RealmStore
	err error
}

func (s *failExecutionReportExistsRealm) ExecutionReportExists(
	context.Context, domain.ExternalID,
) (bool, error) {
	return false, s.err
}

type panicOrderSettlementRealm struct {
	store.RealmStore
	err error
}

func (s *panicOrderSettlementRealm) RecordOrderSettlement(
	context.Context, domain.OrderSettlement,
) (domain.ExternalID, error) {
	panic(s.err)
}

type panicActionAuditRealm struct {
	store.RealmStore
	action domain.AuditAction
	err    error
}

func (s *panicActionAuditRealm) AppendAudit(
	ctx context.Context, entry store.AuditEntry,
) error {
	if entry.Action == s.action {
		panic(s.err)
	}
	return s.RealmStore.AppendAudit(ctx, entry)
}

func (s *panicActionAuditRealm) AppendAuditBatch(
	ctx context.Context, entries []store.AuditEntry,
) error {
	for _, entry := range entries {
		if entry.Action == s.action {
			panic(s.err)
		}
	}
	return s.RealmStore.AppendAuditBatch(ctx, entries)
}

// TestLocalNode_ApplyExecutionReportPersistsBothLegs verifies a spot fill
// settles both the base (bought) and quote (cash) legs into their own balance
// rows, not collapsed onto the base asset.
func TestLocalNode_ApplyExecutionReportPersistsBothLegs(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportOutcomes = []engine.BalanceOutcome{
		{Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{BalanceResult: "2"}},
		{
			Asset: "USD",
			Outcome: domain.AdjustmentOutcomeAccepted{
				BalanceResult:     "800",
				RealizedPnlDelta:  "12.50",
				RealizedPnlResult: "12.5",
			},
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, Currency: "USD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}

	base, ok, err := st.GetBalance(ctx, id, "AAPL")
	if err != nil || !ok {
		t.Fatalf("GetBalance base: %v ok=%v", err, ok)
	}
	if base.Available != "2" {
		t.Fatalf("base available = %q, want 2", base.Available)
	}
	quote, ok, err := st.GetBalance(ctx, id, "USD")
	if err != nil || !ok {
		t.Fatalf("GetBalance quote: %v ok=%v", err, ok)
	}
	if quote.Available != "800" {
		t.Fatalf("quote available = %q, want 800", quote.Available)
	}
	if quote.RealizedPnl != "12.5" {
		t.Fatalf("quote realized_pnl = %q, want 12.5", quote.RealizedPnl)
	}
	account, ok, err := st.GetAccount(ctx, id)
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "0" {
		t.Fatalf("account pnl = %q, want unchanged 0 without an account PnL outcome", account.Pnl)
	}
}

func TestLocalNode_ApplyExecutionReportLeavesAccountPnlUnchangedWithoutMatch(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "AAPL",
		Outcome: domain.AdjustmentOutcomeAccepted{
			BalanceResult: "2", RealizedPnlResult: "99",
		},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, Currency: "USD", Pnl: "7",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	account, ok, err := st.GetAccount(ctx, id)
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "7" {
		t.Fatalf("account pnl = %q, want unchanged 7", account.Pnl)
	}
}

// TestLocalNode_ApplyExecutionReportPostEngineStoreFailureFatals proves the
// execution-report settlement write is a post-engine persistence step: the
// engine applies the report first (execReportCalls==1), then the atomic
// RecordOrderSettlement fails, so the node must fail-stop with the "record
// execution report" operation label, the real account id, and the raw cause.
// The returned error must hide domain sentinels after the engine commits.
func TestLocalNode_ApplyExecutionReportPostEngineStoreFailureFatals(t *testing.T) {
	t.Parallel()
	storeCause := errors.New("record execution report failed")
	storeErr := errors.Join(domain.ErrInvalid, storeCause)
	real := newMemoryStore("node.db")
	ctx := context.Background()
	if err := real.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = real.Close() })

	st := newRealmWrapStore(real, func(r store.RealmStore) store.RealmStore {
		return &failOrderSettlementRealm{RealmStore: r, err: storeErr}
	})

	eng := newFakeEngine()
	var fatalErr error
	n := newTestNodeWithStore(t, st, eng, func(err error) {
		fatalErr = err
	})

	// Seed the order through the underlying real store; the failing wrapper only
	// rejects the settlement write, so routing reads and the order create succeed.
	realm, err := real.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm: %v", err)
	}
	order := testOrder(t, realm, "acc-1")

	_, err = n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller)

	if errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyExecutionReport error = %v, must hide domain.ErrInvalid", err)
	}
	if !errors.Is(err, storeCause) {
		t.Fatalf("ApplyExecutionReport error = %v, want non-domain store cause", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("ApplyExecutionReport error = %v, want retry-unsafe marker", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine report calls = %+v, want one engine apply", eng.execReportCalls)
	}
	if fatalErr == nil {
		t.Fatal("fatal hook did not fire on post-engine execution-report persistence failure")
	}
	if !errors.Is(fatalErr, domain.ErrInvalid) || !errors.Is(fatalErr, storeCause) {
		t.Fatalf("fatal error = %v, want complete raw store error chain", fatalErr)
	}
	msg := fatalErr.Error()
	if !strings.Contains(msg, `operation="record execution report"`) ||
		!strings.Contains(msg, "account=acc-1") ||
		!strings.Contains(msg, "record execution report failed") {
		t.Fatalf("fatal error = %q, want operation and cause", msg)
	}
}

func TestLocalNode_ApplyExecutionReportChainFailurePhases(t *testing.T) {
	tests := []struct {
		name            string
		phase           string
		wantEngineCalls int
		wantRetryUnsafe bool
		wantFatalFamily string
		wantStatus      domain.OrderStatus
	}{
		{
			name:       "engine not reached",
			phase:      "before_engine",
			wantStatus: domain.OrderStatusFilled,
		},
		{
			name:            "engine applied but persistence failed",
			phase:           "persistence",
			wantEngineCalls: 1,
			wantRetryUnsafe: true,
			wantFatalFamily: "post-engine persistence failure",
			wantStatus:      domain.OrderStatusCommitted,
		},
		{
			name:            "persistence done but later hook failed",
			phase:           "after_persistence",
			wantEngineCalls: 1,
			wantRetryUnsafe: true,
			wantFatalFamily: "post-commit audit failure",
			wantStatus:      domain.OrderStatusFilled,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cause := errors.New(test.name)
			real := newMemoryStore("node.db")
			wrap := func(realm store.RealmStore) store.RealmStore { return realm }
			switch test.phase {
			case "persistence":
				wrap = func(realm store.RealmStore) store.RealmStore {
					return &panicOrderSettlementRealm{
						RealmStore: realm,
						err:        cause,
					}
				}
			case "after_persistence":
				wrap = func(realm store.RealmStore) store.RealmStore {
					return &panicActionAuditRealm{
						RealmStore: realm,
						action:     domain.AuditActionExecutionReport,
						err:        cause,
					}
				}
			}
			st := newRealmWrapStore(real, wrap)
			ctx := context.Background()
			if err := st.Migrate(ctx); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })

			eng := newFakeEngine()
			var fatalErr error
			n := newTestNodeWithStore(
				t,
				st,
				eng,
				func(err error) { fatalErr = err },
			)
			order := testOrder(t, n.realm, "acc-1")
			if test.phase == "before_engine" {
				if err := n.realm.UpdateOrderStatus(
					ctx, order.ExternalID, domain.OrderStatusFilled,
				); err != nil {
					t.Fatalf("UpdateOrderStatus: %v", err)
				}
			}

			_, err := n.ApplyExecutionReport(
				ctx, NewMutationKey(),

				domain.ExecutionReportInput{
					Order:          order.ExternalID,
					FillQuantity:   "2",
					FillPrice:      "400",
					LeavesQuantity: "0",
					OrderStatus:    domain.OrderStatusFilled,
				},
				testCaller)

			if test.phase == "before_engine" {
				if !errors.Is(err, domain.ErrTerminalOrder) {
					t.Fatalf("ApplyExecutionReport = %v, want terminal order", err)
				}
			} else if !errors.Is(err, cause) || !strings.Contains(err.Error(), cause.Error()) {
				t.Fatalf("ApplyExecutionReport = %v, want cause %v", err, cause)
			}
			if got := errors.Is(err, asyncengine.ErrChainRetryUnsafe); got != test.wantRetryUnsafe {
				t.Fatalf("retry-unsafe = %v, want %v: %v", got, test.wantRetryUnsafe, err)
			}
			if len(eng.execReportCalls) != test.wantEngineCalls {
				t.Fatalf("engine calls = %d, want %d", len(eng.execReportCalls), test.wantEngineCalls)
			}
			if test.wantFatalFamily == "" {
				if fatalErr != nil {
					t.Fatalf("fatal error = %v, want none", fatalErr)
				}
			} else if fatalErr == nil ||
				!errors.Is(fatalErr, cause) ||
				!strings.Contains(fatalErr.Error(), test.wantFatalFamily) {
				t.Fatalf(
					"fatal error = %v, want cause and family %q",
					fatalErr,
					test.wantFatalFamily,
				)
			}
			detail, detailErr := n.realm.GetOrder(ctx, order.ExternalID)
			if detailErr != nil {
				t.Fatalf("GetOrder: %v", detailErr)
			}
			if detail.Order.Status != test.wantStatus {
				t.Fatalf("order status = %q, want %q", detail.Order.Status, test.wantStatus)
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportTerminalReplay(t *testing.T) {
	t.Parallel()
	for _, status := range []domain.OrderStatus{
		domain.OrderStatusFilled, domain.OrderStatusAccepted,
	} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, realm := newTestNode(t, eng)
			ConfigureLocalOrderAttestor(n, func(context.Context, Node, OrderOperation) (OrderAttestor, error) {
				return nil, nil
			})
			ctx := t.Context()
			order := testOrder(t, realm, "acc-1")
			input := domain.ExecutionReportInput{
				ExternalID: "terminal-report", Order: order.ExternalID,
				FillQuantity: "2", FillPrice: "400", LeavesQuantity: "0",
				LockPrice: "400", OrderStatus: domain.OrderStatusFilled,
			}
			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), input, testCaller); err != nil {
				t.Fatalf("first ApplyExecutionReport: %v", err)
			}
			before, err := realm.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatal(err)
			}
			if before.Order.Status != domain.OrderStatusFilled {
				t.Fatalf("order status = %s, want filled", before.Order.Status)
			}
			if status != domain.OrderStatusFilled {
				input.OrderStatus = status
				input.FillQuantity, input.FillPrice, input.LockPrice = "", "", ""
			}
			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), input, testCaller); !errors.Is(err, domain.ErrAlreadyExists) {
				t.Fatalf("terminal replay = %v, want ErrAlreadyExists", err)
			}
			input.ExternalID = "new-terminal-report"
			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), input, testCaller); !errors.Is(err, domain.ErrTerminalOrder) {
				t.Fatalf("new report on terminal order = %v, want ErrTerminalOrder", err)
			}
			storeErr := errors.New("execution report lookup failed")
			n.realm = &failExecutionReportExistsRealm{RealmStore: realm, err: storeErr}
			_, err = n.ApplyExecutionReport(ctx, NewMutationKey(), input, testCaller)
			if !errors.Is(err, storeErr) || errors.Is(err, domain.ErrTerminalOrder) {
				t.Fatalf("terminal report lookup = %v, want storage error %v and no ErrTerminalOrder", err, storeErr)
			}
			after, err := realm.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) || len(eng.execReportCalls) != 1 {
				t.Fatalf("replay changed order or reached engine: calls=%d", len(eng.execReportCalls))
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportDuplicateIDDoesNotReachEngineOrFatal(t *testing.T) {
	t.Parallel()
	st := newMemoryStore("node.db")
	eng := newFakeEngine()
	var fatalErr error
	n := newTestNodeWithStore(t, st, eng, func(err error) {
		fatalErr = err
	})
	ctx := context.Background()
	realm, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm: %v", err)
	}
	firstOrder := testOrder(t, realm, "acc-1")
	secondOrder := firstOrder
	secondOrder.ExternalID = ""
	secondOrder.At = time.Time{}
	secondOrder, err = realm.CreateOrder(ctx, secondOrder)
	if err != nil {
		t.Fatalf("CreateOrder second: %v", err)
	}

	input := domain.ExecutionReportInput{
		Order:          firstOrder.ExternalID,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		OrderStatus:    domain.OrderStatusFilled,
	}
	first, err := n.ApplyExecutionReport(ctx, NewMutationKey(), input, testCaller)
	if err != nil {
		t.Fatalf("ApplyExecutionReport first: %v", err)
	}
	if first.ReportID.IsZero() {
		t.Fatal("first report id is zero")
	}

	input.Order = secondOrder.ExternalID
	input.ExternalID = first.ReportID
	_, err = n.ApplyExecutionReport(ctx, NewMutationKey(), input, testCaller)
	if !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate ApplyExecutionReport = %v, want ErrAlreadyExists", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine report calls = %d, want one", len(eng.execReportCalls))
	}
	if fatalErr != nil {
		t.Fatalf("duplicate report triggered fatal hook: %v", fatalErr)
	}
}

func TestLocalNode_WorkflowExecutionReportPanicPhases(t *testing.T) {
	for _, phase := range []string{"persistence", "audit"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			cause := errors.New("workflow " + phase + " panic")
			st := newRealmWrapStore(newMemoryStore("node.db"), func(realm store.RealmStore) store.RealmStore {
				if phase == "persistence" {
					return &panicOrderSettlementRealm{RealmStore: realm, err: cause}
				}
				return &panicActionAuditRealm{
					RealmStore: realm,
					action:     domain.AuditActionExecutionReport,
					err:        cause,
				}
			})
			ctx := context.Background()
			if err := st.Migrate(ctx); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			eng := newFakeEngine()
			var fatalErr error
			fatalCalls := 0
			n := newTestNodeWithStore(t, st, eng, func(err error) {
				fatalErr = err
				fatalCalls++
			})
			t.Cleanup(func() { _ = n.Close() })
			order := testOrder(t, st.realm, "acc-1")
			const reportID domain.ExternalID = "workflow-panic-report"
			_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
				ExternalID: reportID, Order: order.ExternalID,
				OrderStatus: domain.OrderStatusAccepted,
			}, testCaller)
			if !errors.Is(err, cause) || !strings.Contains(err.Error(), cause.Error()) {
				t.Fatalf("ApplyExecutionReport = %v, want panic cause %v", err, cause)
			}
			wantRecorded := phase == "audit"
			wantStatus := domain.OrderStatusCommitted
			wantEvents := 0
			if wantRecorded {
				wantStatus = domain.OrderStatusAccepted
				wantEvents = 1
				if fatalErr == nil || !errors.Is(fatalErr, cause) ||
					!strings.Contains(fatalErr.Error(), "post-commit audit failure") {
					t.Fatalf("fatal error = %v, want panic cause and family %q", fatalErr, "post-commit audit failure")
				}
				if fatalCalls != 1 {
					t.Fatalf("fatal calls = %d, want 1", fatalCalls)
				}
			} else {
				if fatalErr != nil || fatalCalls != 0 {
					t.Fatalf("fatal error = %v, calls = %d, want none", fatalErr, fatalCalls)
				}
				if errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
					t.Fatalf("ApplyExecutionReport = %v, want plain persistence error", err)
				}
			}
			detail, err := st.realm.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Status != wantStatus || len(detail.Events) != wantEvents {
				t.Fatalf("workflow settlement status = %q, events = %d, want %q and %d", detail.Order.Status, len(detail.Events), wantStatus, wantEvents)
			}
			recorded, err := st.realm.ExecutionReportExists(ctx, reportID)
			if err != nil {
				t.Fatalf("ExecutionReportExists: %v", err)
			}
			if recorded != wantRecorded {
				t.Fatalf("report recorded = %v, want %v", recorded, wantRecorded)
			}
			rows, err := st.realm.ListAuditFiltered(ctx, domain.AuditFilter{
				Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
			}, 10)
			if err != nil {
				t.Fatalf("ListAuditFiltered: %v", err)
			}
			if len(rows) != 0 {
				t.Fatalf("execution report audit rows = %+v, want none", rows)
			}
			if len(eng.execReportCalls) != 0 {
				t.Fatalf("workflow status reached engine: %+v", eng.execReportCalls)
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportWorkflowAuditFailureFatalsAfterCommit(
	t *testing.T,
) {
	t.Parallel()
	auditCause := errors.New("workflow execution report audit failed")
	auditErr := errors.Join(domain.ErrInvalid, auditCause)
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		return &failActionAuditRealm{
			RealmStore: r,
			action:     domain.AuditActionExecutionReport,
			err:        auditErr,
		}
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	var fatalErr error
	n := newTestNodeWithStore(t, st, eng, func(err error) {
		fatalErr = err
	})
	realm := st.realm
	order := testOrder(t, realm, "acc-1")

	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:       order.ExternalID,
		OrderStatus: domain.OrderStatusAccepted,
	}, testCaller)

	if errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyExecutionReport error = %v, must hide domain sentinel", err)
	}
	if !errors.Is(err, auditCause) {
		t.Fatalf("ApplyExecutionReport error = %v, want audit cause", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("workflow status reached engine: %+v", eng.execReportCalls)
	}
	if fatalErr == nil ||
		!errors.Is(fatalErr, domain.ErrInvalid) ||
		!errors.Is(fatalErr, auditCause) {
		t.Fatalf("fatal error = %v, want sentinel-bearing audit chain", fatalErr)
	}
	msg := fatalErr.Error()
	if !strings.Contains(msg, `operation="audit workflow execution report"`) ||
		!strings.Contains(msg, "account=acc-1") ||
		!strings.Contains(msg, "post-commit audit failure") ||
		!strings.Contains(msg, auditCause.Error()) {
		t.Fatalf("fatal error = %q, want operation and cause", msg)
	}
	detail, err := realm.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != domain.OrderStatusAccepted || len(detail.Events) != 1 {
		t.Fatalf("committed workflow settlement = %+v", detail)
	}
}

func TestLocalNode_ApplyExecutionReportDeletesComputedZeroSettledPosition(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "USD",
		Outcome: domain.AdjustmentOutcomeAccepted{
			BalanceDelta:      "-100.00",
			BalanceResult:     "0",
			RealizedPnlDelta:  "0",
			RealizedPnlResult: "0",
		},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD",
		Available: "100",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "100",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller)

	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if _, ok, err := st.GetBalance(ctx, "acc-1", "USD"); err != nil || ok {
		t.Fatalf(
			"GetBalance after computed zero settlement: ok=%v err=%v, want missing",
			ok,
			err,
		)
	}
}

func TestLocalNode_ApplyExecutionReportDeletesEmptySettledPosition(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "USD",
		Outcome: domain.AdjustmentOutcomeAccepted{
			BalanceDelta:  "-100.00",
			BalanceResult: "0",
		},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD",
		Available: "100",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "100",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller)

	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if _, ok, err := st.GetBalance(ctx, "acc-1", "USD"); err != nil || ok {
		t.Fatalf("GetBalance after empty settlement: ok=%v err=%v, want missing", ok, err)
	}
}

func TestLocalNode_ApplyExecutionReportIgnoresReportAssetFields(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "GOLD",
		QuoteAsset:     "EUR",
		Side:           domain.OrderSideSell,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}

	if _, ok, err := st.GetAsset(ctx, "GOLD"); err != nil || ok {
		t.Fatalf("GetAsset(GOLD) = ok %v err %v, want no auto-create", ok, err)
	}
	if len(eng.execReportCalls) != 1 ||
		eng.execReportCalls[0].BaseAsset != order.BaseAsset ||
		eng.execReportCalls[0].QuoteAsset != order.QuoteAsset ||
		eng.execReportCalls[0].Side != order.Side {
		t.Fatalf("engine report calls = %+v, want order instrument", eng.execReportCalls)
	}
}

// TestLocalNode_ApplyExecutionReportUsesOrderAccountOverRouteKey checks that
// the in-lane order read owns the report account even when the caller passed a
// different route key.
func TestLocalNode_ApplyExecutionReportUsesOrderAccountOverRouteKey(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.enforceResolver = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		FillQuantity:   "2",
		FillPrice:      "100",
		LeavesQuantity: "0",
		LockPrice:      "100",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}

	if _, ok, err := st.GetAccount(ctx, "fresh-report"); err != nil || ok {
		t.Fatalf("GetAccount(fresh-report) = ok %v err %v, want no account", ok, err)
	}
	if len(eng.execReportCalls) != 1 || eng.execReportCalls[0].Account != "acc-1" {
		t.Fatalf("engine report calls = %+v, want order account acc-1", eng.execReportCalls)
	}
}

// TestLocalNode_ApplyExecutionReportAuditsEngineBlock verifies an engine-
// initiated block during settlement is mirrored to the account and recorded as
// a system-sourced block audit row carrying the engine reason.
func TestLocalNode_ApplyExecutionReportAuditsEngineBlock(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportBlocks = []domain.AccountBlock{
		{
			Account: "acc-1", Policy: "SpotFundsPolicy",
			Code: domain.RejectCodePnlKillSwitchTriggered, Reason: "account block triggered",
			Details: "account pnl below lower bound",
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}

	acc, ok, err := st.GetAccount(ctx, id)
	if err != nil || !ok {
		t.Fatalf("GetAccount: %v ok=%v", err, ok)
	}
	// The account keeps the engine's own reason, verbatim: the reject code and the
	// triggering order are carried by the block audit line, not composed into the
	// stored reason.
	if !acc.Blocked || acc.BlockReason != "account block triggered" {
		t.Fatalf("account block reason = %q, want the engine reason", acc.BlockReason)
	}
	if acc.BlockPolicy != "SpotFundsPolicy" ||
		acc.BlockCode != domain.RejectCodePnlKillSwitchTriggered ||
		acc.BlockDetails != "account pnl below lower bound" {
		t.Fatalf("typed execution block = %+v, want full engine cause", acc)
	}

	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(detail.Events) != 1 {
		t.Fatalf("events = %d, want 1 fill event", len(detail.Events))
	}
	if detail.Order.Leaves != "0" || len(detail.Trades) != 1 {
		t.Fatalf(
			"blocked settlement = %+v, want trade with caller leaves 0",
			detail,
		)
	}
	payload := detail.Events[0].Payload
	if payload.RejectCode != domain.RejectCodePnlKillSwitchTriggered ||
		payload.RejectScope != "account" ||
		payload.RejectPolicy != "SpotFundsPolicy" ||
		payload.RejectReason != "account block triggered" ||
		payload.RejectDetails != "account pnl below lower bound" {
		t.Fatalf("fill event reject payload = %+v", payload)
	}

	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionBlock},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 block audit row, got %d: %+v", len(rows), rows)
	}
	// An engine block is system-initiated: SourceSystem marks the channel and the
	// actor is empty (system origin carries no principal dictionary code).
	if rows[0].Source != domain.SourceSystem || rows[0].Actor != "" {
		t.Fatalf("block not attributed to system with empty actor: %+v", rows[0])
	}
	if !strings.Contains(rows[0].Detail.Text, "account block triggered") ||
		!strings.Contains(rows[0].Detail.Text, "("+domain.RejectCodePnlKillSwitchTriggered+")") ||
		!strings.Contains(rows[0].Detail.Text, order.ExternalID.String()) {
		t.Fatalf("block detail missing reason, code or order: %q", rows[0].Detail.Text)
	}
}

func TestLocalNode_ApplyExecutionReportForce(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)
	// A terminal order is the guard force must bypass; forcing another fill still
	// settles a trade and re-advances the status past the AllowedFrom net.
	if err := st.UpdateOrderStatus(ctx, order.ExternalID, domain.OrderStatusFilled); err != nil {
		t.Fatalf("UpdateOrderStatus: %v", err)
	}

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "0",
		LockPrice:      "400",
		Force:          true,
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport force: %v", err)
	}

	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != domain.OrderStatusFilled {
		t.Fatalf("order status = %q, want filled", detail.Order.Status)
	}

	trades, err := st.ListTrades(ctx, id, domain.SourceAPI, 10)
	if err != nil {
		t.Fatalf("ListTrades: %v", err)
	}
	if len(trades) != 1 {
		t.Fatalf("trade count = %d, want 1", len(trades))
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "forced=true") {
		t.Fatalf("audit rows = %+v, want forced=true execution report", rows)
	}
}

// A forced terminal no-fill report may target an order without a recorded
// reservation. It must fail before reaching the engine; caller-reported leaves
// cannot replace the missing reservation.
func TestLocalNode_ForcedRejectedReportWithNoStoredReservation(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	seedTestAccount(t, st, id)
	order, err := st.CreateOrder(ctx, domain.Order{
		Account:     id,
		Source:      domain.SourceAPI,
		Principal:   "operator",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "400",
		Status:      domain.OrderStatusRejected,
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}

	_, err = n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:       order.ExternalID,
		Force:       true,
		OrderStatus: domain.OrderStatusRejected,
	}, testCaller)

	if err == nil {
		t.Fatal("forced rejected report accepted an unset reservation")
	}
	if errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("unset reservation error = %v, want internal error", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("unset reservation reached engine: %+v", eng.execReportCalls)
	}
}

func TestLocalNode_RepeatedForcedCancellationUsesPreReportReservation(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "-2"},
	}}

	report := domain.ExecutionReportInput{
		Order:          order.ExternalID,
		LeavesQuantity: "3",
		OrderStatus:    domain.OrderStatusCancelled,
	}
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), report, testCaller); err != nil {
		t.Fatalf("first terminal report: %v", err)
	}
	report.Force = true
	eng.execReportOutcomes = nil
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), report, testCaller); err != nil {
		t.Fatalf("repeated forced terminal report: %v", err)
	}
	if len(eng.execReportRemainders) != 2 ||
		eng.execReportRemainders[0] != "2" || eng.execReportRemainders[1] != "0" {
		t.Fatalf(
			"adapter stored reservations = %+v, want 2 then 0",
			eng.execReportRemainders,
		)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "3" || detail.Order.ReservedQuantity != "0" {
		t.Fatalf("terminal order = %+v, want caller leaves 3", detail.Order)
	}
}

func TestLocalNode_TerminalNoFillStatusesRejectFill(t *testing.T) {
	t.Parallel()
	for _, status := range []domain.OrderStatus{
		domain.OrderStatusCancelled,
		domain.OrderStatusRejected,
		domain.OrderStatusRolledBack,
	} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			order := testOrder(t, st, "acc-1")
			_, err := n.ApplyExecutionReport(
				context.Background(), NewMutationKey(),

				domain.ExecutionReportInput{
					Order:          order.ExternalID,
					FillQuantity:   "0.5",
					FillPrice:      "400",
					LeavesQuantity: "1.25",
					OrderStatus:    status,
				},
				testCaller)

			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ApplyExecutionReport = %v, want ErrInvalid", err)
			}
			if len(eng.execReportCalls) != 0 {
				t.Fatalf("invalid fill reached engine: %+v", eng.execReportCalls)
			}
		})
	}
}

// A terminal no-fill report without a recorded reservation must fail before
// reaching the engine, even when venue leaves is available.
func TestLocalNode_TerminalNoFillWithNoStoredReservationErrors(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	seedTestAccount(t, st, id)
	order, err := st.CreateOrder(ctx, domain.Order{
		Account:     id,
		Source:      domain.SourceAPI,
		Principal:   "operator",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "10",
		Leaves:      "4",
		Price:       "400",
		Status:      domain.OrderStatusCommitted,
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}

	_, err = n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		LeavesQuantity: "4",
		OrderStatus:    domain.OrderStatusCancelled,
	}, testCaller)

	if err == nil {
		t.Fatal("terminal report accepted empty stored reservation")
	}
	if errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("empty stored reservation error = %v, want internal error", err)
	}
	if !strings.Contains(err.Error(), "reservation") {
		t.Fatalf("empty stored reservation error = %v, want reservation context", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("empty stored reservation reached engine: %+v", eng.execReportCalls)
	}
}

func TestLocalNode_TerminalNoFillUsesReservationWithoutStoredLeaves(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	seedTestAccount(t, st, id)
	order, err := st.CreateOrder(ctx, domain.Order{
		Account:          id,
		Source:           domain.SourceAPI,
		Principal:        "operator",
		BaseAsset:        "AAPL",
		QuoteAsset:       "USD",
		Side:             domain.OrderSideBuy,
		AmountKind:       domain.OrderAmountKindQuantity,
		AmountValue:      "10",
		ReservedQuantity: "4",
		Price:            "400",
		Status:           domain.OrderStatusCommitted,
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}

	if _, err := n.ApplyExecutionReport(
		ctx, NewMutationKey(),

		domain.ExecutionReportInput{
			Order:       order.ExternalID,
			OrderStatus: domain.OrderStatusCancelled,
		},
		testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportRemainders) != 1 || eng.execReportRemainders[0] != "4" {
		t.Fatalf(
			"adapter stored reservations = %+v, want recorded reservation 4",
			eng.execReportRemainders,
		)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "" {
		t.Fatalf(
			"stored caller leaves = %q, want the raw empty value",
			detail.Order.Leaves,
		)
	}
}

// An over-fill leaves every quantity the caller sent untouched and is recorded
// only as a marker: the audit row is the sole trace that the reported fill and
// the recorded reservation disagree.
func TestLocalNode_TerminalOverFillPreservesRawLeavesAndSuppliesOpeningReservation(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		FillQuantity:   "6",
		FillPrice:      "400",
		LeavesQuantity: "6",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
	}
	if got := eng.execReportRemainders[0]; got != "2" {
		t.Fatalf("reservation before overfill = %q, want 2", got)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "6" {
		t.Fatalf("over-fill leaves = %q, want caller leaves 6", detail.Order.Leaves)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "remaining 6,") ||
		!strings.Contains(rows[0].Detail.Text, "overfill=true") ||
		!strings.Contains(rows[0].Detail.Text, "preReportReserveQty=2") {
		t.Fatalf(
			"audit rows = %+v, want over-fill marker and compared reserve",
			rows,
		)
	}
	if strings.Contains(rows[0].Detail.Text, "remaining 0,") {
		t.Fatalf("audit rows = %+v, want no derived leaves", rows)
	}
}

func TestLocalNode_PartialOverFillAuditsRecordedReservation(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "AAPL",
		Outcome: domain.AdjustmentOutcomeAccepted{
			IncomingDelta: "-5",
		},
	}}

	if _, err := n.ApplyExecutionReport(
		ctx, NewMutationKey(),

		domain.ExecutionReportInput{
			Order:          order.ExternalID,
			FillQuantity:   "5",
			FillPrice:      "400",
			LeavesQuantity: "0",
			OrderStatus:    domain.OrderStatusPartiallyFilled,
		},
		testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportRemainders) != 1 || eng.execReportRemainders[0] != "2" {
		t.Fatalf(
			"reservation before overfill = %+v, want 2",
			eng.execReportRemainders,
		)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.ReservedQuantity != "0" {
		t.Fatalf(
			"stored reservation = %q, want exhausted reservation 0",
			detail.Order.ReservedQuantity,
		)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 ||
		!strings.Contains(rows[0].Detail.Text, "overfill=true") ||
		!strings.Contains(rows[0].Detail.Text, "preReportReserveQty=2") {
		t.Fatalf(
			"audit rows = %+v, want partial over-fill marker and reserve 2",
			rows,
		)
	}
}

// A terminal fill within the recorded reservation carries no marker, so the
// marker identifies a real mismatch rather than every terminal fill.
func TestLocalNode_TerminalFillWithinRecordedReservationHasNoOverFillMarker(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		FillQuantity:   "2",
		FillPrice:      "400",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || strings.Contains(rows[0].Detail.Text, "overfill=") {
		t.Fatalf("audit rows = %+v, want no over-fill marker", rows)
	}
}

// A terminal no-fill report forwards the recorded reservation remainder to the
// engine while preserving caller-reported leaves separately. The differing
// decimal representations below pin that boundary.
func TestLocalNode_TerminalReportRecordsCallerLeavesAndForwardsReservation(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")
	if _, err := st.RecordOrderSettlement(ctx, domain.OrderSettlement{
		Account:          "acc-1",
		Order:            order.ExternalID,
		OrderStatus:      domain.OrderStatusPartiallyFilled,
		Leaves:           "1.500",
		ReservedQuantity: "1.5",
	}); err != nil {
		t.Fatalf("RecordOrderSettlement: %v", err)
	}

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		LeavesQuantity: "0.250",
		OrderStatus:    domain.OrderStatusCancelled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportRemainders) != 1 || eng.execReportRemainders[0] != "1.5" {
		t.Fatalf(
			"adapter stored reservation = %+v, want 1.5",
			eng.execReportRemainders,
		)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "0.250" {
		t.Fatalf("order leaves = %q, want caller leaves 0.250", detail.Order.Leaves)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(execution report): %v", err)
	}
	if len(rows) != 1 ||
		!strings.Contains(rows[0].Detail.Text, "remaining 0.250,") ||
		!strings.Contains(rows[0].Detail.Text, "reservedAmountKind=quantity") {
		t.Fatalf("terminal report audit = %+v", rows)
	}
}

// The stored venue leaves value is never parsed on the engine-bound path. The
// order's own recorded reservation remainder sizes the release.
func TestLocalNode_CorruptStoredLeavesDoesNotBlockCancellation(t *testing.T) {
	t.Parallel()
	for _, stored := range []string{"1e3", "-1", "not-a-number", " 1 "} {
		t.Run(stored, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			order := testOrder(t, st, "acc-1")
			if _, err := st.RecordOrderSettlement(ctx, domain.OrderSettlement{
				Account:     "acc-1",
				Order:       order.ExternalID,
				OrderStatus: domain.OrderStatusPartiallyFilled,
				Leaves:      stored,
			}); err != nil {
				t.Fatalf("RecordOrderSettlement: %v", err)
			}

			_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
				Order:       order.ExternalID,
				OrderStatus: domain.OrderStatusCancelled,
			}, testCaller)

			if err != nil {
				t.Fatalf("ApplyExecutionReport: %v", err)
			}
			if len(eng.execReportCalls) != 1 {
				t.Fatalf("execution report calls = %d, want 1", len(eng.execReportCalls))
			}
			if got := eng.execReportRemainders[0]; got != order.ReservedQuantity {
				t.Fatalf(
					"adapter stored reservation = %q, want order reservation remainder %q",
					got, order.ReservedQuantity,
				)
			}
			detail, err := st.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Leaves != stored {
				t.Fatalf("stored leaves = %q, want %q", detail.Order.Leaves, stored)
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportForceOnOpenOrderDoesNotAuditForced(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "1",
		Force:          true,
		OrderStatus:    domain.OrderStatusPartiallyFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport force open: %v", err)
	}

	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || strings.Contains(rows[0].Detail.Text, "forced=true") {
		t.Fatalf("audit rows = %+v, want no forced=true", rows)
	}
}

func TestLocalNode_ApplyExecutionReportForceWorkflowAuditsBypass(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)
	if err := st.UpdateOrderStatus(
		ctx, order.ExternalID, domain.OrderStatusFilled,
	); err != nil {
		t.Fatalf("UpdateOrderStatus: %v", err)
	}

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:       order.ExternalID,
		Force:       true,
		OrderStatus: domain.OrderStatusAccepted,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport force workflow: %v", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("workflow status reached engine: %+v", eng.execReportCalls)
	}

	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "forced=true") {
		t.Fatalf("audit rows = %+v, want forced=true workflow report", rows)
	}
}

// TestLocalNode_ApplyExecutionReportStatusOnlyNoAccountWrites verifies a
// workflow-only report records its status without creating balances, blocks, or
// engine execution-report calls.
func TestLocalNode_ApplyExecutionReportStatusOnlyNoAccountWrites(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:       order.ExternalID,
		BaseAsset:   "UNUSED_BASE",
		QuoteAsset:  "UNUSED_QUOTE",
		Side:        domain.OrderSideBuy,
		OrderStatus: domain.OrderStatusCommitted,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport status-only: %v", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("workflow status reached engine: %+v", eng.execReportCalls)
	}

	if _, ok, err := st.GetBalance(ctx, id, "AAPL"); err != nil || ok {
		t.Fatalf("base balance ok=%v err=%v, want no balance row written", ok, err)
	}
	if _, ok, err := st.GetBalance(ctx, id, "USD"); err != nil || ok {
		t.Fatalf("quote balance ok=%v err=%v, want no balance row written", ok, err)
	}
	if _, ok, err := st.GetAsset(ctx, "UNUSED_BASE"); err != nil || ok {
		t.Fatalf("report base asset ok=%v err=%v, want no asset registration", ok, err)
	}
	if _, ok, err := st.GetAsset(ctx, "UNUSED_QUOTE"); err != nil || ok {
		t.Fatalf("report quote asset ok=%v err=%v, want no asset registration", ok, err)
	}
	account, ok, err := st.GetAccount(ctx, id)
	if err != nil || !ok {
		t.Fatalf("GetAccount ok=%v err=%v", ok, err)
	}
	if account.Blocked {
		t.Fatal("account is blocked, want no account-block write on a status-only report")
	}
	blockRows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionBlock},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(blockRows) != 0 {
		t.Fatalf("block audit rows = %+v, want none", blockRows)
	}

	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != domain.OrderStatusCommitted {
		t.Fatalf("status = %q, want committed (the venue-owned status change is recorded)",
			detail.Order.Status)
	}
}

func TestLocalNode_ApplyExecutionReportUsesOrderFields(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		Account:        "wrong-account",
		BaseAsset:      "WRONG",
		QuoteAsset:     "NOPE",
		Side:           domain.OrderSideSell,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "1",
		OrderStatus:    domain.OrderStatusPartiallyFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
	}
	call := eng.execReportCalls[0]
	if call.Account != id ||
		call.BaseAsset != order.BaseAsset ||
		call.QuoteAsset != order.QuoteAsset ||
		call.Side != order.Side {
		t.Fatalf("engine call = %+v, want authoritative order fields from %+v",
			call, order)
	}
}

func TestLocalNode_ApplyExecutionReportIgnoresCanceledContext(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	reportCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := n.ApplyExecutionReport(reportCtx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport with canceled context: %v", err)
	}

	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != domain.OrderStatusFilled {
		t.Fatalf("status = %q, want filled", detail.Order.Status)
	}
}

func TestLocalNode_ApplyExecutionReportUsesAccountChain(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine report calls = %+v, want one", eng.execReportCalls)
	}
}

func TestLocalNode_ApplyExecutionReportRejectsChainAccountMismatch(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportAccountMismatch = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")

	_, err := n.ApplyExecutionReport(
		ctx, NewMutationKey(),

		domain.ExecutionReportInput{
			Order:          order.ExternalID,
			FillQuantity:   "1",
			FillPrice:      "400",
			LeavesQuantity: "0",
			OrderStatus:    domain.OrderStatusFilled,
		},
		testCaller)

	if !errors.Is(err, asyncengine.ErrChainAccountMismatch) {
		t.Fatalf(
			"ApplyExecutionReport error = %v, want ErrChainAccountMismatch",
			err,
		)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("engine report calls = %+v, want none", eng.execReportCalls)
	}
	detail, getErr := st.GetOrder(ctx, order.ExternalID)
	if getErr != nil {
		t.Fatalf("GetOrder: %v", getErr)
	}
	if detail.Order.Status != order.Status || len(detail.Events) != 0 {
		t.Fatalf("order mutated after account mismatch: %+v", detail)
	}
}

// TestLocalNode_ApplyExecutionReportRoutesFillableStatusesThroughEngine verifies
// a report carrying a fill routes through the engine only for fill statuses.
func TestLocalNode_ApplyExecutionReportRoutesFillableStatusesThroughEngine(t *testing.T) {
	t.Parallel()
	cases := []domain.OrderStatus{
		domain.OrderStatusFilled,
		domain.OrderStatusPartiallyFilled,
	}
	for _, status := range cases {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()

			const id domain.AccountID = "acc-1"
			order := testOrder(t, st, id)
			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
				Order:          order.ExternalID,
				FillQuantity:   "1",
				FillPrice:      "400",
				LeavesQuantity: "1",
				OrderStatus:    status,
			}, testCaller); err != nil {
				t.Fatalf("ApplyExecutionReport: %v", err)
			}
			if len(eng.execReportCalls) != 1 || eng.execReportRemainders[0] != "2" {
				t.Fatalf(
					"engine calls/reservations = calls %+v reservations %+v, want one with opening reservation 2",
					eng.execReportCalls,
					eng.execReportRemainders,
				)
			}
			detail, err := st.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Leaves != "1" {
				t.Fatalf(
					"order leaves = %q, want caller leaves 1 for status %q",
					detail.Order.Leaves,
					status,
				)
			}
		})
	}
}

// TestLocalNode_ApplyExecutionReportRejectsFillWithNonFillStatus verifies a
// report carrying a fill is rejected before it reaches the engine unless its
// status is filled or partially_filled.
func TestLocalNode_ApplyExecutionReportRejectsFillWithNonFillStatus(t *testing.T) {
	t.Parallel()
	cases := []domain.OrderStatus{
		domain.OrderStatusSubmitted,
		domain.OrderStatusAccepted,
		domain.OrderStatusCommitted,
		domain.OrderStatusCancelled,
		domain.OrderStatusRejected,
		domain.OrderStatusRolledBack,
	}
	for _, status := range cases {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()

			const id domain.AccountID = "acc-1"
			order := testOrder(t, st, id)
			_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
				Order:          order.ExternalID,
				FillQuantity:   "1",
				FillPrice:      "400",
				LeavesQuantity: "1",
				OrderStatus:    status,
			}, testCaller)

			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ApplyExecutionReport = %v, want ErrInvalid", err)
			}
			if len(eng.execReportCalls) != 0 {
				t.Fatalf("fill with non-terminal workflow status reached engine: %+v",
					eng.execReportCalls)
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportRoutesTerminalReportsThroughEngine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		status     domain.OrderStatus
		leaves     string
		release    string
		wantStored string
	}{
		// Caller leaves deliberately differs from the order's recorded 2. It is
		// persisted, while the engine always receives the pre-report value 2.
		{
			name: "rejected", status: domain.OrderStatusRejected,
			leaves: "1", release: "2", wantStored: "1",
		},
		{
			name: "rolled back", status: domain.OrderStatusRolledBack,
			leaves: "1", release: "2", wantStored: "1",
		},
		{
			name: "cancelled", status: domain.OrderStatusCancelled,
			leaves: "0.5", release: "2", wantStored: "0.5",
		},
		// A report that supplies no leaves falls back to the recorded quantity
		// and writes nothing over it.
		{
			name: "cancelled without leaves", status: domain.OrderStatusCancelled,
			release: "2", wantStored: "2",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()

			const id domain.AccountID = "acc-1"
			order := testOrder(t, st, id)
			if err := st.UpdateOrderStatus(
				ctx, order.ExternalID, domain.OrderStatusAccepted,
			); err != nil {
				t.Fatalf("UpdateOrderStatus: %v", err)
			}
			commission := &domain.Commission{Amount: "-0.25", Currency: "USD"}
			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
				Order:          order.ExternalID,
				LeavesQuantity: tc.leaves,
				Commission:     commission,
				OrderStatus:    tc.status,
			}, testCaller); err != nil {
				t.Fatalf("ApplyExecutionReport: %v", err)
			}
			if len(eng.execReportCalls) != 1 {
				t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
			}
			input := eng.execReportCalls[0]
			if input.LeavesQuantity != tc.leaves || eng.execReportRemainders[0] != tc.release {
				t.Fatalf("adapter terminal context = input %+v reservation %q", input, eng.execReportRemainders[0])
			}
			detail, err := st.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Status != tc.status || detail.Order.Leaves != tc.wantStored {
				t.Fatalf("order = %+v, want %s with reported leaves", detail.Order, tc.status)
			}
			if len(detail.Events) != 2 {
				t.Fatalf("events = %+v, want commission and terminal events", detail.Events)
			}
			var payload domain.OrderEventPayload
			for _, event := range detail.Events {
				if event.Type != domain.OrderEventCommission {
					payload = event.Payload
				}
			}
			if payload.LeavesQuantity != tc.leaves {
				t.Fatalf("event leaves = %q, want original %q", payload.LeavesQuantity, tc.leaves)
			}
			if payload.Commission == nil || payload.Commission.Amount != "-0.25" ||
				payload.Commission.Currency != "USD" {
				t.Fatalf("event commission = %+v, want -0.25/USD", payload.Commission)
			}
			if payload.ExecutionReport == nil ||
				payload.ExecutionReport.Commission == nil {
				t.Fatalf("original report lost commission: %+v", payload.ExecutionReport)
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportRegistersThirdCommissionAsset(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "BNB",
		Outcome: domain.AdjustmentOutcomeAccepted{
			BalanceResult: "9.99",
		},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")

	if _, ok, err := st.GetAsset(ctx, "BNB"); err != nil || ok {
		t.Fatalf("GetAsset(BNB) before report = ok %v err %v, want absent", ok, err)
	}
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		LeavesQuantity: "2",
		Commission:     &domain.Commission{Amount: "-0.01", Currency: "BNB"},
		OrderStatus:    domain.OrderStatusCommitted,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport(fee only): %v", err)
	}

	if _, ok, err := st.GetAsset(ctx, "BNB"); err != nil || !ok {
		t.Fatalf("GetAsset(BNB) after report = ok %v err %v, want registered", ok, err)
	}
	balance, ok, err := st.GetBalance(ctx, "acc-1", "BNB")
	if err != nil || !ok {
		t.Fatalf("GetBalance(BNB) = ok %v err %v, want persisted outcome", ok, err)
	}
	if balance.Available != "9.99" {
		t.Fatalf("BNB available = %q, want 9.99", balance.Available)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
	}
	got := eng.execReportCalls[0]
	if got.FillQuantity != "" || got.FillPrice != "" || got.Commission == nil ||
		got.Commission.Amount != "-0.01" || got.Commission.Currency != "BNB" {
		t.Fatalf("engine fee-only report = %+v", got)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(detail.Trades) != 0 {
		t.Fatalf("fee-only report trades = %+v, want none", detail.Trades)
	}
}

func TestLocalNode_ApplyExecutionReportPersistsAuditSafeOriginalRequest(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	order := testOrder(t, st, "acc-1")
	in := domain.ExecutionReportInput{
		BaseAsset:      "caller-base",
		QuoteAsset:     "caller-quote",
		FillQuantity:   "1.25",
		FillPrice:      "101.50",
		LeavesQuantity: "2.75",
		LockPrice:      "100.25",
		Lock:           fakeStoredLock(t),
		Commission:     &domain.Commission{Amount: "-0.01", Currency: "EUR"},
		Order:          order.ExternalID,
		Account:        "caller-account",
		Side:           domain.OrderSideSell,
		OrderStatus:    domain.OrderStatusPartiallyFilled,
		Force:          true,
	}
	want := domain.ExecutionReportRequestFromInput(in)
	result, err := n.ApplyExecutionReport(ctx, NewMutationKey(), in, testCaller)
	if err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(detail.Events) != 1 || detail.Events[0].Type != domain.OrderEventFill {
		t.Fatalf("events = %+v, want one fill event", detail.Events)
	}
	got := detail.Events[0].Payload.ExecutionReport
	if got == nil || got.ExternalID.IsZero() {
		t.Fatalf("execution report snapshot has no generated id: %+v", got)
	}
	if result.ReportID != got.ExternalID {
		t.Fatalf("result id = %q, request id = %q", result.ReportID, got.ExternalID)
	}
	if detail.Events[0].ExternalID == got.ExternalID {
		t.Fatalf("event id reused report id %q", got.ExternalID)
	}
	want.ExternalID = got.ExternalID
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("execution report snapshot = %+v, want %+v", got, want)
	}
	if len(eng.execReportCalls) != 1 ||
		eng.execReportCalls[0].Account != order.Account ||
		eng.execReportCalls[0].BaseAsset != order.BaseAsset ||
		eng.execReportCalls[0].QuoteAsset != order.QuoteAsset ||
		eng.execReportCalls[0].Side != order.Side ||
		len(eng.execReportCalls[0].Lock) == 0 ||
		eng.execReportRemainders[0] != "2" {
		t.Fatalf("engine input was not enriched from order: %+v", eng.execReportCalls)
	}
}

func TestLocalNode_ApplyExecutionReportPersistsWorkflowStatusesWithoutEngine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status domain.OrderStatus
		event  domain.OrderEventType
	}{
		{domain.OrderStatusSubmitted, domain.OrderEventSubmitted},
		{domain.OrderStatusAccepted, domain.OrderEventPreTradeAccepted},
		{domain.OrderStatusCommitted, domain.OrderEventCommitted},
	}
	for _, tc := range cases {
		t.Run(string(tc.status), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			reportID := domain.ExternalID("workflow-report-" + string(tc.status))

			const id domain.AccountID = "acc-1"
			order := testOrder(t, st, id)
			result, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
				ExternalID:  reportID,
				Order:       order.ExternalID,
				OrderStatus: tc.status,
			}, testCaller)

			if err != nil {
				t.Fatalf("ApplyExecutionReport: %v", err)
			}
			if len(result.Blocks) != 0 || len(result.Outcomes) != 0 || result.Persistence != nil {
				t.Fatalf("result = %+v, want no engine result", result)
			}
			if result.ReportID != reportID {
				t.Fatalf("result report id = %q, want %q", result.ReportID, reportID)
			}
			if len(eng.execReportCalls) != 0 {
				t.Fatalf("workflow status reached engine: %+v", eng.execReportCalls)
			}
			detail, err := st.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Status != tc.status {
				t.Fatalf("order status = %q, want %q", detail.Order.Status, tc.status)
			}
			if detail.Order.Leaves != "2" {
				t.Fatalf("leaves = %q, want unchanged 2", detail.Order.Leaves)
			}
			if len(detail.Events) != 1 || detail.Events[0].Type != tc.event {
				t.Fatalf("events = %+v, want [%s]", detail.Events, tc.event)
			}
			request := detail.Events[0].Payload.ExecutionReport
			if request == nil || request.ExternalID != reportID {
				t.Fatalf("event report snapshot = %+v, want id %q", request, reportID)
			}
			if detail.Events[0].ExternalID == reportID {
				t.Fatalf("event reused report id %q", reportID)
			}
		})
	}
}

func TestLocalNode_WorkflowReportTransitions(t *testing.T) {
	t.Parallel()
	workflow := []domain.OrderStatus{
		domain.OrderStatusSubmitted, domain.OrderStatusAccepted, domain.OrderStatusCommitted,
	}
	back := map[domain.OrderStatus][]domain.OrderStatus{
		domain.OrderStatusPartiallyFilled: workflow,
	}
	for _, from := range append(slices.Clone(workflow), domain.OrderStatusPartiallyFilled) {
		for _, to := range workflow {
			t.Run(string(from)+"/"+string(to), func(t *testing.T) {
				ctx := context.Background()
				eng := newFakeEngine()
				n, st := newTestNode(t, eng)
				order := testOrderInStatus(t, st, "acc-1", from)
				before, err := st.GetOrder(ctx, order.ExternalID)
				if err != nil {
					t.Fatal(err)
				}
				report := domain.ExecutionReportInput{Order: order.ExternalID, OrderStatus: to}
				if !slices.Contains(back[from], to) {
					for repeat := 1; repeat <= 2; repeat++ {
						if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), report, testCaller); err != nil {
							t.Fatal(err)
						}
						after, err := st.GetOrder(ctx, order.ExternalID)
						if err != nil || after.Order.Status != to || len(after.Events) != repeat {
							t.Fatalf("order = %+v, error = %v", after, err)
						}
					}
					return
				}
				for _, fee := range []*domain.Commission{nil, {Amount: "1", Currency: "USD"}, {Amount: "1", Currency: "UNKNOWN_FEE"}} {
					report.Commission = fee
					for _, force := range []bool{false, true} {
						report.Force = force
						_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), report, testCaller)
						if !errors.Is(err, domain.ErrConflict) {
							t.Fatalf("fee=%v force=%t: got %v, want conflict", fee, force, err)
						}
						after, err := st.GetOrder(ctx, order.ExternalID)
						if _, ok, err := st.GetAsset(ctx, "UNKNOWN_FEE"); err != nil || ok {
							t.Fatalf("rejected report registered currency: %v, %v", ok, err)
						}
						if err != nil || !reflect.DeepEqual(after, before) || len(eng.execReportCalls) != 0 {
							t.Fatalf("rejected report mutated order or reached engine: %+v, %v", after, err)
						}
					}
				}
			})
		}
	}
}

func TestLocalNode_ApplyExecutionReportRejectsInvalidWorkflowReport(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   domain.ExecutionReportInput
	}{
		{
			name: "lock price",
			in: domain.ExecutionReportInput{
				LockPrice:   "400",
				OrderStatus: domain.OrderStatusSubmitted,
			},
		},
		{
			name: "opaque lock",
			in: domain.ExecutionReportInput{
				Lock:        []byte{1},
				OrderStatus: domain.OrderStatusAccepted,
			},
		},
		{
			name: "commission with lock price",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "1",
				LockPrice:      "400",
				Commission: &domain.Commission{
					Amount:   "-1",
					Currency: "USD",
				},
				OrderStatus: domain.OrderStatusCommitted,
			},
		},
		{
			name: "malformed leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "not-a-number",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "negative leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "-1",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "exponent leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: "1e3",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
		{
			name: "padded leaves",
			in: domain.ExecutionReportInput{
				LeavesQuantity: " 1 ",
				OrderStatus:    domain.OrderStatusCommitted,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			order := testOrder(t, st, "acc-1")
			in := tc.in
			in.Order = order.ExternalID

			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), in, testCaller); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("ApplyExecutionReport error = %v, want ErrInvalid", err)
			}
			if len(eng.execReportCalls) != 0 {
				t.Fatalf(
					"invalid workflow report reached account pipeline: engine=%+v",
					eng.execReportCalls,
				)
			}
			detail, err := st.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Status != order.Status || len(detail.Events) != 0 {
				t.Fatalf("invalid workflow report mutated order: %+v", detail)
			}
		})
	}
}

// A workflow report never reaches the engine, but it is still a caller report:
// its leaves is written onto the order verbatim, exactly as the engine-settled
// path writes it, and never left behind at the previous recorded value.
func TestLocalNode_ApplyExecutionReportWorkflowLeavesRecordsCallerValue(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		LeavesQuantity: "1.23000",
		OrderStatus:    domain.OrderStatusAccepted,
	}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("workflow report reached engine: %+v", eng.execReportCalls)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "1.23000" {
		t.Fatalf("order leaves = %q, want caller leaves 1.23000", detail.Order.Leaves)
	}
	if len(detail.Events) != 1 ||
		detail.Events[0].Payload.LeavesQuantity != "1.23000" {
		t.Fatalf("events = %+v, want reported leaves 1.23000", detail.Events)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(execution report): %v", err)
	}
	if len(rows) != 1 ||
		!strings.Contains(rows[0].Detail.Text, "remaining 1.23000,") ||
		strings.Contains(rows[0].Detail.Text, "reservationRemainder=") ||
		strings.Contains(rows[0].Detail.Text, "reservedAmountBefore=") ||
		strings.Contains(rows[0].Detail.Text, "reservedAmountKind=") {
		t.Fatalf("workflow execution-report audit = %+v", rows)
	}
}

// Commission routes a workflow report through the adapter but activates no
// leaves rule. Optional request leaves is persisted and never selected as the
// adapter stored reservation.
func TestLocalNode_ApplyExecutionReportWorkflowCommissionLeaves(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		leaves     string
		wantStored string
	}{
		{name: "absent", wantStored: "2"},
		{name: "supplied", leaves: "1.23000", wantStored: "1.23000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			order := testOrder(t, st, "acc-1")
			if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(),
				domain.ExecutionReportInput{
					Order:          order.ExternalID,
					LeavesQuantity: tc.leaves,
					Commission: &domain.Commission{
						Amount:   "-1",
						Currency: "USD",
					},
					OrderStatus: domain.OrderStatusAccepted,
				}, testCaller); err != nil {
				t.Fatalf("ApplyExecutionReport: %v", err)
			}
			if len(eng.execReportCalls) != 1 {
				t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
			}
			input := eng.execReportCalls[0]
			if input.LeavesQuantity != tc.leaves || eng.execReportRemainders[0] != "2" {
				t.Fatalf("adapter input = %+v, reservation remainder = %q, want request leaves %q and stored reservation 2", input, eng.execReportRemainders[0], tc.leaves)
			}
			detail, err := st.GetOrder(ctx, order.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Leaves != tc.wantStored {
				t.Fatalf("order leaves = %q, want %q", detail.Order.Leaves, tc.wantStored)
			}
		})
	}
}

func TestLocalNode_ApplyExecutionReportNilPersistenceErrors(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.emptyExecReportPersistence = true
	st := newMemoryStore("node.db")
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var fatalErr error
	n := newTestNodeWithStore(
		t,
		st,
		eng,
		func(err error) { fatalErr = err },
	)
	realm := n.realm

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, realm, id)

	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller)

	if errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyExecutionReport nil persistence = %v, must hide ErrInvalid", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("ApplyExecutionReport nil persistence = %v, want retry-unsafe marker", err)
	}
	if fatalErr == nil || errors.Is(fatalErr, domain.ErrInvalid) || !strings.Contains(
		fatalErr.Error(), "post-engine persistence failure",
	) {
		t.Fatalf("fatal error = %v, want post-engine persistence failure", fatalErr)
	}

	detail, err := realm.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != order.Status || detail.Order.Leaves != order.Leaves {
		t.Fatalf("order = %+v, want status/leaves unchanged from %+v",
			detail.Order, order)
	}
	if len(detail.Events) != 0 || len(detail.Trades) != 0 {
		t.Fatalf("detail = %+v, want no events or trades", detail)
	}
}

// TestLocalNode_PartialFillCancellationUsesPreReportReservation verifies that a
// terminal cancellation sends the order's reservation remainder after the
// partial fill, then persists the caller-reported cancellation leaves.
func TestLocalNode_PartialFillCancellationUsesPreReportReservation(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)
	eng.execReportOutcomes = []engine.BalanceOutcome{{
		Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "-1"},
	}}
	if order.Leaves != "2" {
		t.Fatalf("initial leaves = %q, want 2", order.Leaves)
	}

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		BaseAsset:      "AAPL",
		QuoteAsset:     "USD",
		Side:           domain.OrderSideBuy,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "1",
		OrderStatus:    domain.OrderStatusPartiallyFilled,
	}, testCaller); err != nil {
		t.Fatalf("partial fill: %v", err)
	}
	partial, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder partial: %v", err)
	}
	if partial.Order.Status != domain.OrderStatusPartiallyFilled {
		t.Fatalf("status = %q, want partially_filled", partial.Order.Status)
	}
	if partial.Order.Leaves != "1" || partial.Order.ReservedQuantity != "1" {
		t.Fatalf("leaves after partial = %q, want 1", partial.Order.Leaves)
	}
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusCancelled,
	}, testCaller); err != nil {
		t.Fatalf("cancellation: %v", err)
	}
	cancelled, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder cancellation: %v", err)
	}
	if cancelled.Order.Status != domain.OrderStatusCancelled {
		t.Fatalf("status = %q, want cancelled", cancelled.Order.Status)
	}
	if cancelled.Order.Leaves != "0" || cancelled.Order.ReservedQuantity != "0" {
		t.Fatalf("leaves after cancellation = %q, want 0", cancelled.Order.Leaves)
	}
	if len(eng.execReportCalls) != 2 {
		t.Fatalf("engine calls = %+v, want two", eng.execReportCalls)
	}
	if eng.execReportRemainders[1] != "1" {
		t.Fatalf(
			"terminal reservation remainder = %q",
			eng.execReportRemainders[1],
		)
	}
}

func TestReservationAfterOmittedLeg(t *testing.T) {
	for _, tc := range []struct {
		kind             domain.OrderAmountKind
		price, qty, want string
	}{
		{domain.OrderAmountKindQuantity, "80", "0", "5"},
		{domain.OrderAmountKindQuantity, "0", "1", "0"},
		{domain.OrderAmountKindVolume, "0", "6", "5"},
		{domain.OrderAmountKindVolume, "-80", "1", "0"},
		{domain.OrderAmountKindVolume, "0.0000000000000000000000000001", "1", "0"},
		{domain.OrderAmountKindVolume, "79228162514264337593543950335", "2", "0"},
	} {
		order := domain.Order{AmountKind: tc.kind, AmountValue: "500", Lock: fakeStoredLock(t),
			ReservedQuantity: "5", Side: domain.OrderSideBuy, BaseAsset: "AAPL"}
		// The persistence payload is not a second source of spend.
		report := engine.ExecutionReportPersistence{Trade: &domain.Trade{}, OrderStatus: domain.OrderStatusPartiallyFilled}
		eng := newFakeEngine()
		eng.execReportVolume = "500"
		typed, err := eng.ExecutionReportModel(domain.ExecutionReportInput{
			Account: "acc-1", BaseAsset: order.BaseAsset, QuoteAsset: "USD", Side: order.Side,
			FillPrice: tc.price, FillQuantity: tc.qty,
		}, domain.OrderDetail{Order: order})
		if err != nil {
			t.Fatal(err)
		}
		_, consumes, err := reportReservation(typed, &order, false)
		if err != nil {
			t.Fatal(err)
		}
		got, err := reservationAfterOutcomes(order, report, consumes)
		if err != nil || got != tc.want {
			t.Errorf("%s omitted leg at %s: got %q, %v, want %s", tc.kind, tc.price, got, err, tc.want)
		}
	}
}

func TestCorruptReportOrderStopsBeforeSettlement(t *testing.T) {
	for _, tc := range []struct {
		field  string
		change func(*domain.Order)
	}{
		{"base asset", func(o *domain.Order) { o.BaseAsset = "" }},
		{"side", func(o *domain.Order) { o.Side = "" }},
		{"amount kind", func(o *domain.Order) { o.AmountKind = "" }},
		{"amount value", func(o *domain.Order) { o.AmountValue = "1e2" }},
		{"reservation", func(o *domain.Order) { o.ReservedQuantity = "bad" }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			o := testOrder(t, st, "acc-1")
			n.realm = &corruptReportRealm{RealmStore: n.realm, change: tc.change}
			_, err := n.ApplyExecutionReport(context.Background(), NewMutationKey(), domain.ExecutionReportInput{
				Order: o.ExternalID, FillQuantity: "0.0000000000000000000000000001", FillPrice: "1",
				LeavesQuantity: "1", OrderStatus: domain.OrderStatusPartiallyFilled,
			}, testCaller)
			if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), o.ExternalID.String()) {
				t.Fatalf("stored %s error = %v", tc.field, err)
			}
			if eng.preTradeCalls != 0 || len(eng.execReportModels) != 0 {
				t.Fatalf("pre-trade calls %d, reports %d", eng.preTradeCalls, len(eng.execReportModels))
			}
		})
	}
}

type corruptReportRealm struct {
	store.RealmStore
	change func(*domain.Order)
}

func (r *corruptReportRealm) GetOrderState(ctx context.Context, id domain.ExternalID) (domain.Order, error) {
	order, err := r.RealmStore.GetOrderState(ctx, id)
	if err == nil {
		r.change(&order)
	}
	return order, err
}

func (r *corruptReportRealm) GetOrder(ctx context.Context, id domain.ExternalID) (domain.OrderDetail, error) {
	d, err := r.RealmStore.GetOrder(ctx, id)
	if err == nil {
		r.change(&d.Order)
	}
	return d, err
}

// The SDK settles the outgoing leg first and attempts a final release even
// after a failed fill. Vary the account leg independently of the order.
func TestOrderReservationAfterOutcomes(t *testing.T) {
	check := func(t *testing.T, side domain.OrderSide, status domain.OrderStatus, timing string, stored, leg, fill int) {
		t.Helper()
		terminal := status == domain.OrderStatusFilled
		if fill == 0 {
			// A sale can overflow when cancellation returns held to available.
			failedRelease := timing == "before" && terminal && stored > 0 && side == domain.OrderSideSell && leg > 0
			if timing != "none" && !failedRelease {
				return
			}
			if terminal {
				status = domain.OrderStatusCancelled
			} else {
				status = domain.OrderStatusCommitted
			}
		}
		order := domain.Order{AmountKind: domain.OrderAmountKindQuantity, BaseAsset: "BASE", Side: side, ReservedQuantity: strconv.Itoa(stored)}
		report := engine.ExecutionReportPersistence{OrderStatus: status}
		if fill > 0 {
			report.Trade = &domain.Trade{Quantity: strconv.Itoa(fill), Price: "10", LockPrice: "10", Side: side}
		}
		applied := timing == "none" || timing == "after"
		baseFilled := fill > 0 && (applied || timing == "mid" && side == domain.OrderSideSell)
		quoteFilled := fill > 0 && (applied || timing == "mid" && side == domain.OrderSideBuy)
		if timing == "after" {
			report.Blocks = []domain.AccountBlock{{Code: domain.RejectCodePnlKillSwitchTriggered}}
		} else if !applied {
			report.Blocks = []domain.AccountBlock{{Code: domain.RejectCodeArithmeticOverflow}}
		}
		release := 0
		if terminal && (fill > 0 || timing == "none") {
			release = max(stored-fill, 0)
		}
		requested := release
		if baseFilled {
			requested += fill
		}
		consumed := min(requested, max(leg, 0))
		absolute := leg - consumed
		var base, quote domain.AdjustmentOutcomeAccepted
		if consumed > 0 {
			delta, result := strconv.Itoa(-consumed), strconv.Itoa(absolute)
			if side == domain.OrderSideBuy {
				base.IncomingDelta, base.IncomingResult = delta, result
			} else {
				base.HeldDelta, base.HeldResult = delta, result
			}
		}
		// A fill can change available even when both reservation fields
		// are absent. Sales credit the covered quantity back to available.
		available := 0
		if side == domain.OrderSideSell {
			available = consumed
			if baseFilled {
				available -= fill
			}
		} else if baseFilled {
			available = fill
		}
		if available != 0 {
			base.BalanceDelta, base.BalanceResult = strconv.Itoa(available), strconv.Itoa(10+available)
		}
		if available != 0 || consumed > 0 {
			report.Balances = append(report.Balances, domain.BalanceSettlement{Asset: "BASE", Outcome: base})
		}
		// The shared quote bucket covers every fill at the lock price.
		// Releasing held cash credits available. A sale credits proceeds.
		quoteFill := 0
		if quoteFilled {
			quoteFill = 10 * fill
		}
		if drained := quoteFill + 10*release; drained > 0 {
			delta, result := strconv.Itoa(-drained), strconv.Itoa(70-drained)
			credit := quoteFill
			if side == domain.OrderSideBuy {
				quote.HeldDelta, quote.HeldResult = delta, result
				credit = 10 * release
			} else {
				quote.IncomingDelta, quote.IncomingResult = delta, result
			}
			if credit > 0 {
				quote.BalanceDelta, quote.BalanceResult = strconv.Itoa(credit), strconv.Itoa(100+credit)
			}
			report.Balances = append(report.Balances, domain.BalanceSettlement{Asset: "QUOTE", Outcome: quote})
		}
		defer func() {
			if t.Failed() {
				t.Logf("stored=%d leg=%d fill=%d consumed=%d", stored, leg, fill, consumed)
			}
		}()
		next, err := reservationAfterOutcomes(order, report, fill > 0)
		got, parseErr := strconv.Atoi(next)
		if err != nil || parseErr != nil {
			t.Fatalf("reservation = %q, err %v, parse %v", next, err, parseErr)
		}
		// Track this order's initial coverage through settlement and release.
		// A block with no reported consumption leaves the coverage unknown.
		unknown := timing != "none" && consumed == 0
		outstanding := min(stored, max(leg, 0))
		if baseFilled {
			outstanding = max(outstanding-fill, 0)
		}
		outstanding = max(outstanding-release, 0)
		switch {
		case got < 0:
			t.Fatal("negative reservation", got)
		case consumed > 0 && got > max(absolute, 0):
			t.Fatalf("reservation %d exceeds reported leg %d", got, absolute)
		case terminal && timing == "none" && got != 0:
			t.Fatalf("unblocked terminal reservation = %d, want 0", got)
		case baseFilled && !unknown && got > max(stored-fill, 0):
			t.Fatalf("reservation %d exceeds unfilled quantity %d", got, max(stored-fill, 0))
		case unknown || !terminal && fill == 0:
			if got != stored {
				t.Fatalf("untouched reservation = %d, want %d", got, stored)
			}
		case got != outstanding:
			t.Fatalf("reservation = %d, want outstanding %d", got, outstanding)
		}
	}
	for _, side := range []domain.OrderSide{domain.OrderSideBuy, domain.OrderSideSell} {
		for _, status := range []domain.OrderStatus{domain.OrderStatusPartiallyFilled, domain.OrderStatusFilled} {
			for _, timing := range []string{"none", "before", "mid", "after"} {
				t.Run(string(side)+"/"+string(status)+"/"+timing, func(t *testing.T) {
					for stored := 0; stored <= 5; stored++ {
						for leg := -1; leg <= 7; leg++ {
							for fill := 0; fill <= 6; fill++ {
								check(t, side, status, timing, stored, leg, fill)
							}
						}
					}
				})
			}
		}
	}
	// Immediate settlement merges the initial reservation into the report.
	order := domain.Order{AmountKind: domain.OrderAmountKindQuantity, BaseAsset: "BASE", Side: domain.OrderSideBuy, ReservedQuantity: "0"}
	report := engine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatusFilled,
		Trade:       &domain.Trade{Quantity: "2", Side: domain.OrderSideBuy, Price: "10", LockPrice: "10"},
		Blocks:      []domain.AccountBlock{{Code: domain.RejectCodeArithmeticOverflow}},
		Balances: []domain.BalanceSettlement{
			{Asset: "QUOTE", Outcome: domain.AdjustmentOutcomeAccepted{
				BalanceDelta: "-20", BalanceResult: "80", HeldDelta: "20", HeldResult: "20",
			}},
			{Asset: "BASE", Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "2", IncomingResult: "5"}},
		},
	}
	if got, err := reservationAfterOutcomes(order, report, false); err != nil || got != "2" {
		t.Fatalf("blocked immediate reservation = %q, err %v, want 2", got, err)
	}

	// A cancellation can debit a fee before the base release overflows.
	order = domain.Order{AmountKind: domain.OrderAmountKindQuantity, BaseAsset: "BASE", Side: domain.OrderSideSell, ReservedQuantity: "2"}
	report = engine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatusCancelled,
		Commission:  &domain.Commission{Currency: "FEE", Amount: "1"},
		Blocks:      []domain.AccountBlock{{Code: domain.RejectCodeArithmeticOverflow}},
		Balances: []domain.BalanceSettlement{
			{Asset: "FEE", Outcome: domain.AdjustmentOutcomeAccepted{BalanceDelta: "-1", BalanceResult: "3"}},
		},
	}
	if got, err := reservationAfterOutcomes(order, report, false); err != nil || got != "2" {
		t.Fatalf("blocked fee-only cancellation reservation = %q, err %v, want 2", got, err)
	}

	order = domain.Order{AmountKind: domain.OrderAmountKindQuantity, BaseAsset: "BASE", Side: domain.OrderSideBuy, ReservedQuantity: "3"}
	report = engine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatusPartiallyFilled,
		Trade:       &domain.Trade{Quantity: "0", Side: domain.OrderSideBuy, Price: "10", LockPrice: "10"},
	}
	if got, err := reservationAfterOutcomes(order, report, false); err != nil || got != "3" {
		t.Fatalf("zero-fill reservation = %q, err %v, want 3", got, err)
	}

	report = engine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatusPartiallyFilled,
		Trade:       &domain.Trade{Quantity: "1", Side: domain.OrderSideBuy, Price: "10", LockPrice: "10"},
		Balances: []domain.BalanceSettlement{
			{Asset: "BASE", Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "-1", IncomingResult: "2"}},
			// A proceeds-only entry on short cover maps to an empty outcome.
			{Asset: "BASE"},
		},
	}
	if got, err := reservationAfterOutcomes(order, report, true); err != nil || got != "2" {
		t.Fatalf("short-cover reservation = %q, err %v, want 2", got, err)
	}
}

func TestReservationRejectsInvalidBalanceOutcomes(t *testing.T) {
	order := domain.Order{AmountKind: domain.OrderAmountKindQuantity, BaseAsset: "BASE", Side: domain.OrderSideSell, ReservedQuantity: "2"}
	report := engine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatusFilled,
		Blocks:      []domain.AccountBlock{{Code: domain.RejectCodeArithmeticOverflow}},
		Balances: []domain.BalanceSettlement{{
			Asset: "BASE", Outcome: domain.AdjustmentOutcomeAccepted{HeldDelta: "-1", HeldResult: "invalid"},
		}},
	}
	if _, err := reservationAfterOutcomes(order, report, false); err == nil || !strings.Contains(err.Error(), "reservation result") {
		t.Fatalf("invalid held result: got %v, want reservation result error", err)
	}
	report.Balances[0].Outcome = domain.AdjustmentOutcomeAccepted{HeldDelta: "invalid", HeldResult: "1"}
	if _, err := reservationAfterOutcomes(order, report, false); err == nil || !strings.Contains(err.Error(), "reservation delta") {
		t.Fatalf("invalid held delta: got %v, want reservation delta error", err)
	}
}

func TestLocalNode_ApplyExecutionReportRejectsInvalidStatusBeforeEngine(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := testOrder(t, st, id)

	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:        order.ExternalID,
		BaseAsset:    "AAPL",
		QuoteAsset:   "USD",
		Side:         domain.OrderSideBuy,
		FillQuantity: "1",
		FillPrice:    "400",
		LockPrice:    "400",
		Force:        true,
		OrderStatus:  domain.OrderStatus("bogus"),
	}, testCaller)

	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyExecutionReport invalid status = %v, want invalid", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("invalid status reached engine: %+v", eng.execReportCalls)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != order.Status {
		t.Fatalf("order status = %q, want unchanged %q", detail.Order.Status, order.Status)
	}
}

func TestLocalNode_ApplyExecutionReportRejectsFillOnWorkflowStatus(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")
	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:        order.ExternalID,
		FillQuantity: "1",
		FillPrice:    "400",
		OrderStatus:  domain.OrderStatusAccepted,
	}, testCaller)

	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyExecutionReport = %v, want invalid", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("workflow fill reached engine: %+v", eng.execReportCalls)
	}
}

func TestLocalNode_TerminalFillReleasesOwnRemainderAndPreservesReportedLeaves(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	order := testOrder(t, st, id)
	_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:          order.ExternalID,
		FillQuantity:   "1",
		FillPrice:      "400",
		LeavesQuantity: "0",
		OrderStatus:    domain.OrderStatusFilled,
	}, testCaller)

	if err != nil {
		t.Fatalf("ApplyExecutionReport terminal fill: %v", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
	}
	if got := eng.execReportRemainders[0]; got != "2" {
		t.Fatalf("terminal fill opening reservation = %q, want 2", got)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(detail.Events) != 1 || detail.Events[0].Type != domain.OrderEventFill {
		t.Fatalf("events = %+v, want [fill]", detail.Events)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(execution report): %v", err)
	}
	if len(rows) != 1 ||
		!strings.Contains(rows[0].Detail.Text, "remaining 0,") ||
		!strings.Contains(rows[0].Detail.Text, "reservedAmountKind=quantity") {
		t.Fatalf("terminal fill audit = %+v", rows)
	}
}

// Every fill requires request leaves, including terminal filled reports. The
// recorded order value cannot satisfy that caller contract.
func TestLocalNode_TerminalFillWithoutLeavesIsRejected(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	order := testOrder(t, st, id)
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:        order.ExternalID,
		FillQuantity: "1",
		FillPrice:    "400",
		OrderStatus:  domain.OrderStatusFilled,
	}, testCaller); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ApplyExecutionReport terminal fill without leaves = %v, want ErrInvalid", err)
	}
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("invalid fill reached engine: %+v", eng.execReportCalls)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Status != order.Status || detail.Order.Leaves != order.Leaves {
		t.Fatalf("order = %+v, want unchanged from %+v", detail.Order, order)
	}
}

// externalID derives a deterministic, canonical external id from a short label
// so a test can supply a stable handle and reuse it (e.g. to provoke a
// duplicate).
func externalID(t *testing.T, label string) domain.ExternalID {
	t.Helper()
	id := domain.ExternalID(label)
	if err := domain.ValidateExternalID(id.String()); err != nil {
		t.Fatalf("externalID(%q) not canonical: %v", label, err)
	}
	return id
}

// TestNewLocalNode_SeedsBuildAndAudits verifies the constructor seeds the
// engine build from the store snapshot and writes one startup hydrate audit
// row. The store is pre-populated before the node is built so the seed is
// non-empty.

func TestLocalNode_ConcurrentPreparedReportDuplicate(t *testing.T) {
	for _, status := range []domain.OrderStatus{domain.OrderStatusFilled, domain.OrderStatusAccepted} {
		t.Run(string(status), func(t *testing.T) {
			st := newMemoryStore("node.db")
			eng := newFakeEngine()
			n := newTestNodeWithStore(t, st, eng, func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) })
			ctx := context.Background()
			order := testOrder(t, st.realm, "acc-1")
			in := domain.ExecutionReportInput{ExternalID: "racing-report", Order: order.ExternalID, OrderStatus: status}
			requiresEngine := status == domain.OrderStatusFilled
			if requiresEngine {
				in.FillQuantity, in.FillPrice, in.LeavesQuantity, in.LockPrice = "2", "400", "0", "400"
			}
			// Both callers pass the initial transition check before either can persist.
			for i := 0; i < 2; i++ {
				if err := requireReportTransition(order.Status, in); err != nil {
					t.Fatal(err)
				}
			}
			start := make(chan struct{})
			results := make(chan error, 2)
			for i := 0; i < 2; i++ {
				go func() {
					<-start
					_, err := n.applyExecutionReport(ctx, in, testCaller, requiresEngine, nil)
					results <- err
				}()
			}
			close(start)
			first, second := <-results, <-results
			if first != nil {
				first, second = second, first
			}
			if first != nil || !errors.Is(second, domain.ErrAlreadyExists) {
				t.Fatalf("report results: %v, %v", first, second)
			}
			if requiresEngine && len(eng.execReportCalls) != 1 {
				t.Fatalf("engine calls: %d", len(eng.execReportCalls))
			}
		})
	}
}

// Import a report after the early lookup has observed its absence.
type importedExecutionReportRealm struct {
	store.RealmStore
	order  domain.Order
	checks int
}

func (r *importedExecutionReportRealm) ExecutionReportExists(ctx context.Context, id domain.ExternalID) (bool, error) {
	r.checks++
	exists, err := r.RealmStore.ExecutionReportExists(ctx, id)
	if err != nil || r.checks != 1 {
		return exists, err
	}
	_, err = r.RecordOrderSettlement(ctx, domain.OrderSettlement{
		ReportID: &id, Account: r.order.Account, Order: r.order.ExternalID,
		OrderStatus: r.order.Status, ReservedQuantity: r.order.ReservedQuantity,
	})
	return exists, err
}

func TestLocalNode_ReportImportedBetweenChecks(t *testing.T) {
	for _, status := range []domain.OrderStatus{domain.OrderStatusFilled, domain.OrderStatusAccepted} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			st := newMemoryStore("node.db")
			eng := newFakeEngine()
			var fatalErr error
			n := newTestNodeWithStore(t, st, eng, func(err error) { fatalErr = err })
			order := testOrder(t, st.realm, "acc-1")
			imported := &importedExecutionReportRealm{RealmStore: n.realm, order: order}
			n.realm = imported
			in := domain.ExecutionReportInput{ExternalID: "imported-report", Order: order.ExternalID, OrderStatus: status}
			requiresEngine := status == domain.OrderStatusFilled
			if requiresEngine {
				in.FillQuantity, in.FillPrice, in.LeavesQuantity, in.LockPrice = "2", "400", "0", "400"
			}
			_, err := n.applyExecutionReport(context.Background(), in, testCaller, requiresEngine, nil)
			if !errors.Is(err, domain.ErrAlreadyExists) || imported.checks != 2 {
				t.Fatalf("report: %v, checks %d", err, imported.checks)
			}
			if len(eng.execReportCalls) != 0 || fatalErr != nil {
				t.Fatalf("engine calls %d, fatal %v", len(eng.execReportCalls), fatalErr)
			}
		})
	}
}
