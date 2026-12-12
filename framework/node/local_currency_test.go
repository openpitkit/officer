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
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/openpit/asyncengine"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

func TestLocalNode_FirstCurrencyAssignmentRetainsMatchingCashAndResetsPnlHalt(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	halt := domain.PnlHaltReasonMissingAccountCurrency
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, PnlHaltReason: halt,
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	const amount = "-0.01076400000000"
	for _, balance := range []domain.Balance{
		{Account: id, Asset: "EUR", Available: amount},
		{Account: id, Asset: "USD", Available: "0.00"},
	} {
		if err := st.UpsertBalance(ctx, balance); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "EUR", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	account, _, err := n.GetAccountState(ctx, id)
	if err != nil || account.EffectiveCurrency != "EUR" ||
		account.Pnl != "0" || account.PnlHaltReason != "" {
		t.Fatalf("account = %+v, err = %v", account, err)
	}
	balance, found, err := st.GetBalance(ctx, id, "EUR")
	if err != nil || !found || balance.Available != amount {
		t.Fatalf("balance = %+v, found = %v, err = %v", balance, found, err)
	}
	assertAccountPnlResets(t, eng, id)
}

func TestLocalNode_FirstCurrencyAssignmentReportsOtherCurrencyBalance(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, PnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency,
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	for _, balance := range []domain.Balance{
		{Account: id, Asset: "EUR", Available: "-0.01"},
		{Account: id, Asset: "USD", Available: "0.000000001"},
	} {
		if err := st.UpsertBalance(ctx, balance); err != nil {
			t.Fatal(err)
		}
	}
	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "EUR", testCaller, domain.MissingAssetCreate)
	var blocked domain.CurrencyChangeBlockedError
	if !errors.As(err, &blocked) || !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("currency error = %v", err)
	}
	if len(blocked.Reasons) != 1 || blocked.Reasons[0].Account != id ||
		blocked.Reasons[0].Kind != "available" || blocked.Reasons[0].Asset != "USD" ||
		blocked.Reasons[0].Value != "0.000000001" {
		t.Fatalf("reasons = %+v", blocked.Reasons)
	}
	account, _, err := n.GetAccountState(ctx, id)
	if err != nil || account.EffectiveCurrency != "" {
		t.Fatalf("account = %+v, err = %v", account, err)
	}
}

func TestLocalNode_FirstCurrencyAssignmentRetainsPositionGuards(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		kind    string
		balance domain.Balance
	}{
		{kind: "held", balance: domain.Balance{Held: "1"}},
		{kind: "incoming", balance: domain.Balance{Incoming: "1"}},
		{kind: "average_entry_price", balance: domain.Balance{AverageEntryPrice: "1"}},
		{kind: "realized_pnl", balance: domain.Balance{RealizedPnl: "-1"}},
		{kind: "balance_pnl_halt", balance: domain.Balance{
			RealizedPnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency,
		}},
	} {
		t.Run(test.kind, func(t *testing.T) {
			t.Parallel()
			n, st := newTestNode(t, newFakeEngine())
			ctx := t.Context()
			const id domain.AccountID = "acc-1"
			if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatal(err)
			}
			balance := test.balance
			balance.Account, balance.Asset, balance.Available = id, "EUR", "1"
			if err := st.UpsertBalance(ctx, balance); err != nil {
				t.Fatal(err)
			}
			_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "EUR", testCaller, domain.MissingAssetCreate)
			var blocked domain.CurrencyChangeBlockedError
			if !errors.As(err, &blocked) || len(blocked.Reasons) != 1 ||
				blocked.Reasons[0].Kind != test.kind {
				t.Fatalf("SetAccountCurrency = %v, reasons = %+v", err, blocked.Reasons)
			}
		})
	}
}

func TestLocalNode_SetAccountCurrencyAuditsAndGuardsOpenBalances(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "USD", "EUR")

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	account, _, err := n.GetAccountState(ctx, id)
	if err != nil {
		t.Fatalf("GetAccountState: %v", err)
	}
	if account.Currency != "USD" ||
		account.EffectiveCurrency != "USD" ||
		account.CurrencyOrigin != domain.CurrencyOriginAccount {
		t.Fatalf("account currency = %+v", account)
	}
	rows, err := st.ListAudit(ctx, 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if rows[0].Action != domain.AuditActionSetAccountCurrency ||
		!strings.Contains(rows[0].Detail.Text, "<unset> → USD") {
		t.Fatalf("currency audit = %+v", rows[0])
	}

	if err := st.UpsertBalance(ctx, domain.Balance{
		Account:   id,
		Asset:     "USD",
		Available: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}
	_, err = n.SetAccountCurrency(ctx, NewMutationKey(), id, "EUR", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrConflict) ||
		!strings.Contains(err.Error(), "carry state that prevents a currency change") {
		t.Fatalf("SetAccountCurrency guarded = %v, want ErrConflict", err)
	}
	after, err := st.ListAudit(ctx, 10)
	if err != nil {
		t.Fatalf("ListAudit after refusal: %v", err)
	}
	if len(after) != len(rows)+1 || after[0].Action != domain.AuditActionSetAccountCurrency ||
		after[0].Account != id || !strings.Contains(after[0].Detail.Text, "USD → EUR") ||
		!strings.Contains(after[0].Detail.Text, "refused:") {
		t.Fatalf("refused currency audit = %+v", after)
	}
}

func TestLocalNode_CreateAssetPublishesLiveResolver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := newFakeEngine()
	eng.enforceResolver = true
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "1", BalanceResult: "1"}
	n, st := newTestNode(t, eng)

	asset, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller)
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if got := eng.assetResolverIDs[asset.Code]; got != asset.EngineAssetID {
		t.Fatalf("live asset resolver id = %d, want %d", got, asset.EngineAssetID)
	}
	const account domain.AccountID = "asset-create-account"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(account), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := n.ApplyAdjustment(
		ctx, NewMutationKey(),
		account,
		"",
		domain.AdjustmentRequest{
			Type:  domain.AdjustmentTypeDeposit,
			Asset: "GOLD",
			Balance: &domain.AdjustmentAmount{
				Mode:  domain.AdjustmentModeAbsolute,
				Value: "1",
			},
		},
		domain.MissingAccountReject,
		testCaller, domain.MissingAssetCreate,
	); err != nil {
		t.Fatalf("ApplyAdjustment with created asset: %v", err)
	}
	if _, ok, err := st.GetAsset(ctx, "GOLD"); err != nil || !ok {
		t.Fatalf("GetAsset(GOLD) = ok %v, err %v", ok, err)
	}
}

