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
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/internal/polltest"
)

// textContentAccount is the account the successful calls below name where
// their fixture expects no account of its own.
const textContentAccount = "acc-text"

// textContentCall is one successful call of a catalogue command: the fixture
// answering it and the input.
type textContentCall struct {
	source func(t *testing.T) frameworkmcp.Source
	input  map[string]any
}

// The fixtures answering the successful calls: those the command families'
// own success tests drive.
var (
	textContentFake = func(*testing.T) frameworkmcp.Source {
		return &fakeSource{
			account:     domain.Account{Code: textContentAccount},
			checkResult: domain.CheckResult{Verdict: domain.VerdictAccept, Passed: true},
		}
	}
	textContentLists       = func(*testing.T) frameworkmcp.Source { return listRowsFixture() }
	textContentAccounts    = func(*testing.T) frameworkmcp.Source { return accountsFixture() }
	textContentAssets      = func(*testing.T) frameworkmcp.Source { return assetsFixture() }
	textContentGroups      = func(*testing.T) frameworkmcp.Source { return groupsFixture() }
	textContentAdjustments = func(*testing.T) frameworkmcp.Source { return adjustmentsFixture() }
	textContentTrading     = func(*testing.T) frameworkmcp.Source { return tradingFixture() }
	textContentReports     = func(*testing.T) frameworkmcp.Source {
		src, _, _ := reportsAttestedBy(frameworkmcp.Attestation{})()
		return src
	}
	textContentControlPlane = func(t *testing.T) frameworkmcp.Source {
		_, src := controlPlaneTools(t)
		return src
	}
)

// textContentOrder is an order input the order commands accept.
var textContentOrder = map[string]any{
	"account": textContentAccount, "baseAsset": "BTC", "quoteAsset": "USD",
	"side": "buy", "amountKind": "quantity", "amountValue": "1", "price": "1",
}

// withOrder returns textContentOrder with the members of extra added.
func withOrder(extra map[string]any) map[string]any {
	in := maps.Clone(textContentOrder)
	maps.Copy(in, extra)
	return in
}

