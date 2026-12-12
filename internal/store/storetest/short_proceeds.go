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

package storetest

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

// ProceedsPair returns a fresh, ordered two-currency bucket.
func ProceedsPair() []domain.ShortProceeds {
	return []domain.ShortProceeds{{Currency: "EUR", Amount: "4"}, {Currency: "USD", Amount: "7"}}
}

// PutProceeds seeds the AAPL row with both proceeds currencies.
func PutProceeds(t *testing.T, r store.RealmStore, account domain.AccountID, b domain.Balance) {
	t.Helper()
	b.Account, b.Asset, b.ShortProceeds = account, "AAPL", ProceedsPair()
	if err := r.UpsertBalance(t.Context(), b); err != nil {
		t.Fatal(err)
	}
}

// CheckProceeds checks the ordered bucket and returns its parent.
func CheckProceeds(t *testing.T, r store.RealmStore, account domain.AccountID, want []domain.ShortProceeds) domain.Balance {
	t.Helper()
	b, ok, err := r.GetBalance(t.Context(), account, "AAPL")
	if err != nil || !ok || !slices.Equal(b.ShortProceeds, want) {
		t.Fatalf("balance %+v ok=%v err=%v, want proceeds %v", b, ok, err, want)
	}
	return b
}

// ProceedsCommand builds an AAPL adjustment for the specified account.
func ProceedsCommand(t *testing.T, account domain.AccountID, out domain.AdjustmentOutcomeAccepted) store.AccountAdjustmentPersistence {
	t.Helper()
	return Adjustment(t, account, "AAPL", out)
}

// CheckProceedsValidation rejects malformed snapshots and operations atomically.
func CheckProceedsValidation(t *testing.T, r store.RealmStore, account domain.AccountID) {
	t.Helper()
	ctx := t.Context()
	PutProceeds(t, r, account, domain.Balance{Available: "-2"})
	old := CheckProceeds(t, r, account, ProceedsPair())
	for _, c := range []domain.ShortProceeds{{Currency: "USD", Amount: "3"}, {Amount: "1"}, {Currency: "GBP", Amount: "1"}, {Currency: "EUR"}, {Currency: "EUR", Amount: "-1"}, {Currency: "EUR", Amount: "0.0"}, {Currency: "EUR", Amount: "3e2"}, {Currency: "EUR", Amount: "1", CostBasis: "bad"}, {Currency: "EUR", Amount: "1", CostBasis: "1e2"}} {
		b := old
		b.ShortProceeds = []domain.ShortProceeds{{Currency: "USD", Amount: "1"}, c}
		if err := r.UpsertBalance(ctx, b); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("snapshot %+v: %v", c, err)
		}
	}
	for _, c := range []domain.ShortProceedsOutcome{
		{Currency: "EUR", Absolute: "1"}, {Currency: "EUR", Delta: "1"}, {Currency: "EUR", Absolute: "-1", Delta: "-1"},
		{Currency: "EUR", Absolute: "2", Delta: "1e2"}, {Delta: "1", Absolute: "2"}, {Currency: "USD", Delta: "1", Absolute: "2"}, {Currency: "EUR", Delta: "0", Absolute: "2", CostBasis: "bad"}, {Currency: "EUR", Delta: "-1", Absolute: "0", CostBasis: "0"},
	} {
		cmd := SyntheticMultiCurrency(t, account, domain.AdjustmentOutcomeAccepted{BalanceDelta: "7", BalanceResult: "5", ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "1", Absolute: "8"}, c}})
		if _, err := r.RecordAccountAdjustment(ctx, cmd); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("operation %+v: %v", c, err)
		}
	}
	for _, both := range []bool{false, true} {
		cmd := ProceedsCommand(t, account, domain.AdjustmentOutcomeAccepted{BalanceDelta: "3", BalanceResult: "1"})
		if both {
			cmd.Adjustment.Rejected = &domain.AdjustmentOutcomeRejected{}
		} else {
			cmd.Adjustment.Accepted = nil
		}
		if _, err := r.RecordAccountAdjustment(ctx, cmd); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("both=%v: %v", both, err)
		}
	}
	if rows, err := r.ListAdjustments(ctx, old.Account, "", 10); err != nil || len(rows) != 0 {
		t.Fatalf("history %+v %v", rows, err)
	}
	if got := CheckProceeds(t, r, account, ProceedsPair()); !reflect.DeepEqual(got, old) {
		t.Fatalf("changed after refusal %+v", got)
	}
}

