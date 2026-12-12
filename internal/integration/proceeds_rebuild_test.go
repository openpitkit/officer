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
	"errors"
	"fmt"
	"maps"
	"reflect"
	"testing"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/storetest"
)

func (h *proceedsOracle) coverage(code string) {
	if h.cash("EUR").GreaterThanOrEqual(decimal.NewFromInt(500)) {
		h.t.Fatal("cash could cover the reservation probe")
	}
	h.probe("X", "EUR", "500", code)
}

func (h *proceedsOracle) duplicate(in domain.ExecutionReportInput) {
	t := h.t
	before := storetest.RestoreDatabaseRows(t, h.db)
	count := h.live.reports
	_, err := h.n.ApplyExecutionReport(systemCtx(), node.NewMutationKey(), in, auth.SystemCaller())
	if in.ExternalID == "" || !errors.Is(err, domain.ErrAlreadyExists) || h.live.reports != count {
		t.Fatalf("duplicate %s err=%v models %d -> %d", in.ExternalID, err, count, h.live.reports)
	}
	if !reflect.DeepEqual(before, storetest.RestoreDatabaseRows(t, h.db)) {
		t.Fatal("duplicate changed database rows")
	}
	h.checkpoint("duplicate")
}

func (h *proceedsOracle) requireCover(c changes, count int, closed bool) {
	t := h.t
	t.Helper()
	if len(c.proceeds) != count {
		t.Fatalf("cover movements %+v", c)
	}
	for k, m := range c.proceeds {
		// A remaining EUR bucket costs its amount * EUR/USD; USD costs its amount.
		// Deleting the currency publishes no cost.
		wantCost := m.absolute
		if k.currency == "EUR" {
			wantCost = number(t, m.absolute).Mul(number(t, h.eurUSD)).String()
		}
		if closed {
			wantCost = ""
		}
		if c.costs[k] != wantCost {
			t.Fatalf("cover cost %+v: %q want %q", k, c.costs[k], wantCost)
		}
		if !number(t, m.delta).IsNegative() || (m.absolute == "0") != closed {
			t.Fatalf("cover %+v %+v closed=%v", k, m, closed)
		}
	}
}

func TestProceedsContinuations(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%v", cancel), func(t *testing.T) {
			h := newProceedsOracle(t, false, false, nil)
			h.buy("A", "X", "USD", "1", "100")
			if f := h.fields[positionKey{"A", "X"}]; f["available"] != "1" || f["held"] != "0" || len(h.buckets) != 0 {
				t.Fatalf("initial long %v %v", f, h.buckets)
			}
			cross := h.sell("A", "X", "USD", "2", "100")
			if cross.proceeds[bucketKey{"A", "X", "USD"}] != (movement{"100", "100"}) {
				t.Fatalf("crossing sale %+v", cross)
			}
			h.sell("A", "X", "EUR", "1", "80")
			h.sell("A", "X", "USD", "1", "100")
			if !maps.Equal(h.buckets, map[bucketKey]string{{"A", "X", "USD"}: "200", {"A", "X", "EUR"}: "80"}) || h.live.immediate != 4 {
				t.Fatalf("short prefix %v immediate=%d", h.buckets, h.live.immediate)
			}
			h.rebuild()
			h.switchMode(domain.SpotFundsLimitModeEnforce)
			cash := h.cash("USD")
			if !cash.LessThan(decimal.NewFromInt(50)) || cash.Add(number(t, h.buckets[bucketKey{"A", "X", "USD"}])).LessThan(decimal.NewFromInt(50)) {
				t.Fatalf("probe outside proceeds gap %s", cash)
			}
			h.probe("Z", "USD", "50", domain.RejectCodeInsufficientFunds)
			h.coverage("")
			hold := h.open(h.order("A", "X", "USD", domain.OrderSideBuy, "3", "60"))
			h.coverage(domain.RejectCodeInsufficientFunds)
			h.rebuild()
			h.reservation(hold)
			h.coverage(domain.RejectCodeInsufficientFunds)
			in, c := h.report(&hold, "1")
			h.requireCover(c, 2, false)
			if h.live.reports != 1 || hold.left != "2" {
				t.Fatalf("partial %d %s", h.live.reports, hold.left)
			}
			h.duplicate(in)
			h.reservation(hold)
			for _, x := range []string{"X", ""} {
				if number(t, h.fields[positionKey{"A", x}]["pnl"]).IsZero() {
					t.Fatalf("zero P&L %q", x)
				}
			}
			h.rebuild()
			h.reservation(hold)
			if cancel {
				h.coverage(domain.RejectCodeInsufficientFunds)
				saved := maps.Clone(h.buckets)
				cancelled, _ := h.report(&hold, "")
				detail, err := h.r.GetOrder(systemCtx(), cancelled.Order)
				must(t, "read cancelled order", err)
				if detail.Order.Status != domain.OrderStatusCancelled || len(detail.Trades) != 1 || !number(t, detail.Order.Leaves).IsZero() {
					t.Fatalf("terminal cancellation %+v", detail)
				}
				if len(saved) != 2 || !maps.Equal(saved, h.buckets) {
					t.Fatalf("cancel changed bucket %v -> %v", saved, h.buckets)
				}
				h.coverage("")
				c = h.buy("A", "X", "USD", "2", "60")
			} else {
				_, c = h.report(&hold, "2")
			}
			h.requireCover(c, 2, true)
			if len(h.buckets) != 0 {
				t.Fatalf("left proceeds %v", h.buckets)
			}
			h.checkpoint("closed")
			requireAccountSpotBalance(t, h.n, "A", "EUR", "80", "0", "0")
			requireAccountSpotBalance(t, h.n, "A", "USD", "20", "0", "0")
		})
	}
}