func TestLocalNode_CreateAssetAuditSurvivesRequestCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng := newFakeEngine()
	n, _ := newTestNode(t, eng)
	eng.afterAssetResolverAdd = cancel
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }

	if err := ctx.Err(); err != nil {
		t.Fatalf("request cancelled before mutation: %v", err)
	}
	if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller); err != nil {
		t.Fatalf("CreateAsset after request cancellation: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("asset resolver publication did not cancel the request context")
	}
	if fatalErr != nil {
		t.Fatalf("create asset audit triggered fatal path: %v", fatalErr)
	}
	rows, err := n.ListAudit(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, row := range rows {
		if row.Action == domain.AuditActionCreateAsset && row.Asset == "GOLD" {
			return
		}
	}
	t.Fatalf("audit rows = %+v, want created GOLD asset", rows)
}

func TestLocalNode_CreateAssetAuditFailureFatals(t *testing.T) {
	t.Parallel()
	auditErr := errors.New("create asset audit failed")
	st := newRealmWrapStore(newMemoryStore("create-asset-audit.db"), func(
		realm store.RealmStore,
	) store.RealmStore {
		return &failActionAuditRealm{
			RealmStore: realm,
			action:     domain.AuditActionCreateAsset,
			err:        auditErr,
		}
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	n := newTestNodeWithStore(t, st, newFakeEngine(), failOnFatal(t))
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }
	if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller); !errors.Is(err, auditErr) {
		t.Fatalf("CreateAsset = %v, want audit failure", err)
	}
	if !errors.Is(fatalErr, auditErr) {
		t.Fatalf("fatal create asset audit error: got %v, want %v", fatalErr, auditErr)
	}
	if !strings.Contains(fatalErr.Error(), `operation="audit create asset"`) ||
		!strings.Contains(fatalErr.Error(), "asset=GOLD") {
		t.Fatalf("fatal error = %q, want operation and asset", fatalErr)
	}
}

func TestLocalNode_UpdateAssetRenameKeepsEngineStateWithOrdersAndMarketData(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const (
		baseAsset         = "RENBASE"
		quoteAsset        = "RENQUOTE"
		renamedQuoteAsset = "RENQUOTEX"
	)
	base := newMemoryStore("asset-update-rename.db")
	t.Cleanup(func() { _ = base.Close() })
	probe := &assetUpdateProbeRealm{}
	st := newRealmWrapStore(base, func(realm store.RealmStore) store.RealmStore {
		probe.RealmStore = realm
		return probe
	})
	original := newFakeEngine()
	original.enforceResolver = true
	n := newTestNodeWithStore(t, st, original, failOnFatal(t))
	for _, code := range []string{baseAsset, quoteAsset} {
		if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: code}, testCaller); err != nil {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
	}

	if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
		Code: "desk", Currency: quoteAsset,
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	const accountID domain.AccountID = "account-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: accountID, GroupCode: "desk",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := n.realm.UpsertBalance(ctx, domain.Balance{
		Account: accountID, Asset: quoteAsset, Available: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}
	if err := n.realm.PutSpotFundsPnlBoundsLimit(ctx, domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:  domain.SpotFundsPnlAxisRealized,
		Scope: domain.ScopeAccount, Account: accountID,
		Currency: quoteAsset, LowerBound: "-1",
	}); err != nil {
		t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
	}
	order, err := n.realm.CreateOrder(ctx, domain.Order{
		Account:     accountID,
		Source:      domain.SourceAPI,
		Principal:   "operator",
		BaseAsset:   baseAsset,
		QuoteAsset:  quoteAsset,
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Leaves:      "2",
		Price:       "400",
		Status:      domain.OrderStatusCommitted,
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	instance, err := n.realm.CreateMarketDataInstance(
		ctx,
		domain.MarketDataInstance{
			Provider: domain.MarketDataProviderBYO,
			Label:    "manual",
			Enabled:  true,
		},
	)
	if err != nil {
		t.Fatalf("CreateMarketDataInstance: %v", err)
	}
	if err := n.realm.UpsertMarketDataInstrument(
		ctx,
		domain.MarketDataInstrument{
			Instance:       instance.ExternalID,
			ExternalSymbol: "RENBASE/RENQUOTE",
			BaseAsset:      baseAsset,
			QuoteAsset:     quoteAsset,
			ManualPrice:    "400",
			Enabled:        true,
		},
	); err != nil {
		t.Fatalf("UpsertMarketDataInstrument: %v", err)
	}
	auditsBefore, err := n.realm.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit before rename: %v", err)
	}

	buildCalls := 0
	n.build = func(engine.Snapshot) (engine.Engine, error) {
		buildCalls++
		return nil, errors.New("unexpected asset rename rebuild")
	}
	sinkBefore := n.currentMarketDataSink()
	assetIDBefore := original.assetResolverIDs[quoteAsset]
	engineStateBefore := struct {
		accountCurrencies map[domain.AccountID]string
		groupCurrencies   map[string]string
		accountGroups     map[domain.AccountID]string
		submitCalls       []domain.Order
		adjustmentCalls   []adjustmentBatchCall
	}{
		accountCurrencies: maps.Clone(original.accountCurrencies),
		groupCurrencies:   maps.Clone(original.groupCurrencies),
		accountGroups:     maps.Clone(original.accountGroups),
		submitCalls: []domain.Order{{
			Account: accountID, BaseAsset: baseAsset, QuoteAsset: quoteAsset, Leaves: "2",
		}},
		adjustmentCalls: []adjustmentBatchCall{{
			account: accountID,
			reqs: []domain.AdjustmentRequest{{
				Asset: quoteAsset,
				Balance: &domain.AdjustmentAmount{
					Mode:  domain.AdjustmentModeAbsolute,
					Value: "1",
				},
			}},
		}},
	}
	original.submitCalls = append([]domain.Order(nil), engineStateBefore.submitCalls...)
	original.adjustmentBatchCalls = append(
		[]adjustmentBatchCall(nil), engineStateBefore.adjustmentCalls...,
	)

	updated, err := n.UpdateAsset(
		ctx, NewMutationKey(), quoteAsset, domain.Asset{Code: renamedQuoteAsset}, testCaller,
	)
	if err != nil || updated.Code != renamedQuoteAsset {
		t.Fatalf("UpdateAsset = %+v, %v", updated, err)
	}
	if probe.updateCalls != 1 {
		t.Fatalf("store UpdateAsset calls = %d, want 1", probe.updateCalls)
	}
	rows, err := n.realm.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(rows) != len(auditsBefore)+2 {
		t.Fatalf("asset rename audit = %+v", rows)
	}
	wants := map[string]string{
		quoteAsset:        "Asset RENQUOTE → RENQUOTEX updated (record under the old code)",
		renamedQuoteAsset: "Asset RENQUOTE → RENQUOTEX updated (record under the new code)",
	}
	for code, want := range wants {
		matches := 0
		for _, row := range rows {
			if row.Action == domain.AuditActionUpdateAsset && row.Asset == code &&
				row.Detail.Text == want {
				matches++
			}
		}
		if matches != 1 {
			t.Fatalf("asset rename audits for %q = %+v", code, rows)
		}
	}
	if buildCalls != 0 || n.currentEngine() != original || !original.running {
		t.Fatalf(
			"asset rename builds=%d current-original=%v original-running=%v",
			buildCalls, n.currentEngine() == original, original.running,
		)
	}
	if n.currentMarketDataSink() != sinkBefore {
		t.Fatal("asset rename replaced the market-data sink")
	}
	if original.assetResolverIDs[renamedQuoteAsset] != assetIDBefore {
		t.Fatalf(
			"renamed asset engine id = %d, want %d",
			original.assetResolverIDs[renamedQuoteAsset], assetIDBefore,
		)
	}
	if _, ok := original.assetResolverIDs[quoteAsset]; ok {
		t.Fatalf("old asset resolver alias survived: %+v", original.assetResolverIDs)
	}
	if !reflect.DeepEqual(original.accountCurrencies, engineStateBefore.accountCurrencies) ||
		!reflect.DeepEqual(original.groupCurrencies, engineStateBefore.groupCurrencies) ||
		!reflect.DeepEqual(original.accountGroups, engineStateBefore.accountGroups) ||
		!reflect.DeepEqual(original.submitCalls, engineStateBefore.submitCalls) ||
		!reflect.DeepEqual(original.adjustmentBatchCalls, engineStateBefore.adjustmentCalls) {
		t.Fatalf("asset rename changed engine-visible state: %+v", original)
	}
	limits, err := n.realm.ListSpotFundsPnlBoundsLimits(ctx, accountID)
	if err != nil || len(limits) != 1 || limits[0].Currency != renamedQuoteAsset {
		t.Fatalf("SpotFunds P&L bounds after rename = %+v, err=%v", limits, err)
	}
	account, ok, err := n.realm.GetAccount(ctx, accountID)
	if err != nil || !ok || account.EffectiveCurrency != renamedQuoteAsset {
		t.Fatalf("account after rename = %+v ok=%v err=%v", account, ok, err)
	}
	detail, err := n.realm.GetOrder(ctx, order.ExternalID)
	if err != nil || detail.Order.QuoteAsset != renamedQuoteAsset {
		t.Fatalf("order after rename = %+v err=%v", detail.Order, err)
	}
	instruments, err := n.realm.ListMarketDataInstruments(ctx, instance.ExternalID)
	if err != nil || len(instruments) != 1 || instruments[0].QuoteAsset != renamedQuoteAsset {
		t.Fatalf(
			"market-data instruments after rename = %+v err=%v",
			instruments,
			err,
		)
	}
}

func TestLocalNode_UpdateAssetRenameRollsBackFailedPublication(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.renameAssetResolverErr = errors.New("asset resolver rename failed")
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}

	n.build = func(engine.Snapshot) (engine.Engine, error) {
		return nil, errors.New("unexpected asset rename rebuild")
	}
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }

	if _, err := n.UpdateAsset(
		ctx, NewMutationKey(), "GOLD", domain.Asset{Code: "GOLDX"}, testCaller,
	); !errors.Is(err, eng.renameAssetResolverErr) {
		t.Fatalf("UpdateAsset = %v, want the publication failure", err)
	}
	if fatalErr != nil {
		t.Fatalf("recovered rollback escalated: %v", fatalErr)
	}
	if _, ok, err := st.GetAsset(ctx, "GOLD"); err != nil || !ok {
		t.Fatalf("asset not restored: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.GetAsset(ctx, "GOLDX"); err != nil || ok {
		t.Fatalf("renamed asset survived the rollback: ok=%v err=%v", ok, err)
	}
}

func TestLocalNode_UpdateAssetRenameFailedRollbackEscalates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	restoreErr := errors.New("asset restore failed")
	base := newMemoryStore("asset-rename-rollback.db")
	t.Cleanup(func() { _ = base.Close() })
	st := newRealmWrapStore(base, func(realm store.RealmStore) store.RealmStore {
		return &failAssetRestoreRealm{RealmStore: realm, err: restoreErr}
	})
	eng := newFakeEngine()
	eng.renameAssetResolverErr = errors.New("asset resolver rename failed")
	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}

	buildErr := errors.New("asset rename build failed")
	n.build = func(engine.Snapshot) (engine.Engine, error) { return nil, buildErr }
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }

	_, err := n.UpdateAsset(ctx, NewMutationKey(), "GOLD", domain.Asset{Code: "GOLDX"}, testCaller)
	if !errors.Is(err, eng.renameAssetResolverErr) ||
		!errors.Is(err, restoreErr) || !errors.Is(err, buildErr) {
		t.Fatalf("UpdateAsset = %v, want publication, restore, and build failures", err)
	}
	if fatalErr == nil || !errors.Is(fatalErr, restoreErr) {
		t.Fatalf("fatal error = %v, want the failed restore", fatalErr)
	}
}

func TestLocalNode_UpdateAssetRenameRejectsEngineRestarting(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	n.restarting.Store(true)
	t.Cleanup(func() { n.restarting.Store(false) })

	if _, err := n.UpdateAsset(
		ctx, NewMutationKey(), "GOLD", domain.Asset{Code: "GOLDX"}, testCaller,
	); !errors.Is(err, domain.ErrEngineRestarting) {
		t.Fatalf("UpdateAsset = %v, want ErrEngineRestarting", err)
	}
	if _, ok, err := st.GetAsset(ctx, "GOLD"); err != nil || !ok {
		t.Fatalf("asset changed during restart rejection: ok=%v err=%v", ok, err)
	}
}

