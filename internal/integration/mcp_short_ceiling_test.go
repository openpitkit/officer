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
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

type positionWriteDriver = limitWriteDriver[domain.LimitPosition]

// ceilingAgent is an agent over MCP beside account desk and asset ETH, whose
// position barriers the operator stores.
type ceilingAgent struct {
	positionWriteDriver
	service *backend.Service
}

func newCeilingAgent(t *testing.T, stored ...domain.LimitPosition) ceilingAgent {
	t.Helper()
	service, src := controlPlaneTools(t)
	if _, err := service.CreateAccount(systemCtx(), domain.Account{Code: "desk"}, domain.MissingAssetReject); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateAsset(systemCtx(), domain.Asset{Code: "ETH"}); err != nil {
		t.Fatal(err)
	}
	a := ceilingAgent{positionLimitDriver(t, service, src), service}
	// Written by hand: the driver's own body comes from the converter under test.
	a.body = func(limit domain.LimitPosition) map[string]any {
		return map[string]any{"positionLimit": map[string]any{
			"mode": "reject", "scope": "account_asset", "account": "desk", "asset": limit.Asset,
			"maxPosition": limit.MaxPosition, "maxShort": limit.MaxShort,
		}}
	}
	a.store(stored...)
	return a
}

func (a ceilingAgent) store(limits ...domain.LimitPosition) {
	a.t.Helper()
	for _, limit := range limits {
		if _, err := a.service.PutPositionLimit(systemCtx(), limit, domain.LimitWriteReplace, domain.MissingAccountReject, domain.MissingAssetReject); err != nil {
			a.t.Fatal(err)
		}
	}
}

// arguments addresses the reject barrier of desk and ETH; more overrides or
// adds arguments, and a nil value leaves one out.
func (a ceilingAgent) arguments(more map[string]any) map[string]any {
	in := map[string]any{
		"policy": "position_limit", "scope": "account_asset", "account": "desk", "asset": "ETH",
		"missingAccount": "reject", "missingAsset": "reject",
	}
	maps.Copy(in, more)
	maps.DeleteFunc(in, func(_ string, value any) bool { return value == nil })
	return in
}

func (a ceilingAgent) requireStored(want ...domain.LimitPosition) {
	a.t.Helper()
	if got := a.stored(); !slices.Equal(got, want) {
		a.t.Fatalf("stored %+v, want %+v", got, want)
	}
}

// refused requires the code and no change of a barrier, an asset or the audit.
func (a ceilingAgent) refused(tool string, more map[string]any, code string) {
	a.t.Helper()
	type state struct {
		audit  []domain.AuditRow
		assets bool
	}
	read := func() state {
		a.t.Helper()
		audit, err := a.service.ListAudit(systemCtx(), 500)
		if err != nil {
			a.t.Fatal(err)
		}
		_, created := storedAsset(a.t, a.service, "ADA")
		return state{audit, created}
	}
	before, in := read(), a.arguments(more)
	a.refuses(tool, in, code, a.stored()...)
	if after := read(); !reflect.DeepEqual(before, after) {
		a.t.Fatalf("refused %s %v left %+v, want %+v", tool, in, after, before)
	}
}

func (a ceilingAgent) accepted(tool string, more map[string]any, want domain.LimitPosition, kept ...domain.LimitPosition) {
	a.t.Helper()
	verb := map[string]string{"add_limit": "added", "update_limit": "set"}[tool]
	a.accepts(tool, a.arguments(more), "position_limit account_asset "+verb, want, kept...)
}

func reviewCeilings(maxPosition, maxShort string) domain.LimitPosition {
	limit := ceilings("desk", "ETH", maxPosition, maxShort)
	limit.Mode = domain.RuleModeReviewWithHold
	return limit
}

func ceilingArguments(maxPosition, maxShort any) map[string]any {
	return map[string]any{"maxPosition": maxPosition, "maxShort": maxShort}
}

const smallestStep = "0.0000000000000000000000000001"

