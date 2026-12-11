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

package trading_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/polltest"
)

type failingStore struct {
	trading.Store
	markErr error
	listErr error

	instrumentErr error
}

func (s failingStore) FindTradingInstrument(ctx context.Context, connection domain.ExternalID, base, quote string) (domain.TradingInstrument, bool, error) {
	if s.instrumentErr != nil {
		return domain.TradingInstrument{}, false, s.instrumentErr
	}
	return s.Store.FindTradingInstrument(ctx, connection, base, quote)
}

type postClaimStore struct {
	trading.Store
	readFail   atomic.Bool
	deleteFail atomic.Bool
	readErr    error
	deleteErr  error
	deleted    chan struct{}
}

func (s *postClaimStore) GetOrder(ctx context.Context, id domain.ExternalID) (domain.OrderDetail, error) {
	if s.readFail.Load() {
		return domain.OrderDetail{}, s.readErr
	}
	return s.Store.GetOrder(ctx, id)
}

func (s *postClaimStore) DeleteVenueOrder(ctx context.Context, id domain.ExternalID) error {
	if s.deleteFail.Load() {
		return s.deleteErr
	}
	if err := s.Store.DeleteVenueOrder(ctx, id); err != nil {
		return err
	}
	s.deleted <- struct{}{}
	return nil
}

func TestPostClaimRecovery(t *testing.T) {
	for _, recovery := range []string{"retry", "restart"} {
		for _, activity := range []string{"read-failure", "client-report", "client-fill", "fill-after-claim"} {
			t.Run(recovery+"/"+activity, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				order := f.submit("10")
				st := &postClaimStore{Store: f.st,
					readErr:   errors.New("post-claim order read failed"),
					deleteErr: errors.New("post-claim link delete failed"),
					deleted:   make(chan struct{}, 1)}
				cancelled := make(chan struct{}, 1)
				st.deleteFail.Store(activity != "read-failure")
				sink := func(ctx context.Context, in domain.ExecutionReportInput) error {
					claim := strings.HasSuffix(string(in.ExternalID), ":claim")
					if claim && activity == "fill-after-claim" {
						if err := f.sink(ctx, in); err != nil {
							return err
						}
					}
					if claim && activity != "read-failure" {
						report := domain.ExecutionReportInput{ExternalID: "client-report",
							Order: order.ExternalID, OrderStatus: domain.OrderStatusCommitted}
						if activity == "client-fill" || activity == "fill-after-claim" {
							report.OrderStatus = domain.OrderStatusPartiallyFilled
							report.FillQuantity, report.FillPrice, report.LeavesQuantity = "3", "2", "7"
						}
						if err := f.sink(ctx, report); err != nil {
							return err
						}
						if activity == "fill-after-claim" {
							return nil
						}
					}
					if err := f.sink(ctx, in); err != nil {
						return err
					}
					if claim && activity == "read-failure" {
						st.readFail.Store(true)
					}
					if strings.HasSuffix(string(in.ExternalID), ":done") {
						cancelled <- struct{}{}
					}
					return nil
				}
				r, err := trading.NewRuntime(f.registry, st, nil, sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
					slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
				must(t, err)
				must(t, r.Start(testCtx))
				f.runtime = r
				t.Cleanup(r.Stop)
				link, err := r.Send(testCtx, order.ExternalID, f.dest)
				wantErr := domain.ErrConflict
				if activity == "read-failure" {
					wantErr = st.readErr
				}
				if !errors.Is(err, wantErr) || link.SendAttempted {
					t.Fatalf("post-claim failure: link=%+v error=%v, want %v", link, err, wantErr)
				}
				stored, found, err := f.st.GetVenueOrder(testCtx, order.ExternalID)
				must(t, err)
				if !found || stored.SendAttempted || stored.VenueOrderID != "" {
					t.Fatalf("post-claim failure did not retain unattempted link: found=%t link=%+v", found, stored)
				}
				claimID := domain.ExternalID("trading:" + link.ClientOrderID + ":claim")
				claimed, err := f.st.ExecutionReportExists(testCtx, claimID)
				must(t, err)
				if claimed != (activity != "client-fill") {
					t.Fatalf("claim persisted = %t after %s", claimed, activity)
				}
				st.readFail.Store(false)
				st.deleteFail.Store(false)
				if recovery == "restart" {
					r.Stop()
					f.start()
					f.venue.push(trading.Event{Kind: trading.EventConnected})
					f.flush()
				} else {
					resolved := st.deleted
					if activity == "read-failure" {
						resolved = cancelled
					}
					<-resolved
				}
				detail := f.detail(order)
				doneID := domain.ExternalID("trading:" + link.ClientOrderID + ":done")
				done, err := f.st.ExecutionReportExists(testCtx, doneID)
				must(t, err)
				if activity == "read-failure" {
					if detail.Order.Status != domain.OrderStatusCancelled || !done {
						t.Fatalf("Officer-owned claim was not cancelled: status=%s done=%t", detail.Order.Status, done)
					}
					f.assertReleased(order)
				} else {
					_, found, err := f.st.GetVenueOrder(testCtx, order.ExternalID)
					must(t, err)
					if found || detail.Order.Status == domain.OrderStatusCancelled || done {
						t.Fatalf("conflicting claim was cancelled or retained: found=%t status=%s done=%t", found, detail.Order.Status, done)
					}
					if activity == "client-fill" || activity == "fill-after-claim" {
						if detail.Order.Status != domain.OrderStatusPartiallyFilled {
							t.Fatalf("partial fill status changed to %s", detail.Order.Status)
						}
						assertTrades(t, detail, []trading.Fill{makeFill("3", "3", "7", false)})
					}
				}
				if sends, lookups := f.venue.counts(); sends != 0 || lookups != 0 {
					t.Fatalf("unattempted claim contacted venue: sends=%d lookups=%d", sends, lookups)
				}
			})
		}
	}
}

