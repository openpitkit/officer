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

package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/store/sqlite"
)

// newMissingAccountNode builds a node on the real OpenPit engine and a fresh
// sqlite store, so a barrier that names an unknown account is exercised end to
// end rather than against a fake.
func newMissingAccountNode(t *testing.T) (node.Node, domain.Caller) {
	t.Helper()
	n, _ := openMissingAccountNode(t, t.TempDir()+"/officer.db")
	return n, domain.Caller{
		Source:    domain.SourcePanel,
		Principal: domain.PrincipalOperator,
	}
}

// openMissingAccountNode opens a node on the sqlite store at path. The returned
// close stops the node and its store, so a test can reopen the same file as a
// restart.
func openMissingAccountNode(t *testing.T, path string) (node.Node, func()) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.New(path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.BindExecutionPolicyProviders(fwtrading.NewRegistry().SupportsExecutionPolicy); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	n, _, err := node.NewLocalNode(
		ctx,
		domain.DefaultRealm,
		st,
		NewOpenPitEngineBuildFunc(),
		func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) },
		node.WithBalanceSeedCheck(CheckBalanceSeed),
	)
	if err != nil {
		t.Fatalf("NewLocalNode: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n, func() {
		if err := n.Close(); err != nil {
			t.Fatalf("close node: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}
}

// fundMissingAccount gives the account enough quote balance to place the test
// orders. It runs with the create choice because the barrier under test has
// already registered the account.
func fundMissingAccount(
	t *testing.T, n node.Node, caller domain.Caller, account domain.AccountID,
) {
	t.Helper()
	if _, err := n.ApplyAdjustment(
		context.Background(), node.NewMutationKey(),
		account,
		domain.ExternalID(""),
		domain.AdjustmentRequest{
			Type:  domain.AdjustmentTypeDeposit,
			Asset: "USDT",
			Balance: &domain.AdjustmentAmount{
				Mode:  domain.AdjustmentModeAbsolute,
				Value: "1000000",
			},
		},
		domain.MissingAccountCreate,
		caller, domain.MissingAssetCreate,
	); err != nil {
		t.Fatalf("fund %q: %v", account, err)
	}
}

func missingAccountOrder(
	account domain.AccountID, quantity string,
) domain.Order {
	return domain.Order{
		Account:     account,
		BaseAsset:   "BTC",
		QuoteAsset:  "USDT",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: quantity,
		Price:       "100",
	}
}

// assertAutoCreatedByBarrier checks the barrier registered the account it named
// with default settings: no group and no currency of its own.
func assertAutoCreatedByBarrier(
	t *testing.T, n node.Node, account domain.AccountID,
) {
	t.Helper()
	stored, _, err := n.GetAccountState(
		context.Background(), account,
	)
	if err != nil {
		t.Fatalf("GetAccountState(%q): %v", account, err)
	}
	if stored.GroupCode != "" || stored.Currency != "" {
		t.Fatalf("auto-created account = %+v, want no group and no currency",
			stored)
	}
}

// TestPutOrderSizeLimit_CreatedAccountBarrierIsEnforced is the acceptance path
// for the order-size policy: the barrier names an account that
// does not exist, "create" registers it, and the live engine enforces the
// barrier on the very next order.
func TestPutOrderSizeLimit_CreatedAccountBarrierIsEnforced(t *testing.T) {
	ctx := context.Background()
	n, caller := newMissingAccountNode(t)
	const account = domain.AccountID("os-acc")

	// Quantity caps are keyed by the traded underlying asset.
	if _, _, err := n.PutOrderSizeLimit(ctx, node.NewMutationKey(), domain.LimitOrderSize{
		Mode:        domain.RuleModeReject,
		Scope:       domain.ScopeAccountUnderlyingAsset,
		Account:     account,
		Asset:       "BTC",
		MaxQuantity: "1",
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("PutOrderSizeLimit: %v", err)
	}
	assertAutoCreatedByBarrier(t, n, account)
	fundMissingAccount(t, n, caller, account)

	within, err := n.SubmitOrder(ctx, node.NewMutationKey(), missingAccountOrder(account, "0.5"), domain.MissingAccountCreate, caller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder within barrier: %v", err)
	}
	if within.Status != domain.OrderStatusCommitted {
		t.Fatalf("order within barrier status = %q, want committed", within.Status)
	}

	over, err := n.SubmitOrder(ctx, node.NewMutationKey(), missingAccountOrder(account, "5"), domain.MissingAccountCreate, caller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder over barrier: %v", err)
	}
	if over.Status != domain.OrderStatusRejected {
		t.Fatalf("order over barrier status = %q, want rejected", over.Status)
	}
}

// TestPutRateLimit_CreatedAccountBarrierIsEnforced is the same acceptance path
// for the rate policy on the plain account scope.
func TestPutRateLimit_CreatedAccountBarrierIsEnforced(t *testing.T) {
	ctx := context.Background()
	n, caller := newMissingAccountNode(t)
	const account = domain.AccountID("rl-acc")

	if _, _, err := n.PutRateLimit(ctx, node.NewMutationKey(), domain.LimitRate{Mode: domain.RuleModeReject,
		Scope:     domain.ScopeAccount,
		Account:   account,
		MaxOrders: 1,
		Window:    time.Hour,
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("PutRateLimit: %v", err)
	}
	assertAutoCreatedByBarrier(t, n, account)
	fundMissingAccount(t, n, caller, account)

	first, err := n.SubmitOrder(ctx, node.NewMutationKey(), missingAccountOrder(account, "0.5"), domain.MissingAccountCreate, caller, nil)
	if err != nil {
		t.Fatalf("first SubmitOrder: %v", err)
	}
	if first.Status != domain.OrderStatusCommitted {
		t.Fatalf("first order status = %q, want committed", first.Status)
	}

	second, err := n.SubmitOrder(ctx, node.NewMutationKey(), missingAccountOrder(account, "0.5"), domain.MissingAccountCreate, caller, nil)
	if err != nil {
		t.Fatalf("second SubmitOrder: %v", err)
	}
	if second.Status != domain.OrderStatusRejected {
		t.Fatalf("second order status = %q, want rejected by the rate barrier",
			second.Status)
	}
}

// TestPutSpotFundsPnlBoundsLimit_CreatedAccountBarrierIsEnforced is the same
// acceptance path for the SpotFunds P&L-bounds policy: the created account
// inherits the reserved default-group currency, so the engine can evaluate its
// account-currency P&L and kill-switches it once a realized loss breaches the
// barrier the same call installed.
func TestPutSpotFundsPnlBoundsLimit_CreatedAccountBarrierIsEnforced(t *testing.T) {
	ctx := context.Background()
	n, caller := newMissingAccountNode(t)
	const account = domain.AccountID("pnl-acc")

	if err := n.SetDefaultGroupCurrency(ctx, node.NewMutationKey(), "USDT", caller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency: %v", err)
	}
	if _, _, err := n.PutSpotFundsPnlBoundsLimit(ctx, node.NewMutationKey(), domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:       domain.SpotFundsPnlAxisRealized,
		Scope:      domain.ScopeAccount,
		Account:    account,
		Currency:   "USDT",
		LowerBound: "-1",
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller); err != nil {
		t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
	}
	assertAutoCreatedByBarrier(t, n, account)
	fundMissingAccount(t, n, caller, account)

	// Buy high, then sell low: the round trip realizes an account-currency loss
	// well past the barrier the create call installed.
	buy := missingAccountOrder(account, "1")
	if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("buy SubmitImmediate: err=%v result=%+v", err, result)
	}
	sell := buy
	sell.Side = domain.OrderSideSell
	sell.Price = "1"
	if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), sell, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("sell SubmitImmediate: err=%v result=%+v", err, result)
	}

	stored, _, err := n.GetAccountState(ctx, account)
	if err != nil {
		t.Fatalf("GetAccountState: %v", err)
	}
	if !stored.Blocked {
		t.Fatalf("account = %+v, want kill-switched by the P&L barrier", stored)
	}
}

// TestPutSpotFundsPnlBoundsLimit_UnrealizedAndTotalBlockOnNextOrder is the
// acceptance path for the unrealized and total P&L bounds: a position opened at
// the mark stays within the bound, a lower mark takes its unrealized loss past
// it, and the next order is rejected and blocks the account with the one P&L
// kill-switch code and the SDK text naming the bound. The block survives a
// restart, and an operator unblock lifts it in Officer and in the engine.
func TestPutSpotFundsPnlBoundsLimit_UnrealizedAndTotalBlockOnNextOrder(t *testing.T) {
	for axis, wantDetails := range map[domain.SpotFundsPnlAxis]string{
		domain.SpotFundsPnlAxisUnrealized: "account unrealized pnl",
		domain.SpotFundsPnlAxisTotal:      "account total pnl",
	} {
		t.Run(string(axis), func(t *testing.T) {
			ctx := context.Background()
			path := t.TempDir() + "/officer.db"
			n, closeNode := openMissingAccountNode(t, path)
			caller := domain.Caller{
				Source:    domain.SourcePanel,
				Principal: domain.PrincipalOperator,
			}
			const account = domain.AccountID("upnl-acc")

			if err := n.SetDefaultGroupCurrency(ctx, node.NewMutationKey(), "USDT", caller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("SetDefaultGroupCurrency: %v", err)
			}
			if _, _, err := n.PutSpotFundsPnlBoundsLimit(ctx, node.NewMutationKey(), domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis:       axis,
				Scope:      domain.ScopeAccount,
				Account:    account,
				Currency:   "USDT",
				LowerBound: "-10",
			}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller); err != nil {
				t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
			}
			fundMissingAccount(t, n, caller, account)
			mark := btcMarker(t, n, caller)

			mark("100")
			buy := missingAccountOrder(account, "1")
			if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
				t.Fatalf("buy at the mark: err=%v result=%+v", err, result)
			}
			if stored, _, err := n.GetAccountState(ctx, account); err != nil || stored.Blocked {
				t.Fatalf("account after the buy = %+v (err %v), want not blocked", stored, err)
			}

			// An unrealized loss of 50 on the one BTC, past the -10 bound.
			mark("50")
			if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictReject {
				t.Fatalf("order after the breach: err=%v result=%+v, want rejected", err, result)
			}
			assertPnlBlocked(t, n, account, wantDetails)

			// After a restart the mark is back within the bound, yet the engine
			// still rejects: it rebuilt the block from the store.
			closeNode()
			n, _ = openMissingAccountNode(t, path)
			assertPnlBlocked(t, n, account, wantDetails)
			mark = btcMarker(t, n, caller)
			mark("100")
			if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictReject {
				t.Fatalf("order after the restart: err=%v result=%+v, want rejected", err, result)
			}

			if _, err := n.SetAccountBlocked(
				ctx, node.NewMutationKey(), account, false, "", domain.MissingAccountReject, caller,
			); err != nil {
				t.Fatalf("unblock: %v", err)
			}
			if stored, _, err := n.GetAccountState(ctx, account); err != nil || stored.Blocked {
				t.Fatalf("account after the unblock = %+v (err %v), want not blocked", stored, err)
			}
			if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
				t.Fatalf("order after the unblock: err=%v result=%+v, want accepted", err, result)
			}
		})
	}
}

