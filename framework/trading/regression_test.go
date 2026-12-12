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
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/trading"
)

type malformedTradeStore struct {
	trading.Store
	quantity string
	broken   atomic.Bool
}

func (s *malformedTradeStore) GetOrder(ctx context.Context, id domain.ExternalID) (domain.OrderDetail, error) {
	detail, err := s.Store.GetOrder(ctx, id)
	if err == nil && s.broken.Load() {
		detail.Trades = append(detail.Trades, domain.Trade{Quantity: s.quantity})
	}
	return detail, err
}

func TestVenueDataFailuresAreInternal(t *testing.T) {
	for _, defect := range []string{"decimal length", "decimal syntax", "nonpositive price", "commission leg", "missing commission", "commission currency", "event kind", "snapshot status", "stored trade quantity"} {
		t.Run(defect, func(t *testing.T) {
			f := newFixture(t)
			captured := make(chan error, 128)
			logger := slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{
				Level: slog.LevelDebug,
				ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
					if attr.Key == "error" {
						if err, ok := attr.Value.Any().(error); ok {
							captured <- err
						}
					}
					return attr
				},
			}))
			var st trading.Store = f.st
			corrupt := &malformedTradeStore{Store: f.st, quantity: "broken"}
			if defect == "stored trade quantity" {
				st = corrupt
			}
			r, err := trading.NewRuntime(f.registry, st, nil, f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink, logger)
			must(t, err)
			f.runtime = r
			must(t, r.Start(testCtx))
			defer r.Stop()
			order := f.submit("10")
			link := f.send(order)
			corrupt.broken.Store(true)
			fill := makeFill("3", "3", "7", false)
			switch defect {
			case "decimal length":
				fill.Quantity = ""
			case "decimal syntax":
				fill.Quantity = "1e0"
			case "nonpositive price":
				fill.Price = "0"
			case "commission leg":
				fill.CommissionLeg = "unknown"
			case "missing commission":
				fill.CommissionLeg = trading.CommissionLegBase
			case "commission currency":
				fill.Commission = &domain.Commission{Amount: "1"}
			}
			switch defect {
			case "event kind":
				f.venue.push(trading.Event{Kind: "unknown", Ref: trading.OrderRef{ClientOrderID: link.ClientOrderID}})
			case "snapshot status":
				f.venue.setSnapshot(link, "unknown", "0")
				f.orderEvent(link)
			default:
				f.fill(link, fill)
			}
			f.flush()
			count := len(captured)
			if count == 0 {
				t.Fatal("malformed venue or stored data produced no error")
			}
			for range count {
				err := <-captured
				if !internalFailureAnswer(err) {
					t.Errorf("venue data error = %v, want internal error", err)
				}
			}
			if detail := f.detail(order); len(detail.Trades) != 0 {
				t.Fatal("malformed data reached the report sink")
			}
		})
	}
}

