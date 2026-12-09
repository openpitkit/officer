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
	} {
		t.Run(tc.path, func(t *testing.T) {
			svc, _ := controlPlaneTools(t)
			ctx := systemCtx()
			if _, err := svc.CreateAccount(ctx, domain.Account{Code: "desk"}, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CreateGroup(ctx, domain.AccountGroup{Code: "desks"}, domain.MissingAssetReject); err != nil {
				t.Fatal(err)
			}
			router := restRouter(t, svc, nil)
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
				res := restCall(t, router, personalREST, tc.method, path, tc.body)
				if res.status != status {
					t.Fatalf("%s = %d, want %d: %s", path, res.status, status, res.body)
				}
				return res
			}
			check := func(want int) {
				t.Helper()
				assets, err := svc.ListAssets(ctx)
				if err != nil {
					t.Fatal(err)
				}
				count := 0
				for _, a := range assets {
					if a.Code == "NEW" {
						count++
					}
				}
				audit, err := svc.ListAudit(ctx, 100)
				if err != nil {
					t.Fatal(err)
				}
				created := 0
				for _, row := range audit {
					if row.Action == domain.AuditActionCreateAsset && row.Asset == "NEW" {
						created++
					}
				}
				if count != want || created != want {
					t.Fatalf("assets %d, create audit %d, want %d", count, created, want)
				}
			}
			for _, bad := range []string{"", "%20create", "create&missingAsset=reject"} {
				call(bad, 422)
			}
			rejected := call("reject", 404)
			var wire struct{ Error struct{ Code, Asset string } }
			if err := json.Unmarshal([]byte(rejected.body), &wire); err != nil || wire.Error.Code != "asset_missing" || wire.Error.Asset != "NEW" {
				t.Fatalf("refusal: %s", rejected.body)
			}
			check(0)
			if res := restCall(t, router, personalREST, "GET", "/accounts/absent", ""); res.status != 404 {
				t.Fatalf("asset refusal left an account: %s", res.body)
			}
			call("create", tc.status)
			check(1)
			call("", 422)
		})
	}
}

func TestMCPAssetRegistrationRequiresConsent(t *testing.T) {
	t.Parallel()
	_, src := controlPlaneTools(t)
	args := map[string]any{"code": "desk", "currency": "NEW"}
	for policy, want := range map[string]string{"": "validation", "reject": "asset_missing"} {
		if policy == "" {
			delete(args, "missingAsset")
		} else {
			args["missingAsset"] = policy
		}
		result := callTool[map[string]any](t, src, "create_group", args)
		if !result.IsError || !strings.HasPrefix(textContent(result.Content), want+":") {
			t.Fatalf("%q: %s", policy, textContent(result.Content))
		}
	}
	args["missingAsset"] = "create"
	callToolOK(t, src, "create_group", args)
}
