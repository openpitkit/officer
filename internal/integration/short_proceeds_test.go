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
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/storetest"
)

func refusedProceeds(t *testing.T, r store.RealmStore, quantity string) domain.Balance {
	t.Helper()
	ctx := systemCtx()
	for _, code := range []string{"AAPL", "USD"} {
		if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []domain.AccountID{"desk", "other"} {
		if _, err := r.CreateAccount(ctx, domain.Account{Code: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.UpsertBalance(ctx, domain.Balance{Account: "desk", Asset: "AAPL", Available: quantity, Held: "0", Incoming: "0",
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "100"}}}); err != nil {
		t.Fatal(err)
	}
	b, ok, err := r.GetBalance(ctx, "desk", "AAPL")
	if err != nil || !ok || b.Available != quantity || len(b.ShortProceeds) != 1 {
		t.Fatalf("stored boundary %+v %v", b, err)
	}
	return b
}

// A dynamic dispatcher starts its cleanup goroutine before balance seeding.
// Count only these goroutines, outside parallel tests.
func dispatcherCount() int {
	for size := 65536; ; size *= 2 {
		buf := make([]byte, size)
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Count(string(buf[:n]), "created by go.openpit.dev/openpit/asyncengine.newDynamicStrategy")
		}
	}
}

// A database of an earlier build of the version under development fails the
// start-up read before a node or an engine is published.
func TestProceedsStartupMissingTable(t *testing.T) {
	requireStartupRefusal(t, "no such table: balance_short_proceeds", "DROP TABLE balance_short_proceeds")
}

func TestShortLimitStartupMissingColumn(t *testing.T) {
	requireStartupRefusal(t, "no such column: lp.max_short", `DROP TABLE limit_position;
		CREATE TABLE limit_position (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			scope TEXT NOT NULL CHECK (scope = 'account_asset'),
			account_id INTEGER NOT NULL REFERENCES account(id) ON DELETE CASCADE,
			asset_id INTEGER NOT NULL REFERENCES asset(id) ON DELETE CASCADE,
			max_position TEXT NOT NULL,
			mode TEXT NOT NULL DEFAULT 'reject'
		)`)
}

func requireStartupRefusal(t *testing.T, want, reshape string) {
	t.Helper()
	ctx := systemCtx()
	path := filepath.Join(t.TempDir(), "node.db")
	if err := openLocalNodeStore(t, path).Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Version 4 must stay recorded so reopening skips its migration.
	if _, err := db.ExecContext(ctx, reshape); err != nil {
		t.Fatal(err)
	}
	var version, balances int
	const state = "SELECT MAX(version), (SELECT COUNT(*) FROM balance) FROM schema_migration"
	if err := db.QueryRowContext(ctx, state).Scan(&version, &balances); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if version != 4 || balances != 0 {
		t.Fatalf("version=%d balances=%d, want 4 and 0", version, balances)
	}

	st := openLocalNodeStore(t, path)
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	n, eng, err := node.NewLocalNode(ctx, domain.DefaultRealm, st, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t))
	if n != nil || eng != nil || err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("published node=%v engine=%v err=%v, want %s", n != nil, eng != nil, err, want)
	}
}

func TestProceedsStartupRefusal(t *testing.T) {
	for _, qty := range []string{"0", "1"} {
		t.Run(qty, func(t *testing.T) {
			ctx := systemCtx()
			st := openLocalNodeStore(t, filepath.Join(t.TempDir(), "node.db"))
			defer func() {
				if err := st.Close(); err != nil {
					t.Error(err)
				}
			}()
			r, err := st.ForRealm(ctx, domain.DefaultRealm)
			if err != nil {
				t.Fatal(err)
			}
			refusedProceeds(t, r, qty)
			before := dispatcherCount()
			n, eng, err := node.NewLocalNode(ctx, domain.DefaultRealm, st, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t))
			if err == nil || !strings.Contains(err.Error(), "without a short") || n != nil || eng != nil {
				t.Fatalf("published node=%v engine=%v err=%v", n != nil, eng != nil, err)
			}
			if got := dispatcherCount(); got > before {
				t.Fatalf("dispatcher leaked: %d before, %d after", before, got)
			}
		})
	}
}

