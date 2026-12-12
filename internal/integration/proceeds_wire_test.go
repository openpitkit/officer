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
	"encoding/json"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
	"net/http"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

func TestProceedsWire(t *testing.T) {
	t.Parallel()
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	svc := newOfficerService(t, n, nil, nil)
	src := enabledControlPlaneSource{frameworkmcp.SourceFor(svc)}
	router := restRouter(t, svc, nil)
	ids := make(map[string]domain.EngineAssetID)
	for _, code := range []string{"USD", "EUR", "AAPL"} {
		asset, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		must(t, "asset", err)
		ids[code] = asset.EngineAssetID
	}
	_, err := n.CreateAccount(ctx, node.NewMutationKey(), domain.Account{Code: "desk", Currency: "USD"}, caller, domain.MissingAssetReject)
	must(t, "account", err)
	_, setSpotFundsLimitModeErr := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller)
	must(t, "track", setSpotFundsLimitModeErr)
	quote := func(base, price string) {
		t.Helper()
		must(t, "quote", n.CurrentMarketDataSink().Push(marketdata.QuoteUpdate{
			Base: ids[base], Quote: ids["USD"], Mark: price, Bid: price, Ask: price, AsOf: time.Now(),
		}))
	}
	quote("EUR", "2")
	for i, currency := range []string{"USD", "EUR"} {
		o := domain.Order{Account: "desk", ExternalID: domain.ExternalID(currency), BaseAsset: "AAPL", QuoteAsset: currency,
			AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Side: domain.OrderSideSell, Price: []string{"100", "80"}[i]}
		out, _, err := n.SubmitImmediate(ctx, node.NewMutationKey(), o, domain.MissingAccountReject, caller, nil)
		if err != nil || out.Status != domain.OrderStatusFilled {
			t.Fatalf("sale %s: %+v %v", currency, out, err)
		}
	}
	quote("AAPL", "120")
	// One share at USD 100 and one at EUR 80 (USD 160) average USD 130.
	// At USD 120 a two-share short gains 2 * (130 - 120) = USD 20.
	check := func(realized string, put bool, wire []byte) {
		t.Helper()
		b, ok, err := r.GetBalance(ctx, "desk", "AAPL")
		if err != nil || !ok || b.RealizedPnlHaltReason != "" || b.AverageEntryPrice != "130" {
			t.Fatalf("short %+v %v", b, err)
		}
		want := map[string]any{
			"accountArchived": false,
			"account":         "desk", "asset": "AAPL", "available": "-2", "held": "0", "incoming": "0",
			"averageEntryPrice": "130", "realizedPnl": realized, "realizedPnlHaltReason": "",
			"accountCurrency": "USD", "updatedAt": b.UpdatedAt.Format(time.RFC3339Nano),
			"shortProceeds": []any{map[string]any{"currency": "EUR", "amount": "80", "costBasis": "160"}, map[string]any{"currency": "USD", "amount": "100", "costBasis": "100"}},
		}
		if put {
			assertResultBody(t, wire, map[string]any{"balance": want})
			return
		}
		want["unrealizedPnl"] = "20"
		assertResultBody(t, wire, map[string]any{"balances": []any{want}, "total": 1})
	}
	read := func(realized string) {
		t.Helper()
		get := restCall(t, router, caller, http.MethodGet, "/balances?account=desk&asset=AAPL&limit=1", "")
		if get.status != 200 {
			t.Fatal(get.body)
		}
		check(realized, false, []byte(get.body))
		wire := callToolOK(t, src, "list_balances", map[string]any{"asset": map[string]any{"fragments": []string{"AAPL"}}, "limit": 1})
		check(realized, false, wire)
	}
	read("")
	put := restCall(t, router, caller, http.MethodPut, "/accounts/desk/balances/realized-pnl?missingAsset=reject&missingAccount=reject",
		`{"asset":"AAPL","realizedPnl":"7"}`)
	if put.status != 200 {
		t.Fatal(put.body)
	}
	check("7", true, []byte(put.body))
	read("7")
}

