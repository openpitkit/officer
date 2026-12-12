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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

func TestListBalancesAccountRestriction(t *testing.T) {
	scope := &recordingScope{account: scopeResolvedAccount}
	svc, fn, _ := newScopeTestService(t, scope)
	fn.balanceRowsPage = listRowsFixture().balances
	src := frameworkmcp.SourceFor(svc)
	result := callTool[listBalancesWire](t, src, "list_balances", map[string]any{})
	requireNotToolError(t, result.IsError)
	if fn.lastBalanceFilter.Restriction.Account != scopeResolvedAccount || !fn.lastBalanceFilter.IncludeUnrealizedPnl {
		t.Fatalf("MCP balance restriction/valuation = %+v", fn.lastBalanceFilter)
	}
	rec := httptest.NewRecorder()
	restRouter(t, svc, nil).ServeHTTP(rec, httptest.NewRequestWithContext(systemCtx(), http.MethodGet, "/balances", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("REST balances = %d: %s", rec.Code, rec.Body)
	}
	if !reflect.DeepEqual(jsonValue(t, result.Wire), jsonValue(t, rec.Body.Bytes())) {
		t.Fatalf("REST/MCP balance values differ: %s / %s", rec.Body, result.Wire)
	}
}

type listBalancesWire struct {
	Balances []httpx.BalanceDTO `json:"balances"`
	Total    int                `json:"total"`
}

func TestListBalancesReportsScopeRefusal(t *testing.T) {
	scope := &recordingScope{err: domain.ErrForbidden}
	svc, fn, _ := newScopeTestService(t, scope)
	result := callTool[listBalancesWire](t, frameworkmcp.SourceFor(svc), "list_balances", map[string]any{
		"account": map[string]any{"fragments": []string{"", "desk-17", ""}, "anchorStart": true, "anchorEnd": true},
	})
	if !result.IsError || textContent(result.Content) != "forbidden: forbidden" {
		t.Fatalf("scope refusal = %+v", result)
	}
	if len(scope.calls) != 1 || scope.calls[0].method != "List" || scope.calls[0].raw != "desk-17" {
		t.Fatalf("scope calls = %+v", scope.calls)
	}
	if !reflect.DeepEqual(fn.lastBalanceFilter, store.BalanceListFilter{}) {
		t.Fatalf("refused filter reached the node: %+v", fn.lastBalanceFilter)
	}
}

// listRowsSource serves one fixed page from each of the list reads,
// counting the reads, over fakeSource, whose list stubs return zero pages.
type listRowsSource struct {
	*fakeSource
	reads    int
	orders   backend.OrderListPage
	trades   store.TradeListPage
	balances store.BalanceListPage
	accounts store.AccountListPage
	groups   store.GroupListPage
}

func (s *listRowsSource) ListOrderRows(
	context.Context, store.OrderListFilter,
) (backend.OrderListPage, error) {
	s.reads++
	return s.orders, nil
}

func (s *listRowsSource) ListTradeRows(
	context.Context, store.TradeListFilter,
) (store.TradeListPage, error) {
	s.reads++
	return s.trades, nil
}

func (s *listRowsSource) ListBalanceRows(context.Context, store.BalanceListFilter) (store.BalanceListPage, error) {
	s.reads++
	return s.balances, nil
}

func (s *listRowsSource) ListAccountRows(
	context.Context, store.AccountListFilter,
) (store.AccountListPage, error) {
	s.reads++
	return s.accounts, nil
}

func (s *listRowsSource) ListGroupRows(
	context.Context, store.GroupListFilter,
) (store.GroupListPage, error) {
	s.reads++
	return s.groups, nil
}

func TestTradeVenueTradeIDOverMCP(t *testing.T) {
	t.Parallel()
	for _, venueTradeID := range []string{"", "venue-trade-42"} {
		src := listRowsFixture()
		src.trades.Rows[0].Trade.VenueTradeID = venueTradeID
		src.orderDetail = domain.OrderDetail{
			Order:  domain.Order{ExternalID: "order-1"},
			Trades: []domain.Trade{src.trades.Rows[0].Trade},
		}
		for _, tool := range []string{"list_trades", "get_order"} {
			input := map[string]any{}
			if tool == "get_order" {
				input["id"] = "order-1"
			}
			result := callTool[map[string]any](t, src, tool, input)
			requireNotToolError(t, result.IsError)
			rows := result.StructuredContent["trades"].([]any)
			row := rows[0].(map[string]any)
			value, present := row["venueTradeId"]
			if present != (venueTradeID != "") || (present && value != venueTradeID) {
				t.Fatalf("%s venueTradeId=%v present=%v, want %q", tool, value, present, venueTradeID)
			}
		}
	}
}

func listRowsFixture() *listRowsSource {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &listRowsSource{
		fakeSource: &fakeSource{},
		balances: store.BalanceListPage{Rows: []store.BalanceListRow{{
			Balance:       domain.Balance{Account: "acc-1", Asset: "AAPL", AverageEntryPrice: "10", AccountCurrency: "USD"},
			UnrealizedPnl: "6",
		}, {
			Balance:                 domain.Balance{Account: "acc-1", Asset: "MSFT", AverageEntryPrice: "10", AccountCurrency: "USD"},
			UnrealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
		}, {Balance: domain.Balance{Account: "acc-1", Asset: "USD"}}}, Total: 3},
		orders: backend.OrderListPage{Rows: []backend.OrderListRow{{
			Order: domain.Order{
				At: at, ExternalID: "order-1", Account: "acc-1", BaseAsset: "BTC",
				QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity,
				AmountValue: "1", Status: domain.OrderStatusSubmitted, Source: domain.SourceMCP,
			},
			DisplayPrice: "101.30", Signed: true, VenueConnection: "conn-1",
		}}, Total: 4},
		trades: store.TradeListPage{Rows: []store.TradeListRow{{
			Trade: domain.Trade{
				At: at, ExternalID: "trade-1", Order: "order-1", Account: "acc-1",
				BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideBuy,
				Quantity: "1", Price: "101.2", LockPrice: "101.3", Source: domain.SourceMCP,
			},
			VenueConnection: "conn-1",
		}}, Total: 2},
		accounts: store.AccountListPage{Rows: []store.AccountListRow{{
			Account: domain.Account{Code: "acc-1", Title: "Account One"}, PositionCount: 2, VenueAccess: true,
		}}, Total: 3},
		groups: store.GroupListPage{Rows: []store.GroupListRow{{
			Group: domain.AccountGroup{Code: "desk-a", Title: "Desk A"}, AccountCount: 1,
		}}, Total: 1},
	}
}

// jsonValue decodes wire JSON into a generic value, so two bodies compare by
// their keys and values whatever their key order.
func jsonValue(t *testing.T, wire []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(wire, &v); err != nil {
		t.Fatalf("decode %s: %v", wire, err)
	}
	return v
}

func TestListToolsOverMCP(t *testing.T) {
	src := listRowsFixture()
	noBlock := domain.AccountBlockState{Source: domain.AccountBlockSourceNone}
	for _, tc := range []struct {
		tool string
		rest map[string]any
	}{
		{"list_orders", map[string]any{
			"orders": []httpx.OrderDTO{httpx.ToOrderRowDTO(src.orders.Rows[0])}, "total": 4,
		}},
		{"list_trades", map[string]any{
			"trades": []httpx.TradeDTO{httpx.ToTradeRowDTO(src.trades.Rows[0])}, "total": 2,
		}},
		{"list_balances", map[string]any{
			"balances": []httpx.BalanceDTO{httpx.ToBalanceRowDTO(src.balances.Rows[0]), httpx.ToBalanceRowDTO(src.balances.Rows[1]), httpx.ToBalanceRowDTO(src.balances.Rows[2])}, "total": 3,
		}},
		{"list_accounts", map[string]any{
			"accounts": []httpx.AccountDTO{httpx.ToAccountRowDTO(src.accounts.Rows[0], noBlock)}, "total": 3,
		}},
		{"list_groups", map[string]any{
			"groups": []httpx.GroupDTO{httpx.ToGroupRowDTO(src.groups.Rows[0])}, "total": 1,
		}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			res := callTool[map[string]any](t, src, tc.tool, map[string]any{})
			requireNotToolError(t, res.IsError)
			want, err := json.Marshal(tc.rest)
			if err != nil {
				t.Fatal(err)
			}
			// The structured content is the REST list body: the same list key,
			// the same row keys and values, and the same total.
			if !reflect.DeepEqual(jsonValue(t, res.Wire), jsonValue(t, want)) {
				t.Fatalf("%s structured content\n got: %s\nwant: %s", tc.tool, res.Wire, want)
			}
		})
	}

	t.Run("unknown-sort-column", func(t *testing.T) {
		src := listRowsFixture()
		res := callTool[map[string]any](t, src, "list_orders", map[string]any{
			"sort": map[string]any{"column": "nope"},
		})
		requireToolError(t, res.IsError)
		if text := textContent(res.Content); !strings.HasPrefix(text, "validation: ") {
			t.Fatalf("tool error = %q, want a validation error", text)
		}
		if src.reads != 0 {
			t.Fatalf("Source read %d time(s) after a rejected sort column", src.reads)
		}
	})
}

