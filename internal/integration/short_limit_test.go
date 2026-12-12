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
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fw "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/storetest"
)

func ceilings(account domain.AccountID, asset, maxPosition, maxShort string) domain.LimitPosition {
	return domain.LimitPosition{
		Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset, Account: account, Asset: asset,
		MaxPosition: maxPosition, MaxShort: maxShort,
	}
}

// refusingEngine applies a policy change to the real engine and then reports
// the armed failure: the engine has changed, its caller must undo it.
type refusingEngine struct {
	*proceedsEngine
	failure *error
}

func (e refusingEngine) ConfigurePolicy(ctx context.Context, policy string, limits fw.LimitSet) (fw.PolicyConfigurationResult, error) {
	result, err := e.proceedsEngine.ConfigurePolicy(ctx, policy, limits)
	return result, errors.Join(err, *e.failure)
}

// shortLimitNode runs in enforce mode over desk and other, each with 10000 USD
// and no other position.
type shortLimitNode struct {
	t       *testing.T
	n       node.Node
	r       store.RealmStore
	db      *sql.DB
	live    fw.Engine
	failure error
	fatal   error
}

var agentCaller = domain.Caller{Source: domain.SourceMCP, Principal: domain.PrincipalOperator}

func newShortLimitNode(t *testing.T, limits ...domain.LimitPosition) *shortLimitNode {
	t.Helper()
	h := &shortLimitNode{t: t}
	ctx := systemCtx()
	path := filepath.Join(t.TempDir(), "limits.db")
	st := openLocalNodeStore(t, path)
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	must(t, "realm", err)
	for _, code := range []string{"USD", "AAPL", "MSFT"} {
		_, err := r.CreateAsset(ctx, domain.Asset{Code: code})
		must(t, "create asset", err)
	}
	for _, code := range []domain.AccountID{"desk", "other"} {
		_, err := r.CreateAccount(ctx, domain.Account{Code: code})
		must(t, "create account", err)
		must(t, "fund account", r.UpsertBalance(ctx, domain.Balance{Account: code, Asset: "USD", Available: "10000"}))
	}
	for _, limit := range limits {
		must(t, "seed limit", r.PutPositionLimit(ctx, limit))
	}
	build := func(s fw.Snapshot) (fw.Engine, error) {
		e, err := engine.NewOpenPitEngineBuildFunc()(s)
		if err != nil {
			return nil, err
		}
		h.live = refusingEngine{observeProceeds(e), &h.failure}
		return h.live, nil
	}
	h.n, h.r = startLocalNode(t, st, build, func(err error) { h.fatal = err })
	h.db, err = sql.Open("sqlite", path)
	must(t, "open database", err)
	t.Cleanup(func() { must(t, "close database", h.db.Close()) })
	return h
}

func (h *shortLimitNode) requireRows(want ...domain.LimitPosition) {
	h.t.Helper()
	got, err := h.r.ListPositionLimits(systemCtx(), "")
	must(h.t, "list position limits", err)
	if len(got) != len(want) || len(want) != 0 && !reflect.DeepEqual(got, want) {
		h.t.Fatalf("stored %+v, want %+v", got, want)
	}
}

// requireOrder dry-runs an order and requires its only reject, or none.
func (h *shortLimitNode) requireOrder(account domain.AccountID, side domain.OrderSide, quantity, code string) {
	h.t.Helper()
	out, err := h.n.CheckOrder(systemCtx(), domain.OrderProbe{
		Account: account, BaseAsset: "AAPL", QuoteAsset: "USD", Side: side,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: quantity, Price: "1",
	})
	must(h.t, "check order", err)
	if out.Passed != (code == "") || code == "" && len(out.Rejects) != 0 ||
		code != "" && (len(out.Rejects) != 1 || out.Rejects[0].Code != code) {
		h.t.Fatalf("%s %s %s: %+v, want %q", account, side, quantity, out, code)
	}
}

func (h *shortLimitNode) requireSale(account domain.AccountID, quantity, code string) {
	h.t.Helper()
	h.requireOrder(account, domain.OrderSideSell, quantity, code)
}

// beyond is the first quantity past a stored ceiling.
func beyond(ceiling string) string {
	return decimal.RequireFromString(ceiling).Add(decimal.New(1, -8)).String()
}

