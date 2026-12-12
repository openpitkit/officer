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

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/relational"
	"go.openpit.dev/officer/internal/store/storetest"
)

func TestProceedsRollback(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"snapshot", "execution", "adjustment"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			ctx, r := seedOrderFixtures(t)
			if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
				t.Fatal(err)
			}
			storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-20"})
			before := storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair())
			db := r.(*realmStore).rawDB()
			id, err := relational.ResolveAssetID(ctx, db, "USD")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER refuse_second BEFORE INSERT ON balance_short_proceeds
WHEN NEW.currency_asset_id = %d BEGIN SELECT RAISE(ABORT, 'second currency'); END`, id)); err != nil {
				t.Fatal(err)
			}
			// The ten-unit buy releases half of each proceeds balance.
			out := domain.AdjustmentOutcomeAccepted{BalanceDelta: "10", BalanceResult: "-10", ShortProceeds: []domain.ShortProceedsOutcome{
				{Currency: "EUR", Delta: "-2", Absolute: "2"}, {Currency: "USD", Delta: "-3.5", Absolute: "3.5"},
			}}
			switch op {
			case "snapshot":
				err = r.UpsertBalance(ctx, domain.Balance{Account: "acc-1", Asset: "AAPL", Available: "-3", ShortProceeds: []domain.ShortProceeds{
					{Currency: "EUR", Amount: "5"}, {Currency: "USD", Amount: "8"},
				}})
			case "execution":
				order, st := seedSubmittedOrderWithFill(t, r)
				st.Balances = []domain.BalanceSettlement{{Asset: "AAPL", Outcome: out}}
				*st.ReportID, err = domain.NewExternalID()
				if err != nil {
					t.Fatal(err)
				}
				_, err = r.RecordOrderSettlement(ctx, st)
				detail, readErr := r.GetOrder(ctx, order.ExternalID)
				if readErr != nil || detail.Order.Status != order.Status || len(detail.Events) != 1 || detail.Events[0].Type != domain.OrderEventSubmitted {
					t.Fatalf("aborted fill: status=%s events=%v err=%v", detail.Order.Status, detail.Events, readErr)
				}
				if exists, readErr := r.ExecutionReportExists(ctx, *st.ReportID); readErr != nil || exists {
					t.Fatalf("aborted report exists=%v err=%v", exists, readErr)
				}
			case "adjustment":
				_, err = r.RecordAccountAdjustment(ctx, storetest.SyntheticMultiCurrency(t, "acc-1", out))
				if rows, readErr := r.ListAdjustments(ctx, "acc-1", "", 10); readErr != nil || len(rows) != 0 {
					t.Errorf("aborted adjustment history: %d rows, err=%v", len(rows), readErr)
				}
				if rows, readErr := r.ListAudit(ctx, 10); readErr != nil || len(rows) != 0 {
					t.Errorf("aborted adjustment audit: %d rows, err=%v", len(rows), readErr)
				}
			}
			if err == nil || !strings.Contains(err.Error(), "second currency") {
				t.Fatalf("second currency: %v", err)
			}
			if got := storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair()); !reflect.DeepEqual(got, before) {
				t.Fatalf("partial %s %+v", op, got)
			}
		})
	}
}

func TestProceedsValidation(t *testing.T) {
	t.Parallel()
	ctx, r := seedOrderFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceedsValidation(t, r, "acc-1")
}

func TestProceedsReads(t *testing.T) {
	t.Parallel()
	ctx, r := seedBalanceFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-2"})
	db := r.(*realmStore).rawDB()
	if _, err := db.ExecContext(ctx, `WITH RECURSIVE seq(i) AS (SELECT 2 UNION ALL SELECT i+1 FROM seq WHERE i<1200)
	INSERT INTO account (code) SELECT printf('desk-%04d', i) FROM seq`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO balance(account_id,asset_id,available,updated_at)
	SELECT a.id,b.asset_id,'-1',b.updated_at FROM account a CROSS JOIN balance b WHERE a.code LIKE 'desk-%';
	INSERT INTO balance_short_proceeds (account_id, asset_id, currency_asset_id, amount) SELECT a.id, b.asset_id, c.id, substr(a.code,6)
	FROM account a JOIN balance b ON b.account_id=a.id JOIN asset c ON c.code='USD' WHERE a.code LIKE 'desk-%'`); err != nil {
		t.Fatal(err)
	}
	all, err := r.ListBalances(ctx, "", "")
	if err != nil || len(all) != 1200 || !slices.Equal(all[0].ShortProceeds, storetest.ProceedsPair()) {
		t.Fatalf("unbounded %d: %v", len(all), err)
	}
	for i, row := range all[1:] {
		amount := fmt.Sprintf("%04d", i+2)
		want := []domain.ShortProceeds{{Currency: "USD", Amount: amount}}
		if row.Account != domain.AccountID("desk-"+amount) || row.Asset != "AAPL" || !slices.Equal(row.ShortProceeds, want) {
			t.Fatalf("unbounded row %d: %+v, want desk-%s AAPL %v", i+2, row, amount, want)
		}
	}
	f := store.BalanceListFilter{Sort: store.SortSpec{Column: "account", Descending: true}, Page: store.PageSpec{Limit: 1, Offset: 1}}
	page, err := r.ListBalanceRows(ctx, f)
	if err != nil || page.Total != 1200 || len(page.Rows) != 1 || page.Rows[0].Balance.Account != "desk-1199" ||
		!slices.Equal(page.Rows[0].Balance.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: "1199"}}) {
		t.Fatalf("page %+v: %v", page, err)
	}
	f.Restriction.Account = "acc-1"
	page, err = r.ListBalanceRows(ctx, f)
	if err != nil || page.Total != 1 || len(page.Rows) != 0 {
		t.Fatalf("empty page %+v: %v", page, err)
	}
	f.Page.Offset = 0
	page, err = r.ListBalanceRows(ctx, f)
	if err != nil || page.Total != 1 || len(page.Rows) != 1 || !slices.Equal(page.Rows[0].Balance.ShortProceeds, storetest.ProceedsPair()) {
		t.Fatalf("restricted %+v: %v", page, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE account SET archived = 1 WHERE code = 'desk-0002'`); err != nil {
		t.Fatal(err)
	}
	f = store.BalanceListFilter{Page: store.PageSpec{Limit: 2}}
	page, err = r.ListBalanceRows(ctx, f)
	if err != nil || page.Total != 1200 || len(page.Rows) != 2 ||
		page.Rows[0].AccountArchived || !page.Rows[1].AccountArchived ||
		!reflect.DeepEqual(page.Rows[0].Balance, all[0]) || page.Rows[1].Balance.Account != "desk-0002" ||
		page.Rows[1].Balance.Asset != "AAPL" || !slices.Equal(page.Rows[1].Balance.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: "0002"}}) {
		t.Fatalf("two-account page %+v: %v", page, err)
	}
	if err := r.UpsertBalance(ctx, domain.Balance{Account: "acc-1", Asset: "EUR", Available: "-1",
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "11"}}}); err != nil {
		t.Fatal(err)
	}
	euro, ok, err := r.GetBalance(ctx, "acc-1", "EUR")
	if err != nil || !ok || !slices.Equal(euro.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: "11"}}) {
		t.Fatalf("EUR %+v: %v", euro, err)
	}
	for _, tc := range []struct {
		account domain.AccountID
		asset   string
		want    []domain.Balance
	}{
		{"acc-1", "", []domain.Balance{all[0], euro}},
		{"", "EUR", []domain.Balance{euro}},
		{"acc-1", "AAPL", all[:1]},
	} {
		got, err := r.ListBalances(ctx, tc.account, tc.asset)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("filter %q/%q: %d rows, want %+v: %v", tc.account, tc.asset, len(got), tc.want, err)
		}
	}
}

func TestProceedsSnapshot(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"get", "page", "all"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctx, r := seedBalanceFixtures(t)
			if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
				t.Fatal(err)
			}
			storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-2"})
			before := storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair())
			after := before
			after.Available = "-3"
			after.ShortProceeds = []domain.ShortProceeds{{Currency: "EUR", Amount: "8"}, {Currency: "USD", Amount: "10"}}
			reader := listSnapshotReader(t, r, "FROM balance_short_proceeds", func(ctx context.Context) error { return r.UpsertBalance(ctx, after) })
			var got domain.Balance
			switch kind {
			case "get":
				got = storetest.CheckProceeds(t, reader, "acc-1", storetest.ProceedsPair())
			case "page":
				page, err := reader.ListBalanceRows(ctx, store.BalanceListFilter{Page: store.PageSpec{Limit: 1}})
				if err != nil || len(page.Rows) != 1 {
					t.Fatalf("page %+v %v", page, err)
				}
				got = page.Rows[0].Balance
			case "all":
				list, err := reader.ListBalances(ctx, "", "")
				if err != nil || len(list) != 1 {
					t.Fatalf("list %+v %v", list, err)
				}
				got = list[0]
			}
			if !reflect.DeepEqual(got, before) {
				t.Fatalf("mixed snapshot %+v", got)
			}
			replaced := storetest.CheckProceeds(t, r, "acc-1", []domain.ShortProceeds{{Currency: "EUR", Amount: "8"}, {Currency: "USD", Amount: "10"}})
			if replaced.Available != "-3" {
				t.Fatalf("replacement available=%q, want -3", replaced.Available)
			}
		})
	}
}

func TestProceedsBrokenStore(t *testing.T) {
	t.Parallel()
	for _, damage := range []string{"DROP TABLE balance_short_proceeds", "UPDATE balance_short_proceeds SET amount='0'", "UPDATE balance_short_proceeds SET amount='1e2'", "UPDATE balance_short_proceeds SET currency_asset_id=-1 WHERE amount='7'", "UPDATE asset SET code='' WHERE code='EUR'", "UPDATE balance_short_proceeds SET asset_id=(SELECT id FROM asset WHERE code='USD')"} {
		t.Run(damage, func(t *testing.T) {
			t.Parallel()
			ctx, r := seedBalanceFixtures(t)
			if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(damage, "DROP") {
				storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-1"})
			}
			db := r.(*realmStore).rawDB()
			if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys=OFF; UPDATE account SET archived=1; "+damage); err != nil {
				t.Fatal(err)
			}
			if _, err := r.ListBalances(ctx, "", ""); err == nil || errors.Is(err, domain.ErrInvalid) || (strings.HasPrefix(damage, "DROP") && !strings.Contains(err.Error(), "no such table")) {
				t.Fatalf("corrupt store: %v", err)
			}
		})
	}
}

func TestProceedsOwnership(t *testing.T) {
	t.Parallel()
	for _, reverse := range []bool{false, true} {
		t.Run(map[bool]string{true: "reverse", false: "forward"}[reverse], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			_, r := newTestStore(t)
			if _, err := r.CreateAccount(ctx, domain.Account{Code: "acc-1"}); err != nil {
				t.Fatal(err)
			}
			codes := []string{"USD", "EUR"}
			if reverse {
				slices.Reverse(codes)
			}
			for _, code := range append(codes, "AAPL") {
				if _, err := r.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
					t.Fatal(err)
				}
			}
			storetest.CheckProceedsOwnership(t, r)
		})
	}
}

func TestProceedsRelease(t *testing.T) {
	t.Parallel()
	for _, held := range []bool{false, true} {
		ctx, r := seedOrderFixtures(t)
		if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
			t.Fatal(err)
		}
		order, err := r.CreateOrder(ctx, sampleOrder())
		if err != nil {
			t.Fatal(err)
		}
		b := domain.Balance{Held: "0", Incoming: "1"}
		out := domain.AdjustmentOutcomeAccepted{IncomingDelta: "-1", IncomingResult: "0"}
		if held {
			b.Held, b.Incoming = "1", "0"
			out = domain.AdjustmentOutcomeAccepted{HeldDelta: "-1", HeldResult: "0"}
		}
		storetest.PutProceeds(t, r, "acc-1", b)
		_, err = r.RecordOrderSettlement(ctx, domain.OrderSettlement{
			Order: order.ExternalID, Account: order.Account, OrderStatus: domain.OrderStatusCancelled,
			AllowedFrom: []domain.OrderStatus{domain.OrderStatusSubmitted}, Leaves: "0",
			Balances: []domain.BalanceSettlement{{Asset: "AAPL", Outcome: out}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair()); got.Incoming != "0" || got.Held != "0" {
			t.Fatalf("release held=%v: %+v", held, got)
		}
	}
}

func TestProceedsSettlement(t *testing.T) {
	t.Parallel()
	ctx, r := seedOrderFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	_, st := seedSubmittedOrderWithFill(t, r)
	storetest.CheckProceedsSettlement(t, r, st)
}

func TestProceedsDecision(t *testing.T) {
	t.Parallel()
	ctx, r := seedOrderFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}

	storetest.CheckProceedsDecision(t, r)
}

func TestProceedsRestoreWrites(t *testing.T) {
	t.Parallel()
	ctx, r := seedOrderFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-2"})
	scope := backup.Scope{All: true}
	archive, err := r.ExportBackup(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	opts := backup.RestoreOptions{CheckBalanceSeed: engine.CheckBalanceSeed, Scope: scope, Mode: backup.RestoreModeInsertMissing}
	archive.Data.Balances[0].ShortProceeds = nil
	if _, err := r.RestoreBackup(ctx, archive, opts); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair())
	opts.Mode = backup.RestoreModeOverwrite
	for _, bad := range []domain.ShortProceeds{{Currency: "AAPL", Amount: "1"}, {Currency: "EUR", Amount: "1"}, {Currency: "unknown", Amount: "1"}, {Amount: "1"}, {Currency: "USD", Amount: "0"}, {Currency: "USD", Amount: "1e2"}} {
		archive.Data.Balances[0].ShortProceeds = []domain.ShortProceeds{{Currency: "EUR", Amount: "3"}, bad}
		pointer := refuseRestore(t, r.(*realmStore), archive, opts, true, `balance "acc-1"/"AAPL"`)
		if pointer != "" {
			t.Fatalf("restore balance error pointer = %q, want none", pointer)
		}
		storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair())
	}
	archive.Data.Balances[0].ShortProceeds = nil
	if _, err := r.RestoreBackup(ctx, archive, opts); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceeds(t, r, "acc-1", nil)
}

func TestProceedsMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSQLiteStoreForTest(t, filepath.Join(t.TempDir(), "proceeds.db"))
	applyReleasedSchema(t, st, 3)
	if _, err := st.currentDB().ExecContext(ctx, `INSERT INTO asset (id, code) VALUES (11, 'AAPL');
		INSERT INTO account (id, code) VALUES (21, 'acc-1');
		INSERT INTO balance (account_id, asset_id, available, updated_at)
		VALUES (21, 11, '-2', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert released rows: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	balances, err := r.ListBalances(ctx, "", "")
	if err != nil {
		t.Fatalf("upgrade from 0.4: %v", err)
	}
	if len(balances) != 1 || balances[0].Available != "-2" || len(balances[0].ShortProceeds) != 0 {
		t.Fatalf("upgraded balances = %+v, want one of -2 without proceeds", balances)
	}
}

func TestProceedsAdjustmentKeepsPnl(t *testing.T) {
	t.Parallel()
	storetest.CheckAdjustmentPnl(t, func(t *testing.T) store.RealmStore {
		_, r := seedBalanceFixtures(t)
		return r
	})
}

func TestProceedsLastRelease(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"adjustment", "execution"} {
		t.Run(op, func(t *testing.T) {
			ctx, r := seedOrderFixtures(t)
			available := "0"
			if op == "execution" {
				available = "-10"
			}
			if err := r.UpsertBalance(ctx, domain.Balance{Account: "acc-1", Asset: "AAPL", Available: available,
				ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "7"}}}); err != nil {
				t.Fatal(err)
			}
			release := domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
				{Currency: "USD", Delta: "-9", Absolute: "0.00"},
			}}
			update := storetest.SyntheticProceedsAbsolute("acc-1")
			if _, err := r.RecordAccountAdjustment(ctx, update); err != nil {
				t.Fatal(err)
			}
			storetest.CheckProceeds(t, r, "acc-1", []domain.ShortProceeds{{Currency: "USD", Amount: "9"}})
			unknown := domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
				{Currency: "UNKNOWN", Delta: "1", Absolute: "1"},
			}}
			if _, err := r.RecordAccountAdjustment(ctx, storetest.ProceedsCommand(t, "acc-1", unknown)); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("unknown proceeds currency: %v", err)
			}
			storetest.CheckProceeds(t, r, "acc-1", []domain.ShortProceeds{{Currency: "USD", Amount: "9"}})
			switch op {
			case "adjustment":
				if _, err := r.RecordAccountAdjustment(ctx, storetest.ProceedsCommand(t, "acc-1", release)); err != nil {
					t.Fatal(err)
				}
			case "execution":
				_, settlement := seedSubmittedOrderWithFill(t, r)
				release.BalanceDelta, release.BalanceResult = "10", "0"
				release.ShortProceeds[0].Absolute = "0"
				settlement.Balances = []domain.BalanceSettlement{{Asset: "AAPL", Outcome: release}}
				if _, err := r.RecordOrderSettlement(ctx, settlement); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok, err := r.GetBalance(ctx, "acc-1", "AAPL"); err != nil || ok {
				t.Fatalf("last release via %s: parent present=%v err=%v", op, ok, err)
			}
		})
	}
}