func TestProceedsOrdinaryAdjustment(t *testing.T) {
	h := newProceedsOracle(t, false, false, nil)
	h.sell("A", "X", "USD", "1", "100")
	h.sell("A", "X", "EUR", "1", "80")
	saved := maps.Clone(h.buckets)
	h.adjust("X", "-3", true)
	audits := func() []domain.AuditRow {
		filter := domain.AuditFilter{Actions: []domain.AuditAction{domain.AuditActionAdjustment}}
		rows, err := h.r.ListAuditFiltered(systemCtx(), filter, 100)
		must(t, "read adjustment audit", err)
		return rows
	}
	before := len(audits())
	h.adjust("X", "0", false)
	rows := audits()
	if len(rows) != before+1 {
		t.Fatalf("adjustment audit rows %d -> %d, want one new rejection", before, len(rows))
	}
	if row := rows[0]; row.Account != "A" || row.Asset != "X" || row.Detail.Code != domain.AuditDetailAdjustmentRejected ||
		row.Detail.Params["account"] != "A" || row.Detail.Params["asset"] != "X" {
		t.Fatalf("wrong rejection audit %+v", row)
	}
	if len(saved) != 2 || !maps.Equal(saved, h.buckets) {
		t.Fatalf("adjusted proceeds %v -> %v", saved, h.buckets)
	}
	h.rebuild()
	h.requireCover(h.buy("A", "X", "USD", "1", "70"), 2, false)
	h.requireCover(h.buy("A", "X", "USD", "2", "70"), 2, true)
	h.checkpoint("adjusted cover")
}

// An operator empties a position and sets it short without a price. The short
// has no cost basis: neither storage nor a rebuilt engine may bring back the
// price of the closed position, or covering the short books an invented P&L.
func TestAdjustmentDropsClosedCostBasis(t *testing.T) {
	h := newProceedsOracle(t, false, false, nil)
	h.buy("A", "X", "USD", "1", "100")
	h.adjust("X", "0", true)
	if b, ok, err := h.r.GetBalance(systemCtx(), "A", "X"); err != nil || (ok && b.AverageEntryPrice != "") {
		t.Fatalf("emptied position %+v %v, want no average entry price", b, err)
	}
	h.adjust("X", "-1", true)
	b, ok, err := h.r.GetBalance(systemCtx(), "A", "X")
	if err != nil || !ok || b.Available != "-1" || b.AverageEntryPrice != "" {
		t.Fatalf("short set without a price %+v %v, want -1 and no average entry price", b, err)
	}
	h.rebuild()
}