// requireDepth requires sales down to exactly depth and no further.
func (h *shortLimitNode) requireDepth(account domain.AccountID, depth string) {
	h.t.Helper()
	if depth != "0" {
		h.requireSale(account, depth, "")
	}
	h.requireSale(account, beyond(depth), domain.RejectCodePositionLimitExceeded)
}

// requireLimit requires the engine to hold desk to the one barrier of set, or
// to none: funded buys pass up to exactly MaxPosition and no further, sales
// down to exactly the smaller ceiling and no further, and without S no sale
// passes.
func (h *shortLimitNode) requireLimit(set []domain.LimitPosition) {
	h.t.Helper()
	var limit domain.LimitPosition
	if len(set) != 0 {
		limit = set[0]
	}
	if limit.MaxPosition == "" {
		h.requireOrder("desk", domain.OrderSideBuy, "100", "")
	} else {
		h.requireOrder("desk", domain.OrderSideBuy, limit.MaxPosition, "")
		h.requireOrder("desk", domain.OrderSideBuy, beyond(limit.MaxPosition), domain.RejectCodePositionLimitExceeded)
	}
	if limit.MaxShort == "" {
		h.requireSale("desk", "1", domain.RejectCodeInsufficientFunds)
		return
	}
	depth := limit.MaxShort
	if limit.MaxPosition != "" && decimal.RequireFromString(limit.MaxPosition).LessThan(decimal.RequireFromString(depth)) {
		depth = limit.MaxPosition
	}
	h.requireDepth("desk", depth)
}

func (h *shortLimitNode) export(sections ...backup.Section) (backup.Archive, backup.RestoreOptions) {
	h.t.Helper()
	opts := backup.RestoreOptions{Scope: backup.Scope{Sections: sections}, Mode: backup.RestoreModeOverwrite}
	a, err := h.r.ExportBackup(systemCtx(), opts.Scope)
	must(h.t, "export", err)
	return a, opts
}

func (h *shortLimitNode) restore(a backup.Archive, opts backup.RestoreOptions, caller domain.Caller) error {
	_, _, err := h.n.RestoreBackup(systemCtx(), node.NewMutationKey(), a, opts, caller)
	return err
}

// The engine applied the change before it failed. The store is back to the
// previous limit, so the engine must be too, with no other rebuild.
func TestShortLimitConfigureFailure(t *testing.T) {
	t.Parallel()
	ctx, caller := systemCtx(), auth.SystemCaller()
	before := ceilings("desk", "AAPL", "", "5")
	h := newShortLimitNode(t, before)
	h.requireDepth("desk", "5")
	old, rows := h.live, storetest.RestoreDatabaseRows(t, h.db)
	h.failure = errors.New("configure failed after the change")
	_, sink, err := h.n.PutPositionLimit(ctx, node.NewMutationKey(), ceilings("desk", "AAPL", "", "10"), domain.LimitWriteChange,
		domain.MissingAccountReject, caller, domain.MissingAssetReject)
	if !errors.Is(err, h.failure) || h.fatal != nil {
		t.Fatalf("change = %v, fatal %v", err, h.fatal)
	}
	if h.live == old || old.Running() || sink != h.live.MarketDataSink() || h.n.CurrentMarketDataSink() != h.live.MarketDataSink() {
		t.Fatal("the changed engine is still published")
	}
	h.requireRows(before)
	// Writing the previous barrier back gives its row a new id.
	delete(rows, "sqlite_sequence")
	delete(rows, "limit_position")
	after := storetest.RestoreDatabaseRows(t, h.db)
	for table, want := range rows {
		if got := after[table]; !reflect.DeepEqual(got, want) {
			t.Fatalf("the refused change left %s %v, want %v", table, got, want)
		}
	}
	h.requireDepth("desk", "5")
}