// textContentCalls holds a successful call of every command of the Officer MCP
// catalogue.
var textContentCalls = map[string]textContentCall{
	"health":                    {textContentFake, map[string]any{}},
	"get_account_state":         {textContentFake, map[string]any{"account": textContentAccount}},
	"get_limits":                {textContentFake, map[string]any{}},
	"get_spot_funds_limit_mode": {textContentControlPlane, map[string]any{}},
	"get_order":                 {textContentFake, map[string]any{"id": testOrderEID}},
	"get_audit":                 {textContentFake, map[string]any{}},
	"list_orders":               {textContentLists, map[string]any{}},
	"list_trades":               {textContentLists, map[string]any{}},
	"list_balances":             {textContentLists, map[string]any{}},
	"list_accounts":             {textContentLists, map[string]any{}},
	"list_groups":               {textContentLists, map[string]any{}},
	"check_order":               {textContentFake, textContentOrder},
	"add_limit": {textContentControlPlane, map[string]any{
		"policy": "order_size_limit", "scope": "broker", "maxQuantity": "1",
	}},
	"update_limit": {func(t *testing.T) frameworkmcp.Source {
		src := textContentControlPlane(t)
		callToolOK(t, src, "add_limit", map[string]any{
			"policy": "order_size_limit", "scope": "broker", "maxQuantity": "2",
		})
		return src
	}, map[string]any{"policy": "order_size_limit", "scope": "broker", "maxQuantity": "1"}},
	"create_account":       {textContentAccounts, accountToolInputs["create_account"]},
	"update_account":       {textContentAccounts, accountToolInputs["update_account"]},
	"set_account_status":   {textContentAccounts, accountToolInputs["set_account_status"]},
	"delete_account":       {textContentAccounts, accountToolInputs["delete_account"]},
	"arm_killswitch":       {textContentAccounts, map[string]any{"account": "desk-1", "reason": "stop"}},
	"set_account_currency": {textContentAccounts, accountCurrencyInputs["set_account_currency"]},
	"apply_adjustment":     {textContentAdjustments, adjustmentInputs["apply_adjustment"]},
	"create_asset":         {textContentAssets, assetToolInputs["create_asset"]},
	"update_asset":         {textContentAssets, assetToolInputs["update_asset"]},
	"delete_asset":         {textContentAssets, assetToolInputs["delete_asset"]},
	"create_group":         {textContentGroups, groupToolInputs["create_group"]},
	"update_group":         {textContentGroups, groupToolInputs["update_group"]},
	"delete_group":         {textContentGroups, groupToolInputs["delete_group"]},
	"set_market_data_instrument": {textContentFake, map[string]any{
		"id": "mock-1", "externalSymbol": "AAPL", "enabled": true,
	}},
	"submit_order": {textContentFake, withOrder(map[string]any{
		"mode": "hold", "missingAccount": "reject",
	})},
	"submit_drop_copy_order": {textContentFake, withOrder(map[string]any{"missingAccount": "create"})},
	"confirm_execution":      {textContentFake, map[string]any{"id": testOrderEID}},
	"cancel":                 {textContentFake, map[string]any{"id": testOrderEID}},
	"report_fill":            {textContentReports, reportFillInputs["report_fill"]},
	"send_paper_order": {textContentTrading, withOrder(map[string]any{
		"destination": map[string]any{"route": map[string]any{}},
	})},
	"send_live_order": {textContentTrading, withOrder(map[string]any{
		"destination": map[string]any{"route": map[string]any{}},
	})},
	"get_trading":            {textContentTrading, map[string]any{}},
	"get_credential_storage": {textContentControlPlane, map[string]any{}},
	"create_trading_connection": {textContentTrading, map[string]any{
		"provider": "alpaca", "label": "Paper", "mode": "paper",
		"credentials": map[string]any{"key": "value"}, "enabled": false,
	}},
	"update_trading_connection":      {textContentTrading, map[string]any{"connection": "conn", "label": "Paper"}},
	"set_trading_connection_enabled": {textContentTrading, map[string]any{"connection": "conn", "enabled": false}},
	"check_trading_connection":       {textContentTrading, map[string]any{"connection": "conn"}},
	"set_trading_instrument": {textContentTrading, map[string]any{"missingAsset": "create",
		"connection": "conn", "externalSymbol": "AAPL",
		"baseAsset": "AAPL", "quoteAsset": "USD", "enabled": true,
	}},
	"delete_trading_instrument": {textContentTrading, map[string]any{"connection": "conn", "externalSymbol": "AAPL"}},
	"verify_trading_symbol":     {textContentTrading, map[string]any{"connection": "conn", "externalSymbol": "AAPL"}},
	"search_trading_symbols":    {textContentTrading, map[string]any{"connection": "conn", "query": "AAPL"}},
	"grant_trading_access":      {textContentTrading, map[string]any{"connection": "conn", "account": "acc"}},
	"revoke_trading_access":     {textContentTrading, map[string]any{"connection": "conn", "account": "acc"}},
	"set_trading_fee_account":   {textContentTrading, map[string]any{"connection": "conn", "account": "acc"}},
	"clear_trading_fee_account": {textContentTrading, map[string]any{"connection": "conn"}},
	"list_trading_destinations": {textContentTrading, map[string]any{"account": "acc"}},
	"get_test_execution_policy": {textContentFake, map[string]any{"connection": "conn"}},
	"set_test_execution_policy": {textContentFake, map[string]any{
		"connection": "conn", "policy": map[string]any{"rules": []any{}},
	}},
}