// CheckProceedsOwnership checks copies, currency blockers and cascades.
func CheckProceedsOwnership(t *testing.T, r store.RealmStore) {
	t.Helper()
	ctx := t.Context()
	if _, err := r.CreateAccount(ctx, domain.Account{Code: "neighbor"}); err != nil {
		t.Fatal(err)
	}
	b := domain.Balance{Asset: "AAPL", Account: "neighbor", Available: "-1", ShortProceeds: ProceedsPair()}
	if err := r.UpsertBalance(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.Account = "acc-1"
	b.Available = "0"
	slices.Reverse(b.ShortProceeds)
	if err := r.UpsertBalance(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.ShortProceeds[0].Amount = "99"
	got := CheckProceeds(t, r, "acc-1", ProceedsPair())
	got.ShortProceeds[0].Amount = "98"
	CheckProceeds(t, r, "acc-1", ProceedsPair())
	blockers, err := r.ListAccountsBlockingCurrencyChange(ctx, []domain.AccountID{b.Account})
	if err != nil || len(blockers) != 1 || !blockers[0].Other || len(blockers[0].Reasons) != 2 {
		t.Fatalf("blockers %+v %v", blockers, err)
	}
	for i, entry := range ProceedsPair() {
		reason := blockers[0].Reasons[i]
		if reason.Kind != "short_proceeds" || reason.Currency != entry.Currency || reason.Asset != "AAPL" || reason.Value != entry.Amount {
			t.Fatalf("reason %d %+v", i, reason)
		}
	}
	for _, force := range []bool{false, true} {
		if err := r.DeleteAsset(ctx, "EUR", force); err == nil {
			t.Fatalf("deleted currency force=%v", force)
		}
	}
	if err := r.DeleteAccount(ctx, b.Account, false); err == nil {
		t.Fatal("deleted proceeds only account")
	}
	CheckProceeds(t, r, "acc-1", ProceedsPair())
	if err := r.DeleteAccount(ctx, b.Account, true); err != nil {
		t.Fatal(err)
	}
	list, err := r.ListBalances(ctx, "", "")
	if err != nil || len(list) != 1 || list[0].Account != "neighbor" || !slices.Equal(list[0].ShortProceeds, ProceedsPair()) {
		t.Fatalf("cascade %+v %v", list, err)
	}
	if err := r.DeleteAsset(ctx, "AAPL", true); err != nil {
		t.Fatal(err)
	}
	if list, err := r.ListBalances(ctx, "", ""); err != nil || len(list) != 0 {
		t.Fatalf("asset cascade %+v %v", list, err)
	}
}

// CheckProceedsSettlement checks all legs of a blocked execution.
func CheckProceedsSettlement(t *testing.T, r store.RealmStore, st domain.OrderSettlement) {
	t.Helper()
	ctx := t.Context()
	PutProceeds(t, r, st.Account, domain.Balance{Held: "1", Incoming: "2", RealizedPnl: "6", AverageEntryPrice: "33"})
	before := CheckProceeds(t, r, st.Account, ProceedsPair())
	detail, err := r.GetOrder(ctx, st.Order)
	if err != nil {
		t.Fatal(err)
	}
	// Synthetic store probe. Repeating AAPL separates ordinary fields
	// from pair uniqueness. The held decrease releases EUR and unsold USD
	// reports an increase in EUR proceeds, neither of which is an SDK fill.
	syntheticLeg := domain.BalanceSettlement{Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{
		HeldDelta: "-1", HeldResult: "0", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "EUR", Delta: "-1", Absolute: "3"}},
	}}
	st.Balances = []domain.BalanceSettlement{syntheticLeg, syntheticLeg}
	if _, err := r.RecordOrderSettlement(ctx, st); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("repeated pair: %v", err)
	}
	if b := CheckProceeds(t, r, st.Account, ProceedsPair()); !reflect.DeepEqual(b, before) {
		t.Fatalf("partial repeated pair %+v", b)
	}
	if d, err := r.GetOrder(ctx, st.Order); err != nil || !reflect.DeepEqual(d, detail) {
		t.Fatalf("repeated pair changed order %+v %v", d, err)
	}
	st.Blocks = []domain.AccountBlock{{Account: st.Account, Code: domain.RejectCodePnlKillSwitchTriggered, Reason: "kill switch"}}
	st.Balances[1].Outcome = domain.AdjustmentOutcomeAccepted{IncomingDelta: "-2", IncomingResult: "0"}
	st.Balances = append(st.Balances, domain.BalanceSettlement{Asset: "USD", Outcome: domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "1", BalanceResult: "1", ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "EUR", Delta: "2", Absolute: "2"}},
	}}, domain.BalanceSettlement{Asset: "EUR", Outcome: domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "40", BalanceResult: "40",
	}})
	if _, err := r.RecordOrderSettlement(ctx, st); err != nil {
		t.Fatal(err)
	}
	want := ProceedsPair()
	want[0].Amount = "3"
	b := CheckProceeds(t, r, st.Account, want)
	if b.Held != "0" || b.Incoming != "0" || b.RealizedPnl != "" || b.RealizedPnlHaltReason != domain.PnlHaltReasonMissingFx || b.AverageEntryPrice != "" {
		t.Fatalf("flat execution %+v", b)
	}
	if cash, ok, err := r.GetBalance(ctx, st.Account, "USD"); err != nil || !ok || cash.Available != "1" || !slices.Equal(cash.ShortProceeds, []domain.ShortProceeds{{Currency: "EUR", Amount: "2"}}) {
		t.Fatalf("money leg %+v %v", cash, err)
	}
	if cash, ok, err := r.GetBalance(ctx, st.Account, "EUR"); err != nil || !ok || cash.Available != "40" {
		t.Fatalf("EUR outside order pair: available=%q ok=%v err=%v, want 40", cash.Available, ok, err)
	}
	// An execution reports the average of every position it changes, so one it
	// leaves out is gone; a reservation changes no position, even when the
	// engine rounds what is left available.
	st = domain.OrderSettlement{
		Order: st.Order, Account: st.Account, OrderStatus: st.OrderStatus, Leaves: st.Leaves,
		AllowedFrom: []domain.OrderStatus{st.OrderStatus},
	}
	for _, tc := range []struct {
		name          string
		before        domain.Balance
		out           domain.AdjustmentOutcomeAccepted
		reported      bool
		average, left string
	}{
		{"reserved with rounding", domain.Balance{Available: "-100", AverageEntryPrice: "33"}, domain.AdjustmentOutcomeAccepted{
			BalanceDelta: "-3.3333333333333333333333333333", BalanceResult: "-103.33333333333333333333333333",
			HeldDelta: "3.3333333333333333333333333333", HeldResult: "3.3333333333333333333333333333",
		}, false, "", "33"},
		{"traded for its own fee", domain.Balance{Available: "-2", Incoming: "1", AverageEntryPrice: "33"}, domain.AdjustmentOutcomeAccepted{
			IncomingDelta: "-1", IncomingResult: "0", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		}, true, "", ""},
		{"reserved", domain.Balance{Available: "-2", AverageEntryPrice: "33"}, domain.AdjustmentOutcomeAccepted{
			BalanceDelta: "-1", BalanceResult: "-3", HeldDelta: "1", HeldResult: "1",
		}, false, "", "33"},
		{"grown", domain.Balance{Available: "-2", AverageEntryPrice: "33"}, domain.AdjustmentOutcomeAccepted{
			BalanceDelta: "-1", BalanceResult: "-3",
		}, false, "", ""},
		{"grown at a price", domain.Balance{Available: "-2", AverageEntryPrice: "33"}, domain.AdjustmentOutcomeAccepted{
			BalanceDelta: "-1", BalanceResult: "-3",
		}, false, "34", "34"},
		{"turned over with an order still open", domain.Balance{Available: "-2", Incoming: "5", AverageEntryPrice: "33"}, domain.AdjustmentOutcomeAccepted{
			BalanceDelta: "3", BalanceResult: "1", IncomingDelta: "-3", IncomingResult: "2",
		}, false, "", ""},
	} {
		PutProceeds(t, r, st.Account, tc.before)
		tc.out.AverageEntryPrice = tc.average
		st.Balances = []domain.BalanceSettlement{{Asset: "AAPL", Outcome: tc.out, AverageReported: tc.reported}}
		if _, err := r.RecordOrderSettlement(ctx, st); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if b := CheckProceeds(t, r, st.Account, ProceedsPair()); b.AverageEntryPrice != tc.left {
			t.Fatalf("%s: average %q, want %q", tc.name, b.AverageEntryPrice, tc.left)
		}
	}
	if err := r.UpsertBalance(ctx, domain.Balance{Account: st.Account, Asset: "AAPL", Available: "0"}); err != nil {
		t.Fatal(err)
	}
	CheckProceeds(t, r, st.Account, nil)
	PutProceeds(t, r, st.Account, domain.Balance{Available: "-2"})
	if err := r.DeleteBalance(ctx, st.Account, "AAPL"); err != nil {
		t.Fatal(err)
	}
	if rows, err := r.ListBalances(ctx, "", ""); err != nil || len(rows) != 2 {
		t.Fatalf("intentional deletion %+v %v", rows, err)
	}
}