func assertUnvaluedBalance(t *testing.T, got, want map[string]any) {
	t.Helper()
	for _, key := range []string{"unrealizedPnl", "unrealizedPnlHaltReason"} {
		if _, present := got[key]; present {
			t.Fatalf("unexpected %s in balance %v", key, got)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("balance %v, want %v", got, want)
	}
}

func TestProceedsWireCurrencyBlock(t *testing.T) {
	t.Parallel()
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	svc := newOfficerService(t, n, nil, nil)
	src := enabledControlPlaneSource{frameworkmcp.SourceFor(svc)}
	router := restRouter(t, svc, nil)
	for _, code := range []string{"USD", "EUR", "AAPL"} {
		_, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: code}, caller)
		must(t, "asset", err)
	}
	_, err := n.CreateGroup(ctx, node.NewMutationKey(), domain.AccountGroup{Code: "g", Currency: "USD"}, caller, domain.MissingAssetReject)
	must(t, "group", err)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		account domain.Account
		amount  string
	}{
		{domain.Account{Code: "desk", Currency: "USD"}, "5.00"},
		{domain.Account{Code: "member", GroupCode: "g"}, "7.00"},
	} {
		account := tc.account
		_, err := n.CreateAccount(ctx, node.NewMutationKey(), account, caller, domain.MissingAssetReject)
		must(t, "account", err)
		must(t, "bucket only", r.UpsertBalance(ctx, domain.Balance{Account: account.Code, Asset: "AAPL", Available: "0", UpdatedAt: at,
			ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: tc.amount}}}))
		page := restCall(t, router, caller, http.MethodGet, "/balances?account="+account.Code.String()+"&limit=1", "")
		var stored struct {
			Balances []map[string]any `json:"balances"`
			Total    int              `json:"total"`
		}
		must(t, "proceeds-only response", json.Unmarshal([]byte(page.body), &stored))
		if page.status != 200 || stored.Total != 1 || len(stored.Balances) != 1 {
			t.Fatalf("proceeds-only balance %d %s", page.status, page.body)
		}
		assertUnvaluedBalance(t, stored.Balances[0], map[string]any{
			"accountArchived": false,
			"account":         account.Code.String(), "asset": "AAPL", "available": "0", "held": "0", "incoming": "0",
			"averageEntryPrice": "", "realizedPnl": "", "realizedPnlHaltReason": "",
			"accountCurrency": "USD", "updatedAt": "2026-01-02T03:04:05Z",
			"shortProceeds": []any{map[string]any{"currency": "USD", "amount": tc.amount, "costBasis": ""}},
		})
		kind, id, constraint := "account", "desk", "economically_empty"
		if account.GroupCode != "" {
			kind, id, constraint = "group", "g", "all_members_economically_empty"
		}
		ans := restCall(t, router, caller, http.MethodPut, "/"+kind+"s/"+id+"/currency?missingAsset=reject", `{"currency":"EUR"}`)
		var body struct {
			Error map[string]any `json:"error"`
		}
		must(t, "response", json.Unmarshal([]byte(ans.body), &body))
		reasons := []any{map[string]any{"account": account.Code.String(), "kind": "short_proceeds", "asset": "AAPL", "currency": "USD", "value": tc.amount}}
		if ans.status != 409 || ans.code != "currency_change_blocked" || body.Error[kind] != id || body.Error["field"] != "currency" ||
			body.Error["path"] != kind+"s."+id+".currency" || body.Error["constraint"] != constraint || !reflect.DeepEqual(body.Error["reasons"], reasons) {
			t.Fatalf("currency refusal %d %s", ans.status, ans.body)
		}
		if kind == "account" {
			res := callTool[map[string]any](t, src, "set_account_currency", map[string]any{"account": "desk", "currency": "EUR", "missingAsset": "reject"})
			if !res.IsError || !strings.HasPrefix(textContent(res.Content), "currency_change_blocked:") {
				t.Fatalf("MCP refusal %v", res.Content)
			}
		}
		got, _, err := svc.GetAccountState(ctx, account.Code)
		if err != nil || got.EffectiveCurrency != "USD" || got.Currency != account.Currency {
			t.Fatalf("currency changed: %+v %v", got, err)
		}
	}
}

