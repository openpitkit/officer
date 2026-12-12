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
	"testing"
	"time"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/storetest"
)

// proceedsMemoryNode runs the scenario against the in-memory realm.
func proceedsMemoryNode(t *testing.T, run func(*testing.T, *localNode, *fakeEngine)) {
	t.Helper()
	eng := newFakeEngine()
	n, _ := newTestNode(t, eng)
	t.Cleanup(func() { _ = n.Close() })
	if _, err := n.CreateAccount(t.Context(), NewMutationKey(), testAccount("review-account"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	run(t, n, eng)
}

func TestProceedsReview(t *testing.T) {
	for _, choice := range []string{"cancel", "unheld cancel", "hold", "force hold", "immediate", "force immediate"} {
		t.Run(choice, func(t *testing.T) {
			proceedsMemoryNode(t, func(t *testing.T, n *localNode, base *fakeEngine) {
				mode := domain.SubmitModeHold
				immediate := choice == "immediate" || choice == "force immediate"
				if immediate {
					mode = domain.SubmitModeImmediate
				}
				fill := choice != "cancel" && choice != "unheld cancel"
				seedProceedsReservation(t, n, base, fill)
				before := storetest.CheckProceeds(t, n.realm, "review-account", storetest.ProceedsPair())
				_, eng, order := submitReviewFixture(t, n, base, mode, choice != "unheld cancel")
				held := storetest.CheckProceeds(t, n.realm, "review-account", storetest.ProceedsPair())
				if choice == "unheld cancel" {
					if !reflect.DeepEqual(before, held) {
						t.Fatalf("unheld submit wrote %+v", held)
					}
				} else if held.Incoming != "1" || (fill && held.Available != "-2") {
					t.Fatalf("reservation %+v", held)
				}
				eng.execReportOutcomes = proceedsCancelOutcomes()
				if choice == "unheld cancel" {
					// Any execution here is spurious. Give it a visible effect.
					eng.execReportOutcomes = proceedsCoverOutcomes()
				}
				eng.submitOutcomes = proceedsCoverOutcomes()
				var err error
				switch choice {
				case "cancel", "unheld cancel":
					_, err = n.cancelOrderReview(t.Context(), order.ExternalID, testCaller, nil)
				case "hold", "immediate":
					_, _, err = confirmReviewForTest(n, mode, order.ExternalID, nil)
				case "force hold", "force immediate":
					_, _, err = forceReviewForTest(n, mode, order.ExternalID, func(domain.Order) store.EventAttestor { return nil })
				}
				if err != nil {
					t.Fatal(err)
				}
				if choice == "unheld cancel" && (len(eng.execReportModels) != 0 || len(eng.execReportCalls) != 0) {
					t.Fatalf("unheld cancel invoked execution: models=%d reports=%d", len(eng.execReportModels), len(eng.execReportCalls))
				}
				want := storetest.ProceedsPair()
				if immediate {
					want = coveredProceeds()
				}
				got := storetest.CheckProceeds(t, n.realm, "review-account", want)
				if immediate && got.Available != "-1" {
					t.Fatalf("immediate available = %q, want -1", got.Available)
				}
				if immediate || choice == "cancel" {
					if got.Incoming != "0" {
						t.Fatalf("release %+v", got)
					}
				} else if !reflect.DeepEqual(held, got) {
					t.Fatalf("unexpected review write %+v", got)
				}
				if choice == "hold" || choice == "force hold" {
					fillProceedsReservation(t, n, base, order.ExternalID)
				}
			})
		})
	}
}

func TestProceedsAdjustment(t *testing.T) {
	proceedsMemoryNode(t, func(t *testing.T, n *localNode, eng *fakeEngine) {
		ctx, r := t.Context(), n.realm
		storetest.PutProceeds(t, r, "review-account", domain.Balance{Incoming: "1"})
		eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{IncomingDelta: "-1", IncomingResult: "0"}
		_, err := n.ApplyAdjustment(ctx, NewMutationKey(), "review-account", "", domain.AdjustmentRequest{
			Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", Incoming: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "0"},
		}, domain.MissingAccountCreate, testCaller, domain.MissingAssetCreate)
		if err != nil {
			t.Fatal(err)
		}
		if b := storetest.CheckProceeds(t, r, "review-account", storetest.ProceedsPair()); b.Incoming != "0" {
			t.Fatalf("incoming %+v", b)
		}
		apply := func(change domain.ShortProceedsOutcome) {
			t.Helper()
			out := domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{change}}
			if _, err := r.RecordAccountAdjustment(ctx, storetest.ProceedsCommand(t, "review-account", out)); err != nil {
				t.Fatal(err)
			}
		}
		apply(domain.ShortProceedsOutcome{Currency: "USD", Delta: "0", Absolute: "7"})
		storetest.CheckProceeds(t, r, "review-account", storetest.ProceedsPair())
		apply(domain.ShortProceedsOutcome{Currency: "USD", Delta: "-1", Absolute: "6"})
		storetest.CheckProceeds(t, r, "review-account", []domain.ShortProceeds{{Currency: "EUR", Amount: "4"}, {Currency: "USD", Amount: "6"}})
		apply(domain.ShortProceedsOutcome{Currency: "USD", Delta: "-6", Absolute: "0.00"})
		storetest.CheckProceeds(t, r, "review-account", []domain.ShortProceeds{{Currency: "EUR", Amount: "4"}})
		apply(domain.ShortProceedsOutcome{Currency: "EUR", Delta: "-4", Absolute: "0"})
		if _, ok, err := r.GetBalance(ctx, "review-account", "AAPL"); ok || err != nil {
			t.Fatalf("last release ok=%v err=%v", ok, err)
		}
	})
}

func TestProceedsValidation(t *testing.T) {
	proceedsMemoryNode(t, func(t *testing.T, n *localNode, _ *fakeEngine) {
		storetest.CheckProceedsValidation(t, n.realm, "review-account")
	})
}

func TestProceedsMemoryRollback(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"create", "change", "delete", "currency"} {
		t.Run(kind, func(t *testing.T) {
			r := newMemoryStore("node.db").realm
			seedTestAccount(t, r, "review-account")
			for _, code := range []string{"AAPL", "USD", "EUR"} {
				if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
					t.Fatal(err)
				}
			}
			if kind != "create" {
				storetest.PutProceeds(t, r, "review-account", domain.Balance{Available: "-2", UpdatedAt: time.Unix(1, 0)})
			}
			o, err := r.CreateOrder(ctx, domain.Order{Account: "review-account", Status: domain.OrderStatusCommitted})
			if err != nil {
				t.Fatal(err)
			}
			result := domain.AdjustmentOutcomeAccepted{BalanceDelta: "1", BalanceResult: "-1", ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "EUR", Delta: "-1", Absolute: "3"}}}
			if kind == "create" {
				result.BalanceDelta = "-1"
				result.ShortProceeds[0].Delta = "3"
			}
			if kind == "delete" {
				result = domain.AdjustmentOutcomeAccepted{BalanceDelta: "2", BalanceResult: "0", ShortProceeds: []domain.ShortProceedsOutcome{
					{Currency: "EUR", Delta: "-4", Absolute: "0"}, {Currency: "USD", Delta: "-7", Absolute: "0"}}}
			}
			st := domain.OrderSettlement{Order: o.ExternalID, Account: o.Account, OrderStatus: domain.OrderStatusFilled,
				Balances: []domain.BalanceSettlement{{Asset: "AAPL", Outcome: result}}, Events: []domain.OrderEvent{{Type: domain.OrderEventFill}}}
			before, err := r.GetOrder(ctx, o.ExternalID)
			if err != nil {
				t.Fatal(err)
			}
			id := r.nextID
			prior, exists, err := r.GetBalance(ctx, o.Account, "AAPL")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "currency" {
				st.Balances[0].Outcome.ShortProceeds = append(st.Balances[0].Outcome.ShortProceeds, domain.ShortProceedsOutcome{Currency: "unknown", Delta: "1", Absolute: "1"})
				if _, err := r.RecordOrderSettlement(ctx, st); !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("second currency: %v", err)
				}
			} else {
				late := errors.New("late attestation")
				if _, err := r.RecordOrderSettlementWithAttestation(ctx, st, func(context.Context, domain.OrderEvent) (domain.EventAttestation, bool, error) {
					return domain.EventAttestation{}, false, late
				}); !errors.Is(err, late) {
					t.Fatalf("late failure %v", err)
				}
			}
			after, err := r.GetOrder(ctx, o.ExternalID)
			if err != nil || !reflect.DeepEqual(before, after) || r.nextID != id {
				t.Fatalf("rollback order %+v id %d want %d err %v", after, r.nextID, id, err)
			}
			if b, ok, err := r.GetBalance(ctx, o.Account, "AAPL"); err != nil || ok != exists || !reflect.DeepEqual(prior, b) {
				t.Fatalf("rollback balance %+v want %+v err %v", b, prior, err)
			}
			if kind == "delete" {
				if _, err := r.RecordOrderSettlement(ctx, st); err != nil {
					t.Fatal(err)
				}
				if _, ok, err := r.GetBalance(ctx, o.Account, "AAPL"); ok || err != nil {
					t.Fatalf("released balance survived %v %v", ok, err)
				}
			}
		})
	}
}

