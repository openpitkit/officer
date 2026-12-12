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
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/internal/store/storetest"
)

func (h *proceedsOracle) checkLivePnl(pnl string) {
	t := h.t
	t.Helper()
	ctx := systemCtx()
	// The SDK reports realized P&L only on assignment. Reapplying the
	// expected amount must leave it unchanged, including zero after deletion.
	if pnl == "" {
		pnl = "0"
	}
	ops, err := h.live.AccountAdjustmentModels([]domain.AdjustmentRequest{{Asset: "X", RealizedPnl: pnl}})
	must(t, "build A/X P&L probe", err)
	batch, err := h.live.AsyncEngine().ApplyAccountAdjustment(ctx, h.ids.accounts["A"], ops).Await(ctx)
	if err != nil || batch.BatchError.IsSet() || len(batch.Outcomes) != 1 || len(batch.AccountBlocks) != 0 {
		t.Fatalf("live A/X P&L probe %+v err=%v", batch, err)
	}
	if m := h.ids.decodeRows(t, "A", batch.Outcomes, nil).fields["X/pnl"]; m != (movement{"0", pnl}) {
		t.Fatalf("live A/X P&L %+v, want zero delta at %s", m, pnl)
	}
}

func TestOnlineProceedsPublication(t *testing.T) {
	t.Parallel()
	h := newProceedsOracle(t, false, false, nil)
	ctx, caller := systemCtx(), auth.SystemCaller()
	h.quotes()
	h.sell("A", "X", "USD", "10", "100")
	h.sell("B", "X", "USD", "2", "75")
	neighbor := func(got map[string]string) {
		t.Helper()
		b, ok, err := h.r.GetBalance(ctx, "B", "X")
		if err != nil || !ok || b.RealizedPnlHaltReason != "" || b.Available != "-2" || b.AverageEntryPrice != "75" ||
			got["B/X/average"] != "75" || got["B/X/USD"] != "150" {
			t.Fatalf("neighbor position %+v live=%v err=%v", b, got, err)
		}
	}
	neighbor(h.read(h.live, h.ids))
	scope := backup.Scope{Sections: []backup.Section{backup.SectionPositions}, Positions: backup.EntitySelector{Accounts: []string{"A"}}}
	a, err := h.r.ExportBackup(ctx, scope)
	must(t, "export", err)
	index := slices.IndexFunc(a.Data.Balances, func(b backup.Balance) bool { return b.Asset == "X" })
	if index < 0 {
		t.Fatal("missing short")
	}
	b := a.Data.Balances[index]
	a.Data.Balances = []backup.Balance{b}
	type parent struct{ available, average, pnl string }
	absent := parent{}
	short := parent{"-10", "100", ""}
	half := parent{"-5", "100", ""}
	restore := func(mode backup.RestoreMode, restart bool, usd, eur string, expected parent) {
		t.Helper()
		old, dispatcher := h.live, h.live.AsyncEngine()
		result, _, err := h.n.RestoreBackup(ctx, node.NewMutationKey(), a, backup.RestoreOptions{Scope: scope, Mode: mode}, caller)
		if err != nil || result.RestartRequired != restart || (old != h.live) != restart || (dispatcher != h.live.AsyncEngine()) != restart {
			t.Fatalf("restore %s restart=%t got %+v err=%v", mode, restart, result, err)
		}
		if restart {
			h.resolve()
			h.quotes()
		}
		got := h.read(h.live, h.ids)
		row, found, err := h.r.GetBalance(ctx, "A", "X")
		must(t, "read restored A/X", err)
		if found != (expected != absent) {
			t.Fatalf("stored A/X present=%t, want %t", found, expected != absent)
		}
		if found && (row.Available != expected.available || row.Held != "0" || row.Incoming != "0" ||
			row.AverageEntryPrice != expected.average || row.RealizedPnl != expected.pnl || row.RealizedPnlHaltReason != "") {
			t.Fatalf("stored A/X %+v, want %+v", row, expected)
		}
		if expected == absent {
			expected.available = "0"
		}
		if got["A/X/available"] != expected.available || got["A/X/held"] != "0" || got["A/X/incoming"] != "0" ||
			got["A/X/average"] != expected.average {
			t.Fatalf("live A/X %v, want %+v", got, expected)
		}
		h.checkLivePnl(expected.pnl)
		want := map[bucketKey]string{{"B", "X", "USD"}: "150"}
		for c, value := range map[string]string{"USD": usd, "EUR": eur, "GBP": "0"} {
			if value != "0" {
				want[bucketKey{"A", "X", c}] = value
			}
			if got["A/X/"+c] != value {
				t.Fatalf("live %s want %s got %v", c, value, got)
			}
		}
		if diff := differences(want, h.physical()); len(diff) != 0 {
			t.Fatalf("stored proceeds %v", diff)
		}
		neighbor(got)
	}
	const overwrite = backup.RestoreModeOverwrite
	b.ShortProceeds = []domain.ShortProceeds{{Currency: "USD", Amount: "1200"}}
	a.Data.Balances[0] = b
	restore(backup.RestoreModeInsertMissing, false, "1000", "0", short)
	restore(overwrite, true, "1200", "0", short)
	restore(overwrite, false, "1200", "0", short)
	o := h.order("A", "X", "USD", domain.OrderSideBuy, "5", "100")
	h.live.expect(t, o.ExternalID, "5")
	out, _, err := h.n.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
	got := h.read(h.live, h.ids)
	if err != nil || out.Status != domain.OrderStatusFilled || got["A/X/USD"] != "600" || got["A/USD/available"] != "100" {
		t.Fatalf("half cover %+v %v live=%v", out, err, got)
	}
	b.Available = "-5"
	b.ShortProceeds = []domain.ShortProceeds{{Currency: "USD", Amount: "5"}}
	a.Data.Balances[0] = b
	restore(overwrite, true, "5", "0", half)
	b.ShortProceeds[0].Currency = "EUR"
	restore(overwrite, true, "0", "5", half)
	const shifted = "5.0000000000000000000000000001"
	b.ShortProceeds[0].Amount = shifted
	restore(overwrite, true, "0", shifted, half)
	b.ShortProceeds = []domain.ShortProceeds{{Currency: "EUR", Amount: "5"}, {Currency: "USD", Amount: "2"}}
	a.Data.Balances[0] = b
	restore(overwrite, true, "2", "5", half)
	slices.Reverse(b.ShortProceeds)
	b.ShortProceeds[1].Amount = "5.00"
	restore(overwrite, false, "2", "5", half)
	b.ShortProceeds[0].Amount, b.ShortProceeds[1].Amount = "5", "2"
	restore(overwrite, true, "5", "2", half)
	a.Data.Balances[0].RealizedPnl = "1"
	restore(overwrite, false, "5", "2", parent{"-5", "100", "1"})
	a.Data.Balances[0].ShortProceeds = nil
	restore(overwrite, true, "0", "0", parent{"-5", "100", "1"})
	for _, tc := range []struct {
		qty  string
		want parent
	}{
		{"0", parent{"0", "", ""}},
		{"3", parent{"3", "", ""}},
	} {
		a.Data.Balances[0] = b
		restore(overwrite, true, "5", "2", half)
		a.Data.Balances[0] = backup.Balance{Account: "A", Asset: "X", Available: tc.qty, UpdatedAt: b.UpdatedAt}
		restore(overwrite, true, "0", "0", tc.want)
	}
	a.Data.Balances = nil
	restore(backup.RestoreModeReplaceAll, false, "0", "0", absent)
	a.Data.Balances = []backup.Balance{{Account: "A", Asset: "X", Available: "1", UpdatedAt: b.UpdatedAt}}
	restore(overwrite, false, "0", "0", parent{"1", "", ""})
	a.Data.Balances = nil
	restore(backup.RestoreModeReplaceAll, false, "0", "0", absent)
	a.Data.Balances = []backup.Balance{b}
	restore(overwrite, true, "5", "2", half)
	a.Data.Balances = nil
	restore(backup.RestoreModeReplaceAll, true, "0", "0", absent)
	scope = backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups}}
	a, err = h.r.ExportBackup(ctx, scope)
	must(t, "export accounts", err)
	a.Data.Accounts = slices.DeleteFunc(a.Data.Accounts, func(a backup.Account) bool { return a.Code == "A" })
	old := h.live
	result, _, err := h.n.RestoreBackup(ctx, node.NewMutationKey(), a, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeReplaceAll}, caller)
	if err != nil || !result.RestartRequired || old == h.live {
		t.Fatalf("delete active account: %+v %v", result, err)
	}
}