func TestSendRechecksEligibility(t *testing.T) {
	for _, window := range []string{"pre-check", "claim"} {
		for _, activity := range []string{"confirm", "client-report", "client-fill"} {
			t.Run(window+"/"+activity, func(t *testing.T) {
				f := newFixture(t)
				order := f.submit("10")
				changeOrder := func() error {
					if activity == "confirm" {
						_, err := f.n.ConfirmOrder(testCtx, node.NewMutationKey(), order.ExternalID, testCaller)
						return err
					}
					in := domain.ExecutionReportInput{
						ExternalID: "client-report", Order: order.ExternalID,
						OrderStatus: domain.OrderStatusCommitted,
					}
					if activity == "client-fill" {
						in.OrderStatus = domain.OrderStatusPartiallyFilled
						in.FillQuantity, in.FillPrice, in.LeavesQuantity = "3", "2", "7"
					}
					return f.sink(testCtx, in)
				}
				if window == "pre-check" {
					f.venue.onPreCheck = func(context.Context, trading.Order) error {
						return changeOrder()
					}
					f.start()
				} else {
					sink := func(ctx context.Context, in domain.ExecutionReportInput) error {
						if strings.HasSuffix(string(in.ExternalID), ":claim") {
							if err := changeOrder(); err != nil {
								return err
							}
						}
						return f.sink(ctx, in)
					}
					r, err := trading.NewRuntime(f.registry, f.st, nil, sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
						slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
					must(t, err)
					must(t, r.Start(testCtx))
					f.runtime = r
					t.Cleanup(r.Stop)
				}
				link, err := f.runtime.Send(testCtx, order.ExternalID, f.dest)
				wantErr := domain.ErrConflict
				condition := "execution-report activity"
				switch activity {
				case "confirm":
					condition = "confirmed"
					if window == "claim" {
						wantErr = domain.ErrVenueOrderManaged
						condition = "managed by its trading venue"
					}
				case "client-fill":
					condition = "not committed"
					if window == "claim" {
						condition = `from "partially_filled" to "committed"`
					}
				}
				if !errors.Is(err, wantErr) {
					t.Fatalf("changed order send error = %v, want %v", err, wantErr)
				}
				if !strings.Contains(err.Error(), condition) {
					t.Fatalf("send error %v does not name %q", err, condition)
				}
				if sends, _ := f.venue.counts(); sends != 0 || link.SendAttempted {
					t.Fatalf("changed order was sent: sends=%d link=%+v", sends, link)
				}
				_, found, err := f.st.GetVenueOrder(testCtx, order.ExternalID)
				must(t, err)
				if found {
					t.Fatal("ineligible order retained an unattempted venue link")
				}
				if activity == "client-fill" &&
					f.detail(order).Order.Status != domain.OrderStatusPartiallyFilled {
					t.Fatal("client partial fill was rewritten by the claim")
				}
			})
		}
	}
}

type datedLinkStore struct {
	trading.Store
	createdAt time.Time
	failFind  *atomic.Bool
}

func (s datedLinkStore) FindVenueOrderByClientID(ctx context.Context, connection domain.ExternalID, coid string) (domain.VenueOrder, bool, error) {
	if s.failFind != nil && s.failFind.Swap(false) {
		return domain.VenueOrder{}, false, errors.New("temporary lookup failure")
	}
	link, found, err := s.Store.FindVenueOrderByClientID(ctx, connection, coid)
	link.CreatedAt = s.createdAt
	return link, found, err
}

func TestMissingVenueOrderGrace(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration
		want domain.OrderStatus
	}{
		{"within-grace", time.Minute, domain.OrderStatusCommitted},
		{"after-grace", 3 * time.Minute, domain.OrderStatusCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.venue.sendErr = errors.New("venue request timed out")
			failFind := &atomic.Bool{}
			st := datedLinkStore{Store: f.st, createdAt: time.Now().Add(-tc.age), failFind: failFind}
			r, err := trading.NewRuntime(f.registry, st, nil, f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
				slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			must(t, err)
			must(t, r.Start(testCtx))
			f.runtime = r
			t.Cleanup(r.Stop)
			order := f.submit("10")
			link, err := r.Send(testCtx, order.ExternalID, f.dest)
			if !errors.Is(err, domain.ErrUpstream) {
				t.Fatalf("unknown send = %v", err)
			}
			f.orderEvent(link)
			f.flush()
			if status := f.detail(order).Order.Status; status != tc.want {
				t.Fatalf("missing venue order at age %s: status=%s, want %s", tc.age, status, tc.want)
			}
			if tc.want == domain.OrderStatusCancelled {
				f.assertReleased(order)
				failFind.Store(true)
				f.venue.push(trading.Event{Kind: trading.EventOrder, Ref: trading.OrderRef{ClientOrderID: link.ClientOrderID, VenueOrderID: "late-venue-order"}})
				f.flush()
				// The failed read keeps the evidence for the next attempt.
				if account := f.account(); account.Blocked {
					t.Fatalf("account stopped before the order was read: %+v", account)
				}
				f.venue.push(trading.Event{Kind: trading.EventConnected})
				f.flush()
				if !strings.Contains(f.logs.text(), "venue execution after Officer order finished") || !strings.Contains(f.logs.text(), "late-venue-order") {
					t.Fatal("late venue order was silent or missing its venue ID")
				}
				if account := f.account(); !account.Blocked || !strings.Contains(account.BlockReason, "late-venue-order") {
					t.Fatalf("late venue order did not stop the account: %+v", account)
				}
			} else {
				if !strings.Contains(f.logs.text(), "within send grace") {
					t.Fatal("missing venue order did not remain pending during grace")
				}
				f.venue.setSnapshot(link, trading.VenueStatusFilled, "10", makeFill("10", "10", "0", true))
				f.orderEvent(link)
				f.flush()
				if f.detail(order).Order.Status != domain.OrderStatusFilled {
					t.Fatal("delayed venue request was not recovered during grace")
				}
				f.venue.push(trading.Event{Kind: trading.EventOrder, Ref: trading.OrderRef{ClientOrderID: link.ClientOrderID, VenueOrderID: "venue:" + link.ClientOrderID}})
				f.flush()
				if strings.Contains(f.logs.text(), "venue execution after Officer order finished") {
					t.Fatal("normal terminal event reported as anomaly")
				}
			}
		})
	}
}