func TestProceedsDeletionAxes(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			h := newProceedsOracle(t, reverse, false, nil)
			if reverse {
				first := newProceedsOracle(t, false, false, nil).ids
				for code, id := range h.ids.assets {
					if previous, ok := first.assets[code]; !ok || id.Equal(previous) {
						t.Fatalf("unchanged mapping %s %s", code, id)
					}
				}
				for code, id := range h.ids.accounts {
					if previous, ok := first.accounts[code]; !ok || id == previous {
						t.Fatalf("unchanged account mapping %s", code)
					}
				}
			}
			h.sell("A", "X", "USD", "1", "100")
			h.sell("A", "X", "EUR", "1", "80")
			h.sell("A", "Y", "USD", "1", "70")
			h.sell("B", "Y", "USD", "1", "50")
			h.switchMode(domain.SpotFundsLimitModeEnforce)
			hold := h.open(h.order("A", "Y", "USD", domain.OrderSideBuy, "1", "70"))
			if !maps.Equal(h.buckets, map[bucketKey]string{{"A", "X", "USD"}: "100", {"A", "X", "EUR"}: "80", {"A", "Y", "USD"}: "70", {"B", "Y", "USD"}: "50"}) {
				t.Fatalf("axis setup %v", h.buckets)
			}
			h.rebuild()
			h.reservation(hold)
			_, c := h.report(&hold, "1")
			h.requireCover(c, 1, true)
			if c.fields["Y/pnl"] != (movement{"0", "0"}) {
				t.Fatalf("want explicit zero Y P&L movement, got %+v", c.fields)
			}
			if len(h.buckets) != 3 || h.buckets[bucketKey{"A", "Y", "USD"}] != "" {
				t.Fatalf("deleted wrong key %v", h.buckets)
			}
			if _, ok, err := h.r.GetBalance(systemCtx(), "A", "Y"); ok || err != nil {
				t.Fatalf("zero P&L parent retained %v", err)
			}
			h.rebuild()
			h.requireCover(h.buy("A", "X", "USD", "2", "60"), 2, true)
			if b, ok, err := h.r.GetBalance(systemCtx(), "A", "X"); err != nil || !ok || b.AverageEntryPrice != "" || number(t, b.RealizedPnl).IsZero() {
				t.Fatalf("nonzero P&L parent %+v %v", b, err)
			}
			h.checkpoint("axes")
		})
	}
}

func proceedsLimit() domain.LimitSpotFundsPnlBounds {
	return domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisRealized, Scope: domain.ScopeAccount, Account: "A", Currency: "USD", LowerBound: "-5"}
}

func putProceedsLimit(t *testing.T, n node.Node) {
	_, _, err := n.PutSpotFundsPnlBoundsLimit(systemCtx(), node.NewMutationKey(), proceedsLimit(), domain.LimitWriteReplace, domain.MissingAccountReject, auth.SystemCaller())
	must(t, "set P&L limit", err)
}

func storedBlock(t *testing.T, r store.RealmStore, blocked bool) domain.AccountBlock {
	a, ok, err := r.GetAccount(systemCtx(), "A")
	if err != nil || !ok || a.Blocked != blocked {
		t.Fatalf("want blocked=%v %+v %v", blocked, a, err)
	}
	return domain.AccountBlock{Account: a.Code, Code: a.BlockCode, Policy: a.BlockPolicy, Reason: a.BlockReason, Details: a.BlockDetails}
}

func TestProceedsMissingFX(t *testing.T) {
	h := newProceedsOracle(t, false, true, nil)
	// Bought at a known price, grown at an unknown one: no average is left.
	h.buy("A", "Y", "USD", "1", "100")
	if c := h.buy("A", "Y", "EUR", "1", "70"); c.fields["Y/average"].absolute != "" {
		t.Fatalf("average of a purchase without a rate %+v", c)
	}
	// Sold through zero without a rate, the short keeps no price of the long.
	h.buy("A", "X", "USD", "1", "100")
	c := h.sell("A", "X", "EUR", "2", "80")
	if c.fields["/pnl"].absolute != "missing_fx" || c.fields["X/pnl"].absolute != "missing_fx" || c.fields["X/average"].absolute != "" || h.buckets[bucketKey{"A", "X", "EUR"}] != "80" {
		t.Fatalf("missing FX %+v", c)
	}
	storedBlock(t, h.r, false)
	h.rebuild()
	storedBlock(t, h.r, false)
	l := proceedsLimit()
	result, err := h.ref.ConfigurePolicy(systemCtx(), l.Axis.Policy(), fw.LimitSet{SpotFundsPnlBoundsLimits: []domain.LimitSpotFundsPnlBounds{l}})
	must(t, "set reference limit", err)
	putProceedsLimit(t, h.n)
	want := domain.AccountBlock{Account: "A", Policy: "SpotFundsPolicy", Code: "pnl_kill_switch_triggered", Reason: "account pnl calculation halted", Details: "halt reason MissingFx"}
	for _, blocks := range [][]domain.AccountBlock{result.AccountBlocks, h.live.blocks, {storedBlock(t, h.r, true)}} {
		if len(blocks) != 1 || blocks[0] != want {
			t.Fatalf("halt block %+v want %+v", blocks, want)
		}
	}
	h.probe("Z", "USD", "1", want.Code)
}