// CheckProceedsDecision checks rejection, price retention and pruning.
func CheckProceedsDecision(t *testing.T, r store.RealmStore) {
	t.Helper()
	ctx := t.Context()
	PutProceeds(t, r, "acc-1", domain.Balance{Incoming: "1", AverageEntryPrice: "033"})
	before := CheckProceeds(t, r, "acc-1", ProceedsPair())
	apply := func(out domain.AdjustmentOutcomeAccepted) {
		t.Helper()
		if _, err := r.RecordAccountAdjustment(ctx, ProceedsCommand(t, "acc-1", out)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := ProceedsCommand(t, "acc-1", domain.AdjustmentOutcomeAccepted{BalanceDelta: "8", BalanceResult: "8"})
	accepted := cmd.Adjustment.Accepted
	cmd.Adjustment.Accepted = nil
	cmd.Adjustment.Rejected = &domain.AdjustmentOutcomeRejected{Code: "invalid_field_value", Reason: "invalid"}
	if _, err := r.RecordAccountAdjustment(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	if b := CheckProceeds(t, r, "acc-1", ProceedsPair()); !reflect.DeepEqual(b, before) {
		t.Fatalf("rejection changed %+v", b)
	}
	for _, conflict := range []bool{true, false} {
		if conflict {
			cmd.Adjustment.Accepted = accepted
		} else {
			cmd.Adjustment.Accepted = nil
			cmd.Adjustment.Rejected = nil
		}
		if _, err := r.RecordAccountAdjustment(ctx, cmd); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("contradictory %v: %v", conflict, err)
		}
	}
	if audit, err := r.ListAudit(ctx, 10); err != nil || len(audit) != 1 {
		t.Fatalf("decision audit %+v %v", audit, err)
	}
	if rows, err := r.ListAdjustments(ctx, "acc-1", "", 10); err != nil || len(rows) != 1 || rows[0].Rejected == nil {
		t.Fatalf("decision history %+v %v", rows, err)
	}
	apply(domain.AdjustmentOutcomeAccepted{IncomingDelta: "-1", IncomingResult: "0"})
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.Incoming != "0" || got.AverageEntryPrice != "033" {
		t.Fatalf("incoming=%q average=%q, want 0 and 033", got.Incoming, got.AverageEntryPrice)
	}
	// A numeric P&L request retains the flat slot's price. The SDK
	// reports its canonical spelling, distinguishable from the stored one.
	retained, err := adjustmentPair("acc-1", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", RealizedPnl: "7",
	}, domain.AdjustmentOutcomeAccepted{
		RealizedPnlDelta: "7", RealizedPnlResult: "7", AverageEntryPrice: "33",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecordAccountAdjustment(ctx, retained); err != nil {
		t.Fatal(err)
	}
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.AverageEntryPrice != "33" || got.RealizedPnl != "7" {
		t.Fatalf("reported average %+v", got)
	}
	apply(domain.AdjustmentOutcomeAccepted{BalanceDelta: "-1", BalanceResult: "-1", AverageEntryPrice: "41"})
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.Available != "-1" || got.AverageEntryPrice != "41" {
		t.Fatalf("available=%q average=%q, want -1 and 41", got.Available, got.AverageEntryPrice)
	}
	apply(domain.AdjustmentOutcomeAccepted{HeldDelta: "-1", HeldResult: "-1", AverageEntryPrice: "41"})
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.Held != "-1" || got.AverageEntryPrice != "41" {
		t.Fatalf("held=%q average=%q, want -1 and 41", got.Held, got.AverageEntryPrice)
	}
	apply(domain.AdjustmentOutcomeAccepted{HeldDelta: "4", HeldResult: "3"})
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.Held != "3" || got.AverageEntryPrice != "" {
		t.Fatalf("held=%q average=%q, want 3 and none", got.Held, got.AverageEntryPrice)
	}
	apply(domain.AdjustmentOutcomeAccepted{HeldDelta: "-3", HeldResult: "0"})
	apply(domain.AdjustmentOutcomeAccepted{BalanceDelta: "0", BalanceResult: "-1", AverageEntryPrice: "41"})
	apply(domain.AdjustmentOutcomeAccepted{BalanceDelta: "-1", BalanceResult: "-2"})
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.Available != "-2" || got.AverageEntryPrice != "" {
		t.Fatalf("available=%q average=%q, want -2 and none", got.Available, got.AverageEntryPrice)
	}
	apply(domain.AdjustmentOutcomeAccepted{BalanceDelta: "0", BalanceResult: "-2", AverageEntryPrice: "41"})
	// The engine drops a price sent with a held change that empties the position.
	dropped, err := adjustmentPair("acc-1", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", AverageEntryPrice: "42",
		Held: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "2"},
	}, domain.AdjustmentOutcomeAccepted{HeldDelta: "2", HeldResult: "2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecordAccountAdjustment(ctx, dropped); err != nil {
		t.Fatal(err)
	}
	if got := CheckProceeds(t, r, "acc-1", ProceedsPair()); got.Held != "2" || got.AverageEntryPrice != "" {
		t.Fatalf("held=%q average=%q, want 2 and none", got.Held, got.AverageEntryPrice)
	}
	apply(domain.AdjustmentOutcomeAccepted{BalanceDelta: "0", BalanceResult: "-2", AverageEntryPrice: "41"})
	apply(domain.AdjustmentOutcomeAccepted{RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx, ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "-1", Absolute: "6"}}})
	want := ProceedsPair()
	want[1].Amount = "6"
	if got := CheckProceeds(t, r, "acc-1", want); got.RealizedPnl != "" || got.RealizedPnlHaltReason != domain.PnlHaltReasonMissingFx || got.AverageEntryPrice != "" {
		t.Fatalf("halt %+v", got)
	}
	apply(domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "-6", Absolute: "0.00"}}})
	CheckProceeds(t, r, "acc-1", want[:1])
	for _, pnl := range []string{"", "0"} {
		if err := r.UpsertBalance(ctx, domain.Balance{Account: "acc-1", Asset: "AAPL", Available: "1", RealizedPnl: pnl}); err != nil {
			t.Fatal(err)
		}
		if b := CheckProceeds(t, r, "acc-1", nil); b.RealizedPnl != pnl {
			t.Fatalf("before pruning %+v", b)
		}
		apply(domain.AdjustmentOutcomeAccepted{BalanceDelta: "-1", BalanceResult: "0", RealizedPnlDelta: pnl, RealizedPnlResult: pnl})
		if _, ok, err := r.GetBalance(ctx, "acc-1", "AAPL"); err != nil || ok {
			t.Fatalf("prune %q ok=%v err=%v", pnl, ok, err)
		}
	}
}