func TestLocalNode_UpdateAssetSameCodeAuditsPlainDetail(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	if _, err := n.CreateAsset(ctx, NewMutationKey(), domain.Asset{Code: "GOLD"}, testCaller); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	auditsBefore, err := st.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit before update: %v", err)
	}

	updated, err := n.UpdateAsset(
		ctx, NewMutationKey(),
		"GOLD",
		domain.Asset{Code: "GOLD", Title: "Gold"},
		testCaller,
	)
	if err != nil || updated.Title != "Gold" {
		t.Fatalf("UpdateAsset = %+v, %v", updated, err)
	}
	rows, err := st.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(rows) != len(auditsBefore)+1 ||
		rows[0].Action != domain.AuditActionUpdateAsset ||
		rows[0].Asset != "GOLD" ||
		rows[0].Detail.Text != "Asset GOLD updated" {
		t.Fatalf("same-code asset update audit = %+v", rows)
	}
}

type assetUpdateProbeRealm struct {
	store.RealmStore
	updateCalls int
}

type failAssetRestoreRealm struct {
	store.RealmStore
	err error
}

func (r *failAssetRestoreRealm) UpdateAsset(
	ctx context.Context, oldCode string, asset domain.Asset,
) (domain.Asset, error) {
	if oldCode != asset.Code && oldCode == "GOLDX" {
		return domain.Asset{}, r.err
	}
	return r.RealmStore.UpdateAsset(ctx, oldCode, asset)
}

func (r *assetUpdateProbeRealm) UpdateAsset(
	ctx context.Context, oldCode string, asset domain.Asset,
) (domain.Asset, error) {
	r.updateCalls++
	return r.RealmStore.UpdateAsset(ctx, oldCode, asset)
}

func TestLocalNode_SetAccountCurrencyGuardsRealizedPnlRows(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "USD", "EUR")

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account:     id,
		Asset:       "USD",
		RealizedPnl: "3.25",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "EUR", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrConflict) ||
		!strings.Contains(err.Error(), "state that prevents a currency change") {
		t.Fatalf("SetAccountCurrency guarded = %v, want ErrConflict", err)
	}
}

func TestLocalNode_SetAccountCurrencyGuardsRetainedBalancePnlHalt(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "EUR", "USD")

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, Currency: "EUR",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account:               id,
		Asset:                 "USD",
		RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis,
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
	var blocked domain.CurrencyChangeBlockedError
	if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &blocked) ||
		blocked.Scope != domain.ScopeAccount || blocked.TargetID != id.String() {
		t.Fatalf("SetAccountCurrency = %#v, want typed account currency guard", err)
	}
	account, _, err := n.GetAccountState(ctx, id)
	if err != nil {
		t.Fatalf("GetAccountState: %v", err)
	}
	if account.Currency != "EUR" || account.EffectiveCurrency != "EUR" {
		t.Fatalf("account currency after guard = %+v, want EUR", account)
	}
}

// The account's own P&L is denominated in the currency being replaced, so an
// edit that changes the effective currency starts it from zero instead of being
// refused by it.
func TestLocalNode_SetAccountCurrencyResetsAccountPnl(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		account    domain.Account
		currency   string
		resetAudit string
	}{
		{
			name:       "first currency after a halt without one",
			account:    domain.Account{PnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency},
			currency:   "USD",
			resetAudit: "missing_account_currency",
		},
		{
			name:       "halt of another reason",
			account:    domain.Account{Currency: "EUR", PnlHaltReason: domain.PnlHaltReasonMissingFx},
			currency:   "USD",
			resetAudit: "missing_fx",
		},
		{
			name:       "profit",
			account:    domain.Account{Currency: "EUR", Pnl: "12.50"},
			currency:   "USD",
			resetAudit: "12.50",
		},
		{
			name:       "loss with the currency cleared",
			account:    domain.Account{Currency: "EUR", Pnl: "-50000"},
			resetAudit: "-50000",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := t.Context()
			createCurrencyAssets(t, st, "EUR", "USD")
			const id domain.AccountID = "acc-1"
			account := test.account
			account.Code = id
			if _, err := n.CreateAccount(ctx, NewMutationKey(), account, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			eng.accountPnlStateCalls = nil
			beforeAudit, err := n.ListAudit(ctx, 100)
			if err != nil {
				t.Fatalf("ListAudit(before): %v", err)
			}

			if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, test.currency, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("SetAccountCurrency: %v", err)
			}

			stored, ok, err := st.GetAccount(ctx, id)
			if err != nil || !ok || stored.Currency != test.currency ||
				stored.Pnl != "0" || stored.PnlHaltReason != "" {
				t.Fatalf("account = %+v, ok=%v err=%v, want %q and zero P&L", stored, ok, err, test.currency)
			}
			assertAccountPnlResets(t, eng, id)
			afterAudit, err := n.ListAudit(ctx, 100)
			if err != nil {
				t.Fatalf("ListAudit(after): %v", err)
			}
			if len(afterAudit) != len(beforeAudit)+2 || !reflect.DeepEqual(afterAudit[2:], beforeAudit) {
				t.Fatalf("edit must append two audit rows: before=%+v after=%+v", beforeAudit, afterAudit)
			}
			for i, action := range []domain.AuditAction{
				domain.AuditActionSetAccountCurrency, domain.AuditActionResetAccountPnl,
			} {
				if row := afterAudit[i]; row.Action != action || row.Account != id ||
					row.Actor != "operator" || row.Source != "api" {
					t.Fatalf("audit row %d = %+v, want %s", i, row, action)
				}
			}
			if text := afterAudit[1].Detail.Text; !strings.Contains(text, test.resetAudit) {
				t.Fatalf("reset audit = %q, want previous %q", text, test.resetAudit)
			}
		})
	}
}

// assertAccountPnlResets checks that the engine was asked for exactly one zero
// P&L per listed account and for no other P&L state.
func assertAccountPnlResets(t *testing.T, eng *fakeEngine, accounts ...domain.AccountID) {
	t.Helper()
	want := make([]accountPnlStateCall, 0, len(accounts))
	for _, account := range accounts {
		want = append(want, accountPnlStateCall{id: account, pnl: "0"})
	}
	if !slices.Equal(eng.accountPnlStateCalls, want) {
		t.Fatalf("engine P&L calls = %+v, want %+v", eng.accountPnlStateCalls, want)
	}
}

// A group or default edit resets the members whose effective currency it
// changes, and no one else.
func TestLocalNode_InheritedCurrencyEditsResetAccountPnl(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		// inheriting is the group of the members the edit reaches.
		inheriting string
		set        func(context.Context, *localNode, string) error
	}{
		{
			name: "group currency", inheriting: "desk",
			set: func(ctx context.Context, n *localNode, currency string) error {
				_, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", currency, testCaller, domain.MissingAssetCreate)
				return err
			},
		},
		{
			name: "default group currency",
			set: func(ctx context.Context, n *localNode, currency string) error {
				return n.SetDefaultGroupCurrency(ctx, NewMutationKey(), currency, testCaller, domain.MissingAssetCreate)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := t.Context()
			createPublishedCurrencyAssets(t, n, "EUR", "GBP", "JPY")
			for _, group := range []domain.AccountGroup{
				{Code: "desk"}, {Code: "other", Currency: "JPY"},
			} {
				if _, err := n.CreateGroup(ctx, NewMutationKey(), group, testCaller, domain.MissingAssetCreate); err != nil {
					t.Fatalf("CreateGroup(%s): %v", group.Code, err)
				}
			}
			if err := test.set(ctx, n, "EUR"); err != nil {
				t.Fatalf("set EUR: %v", err)
			}
			for _, account := range []domain.Account{
				{Code: "archived", GroupCode: test.inheriting, Pnl: "3"},
				{Code: "clean", GroupCode: test.inheriting},
				{Code: "halted", GroupCode: test.inheriting, PnlHaltReason: domain.PnlHaltReasonMissingFx},
				{Code: "loss", GroupCode: test.inheriting, Pnl: "-7"},
				{Code: "own", GroupCode: test.inheriting, Currency: "JPY", Pnl: "5"},
				{Code: "outside", GroupCode: "other", Pnl: "6"},
			} {
				if _, err := n.CreateAccount(ctx, NewMutationKey(), account, testCaller, domain.MissingAssetCreate); err != nil {
					t.Fatalf("CreateAccount(%s): %v", account.Code, err)
				}
			}
			// Creating an account seeds no P&L in the engine, so the test gives it the
			// stored ones.
			for account, state := range map[domain.AccountID]domain.Account{
				"halted": {PnlHaltReason: domain.PnlHaltReasonMissingFx},
				"loss":   {Pnl: "-7"}, "own": {Pnl: "5"}, "outside": {Pnl: "6"},
			} {
				source, err := eng.AccountID(account)
				if err != nil {
					t.Fatal(err)
				}
				assignment, err := eng.SpotFundsAccountPnlAssignment(state.Pnl, state.PnlHaltReason)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := eng.administrativeDriver().Configure().SetSpotFundsAccountPnl(
					assignment.PolicyName, source, assignment.State,
				); err != nil {
					t.Fatalf("seed engine P&L of %s: %v", account, err)
				}
			}
			if err := st.SetAccountArchived(ctx, "archived", true, nil); err != nil {
				t.Fatalf("SetAccountArchived: %v", err)
			}
			clean, _, err := st.GetAccount(ctx, "clean")
			if err != nil {
				t.Fatal(err)
			}
			assertFakeAccountPnl(t, eng, "loss", "EUR", "-7")
			eng.accountPnlStateCalls = nil
			beforeAudit, err := n.ListAudit(ctx, 100)
			if err != nil {
				t.Fatal(err)
			}

			if err := test.set(ctx, n, "GBP"); err != nil {
				t.Fatalf("set GBP: %v", err)
			}

			for account, want := range map[domain.AccountID][2]string{
				"archived": {"GBP", "0"}, "clean": {"GBP", clean.Pnl}, "halted": {"GBP", "0"},
				"loss": {"GBP", "0"}, "own": {"JPY", "5"}, "outside": {"JPY", "6"},
			} {
				stored, ok, err := st.GetAccount(ctx, account)
				if err != nil || !ok || stored.EffectiveCurrency != want[0] ||
					stored.Pnl != want[1] || stored.PnlHaltReason != "" {
					t.Fatalf("%s = %+v, ok=%v err=%v, want %v", account, stored, ok, err, want)
				}
			}
			// The engine holds no archived account, so only its stored P&L resets.
			assertAccountPnlResets(t, eng, "halted", "loss")
			for account, want := range map[domain.AccountID][2]string{
				"halted": {"GBP", "0"}, "loss": {"GBP", "0"}, "own": {"JPY", "5"}, "outside": {"JPY", "6"},
			} {
				assertFakeAccountPnl(t, eng, account, want[0], want[1])
			}
			afterAudit, err := n.ListAudit(ctx, 100)
			if err != nil {
				t.Fatal(err)
			}
			added := afterAudit[:len(afterAudit)-len(beforeAudit)]
			if len(added) != 4 || added[0].Action != domain.AuditActionSetGroupCurrency {
				t.Fatalf("added audit = %+v, want the edit and three resets", added)
			}
			for i, account := range []domain.AccountID{"loss", "halted", "archived"} {
				if row := added[i+1]; row.Action != domain.AuditActionResetAccountPnl || row.Account != account {
					t.Fatalf("audit row %d = %+v, want the reset of %s", i+1, row, account)
				}
			}
		})
	}
}