func TestProceedsRebuildRefusal(t *testing.T) {
	ctx, caller := systemCtx(), auth.SystemCaller()
	st := openLocalNodeStore(t, filepath.Join(t.TempDir(), "node.db"))
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.AccountID{"desk", "other"} {
		if _, err := r.CreateAccount(ctx, domain.Account{Code: id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, code := range []string{"AAPL", "USD"} {
		if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	var fatal error
	beforeStart := dispatcherCount()
	var old fwengine.Engine
	build := engine.NewOpenPitEngineBuildFunc()
	n, _ := startLocalNode(t, st, func(s fwengine.Snapshot) (fwengine.Engine, error) {
		e, err := build(s)
		if old == nil {
			old = e
		}
		return e, err
	}, func(err error) { fatal = err })
	if dispatcherCount() <= beforeStart {
		t.Fatal("live dispatcher missing")
	}
	if err := r.UpsertBalance(ctx, domain.Balance{Account: "desk", Asset: "AAPL", Available: "0", ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "100"}}}); err != nil {
		t.Fatal(err)
	}
	before, ok, err := r.GetBalance(ctx, "desk", "AAPL")
	if err != nil || !ok {
		t.Fatal(err)
	}
	originalSink := old.MarketDataSink()
	_, _, err = n.SetAccountArchived(ctx, node.NewMutationKey(), "other", node.AccountStatusChange{Archived: true}, caller)
	if err == nil || !strings.Contains(err.Error(), "without a short") || fatal != nil || !old.Running() {
		t.Fatalf("prepare err=%v fatal=%v", err, fatal)
	}
	if n.CurrentMarketDataSink() != originalSink {
		t.Fatal("prepare refusal replaced the engine")
	}
	if a, ok, err := r.GetAccount(ctx, "other"); err != nil || !ok || a.Archived {
		t.Fatalf("premature commit %+v %v", a, err)
	}
	if _, err := n.CheckOrder(ctx, domain.OrderProbe{Account: "other", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}); err != nil {
		t.Fatalf("old engine no longer serving: %v", err)
	}
	scope := backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups}, Accounts: backup.EntitySelector{Accounts: []string{"other"}}}
	archive := backup.NewArchive(time.Now().UTC(), "test", backup.RealmLabel{Code: string(domain.DefaultRealm)}, scope, backup.Data{}, backup.CredentialFormPlaintext)
	_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), archive, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeReplaceAll}, caller)
	if err == nil || fatal == nil || !strings.Contains(fatal.Error(), "without a short") || !old.Running() {
		t.Fatalf("committed rebuild err=%v fatal=%v", err, fatal)
	}
	if n.CurrentMarketDataSink() != originalSink {
		t.Fatal("committed rebuild refusal replaced the engine")
	}
	if _, ok, err := r.GetAccount(ctx, "other"); err != nil || ok {
		t.Fatalf("deletion committed ok=%v err=%v", ok, err)
	}
	if b, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || !ok || !reflect.DeepEqual(b, before) {
		t.Fatalf("unselected balance %+v %v", b, err)
	}
}