// CheckProceedsCurrencyRestriction checks deletion and dependency precedence.
func CheckProceedsCurrencyRestriction(t *testing.T, r store.RealmStore) {
	t.Helper()
	ctx := t.Context()
	if err := r.UpsertBalance(ctx, domain.Balance{Account: "acc-1", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0",
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "7"}}}); err != nil {
		t.Fatal(err)
	}
	check := func(asset string, force bool, want ...domain.DependentCount) {
		t.Helper()
		err := r.DeleteAsset(ctx, asset, force)
		var deps domain.HasDependentsError
		if !errors.Is(err, domain.ErrHasDependents) || !errors.As(err, &deps) || !slices.Equal(deps.Dependents, want) {
			t.Fatalf("delete %s force=%v want %v got %+v %v", asset, force, want, deps.Dependents, err)
		}
	}
	for _, force := range []bool{false, true} {
		check("USD", force, domain.DependentCount{Kind: "balance_short_proceeds", Count: 1})
	}
	if _, err := r.CreateAccount(ctx, domain.Account{Code: "cash", Currency: "USD"}); err != nil {
		t.Fatal(err)
	}
	for _, asset := range []string{"USD", "AAPL"} {
		if err := r.UpsertBalance(ctx, domain.Balance{Account: "cash", Asset: asset, Available: "-1", Held: "0", Incoming: "0",
			ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "2"}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, force := range []bool{false, true} {
		check("USD", force, domain.DependentCount{Kind: "account_currency", Count: 1},
			domain.DependentCount{Kind: "balance_short_proceeds", Count: 3})
	}
	check("AAPL", false, domain.DependentCount{Kind: "balance", Count: 2})
	if err := r.DeleteAsset(ctx, "AAPL", true); err != nil {
		t.Fatal(err)
	}
	check("USD", true, domain.DependentCount{Kind: "account_currency", Count: 1},
		domain.DependentCount{Kind: "balance_short_proceeds", Count: 1})
}

// CheckProceedsFirstCurrency uses a fresh desk and its first AAPL assignment
// for each position. The caller provisions the node and its currency assets.
func CheckProceedsFirstCurrency(t *testing.T, setup func() (store.RealmStore, func() error)) {
	t.Helper()
	for _, quantity := range []string{"0", "1", "plain"} {
		r, assign := setup()
		b := domain.Balance{Account: "desk", Asset: "AAPL", Available: quantity, ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "2"}}}
		if quantity == "plain" {
			b.Available = "1"
			b.ShortProceeds = nil
		}
		if err := r.UpsertBalance(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		err := assign()
		var blocked domain.CurrencyChangeBlockedError
		if quantity == "plain" {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errors.As(err, &blocked) {
			t.Fatalf("first assignment %s: %v", quantity, err)
		}
	}
}

// CheckProceedsRename exercises the same currency rename on both stores.
func CheckProceedsRename(t *testing.T, r store.RealmStore) {
	t.Helper()
	ctx := t.Context()
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "AAPL", Available: "-1",
		ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "4"}, {Currency: "USD", Amount: "7"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpdateAsset(ctx, "USD", domain.Asset{Code: "CAD"}); err != nil {
		t.Fatal(err)
	}
	check := func(amount string) {
		t.Helper()
		want := []domain.ShortProceeds{{Currency: "CAD", Amount: amount}, {Currency: "EUR", Amount: "4"}}
		rows, err := r.ListBalances(ctx, "acc-1", "AAPL")
		if err != nil || len(rows) != 1 || !slices.Equal(rows[0].ShortProceeds, want) {
			t.Fatalf("renamed proceeds: want %v, got %+v err=%v", want, rows, err)
		}
	}
	check("7")
	if err := r.DeleteAsset(ctx, "CAD", true); err == nil {
		t.Fatal("deleted renamed proceeds currency")
	}
	cmd := Adjustment(t, "acc-1", "AAPL", domain.AdjustmentOutcomeAccepted{
		ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "CAD", Delta: "2", Absolute: "9"}},
	})
	if _, err := r.RecordAccountAdjustment(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	check("9")
}

