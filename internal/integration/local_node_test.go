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
	"path/filepath"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/secret"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/store/sqlite"
	apptrading "go.openpit.dev/officer/internal/trading"
)

// newLocalNode builds a local node that runs the OpenPit engine on a fresh
// SQLite store of the default realm, and returns it with the store bound to
// that realm, where the application keeps its signing keys. The store is sealed
// with a master key. The node is closed when the test ends.
func newLocalNode(t *testing.T) (node.Node, store.RealmStore) {
	t.Helper()
	return newLocalNodeBuiltBy(t, engine.NewOpenPitEngineBuildFunc())
}

// newLocalNodeBuiltBy is newLocalNode with every engine of the node, the first
// one and each rebuild, built by build.
func newLocalNodeBuiltBy(
	t *testing.T, build fwengine.BuildFunc, providers ...trading.Provider,
) (node.Node, store.RealmStore) {
	t.Helper()
	return newLocalNodeAt(t, filepath.Join(t.TempDir(), "officer.db"), build, providers...)
}

func newLocalNodeAt(
	t *testing.T, path string, build fwengine.BuildFunc, providers ...trading.Provider,
) (node.Node, store.RealmStore) {
	t.Helper()
	return newLocalNodeAtOnFatal(t, path, build, unexpectedFatalShutdown(t), providers...)
}

func unexpectedFatalShutdown(t *testing.T) func(error) {
	return func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) }
}

// newLocalNodeAtOnFatal is newLocalNodeAt for a test that drives the node into
// a persistence failure after the engine committed, which shuts the node down;
// onFatal receives that shutdown.
func newLocalNodeAtOnFatal(
	t *testing.T, path string, build fwengine.BuildFunc, onFatal func(error), providers ...trading.Provider,
) (node.Node, store.RealmStore) {
	t.Helper()
	target, realm, _ := newLocalNodeStoreAt(t, path, build, onFatal, providers...)
	return target, realm
}

// newLocalNodeStoreAt is newLocalNodeAtOnFatal that also returns the store the
// node runs over, for a test that composes a component the host builds from it.
func newLocalNodeStoreAt(
	t *testing.T, path string, build fwengine.BuildFunc, onFatal func(error), providers ...trading.Provider,
) (node.Node, store.RealmStore, store.Store) {
	t.Helper()
	st := openLocalNodeStore(t, path, providers...)
	target, realm := startLocalNode(t, st, build, onFatal)
	return target, realm, st
}

func startLocalNode(
	t *testing.T, st store.Store, build fwengine.BuildFunc, onFatal func(error),
) (node.Node, store.RealmStore) {
	t.Helper()
	ctx := systemCtx()
	target, _, err := node.NewLocalNode(
		ctx,
		domain.DefaultRealm,
		st,
		build,
		onFatal,
		node.WithBalanceSeedCheck(engine.CheckBalanceSeed),
	)
	if err != nil {
		_ = st.Close()
		t.Fatalf("node.NewLocalNode: %v", err)
	}
	t.Cleanup(func() { _ = target.Close() })
	realm, err := st.ForRealm(ctx, target.Realm())
	if err != nil {
		t.Fatalf("bind the node store to its realm: %v", err)
	}
	return target, realm
}

func openLocalNodeStore(t *testing.T, path string, providers ...trading.Provider) store.Store {
	t.Helper()
	masterKey, err := secret.ParseMasterKey("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatalf("ParseMasterKey: %v", err)
	}
	st, err := sqlite.New(
		path,
		domain.DefaultRealm,
		sqlite.WithMasterKey(masterKey),
	)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	registry := trading.NewRegistry()
	for _, provider := range apptrading.FirstPartyProviders() {
		if err := registry.Register(provider); err != nil {
			t.Fatal(err)
		}
	}
	for _, provider := range providers {
		if err := registry.Register(provider); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.BindExecutionPolicyProviders(registry.SupportsExecutionPolicy); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if err := st.Migrate(systemCtx()); err != nil {
		_ = st.Close()
		t.Fatalf("initialize node store: %v", err)
	}
	return st
}

func TestLocalNode_RestoreBackupNarrowedGeneralSettingsWithTradingConnection(t *testing.T) {
	t.Parallel()
	ctx := systemCtx()
	target, realm := newLocalNode(t)
	if _, err := realm.CreateTradingConnection(ctx, domain.TradingConnection{
		Provider:      domain.TradingProviderAlpaca,
		Label:         "Alpaca paper",
		Mode:          domain.TradingModePaper,
		VenueIdentity: "venue-account-1",
		Credentials:   `{"key":"secret"}`,
	}); err != nil {
		t.Fatalf("CreateTradingConnection: %v", err)
	}
	scope := backup.Scope{
		Sections: []backup.Section{backup.SectionGeneralSettings},
		Accounts: backup.EntitySelector{Accounts: []string{"selected-account"}},
	}
	archive := backup.NewArchive(
		time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC),
		"test",
		backup.RealmLabel{Code: string(domain.DefaultRealm)},
		scope,
		backup.Data{Settings: []backup.SettingEntry{{
			Key: "no_esign", Value: "0",
		}}},
		backup.CredentialFormPlaintext,
	)

	if _, _, err := target.RestoreBackup(ctx, node.NewMutationKey(), archive, backup.RestoreOptions{
		Scope: scope, Mode: backup.RestoreModeReplaceAll,
	}, auth.SystemCaller()); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	connections, err := realm.ListTradingConnections(ctx)
	if err != nil || len(connections) != 1 {
		t.Fatalf("trading connections after restore = %+v, err=%v", connections, err)
	}
}