func TestProceedsRestart(t *testing.T) {
	for _, currency := range []string{"", "USD"} {
		t.Run("currency="+currency, func(t *testing.T) {
			ctx, caller := systemCtx(), auth.SystemCaller()
			path := filepath.Join(t.TempDir(), "node.db")
			build := engine.NewOpenPitEngineBuildFunc()
			var live fwengine.Engine
			capture := func(s fwengine.Snapshot) (fwengine.Engine, error) {
				e, err := build(s)
				if err == nil {
					live = e
				}
				return e, err
			}
			n, r := newLocalNodeAt(t, path, capture)
			for _, id := range []domain.AccountID{"desk", "other"} {
				if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: id, Currency: currency}, caller, domain.MissingAssetCreate); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller); err != nil {
				t.Fatal(err)
			}
			order := domain.Order{Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideSell, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: "100"}
			fill := func() {
				t.Helper()
				out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), order, domain.MissingAccountReject, caller, nil)
				if err != nil || out.Status != domain.OrderStatusFilled {
					t.Fatalf("fill %s: %v %v", order.Side, out.Status, err)
				}
			}
			fill()
			order.Account, order.AmountValue = "other", "3"
			fill()
			order.Account, order.AmountValue = "desk", "2"

			check := func(stage string, account domain.AccountID, quantity, amount string, archived bool) {
				t.Helper()
				cost := ""
				if currency == "USD" {
					cost = amount
				}
				b, ok, err := r.GetBalance(ctx, account, "AAPL")
				if err != nil || !ok || b.Available != quantity || !reflect.DeepEqual(b.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: amount, CostBasis: cost}}) {
					t.Fatalf("%s stored %s: %+v %v", stage, account, b, err)
				}
				id, err := live.AccountID(account)
				if archived {
					if !errors.Is(err, domain.ErrInvalid) {
						t.Fatalf("%s archived account resolved: %v", stage, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				req := []domain.AdjustmentRequest{{Asset: "AAPL", ShortProceeds: &domain.ShortProceedsAdjustment{
					Currency: "USD", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
				}}}
				ops, err := live.AccountAdjustmentModels(req)
				if err != nil {
					t.Fatal(err)
				}
				batch, err := live.AsyncEngine().ApplyAccountAdjustment(ctx, id, ops).Await(ctx)
				if err != nil {
					t.Fatal(err)
				}
				results, rejected, err := live.AppliedAccountAdjustmentBatch(account, req, batch)
				want := []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "0", Absolute: amount, CostBasis: cost}}
				if err != nil || rejected != nil || len(results) != 1 || results[0].Accepted == nil {
					t.Fatalf("%s live %s: results=%v rejected=%v err=%v", stage, account, results, rejected, err)
				}
				if got := results[0].Accepted.ShortProceeds; !reflect.DeepEqual(got, want) {
					t.Fatalf("%s live %s: got %v, want %v", stage, account, got, want)
				}
			}
			bucket := func(stage string, archived bool) {
				t.Helper()
				if n.CurrentMarketDataSink() != live.MarketDataSink() {
					t.Fatalf("%s: built engine was not published", stage)
				}
				check(stage, "desk", "-2", "200", archived)
				check(stage, "other", "-3", "300", false)
			}
			rebuilt := func(stage string, previous fwengine.Engine, archived bool) {
				t.Helper()
				if live == previous {
					t.Fatalf("%s: no new engine built", stage)
				}
				bucket(stage, archived)
			}
			bucket("sale", false)
			if _, err := n.CreateGroup(ctx, node.NewMutationKey(), domain.AccountGroup{Code: "group"}, caller, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			if _, err := n.SetAccountGroup(ctx, node.NewMutationKey(), "desk", "group", domain.MissingAccountReject, caller); err != nil {
				t.Fatal(err)
			}
			bucket("move", false)
			previous := live
			if err := n.DeleteGroup(ctx, node.NewMutationKey(), "group", true, caller); err != nil {
				t.Fatal(err)
			}
			rebuilt("delete group", previous, false)
			before := n.CurrentMarketDataSink()
			if _, err := n.SetAccountCurrency(ctx, node.NewMutationKey(), "desk", "AAPL", caller, domain.MissingAssetReject); err == nil {
				t.Fatal("assigned short asset as account currency")
			}
			if n.CurrentMarketDataSink() != before {
				t.Fatal("currency refusal replaced the engine")
			}
			bucket("currency refusal", false)
			for _, force := range []bool{false, true} {
				if err := n.DeleteAsset(ctx, node.NewMutationKey(), "USD", force, caller); err == nil {
					t.Fatalf("deleted proceeds currency force=%v", force)
				}
				if n.CurrentMarketDataSink() != before {
					t.Fatalf("delete refusal force=%v replaced the engine", force)
				}
				bucket(fmt.Sprintf("delete force=%v", force), false)
			}
			for _, archived := range []bool{true, false} {
				previous = live
				if _, _, err := n.SetAccountArchived(ctx, node.NewMutationKey(), "desk", node.AccountStatusChange{Archived: archived}, caller); err != nil {
					t.Fatal(err)
				}
				rebuilt(fmt.Sprintf("archived=%v", archived), previous, archived)
			}
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}
			previous = live
			n, r = newLocalNodeAt(t, path, capture)
			rebuilt("restart", previous, false)
			order.Side, order.Price = domain.OrderSideBuy, "80"
			fill()
			requireSpotBalance(t, n, "USD", "40", "0", "0")
			check("cover", "other", "-3", "300", false)
			b, ok, err := r.GetBalance(ctx, "desk", "AAPL")
			if currency == "" {
				if err != nil || ok {
					t.Fatalf("flat cover without account currency: present=%v err=%v", ok, err)
				}
				return
			}
			want := domain.Balance{Account: "desk", Asset: "AAPL", Available: "0", Held: "0", Incoming: "0",
				AccountCurrency: "USD", RealizedPnl: "40", UpdatedAt: b.UpdatedAt}
			if err != nil || !ok || b.UpdatedAt.IsZero() || !reflect.DeepEqual(b, want) {
				t.Fatalf("cover left %+v ok=%v err=%v", b, ok, err)
			}
		})
	}
}