func TestLocalNode_CurrencyChangeBlocksActiveOrder(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "EUR", "USD")
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, Currency: "EUR",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := st.CreateOrder(ctx, domain.Order{
		Account: id, Status: domain.OrderStatusCommitted,
	}); err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	beforeAudit, err := n.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit(before): %v", err)
	}

	_, err = n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
	var blocked domain.CurrencyChangeBlockedError
	if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &blocked) ||
		blocked.Scope != domain.ScopeAccount || blocked.TargetID != id.String() {
		t.Fatalf("SetAccountCurrency = %#v, want active-order refusal", err)
	}
	account, ok, getErr := st.GetAccount(ctx, id)
	if getErr != nil || !ok || account.Currency != "EUR" {
		t.Fatalf("account after refusal = %+v, ok=%v err=%v", account, ok, getErr)
	}
	afterAudit, auditErr := n.ListAudit(ctx, 100)
	if auditErr != nil {
		t.Fatalf("ListAudit(after): %v", auditErr)
	}
	if len(afterAudit) != len(beforeAudit)+1 || !reflect.DeepEqual(afterAudit[1:], beforeAudit) {
		t.Fatalf("refusal must append one audit row: before=%+v after=%+v", beforeAudit, afterAudit)
	}
	row := afterAudit[0]
	if row.Action != domain.AuditActionSetAccountCurrency || row.Account != id ||
		row.Actor != "operator" || row.Source != "api" ||
		!strings.HasPrefix(row.Detail.Text, "Account acc-1 currency change EUR → USD refused: ") {
		t.Fatalf("currency refusal audit = %+v", row)
	}
}

func TestLocalNode_GroupCurrencyIgnoresOwnCurrencyActiveOrder(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createPublishedCurrencyAssets(t, n, "EUR", "JPY", "USD")

	if _, err := n.CreateGroup(
		ctx, NewMutationKey(), domain.AccountGroup{Code: "desk"}, testCaller, domain.MissingAssetCreate,
	); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency initial USD: %v", err)
	}
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "own-currency", GroupCode: "desk", Currency: "JPY",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount own-currency: %v", err)
	}
	if _, err := st.CreateOrder(ctx, domain.Order{
		Account: "own-currency", Status: domain.OrderStatusCommitted,
	}); err != nil {
		t.Fatalf("CreateOrder own-currency: %v", err)
	}

	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", "EUR", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency with own-currency active order: %v", err)
	}

	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "inheriting", GroupCode: "desk",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount inheriting: %v", err)
	}
	if _, err := st.CreateOrder(ctx, domain.Order{
		Account: "inheriting", Status: domain.OrderStatusCommitted,
	}); err != nil {
		t.Fatalf("CreateOrder inheriting: %v", err)
	}

	_, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", "USD", testCaller, domain.MissingAssetCreate)
	var blocked domain.CurrencyChangeBlockedError
	if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &blocked) ||
		blocked.Scope != domain.ScopeAccountGroup ||
		blocked.TargetID != "desk" ||
		!strings.Contains(err.Error(), "1 account(s)") {
		t.Fatalf("SetGroupCurrency = %#v, want inheriting active-order refusal", err)
	}
	group, ok, getErr := st.GetGroup(ctx, "desk")
	if getErr != nil || !ok || group.Currency != "EUR" {
		t.Fatalf("group after refusal = %+v, ok=%v err=%v", group, ok, getErr)
	}
}

func TestLocalNode_CurrencyChangeBlocksSpotFundsPnlBounds(t *testing.T) {
	t.Parallel()

	t.Run("account scope", func(t *testing.T) {
		t.Parallel()
		n, st := newTestNode(t, newFakeEngine())
		ctx := context.Background()
		createCurrencyAssets(t, st, "EUR", "USD")
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
			Code: "acc-1", Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		if err := st.PutSpotFundsPnlBoundsLimit(
			ctx,
			domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis:  domain.SpotFundsPnlAxisRealized,
				Scope: domain.ScopeAccount, Account: "acc-1", Currency: "EUR", LowerBound: "-10",
			},
		); err != nil {
			t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
		}
		assertAuditRefusal := assertCurrencyRefusalAudit(t, n, ctx, domain.AuditRow{
			Action: domain.AuditActionSetAccountCurrency, Account: "acc-1",
		}, "Account acc-1 currency change EUR → USD refused: ")
		_, err := n.SetAccountCurrency(ctx, NewMutationKey(), "acc-1", "USD", testCaller, domain.MissingAssetCreate)
		var blocked domain.CurrencyChangeBlockedError
		if !errors.As(err, &blocked) || blocked.Scope != domain.ScopeAccount ||
			blocked.TargetID != "acc-1" {
			t.Fatalf("SetAccountCurrency = %#v, want account limit refusal", err)
		}
		if !errors.Is(err, domain.ErrCurrencyValuedLimit) {
			t.Fatalf("currency limit refusal lost its cause: %v", err)
		}
		account, ok, getErr := st.GetAccount(ctx, "acc-1")
		if getErr != nil || !ok || account.Currency != "EUR" {
			t.Fatalf("account after refusal = %+v, ok=%v err=%v", account, ok, getErr)
		}
		assertAuditRefusal()
	})

	t.Run("group scope on group change", func(t *testing.T) {
		t.Parallel()
		n, st := newTestNode(t, newFakeEngine())
		ctx := context.Background()
		createCurrencyAssets(t, st, "EUR", "USD")
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
			Code: "desk", Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
			Code: "acc-1", GroupCode: "desk",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		if err := st.PutSpotFundsPnlBoundsLimit(
			ctx,
			domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis:  domain.SpotFundsPnlAxisRealized,
				Scope: domain.ScopeAccountGroup, AccountGroup: "desk",
				Currency:   "EUR",
				UpperBound: "10",
			},
		); err != nil {
			t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
		}
		assertAuditRefusal := assertCurrencyRefusalAudit(t, n, ctx, domain.AuditRow{
			Action: domain.AuditActionSetGroupCurrency, Group: "desk",
		}, "Group desk currency change EUR → USD refused: ")
		_, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", "USD", testCaller, domain.MissingAssetCreate)
		var blocked domain.CurrencyChangeBlockedError
		if !errors.As(err, &blocked) || blocked.Scope != domain.ScopeAccountGroup ||
			blocked.TargetID != "desk" {
			t.Fatalf("SetGroupCurrency = %#v, want group limit refusal", err)
		}
		if !errors.Is(err, domain.ErrCurrencyValuedLimit) {
			t.Fatalf("currency limit refusal lost its cause: %v", err)
		}
		group, ok, getErr := st.GetGroup(ctx, "desk")
		if getErr != nil || !ok || group.Currency != "EUR" {
			t.Fatalf("group after refusal = %+v, ok=%v err=%v", group, ok, getErr)
		}
		assertAuditRefusal()
	})

	for _, tc := range []struct {
		name  string
		limit domain.LimitSpotFundsPnlBounds
	}{
		{
			name: "group scope on default change",
			limit: domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis:  domain.SpotFundsPnlAxisRealized,
				Scope: domain.ScopeAccountGroup, AccountGroup: "desk",
				Currency:   "USD",
				LowerBound: "-10",
			},
		},
		{
			name: "global scope on default change",
			limit: domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
				Axis:  domain.SpotFundsPnlAxisRealized,
				Scope: domain.ScopeGlobal, Currency: "USD", UpperBound: "10",
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			n, st := newTestNode(t, newFakeEngine())
			ctx := context.Background()
			createCurrencyAssets(t, st, "USD")
			if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
				Code: "desk",
			}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateGroup: %v", err)
			}
			if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
				Code: "acc-1", GroupCode: "desk",
			}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			if err := st.PutSpotFundsPnlBoundsLimit(ctx, tc.limit); err != nil {
				t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
			}
			assertAuditRefusal := assertCurrencyRefusalAudit(t, n, ctx, domain.AuditRow{
				Action: domain.AuditActionSetGroupCurrency,
			}, "Default group currency change <unset> → USD refused: ")
			err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate)
			var blocked domain.CurrencyChangeBlockedError
			if !errors.As(err, &blocked) ||
				blocked.Scope != domain.ScopeAccountGroup ||
				blocked.TargetID != "-" {
				t.Fatalf("SetDefaultGroupCurrency = %#v, want default refusal", err)
			}
			if !errors.Is(err, domain.ErrCurrencyValuedLimit) {
				t.Fatalf("currency limit refusal lost its cause: %v", err)
			}
			if _, ok, getErr := st.GetGroup(ctx, ""); getErr != nil || ok {
				t.Fatalf("default group after refusal: ok=%v err=%v", ok, getErr)
			}
			assertAuditRefusal()
		})
	}
}