// TestEveryMCPToolTextCarriesStructuredContent holds, for the whole Officer
// MCP catalogue, that the text of a successful call carries what its
// structuredContent carries: LM Studio and Cursor hand their model only the
// text, so a field missing there - an order's reject reasons and limit values
// above all - never reaches the user. Every catalogue command needs an entry in
// textContentCalls; callTool requires the text to end with the structured
// content as JSON. The test fails naming every command without an entry, every
// entry naming no command of the catalogue, and every call that fails or whose
// text lacks its structured content.
func TestEveryMCPToolTextCarriesStructuredContent(t *testing.T) {
	t.Parallel()
	catalogue := make(map[string]bool)
	for _, d := range officerToolRegistry().Descriptors() {
		catalogue[d.Name] = true
		if _, ok := textContentCalls[d.Name]; !ok {
			t.Errorf("MCP command %s has no textContentCalls entry: add a successful call", d.Name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(textContentCalls)) {
		if !catalogue[name] {
			t.Errorf("textContentCalls entry %s names no command of the catalogue", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			call := textContentCalls[name]
			res := callTool[any](t, call.source(t), name, call.input)
			if res.IsError {
				t.Fatalf("%s failed: %s", name, textContent(res.Content))
			}
		})
	}
}

// textContentRejects are the reject reasons both order tests below answer: a
// limit carrying its values in details, and a second reason beside it.
var textContentRejects = []domain.OrderReject{
	{
		Code: "order_qty_exceeds_limit", Scope: "account", Policy: "order_size_limit",
		Reason:  "order quantity exceeds the limit",
		Details: "requested 0.002 > limit 0.001",
	},
	{
		Code: "insufficient_funds", Scope: "account", Policy: "spot_funds",
		Reason: "available funds below required amount",
	},
}

// TestRejectedOrderTextNamesEveryReason holds that the text of a rejected
// send_paper_order or send_live_order and of a rejected check_order names the outcome and every
// reject reason with its code, text and limit values, so a client that hands
// its model only the text tells the user which limit fired.
func TestRejectedOrderTextNamesEveryReason(t *testing.T) {
	t.Parallel()
	order := withOrder(map[string]any{"amountValue": "0.002"})
	for _, tool := range []string{"send_paper_order", "send_live_order"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			src := tradingFixture()
			src.paperSendResult.Approval = backend.SignedApproval{
				OrderExternalID: testOrderEID, Verdict: "reject", Reasons: textContentRejects,
			}
			in := maps.Clone(order)
			in["destination"] = map[string]any{"route": map[string]any{}}
			res := callTool[map[string]any](t, src, tool, in)
			requireRejectReasonsInText(t, res.IsError, textContent(res.Content),
				"order "+testOrderEID+": reject", `"verdict":"reject"`)
		})
	}
	t.Run("check_order", func(t *testing.T) {
		t.Parallel()
		src := &fakeSource{checkResult: domain.CheckResult{Verdict: domain.VerdictReject, Rejects: textContentRejects}}
		res := callTool[map[string]any](t, src, "check_order", order)
		requireRejectReasonsInText(t, res.IsError, textContent(res.Content),
			"check "+textContentAccount+": reject", `"passed":false`)
	})
}

// requireRejectReasonsInText fails the test unless a successful call's text
// carries every fragment given and the code, reason and details of every
// reason of textContentRejects.
func requireRejectReasonsInText(t *testing.T, isErr bool, text string, fragments ...string) {
	t.Helper()
	requireNotToolError(t, isErr)
	for _, reject := range textContentRejects {
		fragments = append(fragments, `"code":"`+reject.Code+`"`, reject.Reason)
		if reject.Details != "" {
			fragments = append(fragments, reject.Details)
		}
	}
	for _, fragment := range fragments {
		if !strings.Contains(text, fragment) {
			t.Errorf("text %q lacks %q", text, fragment)
		}
	}
}