func seedProceedsRestoreStore(t *testing.T, path string) {
	t.Helper()
	ctx := systemCtx()
	st := openLocalNodeStore(t, path)
	defer func() { must(t, "close restore fixture", st.Close()) }()
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	must(t, "realm", err)
	refusedProceeds(t, r, "-1")
	_, err = r.CreateAccount(ctx, domain.Account{Code: "third"})
	must(t, "third", err)
}

func TestOnlineProceedsTransaction(t *testing.T) {
	t.Parallel()
	// Copy the closed database so each node owns its writes and rate windows.
	base := filepath.Join(t.TempDir(), "base.db")
	seedProceedsRestoreStore(t, base)
	fixture, err := os.ReadFile(base)
	must(t, "read restore fixture", err)
	for _, scenario := range []string{"both", "before", "after", "neither", "archived rate", "equal", "archived", "skip", "operator", "invalid", "delete invalid", "fatal", "prune"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx, caller := systemCtx(), auth.SystemCaller()
			path := filepath.Join(t.TempDir(), "restore.db")
			must(t, "copy restore fixture", os.WriteFile(path, fixture, 0o600))
			st := openLocalNodeStore(t, path)
			r, err := st.ForRealm(ctx, domain.DefaultRealm)
			must(t, "realm", err)
			if scenario == "archived" {
				must(t, "archive desk", r.SetAccountArchived(ctx, "desk", true, nil))
			}
			rate := domain.LimitRate{Mode: domain.RuleModeReject, Scope: domain.ScopeAccount, Account: "other", Window: time.Hour, MaxOrders: 1}
			hasRate := scenario != "after" && scenario != "neither" && scenario != "fatal"
			if hasRate {
				must(t, "rate", r.PutRateLimit(ctx, rate))
			}
			if scenario == "archived rate" {
				must(t, "archive other", r.SetAccountArchived(ctx, "other", true, nil))
			}
			var live fw.Engine
			var fatal error
			fail := false
			build := func(s fw.Snapshot) (fw.Engine, error) {
				if fail {
					return nil, errors.New("injected build failure")
				}
				e, err := engine.NewOpenPitEngineBuildFunc()(s)
				live = e
				return e, err
			}
			var calls [][]string
			check := func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
				var keys []string
				for _, b := range rows {
					keys = append(keys, b.Account.String()+"/"+b.Asset)
				}
				calls = append(calls, keys)
				return engine.CheckBalanceSeed(rows, accounts, assets)
			}
			onFatal := unexpectedFatalShutdown(t)
			if scenario == "fatal" {
				onFatal = func(err error) { fatal = err }
			}
			n, _, err := node.NewLocalNode(ctx, domain.DefaultRealm, st, build, onFatal, node.WithBalanceSeedCheck(check))
			must(t, "start", err)
			t.Cleanup(func() { _ = n.Close() })
			_, setSpotFundsLimitModeErr := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller)
			must(t, "track", setSpotFundsLimitModeErr)
			probe := func(id string, accepted bool) {
				t.Helper()
				o := domain.Order{Account: "other", ExternalID: domain.ExternalID(id), BaseAsset: "AAPL", QuoteAsset: "USD",
					Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "10"}
				out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
				if err != nil || accepted && out.Status != domain.OrderStatusFilled || !accepted && (len(out.Rejects) != 1 || out.Rejects[0].Code != "rate_limit_exceeded") {
					t.Fatalf("rate probe %s accept=%t: %+v %v", id, accepted, out, err)
				}
			}
			used := hasRate && scenario != "archived rate"
			if used {
				probe("first", true)
			}
			old := live
			agent := domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator}
			opts := backup.RestoreOptions{Scope: backup.Scope{Sections: []backup.Section{backup.SectionPositions},
				Positions: backup.EntitySelector{Accounts: []string{"desk"}}}, Mode: backup.RestoreModeOverwrite}
			if scenario == "before" || scenario == "after" {
				opts.Scope.Sections = append(opts.Scope.Sections, backup.SectionRiskLimits)
				opts.Mode = backup.RestoreModeReplaceAll
			}
			a, err := r.ExportBackup(ctx, opts.Scope)
			must(t, "export", err)
			a.Data.Balances[0].ShortProceeds[0].Amount = "200"
			var db *sql.DB
			switch scenario {
			case "before", "both", "archived rate", "prune", "invalid", "delete invalid":
				db, err = sql.Open("sqlite", path)
				must(t, "open", err)
				t.Cleanup(func() { must(t, "close", db.Close()) })
			}
			switch scenario {
			case "equal":
				a.Data.Balances[0].ShortProceeds[0].Amount = "100.00"
			case "skip":
				opts.Mode = backup.RestoreModeInsertMissing
			case "before":
				a.Data.RateLimits = nil
			case "after":
				a.Data.RateLimits = []domain.LimitRate{rate}
			case "invalid", "delete invalid":
				agent = caller
				must(t, "third balance", r.UpsertBalance(ctx, domain.Balance{Account: "third", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0",
					ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "3"}}}))
				_, err = db.ExecContext(ctx, `UPDATE balance SET available='0' WHERE account_id=(SELECT id FROM account WHERE code='third')`)
				must(t, "invalid position", err)
				if scenario == "delete invalid" {
					opts.Mode, a.Data.Balances = backup.RestoreModeReplaceAll, nil
				}
			case "fatal":
				fail = true
			case "operator":
				agent = caller
			case "prune":
				opts.Scope = backup.Scope{Sections: []backup.Section{backup.SectionAuditLog}}
				opts.Mode, opts.OnlineCaller, opts.CheckBalanceSeed = backup.RestoreModeReplaceAll, &agent, check
				a.Manifest.Sections = opts.Scope.Sections
				a.Data.Accounts = slices.DeleteFunc(a.Data.Accounts, func(a backup.Account) bool { return a.Code == "desk" })
			}
			var beforeRows map[string][][]any
			var beforeLive map[string]string
			var ids proceedsIDs
			h := proceedsOracle{t: t, positions: []string{"AAPL"}, currencies: []string{"USD"}}
			if db != nil {
				accounts := []domain.AccountID{"desk", "third"}
				if scenario != "archived rate" {
					accounts = append(accounts, "other")
				}
				ids = resolveProceedsIDs(t, live, slices.Concat(h.positions, h.currencies), accounts)
				beforeLive = h.read(live, ids)
				if beforeLive["desk/AAPL/USD"] != "100" {
					t.Fatalf("missing live proceeds: %v", beforeLive)
				}
				beforeRows = storetest.RestoreDatabaseRows(t, db)
			}
			var result backup.RestoreSummary
			if scenario == "prune" {
				result, err = r.RestoreBackup(ctx, a, opts)
			} else {
				result, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), a, opts, agent)
			}
			want := "100"
			switch scenario {
			case "before", "both", "archived rate", "prune":
				if !errors.Is(err, domain.ErrLoosening) || !strings.Contains(err.Error(), "restore changes short-sale proceeds with rate limits") || len(calls) != 0 {
					t.Fatalf("tighten refusal err=%v calls=%v", err, calls)
				}
			case "invalid", "delete invalid":
				if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), `seed balance "third"/"AAPL": adjustment 0 (USD)`) || len(calls) != 1 {
					t.Fatalf("isolated seed refusal err=%v calls=%v", err, calls)
				}
			case "fatal":
				want = "200"
				if fatal == nil || err == nil || !strings.Contains(fatal.Error(), "injected build failure") || result.RestartRequired {
					t.Fatalf("expected fatal, got %v %v %+v", fatal, err, result)
				}
			case "equal", "archived", "skip":
				expected := [][]string{{"desk/AAPL"}}
				switch scenario {
				case "skip":
					expected = nil
				case "archived":
					want = "200"
				case "equal":
					want = "100.00"
				}
				if err != nil || !reflect.DeepEqual(calls, expected) {
					t.Fatalf("unchanged active set: calls=%v err=%v", calls, err)
				}
			case "operator", "after", "neither":
				want = "200"
				if err != nil || !result.RestartRequired || old == live || len(calls) != 1 {
					t.Fatalf("allowed restore %+v calls=%v err=%v", result, calls, err)
				}
			}
			if scenario != "operator" && scenario != "after" && scenario != "neither" && (result.RestartRequired || old != live) {
				t.Fatal("unexpected restart")
			}
			if db != nil {
				if !reflect.DeepEqual(beforeRows, storetest.RestoreDatabaseRows(t, db)) {
					t.Fatal("refusal changed database rows")
				}
				if got := h.read(live, ids); !maps.Equal(beforeLive, got) {
					t.Fatalf("refusal changed live balances: %v", differences(beforeLive, got))
				}
			}
			b, ok, err := r.GetBalance(ctx, "desk", "AAPL")
			if err != nil || !ok || !slices.Equal(b.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: want}}) {
				t.Fatalf("stored desk want %s got %+v %v", want, b, err)
			}
			if used {
				probe("second", scenario == "operator")
			}
			if scenario == "archived" {
				opts.Scope = backup.Scope{Sections: []backup.Section{backup.SectionAccountsGroups}}
				a, err = r.ExportBackup(ctx, opts.Scope)
				must(t, "export archived", err)
				for i := range a.Data.Accounts {
					a.Data.Accounts[i].Archived = false
				}
				result, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), a, opts, caller)
				if err != nil || !result.RestartRequired || live == old {
					t.Fatalf("reactivation %+v %v", result, err)
				}
				ids = resolveProceedsIDs(t, live, []string{"AAPL", "USD"}, []domain.AccountID{"desk"})
				if got := h.read(live, ids); got["desk/AAPL/USD"] != "200" {
					t.Fatalf("reactivated live desk want USD 200: %v", got)
				}
				b, ok, err = r.GetBalance(ctx, "desk", "AAPL")
				if err != nil || !ok || !slices.Equal(b.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: "200"}}) {
					t.Fatalf("reactivated store want USD 200: %+v %v", b, err)
				}
			}
		})
	}
}

