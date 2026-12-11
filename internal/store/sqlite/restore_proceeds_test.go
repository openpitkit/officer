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
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/store/storetest"
)

func proceedsRestoreFixture(t *testing.T, available string) (*realmStore, backup.Archive, backup.RestoreOptions) {
	t.Helper()
	ctx := t.Context()
	_, rs := newRealmStore(t, domain.DefaultRealm)
	for _, asset := range []string{"USD", "AAPL", "EUR"} {
		mustCreateAsset(t, ctx, rs, domain.Asset{Code: asset})
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{Code: "desk"}); err != nil {
		t.Fatal(err)
	}
	storetest.PutProceeds(t, rs, "desk", domain.Balance{Available: available})
	opts := backup.RestoreOptions{
		Scope:            backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups, backup.SectionPositions}},
		Mode:             backup.RestoreModeOverwrite,
		CheckBalanceSeed: engine.CheckBalanceSeed,
	}
	archive, err := rs.ExportBackup(ctx, opts.Scope)
	if err != nil {
		t.Fatal(err)
	}
	return rs.(*realmStore), archive, opts
}

func refuseRestore(t *testing.T, r *realmStore, a backup.Archive, opts backup.RestoreOptions, invalid bool, detail string) string {
	t.Helper()
	before := storetest.RestoreDatabaseRows(t, r.rawDB())
	summary, err := r.RestoreBackup(t.Context(), a, opts)
	if err == nil || errors.Is(err, domain.ErrInvalid) != invalid || !strings.Contains(err.Error(), detail) {
		t.Fatalf("want refusal %q invalid=%t, got %v", detail, invalid, err)
	}
	if !reflect.DeepEqual(summary, backup.RestoreSummary{}) {
		t.Fatalf("published summary %+v", summary)
	}
	if !reflect.DeepEqual(before, storetest.RestoreDatabaseRows(t, r.rawDB())) {
		t.Fatal("refusal changed database rows")
	}
	return domain.ValidationPointer(err)
}

func TestRestoreProceedsReactivation(t *testing.T) {
	t.Parallel()
	t.Run("overwrite cash only", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		r, a, opts := proceedsRestoreFixture(t, "0")
		if err := r.UpsertBalance(ctx, domain.Balance{Account: "desk", Asset: "USD", Available: "1"}); err != nil {
			t.Fatal(err)
		}
		if err := r.SetAccountArchived(ctx, "desk", true, nil); err != nil {
			t.Fatal(err)
		}
		a.Data.Balances = []backup.Balance{{Account: "desk", Asset: "USD", Available: "50", UpdatedAt: time.Now().UTC()}}
		refuseRestore(t, r, a, opts, true, `seed balance "desk"/"AAPL"`)
	})
	for _, mode := range []backup.RestoreMode{backup.RestoreModeOverwrite, backup.RestoreModeReplaceAll} {
		for _, path := range []string{"accounts", "excluded", "written"} {
			t.Run(string(mode)+"/"+path, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				r, a, opts := proceedsRestoreFixture(t, "0")
				opts.Mode = mode
				if err := r.SetAccountArchived(ctx, "desk", true, nil); err != nil {
					t.Fatal(err)
				}
				switch path {
				case "accounts":
					opts.Scope.Sections = opts.Scope.Sections[:1]
				case "excluded":
					opts.Scope.Positions.Accounts = []string{"other"}
				case "written":
					storetest.PutProceeds(t, r, "desk", domain.Balance{Available: "-2"})
				}
				for _, amount := range []string{"0", "1"} {
					if path == "written" {
						a.Data.Balances[0].Available = amount
					} else {
						storetest.PutProceeds(t, r, "desk", domain.Balance{Available: amount})
					}
					refuseRestore(t, r, a, opts, true, "without a short")
				}
				if path == "written" {
					a.Data.Balances[0].Available = "-3"
				} else {
					storetest.PutProceeds(t, r, "desk", domain.Balance{Available: "-3"})
				}
				if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
					t.Fatal(err)
				}
				if acc, ok, err := r.GetAccount(ctx, "desk"); err != nil || !ok || acc.Archived {
					t.Fatalf("reactivation %+v: %v", acc, err)
				}
				if b := storetest.CheckProceeds(t, r, "desk", storetest.ProceedsPair()); b.Available != "-3" {
					t.Fatalf("reactivated %+v", b)
				}
			})
		}
	}
}