func TestStandaloneQuotesTextCarriesStructuredContent(t *testing.T) {
	app, session, _ := standaloneSession(t, "multi")
	ctx := testCtx(t)
	svc := app.Service()
	for _, code := range []string{"BASE", "CASH"} {
		if _, err := svc.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	instance, err := svc.CreateMarketDataInstance(ctx, domain.MarketDataInstance{Provider: domain.MarketDataProviderBYO, Label: "Fixture", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UpsertMarketDataInstrument(ctx, domain.MarketDataInstrument{Instance: instance.ExternalID, ExternalSymbol: "fixture", BaseAsset: "BASE", QuoteAsset: "CASH", ManualPrice: "2.5", Enabled: true}, domain.MissingAssetCreate); err != nil {
		t.Fatal(err)
	}
	if err := svc.RestartMarketData(ctx); err != nil {
		t.Fatal(err)
	}
	polltest.Until(func() bool {
		status, err := svc.ListMarketData(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range status.Instances {
			if source.Instance.ExternalID == instance.ExternalID {
				return slices.ContainsFunc(source.Instruments, func(row backend.MarketDataInstrumentStatus) bool {
					return row.Instrument.ExternalSymbol == "fixture" && row.Quote != nil
				})
			}
		}
		return false
	})
	result, wire := callSessionTool(t, session, "list_market_data_quotes", map[string]any{"pair": map[string]string{"baseAsset": "BASE", "quoteAsset": "CASH"}})
	requireNotToolError(t, result.IsError)
	requireTextCarriesStructuredContent(t, "list_market_data_quotes", textContent(result.Content), wire)
	var quotes struct {
		Quotes []struct {
			Status, Mark, AsOf string
			Manual, Derived    bool
		}
	}
	if err := json.Unmarshal(wire, &quotes); err != nil {
		t.Fatal(err)
	}
	if len(quotes.Quotes) != 1 {
		t.Fatalf("quotes = %s", wire)
	}
	q := quotes.Quotes[0]
	if q.Status != "fresh" || q.Mark != "2.5" || q.AsOf == "" || !q.Manual || q.Derived {
		t.Fatalf("quote = %s", wire)
	}
}
func TestStandaloneNotificationTextCarriesStructuredContent(t *testing.T) {
	_, session, _ := standaloneSession(t, "multi")
	for _, field := range []string{"source", "principal", "id", "type"} {
		_, err := session.CallTool(testCtx(t), &sdkmcp.CallToolParams{Name: "notify_operator", Arguments: map[string]string{"title": "Fixture", field: "test"}})
		var invalid *jsonrpc.Error
		if !errors.As(err, &invalid) || invalid.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("undeclared %s = %v", field, err)
		}
	}
	result, wire := callSessionTool(t, session, "notify_operator", map[string]string{"title": "Fixture message"})
	requireNotToolError(t, result.IsError)
	requireTextCarriesStructuredContent(t, "notify_operator", textContent(result.Content), wire)
}

func TestStandaloneNotificationPublication(t *testing.T) {
	for _, tc := range []struct {
		name, table, status, outcome string
	}{
		{"normal delivery", "", "", "Notification stored."},
		{"channel failure", "alert_delivery", "delivery_unconfirmed", "Notification stored. Delivery or its receipt is unconfirmed."},
		{"receipt failure", "audit", "delivery_unconfirmed", "Notification stored. Delivery or its receipt is unconfirmed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, session, path := standaloneSession(t, "multi")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := db.Close(); err != nil {
					t.Errorf("close %s: %v", path, err)
				}
			}()
			if tc.table != "" {
				_, err := db.ExecContext(t.Context(), "CREATE TRIGGER refuse BEFORE INSERT ON "+tc.table+
					" BEGIN SELECT RAISE(ABORT, 'fixture private error'); END")
				if err != nil {
					t.Fatal(err)
				}
			}
			result, wire := callSessionTool(t, session, "notify_operator", map[string]string{"title": "Fixture message"})
			var receipt struct{ ID, Status string }
			if err := json.Unmarshal(wire, &receipt); err != nil {
				t.Fatal(err)
			}
			message := textContent(result.Content)
			if tc.table == "" && string(wire) != `{"id":"`+receipt.ID+`"}` {
				t.Fatalf("normal receipt changed: %s", wire)
			}
			if result.IsError || domain.ValidateExternalID(receipt.ID) != nil || receipt.Status != tc.status ||
				!strings.Contains(message, receipt.ID) || strings.Contains(message, "fixture private error") {
				t.Fatalf("isError=%t, receipt=%s, text=%q", result.IsError, wire, message)
			}
			if !strings.Contains(message, tc.outcome) ||
				tc.table != "" && !strings.Contains(message, "Resending risks a duplicate.") {
				t.Fatalf("unexpected publication outcome in %q", message)
			}
			detail, body := callSessionTool(t, session, "get_alert", map[string]string{"id": receipt.ID})
			if detail.IsError || !strings.Contains(string(body), "Fixture message") {
				t.Fatalf("get_alert isError=%t, body=%s", detail.IsError, body)
			}
		})
	}
}