func TestLocalNode_CurrencyChangeBalanceDominatesCurrencyValuedLimit(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "EUR", "USD")
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "acc-1", Currency: "EUR",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}
	if err := st.PutSpotFundsPnlBoundsLimit(ctx, domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:  domain.SpotFundsPnlAxisRealized,
		Scope: domain.ScopeGlobal, Currency: "EUR", LowerBound: "-10",
	}); err != nil {
		t.Fatalf("PutSpotFundsPnlBoundsLimit: %v", err)
	}

	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), "acc-1", "USD", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("SetAccountCurrency = %v, want ErrConflict", err)
	}
	if errors.Is(err, domain.ErrCurrencyValuedLimit) {
		t.Fatalf("balance blocker reported as currency-valued limit: %v", err)
	}
	if !strings.Contains(err.Error(), "carry state that prevents a currency change") {
		t.Fatalf("SetAccountCurrency = %v, want ordinary currency refusal", err)
	}
}

func TestLocalNode_SetAccountCurrencyDoesNotRestateHaltWhenEffectiveUnchanged(
	t *testing.T,
) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	createCurrencyAssets(t, st, "EUR")
	if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
		Code: "desk", Currency: "EUR",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, GroupCode: "desk", Currency: "EUR",
		PnlHaltReason: domain.PnlHaltReasonMissingFx,
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	if len(eng.accountPnlStateCalls) != 0 {
		t.Fatalf(
			"engine pnl state calls = %v, want none without effective change",
			eng.accountPnlStateCalls,
		)
	}
	account, ok, err := st.GetAccount(ctx, id)
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Currency != "" || account.EffectiveCurrency != "EUR" {
		t.Fatalf("account currency = %+v, want inherited effective EUR", account)
	}
}

// A blocker lookup failure rejects before currency state can mutate.
func TestLocalNode_SetAccountCurrencyBlockerReadFailureLeavesStateUntouched(t *testing.T) {
	t.Parallel()
	readErr := errors.New("list currency blockers failed")
	st := newRealmWrapStore(newMemoryStore("currency.db"), func(r store.RealmStore) store.RealmStore {
		return &failCurrencyChangeBlockersRealm{RealmStore: r, err: readErr}
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	eng := newFakeEngine()
	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	createCurrencyAssets(t, n.realm, "EUR", "USD")
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: id, Currency: "EUR",
		PnlHaltReason: domain.PnlHaltReasonMissingFx,
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, readErr) {
		t.Fatalf("SetAccountCurrency error = %v, want open-balance read failure", err)
	}
	account, ok, getErr := n.realm.GetAccount(ctx, id)
	if getErr != nil || !ok || account.Currency != "EUR" {
		t.Fatalf("currency after preflight failure = store %+v ok=%v err=%v",
			account, ok, getErr)
	}
	assertFakeEffectiveCurrency(t, eng, id, "EUR")
}

func TestLocalNode_SetAccountCurrencyGuardsAverageEntryPriceOne(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "EUR", "USD")
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{Code: id, Currency: "EUR"}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: id, Asset: "USD", AverageEntryPrice: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("SetAccountCurrency = %v, want average-entry-price guard", err)
	}
}

// An account with nothing accumulated has nothing to reset: the edit issues no
// engine assignment, records no reset and keeps an unset P&L unset.
func TestLocalNode_SetAccountCurrencyLeavesEmptyPnlAlone(t *testing.T) {
	t.Parallel()
	for name, pnl := range map[string]string{"unset": "", "zero": "0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			createCurrencyAssets(t, st, "USD")

			const id domain.AccountID = "acc-1"
			if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{Code: id}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			if err := st.SetAccountPnl(ctx, id, pnl, ""); err != nil {
				t.Fatalf("SetAccountPnl: %v", err)
			}
			if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("SetAccountCurrency: %v", err)
			}
			if len(eng.accountPnlStateCalls) != 0 {
				t.Fatalf("engine pnl calls = %v, want none", eng.accountPnlStateCalls)
			}
			account, _, err := n.GetAccountState(ctx, id)
			if err != nil {
				t.Fatalf("GetAccountState: %v", err)
			}
			if account.EffectiveCurrency != "USD" || account.Pnl != pnl || account.PnlHaltReason != "" {
				t.Fatalf("account = %+v, want USD and P&L %q", account, pnl)
			}
			rows, err := n.ListAudit(ctx, 100)
			if err != nil {
				t.Fatalf("ListAudit: %v", err)
			}
			for _, row := range rows {
				if row.Action == domain.AuditActionResetAccountPnl {
					t.Fatalf("audit records a reset of an empty P&L: %+v", row)
				}
			}
		})
	}
}

// A refused edit resets nothing, and its reasons name only what blocks it: the
// account's own P&L is not one of them.
func TestLocalNode_RefusedAccountCurrencyKeepsPnl(t *testing.T) {
	t.Parallel()
	for _, account := range []domain.Account{
		{Pnl: "-12"}, {PnlHaltReason: domain.PnlHaltReasonMissingFx},
	} {
		t.Run(account.Pnl+string(account.PnlHaltReason), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := t.Context()
			createCurrencyAssets(t, st, "USD", "EUR")
			const id domain.AccountID = "acc-1"
			account.Code, account.Currency = id, "USD"
			if _, err := n.CreateAccount(ctx, NewMutationKey(), account, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			if err := st.UpsertBalance(ctx, domain.Balance{
				Account: id, Asset: "USD", Available: "4",
				RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
			}); err != nil {
				t.Fatalf("UpsertBalance: %v", err)
			}
			before, _, err := st.GetAccount(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			eng.accountPnlStateCalls = nil
			assertAuditRefusal := assertCurrencyRefusalAudit(t, n, ctx, domain.AuditRow{
				Action: domain.AuditActionSetAccountCurrency, Account: id,
			}, "Account acc-1 currency change USD → EUR refused: ")

			_, err = n.SetAccountCurrency(ctx, NewMutationKey(), id, "EUR", testCaller, domain.MissingAssetCreate)
			var blocked domain.CurrencyChangeBlockedError
			if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &blocked) {
				t.Fatalf("SetAccountCurrency = %v, want a currency refusal", err)
			}
			kinds := make([]string, 0, len(blocked.Reasons))
			for _, reason := range blocked.Reasons {
				kinds = append(kinds, reason.Kind)
			}
			slices.Sort(kinds)
			if want := []string{"available", "balance_pnl_halt"}; !slices.Equal(kinds, want) {
				t.Fatalf("refusal reasons = %v, want %v", kinds, want)
			}
			after, _, err := st.GetAccount(ctx, id)
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Fatalf("refused edit changed the account: before=%+v after=%+v err=%v", before, after, err)
			}
			assertAccountPnlResets(t, eng)
			assertAuditRefusal()
		})
	}
}

// An agent may not reset P&L, so it may not do it by an edit of the currency.
func TestLocalNode_AgentCurrencyEditCannotResetPnl(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := t.Context()
	createCurrencyAssets(t, st, "USD")
	for _, account := range []domain.Account{
		{Code: "clean", Currency: "USD"},
		{Code: "halted", Currency: "USD", PnlHaltReason: domain.PnlHaltReasonMissingFx},
		{Code: "loss", Currency: "USD", Pnl: "-12"},
	} {
		if _, err := n.CreateAccount(ctx, NewMutationKey(), account, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount(%s): %v", account.Code, err)
		}
	}
	eng.accountPnlStateCalls = nil
	for _, id := range []domain.AccountID{"halted", "loss"} {
		before, _, err := st.GetAccount(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "CHF", agentCaller, domain.MissingAssetCreate); !errors.Is(err, domain.ErrLoosening) {
			t.Fatalf("agent SetAccountCurrency(%s) = %v, want ErrLoosening", id, err)
		}
		after, _, err := st.GetAccount(ctx, id)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("refused agent edit changed %s: before=%+v after=%+v err=%v", id, before, after, err)
		}
	}
	if _, found, err := st.GetAsset(ctx, "CHF"); err != nil || found {
		t.Fatalf("refused agent edit registered the asset: found=%v err=%v", found, err)
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), "clean", "CHF", agentCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("agent SetAccountCurrency(clean): %v", err)
	}
	assertAccountPnlResets(t, eng)
}