func TestRestoreProceedsArchived(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r, a, opts := proceedsRestoreFixture(t, "0")
	if err := r.SetAccountArchived(ctx, "desk", true, nil); err != nil {
		t.Fatal(err)
	}
	opts.Mode = backup.RestoreModeInsertMissing
	opts.CheckBalanceSeed = nil
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	if acc, ok, err := r.GetAccount(ctx, "desk"); err != nil || !ok || !acc.Archived {
		t.Fatalf("insert changed archived account %+v: %v", acc, err)
	}
	opts.Mode = backup.RestoreModeOverwrite
	caller := domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator}
	opts.OnlineCaller = &caller
	opts.CheckBalanceSeed = func([]domain.Balance, []domain.Account, []domain.Asset) error {
		t.Fatal("checked forbidden reactivation")
		return nil
	}
	before := storetest.RestoreDatabaseRows(t, r.rawDB())
	if _, err := r.RestoreBackup(ctx, a, opts); !errors.Is(err, domain.ErrLoosening) || !reflect.DeepEqual(before, storetest.RestoreDatabaseRows(t, r.rawDB())) {
		t.Fatalf("forbidden reactivation: %v", err)
	}
	opts.OnlineCaller = nil
	opts.CheckBalanceSeed = engine.CheckBalanceSeed
	a.Data.Accounts[0].Archived = true
	refuseRestore(t, r, a, opts, true, "without a short")
	a.Data.Balances[0].Available = "-4"
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	if acc, ok, err := r.GetAccount(ctx, "desk"); err != nil || !ok || !acc.Archived {
		t.Fatalf("archive %+v: %v", acc, err)
	}
	if b := storetest.CheckProceeds(t, r, "desk", storetest.ProceedsPair()); b.Available != "-4" {
		t.Fatalf("written archived %+v", b)
	}
}

func TestRestoreProceedsSkipped(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r, a, opts := proceedsRestoreFixture(t, "-2")
	opts.Mode = backup.RestoreModeInsertMissing
	opts.CheckBalanceSeed = nil
	row := &a.Data.Balances[0]
	row.Available = "1"
	for _, item := range []domain.ShortProceeds{{Currency: "CAD", Amount: "1"}, {Currency: "EUR", Amount: "0"}, {Currency: "USD", Amount: "-1"}} {
		row.ShortProceeds = []domain.ShortProceeds{item}
		refuseRestore(t, r, a, opts, true, item.Currency)
	}
	row.ShortProceeds = storetest.ProceedsPair()[:1]
	a.Data.Assets = nil
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceeds(t, r, "desk", storetest.ProceedsPair())
	opts.Mode = backup.RestoreModeOverwrite
	opts.Scope.Sections = opts.Scope.Sections[:1]
	a.Data.Accounts[0].Title = "changed"
	for _, amount := range []string{"0", "2"} {
		row.ShortProceeds[0].Amount = amount
		if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
			t.Fatal(err)
		}
	}
	storetest.CheckProceeds(t, r, "desk", storetest.ProceedsPair())
	opts.Scope.Sections = []backup.Section{backup.SectionPositions}
	row.Available = "-4"
	refuseRestore(t, r, a, opts, false, "requires a balance seed check")
	opts.CheckBalanceSeed = engine.CheckBalanceSeed
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceeds(t, r, "desk", []domain.ShortProceeds{{Currency: "EUR", Amount: "2"}})
	row.ShortProceeds = []domain.ShortProceeds{}
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	storetest.CheckProceeds(t, r, "desk", nil)
}