// A venue that answers late has an order whose reservation and fills Officer no
// longer holds, so the account stops until an operator corrects its balances.
func TestLateVenueOrder(t *testing.T) {
	const venueID = "late-venue-order"
	event := func(link domain.VenueOrder) trading.Event {
		return trading.Event{Kind: trading.EventOrder, Ref: trading.OrderRef{ClientOrderID: link.ClientOrderID, VenueOrderID: venueID}}
	}
	for _, tc := range []struct {
		name     string
		status   trading.VenueStatus // Empty: the venue does not show the order.
		filled   string
		restart  bool
		noEvent  bool // The venue only answers when it is asked.
		noID     bool // The first event does not name the venue order.
		fill     bool // The first event is a fill.
		refusals int  // Attempts to stop the account that fail first.
		hidden   bool // The venue shows the order to the first attempt only.
		want     string
	}{
		{name: "open", status: trading.VenueStatusOpen, filled: "0", want: "open, 0 filled there"},
		{name: "filled", status: trading.VenueStatusFilled, filled: "10", want: "filled, 10 filled there"},
		{name: "fill-event", status: trading.VenueStatusFilled, filled: "10", fill: true, want: "filled, 10 filled there"},
		{name: "cancelled-after-fill", status: trading.VenueStatusCancelled, filled: "4", want: "cancelled, 4 filled there"},
		{name: "cancelled-empty", status: trading.VenueStatusCancelled, filled: "0"},
		{name: "unreadable", want: "in an unknown state"},
		{name: "after-restart", status: trading.VenueStatusOpen, filled: "0", restart: true, want: "open, 0 filled there"},
		{name: "after-restart-without-id", status: trading.VenueStatusOpen, filled: "0", restart: true, noID: true, want: "open, 0 filled there"},
		{name: "found-after-reconnect", status: trading.VenueStatusOpen, filled: "0", noEvent: true, want: "open, 0 filled there"},
		{name: "absent-after-reconnect", noEvent: true},
		{name: "held-by-policy", status: trading.VenueStatusOpen, filled: "0", refusals: 2, want: "open, 0 filled there"},
		{name: "hidden-after-refusal", status: trading.VenueStatusOpen, filled: "0", noEvent: true, refusals: 1, hidden: true, want: "in an unknown state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.venue.sendErr = errors.New("venue request timed out")
			st := datedLinkStore{Store: f.st, createdAt: time.Now().Add(-3 * time.Minute)}
			refusals := tc.refusals
			block := func(ctx context.Context, account domain.AccountID, reason string) error {
				if refusals > 0 {
					refusals--
					return fmt.Errorf("held by a policy: %w", domain.ErrConflict)
				}
				return f.blockSink(ctx, account, reason)
			}
			r, err := trading.NewRuntime(f.registry, st, nil, f.sink, f.adjustmentSink, f.feeSkipSink, block,
				slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			must(t, err)
			must(t, r.Start(testCtx))
			f.runtime = r
			t.Cleanup(r.Stop)
			order := f.submit("10")
			link, err := r.Send(testCtx, order.ExternalID, f.dest)
			if !errors.Is(err, domain.ErrUpstream) {
				t.Fatalf("unknown send = %v", err)
			}
			f.orderEvent(link)
			f.flush()
			f.assertReleased(order)
			if account := f.account(); account.Blocked {
				t.Fatalf("giving up stopped the account: %+v", account)
			}
			if tc.restart {
				must(t, r.Restart())
			}
			if tc.status != "" {
				var fills []trading.Fill
				if tc.filled != "0" {
					fills = append(fills, makeFill(tc.filled, tc.filled, "0", tc.status == trading.VenueStatusFilled))
				}
				f.venue.mu.Lock()
				f.venue.snapshots[link.ClientOrderID] = trading.Snapshot{VenueOrderID: venueID, Status: tc.status, FilledQuantity: tc.filled, Fills: fills}
				f.venue.mu.Unlock()
			}
			switch late := event(link); {
			case tc.noEvent:
				f.venue.push(trading.Event{Kind: trading.EventConnected})
			case tc.noID:
				late.Ref.VenueOrderID = ""
				f.venue.push(late)
			case tc.fill:
				late.Kind, late.Fill = trading.EventFill, makeFill("10", "10", "0", true)
				f.venue.push(late)
			default:
				f.venue.push(late)
			}
			f.flush()
			for range tc.refusals {
				if account := f.account(); account.Blocked {
					t.Fatalf("refused stop took effect: %+v", account)
				}
				if tc.hidden {
					f.venue.mu.Lock()
					delete(f.venue.snapshots, link.ClientOrderID)
					f.venue.mu.Unlock()
				}
				f.venue.push(trading.Event{Kind: trading.EventConnected})
				f.flush()
			}
			account := f.account()
			if account.Blocked != (tc.want != "") {
				t.Fatalf("account after a late venue order: %+v, want stop %t", account, tc.want != "")
			}
			if account.Blocked {
				for _, part := range []string{string(order.ExternalID), domain.NormalizeReason(f.connection.Label), venueID, tc.want} {
					if !strings.Contains(account.BlockReason, part) {
						t.Errorf("reason %q does not name %q", account.BlockReason, part)
					}
				}
			}
			if status := f.detail(order).Order.Status; status != domain.OrderStatusCancelled {
				t.Fatalf("finished order became %s", status)
			}

			// One late order stops the account once: the operator's unblock holds.
			_, before := f.venue.counts()
			_, setUnblockAccountErr := f.svc.UnblockAccount(auth.ContextWithCaller(testCtx, testCaller), "desk", domain.MissingAccountReject)
			must(t, setUnblockAccountErr)
			if !tc.noEvent || tc.want != "" {
				f.venue.push(event(link))
			}
			f.venue.push(trading.Event{Kind: trading.EventConnected})
			f.flush()
			if account := f.account(); account.Blocked {
				t.Fatalf("handled order stopped the account again: %+v", account)
			}
			if _, after := f.venue.counts(); after != before {
				t.Fatalf("handled order was looked up %d more times", after-before)
			}
		})
	}
}