func TestListToolsSessionContract(t *testing.T) {
	src := listRowsFixture()
	ctx := testCtx(t)
	session, closeSession := officerSession(t, ctx, src)
	defer closeSession()

	t.Run("tools-list", func(t *testing.T) {
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		listed := make(map[string]bool, len(list.Tools))
		for _, tool := range list.Tools {
			listed[tool.Name] = true
		}
		for _, name := range []string{"list_orders", "list_trades", "list_balances", "list_accounts", "list_groups"} {
			if !listed[name] {
				t.Errorf("tools/list has no %s", name)
			}
		}
	})

	t.Run("limit-as-string", func(t *testing.T) {
		// A limit sent as the JSON string "10" never reaches the tool, so it
		// does not pass through toolError: the framework guard decodes typed
		// arguments before calling the tool body. A decoding failure is a
		// JSON-RPC protocol error, not a tool result with IsError.
		res, err := session.CallTool(ctx, &sdkmcp.CallToolParams{
			Name:      "list_orders",
			Arguments: map[string]any{"limit": "10"},
		})
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("string limit: result=%+v, got %v, want JSON-RPC invalid params", res, err)
		}
		if !strings.Contains(err.Error(), "cannot unmarshal") || !strings.Contains(err.Error(), "limit") {
			t.Fatalf("string limit error = %v, want the SDK's argument decoding error", err)
		}
		if src.reads != 0 {
			t.Fatalf("Source read %d time(s) for a string limit", src.reads)
		}
	})
}