func TestRestoreProceedsSeedRows(t *testing.T) {
	t.Parallel()
	r, a, opts := proceedsRestoreFixture(t, "-1")
	a.Data.Accounts = append(a.Data.Accounts, backup.Account{Code: "second"})
	a.Data.Balances = []backup.Balance{
		{Account: "desk", Asset: "AAPL", Available: "-5", ShortProceeds: storetest.ProceedsPair(),
			RealizedPnl: "9", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx, UpdatedAt: time.Now().UTC()},
		{Account: "second", Asset: "AAPL", Available: "-5", Held: "2", Incoming: "3",
			ShortProceeds: storetest.ProceedsPair(), UpdatedAt: time.Now().UTC()},
	}
	calls := 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		calls++
		if len(rows) != 2 || rows[0].Held != "0" || rows[0].Incoming != "0" || rows[0].RealizedPnl != "" ||
			rows[0].RealizedPnlHaltReason != domain.PnlHaltReasonMissingFx || !slices.Equal(rows[0].ShortProceeds, storetest.ProceedsPair()) {
			t.Fatalf("halted seed %+v", rows)
		}
		if rows[1].Held != "2" || rows[1].Incoming != "3" || !slices.Equal(rows[1].ShortProceeds, storetest.ProceedsPair()) {
			t.Fatalf("short seed %+v", rows[1])
		}
		return engine.CheckBalanceSeed(rows, accounts, assets)
	}
	if _, err := r.RestoreBackup(t.Context(), a, opts); err != nil || calls != 1 {
		t.Fatalf("seed calls=%d: %v", calls, err)
	}
}