func TestProceedsCurrencyForeignKey(t *testing.T) {
	t.Parallel()
	ctx, r := seedBalanceFixtures(t)
	if err := r.UpsertBalance(ctx, domain.Balance{Account: "acc-1", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0",
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "7"}}}); err != nil {
		t.Fatal(err)
	}
	usd, ok, err := r.GetAsset(ctx, "USD")
	if err != nil || !ok {
		t.Fatalf("USD: %v", err)
	}
	_, err = r.(*realmStore).rawDB().ExecContext(ctx, "DELETE FROM asset WHERE id = ?", usd.EngineAssetID)
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("raw currency delete: %v", err)
	}
}

func TestProceedsCurrencyRestriction(t *testing.T) {
	t.Parallel()
	_, r := seedBalanceFixtures(t)
	storetest.CheckProceedsCurrencyRestriction(t, r)
}

func TestProceedsRename(t *testing.T) {
	t.Parallel()
	_, r := seedBalanceFixtures(t)
	storetest.CheckProceedsRename(t, r)
}

func TestProceedsHistoryValidation(t *testing.T) {
	t.Parallel()
	ctx, r := seedOrderFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-2"})
	cmd := storetest.SyntheticProceedsAbsolute("acc-1")
	cmd.Adjustment.Accepted.ShortProceeds[0].Currency = "EUR"
	if _, err := r.AppendAdjustment(ctx, cmd.Adjustment); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("append foreign result: %v", err)
	}
	if _, err := r.RecordAccountAdjustment(ctx, cmd); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("record foreign result: %v", err)
	}
	storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair())
	if rows, err := r.ListAdjustments(ctx, "acc-1", "", 10); err != nil || len(rows) != 0 {
		t.Fatalf("history after rollback: %+v %v", rows, err)
	}
	cmd.Adjustment.Accepted.ShortProceeds[0].Currency = "USD"
	if _, err := r.AppendAdjustment(ctx, cmd.Adjustment); err != nil {
		t.Fatal(err)
	}
	scope := backup.Scope{All: true}
	original, err := r.ExportBackup(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"duplicate", "foreign", "extra", "unsolicited", "both", "neither", "self", "currency", "mode", "amount", "missing delta", "negative result", "no movement", "deleted currency", "negative absolute", "negative delta", "old both", "old neither"} {
		t.Run(kind, func(t *testing.T) {
			a, err := r.ExportBackup(ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			rec := &a.Data.Adjustments[0]
			p := rec.Request.ShortProceeds
			res := rec.Accepted.ShortProceeds
			reject := &domain.AdjustmentOutcomeRejected{Code: "invalid", Reason: "invalid"}
			var wantRequest domain.AdjustmentRequest
			var wantAccepted *domain.AdjustmentOutcomeAccepted
			var wantRejected *domain.AdjustmentOutcomeRejected
			proceeds := func(currency string, mode domain.AdjustmentAmountMode, value string) domain.AdjustmentRequest {
				return domain.AdjustmentRequest{
					Type: domain.AdjustmentTypeCorrection, Asset: "AAPL",
					ShortProceeds: &domain.ShortProceedsAdjustment{
						Currency: currency, Amount: domain.AdjustmentAmount{Mode: mode, Value: value},
					},
				}
			}
			switch kind {
			case "duplicate":
				rec.Accepted.ShortProceeds = append(res, res[0])
			case "foreign":
				res[0].Currency = "EUR"
			case "extra":
				rec.Accepted.ShortProceeds = append(res, domain.ShortProceedsOutcome{Currency: "EUR", Delta: "2", Absolute: "4"})
			case "unsolicited":
				rec.Request.ShortProceeds = nil
			case "both":
				rec.Rejected = reject
			case "neither":
				rec.Accepted = nil
			case "self":
				p.Currency = rec.Request.Asset
				res[0].Currency = p.Currency
			case "currency":
				p.Currency = "U SD"
			case "mode":
				p.Amount.Mode = "set"
			case "amount":
				p.Amount.Value = "1e3"
			case "missing delta":
				res[0].Delta = ""
			case "negative result":
				res[0].Absolute = "-1"
			case "no movement":
				rec.Accepted.ShortProceeds = nil
			case "deleted currency":
				p.Currency = "GONE"
				res[0].Currency = p.Currency
				wantRequest = proceeds("GONE", domain.AdjustmentModeAbsolute, "9")
				wantAccepted = &domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
					{Currency: "GONE", Delta: "0", Absolute: "9"},
				}}
			case "negative absolute", "negative delta":
				rec.Accepted = nil
				rec.Rejected = reject
				p.Amount.Value = "-5"
				if kind == "negative delta" {
					p.Amount.Mode = domain.AdjustmentModeDelta
					wantRequest = proceeds("USD", domain.AdjustmentModeDelta, "-5")
				} else {
					wantRequest = proceeds("USD", domain.AdjustmentModeAbsolute, "-5")
				}
				wantRejected = &domain.AdjustmentOutcomeRejected{Code: "invalid", Reason: "invalid"}
			case "old both", "old neither":
				rec.Request.ShortProceeds = nil
				rec.Accepted.ShortProceeds = nil
				wantRequest = domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL"}
				if kind == "old both" {
					rec.Rejected = reject
					wantAccepted = &domain.AdjustmentOutcomeAccepted{}
					wantRejected = &domain.AdjustmentOutcomeRejected{Code: "invalid", Reason: "invalid"}
				} else {
					rec.Accepted = nil
				}
			}
			valid := wantRequest.Type != ""
			if valid {
				t.Cleanup(func() {
					_, err := r.RestoreBackup(ctx, original, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: engine.CheckBalanceSeed})
					if err != nil {
						t.Fatal(err)
					}
				})
			}
			for _, mode := range []backup.RestoreMode{backup.RestoreModeOverwrite, backup.RestoreModeInsertMissing} {
				if valid && mode == backup.RestoreModeInsertMissing {
					// InsertMissing skips a record whose external ID already exists.
					if _, err := r.(*realmStore).rawDB().ExecContext(ctx, "DELETE FROM adjustment WHERE external_id = ?", rec.ExternalID.Bytes()); err != nil {
						t.Fatal(err)
					}
				}
				_, err = r.RestoreBackup(ctx, a, backup.RestoreOptions{Scope: scope, Mode: mode, CheckBalanceSeed: engine.CheckBalanceSeed})
				if valid {
					if err != nil {
						t.Fatalf("restore %s: %v", mode, err)
					}
					rows, err := r.ListAdjustments(ctx, "acc-1", "", 10)
					if err != nil || len(rows) != 1 || rows[0].ExternalID != rec.ExternalID {
						t.Fatalf("restore %s: want adjustment %q, got %+v: %v", mode, rec.ExternalID, rows, err)
					}
					got := rows[0]
					if !reflect.DeepEqual(got.Request, wantRequest) || !reflect.DeepEqual(got.Accepted, wantAccepted) || !reflect.DeepEqual(got.Rejected, wantRejected) {
						t.Fatalf("restore %s: unexpected request or outcome: %+v %+v %+v", mode, got.Request, got.Accepted, got.Rejected)
					}
					continue
				}
				if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), fmt.Sprintf("adjustment %q", rec.ExternalID)) {
					t.Fatalf("restore %s: want invalid adjustment %q, got %v", mode, rec.ExternalID, err)
				}
				if got := domain.ValidationPointer(err); got != "" {
					t.Fatalf("restore %s adjustment error pointer = %q, want none", mode, got)
				}
				after, err := r.ExportBackup(ctx, scope)
				if err != nil || !reflect.DeepEqual(after.Data, original.Data) {
					t.Fatalf("restore %s changed database or failed export: %v", mode, err)
				}
			}
			storetest.CheckProceeds(t, r, "acc-1", storetest.ProceedsPair())
		})
	}
}

func TestProceedsCostSharedStore(t *testing.T) {
	t.Parallel()
	ctx, r := seedOrderFixtures(t)
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceedsCosts(t, r, "acc-1")
	for _, cost := range []string{"", "0"} {
		out := domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{{
			Currency: "EUR", Delta: "0", Absolute: "2", CostBasis: cost,
		}}}
		if _, err := r.RecordAccountAdjustment(ctx, storetest.ProceedsCommand(t, "acc-1", out)); err != nil {
			t.Fatal(err)
		}
		var stored sql.NullString
		err := r.(*realmStore).rawDB().QueryRowContext(ctx, `
			SELECT p.cost_basis FROM balance_short_proceeds p
			JOIN asset a ON a.id=p.currency_asset_id WHERE a.code='EUR'`).Scan(&stored)
		if err != nil || stored.Valid != (cost != "") || stored.String != cost {
			t.Fatalf("nullable cost %+v: %v, want %q", stored, err, cost)
		}
	}
}