func TestProceedsBeforeRegistration(t *testing.T) {
	t.Parallel()
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	router := restRouter(t, newOfficerService(t, n, nil, nil), nil)
	_, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: "USD"}, caller)
	must(t, "asset", err)
	before, err := r.ListAudit(ctx, 100)
	must(t, "audit", err)
	const path = "/accounts/absent/adjustments?missingAccount=create&missingAsset=create"
	const amount = `"amount":{"mode":"absolute","value":"1"}`
	const good = `"shortProceeds":{"currency":"USD",` + amount + `}`
	const prefix = `{"asset":"NEW","type":"correction",`
	const merged = `"shortProceeds":{"currency":"USD"},"ſhortProceeds":{` + amount + `}`
	var decoded struct {
		ShortProceeds *struct {
			Currency string
			Amount   domain.AdjustmentAmount
		} `json:"shortProceeds"`
	}
	if err := json.Unmarshal([]byte(`{`+merged+`}`), &decoded); err != nil || decoded.ShortProceeds.Currency != "USD" || decoded.ShortProceeds.Amount.Value != "1" {
		t.Fatalf("expected decoder merge: %+v %v", decoded, err)
	}
	for _, bad := range []string{
		`"shortProceeds":{}`, `"shortProceeds":[]`, `"shortProceeds":{"currency":"USD"}`, `"shortProceeds":{` + amount + `}`,
		strings.Replace(good, `"1"`, "1", 1),
		strings.Replace(good, `"mode":"absolute",`, "", 1), strings.Replace(good, "absolute", "set", 1),
		strings.Replace(good, `,"value":"1"`, "", 1),
		strings.Replace(good, `"value"`, `"other":"1","value"`, 1),
		strings.Replace(good, `"currency"`, `"x":"1","currency"`, 1),
		merged, strings.Replace(merged, "ſ", "s", 1), strings.Replace(merged, "ſ", "S", 1),
		strings.Replace(good, `"currency"`, `"currency":"USD","currency"`, 1),
		strings.Replace(good, `"amount"`, `"Amount":{},"amount"`, 1),
		strings.Replace(good, `"mode"`, `"mode":"delta","mode"`, 1),
		strings.Replace(good, `"value"`, `"value":"2","value"`, 1),
		`"balance":{"mode":"delta"},"balance":{"value":"-1"},` + good,
		`"balance":{"mode":"delta","value":"1e5"},` + good,
		`"balance":{"mode":"delta","value":"` + strings.Repeat("1", 65) + `"},` + good,
	} {
		res := restCall(t, router, caller, "POST", path, prefix+bad+`}`)
		if res.status != 422 && res.status != 400 {
			t.Fatalf("malformed %s: %d %s", bad, res.status, res.body)
		}
	}
	for _, value := range []string{"abc", "1e3", strings.Repeat("1", 65)} {
		badAmount := restCall(t, router, caller, "POST", path, prefix+strings.Replace(good, `"1"`, `"`+value+`"`, 1)+`}`)
		var problem httpx.ProblemDetails
		if badAmount.status != 422 || json.Unmarshal([]byte(badAmount.body), &problem) != nil || len(problem.Errors) != 1 ||
			problem.Errors[0].Pointer != "/shortProceeds/amount/value" || problem.Errors[0].Constraint != "decimal" {
			t.Errorf("value %q want /shortProceeds/amount/value decimal: %d %s", value, badAmount.status, badAmount.body)
		}
	}
	for currency, constraint := range map[string]string{"": "required", " ": "format", strings.Repeat("X", 33): "format"} {
		res := restCall(t, router, caller, "POST", path, prefix+strings.Replace(good, "USD", currency, 1)+`}`)
		var problem httpx.ProblemDetails
		if res.status != 422 || json.Unmarshal([]byte(res.body), &problem) != nil || len(problem.Errors) != 1 ||
			problem.Errors[0].Pointer != "/shortProceeds/currency" || problem.Errors[0].Constraint != constraint {
			t.Fatalf("currency %q want /shortProceeds/currency %s: %d %s", currency, constraint, res.status, res.body)
		}
	}
	for _, c := range []string{"NEW", "USD"} {
		res := restCall(t, router, caller, "POST", path, strings.Replace(prefix, "NEW", c, 1)+strings.Replace(good, "USD", c, 1)+`}`)
		if res.status != 422 || !strings.Contains(res.body, "/shortProceeds/currency") || !strings.Contains(res.body, "unsupported_value") {
			t.Fatalf("same asset %d %s", res.status, res.body)
		}
	}
	res := restCall(t, router, caller, "POST", path, prefix+strings.Replace(good, "USD", "GBP", 1)+`}`)
	if res.status != 404 || !strings.Contains(res.body, "asset_missing") || !strings.Contains(res.body, "GBP") {
		t.Fatalf("unknown currency %d %s", res.status, res.body)
	}
	if _, ok, err := r.GetAccount(ctx, "absent"); ok || err != nil {
		t.Fatalf("created account %v %v", ok, err)
	}
	for _, code := range []string{"NEW", "GBP"} {
		if _, ok, err := r.GetAsset(ctx, code); ok || err != nil {
			t.Fatalf("created asset %s %v %v", code, ok, err)
		}
	}
	if got, err := r.ListAudit(ctx, 100); err != nil || !reflect.DeepEqual(got, before) {
		t.Fatalf("pre-registration audit %v %v", got, err)
	}
	if rows, err := r.ListAdjustments(ctx, "", "", 10); err != nil || len(rows) != 0 {
		t.Fatalf("pre-registration history %+v %v", rows, err)
	}
}