func TestInvalidVenueDecimals(t *testing.T) {
	for _, source := range []string{"event", "snapshot"} {
		for _, field := range []string{"quantity", "price", "cumulative", "leaves", "filled"} {
			if source == "event" && field == "filled" {
				continue
			}
			for _, tc := range []struct{ name, value string }{
				{"exponent", "1e2147483647"},
				{"overlong", strings.Repeat("0", 40) + "3"},
				{"negative", "-3"},
				{"space", " 3"},
				{"trailing-space", "3 "},
				{"empty", ""},
				{"zero-price", "0"},
			} {
				if tc.name == "zero-price" && field != "price" {
					continue
				}
				t.Run(source+"/"+field+"/"+tc.name, func(t *testing.T) {
					f := newFixture(t)
					f.start()
					order := f.submit("10")
					link := f.send(order)
					fill := makeFill("3", "3", "7", false)
					filled := "3"
					switch field {
					case "quantity":
						fill.Quantity = tc.value
					case "price":
						fill.Price = tc.value
					case "cumulative":
						fill.CumQuantity = tc.value
					case "leaves":
						fill.LeavesQuantity = tc.value
					case "filled":
						filled = tc.value
					}
					if source == "event" {
						f.fill(link, fill)
					} else {
						f.venue.setSnapshot(link, trading.VenueStatusOpen, filled, fill)
						f.orderEvent(link)
					}
					f.flush()
					detail := f.detail(order)
					if len(detail.Trades) != 0 || detail.Order.Status != domain.OrderStatusCommitted {
						t.Fatalf("invalid venue decimal was applied: status=%s trades=%d", detail.Order.Status, len(detail.Trades))
					}
					logs := f.logs.text()
					if !strings.Contains(logs, "venue order remains pending") ||
						strings.Contains(logs, `: invalid"`) {
						t.Fatalf("invalid venue decimal did not produce an explicit pending error: %s", logs)
					}
					f.venue.mu.Lock()
					reports := len(f.venue.reports)
					f.venue.mu.Unlock()
					if reports != 1 {
						t.Fatalf("invalid venue decimal reached report sink: %d reports, want only claim", reports)
					}
				})
			}
		}
	}
}