func TestProceedsMemoryIsolation(t *testing.T) {
	for _, fail := range []bool{false, true} {
		r := newMemoryStore("node.db").realm
		ctx := t.Context()
		for _, code := range []string{"AAPL", "USD", "EUR"} {
			if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
				t.Fatal(err)
			}
		}
		for _, id := range []domain.AccountID{"A", "B"} {
			seedTestAccount(t, r, id)
		}
		entered, resume := make(chan struct{}), make(chan struct{})
		late := errors.New("late failure")
		want := map[domain.AccountID][]domain.ShortProceeds{
			"A": {{Currency: "USD", Amount: "7"}},
			"B": {{Currency: "EUR", Amount: "4"}},
		}
		submit := func(id domain.AccountID, currency, price string, attest store.EventAttestor) error {
			order := domain.Order{Account: id, BaseAsset: "AAPL", QuoteAsset: currency, Side: domain.OrderSideSell,
				AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: price}
			_, err := r.RecordOrderSubmissionWithAttestation(ctx, order, domain.OrderEvent{Type: domain.OrderEventSubmitted},
				func(o domain.Order) (domain.OrderSettlement, error) {
					sale := domain.AdjustmentOutcomeAccepted{
						BalanceDelta: "-1", BalanceResult: "-1",
						ShortProceeds: []domain.ShortProceedsOutcome{{Currency: currency, Delta: price, Absolute: price}},
					}
					return domain.OrderSettlement{Order: o.ExternalID, Account: id, OrderStatus: domain.OrderStatusFilled,
						Balances: []domain.BalanceSettlement{{Asset: "AAPL", Outcome: sale}},
						Events:   []domain.OrderEvent{{Type: domain.OrderEventFill}}}, nil
				}, attest)
			return err
		}
		a, b, trade, read := make(chan error, 1), make(chan error, 1), make(chan error, 1), make(chan bool, 1)
		go func() {
			a <- submit("A", "USD", "7", func(_ context.Context, e domain.OrderEvent) (domain.EventAttestation, bool, error) {
				if e.Type == domain.OrderEventFill {
					close(entered)
					<-resume
					if fail {
						return domain.EventAttestation{}, false, late
					}
				}
				return domain.EventAttestation{SignedEnvelope: "signed"}, true, nil
			})
		}()
		<-entered
		contended := make(chan struct{}, 3)
		r.mu.contended = contended
		go func() { b <- submit("B", "EUR", "4", nil) }()
		go func() {
			_, err := r.CreateTrade(ctx, domain.Trade{Account: "B"})
			trade <- err
		}()
		go func() {
			v, ok, err := r.GetBalance(ctx, "A", "AAPL")
			read <- (err == nil && ok != fail && (!ok || slices.Equal(v.ShortProceeds, want["A"])))
		}()
		for range 3 {
			select {
			case <-contended:
			case err := <-b:
				close(resume)
				t.Fatalf("second submission returned inside a parked submission: %v", err)
			case err := <-trade:
				close(resume)
				t.Fatalf("trade returned inside a parked submission: %v", err)
			case <-read:
				close(resume)
				t.Fatal("reader returned inside a parked submission")
			}
		}
		close(resume)
		errA, errB, errTrade, valid := <-a, <-b, <-trade, <-read
		if !valid || errB != nil || errTrade != nil || fail != errors.Is(errA, late) || (!fail && errA != nil) {
			t.Fatalf("read=%v A=%v B=%v trade=%v", valid, errA, errB, errTrade)
		}
		count := 2
		if fail {
			count = 1
		}
		if len(r.orders) != count || len(r.events) != 2*count || len(r.trades) != 1 || len(r.balances) != count {
			t.Fatalf("orders/events/trades/balances %d/%d/%d/%d", len(r.orders), len(r.events), len(r.trades), len(r.balances))
		}
		ids := map[domain.ExternalID]bool{r.trades[0].ExternalID: true}
		for id, o := range r.orders {
			ids[id] = true
			v, ok, err := r.GetBalance(ctx, o.Account, "AAPL")
			if err != nil || !ok || !slices.Equal(v.ShortProceeds, want[o.Account]) {
				t.Fatalf("account %s %+v %v", o.Account, v, err)
			}
		}
		for _, e := range r.events {
			ids[e.ExternalID] = true
		}
		if len(ids) != 3*count+1 || ids[""] {
			t.Fatalf("reused identifiers %v", ids)
		}
	}
}

