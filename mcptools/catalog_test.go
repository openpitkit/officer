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

package mcptools

import (
	"reflect"
	"testing"

	"go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/mcp/catalog"
)

func openCatalog() catalog.Catalog {
	reg := mcp.NewToolRegistry()
	RegisterTools(reg, nil)
	return reg.Catalog()
}

// TestCatalogParity pins the exact command set and per-command metadata.
func TestCatalogParity(t *testing.T) {
	want := []catalog.CatalogCommand{
		{
			Name:             "health",
			Title:            "Health",
			AgentDescription: "Report Pit Officer deployment health (engine version/profile/liveness, store reachability).",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "get_account_state",
			Title:            "Get account state",
			AgentDescription: "Read an account, its risk barriers and the realm-wide duplicate order limit.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "get_limits",
			Title:            "Get limits",
			AgentDescription: "List risk barriers by account or for all accounts. Always include the realm-wide duplicate order limit.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "get_spot_funds_limit_mode",
			Title:            "Get Spot Funds limit mode",
			AgentDescription: "Read the global Spot Funds limit mode and the accounts a P&L bound blocks for want of a currency.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "get_order",
			Title:            "Get order",
			AgentDescription: "Read one order by id with its approval envelope and fills.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "get_audit",
			Title:            "Get audit",
			AgentDescription: "Read recent control-plane audit-log entries.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "list_orders",
			Title:            "List orders",
			AgentDescription: "List orders with filters, including the trading-connection filter, sorting and paging.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "list_trades",
			Title:            "List trades",
			AgentDescription: "List trades with filters, including the trading-connection filter, sorting and paging.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "list_balances",
			Title:            "List balances",
			AgentDescription: "Filter Positions by account, group, asset, amounts or update time. Sort and page through matching rows, including those with only held funds or only realized P&L. Positions show unrealized P&L when available.",
			Mutating:         false, Protective: false, Implemented: true, DefaultEnabled: true,
		},
		{
			Name:             "list_accounts",
			Title:            "List accounts",
			AgentDescription: "List accounts with filters, including the trading-connection filter, sorting and paging.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "list_groups",
			Title:            "List groups",
			AgentDescription: "List account groups with filters, including the trading-connection filter, sorting and paging.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "check_order",
			Title:            "Check order",
			AgentDescription: "Preview the current pre-trade verdict (accept, review or reject) without creating an order or reserving funds.",
			Mutating:         false,
			Protective:       false,
			Implemented:      true,
			DefaultEnabled:   true,
		},
		{
			Name:             "add_limit",
			Title:            "Add limit",
			AgentDescription: "Add a risk barrier at a new address. A duplicate returns limit_exists. update_limit changes an existing barrier.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "update_limit",
			Title:            "Update limit",
			AgentDescription: "Tighten an existing risk barrier or switch Spot Funds back to Check funds. For keyed policies, a missing barrier returns not_found. add_limit creates a new barrier.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "create_account",
			Title:            "Create account",
			AgentDescription: "Create an account with a code, an optional title and an optional currency; refused for an agent.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "update_account",
			Title:            "Update account",
			AgentDescription: "Archived accounts refuse edits. Change an account's code and title; a code change is refused while it or its group is blocked, its group carries a group-scoped P&L bound, or it carries its own barrier.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "set_account_status",
			Title:            "Set account status",
			AgentDescription: "Archive without changing the block. Refused for unfinished orders, reservations, fee duties, single-account defaults or any rate limit. Agents cannot request active, even as a no-op.",
			Mutating:         true, Protective: true, Implemented: true, DefaultEnabled: false,
		},
		{
			Name:             "delete_account",
			Title:            "Delete account",
			AgentDescription: "Delete an account; refused if archived, while it or its group is blocked, its group carries a group-scoped P&L bound, it carries its own barrier, or a rate barrier is configured.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "arm_killswitch",
			Title:            "Block an account",
			AgentDescription: "Block an existing account immediately. MCP cannot unblock it.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "set_account_currency",
			Title:            "Set account currency",
			AgentDescription: "Set or clear an account's realized P&L currency.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "apply_adjustment",
			Title:            "Apply adjustment",
			AgentDescription: "Apply a withdrawal, venue fee or correction that lowers the balances of an account's own currency; any other asset, a raise, any shortProceeds object, or a change of the average entry price or realized P&L is refused for an agent.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "create_asset",
			Title:            "Create asset",
			AgentDescription: "Create an asset with a code, an optional title and an optional asset class.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "update_asset",
			Title:            "Update asset",
			AgentDescription: "Change an asset's code, title and asset class; a code change is refused while a barrier references the asset.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "delete_asset",
			Title:            "Delete asset",
			AgentDescription: "Delete an asset; refused while a barrier references it, and always with force.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "create_group",
			Title:            "Create group",
			AgentDescription: "Create an account group with a code, an optional title, an optional currency and optional notes.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "update_group",
			Title:            "Update group",
			AgentDescription: "Change an account group's code and title.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "delete_group",
			Title:            "Delete group",
			AgentDescription: "Delete an account group; refused while it is blocked, carries a group-scoped P&L bound, or a rate barrier is configured.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "set_market_data_instrument",
			Title:            "Set market-data instrument",
			AgentDescription: "Enable or disable one configured market-data instrument; an enable is refused for an agent.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "submit_order",
			Title:            "Submit order",
			AgentDescription: "Submit an order locally for a pre-trade decision without sending it to a venue.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "submit_drop_copy_order",
			Title:            "Submit drop-copy order",
			AgentDescription: "Submit a drop-copy order through the normal policy pipeline while ignoring policy rejects and existing account or group kill-switch blocks; policies retain normal state changes, id is optional and the store assigns it when omitted, and no lifecycle event is signed.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "confirm_execution",
			Title:            "Confirm execution",
			AgentDescription: "Record confirmation history for an untouched workflow order.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "cancel",
			Title:            "Cancel",
			AgentDescription: "Cancel an untouched workflow order from Officer's recorded approval.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
		{
			Name:             "report_fill",
			Title:            "Report fill",
			AgentDescription: "Apply an execution report - a fill, a commission or a lifecycle status - to an order; attested on an ordinary order, signed unless eSign is off, and unattested on a drop-copy order.",
			Mutating:         true,
			Protective:       true,
			Implemented:      true,
			DefaultEnabled:   false,
		},
	}

	want = append(want,
		catalog.CatalogCommand{Name: "send_paper_order", Title: "Send paper order", AgentDescription: "Run pre-trade risk checks and send an accepted order to a paper venue.", Mutating: true, Protective: false, Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "send_live_order", Title: "Send live order", AgentDescription: "Run pre-trade risk checks and send an accepted order to a live venue with real money. An Execution connection handles the order inside Officer and nothing reaches a venue.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "get_trading", Title: "Get trading", AgentDescription: "Read trading providers and connections.", Mutating: false, Protective: false, Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "get_credential_storage", Title: "Get credential storage", AgentDescription: "Read whether stored credentials are sealed and which hold plaintext keys.", Mutating: false, Protective: false, Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "create_trading_connection", Title: "Create trading connection", AgentDescription: "Create a trading connection with write-only credentials; refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "update_trading_connection", Title: "Update trading connection", AgentDescription: "Update a trading connection label or write-only credentials; a credential change is refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "set_trading_connection_enabled", Title: "Set trading connection enabled", AgentDescription: "Enable or disable a trading connection; an enable is refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "check_trading_connection", Title: "Check trading connection", AgentDescription: "Check the venue identity and status of a trading connection.", Mutating: false, Protective: false, Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "set_trading_instrument", Title: "Set trading instrument", AgentDescription: "Set a trading instrument mapping; refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "delete_trading_instrument", Title: "Delete trading instrument", AgentDescription: "Delete a trading instrument mapping; refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "verify_trading_symbol", Title: "Verify trading symbol", AgentDescription: "Verify whether a venue symbol exists and is tradable.", Mutating: false, Protective: false, Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "search_trading_symbols", Title: "Search trading symbols", AgentDescription: "Search venue symbols for a trading connection.", Mutating: false, Protective: false, Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "grant_trading_access", Title: "Grant trading access", AgentDescription: "Grant an Officer account access to a trading connection, or an account group where the server offers account groups; refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "revoke_trading_access", Title: "Revoke trading access", AgentDescription: "Revoke the access of an Officer account to a trading connection, or of an account group where the server offers account groups; revoking the last sender of a connection with no fee account on a provider with unlinked fees is refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "set_trading_fee_account", Title: "Set trading fee account", AgentDescription: "Set the Officer account receiving unlinked venue fees; refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "clear_trading_fee_account", Title: "Clear trading fee account", AgentDescription: "Clear the Officer account receiving unlinked venue fees; refused for an agent.", Mutating: true, Protective: true, Implemented: true, DefaultEnabled: false},
		catalog.CatalogCommand{Name: "list_trading_destinations", Title: "List trading destinations", AgentDescription: "List the trading destinations available to an Officer account.", Mutating: false, Protective: false, Implemented: true, DefaultEnabled: true},
	)
	want = append(want,
		catalog.CatalogCommand{Name: "get_test_execution_policy", Title: "Get execution policy", AgentDescription: "Read an Execution connection's execution policy.", Implemented: true, DefaultEnabled: true},
		catalog.CatalogCommand{Name: "set_test_execution_policy", Title: "Set execution policy", AgentDescription: "Replace only an Execution connection's execution policy.", Mutating: true, Protective: true, Implemented: true},
	)

	if got := openCatalog().All(); !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog parity mismatch\nwant: %#v\ngot:  %#v", want, got)
	}
}

func TestImplementedDescriptorOrder(t *testing.T) {
	reg := mcp.NewToolRegistry()
	RegisterTools(reg, nil)
	var got []string
	for _, d := range reg.Descriptors() {
		switch d.Name {
		case "confirm_order_review", "retry_order_review", "cancel_order_review":
			t.Fatalf("review must remain status-only; registered tool %q", d.Name)
		}
		if d.Register != nil {
			got = append(got, d.Name)
		}
	}
	want := []string{
		"health",
		"get_account_state",
		"get_limits",
		"get_spot_funds_limit_mode",
		"get_order",
		"get_audit",
		"list_orders",
		"list_trades",
		"list_balances",
		"list_accounts",
		"list_groups",
		"check_order",
		"add_limit",
		"update_limit",
		"create_account",
		"update_account",
		"set_account_status",
		"delete_account",
		"arm_killswitch",
		"set_account_currency",
		"apply_adjustment",
		"create_asset",
		"update_asset",
		"delete_asset",
		"create_group",
		"update_group",
		"delete_group",
		"set_market_data_instrument",
		"submit_order",
		"submit_drop_copy_order",
		"confirm_execution",
		"cancel",
		"report_fill",
	}
	want = append(want, "send_paper_order", "send_live_order", "get_trading", "get_credential_storage", "create_trading_connection", "update_trading_connection", "set_trading_connection_enabled", "check_trading_connection", "set_trading_instrument", "delete_trading_instrument", "verify_trading_symbol", "search_trading_symbols", "grant_trading_access", "revoke_trading_access", "set_trading_fee_account", "clear_trading_fee_account", "list_trading_destinations")
	want = append(want, "get_test_execution_policy", "set_test_execution_policy")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("implemented tool order mismatch\nwant: %#v\ngot:  %#v", want, got)
	}
}