// The next order after an online restore follows the restored ceilings.
func TestShortLimitRestoreOnline(t *testing.T) {
	t.Parallel()
	caller := auth.SystemCaller()
	h := newShortLimitNode(t)
	noFunds := func() { t.Helper(); h.requireSale("desk", "1", domain.RejectCodeInsufficientFunds) }
	noFunds()
	a, opts := h.export(backup.SectionRiskLimits)
	restore := func(mode backup.RestoreMode, limits ...domain.LimitPosition) {
		t.Helper()
		a.Data.PositionLimits, opts.Mode = limits, mode
		old := h.live
		must(t, "restore", h.restore(a, opts, caller))
		if old != h.live {
			t.Fatal("position limits replaced the engine")
		}
	}
	other := ceilings("other", "AAPL", "", "2")
	restore(backup.RestoreModeOverwrite, ceilings("desk", "AAPL", "", "10"), other)
	h.requireDepth("desk", "10")
	h.requireDepth("other", "2")
	restore(backup.RestoreModeInsertMissing, ceilings("desk", "AAPL", "", "4"))
	h.requireDepth("desk", "10")
	restore(backup.RestoreModeOverwrite, ceilings("desk", "AAPL", "7", "10"))
	h.requireDepth("desk", "7")
	h.requireRows(ceilings("desk", "AAPL", "7", "10"), other)
	restore(backup.RestoreModeOverwrite, ceilings("desk", "AAPL", "", "12"))
	h.requireDepth("desk", "12")
	// A row without the member removes the stored S.
	restore(backup.RestoreModeOverwrite, ceilings("desk", "AAPL", "20", ""))
	noFunds()
	h.requireRows(ceilings("desk", "AAPL", "20", ""), other)
	restore(backup.RestoreModeOverwrite, ceilings("desk", "AAPL", "", "3"))
	opts.Scope.Accounts = backup.EntitySelector{Accounts: []string{"other"}}
	restore(backup.RestoreModeOverwrite, ceilings("desk", "AAPL", "", "9"), ceilings("other", "AAPL", "", "6"))
	h.requireDepth("desk", "3")
	h.requireDepth("other", "6")
	opts.Scope.Accounts = backup.EntitySelector{}
	restore(backup.RestoreModeReplaceAll)
	noFunds()
	h.requireRows()
}

func TestShortLimitArchivedAccount(t *testing.T) {
	t.Parallel()
	ctx, caller := systemCtx(), auth.SystemCaller()
	h := newShortLimitNode(t, ceilings("desk", "AAPL", "", "10"))
	archive := func(archived bool) {
		t.Helper()
		_, _, err := h.n.SetAccountArchived(ctx, node.NewMutationKey(), "desk", node.AccountStatusChange{Archived: archived}, caller)
		must(t, fmt.Sprintf("archived=%t", archived), err)
	}
	h.requireDepth("desk", "10")
	archive(true)
	h.requireRows(ceilings("desk", "AAPL", "", "10"))
	archive(false)
	h.requireDepth("desk", "10")
	archive(true)
	a, opts := h.export(backup.SectionRiskLimits)
	a.Data.PositionLimits = []domain.LimitPosition{ceilings("desk", "AAPL", "", "4")}
	must(t, "restore S of an archived account", h.restore(a, opts, caller))
	h.requireRows(ceilings("desk", "AAPL", "", "4"))
	archive(false)
	h.requireDepth("desk", "4")
	archive(true)
	a.Data.PositionLimits, opts.Mode = nil, backup.RestoreModeReplaceAll
	must(t, "remove S of an archived account", h.restore(a, opts, caller))
	h.requireRows()
	archive(false)
	h.requireSale("desk", "1", domain.RejectCodeInsufficientFunds)
}