func TestLocalNode_MembershipCurrencyGuardsAccountPnl(t *testing.T) {
	t.Parallel()

	t.Run("group assignment", func(t *testing.T) {
		t.Parallel()
		n, st := newTestNode(t, newFakeEngine())
		ctx := context.Background()
		createCurrencyAssets(t, st, "USD", "EUR")
		if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("SetDefaultGroupCurrency: %v", err)
		}
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
			Code: "desk-eur", Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{Code: "account", Pnl: "1"}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}

		assertAuditRefusal := assertCurrencyRefusalAudit(t, n, ctx, domain.AuditRow{
			Action:  domain.AuditActionSetGroup,
			Account: "account",
			Group:   "desk-eur",
		}, "Account account group change refused (currency USD → EUR): ")
		_, err := n.SetAccountGroup(
			ctx, NewMutationKey(),
			"account",
			"desk-eur",
			domain.MissingAccountCreate,
			testCaller,
		)
		assertAccountPnlCurrencyGuard(t, err, "account")
		var blocked domain.CurrencyChangeBlockedError
		if !errors.As(err, &blocked) || blocked.Scope != domain.ScopeAccount ||
			blocked.TargetID != "account" {
			t.Fatalf("SetAccountGroup error = %#v, want typed account currency guard", err)
		}
		assertAuditRefusal()
	})

	t.Run("group delete", func(t *testing.T) {
		t.Parallel()
		eng := newFakeEngine()
		n, probe := newRebuildProbeNode(t, eng)
		st := n.realm
		ctx := context.Background()
		createCurrencyAssets(t, st, "USD", "EUR")
		if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("SetDefaultGroupCurrency: %v", err)
		}
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
			Code: "desk-eur", Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
			Code: "account", GroupCode: "desk-eur", Pnl: "1",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}

		next := newFakeEngine()
		prepareGroupDeleteRebuild(n, probe, next)
		assertAuditRefusal := assertCurrencyRefusalAudit(t, n, ctx, domain.AuditRow{
			Action: domain.AuditActionDeleteGroup,
			Group:  "desk-eur",
		}, "Group desk-eur deletion with currency EUR refused: ")
		assertAccountPnlCurrencyGuard(
			t, n.DeleteGroup(ctx, NewMutationKey(), "desk-eur", false, testCaller), "account",
		)
		assertAuditRefusal()
		account, ok, err := st.GetAccount(ctx, "account")
		if err != nil || !ok || account.GroupCode != "desk-eur" {
			t.Fatalf("member after refused group deletion: %+v ok=%v err=%v", account, ok, err)
		}
	})
}

func assertCurrencyRefusalAudit(
	t *testing.T, n *localNode, ctx context.Context, expected domain.AuditRow,
	detailPrefix string,
) func() {
	t.Helper()
	before, err := n.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit(before): %v", err)
	}
	return func() {
		t.Helper()
		after, err := n.ListAudit(ctx, 100)
		if err != nil {
			t.Fatalf("ListAudit(after): %v", err)
		}
		if len(after) != len(before)+1 || !reflect.DeepEqual(after[1:], before) {
			t.Fatalf("refusal must append one audit row: before=%+v after=%+v", before, after)
		}
		row := after[0]
		if row.Action != expected.Action || row.Account != expected.Account ||
			row.Group != expected.Group || row.Actor != "operator" || row.Source != "api" ||
			!strings.HasPrefix(row.Detail.Text, detailPrefix) {
			t.Fatalf("refusal audit = %+v, want decision for %+v %q", row, expected, detailPrefix)
		}
	}
}

func assertAccountPnlCurrencyGuard(t *testing.T, err error, _ string) {
	t.Helper()
	if !errors.Is(err, domain.ErrConflict) ||
		!strings.Contains(err.Error(), "state that prevents a currency change") {
		t.Fatalf("currency change error = %v, want ErrConflict", err)
	}
}

func TestLocalNode_SetAccountCurrencyGuardLeavesNoAssetBeforeLane(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	createCurrencyAssets(t, st, "USD")

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account:   id,
		Asset:     "USD",
		Available: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "CHF", testCaller, domain.MissingAssetCreate)
	var blocked domain.CurrencyChangeBlockedError
	if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &blocked) ||
		blocked.Scope != domain.ScopeAccount || blocked.TargetID != id.String() {
		t.Fatalf("SetAccountCurrency guarded = %#v, want blocked account currency", err)
	}
	if _, ok, getErr := st.GetAsset(ctx, "CHF"); getErr != nil || ok {
		t.Fatalf("GetAsset(CHF) = ok %v err %v, want absent", ok, getErr)
	}
	eng.resolverMu.RLock()
	_, resolverOK := eng.assetResolverIDs["CHF"]
	eng.resolverMu.RUnlock()
	if resolverOK {
		t.Fatal("CHF resolver alias exists after blocked currency change")
	}
	rows, err := n.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, row := range rows {
		if row.Action == domain.AuditActionCreateAsset && row.Asset == "CHF" {
			t.Fatalf("audit rows = %+v, must not contain CHF asset creation", rows)
		}
	}
}

type accountCurrencyAssetLookupFailureRealm struct {
	store.RealmStore
	asset string
	err   error
}

type invalidCurrencyAssetEngineIDRealm struct {
	store.RealmStore
	asset string
}

type mismatchedCurrencyAssetEngineIDRealm struct {
	store.RealmStore
	asset string
}

func (r *invalidCurrencyAssetEngineIDRealm) GetAsset(
	ctx context.Context,
	code string,
) (domain.Asset, bool, error) {
	asset, ok, err := r.RealmStore.GetAsset(ctx, code)
	if code == r.asset && ok && err == nil {
		asset.EngineAssetID = 0
	}
	return asset, ok, err
}

func (r *mismatchedCurrencyAssetEngineIDRealm) GetAsset(
	ctx context.Context,
	code string,
) (domain.Asset, bool, error) {
	asset, ok, err := r.RealmStore.GetAsset(ctx, code)
	if code == r.asset && ok && err == nil {
		asset.EngineAssetID = domain.EngineAssetID(424242)
	}
	return asset, ok, err
}

type failCurrencyStoreRealm struct {
	store.RealmStore
	err error
}

func (r *failCurrencyStoreRealm) SetAccountCurrency(
	context.Context, domain.AccountID, store.CurrencyChange,
) error {
	return r.err
}

func (r *failCurrencyStoreRealm) SetGroupCurrency(
	context.Context, string, store.CurrencyChange,
) error {
	return r.err
}

type failAccountBlockRealm struct {
	store.RealmStore
	err error
}

func (r *failAccountBlockRealm) SetAccountBlock(context.Context, domain.AccountBlock) error {
	return r.err
}

func (r *accountCurrencyAssetLookupFailureRealm) GetAsset(
	ctx context.Context,
	code string,
) (domain.Asset, bool, error) {
	if code == r.asset {
		return domain.Asset{}, false, r.err
	}
	return r.RealmStore.GetAsset(ctx, code)
}

func TestLocalNode_SetAccountCurrencyUnchangedSkipsAssetRegistration(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "USD")

	const id domain.AccountID = "unchanged-currency-account"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency initial: %v", err)
	}
	rowsBefore, err := n.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit before no-op: %v", err)
	}
	lookupErr := errors.New("unchanged currency asset lookup must not run")
	n.realm = &accountCurrencyAssetLookupFailureRealm{
		RealmStore: n.realm,
		asset:      "USD",
		err:        lookupErr,
	}

	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency unchanged: %v", err)
	}
	rowsAfter, err := n.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit after no-op: %v", err)
	}
	if len(rowsAfter) != len(rowsBefore) {
		t.Fatalf("audit rows after no-op = %d, want %d", len(rowsAfter), len(rowsBefore))
	}
}

func TestLocalNode_SetAccountCurrencyRejectsUnknownAccountBeforeAssetCreation(t *testing.T) {
	t.Parallel()
	n, _ := newTestNode(t, newFakeEngine())
	ctx := context.Background()

	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), "missing", "CHF", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("SetAccountCurrency = %v, want ErrNotFound", err)
	}
	assets, err := n.ListAssets(ctx)
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	for _, asset := range assets {
		if asset.Code == "CHF" {
			t.Fatalf("assets = %+v, must not create CHF for missing account", assets)
		}
	}
}

func TestLocalNode_SetAccountCurrencyCreatesAndPublishesMissingAsset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := newFakeEngine()
	eng.enforceResolver = true
	eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{BalanceDelta: "1", BalanceResult: "1"}
	n, _ := newTestNode(t, eng)
	const id domain.AccountID = "currency-asset-account"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "CHF", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	account, _, err := n.GetAccountState(ctx, id)
	if err != nil {
		t.Fatalf("GetAccountState: %v", err)
	}
	if account.Currency != "CHF" || account.EffectiveCurrency != "CHF" {
		t.Fatalf("account currency = %+v, want CHF", account)
	}
	assets, err := n.ListAssets(ctx)
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	for _, asset := range assets {
		if asset.Code == "CHF" {
			if _, err := n.ApplyAdjustment(
				ctx, NewMutationKey(),
				id,
				"",
				domain.AdjustmentRequest{
					Type:  domain.AdjustmentTypeDeposit,
					Asset: "CHF",
					Balance: &domain.AdjustmentAmount{
						Mode:  domain.AdjustmentModeAbsolute,
						Value: "1",
					},
				},
				domain.MissingAccountReject,
				testCaller, domain.MissingAssetCreate,
			); err != nil {
				t.Fatalf("ApplyAdjustment with published CHF asset: %v", err)
			}
			return
		}
	}
	t.Fatalf("assets = %+v, want CHF", assets)
}

func TestLocalNode_SetAccountCurrencyValidatesStoredAssetBeforeEngine(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "USD")

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	n.realm = &invalidCurrencyAssetEngineIDRealm{
		RealmStore: n.realm,
		asset:      "USD",
	}
	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SetAccountCurrency = %v, want internal error", err)
	}
	account, ok, getErr := st.GetAccount(ctx, id)
	if getErr != nil || !ok || account.Currency != "" {
		t.Fatalf("stored account = %+v ok=%v err=%v, want unchanged", account, ok, getErr)
	}
}