func TestProceedsPostEngineFailure(t *testing.T) {
	t.Parallel()
	// Match the exact settlement write without SQLite rounding it to REAL.
	for _, tc := range []struct{ name, diagnostic, trigger string }{
		{"immediate", "proceeds failure", ""},
		{"existing key", "existing proceeds failure", `CREATE TRIGGER refuse_proceeds BEFORE INSERT ON balance_short_proceeds
 BEGIN SELECT RAISE(ABORT,'existing proceeds failure'); END`},
		{"late status", "late proceeds failure", `CREATE TRIGGER refuse_proceeds AFTER UPDATE OF status_id ON order_record
 WHEN NEW.external_id=CAST('target' AS BLOB) AND NEW.status_id=(SELECT id FROM order_status WHERE code='filled')
 AND NEW.status_id<>OLD.status_id
 BEGIN SELECT CASE WHEN EXISTS(SELECT 1 FROM balance_short_proceeds
 WHERE account_id=NEW.account_id AND asset_id=NEW.base_asset_id AND currency_asset_id=NEW.quote_asset_id AND amount='180')
 AND EXISTS(SELECT 1 FROM trade WHERE order_id=NEW.id)
 AND EXISTS(SELECT 1 FROM execution_report r JOIN execution_report_event e ON e.report_id=r.id
 JOIN order_event o ON o.id=e.event_id WHERE r.order_id=NEW.id AND o.order_id=NEW.id AND r.external_id=CAST('fill' AS BLOB))
 THEN RAISE(ABORT,'late proceeds failure') ELSE RAISE(ABORT,'premature status') END; END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "immediate" {
				testProceedsImmediateFailure(t)
				return
			}
			ctx, caller := systemCtx(), auth.SystemCaller()
			path := filepath.Join(t.TempDir(), "node.db")
			var fatal error
			var live *proceedsEngine
			build := engine.NewOpenPitEngineBuildFunc()
			n, r := newLocalNodeAtOnFatal(t, path, func(s fwengine.Snapshot) (fwengine.Engine, error) {
				e, err := build(s)
				if err != nil {
					return nil, err
				}
				live = observeProceeds(e)
				return live, nil
			}, func(err error) { fatal = err })
			_, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "A", Currency: "USD"}, caller, domain.MissingAssetCreate)
			must(t, "create account", err)
			_, setSpotFundsLimitModeErr := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller)
			must(t, "set mode", setSpotFundsLimitModeErr)
			o := domain.Order{ExternalID: "first", Account: "A", BaseAsset: "X", QuoteAsset: "USD", Side: domain.OrderSideSell, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}
			live.expect(t, o.ExternalID, "1")
			out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
			if err != nil || out.Status != domain.OrderStatusFilled {
				t.Fatalf("setup sale %+v %v", out, err)
			}
			capture := live.trade(o.ExternalID)
			must(t, "capture setup sale", capture.err)
			if capture.before != "1" {
				t.Fatalf("setup sale ReservedAmountBefore = %q, want 1", capture.before)
			}
			o.ExternalID, o.Price = "target", "80"
			opened, err := n.SubmitOrder(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
			if err != nil || opened.Verdict != domain.VerdictAccept {
				t.Fatalf("open %+v %v", opened, err)
			}
			b, ok, err := r.GetBalance(ctx, "A", "X")
			if err != nil || !ok || !number(t, b.AverageEntryPrice).Equal(number(t, "100")) ||
				len(b.ShortProceeds) != 1 || b.ShortProceeds[0].Currency != "USD" ||
				!number(t, b.ShortProceeds[0].Amount).Equal(number(t, "100")) {
				t.Fatalf("original balance %+v %v", b, err)
			}
			db, err := sql.Open("sqlite", path)
			must(t, "open database", err)
			defer func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			}()
			_, err = db.ExecContext(ctx, tc.trigger)
			must(t, "install trigger", err)
			before := storetest.RestoreDatabaseRows(t, db)
			live.expect(t, o.ExternalID, "1")
			_, err = n.ApplyExecutionReport(ctx, node.NewMutationKey(), domain.ExecutionReportInput{ExternalID: "fill", Order: o.ExternalID, Account: "A", BaseAsset: "X", QuoteAsset: "USD", Side: o.Side, FillQuantity: "1", FillPrice: "80", LeavesQuantity: "0", OrderStatus: domain.OrderStatusFilled}, caller)
			if err == nil || fatal == nil || !strings.Contains(fatal.Error(), "post-engine persistence failure") || !strings.Contains(fatal.Error(), tc.diagnostic) {
				t.Fatalf("want %s, err=%v fatal=%v", tc.diagnostic, err, fatal)
			}
			raw := live.trade(o.ExternalID)
			must(t, "capture repeated sale", raw.err)
			var moved, basis bool
			for _, row := range raw.post.AccountAdjustments {
				if v, ok := row.Entry.ShortProceeds.Get(); ok {
					moved = amountChange(v.Amount) == (movement{"80", "180"})
				}
				if v, ok := row.Entry.AverageEntryPrice.Get(); ok {
					basis = v.Decimal().String() == "90"
				}
			}
			if !moved || !basis {
				t.Fatalf("raw repeated sale %+v", raw.post)
			}
			after := storetest.RestoreDatabaseRows(t, db)
			for name, rows := range before {
				if !reflect.DeepEqual(rows, after[name]) {
					t.Fatalf("partial %s before=%v after=%v", name, rows, after[name])
				}
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("settlement left new rows")
			}
			_, err = db.ExecContext(ctx, "DROP TRIGGER refuse_proceeds")
			must(t, "drop trigger", err)
		})
	}
}

func testProceedsImmediateFailure(t *testing.T) {
	ctx, caller := systemCtx(), auth.SystemCaller()
	path := filepath.Join(t.TempDir(), "node.db")
	var fatal error
	n, r := newLocalNodeAtOnFatal(t, path, engine.NewOpenPitEngineBuildFunc(), func(err error) { fatal = err })
	if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk"}, caller, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	if _, err := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER refuse_proceeds BEFORE INSERT ON balance_short_proceeds
	BEGIN SELECT RAISE(ABORT,'proceeds failure'); END`); err != nil {
		t.Fatal(err)
	}
	_, _, err = n.SubmitImmediate(ctx, node.NewMutationKey(), domain.Order{Account: "desk", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideSell,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: "100"}, domain.MissingAccountReject, caller, nil)
	if err == nil || fatal == nil || !strings.Contains(fatal.Error(), "post-engine persistence failure") || !strings.Contains(fatal.Error(), "proceeds failure") {
		t.Fatalf("post-engine err=%v fatal=%v", err, fatal)
	}
	if rows, err := r.ListBalances(ctx, "desk", ""); err != nil || len(rows) != 0 {
		t.Fatalf("partial balance %+v %v", rows, err)
	}
	if rows, err := r.ListAllOrders(ctx, "desk", ""); err != nil || len(rows) != 0 {
		t.Fatalf("partial order %+v %v", rows, err)
	}
}

func TestProceedsFirstCurrency(t *testing.T) {
	storetest.CheckProceedsFirstCurrency(t, func() (store.RealmStore, func() error) {
		n, r := newLocalNode(t)
		ctx, caller := systemCtx(), auth.SystemCaller()
		if _, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk"}, caller, domain.MissingAssetCreate); err != nil {
			t.Fatal(err)
		}
		for _, code := range []string{"AAPL", "USD"} {
			if _, ok, err := r.GetAsset(ctx, code); err != nil {
				t.Fatal(err)
			} else if !ok {
				if _, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller); err != nil {
					t.Fatal(err)
				}
			}
		}
		return r, func() error {
			_, err := n.SetAccountCurrency(ctx, node.NewMutationKey(), "desk", "AAPL", caller, domain.MissingAssetReject)
			return err
		}
	})
}