func TestShortLimitTightenOnlyRestore(t *testing.T) {
	t.Parallel()
	const overwrite, replaceAll = backup.RestoreModeOverwrite, backup.RestoreModeReplaceAll
	type limits = []domain.LimitPosition
	rows := func(l ...domain.LimitPosition) limits { return l }
	desk := func(maxPosition, maxShort string) domain.LimitPosition {
		return ceilings("desk", "AAPL", maxPosition, maxShort)
	}
	// Risk limits always travel with their accounts.
	accounts := []backup.Section{backup.SectionAccountsGroups}
	risk := []backup.Section{backup.SectionAccountsGroups, backup.SectionRiskLimits}
	for _, tc := range []struct {
		name            string
		before, archive limits
		mode            backup.RestoreMode
		// sections is the whole restored scope, normalized.
		sections []backup.Section
		edit     func(*backup.Data)
		// after is the stored set of an accepted restore, nil for a refusal, and
		// rates the stored rate limits beside it.
		after limits
		rates []domain.LimitRate
	}{
		{name: "add S to a barrier", before: rows(desk("9", "")), archive: rows(desk("9", "3")), mode: overwrite, sections: risk},
		{name: "add S at a new key", archive: rows(desk("", "0")), mode: overwrite, sections: risk},
		{name: "raise S", before: rows(desk("", "5")), archive: rows(desk("", "5.01")), mode: overwrite, sections: risk},
		{name: "drop S", before: rows(desk("9", "5")), archive: rows(desk("9", "")), mode: overwrite, sections: risk},
		{name: "replace without S", before: rows(desk("", "5")), mode: replaceAll, sections: risk},
		{name: "delete the account", before: rows(desk("", "5")), mode: replaceAll, sections: accounts, edit: func(d *backup.Data) {
			d.Accounts = slices.DeleteFunc(d.Accounts, func(a backup.Account) bool { return a.Code == "desk" })
		}},
		{name: "raise MaxPosition", before: rows(desk("5", "")), archive: rows(desk("6", "")), mode: overwrite, sections: risk},
		{name: "remove MaxPosition", before: rows(desk("5", "")), mode: replaceAll, sections: risk},
		{name: "raise MaxPosition beside S", before: rows(desk("5", "8")), archive: rows(desk("6", "8")), mode: overwrite, sections: risk},
		{name: "lower S", before: rows(desk("", "5")), archive: rows(desk("", "4")), mode: overwrite, sections: risk, after: rows(desk("", "4"))},
		{name: "add MaxPosition to S", before: rows(desk("", "5")), archive: rows(desk("4", "5")), mode: overwrite, sections: risk, after: rows(desk("4", "5"))},
		{name: "another spelling", before: rows(desk("6", "4")), archive: rows(desk("06", "4.0")), mode: replaceAll, sections: risk, after: rows(desk("06", "4.0"))},
		{name: "skip a held key", before: rows(desk("", "4")), archive: rows(desk("", "9")), mode: backup.RestoreModeInsertMissing, sections: risk, after: rows(desk("", "4"))},
		{name: "only a rate limit", before: rows(desk("", "4")), archive: rows(desk("", "4")), mode: overwrite, sections: risk, after: rows(desk("", "4")), edit: func(d *backup.Data) {
			d.RateLimits = []domain.LimitRate{{Mode: domain.RuleModeReject, Scope: domain.ScopeAccount, Account: "other", MaxOrders: 100, Window: 60e9}}
		}, rates: []domain.LimitRate{{Mode: domain.RuleModeReject, Scope: domain.ScopeAccount, Account: "other", MaxOrders: 100, Window: time.Minute}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newShortLimitNode(t, tc.before...)
			a, opts := h.export(tc.sections...)
			if got := opts.Scope.Normalize().Sections; !slices.Equal(got, tc.sections) {
				t.Fatalf("restored sections %v, want %v", got, tc.sections)
			}
			a.Data.PositionLimits, opts.Mode = tc.archive, tc.mode
			if tc.edit != nil {
				tc.edit(&a.Data)
			}
			h.requireLimit(tc.before)
			old, database := h.live, storetest.RestoreDatabaseRows(t, h.db)
			err := h.restore(a, opts, agentCaller)
			if tc.after == nil {
				if !errors.Is(err, domain.ErrLoosening) || !strings.Contains(err.Error(), "restore position limit desk:AAPL mode reject") {
					t.Fatalf("restore = %v, want a refused position limit", err)
				}
				if h.live != old || !reflect.DeepEqual(database, storetest.RestoreDatabaseRows(t, h.db)) {
					t.Fatal("the refused restore changed the engine or the database")
				}
				h.requireLimit(tc.before)
				return
			}
			must(t, "restore", err)
			h.requireRows(tc.after...)
			h.requireLimit(tc.after)
			rates, err := h.r.ListRateLimits(systemCtx(), "")
			must(t, "list rate limits", err)
			if !slices.Equal(rates, tc.rates) {
				t.Fatalf("restored rate limits %+v, want %+v", rates, tc.rates)
			}
		})
	}
}

// A restore refused after its limits were written leaves the store and the
// engine as they were.
func TestShortLimitRestoreRollback(t *testing.T) {
	t.Parallel()
	h := newShortLimitNode(t, ceilings("desk", "AAPL", "", "5"))
	a, opts := h.export(backup.SectionPositions, backup.SectionRiskLimits)
	a.Data.PositionLimits[0].MaxShort = "9"
	a.Data.Balances = append(a.Data.Balances, backup.Balance{
		Account: "desk", Asset: "AAPL", Available: "0", UpdatedAt: a.Data.Balances[0].UpdatedAt,
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "5"}},
	})
	old, database := h.live, storetest.RestoreDatabaseRows(t, h.db)
	if err := h.restore(a, opts, auth.SystemCaller()); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "without a short") {
		t.Fatalf("restore = %v, want a refused balance seed", err)
	}
	if h.live != old || !reflect.DeepEqual(database, storetest.RestoreDatabaseRows(t, h.db)) {
		t.Fatal("the refused restore changed the engine or the database")
	}
	h.requireDepth("desk", "5")
}