// An agent creates no barrier with maxShort, whatever else the call says.
func TestAddLimitRefusesShortCeiling(t *testing.T) {
	t.Parallel()
	a := newCeilingAgent(t)
	for _, maxPosition := range []any{nil, "", "0", "5"} {
		for _, maxShort := range []string{"0", smallestStep, "3"} {
			for _, more := range []map[string]any{
				{}, {"missingAsset": nil}, {"missingAsset": "bogus"},
				{"asset": "ADA", "missingAsset": "create"}, {"asset": "ADA", "missingAsset": "reject"},
			} {
				in := ceilingArguments(maxPosition, maxShort)
				maps.Copy(in, more)
				a.refused("add_limit", in, "loosening_refused")
			}
		}
	}
	for _, in := range []map[string]any{ceilingArguments(nil, nil), ceilingArguments("", ""), ceilingArguments(nil, "")} {
		a.refused("add_limit", in, "validation")
	}
	a.requireStored()
	a.accepted("add_limit", ceilingArguments("5", nil), ceilings("desk", "ETH", "5", ""))
	a.refused("add_limit", ceilingArguments("4", nil), "limit_exists")
	a.refused("update_limit", ceilingArguments("5", "0"), "loosening_refused")
	a.accepted("update_limit", ceilingArguments("5", ""), ceilings("desk", "ETH", "5", ""))
	a.accepted("add_limit", map[string]any{"asset": "ADA", "missingAsset": "create", "maxPosition": "0", "maxShort": ""},
		ceilings("desk", "ADA", "0", ""), ceilings("desk", "ETH", "5", ""))
}

func TestUpdateLimitShortCeiling(t *testing.T) {
	t.Parallel()
	const loosening = "loosening_refused"
	type step struct {
		in   map[string]any
		code string
		// want is the stored barrier of an accepted call.
		want [2]string
	}
	for _, tc := range []struct {
		name   string
		stored domain.LimitPosition
		steps  []step
	}{
		{"both", ceilings("desk", "ETH", "5", "3"), []step{
			{in: ceilingArguments("5", "3."+strings.Repeat("0", 27)+"1"), code: loosening},
			{in: ceilingArguments("5", nil), code: loosening},
			{in: ceilingArguments("5", ""), code: loosening},
			{in: ceilingArguments("6", "2"), code: loosening},
			{in: ceilingArguments(nil, "3"), code: loosening},
			{in: ceilingArguments("", "2"), code: loosening},
			{in: ceilingArguments(nil, nil), code: "validation"},
			{in: ceilingArguments("", ""), code: "validation"},
			{in: ceilingArguments("5", "-1"), code: "validation"},
			{in: ceilingArguments("5", "3"), want: [2]string{"5", "3"}},
			{in: ceilingArguments("5", "0"), want: [2]string{"5", "0"}},
			{in: ceilingArguments("5", smallestStep), code: loosening},
			{in: ceilingArguments("5", nil), code: loosening},
		}},
		{"short only", ceilings("desk", "ETH", "", "3"), []step{
			{in: ceilingArguments("4", nil), code: loosening},
			{in: ceilingArguments("", "3.0"), want: [2]string{"", "3.0"}},
			{in: ceilingArguments(nil, "2"), want: [2]string{"", "2"}},
			{in: ceilingArguments("9", "2"), want: [2]string{"9", "2"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newCeilingAgent(t, tc.stored)
			for _, s := range tc.steps {
				if s.code != "" {
					a.refused("update_limit", s.in, s.code)
					continue
				}
				a.accepted("update_limit", s.in, ceilings("desk", "ETH", s.want[0], s.want[1]))
			}
		})
	}
}

// A review barrier is another key: it lends its maxShort to no reject one.
func TestShortCeilingBesideReview(t *testing.T) {
	t.Parallel()
	review := reviewCeilings("", "3")
	a := newCeilingAgent(t, review)
	a.refused("add_limit", ceilingArguments(nil, "3"), "loosening_refused")
	a.refused("add_limit", ceilingArguments(nil, "2"), "loosening_refused")
	a.refused("update_limit", ceilingArguments(nil, "2"), "not_found")
	a.requireStored(review)
	reject := ceilings("desk", "ETH", "", "5")
	a.store(reject)
	a.requireStored(reject, review)
	a.accepted("update_limit", ceilingArguments(nil, "4"), ceilings("desk", "ETH", "", "4"), review)
}

// The rule does not depend on the funds mode: a maxShort added while
// track_only checks no funds would loosen the later switch to enforce.
func TestShortCeilingInEveryFundsMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.SpotFundsLimitMode{
		domain.SpotFundsLimitModeReviewWithHold, domain.SpotFundsLimitModeReviewWithoutHold, domain.SpotFundsLimitModeTrackOnly,
	} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			a := newCeilingAgent(t)
			putSpotFundsLimitMode(t, a.service, mode)
			requireSpotFundsLimitMode(t, a.service, mode)
			a.refused("add_limit", ceilingArguments(nil, "3"), "loosening_refused")
			a.store(ceilings("desk", "ETH", "5", "3"))
			a.refused("update_limit", ceilingArguments("5", "4"), "loosening_refused")
			a.refused("update_limit", ceilingArguments("5", nil), "loosening_refused")
			lowered := ceilings("desk", "ETH", "5", "2")
			a.accepted("update_limit", ceilingArguments("5", "2"), lowered)
			callToolOK(t, a.src, "update_limit", spotFundsLimitModeIn("enforce"))
			requireSpotFundsLimitMode(t, a.service, domain.SpotFundsLimitModeEnforce)
			a.requireStored(lowered)
			a.refused("update_limit", ceilingArguments("5", "3"), "loosening_refused")
		})
	}
}