func TestLookupUsesCurrentInstrument(t *testing.T) {
	for _, mapping := range []string{"mapped", "disabled", "removed"} {
		t.Run(mapping, func(t *testing.T) {
			f := newFixture(t)
			f.start()
			order := f.submit("10")
			link := f.send(order)
			must(t, f.st.DeleteTradingInstrument(testCtx, f.connection.ExternalID, "AAPL"))
			wantSymbol := ""
			if mapping != "removed" {
				wantSymbol = "ETHUSDT"
				must(t, f.st.UpsertTradingInstrument(testCtx, domain.TradingInstrument{
					Connection: f.connection.ExternalID, ExternalSymbol: wantSymbol,
					BaseAsset: order.BaseAsset, QuoteAsset: order.QuoteAsset, Enabled: mapping == "mapped",
				}))
			}
			fill := makeFill("3", "3", "7", false)
			f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", fill)
			f.orderEvent(link)
			f.flush()
			f.venue.mu.Lock()
			refs := append([]trading.OrderRef(nil), f.venue.lookupRefs...)
			f.venue.mu.Unlock()
			if len(refs) == 0 {
				t.Fatal("mapping lookup never reached connector")
			}
			for _, ref := range refs {
				if ref.Symbol != wantSymbol || ref.ClientOrderID != link.ClientOrderID || ref.VenueOrderID != link.VenueOrderID {
					t.Fatalf("lookup ref = %+v, want symbol %q and order ids %+v", ref, wantSymbol, link)
				}
			}
			assertTrades(t, f.detail(order), []trading.Fill{fill})
		})
	}
}

func TestLookupUsesLinkCreatedAt(t *testing.T) {
	for _, acknowledged := range []bool{true, false} {
		name := "acknowledged"
		if !acknowledged {
			name = "unacknowledged"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if !acknowledged {
				f.venue.sendErr = errors.New("venue request timed out")
			}
			f.start()
			order := f.submit("10")
			link, err := f.runtime.Send(testCtx, order.ExternalID, f.dest)
			if acknowledged {
				must(t, err)
			} else if !errors.Is(err, domain.ErrUpstream) {
				t.Fatalf("unknown send = %v", err)
			}
			stored, found, err := f.st.FindVenueOrderByClientID(testCtx,
				f.connection.ExternalID, link.ClientOrderID)
			must(t, err)
			if !found || stored.CreatedAt.IsZero() {
				t.Fatalf("stored venue link missing creation time: %+v, found=%v", stored, found)
			}
			if (stored.VenueOrderID != "") != acknowledged {
				t.Fatalf("stored venue order id = %q, acknowledged=%v", stored.VenueOrderID, acknowledged)
			}
			f.venue.setSnapshot(stored, trading.VenueStatusOpen, "0")
			f.orderEvent(stored)
			f.flush()
			f.venue.mu.Lock()
			refs := append([]trading.OrderRef(nil), f.venue.lookupRefs...)
			f.venue.mu.Unlock()
			if len(refs) == 0 {
				t.Fatal("creation time lookup never reached connector")
			}
			for _, ref := range refs {
				if !ref.CreatedAt.Equal(stored.CreatedAt) {
					t.Fatalf("lookup CreatedAt = %v, want stored link CreatedAt %v", ref.CreatedAt, stored.CreatedAt)
				}
			}
		})
	}
}