func TestClaimReportFailure(t *testing.T) {
	for _, failure := range []string{"sink-error", "cancel-shortcut"} {
		t.Run(failure, func(t *testing.T) {
			f := newFixture(t)
			order := f.submit("10")
			claimErr := errors.New("claim report sink failed")
			if failure == "cancel-shortcut" {
				claimErr = domain.ErrVenueOrderManaged
			}
			claimAttempted := false
			sink := func(ctx context.Context, in domain.ExecutionReportInput) error {
				if strings.HasSuffix(string(in.ExternalID), ":claim") {
					claimAttempted = true
					if failure == "sink-error" {
						return claimErr
					}
					if _, _, err := f.n.CancelOrder(ctx, node.NewMutationKey(), order.ExternalID, "0", "", testCaller); err != nil {
						return err
					}
				}
				return f.sink(ctx, in)
			}
			r, err := trading.NewRuntime(f.registry, f.st, nil, sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
				slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			must(t, err)
			must(t, r.Start(testCtx))
			t.Cleanup(r.Stop)
			link, err := r.Send(testCtx, order.ExternalID, f.dest)
			if !claimAttempted || !errors.Is(err, claimErr) {
				t.Fatalf("claim failure not returned: attempted=%t error=%v, want %v", claimAttempted, err, claimErr)
			}
			_, found, err := f.st.GetVenueOrder(testCtx, order.ExternalID)
			must(t, err)
			if found {
				t.Fatal("failed claim retained a venue link")
			}
			claimed, err := f.st.ExecutionReportExists(testCtx,
				domain.ExternalID("trading:"+link.ClientOrderID+":claim"))
			must(t, err)
			if claimed || f.detail(order).Order.Status != domain.OrderStatusCommitted {
				t.Fatalf("failed claim changed order: claimed=%t status=%s", claimed, f.detail(order).Order.Status)
			}
			if sends, lookups := f.venue.counts(); sends != 0 || lookups != 0 || link.SendAttempted {
				t.Fatalf("failed claim contacted venue: sends=%d lookups=%d link=%+v", sends, lookups, link)
			}
		})
	}
}

func (s failingStore) MarkVenueOrderSendAttempted(ctx context.Context, id domain.ExternalID) error {
	if s.markErr != nil {
		return s.markErr
	}
	return s.Store.MarkVenueOrderSendAttempted(ctx, id)
}
func (s failingStore) ListTradingConnections(ctx context.Context) ([]domain.TradingConnection, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.Store.ListTradingConnections(ctx)
}

func TestMarkAttemptFailureIsRecoveredWithoutVenueCall(t *testing.T) {
	f := newFixture(t)
	errMark := errors.New("send marker storage failed")
	r, err := trading.NewRuntime(f.registry, failingStore{Store: f.st, markErr: errMark}, nil, f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
		slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	must(t, err)
	must(t, r.Start(testCtx))
	f.runtime = r
	t.Cleanup(r.Stop)
	order := f.submit("10")
	link, err := r.Send(testCtx, order.ExternalID, f.dest)
	if !errors.Is(err, errMark) || link.SendAttempted {
		t.Fatalf("mark failure link=%+v error=%v", link, err)
	}
	f.orderEvent(link)
	f.flush()
	if f.detail(order).Order.Status != domain.OrderStatusCancelled {
		t.Fatal("claimed unattempted order not cancelled")
	}
	sends, lookups := f.venue.counts()
	if sends != 0 || lookups != 0 {
		t.Fatalf("marker failure contacted venue: sends=%d lookups=%d", sends, lookups)
	}
	f.assertReleased(order)
}

func TestStartStoreFailure(t *testing.T) {
	f := newFixture(t)
	failed := errors.New("connection store unavailable")
	r, err := trading.NewRuntime(f.registry, failingStore{Store: f.st, listErr: failed}, nil, f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink, slog.Default())
	must(t, err)
	t.Cleanup(r.Stop)
	if err := r.Start(testCtx); !errors.Is(err, failed) {
		t.Fatalf("Start store error=%v", err)
	}
	sends, lookups := f.venue.counts()
	if sends != 0 || lookups != 0 {
		t.Fatal("failed Start contacted venue")
	}
}

func TestPendingRetryRetainsUnknownSendAfterPartialEvent(t *testing.T) {
	f := newFixture(t)
	f.venue.sendErr = errors.New("send timed out")
	f.start()
	order := f.submit("10")
	link, err := f.runtime.Send(testCtx, order.ExternalID, f.dest)
	if !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("unknown send error=%v", err)
	}
	a, b := makeFill("2", "2", "8", false), makeFill("3", "5", "5", false)
	f.fill(link, a)
	f.flush()
	if len(f.detail(order).Trades) != 1 {
		t.Fatal("partial stream fill was not applied")
	}
	// No further event: the pending unknown send must still be reconciled.
	f.venue.setSnapshot(link, trading.VenueStatusCancelled, "5", a, b)
	polltest.Until(func() bool {
		return f.detail(order).Order.Status == domain.OrderStatusCancelled
	})
	detail := f.detail(order)
	assertTrades(t, detail, []trading.Fill{a, b})
	stored, _, err := f.st.GetVenueOrder(testCtx, order.ExternalID)
	must(t, err)
	if stored.VenueOrderID == "" {
		t.Fatal("retry did not record venue acknowledgement")
	}
	f.assertReleased(order)
}

func TestStopInFlightLeavesRecoverableLink(t *testing.T) {
	f := newFixture(t)
	f.start()
	order := f.submit("10")
	entered := make(chan struct{})
	f.venue.onSend = func(ctx context.Context, _ trading.Order) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	result := make(chan struct{})
	go func() { _, _ = f.runtime.Send(testCtx, order.ExternalID, f.dest); close(result) }()
	<-entered
	f.runtime.Stop()
	<-result
	link, found, err := f.st.GetVenueOrder(testCtx, order.ExternalID)
	must(t, err)
	if !found || !link.SendAttempted || link.VenueOrderID != "" {
		t.Fatalf("stopped in-flight link=%+v", link)
	}
	f.venue.setSnapshot(link, trading.VenueStatusFilled, "10", makeFill("10", "10", "0", true))
	f.start()
	f.venue.push(trading.Event{Kind: trading.EventConnected})
	f.flush()
	if f.detail(order).Order.Status != domain.OrderStatusFilled {
		t.Fatal("restart did not recover interrupted send")
	}
	sends, _ := f.venue.counts()
	if sends != 1 {
		t.Fatalf("interrupted send resent: %d", sends)
	}
}

func TestAcknowledgedMissingOrderAndFilledWithoutFinalStayOpen(t *testing.T) {
	for _, kind := range []string{"missing", "nonfinal", "nonfinal-trade-id", "replaced", "mismatched-cumulative", "negative-leaves", "final-before-last"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			f.start()
			order := f.submit("10")
			link := f.send(order)
			fill := makeFill("3", "3", "7", false)
			switch kind {
			case "missing":
				f.venue.mu.Lock()
				delete(f.venue.snapshots, link.ClientOrderID)
				f.venue.mu.Unlock()
			case "nonfinal-trade-id":
				fill.VenueTradeID = "trade-1"
				f.venue.setSnapshot(link, trading.VenueStatusFilled, "3", fill)
			case "nonfinal":
				f.venue.setSnapshot(link, trading.VenueStatusFilled, "3", fill)
			case "replaced":
				f.venue.setSnapshot(link, trading.VenueStatusReplaced, "3", fill)
			case "mismatched-cumulative":
				fill.CumQuantity = "4"
				f.venue.setSnapshot(link, trading.VenueStatusCancelled, "4", fill)
			case "negative-leaves":
				fill.LeavesQuantity = "-1"
				f.venue.setSnapshot(link, trading.VenueStatusCancelled, "3", fill)
			case "final-before-last":
				fill.Final = true
				f.venue.setSnapshot(link, trading.VenueStatusFilled, "10", fill, makeFill("7", "10", "0", true))
			}
			f.orderEvent(link)
			f.flush()
			detail := f.detail(order)
			if domain.OrderStatusTerminal(detail.Order.Status) {
				t.Fatalf("anomaly %s terminalized order", kind)
			}
			want := 0
			if kind == "nonfinal" || kind == "nonfinal-trade-id" || kind == "replaced" {
				want = 1
			}
			if len(detail.Trades) != want {
				t.Fatalf("anomaly %s trades=%d want=%d", kind, len(detail.Trades), want)
			}
			if kind == "replaced" && !strings.Contains(f.logs.text(), "operator attention") {
				t.Fatal("replacement not logged")
			}
		})
	}
}