// TestPutSpotFundsPnlBoundsLimit_RestartWithinBoundStaysUnblocked restarts an
// account that holds a position within its unrealized and total bounds: the
// rebuilt engine does not block it.
func TestPutSpotFundsPnlBoundsLimit_RestartWithinBoundStaysUnblocked(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/officer.db"
	n, closeNode := openMissingAccountNode(t, path)
	caller := domain.Caller{Source: domain.SourcePanel, Principal: domain.PrincipalOperator}
	const account = domain.AccountID("restart-acc")

	if err := n.SetDefaultGroupCurrency(ctx, node.NewMutationKey(), "USDT", caller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency: %v", err)
	}
	for _, axis := range []domain.SpotFundsPnlAxis{
		domain.SpotFundsPnlAxisUnrealized, domain.SpotFundsPnlAxisTotal,
	} {
		if _, _, err := n.PutSpotFundsPnlBoundsLimit(ctx, node.NewMutationKey(), domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
			Axis: axis, Scope: domain.ScopeAccount, Account: account,
			Currency: "USDT", LowerBound: "-1000",
		}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller); err != nil {
			t.Fatalf("PutSpotFundsPnlBoundsLimit(%s): %v", axis, err)
		}
	}
	fundMissingAccount(t, n, caller, account)
	btcMarker(t, n, caller)("100")
	if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), missingAccountOrder(account, "1"), domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("buy at the mark: err=%v result=%+v", err, result)
	}

	closeNode()
	n, _ = openMissingAccountNode(t, path)
	if stored, _, err := n.GetAccountState(ctx, account); err != nil || stored.Blocked {
		t.Fatalf("account after the restart = %+v (err %v), want not blocked", stored, err)
	}
}