func TestLookupInstrumentStoreError(t *testing.T) {
	f := newFixture(t)
	f.start()
	order := f.submit("10")
	link := f.send(order)
	f.runtime.Stop()
	_, before := f.venue.counts()
	storeErr := errors.New("instrument mapping read failed")
	r, err := trading.NewRuntime(f.registry, failingStore{Store: f.st, instrumentErr: storeErr}, nil,
		f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
		slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	must(t, err)
	f.runtime = r
	t.Cleanup(r.Stop)
	must(t, r.Start(testCtx))
	fill := makeFill("3", "3", "7", false)
	f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", fill)
	f.orderEvent(link)
	f.flush()
	if _, after := f.venue.counts(); after != before {
		t.Fatalf("instrument store error called Lookup: before=%d after=%d", before, after)
	}
	detail := f.detail(order)
	if len(detail.Trades) != 0 || detail.Order.Status != domain.OrderStatusCommitted {
		t.Fatalf("instrument store error changed pending order: status=%s trades=%d", detail.Order.Status, len(detail.Trades))
	}
	if logs := f.logs.text(); !strings.Contains(logs, "venue order remains pending") || !strings.Contains(logs, storeErr.Error()) {
		t.Fatalf("instrument store error did not remain pending with its cause: %s", logs)
	}
	f.runtime.Stop()
	f.start()
	f.orderEvent(link)
	f.flush()
	assertTrades(t, f.detail(order), []trading.Fill{fill})
}

func TestCommissionLegBooking(t *testing.T) {
	for _, source := range []string{"event", "snapshot"} {
		for _, tc := range []struct {
			name     string
			leg      trading.CommissionLeg
			currency string
			booked   string
		}{
			{"base", trading.CommissionLegBase, "ETH", "AAPL"},
			{"quote", trading.CommissionLegQuote, "USDT", "USD"},
			{"third-asset", "", "BNB", "BNB"},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				f := newFixture(t)
				for _, asset := range []string{"ETH", "USDT", "BNB"} {
					_, err := f.n.CreateAsset(testCtx, node.NewMutationKey(), domain.Asset{Code: asset}, testCaller)
					must(t, err)
				}
				f.start()
				order := f.submit("10")
				link := f.send(order)
				fill := makeFill("3", "3", "7", false)
				fill.Commission = &domain.Commission{Amount: "0.0012500", Currency: tc.currency}
				fill.CommissionLeg = tc.leg
				f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", fill)
				if source == "event" {
					f.fill(link, fill)
				} else {
					f.orderEvent(link)
				}
				f.flush()
				for attempt := 0; attempt < 2; attempt++ {
					detail := f.detail(order)
					assertTrades(t, detail, []trading.Fill{fill})
					commission := detail.Trades[0].Commission
					if commission == nil || commission.Currency != tc.booked {
						t.Fatalf("booked commission = %+v, want asset %s", commission, tc.booked)
					}
					assertDecimal(t, commission.Amount, fill.Commission.Amount)
					if *fill.Commission != (domain.Commission{Amount: "0.0012500", Currency: tc.currency}) {
						t.Fatalf("connector commission mutated: %+v", fill.Commission)
					}
					if attempt == 0 {
						f.fill(link, fill)
						f.orderEvent(link)
						f.flush()
						f.runtime.Stop()
						f.start()
						f.flush()
					}
				}
				f.venue.mu.Lock()
				var commissions []domain.Commission
				for _, report := range f.venue.reports {
					if report.Commission != nil {
						commissions = append(commissions, *report.Commission)
					}
				}
				f.venue.mu.Unlock()
				if len(commissions) != 1 || commissions[0].Currency != tc.booked {
					t.Fatalf("commission reports = %+v, want one in %s", commissions, tc.booked)
				}
			})
		}
	}
}

func TestCommissionLegValidation(t *testing.T) {
	for _, source := range []string{"event", "snapshot"} {
		for _, invalid := range []string{"unknown", "missing-base-commission", "missing-quote-commission"} {
			t.Run(source+"/"+invalid, func(t *testing.T) {
				f := newFixture(t)
				f.start()
				order := f.submit("10")
				link := f.send(order)
				fill := makeFill("3", "3", "7", false)
				switch invalid {
				case "unknown":
					fill.CommissionLeg = "third"
					fill.Commission = &domain.Commission{Amount: "0.5", Currency: "USD"}
				case "missing-base-commission":
					fill.CommissionLeg = trading.CommissionLegBase
				case "missing-quote-commission":
					fill.CommissionLeg = trading.CommissionLegQuote
				}
				if source == "event" {
					f.fill(link, fill)
				} else {
					fill.CumQuantity, fill.LeavesQuantity = "5", "5"
					f.venue.setSnapshot(link, trading.VenueStatusOpen, "5",
						makeFill("2", "2", "8", false), fill)
					f.orderEvent(link)
				}
				f.flush()
				detail := f.detail(order)
				if len(detail.Trades) != 0 || detail.Order.Status != domain.OrderStatusCommitted {
					t.Fatalf("invalid CommissionLeg was booked: status=%s trades=%d", detail.Order.Status, len(detail.Trades))
				}
				logs := f.logs.text()
				if !strings.Contains(logs, "CommissionLeg") || strings.Contains(logs, `: invalid"`) {
					t.Fatalf("invalid CommissionLeg did not produce an internal error: %s", logs)
				}
				f.venue.mu.Lock()
				reports := len(f.venue.reports)
				f.venue.mu.Unlock()
				if reports != 1 {
					t.Fatalf("invalid CommissionLeg reached sink: %d reports, want only claim", reports)
				}
			})
		}
	}
}