// Taking the price from an open position rebuilds the engine after the commit,
// so the protections of a rebuild apply to an online restore before it.
func TestRestoreDroppedAverageGuards(t *testing.T) {
	t.Parallel()
	operator := domain.Caller{Source: domain.SourcePanel, Principal: domain.PrincipalOperator}
	agent := domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator}
	for _, tc := range []struct {
		name, average string
		caller        domain.Caller
		rate, broken  bool
		refusal       string
	}{
		{"untouched balance", "", operator, false, true, `seed balance "desk"/"AAPL"`},
		{"price kept", "2", operator, false, true, ""},
		{"agent with rate limits", "", agent, true, false, "restore clears the average price or P&L halt of an open position with rate limits"},
		{"agent without rate limits", "", agent, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			r, _, opts := proceedsRestoreFixture(t, "-1")
			if err := r.UpsertBalance(ctx, domain.Balance{Account: "desk", Asset: "EUR", Available: "10", AverageEntryPrice: "2"}); err != nil {
				t.Fatal(err)
			}
			opts.Scope = backup.Scope{Sections: []backup.Section{backup.SectionPositions}}
			opts.OnlineCaller = &tc.caller
			a, err := r.ExportBackup(ctx, opts.Scope)
			if err != nil {
				t.Fatal(err)
			}
			a.Data.Balances = slices.DeleteFunc(a.Data.Balances, func(b backup.Balance) bool { return b.Asset != "EUR" })
			a.Data.Balances[0].Available, a.Data.Balances[0].AverageEntryPrice = "5", tc.average
			if tc.rate {
				if err := r.PutRateLimit(ctx, domain.LimitRate{
					Mode: domain.RuleModeReject, Scope: domain.ScopeAccount, Account: "desk", Window: time.Hour, MaxOrders: 1,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.broken {
				storetest.PutProceeds(t, r, "desk", domain.Balance{Available: "0"})
			}
			if tc.refusal != "" {
				refuseRestore(t, r, a, opts, tc.broken, tc.refusal)
				return
			}
			if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRestoreProceedsEmptyFields(t *testing.T) {
	t.Parallel()
	r, a, opts := proceedsRestoreFixture(t, "-1")
	a.Data.Balances = []backup.Balance{{
		Account: "desk", Asset: "AAPL", ShortProceeds: storetest.ProceedsPair(), UpdatedAt: time.Now().UTC(),
	}}
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		if len(rows) != 1 || rows[0].Available != "0" || rows[0].Held != "0" || rows[0].Incoming != "0" {
			t.Fatalf("want three stored zeros, got %+v", rows)
		}
		return engine.CheckBalanceSeed(rows, accounts, assets)
	}
	refuseRestore(t, r, a, opts, true, `seed balance "desk"/"AAPL"`)
}

func TestRestoreProceedsCheckedSet(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r, a, opts := proceedsRestoreFixture(t, "-3")
	opts.Mode = backup.RestoreModeInsertMissing
	cash := backup.Balance{Account: "desk", Asset: "USD", Available: "50", UpdatedAt: time.Now().UTC()}
	a.Data.Balances = append(a.Data.Balances, cash)
	calls := 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		calls++
		if len(rows) != 1 || rows[0].Asset != "USD" || rows[0].Held != "0" || rows[0].Incoming != "0" || len(accounts) != 1 || len(assets) != 1 {
			t.Fatalf("inserted set %+v accounts=%v assets=%v", rows, accounts, assets)
		}
		return engine.CheckBalanceSeed(rows, accounts, assets)
	}
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil || calls != 1 {
		t.Fatalf("insert calls=%d: %v", calls, err)
	}
	opts.Mode = backup.RestoreModeOverwrite
	a.Data.Accounts = append(a.Data.Accounts, backup.Account{Code: "second"})
	second := a.Data.Balances[0]
	second.Account = "second"
	second.ShortProceeds = []domain.ShortProceeds{{Currency: "USD", Amount: "5"}}
	slices.Reverse(a.Data.Balances[0].ShortProceeds)
	a.Data.Balances = []backup.Balance{second, cash, a.Data.Balances[0]}
	calls = 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		calls++
		if len(accounts) != 2 || len(assets) != 3 || len(rows) != 3 || rows[0].Account != "desk" || rows[0].Asset != "AAPL" ||
			!slices.Equal(rows[0].ShortProceeds, storetest.ProceedsPair()) || rows[1].Asset != "USD" {
			t.Fatalf("final set %+v accounts=%v assets=%v", rows, accounts, assets)
		}
		want := domain.Balance{
			Account: "second", Asset: "AAPL", Available: "-3", Held: "0", Incoming: "0", UpdatedAt: second.UpdatedAt,
			ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "5"}},
		}
		if !reflect.DeepEqual(rows[2], want) {
			t.Fatalf("second seed %+v, want %+v", rows[2], want)
		}
		return engine.CheckBalanceSeed(rows, accounts, assets)
	}
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil || calls != 1 {
		t.Fatalf("overwrite calls=%d: %v", calls, err)
	}
	opts.CheckBalanceSeed = engine.CheckBalanceSeed
	a.Data.Balances = a.Data.Balances[:1]
	// An untouched, unseedable parent must survive an unrelated overwrite.
	storetest.PutProceeds(t, r, "desk", domain.Balance{Available: "0"})
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	if b := storetest.CheckProceeds(t, r, "desk", storetest.ProceedsPair()); b.Available != "0" {
		t.Fatalf("untouched balance %+v", b)
	}
	opts.Mode = backup.RestoreModeReplaceAll
	opts.Scope.Sections = []backup.Section{backup.SectionAccountsGroups}
	a.Data.Accounts = a.Data.Accounts[:1]
	opts.CheckBalanceSeed = nil
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := r.GetAccount(ctx, "second"); err != nil || ok {
		t.Fatalf("deleted account ok=%t: %v", ok, err)
	}
	if _, ok, err := r.GetBalance(ctx, "second", "AAPL"); err != nil || ok {
		t.Fatalf("deleted account balance ok=%t: %v", ok, err)
	}
	storetest.CheckProceeds(t, r, "desk", storetest.ProceedsPair())
}