// TestPutSpotFundsPnlBoundsLimit_RealizedBlocksAtPreTrade covers the realized
// bound the same way: a fill past it blocks the account, and once the operator
// lifts the block with the loss still past the bound, the next order is
// rejected at pre-trade and blocks the account again.
func TestPutSpotFundsPnlBoundsLimit_RealizedBlocksAtPreTrade(t *testing.T) {
	ctx := context.Background()
	n, caller := newMissingAccountNode(t)
	const account = domain.AccountID("rpnl-acc")

	if err := n.SetDefaultGroupCurrency(ctx, node.NewMutationKey(), "USDT", caller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency: %v", err)
	}
	if _, _, err := n.PutSpotFundsPnlBoundsLimit(ctx, node.NewMutationKey(), domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:       domain.SpotFundsPnlAxisRealized,
		Scope:      domain.ScopeAccount,
		Account:    account,
		Currency:   "USDT",
		LowerBound: "-1",
	}, domain.LimitWriteReplace, domain.MissingAccountCreate, caller); err != nil {
		t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
	}
	fundMissingAccount(t, n, caller, account)
	buy := missingAccountOrder(account, "1")
	sell := buy
	sell.Side = domain.OrderSideSell
	sell.Price = "1"
	for _, o := range []domain.Order{buy, sell} {
		if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictAccept {
			t.Fatalf("%s SubmitImmediate: err=%v result=%+v", o.Side, err, result)
		}
	}
	assertPnlBlocked(t, n, account, "realized pnl")

	if _, err := n.SetAccountBlocked(
		ctx, node.NewMutationKey(), account, false, "", domain.MissingAccountReject, caller,
	); err != nil {
		t.Fatalf("unblock: %v", err)
	}
	if _, result, err := n.SubmitImmediate(ctx, node.NewMutationKey(), buy, domain.MissingAccountCreate, caller, nil); err != nil || result.Verdict != domain.VerdictReject {
		t.Fatalf("order after the unblock: err=%v result=%+v, want rejected", err, result)
	}
	assertPnlBlocked(t, n, account, "realized pnl")
}