func TestShortCeilingReads(t *testing.T) {
	t.Parallel()
	a := newCeilingAgent(t, ceilings("desk", "ETH", "", "3"), reviewCeilings("7", ""))
	const want = `[{"mode":"reject","scope":"account_asset","account":"desk","asset":"ETH","maxPosition":"","maxShort":"3"},
		{"mode":"review_with_hold","scope":"account_asset","account":"desk","asset":"ETH","maxPosition":"7","maxShort":""}]`
	for _, tool := range []string{"get_limits", "get_account_state"} {
		var out struct {
			Limits struct {
				PositionLimits json.RawMessage `json:"positionLimits"`
			} `json:"limits"`
		}
		if err := json.Unmarshal(callToolOK(t, a.src, tool, map[string]any{"account": "desk"}), &out); err != nil {
			t.Fatal(err)
		}
		assertTradingWire(t, out.Limits.PositionLimits, want)
	}
}

// A losing buy-back takes free money below zero, and the next short sale is
// refused for that reason, not for funds or for the position limit.
func TestShortSaleRestrictionSurfaces(t *testing.T) {
	t.Parallel()
	app, session, _ := standaloneSession(t, "multi")
	router, err := app.BuildServeHandler(nil, "/mcp")
	must(t, "router", err)
	rest := func(method, path, body string, status int) string {
		t.Helper()
		got := restCall(t, router, auth.SystemCaller(), method, "http://localhost:8787/api/v1"+path, body)
		if got.status != status {
			t.Fatalf("%s %s = %d %s, want %d", method, path, got.status, got.body, status)
		}
		return got.body
	}
	for _, code := range []string{"USD", "AAPL"} {
		rest(http.MethodPost, "/assets", `{"code":"`+code+`"}`, http.StatusCreated)
	}
	rest(http.MethodPost, "/accounts?missingAsset=reject", `{"code":"desk","currency":"USD"}`, http.StatusCreated)
	rest(http.MethodPost, "/accounts/desk/adjustments?missingAccount=reject&missingAsset=reject",
		`{"type":"correction","asset":"USD","balance":{"mode":"absolute","value":"250"}}`, http.StatusCreated)
	rest(http.MethodPost, "/limits/position?missingAccount=reject&missingAsset=reject",
		`{"scope":"account_asset","account":"desk","asset":"AAPL","maxShort":"10"}`, http.StatusCreated)
	order := func(side, quantity, price string) map[string]any {
		return map[string]any{
			"account": "desk", "baseAsset": "AAPL", "quoteAsset": "USD", "side": side,
			"amountKind": "quantity", "amountValue": quantity, "price": price,
		}
	}
	refusal := func(code, reason, details string) httpx.OrderRejectDTO {
		return httpx.OrderRejectDTO{Code: code, Scope: "order", Policy: "SpotFundsPolicy", Reason: reason, Details: details}
	}
	check := func(in map[string]any, want httpx.OrderRejectDTO) {
		t.Helper()
		body, err := json.Marshal(in)
		must(t, "encode order", err)
		res, wire := callSessionTool(t, session, "check_order", in)
		if res.IsError {
			t.Fatalf("check_order: %s", textContent(res.Content))
		}
		var checked struct{ Check json.RawMessage }
		must(t, "decode check", json.Unmarshal([]byte(rest(http.MethodPost, "/orders/check", string(body), http.StatusOK)), &checked))
		for surface, raw := range map[string]json.RawMessage{"REST": checked.Check, "MCP": wire} {
			var got struct {
				Verdict string
				Rejects []httpx.OrderRejectDTO
			}
			must(t, "decode verdict", json.Unmarshal(raw, &got))
			if got.Verdict != "reject" || !slices.Equal(got.Rejects, []httpx.OrderRejectDTO{want}) {
				t.Fatalf("%s %v = %s, want %+v", surface, in, raw, want)
			}
		}
	}
	type submission struct{ ID, Verdict string }
	submit := func(in map[string]any) submission {
		t.Helper()
		in["mode"] = "immediate"
		body, err := json.Marshal(in)
		must(t, "encode order", err)
		var out submission
		must(t, "decode submission", json.Unmarshal([]byte(
			rest(http.MethodPost, "/orders/submit?missingAccount=reject&missingAsset=reject", string(body), http.StatusCreated)), &out))
		return out
	}
	check(order("sell", "11", "100"), refusal("position_limit_exceeded", "position limit exceeded", `asset "AAPL", side short, projected worst-case position -11, limit 10`))
	for _, in := range []map[string]any{order("sell", "2", "100"), order("buy", "2", "300")} {
		if got := submit(in); got.Verdict != "accept" {
			t.Fatalf("submit %v = %+v", in, got)
		}
	}
	restricted := refusal("short_sale_restriction", "short sale while free funds are negative", `the sale opens or extends a short, asset "USD": available -150, held 0`)
	check(order("sell", "1", "100"), restricted)
	check(order("buy", "1", "100"), refusal("insufficient_funds", "spot funds insufficient", `asset "USD": available -150, requested 100`))

	rest(http.MethodPut, "/mcp-access/submit_order", `{"enabled":true}`, http.StatusOK)
	in := order("sell", "1", "100")
	in["mode"], in["missingAccount"] = "immediate", "reject"
	res, wire := callSessionTool(t, session, "submit_order", in)
	if res.IsError {
		t.Fatalf("submit_order: %s", textContent(res.Content))
	}
	var agent submission
	must(t, "decode submit_order", json.Unmarshal(wire, &agent))
	for surface, got := range map[string]submission{"REST": submit(order("sell", "1", "100")), "MCP": agent} {
		var stored struct {
			Events []struct{ Rejects []httpx.OrderRejectDTO }
		}
		raw := rest(http.MethodGet, "/orders/"+got.ID, "", http.StatusOK)
		must(t, "decode order", json.Unmarshal([]byte(raw), &stored))
		if got.Verdict != "reject" || len(stored.Events) == 0 ||
			!slices.Equal(stored.Events[len(stored.Events)-1].Rejects, []httpx.OrderRejectDTO{restricted}) {
			t.Fatalf("%s submission %+v stored %s, want %+v", surface, got, raw, restricted)
		}
	}
}