func TestRestoreProceedsRollback(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"second currency", "last balance", "resolver"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			r, a, opts := proceedsRestoreFixture(t, "-3")
			opts.Mode = backup.RestoreModeReplaceAll
			if _, err := r.CreateAccount(ctx, domain.Account{Code: "pruned"}); err != nil {
				t.Fatal(err)
			}
			storetest.PutProceeds(t, r, "pruned", domain.Balance{Available: "-4"})
			if err := r.UpsertBalance(ctx, domain.Balance{Account: "desk", Asset: "USD", Available: "1"}); err != nil {
				t.Fatal(err)
			}
			a.Data.Accounts[0].Title = "replacement"
			a.Data.Assets[0].Title = "new title"
			a.Data.Balances[0].ShortProceeds[0].Amount = "9"
			db := r.rawDB()
			switch stage {
			case "second currency":
				if _, err := db.ExecContext(ctx, `CREATE TRIGGER refuse_second BEFORE INSERT ON balance_short_proceeds
WHEN NEW.currency_asset_id = (SELECT id FROM asset WHERE code='USD')
 AND EXISTS (SELECT 1 FROM balance_short_proceeds WHERE account_id=NEW.account_id AND amount='9')
 BEGIN SELECT RAISE(ABORT, 'second currency'); END`); err != nil {
					t.Fatal(err)
				}
				refuseRestore(t, r, a, opts, false, "second currency")
			case "last balance":
				last := a.Data.Balances[0]
				last.Account, last.Available = "z", "0"
				a.Data.Accounts = append(a.Data.Accounts, backup.Account{Code: last.Account.String()})
				a.Data.Balances = append(a.Data.Balances, last)
				refuseRestore(t, r, a, opts, true, `"z"/"AAPL": adjustment 0 (EUR)`)
			case "resolver":
				if _, err := db.ExecContext(ctx, `INSERT INTO asset(id,code) VALUES(0,'broken')`); err != nil {
					t.Fatal(err)
				}
				a.Data.Balances[0].Asset = "broken"
				refuseRestore(t, r, a, opts, false, "engine id")
			}
		})
	}
}

func TestRestoreProceedsLarge(t *testing.T) {
	t.Parallel()
	r, a, opts := proceedsRestoreFixture(t, "-3")
	for i := range 1001 {
		code := fmt.Sprintf("asset%d", i)
		a.Data.Assets = append(a.Data.Assets, backup.Asset{Code: code})
		row := a.Data.Balances[0]
		row.Asset = code
		a.Data.Balances = append(a.Data.Balances, row)
	}
	checked := 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		checked = len(rows)
		return engine.CheckBalanceSeed(rows, accounts, assets)
	}
	if _, err := r.RestoreBackup(t.Context(), a, opts); err != nil || checked != 1002 {
		t.Fatalf("checked %d balances: %v", checked, err)
	}
}

func TestRestoreProceedsStatusOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, r := newRealmStore(t, domain.DefaultRealm)
	if _, err := r.CreateAccount(ctx, domain.Account{Code: "empty"}); err != nil {
		t.Fatal(err)
	}
	opts := backup.RestoreOptions{Scope: backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups}}, Mode: backup.RestoreModeOverwrite}
	a, err := r.ExportBackup(ctx, opts.Scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, archived := range []bool{true, false} {
		a.Data.Accounts[0].Archived = archived
		opts.CheckBalanceSeed = nil
		refuseRestore(t, r.(*realmStore), a, opts, false, "requires a balance seed check")
		opts.CheckBalanceSeed = func([]domain.Balance, []domain.Account, []domain.Asset) error {
			t.Fatal("checked empty balance set")
			return nil
		}
		if _, err := r.RestoreBackup(ctx, a, opts); err != nil {
			t.Fatal(err)
		}
	}
}