func TestVenueCommissionValidation(t *testing.T) {
	for _, source := range []string{"event", "snapshot"} {
		for _, tc := range []struct {
			name     string
			amount   string
			currency string
			valid    bool
		}{
			{"fee", "0.5", "USD", true},
			{"rebate", "-0.5", "USD", true},
			{"zero", "0", "USD", true},
			{"signed-boundary", "-" + strings.Repeat("0", 36) + "0.1", "USD", true},
			{"exponent", "1e0", "USD", false},
			{"huge-exponent", "1e2147483647", "USD", false},
			{"negative-exponent", "-1e0", "USD", false},
			{"overlong", strings.Repeat("0", 40) + "1", "USD", false},
			{"signed-overlong", "-" + strings.Repeat("0", 39) + "1", "USD", false},
			{"double-minus", "--1", "USD", false},
			{"plus", "+1", "USD", false},
			{"space", " 1", "USD", false},
			{"trailing-space", "1 ", "USD", false},
			{"empty", "", "USD", false},
			{"minus-only", "-", "USD", false},
			{"missing-integer", "-.1", "USD", false},
			{"currency", "0.5", "", false},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				f := newFixture(t)
				f.start()
				order := f.submit("10")
				link := f.send(order)
				fill := makeFill("3", "3", "7", false)
				fill.Commission = &domain.Commission{Amount: tc.amount, Currency: tc.currency}
				fills := []trading.Fill{fill}
				if source == "event" {
					f.fill(link, fill)
				} else {
					fill.CumQuantity, fill.LeavesQuantity = "5", "5"
					fills = []trading.Fill{makeFill("2", "2", "8", false), fill}
					f.venue.setSnapshot(link, trading.VenueStatusOpen, "5", fills...)
					f.orderEvent(link)
				}
				f.flush()
				detail := f.detail(order)
				if tc.valid {
					assertTrades(t, detail, fills)
					commission := detail.Trades[len(detail.Trades)-1].Commission
					if commission == nil || commission.Currency != tc.currency {
						t.Fatalf("valid venue commission was lost: %+v", commission)
					}
					assertDecimal(t, commission.Amount, tc.amount)
					return
				}
				if len(detail.Trades) != 0 || detail.Order.Status != domain.OrderStatusCommitted {
					t.Fatalf("invalid venue commission was applied: status=%s trades=%d", detail.Order.Status, len(detail.Trades))
				}
				logs := f.logs.text()
				if !strings.Contains(logs, "venue order remains pending") ||
					!strings.Contains(logs, "commission") || strings.Contains(logs, `: invalid"`) {
					t.Fatalf("invalid venue commission did not produce an explicit pending error: %s", logs)
				}
				f.venue.mu.Lock()
				reports := len(f.venue.reports)
				f.venue.mu.Unlock()
				if reports != 1 {
					t.Fatalf("invalid venue commission reached report sink: %d reports, want only claim", reports)
				}
			})
		}
	}
}

func TestInvalidCommissionPendingRetry(t *testing.T) {
	for _, source := range []string{"event", "snapshot"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			applied := make(chan struct{}, 1)
			sink := func(ctx context.Context, in domain.ExecutionReportInput) error {
				if err := f.sink(ctx, in); err != nil {
					return err
				}
				if strings.Contains(string(in.ExternalID), ":fill:") {
					applied <- struct{}{}
				}
				return nil
			}
			r, err := trading.NewRuntime(f.registry, f.st, nil, sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
				slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			must(t, err)
			must(t, r.Start(testCtx))
			f.runtime = r
			t.Cleanup(r.Stop)
			order := f.submit("10")
			link := f.send(order)
			fill := makeFill("3", "3", "7", false)
			fill.Commission = &domain.Commission{Amount: "1e0", Currency: "USD"}
			if source == "event" {
				f.fill(link, fill)
			} else {
				f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", fill)
				f.orderEvent(link)
			}
			f.flush()
			if len(f.detail(order).Trades) != 0 {
				t.Fatal("invalid commission reached the core before retry")
			}
			fill.Commission = &domain.Commission{Amount: "-0.5", Currency: "USD"}
			f.venue.setSnapshot(link, trading.VenueStatusOpen, "3", fill)
			<-applied
			detail := f.detail(order)
			assertTrades(t, detail, []trading.Fill{fill})
			if detail.Order.Status != domain.OrderStatusPartiallyFilled {
				t.Fatalf("valid retry status = %s, want partially_filled", detail.Order.Status)
			}
		})
	}
}