// Once a restore is committed its rows are the truth: a failed publication
// stops the node and the next start applies them.
func TestShortLimitRestorePublicationFailure(t *testing.T) {
	t.Parallel()
	h := newShortLimitNode(t, ceilings("desk", "AAPL", "", "5"))
	a, opts := h.export(backup.SectionRiskLimits)
	a.Data.PositionLimits[0].MaxShort = "9"
	h.failure = errors.New("configure failed after the change")
	if err := h.restore(a, opts, auth.SystemCaller()); !errors.Is(err, h.failure) || !errors.Is(h.fatal, h.failure) {
		t.Fatalf("restore = %v, fatal %v, want a stopped node", err, h.fatal)
	}
	h.requireRows(ceilings("desk", "AAPL", "", "9"))
	var path string
	must(t, "database path", h.db.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&path))
	must(t, "close node", h.n.Close())
	h.failure = nil
	h.n, h.r = newLocalNodeAt(t, path, engine.NewOpenPitEngineBuildFunc())
	h.requireDepth("desk", "9")
}

// S bounds sales through fills, open orders and rebuilds the same way on the
// node and on an engine that was never rebuilt.
func TestShortLimitAcrossRebuilds(t *testing.T) {
	t.Parallel()
	h := newProceedsOracle(t, false, false, nil)
	h.adjust("USD", "250", true)
	h.switchMode(domain.SpotFundsLimitModeEnforce)
	limit := ceilings("A", "X", "", "10")
	_, err := h.ref.ConfigurePolicy(systemCtx(), domain.PolicyPositionLimit, fw.LimitSet{PositionLimits: []domain.LimitPosition{limit}})
	must(t, "reference S", err)
	_, _, err = h.n.PutPositionLimit(systemCtx(), node.NewMutationKey(), limit, domain.LimitWriteAdd,
		domain.MissingAccountReject, auth.SystemCaller(), domain.MissingAssetReject)
	must(t, "node S", err)
	order := func(side domain.OrderSide, quantity, price string) domain.Order {
		return h.order("A", "X", "USD", side, quantity, price)
	}
	const buy, sell = domain.OrderSideBuy, domain.OrderSideSell
	depth := func(accepted, refused string) {
		t.Helper()
		h.check(order(sell, accepted, "100"), "")
		h.check(order(sell, refused, "100"), domain.RejectCodePositionLimitExceeded)
	}
	money := func(available, held, bucket string) {
		t.Helper()
		h.checkpoint("money")
		for _, side := range []map[string]string{h.read(h.ref, h.refIDs), h.read(h.live, h.ids)} {
			if side["A/USD/available"] != available || side["A/USD/held"] != held || side["A/X/USD"] != bucket {
				t.Fatalf("USD %v, want available %s, held %s, proceeds %s", side, available, held, bucket)
			}
		}
	}
	h.immediate(order(sell, "6", "100"))
	money("250", "0", "600")
	cover := h.open(order(buy, "2", "110"))
	money("30", "220", "600")
	h.rebuild()
	money("30", "220", "600")
	depth("4", "5")
	h.report(&cover, "1")
	h.report(&cover, "1")
	money("230", "0", "400")
	sale := h.open(order(sell, "3", "100"))
	if held := h.fields[positionKey{"A", "X"}]["held"]; held != "3" {
		t.Fatalf("held by the open sale %s, want 3", held)
	}
	h.rebuild()
	depth("3", "4")
	h.report(&sale, "")
	depth("6", "7")
	h.immediate(order(buy, "4", "200"))
	money("-170", "0", "0")
	h.check(order(sell, "1", "100"), domain.RejectCodeShortSaleRestriction)
	h.checkpoint("closed")
}