func requireSpotBalance(t *testing.T, n node.Node, asset, available, held, incoming string) {
	t.Helper()
	requireAccountSpotBalance(t, n, "desk", asset, available, held, incoming)
}

func requireAccountSpotBalance(t *testing.T, n node.Node, account domain.AccountID, asset, available, held, incoming string) {
	t.Helper()
	rows, err := n.ListBalances(systemCtx(), account, asset)
	if err != nil {
		t.Fatal(err)
	}
	free, onHold, pending := number(t, available), number(t, held), number(t, incoming)
	if len(rows) == 0 && free.IsZero() && onHold.IsZero() && pending.IsZero() {
		return
	}
	if len(rows) != 1 || !number(t, rows[0].Available).Equal(free) ||
		!number(t, rows[0].Held).Equal(onHold) || !number(t, rows[0].Incoming).Equal(pending) {
		t.Fatalf("%s balance = %+v, want available=%s held=%s incoming=%s", asset, rows, available, held, incoming)
	}
}

func TestLocalNodeShortCovers(t *testing.T) {
	n, _ := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk"}, caller, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	if _, err := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller); err != nil {
		t.Fatal(err)
	}
	order := domain.Order{
		Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideSell,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: "100",
	}
	fill := func() {
		t.Helper()
		out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
		if err != nil || out.Status != domain.OrderStatusFilled {
			t.Fatalf("fill %s %s at %s: %s %+v, %v", order.Side, order.AmountValue, order.Price, out.Status, out.Rejects, err)
		}
	}
	reject := func(code string) {
		t.Helper()
		out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
		if err != nil || out.Status != domain.OrderStatusRejected || len(out.Rejects) != 1 || out.Rejects[0].Code != code {
			t.Fatalf("submit %s %s: %s %+v, %v, want %s", order.Side, order.AmountValue, out.Status, out.Rejects, err, code)
		}
	}
	fill()
	requireSpotBalance(t, n, "AAPL", "-2", "0", "0")
	requireSpotBalance(t, n, "USD", "0", "0", "0")
	flat, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
		Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, "0"),
	}, domain.MissingAccountReject, caller, domain.MissingAssetReject)
	if err != nil || flat.Rejected == nil || flat.Rejected.Code != "invalid_field_value" {
		t.Fatalf("flatten with held proceeds = %+v, %v, want invalid_field_value", flat.Rejected, err)
	}
	if _, _, err := n.PutPositionLimit(ctx, node.NewMutationKey(), domain.LimitPosition{
		Account: "desk", Asset: "AAPL", Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset, MaxPosition: "2",
	}, domain.LimitWriteAdd, domain.MissingAccountReject, caller, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	order.AmountValue = "1"
	reject("position_limit_exceeded")
	if _, err := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeEnforce, caller); err != nil {
		t.Fatal(err)
	}
	order.Side, order.AmountValue = domain.OrderSideBuy, "3"
	reject("insufficient_funds")
	order.AmountValue, order.Price = "1", "150"
	fill()
	requireSpotBalance(t, n, "USD", "-50", "0", "0")
	order.Price = "80"
	pending, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
	if err != nil || pending.Status != domain.OrderStatusCommitted {
		t.Fatalf("last cover = %s %+v, %v", pending.Status, pending.Rejects, err)
	}
	reject("insufficient_funds")
	if _, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
		Order: pending.ExternalID, FillQuantity: "1", FillPrice: "80", LeavesQuantity: "0", OrderStatus: domain.OrderStatusFilled,
	}, caller); err != nil {
		t.Fatal(err)
	}
	requireSpotBalance(t, n, "USD", "-30", "0", "0")
	requireSpotBalance(t, n, "AAPL", "0", "0", "0")
}