// btcMarker registers the BTC and USDT assets the test orders trade and
// returns a function that pushes a BTC/USDT mark to the live engine.
func btcMarker(t *testing.T, n node.Node, caller domain.Caller) func(price string) {
	t.Helper()
	ctx := context.Background()
	assets, err := n.ListAssets(ctx)
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	ids := make(map[string]domain.EngineAssetID, len(assets))
	for _, asset := range assets {
		ids[asset.Code] = asset.EngineAssetID
	}
	for _, code := range []string{"BTC", "USDT"} {
		if _, ok := ids[code]; ok {
			continue
		}
		asset, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		if err != nil {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
		ids[code] = asset.EngineAssetID
	}
	return func(price string) {
		t.Helper()
		if err := n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{
			AsOf: time.Now(), Base: ids["BTC"], Quote: ids["USDT"], Mark: price,
		}); err != nil {
			t.Fatalf("push BTC/USDT mark %s: %v", price, err)
		}
	}
}

// assertPnlBlocked checks the account is blocked with the one P&L kill-switch
// code and SDK details naming the bound.
func assertPnlBlocked(
	t *testing.T, n node.Node, account domain.AccountID, wantDetails string,
) {
	t.Helper()
	stored, _, err := n.GetAccountState(context.Background(), account)
	if err != nil {
		t.Fatalf("GetAccountState: %v", err)
	}
	if !stored.Blocked || stored.BlockCode != domain.RejectCodePnlKillSwitchTriggered ||
		!strings.Contains(stored.BlockDetails, wantDetails) {
		t.Fatalf("account = %+v, want blocked by %s with details naming %q",
			stored, domain.RejectCodePnlKillSwitchTriggered, wantDetails)
	}
}

// TestPutSpotFundsPnlBoundsLimit_RejectLeavesNoAccount covers the refusing
// choice against the real engine: the account stays unknown and no barrier is
// installed.
func TestPutSpotFundsPnlBoundsLimit_RejectLeavesNoAccount(t *testing.T) {
	ctx := context.Background()
	n, caller := newMissingAccountNode(t)
	const account = domain.AccountID("never-created")

	_, _, err := n.PutSpotFundsPnlBoundsLimit(ctx, node.NewMutationKey(), domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:       domain.SpotFundsPnlAxisRealized,
		Scope:      domain.ScopeAccount,
		Account:    account,
		Currency:   "USDT",
		LowerBound: "-1",
	}, domain.LimitWriteReplace, domain.MissingAccountReject, caller)
	if err == nil {
		t.Fatal("PutSpotFundsPnlBoundsLimit: want ErrAccountMissing, got nil")
	}
	if !errors.Is(err, domain.ErrAccountMissing) {
		t.Fatalf("PutSpotFundsPnlBoundsLimit = %v, want ErrAccountMissing", err)
	}
	var typed domain.AccountMissingError
	if !errors.As(err, &typed) || typed.Account != account {
		t.Fatalf("error %v does not carry the missing account %q", err, account)
	}
	limits, err := n.ListLimits(ctx, account)
	if err != nil {
		t.Fatalf("ListLimits: %v", err)
	}
	if len(limits.SpotFundsPnlBoundsLimits) != 0 {
		t.Fatalf("stored P&L bounds limits = %+v, want none",
			limits.SpotFundsPnlBoundsLimits)
	}
}
