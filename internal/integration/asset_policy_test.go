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
	"encoding/json"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestArchivedAccountBeforeMissingAsset(t *testing.T) {
	t.Parallel()
	svc, _ := controlPlaneTools(t)
	ctx := systemCtx()
	if _, err := svc.CreateAccount(ctx, domain.Account{Code: "desk"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetAccountStatus(ctx, "desk", domain.AccountStatusArchived); err != nil {
		t.Fatal(err)
	}
	router := restRouter(t, svc, nil)
	operator := domain.Caller{Source: domain.SourceAPI, Principal: domain.PrincipalOperator}
	for _, tc := range []struct{ path, body string }{
		{"/limits/rate", `{"scope":"account_asset","account":"desk","asset":"NEW","windowMs":1000,"maxOrders":10}`},
		{"/limits/order-size", `{"scope":"account_underlying_asset","account":"desk","asset":"NEW","maxQuantity":"3"}`},
		{"/limits/position", `{"scope":"account_asset","account":"desk","asset":"NEW","maxPosition":"1"}`},
		{"/accounts/desk/adjustments", `{"type":"deposit","asset":"NEW","balance":{"mode":"absolute","value":"10"}}`},
	} {
		res := restCall(t, router, operator, "POST", tc.path+"?missingAccount=reject&missingAsset=reject", tc.body)
		if res.status != 409 || res.code != "conflict" {
			t.Errorf("%s = %d %s, want 409 conflict", tc.path, res.status, res.body)
		}
	}
}

func TestAssetRegistrationRequiresConsent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/accounts", `{"code":"new-account","currency":"NEW"}`, 201},
		{"POST", "/groups", `{"code":"new-group","currency":"NEW"}`, 201},
		{"PUT", "/accounts/desk/currency", `{"currency":"NEW"}`, 200},
		{"PUT", "/groups/desks/currency", `{"currency":"NEW"}`, 200},
		{"PUT", "/groups/-/default/currency", `{"currency":"NEW"}`, 200},
		{"POST", "/limits/rate?missingAccount=create", `{"scope":"account_asset","account":"absent","asset":"NEW","windowMs":1000,"maxOrders":10}`, 201},
		{"POST", "/limits/order-size", `{"scope":"underlying_asset","asset":"NEW","maxQuantity":"3"}`, 201},
		{"PUT", "/limits/position?missingAccount=reject", `{"scope":"account_asset","account":"desk","asset":"NEW","maxPosition":"1"}`, 200},
		{"PUT", "/limits/rate?missingAccount=create", `{"scope":"account_asset","account":"absent","asset":"NEW","windowMs":1000,"maxOrders":10}`, 200},
		{"PUT", "/limits/order-size?missingAccount=create", `{"scope":"account_underlying_asset","account":"absent","asset":"NEW","maxQuantity":"3"}`, 200},
		{"POST", "/limits/position?missingAccount=create", `{"scope":"account_asset","account":"absent","asset":"NEW","maxPosition":"1"}`, 201},
		{"POST", "/accounts/absent/adjustments?missingAccount=create", `{"type":"deposit","asset":"NEW","balance":{"mode":"absolute","value":"10"}}`, 201},
		{"PUT", "/accounts/absent/balances/realized-pnl?missingAccount=create", `{"asset":"NEW","realizedPnl":"1"}`, 200},
		{"PUT", "/market-data/instances/{id}/instruments", `{"externalSymbol":"NEWQ","baseAsset":"NEW","quoteAsset":"OTHER","manualPrice":"","enabled":true}`, 200},
		{"PUT", "/trading/connections/{id}/instruments", `{"externalSymbol":"NEWQ","baseAsset":"NEW","quoteAsset":"OTHER","enabled":true}`, 200},
	} {
		t.Run(tc.path, func(t *testing.T) {
			svc, _ := controlPlaneTools(t)
			ctx := systemCtx()
			switch {
			case strings.HasPrefix(tc.path, "/trading/"):
				trading, _, _, id := tradingControlPlaneTools(t)
				svc = trading
				tc.path = strings.Replace(tc.path, "{id}", id.String(), 1)
			case strings.HasPrefix(tc.path, "/market-data/"):
				instance, err := svc.CreateMarketDataInstance(ctx, domain.MarketDataInstance{
					Provider: domain.MarketDataProviderBinance, Enabled: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				tc.path = strings.Replace(tc.path, "{id}", instance.ExternalID.String(), 1)
			default:
				if _, err := svc.CreateAccount(ctx, domain.Account{Code: "desk"}, domain.MissingAssetReject); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := svc.CreateGroup(ctx, domain.AccountGroup{Code: "desks"}, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			router := restRouter(t, svc, nil)
			operator := domain.Caller{Source: domain.SourceAPI, Principal: domain.PrincipalOperator}
			call := func(policy string, status int) restAnswer {
				t.Helper()
				path := tc.path
				if policy != "" {
					sep := "?"
					if strings.Contains(path, "?") {
						sep = "&"
					}
					path += sep + "missingAsset=" + policy
				}
				res := restCall(t, router, operator, tc.method, path, tc.body)
				if res.status != status {
					t.Fatalf("%s = %d, want %d: %s", path, res.status, status, res.body)
				}
				return res
			}
			checkCode := func(code string, want int) {
				t.Helper()
				assets, err := svc.ListAssets(ctx)
				if err != nil {
					t.Fatal(err)
				}
				count := 0
				for _, a := range assets {
					if a.Code == code {
						count++
					}
				}
				audit, err := svc.ListAudit(ctx, 100)
				if err != nil {
					t.Fatal(err)
				}
				created := 0
				for _, row := range audit {
					if row.Action == domain.AuditActionCreateAsset && row.Asset == code {
						if row.Detail.Code != domain.AuditDetailCreateAssetOnRequest {
							t.Fatalf("asset %s registration reason = %s", code, row.Detail.Code)
						}
						created++
					}
				}
				if count != want || created != want {
					t.Fatalf("assets %d, create audit %d, want %d", count, created, want)
				}
			}
			check := func(want int) {
				t.Helper()
				checkCode("NEW", want)
				if strings.Contains(tc.body, "OTHER") {
					checkCode("OTHER", want)
				}
			}
			for _, bad := range []string{"", "%20create", "create&missingAsset=reject"} {
				call(bad, 422)
			}
			for _, policy := range []string{"reject", "create"} {
				body := tc.body
				code := "NEW"
				if strings.Contains(body, "OTHER") {
					code = "OTHER"
				}
				tc.body = strings.Replace(body, code, "BAD CODE", 1)
				requireValidationREST(t, "malformed asset", call(policy, 422))
				tc.body = body
			}
			if strings.Contains(tc.path, "missingAccount=create") {
				path := tc.path
				tc.path = strings.Replace(path, "missingAccount=create", "missingAccount=reject", 1)
				if res := call("create", 404); res.code != "account_missing" {
					t.Fatalf("account refusal: %s", res.body)
				}
				check(0)
				if res := call("reject", 404); res.code != "asset_missing" {
					t.Fatalf("asset must be checked first: %s", res.body)
				}
				tc.path = path
			}
			rejected := call("reject", 404)
			var wire struct{ Error struct{ Code, Asset string } }
			if err := json.Unmarshal([]byte(rejected.body), &wire); err != nil || wire.Error.Code != "asset_missing" || wire.Error.Asset != "NEW" {
				t.Fatalf("refusal: %s", rejected.body)
			}
			check(0)
			if res := restCall(t, router, operator, "GET", "/accounts/absent", ""); res.status != 404 {
				t.Fatalf("asset refusal left an account: %s", res.body)
			}
			call("create", tc.status)
			check(1)
			call("", 422)
			if tc.method == "PUT" && !strings.Contains(tc.path, "realized-pnl") {
				call("reject", tc.status)
				check(1)
			}
		})
	}
}

func TestMCPAssetRegistrationRequiresConsent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"create_group", map[string]any{"code": "desks", "currency": "NEW"}},
		{"set_account_currency", map[string]any{"account": "desk", "currency": "NEW"}},
		{"add_limit", map[string]any{"policy": "rate_limit", "scope": "asset", "asset": "NEW", "windowMs": 1000, "maxOrders": 10}},
		{"add_limit", map[string]any{"policy": "order_size_limit", "scope": "underlying_asset", "asset": "NEW", "maxQuantity": "1"}},
		{"add_limit", map[string]any{"policy": "position_limit", "scope": "account_asset", "account": "desk", "missingAccount": "reject", "asset": "NEW", "maxPosition": "1"}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			svc, src := controlPlaneTools(t)
			if _, err := svc.CreateAccount(systemCtx(), domain.Account{Code: "desk"}, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			refused := func(tool, want string) {
				t.Helper()
				result := callTool[map[string]any](t, src, tool, tc.args)
				if !result.IsError || !strings.HasPrefix(textContent(result.Content), want+":") {
					t.Fatalf("%v: want %s, got %s", tc.args, want, textContent(result.Content))
				}
			}
			refused(tc.tool, "validation")
			tc.args["missingAsset"] = "maybe"
			refused(tc.tool, "validation")
			if tc.tool == "add_limit" {
				tc.args["asset"] = "BAD CODE"
				for _, policy := range []string{"reject", "create"} {
					tc.args["missingAsset"] = policy
					refused(tc.tool, "validation")
					refused("update_limit", "validation")
				}
				tc.args["asset"] = "NEW"
			}
			tc.args["missingAsset"] = "reject"
			refused(tc.tool, "asset_missing")
			if tc.tool == "add_limit" {
				refused("update_limit", "not_found")
			}
			tc.args["missingAsset"] = "create"
			callToolOK(t, src, tc.tool, tc.args)
			if tc.tool == "add_limit" {
				delete(tc.args, "missingAsset")
				refused("update_limit", "validation")
				for _, policy := range []string{"reject", "create"} {
					tc.args["missingAsset"] = policy
					callToolOK(t, src, "update_limit", tc.args)
				}
			}
		})
	}
}

func TestAgentAssetConsentCannotLoosen(t *testing.T) {
	t.Parallel()
	svc, _, src, id := tradingControlPlaneTools(t)
	for _, policy := range []string{"reject", "create"} {
		for tool, args := range map[string]map[string]any{
			"create_account": {"code": "fresh", "currency": "NEW"},
			"apply_adjustment": {
				"account": "desk", "missingAccount": "reject",
				"adjustment": map[string]any{"type": "deposit", "asset": "NEW"},
			},
			"set_trading_instrument": {
				"connection": id.String(), "externalSymbol": "NEWQ",
				"baseAsset": "NEW", "quoteAsset": "OTHER", "enabled": true,
			},
		} {
			args["missingAsset"] = policy
			requireLooseningRefused(t, tool, callTool[map[string]any](t, src, tool, args))
		}
	}
	assets, err := svc.ListAssets(systemCtx())
	if err != nil {
		t.Fatal(err)
	}
	for _, asset := range assets {
		if asset.Code == "NEW" || asset.Code == "OTHER" {
			t.Fatalf("agent registered %s", asset.Code)
		}
	}
}