func TestReconcileTradeIDsReorderedHistory(t *testing.T) {
	for _, sequence := range []string{"ABC", "ACB", "BAC", "BCA", "CAB", "CBA"} {
		t.Run(sequence, func(t *testing.T) {
			f := newFixture(t)
			f.start()
			order := f.submit("10")
			link := f.send(order)
			fills := map[byte]trading.Fill{}
			for i, id := range []byte("ABC") {
				quantities := []string{"2", "3", "5"}
				prices := []string{"2", "3", "4"}
				fees := []string{"0.1", "0.2", "0.3"}
				fill := makeFill(quantities[i], "0", "0", false)
				fill.VenueTradeID = string(id)
				fill.Price = prices[i]
				fill.Commission = &domain.Commission{Amount: fees[i], Currency: "USD"}
				fills[id] = fill
			}
			first := fills['B']
			first.CumQuantity, first.LeavesQuantity = "3", "7"
			f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", first)
			if sequence == "ABC" {
				must(t, f.sink(testCtx, domain.ExecutionReportInput{
					ExternalID:   domain.ExternalID(domain.TradingRuntimeIDPrefix + link.ClientOrderID + ":fill:3"),
					VenueTradeID: first.VenueTradeID, Order: order.ExternalID, OrderStatus: domain.OrderStatusPartiallyFilled,
					FillQuantity: first.Quantity, FillPrice: first.Price, LeavesQuantity: first.LeavesQuantity, Commission: first.Commission,
				}))
			}
			f.orderEvent(link)
			f.flush()
			if len(f.detail(order).Trades) != 1 {
				t.Fatal("partial history was not booked")
			}
			f.orderEvent(link)
			f.flush()
			if len(f.detail(order).Trades) != 1 {
				t.Fatal("partial history booked twice")
			}
			cumulative := decimal.Zero
			all := []trading.Fill{}
			for i, id := range []byte(sequence) {
				fill := fills[id]
				qty, err := decimal.NewFromString(fill.Quantity)
				must(t, err)
				cumulative = cumulative.Add(qty)
				fill.CumQuantity = cumulative.String()
				fill.LeavesQuantity = decimal.NewFromInt(10).Sub(cumulative).String()
				fill.Final = i == len(sequence)-1
				all = append(all, fill)
			}
			f.venue.setSnapshot(link, trading.VenueStatusFilled, "10", all...)
			f.orderEvent(link)
			f.flush()
			f.orderEvent(link)
			f.flush()
			detail := f.detail(order)
			if detail.Order.Status != domain.OrderStatusFilled || len(detail.Trades) != 3 {
				t.Fatalf("status=%s trades=%d", detail.Order.Status, len(detail.Trades))
			}
			seen := map[string]bool{}
			for _, trade := range detail.Trades {
				if len(trade.VenueTradeID) != 1 || seen[trade.VenueTradeID] {
					t.Fatal("duplicate or absent venue trade")
				}
				seen[trade.VenueTradeID] = true
				want := fills[trade.VenueTradeID[0]]
				assertDecimal(t, trade.Quantity, want.Quantity)
				assertDecimal(t, trade.Price, want.Price)
				if trade.Commission == nil || trade.Commission.Currency != "USD" {
					t.Fatal("missing commission")
				}
				assertDecimal(t, trade.Commission.Amount, want.Commission.Amount)
			}
			f.assertReleased(order)
		})
	}
}