func TestPreCheckUsesCallerContext(t *testing.T) {
	for _, cancelRuntime := range []bool{false, true} {
		t.Run(map[bool]string{false: "caller-cancel", true: "runtime-stop"}[cancelRuntime], func(t *testing.T) {
			f := newFixture(t)
			f.start()
			entered, abandoned := make(chan struct{}), make(chan struct{})
			holdCtx, release := context.WithCancel(testCtx)
			defer release()
			type contextKey struct{}
			f.venue.onPreCheck = func(ctx context.Context, _ trading.Order) error {
				if ctx.Value(contextKey{}) != "caller" {
					return errors.New("pre-check lost caller context value")
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
					return errors.New("pre-check lacks connector timeout")
				}
				close(entered)
				<-ctx.Done()
				close(abandoned)
				if cancelRuntime {
					<-holdCtx.Done()
				}
				return ctx.Err()
			}
			ctx, cancel := context.WithCancel(context.WithValue(testCtx, contextKey{}, "caller"))
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- f.runtime.PreCheck(ctx, f.draft("1"), f.dest) }()
			select {
			case <-entered:
			case err := <-result:
				t.Fatalf("pre-check failed before cancellation: %v", err)
			}
			stopDone := make(chan struct{})
			if cancelRuntime {
				go func() {
					f.runtime.Stop()
					close(stopDone)
				}()
			} else {
				cancel()
			}
			<-abandoned
			if cancelRuntime {
				select {
				case <-stopDone:
					t.Fatal("Stop returned before the in-flight pre-check finished")
				default:
				}
				if err := <-result; !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("cancelled pre-check: got %v, want %v", err, domain.ErrConflict)
				}
				release()
				<-stopDone
			} else {
				if err := <-result; !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled pre-check: got %v, want %v", err, context.Canceled)
				}
			}
		})
	}
}

type preCheckReadStore struct {
	trading.Store
	readContext chan context.Context
}

func (s preCheckReadStore) ListTradingAccess(ctx context.Context, _ domain.AccountID) ([]domain.TradingAccess, error) {
	s.readContext <- ctx
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestPreCheckStoreReadsUseCallerContext(t *testing.T) {
	f := newFixture(t)
	st := preCheckReadStore{Store: f.st, readContext: make(chan context.Context, 1)}
	r, err := trading.NewRuntime(f.registry, st, nil, f.sink, f.adjustmentSink, f.feeSkipSink, f.blockSink,
		slog.New(slog.NewJSONHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	must(t, err)
	must(t, r.Start(testCtx))
	t.Cleanup(r.Stop)
	type contextKey struct{}
	ctx, cancel := context.WithCancel(context.WithValue(testCtx, contextKey{}, "caller"))
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- r.PreCheck(ctx, f.draft("1"), f.dest) }()
	readCtx := <-st.readContext
	if readCtx.Value(contextKey{}) != "caller" {
		t.Fatal("pre-check store read lost caller context value")
	}
	if deadline, ok := readCtx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
		t.Fatal("pre-check store read lacks connector timeout")
	}
	cancel()
	<-readCtx.Done()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pre-check = %v", err)
	}
}

func TestDirectFinalFillOrderNotificationStaysSilent(t *testing.T) {
	f := newFixture(t)
	f.venue.sendErr = errors.New("acknowledgement lost")
	f.start()
	order := f.submit("10")
	link, err := f.runtime.Send(testCtx, order.ExternalID, f.dest)
	if !errors.Is(err, domain.ErrUpstream) {
		t.Fatal(err)
	}
	f.fill(link, makeFill("10", "10", "0", true))
	f.flush()
	if f.detail(order).Order.Status != domain.OrderStatusFilled {
		t.Fatal("not filled")
	}
	f.venue.push(trading.Event{Kind: trading.EventOrder, Ref: trading.OrderRef{ClientOrderID: link.ClientOrderID, VenueOrderID: "direct-fill"}})
	f.flush()
	if strings.Contains(f.logs.text(), "venue execution after Officer order finished") {
		t.Fatal("direct fill reported as late execution")
	}
}