func TestProceedsSeedDelegation(t *testing.T) {
	t.Parallel()
	build := engine.NewOpenPitEngineBuildFunc()
	var live *proceedsEngine
	n, r := newLocalNodeBuiltBy(t, func(s fw.Snapshot) (fw.Engine, error) {
		e, err := build(s)
		if err != nil {
			return nil, err
		}
		live = observeProceeds(e)
		return live, nil
	})
	ctx, caller := systemCtx(), auth.SystemCaller()
	_, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "A", Currency: "USD"}, caller, domain.MissingAssetCreate)
	must(t, "create account", err)
	_, err = n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "typed", Blocked: true, BlockReason: "halt", BlockCode: "pnl_kill_switch_triggered", BlockPolicy: "SpotFundsPolicy", BlockDetails: "halt reason MissingFx"}, caller, domain.MissingAssetReject)
	must(t, "create blocked account", err)
	if live.restored != 1 {
		t.Fatalf("block cause calls %d", live.restored)
	}
	_, setSpotFundsLimitModeErr := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller)
	must(t, "set mode", setSpotFundsLimitModeErr)
	putProceedsLimit(t, n)
	for i, side := range []domain.OrderSide{domain.OrderSideBuy, domain.OrderSideSell} {
		id := domain.ExternalID(side)
		live.expect(t, id, "1")
		out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{ExternalID: id, Account: "A", BaseAsset: "X", QuoteAsset: "USD", Side: side, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: []string{"100", "80"}[i]}, domain.MissingAccountReject, caller, nil)
		if err != nil || out.Status != domain.OrderStatusFilled {
			t.Fatalf("loss trade %+v %v", out, err)
		}
		capture := live.trade(id)
		must(t, "capture loss trade", capture.err)
		if capture.before != "1" {
			t.Fatalf("loss trade ReservedAmountBefore = %q, want 1", capture.before)
		}
	}
	original := storedBlock(t, r, true)
	if original.Code != "pnl_kill_switch_triggered" || original.Policy != "SpotFundsPolicy" ||
		original.Reason != "pnl kill switch triggered" ||
		original.Details != `lower bound breached: realized pnl -20, lower bound -5, currency "USD"` {
		t.Fatalf("want realized loss block, got %+v", original)
	}
	_, err = n.CreateGroup(ctx, node.NewMutationKey(), domain.AccountGroup{Code: "empty"}, caller, domain.MissingAssetReject)
	must(t, "create group", err)
	_, setAccountBlockedErr := n.SetAccountBlocked(ctx, node.NewMutationKey(), "A", false, "", domain.MissingAccountReject, caller)
	must(t, "unblock account", setAccountBlockedErr)
	storedBlock(t, r, false)
	old := live
	auditCount := func() int {
		rows, err := r.ListAudit(ctx, 100)
		must(t, "read audit", err)
		count := 0
		for _, v := range rows {
			if v.Account == "A" && v.Action == domain.AuditActionBlock {
				count++
			}
		}
		return count
	}
	count := auditCount()
	must(t, "delete group", n.DeleteGroup(ctx, node.NewMutationKey(), "empty", true, caller))
	got := storedBlock(t, r, true)
	if live == old || old.Running() || live.seeds != 1 || len(live.blocks) != 1 || got != live.blocks[0] || got != original || auditCount() != count+1 {
		t.Fatalf("seed block %+v, original %+v, delegated %v", got, original, live.blocks)
	}
}