func TestReconcileTradeIDsContradictBookedHistory(t *testing.T) {
	for _, defect := range []string{"missing", "quantity", "price", "duplicate", "empty-id"} {
		t.Run(defect, func(t *testing.T) {
			f := newFixture(t)
			f.start()
			order := f.submit("10")
			link := f.send(order)
			booked := makeFill("3", "3", "7", false)
			booked.VenueTradeID = "B"
			f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", booked)
			f.orderEvent(link)
			f.flush()
			if len(f.detail(order).Trades) != 1 {
				t.Fatal("initial fill missing")
			}
			newFill := makeFill("2", "2", "8", false)
			newFill.VenueTradeID = "A"
			booked.CumQuantity, booked.LeavesQuantity = "5", "5"
			history := []trading.Fill{newFill, booked}
			total := "5"
			switch defect {
			case "missing":
				history = history[:1]
				total = "2"
			case "quantity":
				history[1].Quantity = "4"
				history[1].CumQuantity = "6"
				history[1].LeavesQuantity = "4"
				total = "6"
			case "price":
				history[1].Price = "3"
			case "duplicate":
				history[0].VenueTradeID = "B"
			case "empty-id":
				history[0].VenueTradeID = ""
			}
			f.venue.setSnapshot(link, trading.VenueStatusOpen, total, history...)
			f.orderEvent(link)
			f.flush()
			detail := f.detail(order)
			if len(detail.Trades) != 1 || detail.Trades[0].VenueTradeID != "B" || detail.Order.Status != domain.OrderStatusPartiallyFilled {
				t.Fatal("contradiction changed booked history")
			}
			if !strings.Contains(f.logs.text(), "venue trade") {
				t.Fatal("contradiction was not reported")
			}
		})
	}
}