// CheckProceedsCosts checks unknown, known-zero and negative costs on both stores.
func CheckProceedsCosts(t *testing.T, r store.RealmStore, account domain.AccountID) {
	t.Helper()
	ctx := t.Context()
	row := domain.Balance{Account: account, Asset: "AAPL", Available: "-2", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "2", CostBasis: "-3"}, {Currency: "USD", Amount: "7"}}}
	if err := r.UpsertBalance(ctx, row); err != nil {
		t.Fatal(err)
	}
	CheckProceeds(t, r, account, row.ShortProceeds)
	for _, cost := range []string{"0", "", "-4"} {
		out := domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "EUR", Delta: "0", Absolute: "2", CostBasis: cost}}}
		if _, err := r.RecordAccountAdjustment(ctx, ProceedsCommand(t, account, out)); err != nil {
			t.Fatal(err)
		}
		row.ShortProceeds[0].CostBasis = cost
		CheckProceeds(t, r, account, row.ShortProceeds)
	}
	out := domain.AdjustmentOutcomeAccepted{BalanceDelta: "0", BalanceResult: "-2"}
	if _, err := r.RecordAccountAdjustment(ctx, ProceedsCommand(t, account, out)); err != nil {
		t.Fatal(err)
	}
	CheckProceeds(t, r, account, row.ShortProceeds)
}