func TestEffectiveMerge(t *testing.T) {
	cat := openCatalog()
	stored := map[string]bool{
		"health":       false,
		"update_limit": true,
		"nonexistent":  true,
	}
	eff := cat.Effective(stored)

	if len(eff) != len(cat.All()) {
		t.Fatalf("effective size: want %d, got %d", len(cat.All()), len(eff))
	}
	if eff["health"] != false {
		t.Errorf("health override not applied: %v", eff["health"])
	}
	if eff["update_limit"] != true {
		t.Errorf("update_limit override not applied: %v", eff["update_limit"])
	}
	if eff["add_limit"] {
		t.Errorf("add_limit should default off, got %v", eff["add_limit"])
	}
	if eff["get_limits"] != true {
		t.Errorf("get_limits should default on, got %v", eff["get_limits"])
	}
	if _, ok := eff["nonexistent"]; ok {
		t.Errorf("stale stored name leaked into effective map")
	}
}

func TestEnabledForAndLookup(t *testing.T) {
	cat := openCatalog()
	if cat.EnabledFor("check_order", nil) != true {
		t.Error("check_order should default enabled")
	}
	if cat.EnabledFor("submit_order", nil) != false {
		t.Error("submit_order should default disabled")
	}
	if cat.EnabledFor("submit_order", map[string]bool{"submit_order": true}) != true {
		t.Error("stored override should enable submit_order")
	}
	if cat.EnabledFor("unknown", nil) != false {
		t.Error("unknown command should resolve to disabled")
	}
	if _, ok := cat.Lookup("health"); !ok {
		t.Error("health must be in the catalogue")
	}
	if _, ok := cat.Lookup("unknown"); ok {
		t.Error("unknown must not be in the catalogue")
	}
}