func TestLocalNodeBlockedFinalFillKeepsReservation(t *testing.T) {
	n, _ := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	deposit, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: "AAPL",
		Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, "3"),
	}, domain.MissingAccountCreate, caller, domain.MissingAssetCreate)
	if err != nil || deposit.Accepted == nil {
		t.Fatalf("deposit = %+v, %v", deposit.Rejected, err)
	}
	order, err := n.SubmitOrder(ctx, node.NewMutationKey(), domain.Order{
		Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideSell,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "3", Price: "100",
	}, domain.MissingAccountReject, caller, nil)
	if err != nil || order.Status != domain.OrderStatusCommitted || order.ReservedQuantity != "3" {
		t.Fatalf("reserve = %+v, %v", order, err)
	}
	result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
		Order: order.ExternalID, OrderStatus: domain.OrderStatusFilled, LeavesQuantity: "0",
		FillQuantity: "2", FillPrice: "79228162514264337593543950335",
	}, caller)
	if err != nil || len(result.Blocks) != 1 || result.Blocks[0].Code != domain.RejectCodeArithmeticOverflow {
		t.Fatalf("final fill blocks = %+v, err %v, want arithmetic overflow", result.Blocks, err)
	}
	requireSpotBalance(t, n, "AAPL", "1", "2", "0")
	requireSpotBalance(t, n, "USD", "0", "0", "200")
	stored, err := n.GetOrder(ctx, order.ExternalID)
	if err != nil || stored.Order.Status != domain.OrderStatusFilled || stored.Order.ReservedQuantity != "2" {
		t.Fatalf("blocked fill: status=%s reserved=%s err=%v, want filled and 2",
			stored.Order.Status, stored.Order.ReservedQuantity, err)
	}
	if _, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
		Order: order.ExternalID, OrderStatus: domain.OrderStatusCancelled, Force: true,
	}, caller); err != nil {
		t.Fatal(err)
	}
	requireSpotBalance(t, n, "AAPL", "3", "0", "0")
	requireSpotBalance(t, n, "USD", "0", "0", "0")
	stored, err = n.GetOrder(ctx, order.ExternalID)
	if err != nil || stored.Order.Status != domain.OrderStatusCancelled || stored.Order.ReservedQuantity != "0" {
		t.Fatalf("forced cancellation: status=%s reserved=%s err=%v, want cancelled and 0",
			stored.Order.Status, stored.Order.ReservedQuantity, err)
	}
}

func TestLocalNodeSettledFillWithPnlBlockClearsReservation(t *testing.T) {
	n, realm := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{
		Code: "desk", Currency: "USD",
	}, caller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.PutSpotFundsPnlBoundsLimit(ctx, node.NewMutationKey(), domain.LimitSpotFundsPnlBounds{
		Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisRealized,
		Scope: domain.ScopeAccount, Account: "desk", Currency: "USD", LowerBound: "-1",
	}, domain.LimitWriteReplace, domain.MissingAccountReject, caller); err != nil {
		t.Fatal(err)
	}
	deposit, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeDeposit, Asset: "USD",
		Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, "300"),
	}, domain.MissingAccountReject, caller, domain.MissingAssetCreate)
	if err != nil || deposit.Accepted == nil {
		t.Fatalf("deposit = %+v, %v", deposit.Rejected, err)
	}
	order, err := n.SubmitOrder(ctx, node.NewMutationKey(), domain.Order{
		Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: "100",
	}, domain.MissingAccountReject, caller, nil)
	if err != nil || order.Status != domain.OrderStatusCommitted || order.ReservedQuantity != "2" {
		t.Fatalf("reserve = %+v, %v", order, err)
	}
	correction, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{
		Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
		Incoming: adjustmentAmount(domain.AdjustmentModeAbsolute, "1"),
	}, domain.MissingAccountReject, caller, domain.MissingAssetReject)
	if err != nil || correction.Accepted == nil {
		t.Fatalf("correction = %+v, %v", correction.Rejected, err)
	}
	requireSpotBalance(t, n, "AAPL", "0", "0", "1")
	result, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
		Order: order.ExternalID, OrderStatus: domain.OrderStatusFilled, LeavesQuantity: "0",
		FillQuantity: "2", FillPrice: "100", Commission: &domain.Commission{Amount: "2", Currency: "USD"},
	}, caller)
	if err != nil || len(result.Blocks) != 1 || result.Blocks[0].Code != domain.RejectCodePnlKillSwitchTriggered {
		t.Fatalf("final fill blocks = %+v, err %v, want P&L block", result.Blocks, err)
	}
	account, ok, err := realm.GetAccount(ctx, "desk")
	if err != nil || !ok || !account.Blocked || account.BlockCode != domain.RejectCodePnlKillSwitchTriggered {
		t.Fatalf("stored P&L block = %t %s, found %t, err %v", account.Blocked, account.BlockCode, ok, err)
	}
	requireSpotBalance(t, n, "AAPL", "2", "0", "0")
	requireSpotBalance(t, n, "USD", "98", "0", "0")
	stored, err := n.GetOrder(ctx, order.ExternalID)
	if err != nil || stored.Order.Status != domain.OrderStatusFilled || stored.Order.ReservedQuantity != "0" {
		t.Fatalf("settled fill: status=%s reserved=%s err=%v, want filled and 0",
			stored.Order.Status, stored.Order.ReservedQuantity, err)
	}
}