func checkAdjustmentLists(t *testing.T, router http.Handler, account string, want map[string]any) {
	t.Helper()
	for _, path := range []string{"/accounts/" + account + "/adjustments", "/adjustments"} {
		got := restCall(t, router, auth.SystemCaller(), "GET", path, "")
		var page struct {
			Adjustments []map[string]any `json:"adjustments"`
		}
		if got.status != 200 || json.Unmarshal([]byte(got.body), &page) != nil || !slices.ContainsFunc(page.Adjustments, func(row map[string]any) bool { return reflect.DeepEqual(row, want) }) {
			t.Fatalf("%s missing %+v: %s", path, want, got.body)
		}
	}
}

func postProceeds(t *testing.T, router http.Handler, account, body, status string) map[string]any {
	t.Helper()
	res := restCall(t, router, auth.SystemCaller(), "POST", "/accounts/"+account+"/adjustments?missingAccount=create&missingAsset=create", body)
	var wire struct {
		Adjustment map[string]any `json:"adjustment"`
	}
	if res.status != 201 || json.Unmarshal([]byte(res.body), &wire) != nil || wire.Adjustment["status"] != status {
		t.Fatalf("POST %s want %s: %d %s", body, status, res.status, res.body)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	if req["shortProceeds"] == nil {
		delete(req, "shortProceeds")
	}
	if !reflect.DeepEqual(req, wire.Adjustment["request"]) {
		t.Fatalf("echo %+v want %+v", wire.Adjustment["request"], req)
	}
	checkAdjustmentLists(t, router, account, wire.Adjustment)
	return wire.Adjustment
}

func TestAdjustmentProceedsRoundTrip(t *testing.T) {
	t.Parallel()
	h := newProceedsOracle(t, false, false, nil)
	ctx := systemCtx()
	router := restRouter(t, newOfficerService(t, h.n, nil, nil), nil)
	const head = `{"type":"correction","asset":"X",`
	const open = `"balance":{"mode":"absolute","value":"-5"},"realizedPnl":"17",`
	const usd = `"shortProceeds":{"currency":"USD","amount":{"mode":"absolute","value":"500"}}}`
	const closePosition = `"balance":{"mode":"absolute","value":"0"}`
	before := h.cash("USD")
	var records []map[string]any
	checkArchive := func() {
		t.Helper()
		scope := backup.Scope{All: true}
		a, err := h.r.ExportBackup(ctx, scope)
		must(t, "export", err)
		path := filepath.Join(t.TempDir(), "restored.db")
		_, dst := newLocalNodeAt(t, path, engine.NewOpenPitEngineBuildFunc())
		restored := *h
		restored.r = dst
		restored.db, err = sql.Open("sqlite", path)
		must(t, "open restored database", err)
		defer func() { must(t, "close restored database", restored.db.Close()) }()
		_, err = dst.RestoreBackup(ctx, a, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: engine.CheckBalanceSeed})
		must(t, "restore", err)
		restored.stored()
		for _, currency := range []string{"USD", "EUR"} {
			cash, exists, err := dst.GetBalance(ctx, "A", currency)
			must(t, "restored cash", err)
			if exists || !h.cash(currency).IsZero() {
				t.Fatalf("unexpected free money in %s: %+v, oracle %s", currency, cash, h.cash(currency))
			}
		}
		got, err := dst.ListAdjustments(ctx, "A", "", 100)
		must(t, "restored records", err)
		want, err := h.r.ListAdjustments(ctx, "A", "", 100)
		must(t, "records", err)
		if !reflect.DeepEqual(got, want) || len(got) != len(records) {
			t.Fatalf("restored history %+v want %+v", got, want)
		}
	}
	for i, tc := range []struct{ cur, mode, value, delta, result string }{
		{"USD", "absolute", "500", "500", "500"}, {"EUR", "absolute", "10", "10", "10"}, {"USD", "delta", "-100.00", "-100.00", "400.00"}, {"USD", "absolute", "400", "0.00", "400"}, {"USD", "delta", "0", "0", "400"}, {"USD", "absolute", "350", "-50", "350"},
	} {
		v, err := param.NewPositionSizeFromString(tc.value)
		must(t, "amount", err)
		amt := param.NewAbsoluteAdjustmentAmount(v)
		if tc.mode == "delta" {
			amt = param.NewDeltaAdjustmentAmount(v)
		}
		values := model.AccountAdjustmentAmountValues{}
		body := head
		if i == 0 {
			size, err := param.NewPositionSizeFromString("-5")
			must(t, "position", err)
			values.Balance = optional.Some(param.NewAbsoluteAdjustmentAmount(size))
			body += open
		}
		op := balanceModel(t, h.refIDs.assets["X"], values, optional.Some(model.AccountAdjustmentShortProceeds{Currency: h.refIDs.assets[tc.cur], Amount: amt}))
		if i == 0 {
			pnl, err := param.NewPnlFromString("17")
			must(t, "realized P&L", err)
			view := op.EnsureBalanceOperationView()
			view.SetRealizedPnl(model.NewPnlState(pnl))
		}
		w, err := h.ref.AsyncEngine().ApplyAccountAdjustment(ctx, h.refIDs.accounts["A"], []model.AccountAdjustment{op}).Await(ctx)
		must(t, "reference", err)
		if w.BatchError.IsSet() {
			t.Fatalf("reference reject %+v", w)
		}
		h.apply("A", h.refIDs.decodeRows(t, "A", w.Outcomes, nil), false)
		record := postProceeds(t, router, "A", body+`"shortProceeds":{"currency":"`+tc.cur+`","amount":{"mode":"`+tc.mode+`","value":"`+tc.value+`"}}}`, "accepted")
		records = append(records, record)
		got := record["outcome"].(map[string]any)["accepted"].(map[string]any)["shortProceeds"]
		// Own-currency proceeds cost their amount; EUR was adjusted without a cost.
		cost := ""
		if tc.cur == "USD" {
			cost = tc.result
		}
		if !reflect.DeepEqual(got, []any{map[string]any{"currency": tc.cur, "delta": tc.delta, "result": tc.result, "costBasis": cost}}) {
			t.Fatalf("reported movement %v want %+v", got, tc)
		}
		h.checkpoint(tc.value)
		if !before.Equal(h.cash("USD")) {
			t.Fatal("free USD changed")
		}
		if i == 2 {
			b, ok, err := h.r.GetBalance(ctx, "A", "X")
			if err != nil || !ok || b.Available != "-5" || !slices.Equal(b.ShortProceeds, []domain.ShortProceeds{{Currency: "EUR", Amount: "10"}, {Currency: "USD", Amount: "400.00", CostBasis: "400.00"}}) {
				t.Fatalf("stored proceeds %+v %v", b, err)
			}
			checkArchive()
		}
	}
	const clear = `"shortProceeds":{"currency":"USD","amount":{"mode":"absolute","value":"0"}}`
	for i, body := range []string{head + `"shortProceeds":{"currency":"USD","amount":{"mode":"delta","value":"-351"}}}`, head + closePosition + `}`, head + closePosition + `,` + clear + `}`} {
		record := postProceeds(t, router, "A", body, "rejected")
		records = append(records, record)
		rejection := record["outcome"].(map[string]any)["rejected"].(map[string]any)
		details, _ := rejection["details"].(string)
		reason, _ := rejection["reason"].(string)
		code, _ := rejection["code"].(string)
		wantReason := "short-sale proceeds held without a short position"
		if i == 0 {
			wantReason = "short-sale proceeds cannot be negative"
		}
		if reason != wantReason || code != "invalid_field_value" {
			t.Fatalf("rejection %d: got %q %q, want invalid_field_value %q", i, code, reason, wantReason)
		}
		if !strings.Contains(details, `asset "X"`) || strings.Contains(details, `"USD"`) != (i == 0) || strings.Contains(details, `"EUR"`) || regexp.MustCompile(`(asset|currency|proceeds in) [0-9]+`).MatchString(details) {
			t.Fatalf("rejection %d: %+v", i, rejection)
		}
		h.checkpoint("rejected")
	}
	checkArchive()
	h.rebuild()
	req := domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "X", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "0.00"}}}
	op := balanceModel(t, h.refIDs.assets["X"], model.AccountAdjustmentAmountValues{}, optional.Some(model.AccountAdjustmentShortProceeds{Currency: h.refIDs.assets["EUR"], Amount: param.NewAbsoluteAdjustmentAmount(param.NewPositionSizeZero())}))
	w, err := h.ref.AsyncEngine().ApplyAccountAdjustment(ctx, h.refIDs.accounts["A"], []model.AccountAdjustment{op}).Await(ctx)
	must(t, "reference clear", err)
	h.apply("A", h.refIDs.decodeRows(t, "A", w.Outcomes, nil), false)
	rec, err := h.n.ApplyAdjustment(ctx, node.NewMutationKey(), "A", "", req, domain.MissingAccountReject, auth.SystemCaller(), domain.MissingAssetReject)
	if err != nil || rec.Accepted == nil {
		t.Fatalf("clear after rebuild %+v %v", rec, err)
	}
	h.checkpoint("clear after rebuild")
	postProceeds(t, router, "A", head+closePosition+`,`+clear+`}`, "accepted")
	for _, avg := range []string{"", `"averageEntryPrice":"100",`} {
		if avg != "" {
			postProceeds(t, router, "A", head+open+avg+usd, "accepted")
			postProceeds(t, router, "A", head+closePosition+`,`+clear+`}`, "accepted")
		}
		live := h.read(h.live, h.ids)
		for _, k := range []string{"available", "held", "incoming", "USD", "EUR", "GBP"} {
			if live["A/X/"+k] != "0" {
				t.Fatalf("closed live %+v", live)
			}
		}
		b, exists, err := h.r.GetBalance(ctx, "A", "X")
		if err != nil || !exists || b.Asset != "X" || b.Account != "A" || len(b.ShortProceeds) != 0 || b.Available != "0" || b.Held != "0" || b.Incoming != "0" || b.RealizedPnl != "17" || b.RealizedPnlHaltReason != "" {
			t.Fatalf("closed stored %+v %v", b, err)
		}
		h.checkLivePnl(b.RealizedPnl)
	}
}