// Every import route carries the three row forms to the next order.
func TestShortLimitImportHTTP(t *testing.T) {
	app, _, _ := standaloneSession(t, "multi")
	router, err := app.BuildServeHandler(nil, "/mcp")
	must(t, "router", err)
	call := func(method, path, body string) restAnswer {
		t.Helper()
		return restCall(t, router, auth.SystemCaller(), method, "http://localhost:8787/api/v1"+path, body)
	}
	raw := func(ceilings string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{
			"credentialForm":"plaintext",
			"manifest":{"source":"test","createdAt":"2026-01-01T00:00:00Z","formatVersion":7,"realm":{"code":"default"},"sections":["accounts_groups","risk_limits"]},
			"data":{"accounts":[{"code":"desk"}],"assets":[{"code":"USD"},{"code":"AAPL"}],
			"positionLimits":[{"Mode":"reject","Scope":"account_asset","Account":"desk","Asset":"AAPL"%s}]}}`, ceilings))
	}
	sale := func(quantity, code string) {
		t.Helper()
		got := call(http.MethodPost, "/orders/check", fmt.Sprintf(`{"account":"desk","baseAsset":"AAPL","quoteAsset":"USD","side":"sell",
			"amountKind":"quantity","amountValue":%q,"price":"1"}`, quantity))
		var out struct {
			Check struct {
				Passed  bool
				Rejects []struct{ Code string }
			}
		}
		must(t, "decode check", json.Unmarshal([]byte(got.body), &out))
		if got.status != http.StatusOK || out.Check.Passed != (code == "") || code != "" && (len(out.Check.Rejects) != 1 || out.Check.Rejects[0].Code != code) {
			t.Fatalf("sale of %s = %d %s, want %q", quantity, got.status, got.body, code)
		}
	}
	exported := func(want string) json.RawMessage {
		t.Helper()
		got := call(http.MethodPost, "/backup/export", `{"scope":{"all":true}}`)
		var out struct {
			Data struct{ PositionLimits []json.RawMessage }
		}
		must(t, "decode export", json.Unmarshal([]byte(got.body), &out))
		if got.status != http.StatusOK || len(out.Data.PositionLimits) != 1 || !strings.HasSuffix(string(out.Data.PositionLimits[0]), want) {
			t.Fatalf("export %d position limits %s, want %s", got.status, out.Data.PositionLimits, want)
		}
		return json.RawMessage(got.body)
	}
	const overLimit, noFunds = domain.RejectCodePositionLimitExceeded, domain.RejectCodeInsufficientFunds
	forms := []struct{ sent, stored, ten, eleven string }{
		{`,"MaxShort":"10"`, `"Asset":"AAPL","MaxShort":"10"}`, "", overLimit},
		{`,"MaxPosition":"20","MaxShort":""`, `"Asset":"AAPL","MaxPosition":"20"}`, noFunds, noFunds},
		{`,"MaxPosition":"20","MaxShort":"10"`, `"Asset":"AAPL","MaxPosition":"20","MaxShort":"10"}`, "", overLimit},
		{`,"MaxPosition":"20","MaxShort":null`, `"Asset":"AAPL","MaxPosition":"20"}`, noFunds, noFunds},
	}
	for _, route := range []string{"inline", "file", "zip"} {
		for _, form := range forms {
			send := func(archive json.RawMessage) restAnswer {
				if route == "inline" {
					return restoreArchiveHTTP(t, router, archive, nil, false)
				}
				return restoreArchiveHTTP(t, router, nil, archive, route == "zip")
			}
			for range 2 {
				archive := raw(form.sent)
				if got := send(archive); got.status != http.StatusOK {
					t.Fatalf("%s import of %s = %d %s", route, form.sent, got.status, got.body)
				}
				sale("10", form.ten)
				sale("11", form.eleven)
				own := exported(form.stored)
				// Another barrier replaces the exported one, so that only a written
				// row brings it back.
				if got := call(http.MethodPut, "/limits/position?missingAccount=reject&missingAsset=reject", `{"scope":"account_asset","account":"desk",
					"asset":"AAPL","maxPosition":"4","maxShort":"3","mode":"reject"}`); got.status != http.StatusOK {
					t.Fatalf("replace the barrier = %d %s", got.status, got.body)
				}
				exported(`"Asset":"AAPL","MaxPosition":"4","MaxShort":"3"}`)
				sale("3", "")
				sale("10", overLimit)
				if got := send(own); got.status != http.StatusOK {
					t.Fatalf("%s import of Officer's own export = %d %s", route, got.status, got.body)
				}
				exported(form.stored)
				sale("10", form.ten)
				sale("11", form.eleven)
			}
			got := send(raw(""))
			requireValidationREST(t, route+" import without a ceiling", got)
			if !strings.Contains(got.body, "max_position or max_short") {
				t.Errorf("%s import without a ceiling: %s", route, got.body)
			}
			exported(form.stored)
			sale("10", form.ten)
		}
	}
}