func TestLocalNode_SetAccountCurrencyRejectsMissingLiveAssetAlias(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.enforceResolver = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	eng.resolverMu.Lock()
	delete(eng.assetResolverIDs, "USD")
	eng.resolverMu.Unlock()
	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
	if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "live dictionary") {
		t.Fatalf("missing live asset alias = %v, want internal error", err)
	}
	stored, ok, err := st.GetAccount(ctx, id)
	if err != nil || !ok || stored.Currency != "" {
		t.Fatalf("account = %+v, ok=%v err=%v, want unchanged", stored, ok, err)
	}
}

func TestLocalNode_SetAccountCurrencyRejectsStoredLiveAssetMismatch(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.enforceResolver = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	const id domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(id), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	n.realm = &mismatchedCurrencyAssetEngineIDRealm{
		RealmStore: n.realm,
		asset:      "USD",
	}
	_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SetAccountCurrency = %v, want internal error", err)
	}
	if strings.Contains(err.Error(), "424242") {
		t.Fatalf("SetAccountCurrency error discloses stored engine handle: %v", err)
	}
	account, ok, getErr := st.GetAccount(ctx, id)
	if getErr != nil || !ok || account.Currency != "" {
		t.Fatalf("stored account = %+v ok=%v err=%v, want unchanged", account, ok, getErr)
	}
}

// The store is the last step of an edit: when it fails after the engine took the
// new currency and the reset, the node stops and the store keeps both.
func TestLocalNode_CurrencyEditPostEngineStoreFailureFatals(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		set  func(context.Context, *localNode) error
	}{
		{name: "account", set: func(ctx context.Context, n *localNode) error {
			_, err := n.SetAccountCurrency(ctx, NewMutationKey(), "acc-1", "USD", testCaller, domain.MissingAssetCreate)
			return err
		}},
		{name: "group", set: func(ctx context.Context, n *localNode) error {
			_, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", "USD", testCaller, domain.MissingAssetCreate)
			return err
		}},
		{name: "default group", set: func(ctx context.Context, n *localNode) error {
			return n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			createCurrencyAssets(t, st, "EUR", "USD")
			if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "EUR", testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("SetDefaultGroupCurrency: %v", err)
			}
			if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{Code: "desk"}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateGroup: %v", err)
			}
			if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
				Code: "acc-1", GroupCode: "desk", Pnl: "-12",
			}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			eng.accountPnlStateCalls = nil
			cause := errors.New("store currency failed")
			n.realm = &failCurrencyStoreRealm{RealmStore: n.realm, err: cause}
			var fatalErr error
			n.fatal = func(err error) { fatalErr = err }

			err := test.set(ctx, n)
			if !errors.Is(err, cause) || !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
				t.Fatalf("edit error = %v, want cause and retry-unsafe marker", err)
			}
			if !errors.Is(fatalErr, cause) {
				t.Fatalf("fatal error = %v, want store cause", fatalErr)
			}
			assertAccountPnlResets(t, eng, "acc-1")
			account, ok, getErr := st.GetAccount(ctx, "acc-1")
			if getErr != nil || !ok || account.EffectiveCurrency != "EUR" || account.Pnl != "-12" {
				t.Fatalf("stored account = %+v ok=%v err=%v, want EUR and -12", account, ok, getErr)
			}
		})
	}
}

// An engine failure inside the edit, even one after the engine took the reset,
// leaves the engine unknown, so it is rebuilt from the store, which has neither
// the new currency nor the reset.
func TestLocalNode_CurrencyEditEngineFailureRebuilds(t *testing.T) {
	t.Parallel()
	afterReset := errors.New("reset result is unreadable")
	for _, test := range []struct {
		name  string
		fail  func(*testing.T, *fakeEngine)
		cause error
	}{
		{name: "stopped engine", fail: stopFakeAdministrativeDriver},
		{name: "after the reset", cause: afterReset, fail: func(_ *testing.T, eng *fakeEngine) {
			eng.accountPnlErr = afterReset
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, probe := newRebuildProbeNode(t, eng)
			ctx := t.Context()
			createCurrencyAssets(t, n.realm, "EUR", "USD")
			const id domain.AccountID = "acc-1"
			if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
				Code: id, Currency: "EUR", Pnl: "-12",
			}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			test.fail(t, eng)
			next := newFakeEngine()
			var rebuilt engine.Snapshot
			n.build = func(snapshot engine.Snapshot) (engine.Engine, error) {
				probe.builds++
				return fakeBuild(next, &rebuilt)(snapshot)
			}

			_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
			if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) || (test.cause != nil && !errors.Is(err, test.cause)) {
				t.Fatalf("SetAccountCurrency = %v, want the cause and the retry-unsafe marker", err)
			}
			if probe.builds != 2 {
				t.Fatalf("engine builds = %d, want the initial one and a rebuild", probe.builds)
			}
			if n.currentEngine() != engine.Engine(next) {
				t.Fatal("the node still serves the engine that failed half way")
			}
			for _, account := range rebuilt.Accounts {
				if account.Code == id && account.Currency == "EUR" && account.Pnl == "-12" {
					return
				}
			}
			t.Fatalf("rebuilt accounts = %+v, want %s with EUR and -12", rebuilt.Accounts, id)
		})
	}
}

// A block the engine reports for a reset is stored before the edit commits. When
// it cannot be stored, neither the currency nor the P&L changes.
func TestLocalNode_CurrencyEditStoresBlockBeforeReset(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]error{
		"stored": nil, "store failure": errors.New("store block failed"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			createCurrencyAssets(t, st, "EUR", "USD")
			const id domain.AccountID = "acc-1"
			if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
				Code: id, Currency: "EUR", Pnl: "-12",
			}, testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			eng.accountPnlBlocks = map[domain.AccountID][]domain.AccountBlock{
				id: {{Account: id, Reason: "risk"}},
			}
			var fatalErr error
			n.fatal = func(err error) { fatalErr = err }
			want := domain.Account{Currency: "USD", Pnl: "0", Blocked: true}
			if cause != nil {
				n.realm = &failAccountBlockRealm{RealmStore: n.realm, err: cause}
				want = domain.Account{Currency: "EUR", Pnl: "-12"}
			}

			_, err := n.SetAccountCurrency(ctx, NewMutationKey(), id, "USD", testCaller, domain.MissingAssetCreate)
			if !errors.Is(err, cause) || !errors.Is(fatalErr, cause) {
				t.Fatalf("edit error = %v, fatal = %v, want %v", err, fatalErr, cause)
			}
			if cause != nil && !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
				t.Fatalf("edit error = %v, want the retry-unsafe marker", err)
			}
			account, ok, getErr := st.GetAccount(ctx, id)
			if getErr != nil || !ok || account.Currency != want.Currency ||
				account.Pnl != want.Pnl || account.Blocked != want.Blocked {
				t.Fatalf("stored account = %+v ok=%v err=%v, want %+v", account, ok, getErr, want)
			}
		})
	}
}

func TestLocalNode_GroupCurrencyGuardsOnlyEffectiveCurrencyChanges(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createPublishedCurrencyAssets(t, n, "USD", "EUR", "JPY")

	if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{Code: "desk-a"}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateGroup desk-a: %v", err)
	}
	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency initial USD: %v", err)
	}
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code:      "inheriting",
		GroupCode: "desk-a",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount inheriting: %v", err)
	}
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code:      "own-currency",
		GroupCode: "desk-a",
		Currency:  "JPY",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount own-currency: %v", err)
	}
	upsertNonzero := func(account domain.AccountID) {
		t.Helper()
		if err := st.UpsertBalance(ctx, domain.Balance{
			Account:   account,
			Asset:     "USD",
			Available: "2",
		}); err != nil {
			t.Fatalf("UpsertBalance %s: %v", account, err)
		}
	}
	upsertNonzero("inheriting")
	upsertNonzero("own-currency")

	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency same USD with nonempty members: %v", err)
	}

	if err := st.DeleteBalance(ctx, "own-currency", "USD"); err != nil {
		t.Fatalf("DeleteBalance own-currency: %v", err)
	}
	_, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "EUR", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrConflict) ||
		!strings.Contains(err.Error(), "1 account(s)") {
		t.Fatalf("SetGroupCurrency with inheriting member = %v, want blocker", err)
	}

	upsertNonzero("own-currency")
	if err := st.DeleteBalance(ctx, "inheriting", "USD"); err != nil {
		t.Fatalf("DeleteBalance inheriting: %v", err)
	}
	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "EUR", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency with own-currency member: %v", err)
	}

	if err := st.DeleteBalance(ctx, "own-currency", "USD"); err != nil {
		t.Fatalf("DeleteBalance own-currency: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "inheriting", Asset: "USD", RealizedPnl: "0",
	}); err != nil {
		t.Fatalf("UpsertBalance zero: %v", err)
	}
	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "EUR", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency with zero-only row: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "inheriting", Asset: "USD",
		RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
	}); err != nil {
		t.Fatalf("UpsertBalance halt: %v", err)
	}
	_, err = n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "JPY", testCaller, domain.MissingAssetCreate)
	var blocked domain.CurrencyChangeBlockedError
	if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &blocked) ||
		blocked.Scope != domain.ScopeAccountGroup || blocked.TargetID != "desk-a" {
		t.Fatalf("SetGroupCurrency = %#v, want typed group currency guard", err)
	}
	if err := st.DeleteBalance(ctx, "inheriting", "USD"); err != nil {
		t.Fatalf("DeleteBalance halt: %v", err)
	}
	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "JPY", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency after deleting halt row: %v", err)
	}
}