func TestListBalancesIncludesClosedAndHeldOnlyRows(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"multi", "single"} {
		t.Run(mode, func(t *testing.T) {
			// Seed through the session's own store: a second one on the same
			// database would compete with its writes for SQLite's file lock.
			var st store.Store
			_, session, _ := standaloneSession(t, mode, func(_ context.Context, own store.Store, _ node.Node) error {
				st = own
				return nil
			})
			ctx := testCtx(t)
			realm, err := st.ForRealm(ctx, domain.DefaultRealm)
			if err != nil {
				t.Fatal(err)
			}
			const foreign = "foreign-account"
			for _, account := range []domain.AccountID{"default", foreign} {
				if mode == "single" && account == "default" {
					continue
				}
				if _, err := realm.CreateAccount(ctx, domain.Account{Code: account}); err != nil {
					t.Fatal(err)
				}
			}
			for _, asset := range []string{"CASH", "CLOSED", "HELD", "SHORT"} {
				if _, err := realm.CreateAsset(ctx, domain.Asset{Code: asset}); err != nil {
					t.Fatal(err)
				}
			}
			at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			values := []domain.Balance{
				{Account: "default", Asset: "CASH", Available: "17", Held: "0", Incoming: "0"},
				{Account: "default", Asset: "CLOSED", Available: "0", Held: "0", Incoming: "0", RealizedPnl: "138.66"},
				{Account: "default", Asset: "HELD", Available: "0", Held: "3", Incoming: "0"},
				{Account: "default", Asset: "SHORT", Available: "0", Held: "0", Incoming: "0",
					ShortProceeds: []domain.ShortProceeds{{Currency: "HELD", Amount: "5.00"}, {Currency: "CASH", Amount: "2"}}},
				{Account: foreign, Asset: "CASH", Available: "1", Held: "0", Incoming: "0"},
			}
			for _, b := range values {
				b.UpdatedAt = at
				if err := realm.UpsertBalance(ctx, b); err != nil {
					t.Fatal(err)
				}
			}
			result, wire := callSessionTool(t, session, "list_balances", map[string]any{})
			requireNotToolError(t, result.IsError)
			var page listBalancesWire
			if err := json.Unmarshal(wire, &page); err != nil {
				t.Fatal(err)
			}
			want := values
			if mode == "single" {
				want = values[:4]
				denied, _ := callSessionTool(t, session, "list_balances", map[string]any{"account": map[string]any{"fragments": []string{"", foreign, ""}, "anchorStart": true, "anchorEnd": true}})
				message := textContent(denied.Content)
				if !denied.IsError || !strings.HasPrefix(message, "validation: single-account mode") || strings.Contains(message, foreign) {
					t.Fatalf("foreign account refusal = %s", message)
				}
				unfiltered, rows := callSessionTool(t, session, "list_balances", map[string]any{"account": map[string]any{"fragments": []string{""}, "anchorStart": true, "anchorEnd": true}})
				requireNotToolError(t, unfiltered.IsError)
				var emptyMatch listBalancesWire
				if err := json.Unmarshal(rows, &emptyMatch); err != nil || emptyMatch.Total != len(want) {
					t.Fatalf("empty matcher = %s, error %v", rows, err)
				}
				for _, match := range []map[string]any{
					{"fragments": []string{"a"}},
					{"fragments": []string{"e", "a"}},
					{"fragments": []string{"de", "lt"}, "anchorStart": true, "anchorEnd": true},
					{"fragments": []string{"default"}, "anchorStart": true, "anchorEnd": true},
				} {
					res, wire := callSessionTool(t, session, "list_balances", map[string]any{
						"account": match, "sort": map[string]any{"column": "asset"}, "page": 2, "limit": 1,
					})
					requireNotToolError(t, res.IsError)
					var filtered listBalancesWire
					if err := json.Unmarshal(wire, &filtered); err != nil || filtered.Total != 4 ||
						len(filtered.Balances) != 1 || filtered.Balances[0].Account != "default" || filtered.Balances[0].Asset != "CLOSED" {
						t.Fatalf("account filter %+v page 2 = %s, error %v", match, wire, err)
					}
				}
			}

			if page.Total != len(want) || len(page.Balances) != len(want) {
				t.Fatalf("page = %s", wire)
			}
			var raw struct {
				Balances []map[string]any `json:"balances"`
			}
			if err := json.Unmarshal(wire, &raw); err != nil {
				t.Fatal(err)
			}
			for i, b := range want {
				bucket := []any{}
				if b.Asset == "SHORT" {
					bucket = []any{map[string]any{"currency": "CASH", "amount": "2", "costBasis": ""}, map[string]any{"currency": "HELD", "amount": "5.00", "costBasis": ""}}
				}
				assertUnvaluedBalance(t, raw.Balances[i], map[string]any{
					"accountArchived": false,
					"account":         b.Account.String(), "asset": b.Asset, "available": b.Available, "held": b.Held, "incoming": b.Incoming,
					"averageEntryPrice": "", "realizedPnl": b.RealizedPnl, "realizedPnlHaltReason": "",
					"accountCurrency": "", "updatedAt": "2026-01-02T03:04:05Z", "shortProceeds": bucket,
				})
				r := page.Balances[i]
				if r.Account != b.Account.String() || r.Asset != b.Asset || r.Available != b.Available || r.Held != b.Held || r.Incoming != b.Incoming || r.RealizedPnl != b.RealizedPnl {
					t.Fatalf("row %d = %+v, want %+v", i, r, b)
				}
			}
		})
	}
}