func TestProceedsOwnership(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(map[bool]string{true: "reverse", false: "forward"}[reverse], func(t *testing.T) {
			r := newMemoryStore("node.db").realm
			seedTestAccount(t, r, "acc-1")
			createCurrencyAssets(t, r, "AAPL")
			codes := []string{"USD", "EUR"}
			if reverse {
				slices.Reverse(codes)
			}
			createCurrencyAssets(t, r, codes...)
			storetest.CheckProceedsOwnership(t, r)
		})
	}
}

func TestProceedsSettlement(t *testing.T) {
	ctx := t.Context()
	r := newMemoryStore("node.db").realm
	seedTestAccount(t, r, "acc-1")
	for _, code := range []string{"USD", "EUR", "AAPL"} {
		if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	order, err := r.CreateOrder(ctx, domain.Order{Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD", Status: domain.OrderStatusCommitted})
	if err != nil {
		t.Fatal(err)
	}
	st := domain.OrderSettlement{Order: order.ExternalID, Account: order.Account, OrderStatus: domain.OrderStatusFilled}
	storetest.CheckProceedsSettlement(t, r, st)
}

func TestProceedsDecision(t *testing.T) {
	ctx := t.Context()
	r := newMemoryStore("node.db").realm
	seedTestAccount(t, r, "acc-1")
	for _, code := range []string{"USD", "EUR", "AAPL"} {
		if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}

	storetest.CheckProceedsDecision(t, r)
}

// A cancellation tests a flat parent with proceeds. A fill buys back
// one unit of a two-unit short and releases half of each currency.
func seedProceedsReservation(t *testing.T, n *localNode, eng *fakeEngine, fill bool) {
	t.Helper()
	available := "0"
	if fill {
		available = "-2"
	}
	storetest.PutProceeds(t, n.realm, "review-account", domain.Balance{Available: available, Incoming: "0", Held: "0"})
	eng.submitOutcomes = []engine.BalanceOutcome{{Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{
		IncomingDelta: "1", IncomingResult: "1",
	}}}
}

func proceedsCancelOutcomes() []engine.BalanceOutcome {
	return []engine.BalanceOutcome{{Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{
		IncomingDelta: "-1", IncomingResult: "0",
	}}}
}

func proceedsCoverOutcomes() []engine.BalanceOutcome {
	return []engine.BalanceOutcome{{Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "1", BalanceResult: "-1", IncomingDelta: "-1", IncomingResult: "0",
		ShortProceeds: []domain.ShortProceedsOutcome{
			{Currency: "EUR", Delta: "-2", Absolute: "2"},
			{Currency: "USD", Delta: "-3.5", Absolute: "3.5"},
		},
	}}}
}

func coveredProceeds() []domain.ShortProceeds {
	return []domain.ShortProceeds{{Currency: "EUR", Amount: "2"}, {Currency: "USD", Amount: "3.5"}}
}

func fillProceedsReservation(t *testing.T, n *localNode, eng *fakeEngine, id domain.ExternalID) {
	t.Helper()
	if len(eng.execReportCalls) != 0 {
		t.Fatalf("execution before fill: %d", len(eng.execReportCalls))
	}
	eng.execReportOutcomes = proceedsCoverOutcomes()
	if _, err := n.ApplyExecutionReport(t.Context(), NewMutationKey(), domain.ExecutionReportInput{
		Order: id, BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		FillQuantity: "1", FillPrice: "100", LeavesQuantity: "0", LockPrice: "100", OrderStatus: domain.OrderStatusFilled,
	}, testCaller); err != nil {
		t.Fatal(err)
	}
	b := storetest.CheckProceeds(t, n.realm, "review-account", coveredProceeds())
	if b.Available != "-1" || b.Incoming != "0" || len(eng.execReportCalls) != 1 {
		t.Fatalf("after fill available=%s incoming=%s executions=%d", b.Available, b.Incoming, len(eng.execReportCalls))
	}
}

func TestProceedsReservation(t *testing.T) {
	for _, fill := range []bool{false, true} {
		for _, drop := range []bool{false, true} {
			proceedsMemoryNode(t, func(t *testing.T, n *localNode, eng *fakeEngine) {
				ctx := t.Context()
				seedProceedsReservation(t, n, eng, fill)
				eng.submitLock = fakeStoredLock(t)
				out, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{Account: "review-account", BaseAsset: "AAPL", QuoteAsset: "USD", DropCopy: drop, Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}, domain.MissingAccountReject, testCaller, nil)
				if err != nil {
					t.Fatal(err)
				}
				b := storetest.CheckProceeds(t, n.realm, "review-account", storetest.ProceedsPair())
				if b.Incoming != "1" || (fill && b.Available != "-2") {
					t.Fatalf("reservation %+v", b)
				}
				if fill {
					fillProceedsReservation(t, n, eng, out.ExternalID)
					return
				}
				eng.execReportOutcomes = proceedsCancelOutcomes()
				if _, _, err := n.cancelOrder(ctx, out.ExternalID, "0", testCaller, nil); err != nil {
					t.Fatal(err)
				}
				if b := storetest.CheckProceeds(t, n.realm, "review-account", storetest.ProceedsPair()); b.Incoming != "0" {
					t.Fatalf("release %+v", b)
				}
				archive, err := n.realm.ExportBackup(ctx, backup.Scope{All: true})
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, row := range archive.Data.Balances {
					if row.Asset == "AAPL" {
						if !slices.Equal(row.ShortProceeds, storetest.ProceedsPair()) {
							t.Fatalf("export %+v", row)
						}
						row.ShortProceeds[0].Amount = "99"
						found = true
					}
				}
				if !found {
					t.Fatal("missing AAPL in export")
				}
				storetest.CheckProceeds(t, n.realm, "review-account", storetest.ProceedsPair())
			})
		}
	}
}

func TestProceedsFirstCurrency(t *testing.T) {
	storetest.CheckProceedsFirstCurrency(t, func() (store.RealmStore, func() error) {
		n, r := newTestNode(t, newFakeEngine())
		ctx, caller := t.Context(), testCaller
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{Code: "desk"}, caller, domain.MissingAssetCreate); err != nil {
			t.Fatal(err)
		}
		for _, code := range []string{"AAPL", "USD"} {
			if _, ok, err := r.GetAsset(ctx, code); err != nil {
				t.Fatal(err)
			} else if !ok {
				if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: code}, caller); err != nil {
					t.Fatal(err)
				}
			}
		}
		return r, func() error {
			_, err := n.SetAccountCurrency(ctx, NewMutationKey(), "desk", "AAPL", caller, domain.MissingAssetReject)
			return err
		}
	})
}