func TestLocalNode_GroupCurrencyClearAllowsUnchangedEffectiveCurrency(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createCurrencyAssets(t, st, "USD")

	if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency: %v", err)
	}
	if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
		Code: "desk", Currency: "USD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	const accountID domain.AccountID = "acc-1"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: accountID, GroupCode: "desk",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: accountID, Asset: "USD", Available: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk", "", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("clear group currency with unchanged effective currency: %v", err)
	}
	group, ok, err := st.GetGroup(ctx, "desk")
	if err != nil || !ok || group.Currency != "" {
		t.Fatalf("group after clear = %+v, ok=%v err=%v", group, ok, err)
	}
	account, ok, err := st.GetAccount(ctx, accountID)
	if err != nil || !ok || account.EffectiveCurrency != "USD" ||
		account.CurrencyOrigin != domain.CurrencyOriginDefault {
		t.Fatalf("account after clear = %+v, ok=%v err=%v, want effective USD/default", account, ok, err)
	}
}

func TestLocalNode_DeleteGroupDetachesMembersWithCurrencyGuard(t *testing.T) {
	t.Parallel()

	t.Run("with open balances", func(t *testing.T) {
		t.Parallel()
		eng := newFakeEngine()
		n, probe := newRebuildProbeNode(t, eng)
		st := n.realm
		ctx := context.Background()
		createCurrencyAssets(t, st, "USD", "EUR")

		if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("SetDefaultGroupCurrency: %v", err)
		}
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
			Code:     "desk-a",
			Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateGroup desk-a: %v", err)
		}
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
			Code:      "blocked",
			GroupCode: "desk-a",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount blocked: %v", err)
		}
		if err := st.UpsertBalance(ctx, domain.Balance{
			Account:   "blocked",
			Asset:     "USD",
			Available: "1",
		}); err != nil {
			t.Fatalf("UpsertBalance blocked: %v", err)
		}

		next := newFakeEngine()
		prepareGroupDeleteRebuild(n, probe, next)
		if err := n.DeleteGroup(ctx, NewMutationKey(), "desk-a", false, testCaller); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("DeleteGroup with open balance = %v, want ErrConflict", err)
		}
		if _, ok, err := st.GetGroup(ctx, "desk-a"); err != nil || !ok {
			t.Fatalf("group after refused delete: ok=%v err=%v, want present", ok, err)
		}
		if account, ok, err := st.GetAccount(ctx, "blocked"); err != nil || !ok || account.GroupCode != "desk-a" {
			t.Fatalf("member after refused delete: %+v ok=%v err=%v", account, ok, err)
		}
	})

	t.Run("allowed without open balances", func(t *testing.T) {
		t.Parallel()
		eng := newFakeEngine()
		n, probe := newRebuildProbeNode(t, eng)
		st := n.realm
		ctx := context.Background()
		createCurrencyAssets(t, st, "USD", "EUR")

		if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("SetDefaultGroupCurrency: %v", err)
		}
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
			Code:     "desk-a",
			Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateGroup desk-a: %v", err)
		}
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
			Code:      "clear",
			GroupCode: "desk-a",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount clear: %v", err)
		}
		assertFakeEffectiveCurrency(t, eng, "clear", "EUR")

		next := newFakeEngine()
		prepareGroupDeleteRebuild(n, probe, next)
		if err := n.DeleteGroup(ctx, NewMutationKey(), "desk-a", false, testCaller); err != nil {
			t.Fatalf("DeleteGroup without balances: %v", err)
		}
		account, ok, err := st.GetAccount(ctx, "clear")
		if err != nil || !ok || account.GroupCode != "" || account.EffectiveCurrency != "USD" {
			t.Fatalf("member after detach: %+v ok=%v err=%v", account, ok, err)
		}
	})

	t.Run("allowed with own account currency", func(t *testing.T) {
		t.Parallel()
		eng := newFakeEngine()
		n, probe := newRebuildProbeNode(t, eng)
		st := n.realm
		ctx := context.Background()
		createPublishedCurrencyAssets(t, n, "USD", "EUR", "JPY")

		if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("SetDefaultGroupCurrency: %v", err)
		}
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
			Code:     "desk-a",
			Currency: "EUR",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateGroup desk-a: %v", err)
		}
		if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
			Code:      "own-currency",
			GroupCode: "desk-a",
			Currency:  "JPY",
		}, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount own-currency: %v", err)
		}
		if err := st.UpsertBalance(ctx, domain.Balance{
			Account:   "own-currency",
			Asset:     "USD",
			Available: "1",
		}); err != nil {
			t.Fatalf("UpsertBalance own-currency: %v", err)
		}

		next := newFakeEngine()
		prepareGroupDeleteRebuild(n, probe, next)
		if err := n.DeleteGroup(ctx, NewMutationKey(), "desk-a", false, testCaller); err != nil {
			t.Fatalf("DeleteGroup with own currency: %v", err)
		}
		account, ok, err := st.GetAccount(ctx, "own-currency")
		if err != nil || !ok || account.GroupCode != "" || account.EffectiveCurrency != "JPY" {
			t.Fatalf("member after detach: %+v ok=%v err=%v", account, ok, err)
		}
	})
}

func TestLocalNode_DefaultGroupCurrencyGuardsOnlyDefaultResolvedAccounts(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()
	createPublishedCurrencyAssets(t, n, "USD", "EUR", "JPY", "GBP")

	if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "USD", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency initial: %v", err)
	}
	if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
		Code:     "desk-a",
		Currency: "JPY",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateGroup desk-a: %v", err)
	}
	for _, account := range []domain.Account{
		{Code: "through-default"},
		{Code: "own-currency", Currency: "GBP"},
		{Code: "group-currency", GroupCode: "desk-a"},
	} {
		if _, err := n.CreateAccount(ctx, NewMutationKey(), account, testCaller, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
		if err := st.UpsertBalance(ctx, domain.Balance{
			Account:   account.Code,
			Asset:     "USD",
			Available: "1",
		}); err != nil {
			t.Fatalf("UpsertBalance %s: %v", account.Code, err)
		}
	}

	err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "EUR", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrConflict) ||
		!strings.Contains(err.Error(), "1 account(s)") {
		t.Fatalf("SetDefaultGroupCurrency guarded = %v, want only through-default", err)
	}
	if err := st.DeleteBalance(ctx, "through-default", "USD"); err != nil {
		t.Fatalf("DeleteBalance through-default: %v", err)
	}
	if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "EUR", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency with non-default blockers only: %v", err)
	}

	if err := st.UpsertBalance(ctx, domain.Balance{
		Account:   "through-default",
		Asset:     "USD",
		Available: "1",
	}); err != nil {
		t.Fatalf("UpsertBalance through-default second: %v", err)
	}
	err = n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "", testCaller, domain.MissingAssetCreate)
	if !errors.Is(err, domain.ErrConflict) ||
		!strings.Contains(err.Error(), "1 account(s)") {
		t.Fatalf("Clear default group currency guarded = %v, want through-default", err)
	}
}

func TestLocalNode_CurrencyAutoCreatesAssets(t *testing.T) {
	t.Parallel()
	n, st := newTestNode(t, newFakeEngine())
	ctx := context.Background()

	if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{
		Code:     "desk-a",
		Currency: "CHF",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateGroup with currency: %v", err)
	}
	if _, ok, err := st.GetAsset(ctx, "CHF"); err != nil || !ok {
		t.Fatalf("GetAsset(CHF) = ok %v err %v, want auto-created", ok, err)
	}

	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code:     "acc-1",
		Currency: "CAD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount with currency: %v", err)
	}
	if _, ok, err := st.GetAsset(ctx, "CAD"); err != nil || !ok {
		t.Fatalf("GetAsset(CAD) = ok %v err %v, want auto-created", ok, err)
	}

	if _, err := n.SetAccountCurrency(ctx, NewMutationKey(), "acc-1", "SEK", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetAccountCurrency auto-create: %v", err)
	}
	if _, ok, err := st.GetAsset(ctx, "SEK"); err != nil || !ok {
		t.Fatalf("GetAsset(SEK) = ok %v err %v, want auto-created", ok, err)
	}

	if _, err := n.SetGroupCurrency(ctx, NewMutationKey(), "desk-a", "NOK", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetGroupCurrency auto-create: %v", err)
	}
	if _, ok, err := st.GetAsset(ctx, "NOK"); err != nil || !ok {
		t.Fatalf("GetAsset(NOK) = ok %v err %v, want auto-created", ok, err)
	}

	if err := n.SetDefaultGroupCurrency(ctx, NewMutationKey(), "DKK", testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("SetDefaultGroupCurrency auto-create: %v", err)
	}
	if _, ok, err := st.GetAsset(ctx, "DKK"); err != nil || !ok {
		t.Fatalf("GetAsset(DKK) = ok %v err %v, want auto-created", ok, err)
	}
}

func createCurrencyAssets(t *testing.T, st interface {
	CreateAsset(context.Context, domain.Asset) (domain.Asset, error)
}, codes ...string) {
	t.Helper()
	for _, code := range codes {
		if _, err := st.CreateAsset(context.Background(), domain.Asset{Code: code}); err != nil &&
			!errors.Is(err, domain.ErrAlreadyExists) {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
	}
}

func createPublishedCurrencyAssets(
	t *testing.T, n *localNode, codes ...string,
) {
	t.Helper()
	for _, code := range codes {
		if _, err := n.CreateAsset(
			context.Background(), NewMutationKey(), domain.Asset{Code: code}, testCaller,
		); err != nil && !errors.Is(err, domain.ErrAlreadyExists) {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
	}
}

type failCurrencyChangeBlockersRealm struct {
	store.RealmStore
	err error
}

func (r *failCurrencyChangeBlockersRealm) ListAccountsBlockingCurrencyChange(
	context.Context, []domain.AccountID,
) ([]store.CurrencyChangeBlocker, error) {
	return nil, r.err
}