func TestOnlineProceedsSeedUnion(t *testing.T) {
	t.Parallel()
	ctx, caller := systemCtx(), auth.SystemCaller()
	st := openLocalNodeStore(t, filepath.Join(t.TempDir(), "union.db"))
	t.Cleanup(func() { _ = st.Close() })
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	must(t, "realm", err)
	refusedProceeds(t, r, "-1")
	opts := backup.RestoreOptions{Scope: backup.Scope{Sections: []backup.Section{backup.SectionPositions}},
		Mode: backup.RestoreModeReplaceAll, OnlineCaller: &caller}
	a, err := r.ExportBackup(ctx, opts.Scope)
	must(t, "export", err)
	row := a.Data.Balances[0]
	a.Data.Balances = nil
	opts.CheckBalanceSeed = func([]domain.Balance, []domain.Account, []domain.Asset) error {
		t.Fatal("empty union checked")
		return nil
	}
	_, err = r.RestoreBackup(ctx, a, opts)
	must(t, "delete last", err)
	if _, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || ok {
		t.Fatalf("last balance still present=%t err=%v", ok, err)
	}
	for _, id := range []domain.AccountID{"archived", "reactivate", "written"} {
		_, err := r.CreateAccount(ctx, domain.Account{Code: id})
		must(t, "create", err)
		if id != "written" {
			must(t, "archive", r.SetAccountArchived(ctx, id, true, nil))
		}
	}
	cashTime := time.Now().UTC()
	for _, id := range []domain.AccountID{"other", "reactivate"} {
		must(t, "cash", r.UpsertBalance(ctx, domain.Balance{Account: id, Asset: "USD", Available: "9", UpdatedAt: cashTime}))
	}
	must(t, "short", r.UpsertBalance(ctx, domain.Balance{Account: "desk", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0", ShortProceeds: row.ShortProceeds}))
	opts.Scope.Positions.Accounts = []string{"desk", "archived", "written"}
	a, err = r.ExportBackup(ctx, opts.Scope)
	must(t, "export mixed", err)
	opts.CheckBalanceSeed = nil
	a.Data.Balances = nil
	_, err = r.RestoreBackup(ctx, a, opts)
	if err == nil || !strings.Contains(err.Error(), "requires a balance seed check") || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("missing union check: %v", err)
	}
	for i := range a.Data.Accounts {
		if a.Data.Accounts[i].Code == "reactivate" {
			a.Data.Accounts[i].Archived = false
		}
	}
	for _, id := range []domain.AccountID{"written", "archived"} {
		row.Account = id
		a.Data.Balances = append(a.Data.Balances, row)
	}
	var wantAccounts []domain.Account
	for _, id := range []domain.AccountID{"archived", "other", "reactivate", "written"} {
		account, ok, err := r.GetAccount(ctx, id)
		if err != nil || !ok {
			t.Fatalf("account %s: %v", id, err)
		}
		wantAccounts = append(wantAccounts, domain.Account{Code: id, EngineAccountID: account.EngineAccountID})
	}
	var wantAssets []domain.Asset
	for _, code := range []string{"AAPL", "USD"} {
		asset, ok, err := r.GetAsset(ctx, code)
		if err != nil || !ok {
			t.Fatalf("asset %s: %v", code, err)
		}
		wantAssets = append(wantAssets, domain.Asset{Code: code, EngineAssetID: asset.EngineAssetID})
	}
	wantRows := []domain.Balance{
		{Account: "archived", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0", UpdatedAt: row.UpdatedAt,
			ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "100"}}},
		{Account: "other", Asset: "USD", Available: "9", Held: "0", Incoming: "0", UpdatedAt: cashTime},
		{Account: "reactivate", Asset: "USD", Available: "9", Held: "0", Incoming: "0", UpdatedAt: cashTime},
		{Account: "written", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0", UpdatedAt: row.UpdatedAt,
			ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "100"}}},
	}
	calls := 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		calls++
		if !reflect.DeepEqual(rows, wantRows) || !reflect.DeepEqual(accounts, wantAccounts) || !reflect.DeepEqual(assets, wantAssets) {
			t.Fatalf("seed union %+v accounts=%v assets=%v", rows, accounts, assets)
		}
		return engine.CheckBalanceSeed(rows, accounts, assets)
	}
	if _, err := r.RestoreBackup(ctx, a, opts); err != nil || calls != 1 {
		t.Fatalf("mixed calls=%d err=%v", calls, err)
	}
	if _, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || ok {
		t.Fatalf("deleted parent ok=%t err=%v", ok, err)
	}
}