func TestProceedsAbsolute(t *testing.T) {
	proceedsMemoryNode(t, func(t *testing.T, n *localNode, _ *fakeEngine) {
		storetest.PutProceeds(t, n.realm, "review-account", domain.Balance{Available: "-1"})
		cmd := storetest.SyntheticProceedsAbsolute("review-account")
		if _, err := n.realm.RecordAccountAdjustment(t.Context(), cmd); err != nil {
			t.Fatal(err)
		}
		want := storetest.ProceedsPair()
		want[1].Amount = "9"
		storetest.CheckProceeds(t, n.realm, "review-account", want)
	})
}

func TestProceedsCurrencyRestriction(t *testing.T) {
	ctx := t.Context()
	r := newMemoryStore("node.db").realm
	seedTestAccount(t, r, "acc-1")
	for _, code := range []string{"USD", "AAPL"} {
		if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	storetest.CheckProceedsCurrencyRestriction(t, r)
}

func TestProceedsRename(t *testing.T) {
	t.Parallel()
	r := newMemoryStore("node.db").realm
	seedTestAccount(t, r, "acc-1")
	for _, code := range []string{"USD", "AAPL"} {
		if _, err := r.CreateAsset(t.Context(), domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	storetest.CheckProceedsRename(t, r)
}

func TestProceedsCostMemoryStore(t *testing.T) {
	proceedsMemoryNode(t, func(t *testing.T, n *localNode, _ *fakeEngine) {
		storetest.CheckProceedsCosts(t, n.realm, "review-account")
	})
}