func TestAdjustmentProceedsRegistration(t *testing.T) {
	t.Parallel()
	n, r := newLocalNode(t)
	ctx, caller := systemCtx(), auth.SystemCaller()
	router := restRouter(t, newOfficerService(t, n, nil, nil), nil)
	_, err := n.CreateAsset(ctx, node.NewMutationKey(), domain.Asset{Code: "USD"}, caller)
	must(t, "USD", err)
	_, setSpotFundsLimitModeErr := n.SetSpotFundsLimitMode(ctx, node.NewMutationKey(), domain.SpotFundsLimitModeTrackOnly, caller)
	must(t, "track", setSpotFundsLimitModeErr)
	const prefix = `{"type":"correction","asset":"AAPL",`
	const p = `"shortProceeds":{"currency":"USD","amount":{"mode":"absolute","value":"500"}}}`
	postProceeds(t, router, "flat", prefix+p, "rejected")
	if _, ok, err := r.GetAccount(ctx, "flat"); err != nil || !ok {
		t.Fatalf("lost registered account %v %v", ok, err)
	}
	if b, ok, err := r.GetBalance(ctx, "flat", "AAPL"); err != nil || ok {
		t.Fatalf("flat changed %+v %v", b, err)
	}
	rows, err := r.ListAudit(ctx, 100)
	must(t, "audit", err)
	if !slices.ContainsFunc(rows, func(row domain.AuditRow) bool {
		return row.Action == domain.AuditActionAdjustment && row.Account == "flat"
	}) {
		t.Fatal("missing rejection audit")
	}
	record := postProceeds(t, router, "new", prefix+`"balance":{"mode":"delta","value":"-5"},`+p, "accepted")
	b, ok, err := r.GetBalance(ctx, "new", "AAPL")
	if err != nil || !ok || b.Available != "-5" || !slices.Equal(b.ShortProceeds, []domain.ShortProceeds{{Currency: "USD", Amount: "500"}}) {
		t.Fatalf("new short %+v %v", b, err)
	}
	res := restCall(t, router, caller, "POST", "/accounts/new/adjustments?missingAccount=create&missingAsset=create", prefix+strings.Replace(p, "USD", "GBP", 1))
	if res.status != 404 || !strings.Contains(res.body, "asset_missing") || !strings.Contains(res.body, "GBP") {
		t.Fatalf("missing currency %d %s", res.status, res.body)
	}
	for _, step := range []struct{ field, want string }{{`"shortProceeds":null,`, "-6"}, {"", "-7"}} {
		ordinary := postProceeds(t, router, "new", prefix+step.field+`"balance":{"mode":"delta","value":"-1"}}`, "accepted")
		accepted := ordinary["outcome"].(map[string]any)["accepted"].(map[string]any)
		if accepted["balanceResult"] != step.want || !reflect.DeepEqual(accepted["shortProceeds"], []any{}) {
			t.Fatalf("want balance result %s and no proceeds changes, got %+v", step.want, accepted)
		}
		got, ok, err := r.GetBalance(ctx, "new", "AAPL")
		if err != nil || !ok || got.Available != step.want || !slices.Equal(got.ShortProceeds, b.ShortProceeds) {
			t.Fatalf("want stored %s with USD 500, got %+v: %v", step.want, got, err)
		}
	}
	for _, pair := range [][2]string{{"USD", "USDX"}, {"AAPL", "USD"}} {
		_, err := n.UpdateAsset(ctx, node.NewMutationKey(), pair[0], domain.Asset{Code: pair[1]}, caller)
		must(t, "rename", err)
	}
	scope := backup.Scope{All: true}
	a, err := r.ExportBackup(ctx, scope)
	must(t, "export", err)
	target, dst := newLocalNode(t)
	_, err = dst.RestoreBackup(ctx, a, backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: engine.CheckBalanceSeed})
	must(t, "restore rename", err)
	checkAdjustmentLists(t, restRouter(t, newOfficerService(t, target, nil, nil), nil), "new", record)
}