func TestLocalNodeAdjustedOverfill(t *testing.T) {
	for _, tc := range []struct {
		deposit, held, incoming, fill, proceeds string
	}{
		{"12", "1", "100", "6", "600"},
		{"10", "0", "0", "3", "300"},
		{"13", "0", "0", "6", "600"},
	} {
		t.Run("held="+tc.held+"/fill="+tc.fill, func(t *testing.T) {
			n, _ := newLocalNode(t)
			ctx, caller := systemCtx(), auth.SystemCaller()
			adjust := func(req domain.AdjustmentRequest) {
				t.Helper()
				rec, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", req, domain.MissingAccountCreate, caller, domain.MissingAssetCreate)
				if err != nil || rec.Accepted == nil {
					t.Fatalf("adjust %s = %+v, %v", req.Asset, rec.Rejected, err)
				}
			}
			adjust(domain.AdjustmentRequest{Type: domain.AdjustmentTypeDeposit, Asset: "AAPL",
				Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, tc.deposit)})
			order := domain.Order{
				Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideSell,
				AmountKind: domain.OrderAmountKindQuantity, AmountValue: "5", Price: "100",
			}
			out, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil || out.Status != domain.OrderStatusCommitted || out.ReservedQuantity != "5" {
				t.Fatalf("reserve = %+v, %v", out, err)
			}
			adjust(domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
				Held: adjustmentAmount(domain.AdjustmentModeAbsolute, tc.held)})
			adjust(domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "USD",
				Incoming: adjustmentAmount(domain.AdjustmentModeAbsolute, tc.incoming)})
			apply := func(report domain.ExecutionReportInput) {
				t.Helper()
				if _, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), report, caller); err != nil {
					t.Fatal(err)
				}
				stored, err := n.GetOrder(ctx, out.ExternalID)
				if err != nil || stored.Order.Status != report.OrderStatus || stored.Order.ReservedQuantity != "0" || stored.Order.Leaves != "7.00" {
					t.Errorf("%s: status=%s reserved=%s leaves=%s err=%v, want 0 and 7.00",
						report.OrderStatus, stored.Order.Status, stored.Order.ReservedQuantity, stored.Order.Leaves, err)
				}
			}
			apply(domain.ExecutionReportInput{
				Order: out.ExternalID, FillQuantity: tc.fill, FillPrice: "100",
				LeavesQuantity: "7.00", OrderStatus: domain.OrderStatusPartiallyFilled,
			})
			requireSpotBalance(t, n, "AAPL", "2", "0", "0")
			requireSpotBalance(t, n, "USD", tc.proceeds, "0", "0")

			order.AmountValue = "2"
			next, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil || next.Status != domain.OrderStatusCommitted {
				t.Fatalf("next sale = %s %+v, %v", next.Status, next.Rejects, err)
			}
			requireSpotBalance(t, n, "AAPL", "0", "2", "0")
			requireSpotBalance(t, n, "USD", tc.proceeds, "0", "200")
			apply(domain.ExecutionReportInput{Order: out.ExternalID, OrderStatus: domain.OrderStatusCancelled})
			requireSpotBalance(t, n, "AAPL", "0", "2", "0")
			requireSpotBalance(t, n, "USD", tc.proceeds, "0", "200")
			excess, err := n.SubmitOrder(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
			if err != nil || len(excess.Rejects) != 1 || excess.Rejects[0].Code != "insufficient_funds" {
				t.Fatalf("excess sale = %s %+v, %v, want insufficient_funds", excess.Status, excess.Rejects, err)
			}
		})
	}
}