func TestStandaloneNotificationInsertRefused(t *testing.T) {
	const duplicate = " INTO actionable_alert(external_id,type,at,source,payload) VALUES(NEW.external_id,NEW.type,NEW.at,NEW.source,NEW.payload)"
	for _, tc := range []struct{ name, timing, statement, message string }{
		{"before abort", "BEFORE", "SELECT RAISE(ABORT, 'fixture private error')", "internal: internal error"},
		{"after fail", "AFTER", "SELECT RAISE(FAIL, 'fixture private error')", "internal: internal error"},
		{"after unique failure", "AFTER", "INSERT OR FAIL" + duplicate, "conflict: store: duplicate alert: already exists"},
		{"after transaction ended", "AFTER", "INSERT OR ROLLBACK" + duplicate, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, session, path := standaloneSession(t, "multi")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			}()
			_, err = db.ExecContext(t.Context(), "CREATE TRIGGER refuse "+tc.timing+" INSERT ON actionable_alert "+
				"BEGIN "+tc.statement+"; END")
			if err != nil {
				t.Fatal(err)
			}
			result, wire := callSessionTool(t, session, "notify_operator", map[string]string{"title": "Fixture message"})
			if !result.IsError {
				t.Fatal("notification succeeded")
			}
			if tc.message == "" {
				var receipt struct{ ID, Status string }
				if err := json.Unmarshal(wire, &receipt); err != nil {
					t.Fatal(err)
				}
				if domain.ValidateExternalID(receipt.ID) != nil || receipt.Status != "persistence_unknown" ||
					textContent(result.Content) != "internal: internal error. Could not confirm storage of notification "+receipt.ID+". Resending risks a duplicate." {
					t.Fatalf("uncertain write: receipt=%s, text=%q", wire, textContent(result.Content))
				}
			} else if textContent(result.Content) != tc.message || wire != nil {
				t.Fatalf("refusal: isError=%t, receipt=%s, text=%q", result.IsError, wire, textContent(result.Content))
			}
			var count int
			if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM actionable_alert WHERE type='agent_message'").Scan(&count); err != nil || count != 0 {
				t.Fatalf("stored agent messages=%d, err=%v", count, err)
			}
		})
	}
}

func TestStandaloneNotificationQuotaRefusal(t *testing.T) {
	_, session, _ := standaloneSession(t, "multi")
	for range 20 {
		result, _ := callSessionTool(t, session, "notify_operator", map[string]string{"title": "Desk update"})
		requireNotToolError(t, result.IsError)
	}
	result, _ := callSessionTool(t, session, "notify_operator", map[string]string{"title": "Overflow"})
	if !result.IsError || textContent(result.Content) != "conflict: agent alert not created: sending requires fewer than 20 open agent messages: conflict" {
		t.Fatalf("quota refusal = %+v", result)
	}
}