func TestLocalNodeSameAssetReservationLifecycle(t *testing.T) {
	for _, leg := range []struct {
		side                  domain.OrderSide
		price, held, incoming string
	}{
		{domain.OrderSideBuy, "-3", "0", "1"},
		{domain.OrderSideBuy, "3", "3", "1"},
		{domain.OrderSideSell, "3", "1", "3"},
	} {
		for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
			for _, finish := range []domain.OrderStatus{domain.OrderStatusCancelled, domain.OrderStatusFilled} {
				t.Run(string(leg.side)+"/"+leg.price+"/"+string(kind)+"/"+string(finish), func(t *testing.T) {
					t.Parallel()
					n, _ := newLocalNode(t)
					ctx, caller := systemCtx(), auth.SystemCaller()
					deposit, err := n.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "", domain.AdjustmentRequest{
						Type: domain.AdjustmentTypeDeposit, Asset: "USD",
						Balance: adjustmentAmount(domain.AdjustmentModeAbsolute, "100"),
					}, domain.MissingAccountCreate, caller, domain.MissingAssetCreate)
					if err != nil || deposit.Accepted == nil {
						t.Fatalf("deposit: %+v, %v", deposit, err)
					}
					input := domain.Order{Account: "desk", BaseAsset: "USD", QuoteAsset: "USD", Side: leg.side,
						AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: leg.price}
					other, err := n.SubmitOrder(ctx, node.NewMutationKey(), input, domain.MissingAccountReject, caller, nil)
					if err != nil || other.Status != domain.OrderStatusCommitted {
						t.Fatalf("other: %+v, %v", other, err)
					}
					input.AmountKind, input.AmountValue = kind, "2"
					if kind == domain.OrderAmountKindVolume {
						input.AmountValue = "6"
					}
					order, err := n.SubmitOrder(ctx, node.NewMutationKey(), input, domain.MissingAccountReject, caller, nil)
					if err != nil || order.Status != domain.OrderStatusCommitted || order.ReservedQuantity != "2" {
						t.Fatalf("reserve: %+v, %v", order, err)
					}
					if _, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{
						Order: order.ExternalID, OrderStatus: domain.OrderStatusPartiallyFilled,
						FillQuantity: "1", FillPrice: leg.price, LeavesQuantity: "1",
					}, caller); err != nil {
						t.Fatal(err)
					}
					partial, err := n.GetOrder(ctx, order.ExternalID)
					if err != nil || partial.Order.ReservedQuantity != "1" {
						t.Fatalf("partial: %+v, %v", partial.Order, err)
					}
					report := domain.ExecutionReportInput{Order: order.ExternalID, OrderStatus: finish, LeavesQuantity: "0"}
					if finish == domain.OrderStatusFilled {
						report.FillQuantity, report.FillPrice = "1", leg.price
					}
					if _, err := n.ApplyExecutionReport(ctx, node.NewMutationKey(), report, caller); err != nil {
						t.Fatal(err)
					}
					final, err := n.GetOrder(ctx, order.ExternalID)
					if err != nil || final.Order.ReservedQuantity != "0" {
						t.Fatalf("final: %+v, %v", final.Order, err)
					}
					balance, ok, err := n.GetBalance(ctx, "desk", "USD")
					if err != nil || !ok || balance.Held != leg.held || balance.Incoming != leg.incoming {
						t.Fatalf("remaining balance: %+v, %v", balance, err)
					}
					untouched, err := n.GetOrder(ctx, other.ExternalID)
					if err != nil || untouched.Order.ReservedQuantity != "1" {
						t.Fatalf("other: %+v, %v", untouched.Order, err)
					}
				})
			}
		}
	}
}

// A record's asset code follows a rename, and its request keeps the old code: a
// repeat may name the asset either way.
func TestAdjustmentRepeatAfterAssetRename(t *testing.T) {
	t.Parallel()
	target, _ := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	apply := func(asset string) error {
		_, err := target.ApplyAdjustment(ctx, node.NewMutationKey(), "desk", "div-1", domain.AdjustmentRequest{
			Type: domain.AdjustmentTypeDeposit, Asset: asset,
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "5"},
		}, domain.MissingAccountCreate, caller, domain.MissingAssetCreate)
		return err
	}
	if err := apply("USD"); err != nil {
		t.Fatal(err)
	}
	if _, err := target.UpdateAsset(ctx, node.NewMutationKey(), "USD", domain.Asset{Code: "USDX"}, caller); err != nil {
		t.Fatal(err)
	}
	for _, asset := range []string{"USD", "USDX"} {
		if err, want := apply(asset), `adjustment "div-1": already exists`; err == nil || err.Error() != want {
			t.Errorf("repeat as %s: error = %v, want %s", asset, err, want)
		}
	}
}
