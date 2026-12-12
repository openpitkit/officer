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
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// positionCeilingsText is the text every tool that reads or changes a position
// barrier carries.
const positionCeilingsText = "A position_limit barrier carries maxPosition, maxShort or both; " +
	"an unset ceiling is empty, and zero is a value. maxPosition bounds the absolute position on both sides. " +
	"maxShort permits sales beyond the holdings, down to that depth below zero. " +
	"Within one rule mode the smaller of the two bounds such a sale. Each mode acts on its own: " +
	"reject refuses, and the review modes send the order to review. " +
	"A maxShort in any mode lifts only the availability check of the sold asset: the settlement side of the sale " +
	"still follows the funds mode, as a negative price needs money. " +
	"Removing the last maxShort restores insufficient_funds in enforce. " +
	"A buy within the part of the open short that the asset's positive incoming, usually from open buys, " +
	"does not cover yet is not refused for funds in any mode; " +
	"only the rest needs money, checked per the funds mode. " +
	"A working buy-back holds its whole cost without that check, and releases no short-sale proceeds until its fill, " +
	"so free money can go negative while it works, even when it is profitable, and after a losing one. " +
	"While free money in a currency is negative, a sale that opens or extends a short settled in it " +
	"triggers short_sale_restriction per the funds mode. "

// limitGapsText is the text every tool that writes a limit carries.
const limitGapsText = "What the limits do not see: a rate_limit asset is the settlement asset of an order, " +
	"so a limit on BTC does not stop BTC/USD orders; order_size_limit bounds one order at a time, does not compare its price " +
	"with the market, and refuses a market order with order_value_calculation_failed when maxNotional applies to an amount " +
	"given as a quantity or maxQuantity to one given as a volume; P&L leaves out venue fees booked as adjustments, " +
	"such as those of Alpaca; OpenAlgo reports no commission and its fills only when the order ends, and eToro " +
	"reports no commission on sells. "

func TestDisabledToolErrorsAreTextOnly(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	registry, closeRegistry := officerSession(t, ctx, &fakeSource{})
	defer closeRegistry()
	list, err := registry.ListTools(ctx, nil)
	if err != nil || len(list.Tools) == 0 || list.NextCursor != "" {
		t.Fatalf("complete tool catalogue: %v, %v", list, err)
	}
	disabled := make(map[string]bool)
	for _, tool := range list.Tools {
		disabled[tool.Name] = true
	}
	session, closeSession := officerSession(t, ctx, &fakeSource{disabledCommands: disabled})
	defer closeSession()
	for _, tool := range list.Tools {
		t.Run(tool.Name, func(t *testing.T) {
			result, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: tool.Name})
			if err != nil {
				t.Fatal(err)
			}
			requireDisabledNotice(t, result.IsError, result.Content, tool.Name)
			// A client validates structuredContent against the success schema even on error.
			if result.StructuredContent != nil {
				t.Fatalf("unexpected structured output on refusal: %#v", result.StructuredContent)
			}
		})
	}
}

func TestServerToolSnapshot(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	session, closeSession := officerSession(t, ctx, &fakeSource{})
	defer closeSession()

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	want := []struct {
		name        string
		description string
	}{
		{
			name: "health",
			description: "Report Pit Officer deployment health: per-node " +
				"engine version, build profile and liveness, and store reachability, " +
				"schema version and path. Read-only status only - exposes no secrets " +
				"and no order-flow control.",
		},
		{
			name: "get_account_state",
			description: "Return the account row and its account-scoped risk barriers alongside the realm-wide duplicate order limit. " +
				"list_accounts carries the account P&L and its pnlHaltReason; missing_fx means a trade, " +
				"commission or proceeds release needed a quote to the account currency that was missing. " +
				"See list_balances and its unrealizedPnlMissingQuotes for currently missing quotes. " +
				"For balances with neither an average entry price nor halted P&L, ask an operator to inspect Market data. " +
				"An operator adds the pair under Market data, restarts the feeds, waits for its quote, then uses adjustments " +
				"to restore all lost average entry prices and short proceeds costs, then halted position realized P&L, " +
				"then resets account realized P&L and unblocks the account last if this stop blocked it. " +
				"Each barrier has the fields add_limit and update_limit take, the rate window as windowMs " +
				"in milliseconds. Rate, order-size, position and P&L-bound barriers carry " +
				"read-only mode: reject, review_without_hold or review_with_hold. " +
				"add_limit and update_limit address only their reject barriers. MCP deletes no barrier. " +
				positionCeilingsText + "An agent can only keep or lower a stored maxShort, through update_limit. " +
				"Read-only - no secrets, no order-flow control.",
		},
		{
			name: "get_limits",
			description: "Return the realm-wide duplicate order limit even with an account filter. " +
				"Return risk barriers and P&L-bound currencies for the selected accounts. " +
				"Each barrier has the fields add_limit and update_limit take, " +
				"the rate window as windowMs in milliseconds. Rate, order-size, position and " +
				"P&L-bound barriers carry read-only mode: reject, review_without_hold or " +
				"review_with_hold. add_limit and update_limit address only their reject barriers. " +
				"MCP deletes no barrier. " + positionCeilingsText + "An agent can only keep or lower a stored maxShort, through update_limit. " +
				"Read-only - no secrets, no order-flow control.",
		},
		{
			name: "get_spot_funds_limit_mode",
			description: "Return the global Spot Funds limit mode and the accounts a Spot Funds " +
				"P&L bound blocks for want of a currency. On a shortfall, enforce refuses, " +
				"review_with_hold requests review with a full hold, review_without_hold requests " +
				"review without a pending hold, and track_only records the hold even into negative " +
				"available funds. stored=false means no row and the default enforce. P&L-bound, " +
				"rate, order-size and position barriers apply in all four modes. " +
				"A sale of an asset under a position barrier's maxShort is bounded by it, not by holdings. " +
				"A buy within the part of the open short that the asset's positive incoming, usually from " +
				"open buys, does not cover yet is not refused for funds in any mode; only the rest needs money, " +
				"checked per the funds mode. " +
				"accountsWithoutCurrency lists the visible accounts " +
				"with no effective realized P&L currency that a Spot Funds P&L bound applies " +
				"to: their P&L halts, so the bound blocks them. Read-only - no secrets, no order-flow control.",
		},
		{
			name: "get_order",
			description: "Return one order addressed by its id: its " +
				"status, its 1:1 signed approval (when issued), and its fills with " +
				"their display prices, plus a review object while it awaits operator review. " +
				"Read-only - no secrets, no order-flow control. " +
				"The opaque pre-trade lock is never exposed; only backend-derived " +
				"display prices are.",
		},
		{
			name: "get_audit",
			description: "Return recent control-plane audit entries (default 50, " +
				"max 500). Read-only - no secrets, no order-flow control.",
		},
		{
			name: "list_orders",
			description: listToolDescription(
				"Return one page of orders; each row is the order row of the REST order list.",
				"account (exact account code), source, side (buy | sell), status (order "+
					"statuses), baseAsset and quoteAsset (text match), amount and price "+
					"(decimal range), at (time range)",
				"account, amountValue, at, baseAsset, price, quoteAsset, side, source, status",
			),
		},
		{
			name: "list_trades",
			description: listToolDescription(
				"Return one page of trades; each row is the trade row of the REST trade list.",
				"account, baseAsset and quoteAsset (text match), id (exact trade id), side "+
					"(buy | sell), source, at (time range), quantity, price and lockPrice "+
					"(decimal range)",
				"account, at, baseAsset, lockPrice, price, quantity, quoteAsset, side, source",
			),
		},
		{
			name: "list_balances",
			description: "Return one page of balances from the Positions page, including held-only, proceeds-only and P&L-only rows. " +
				"Read-only - no secrets, no order-flow control. Filters: account and asset " +
				"(text matcher objects), group, available, held, incoming, averageEntryPrice, realizedPnl, includeUnsetRealizedPnl, includeHaltedRealizedPnl and updatedAt. Sort by account, asset, available, held, incoming, realizedPnl or updatedAt. Paging: limit rows per page (default 50, capped at 500) " +
				"and a 1-based page; total counts matching rows before paging. " +
				"A position (averageEntryPrice set, realizedPnlHaltReason set, or a short in the account-currency asset with foreign proceeds) carries " +
				"exactly one of unrealizedPnl or unrealizedPnlHaltReason. Unrealized P&L " +
				"is in accountCurrency, computed by the engine's rule from owned holdings " +
				"and resolved marks, including counted proceeds currencies, at request time. A halt means the value cannot be " +
				"computed, never zero: missing_account_currency requires an account currency; " +
				"missing_fx requires direct or reverse marks for unrealizedPnlMissingQuotes, which appears only for that halt; missing_cost_basis requires " +
				"an average entry price or proceeds cost; arithmetic_overflow means a value is " +
				"outside SDK decimal range. Cash rows carry neither field. This is a " +
				"snapshot; a later order may see a newer quote. updatedAt remains the " +
				"holdings timestamp. Neither unrealized P&L nor shortProceeds can be sorted or filtered. " +
				"An invalid input or a quote-read failure fails the read.",
		},
		{
			name: "list_accounts",
			description: listToolDescription(
				"Return one page of accounts; each row is the account row of the REST "+
					"account list, its block joined with its group's.",
				"group (exact group code; an empty string selects accounts in no group), "+
					"code (code or title) and blockReason (text match), status (active | "+
					"blocked), position (open-position count range), pnl (P&L bounds in "+
					"pnl.currency) with includeUnsetPnl and includeHaltedPnl",
				"blockReason, code, group, positionCount, status, title, venueAccess",
			),
		},
		{
			name: "list_groups",
			description: listToolDescription(
				"Return one page of account groups; each row is the group row of the REST "+
					"group list. The first page also carries the default group when it "+
					"matches the filters, outside the limit and the total.",
				"code (code or title), notes and blockReason (text match), status (active "+
					"| blocked), position (open-position count range), account "+
					"(member-account count range)",
				"accountCount, blockReason, code, notes, positionCount, status, title, venueAccess",
			),
		},
		{
			name: "check_order",
			description: "Preview the current pre-trade verdict (accept, review or reject) without creating an order or reserving funds. " +
				"The result includes the would-be lock price, any review marks or rejects, and any would-be account block. " +
				"On review, held indicates whether a permitted submission with the same risk result would reserve funds. A disabled or unauthorized submit_order creates no order.",
		},
		{
			name: "add_limit",
			description: "Create a risk barrier at a new address and return it as stored. " +
				"If a barrier already exists at that address, limit_exists is returned and nothing changes. " +
				"update_limit changes a stored barrier. " +
				"The policy argument accepts rate_limit, order_size_limit, position_limit, " +
				"spot_funds_pnl_bounds_kill_switch (realized P&L), " +
				"spot_funds_unrealized_pnl_bounds_kill_switch (unrealized P&L) and " +
				"spot_funds_total_pnl_bounds_kill_switch (total P&L). " +
				"The other arguments are that kind's fields. A field of another kind is refused with validation. " +
				"Writes to rate, order-size, position and P&L-bound policies address the reject " +
				"barrier and refuse a mode argument. Review barriers are read-only for an agent. " +
				"Anything that loosens risk is refused with loosening_refused and changes nothing. " +
				"A new account_underlying_asset or account_settlement_asset cap " +
				"must be no higher than the underlying_asset or settlement_asset cap on " +
				"the same asset that it overrides. A new account_group or account P&L " +
				"bound must be in the currency of, and no looser than, the bound it takes " +
				"over from. A group takes over from the global bound, and an account takes " +
				"over from its currently applicable bound. An account P&L bound must use the account's effective " +
				"currency: its own, else its group's, else the default group's. A different " +
				"bound currency or no resolved currency is refused with pnl_bound_currency_mismatch. " +
				"A new position barrier carries no maxShort: a maxShort here, zero included, is refused with loosening_refused. " +
				"The first reject order-size barrier is refused while any rate-limit barrier is configured. " +
				limitGapsText +
				"Mutates Officer control-plane config; protected and disabled by default.",
		},
		{
			name: "update_limit",
			description: "Change the risk barrier stored at the given address and return it as stored. " +
				"For keyed policies, if no barrier exists there, not_found is returned. add_limit creates a new barrier. " +
				"The policy argument accepts rate_limit, order_size_limit, position_limit, " +
				"spot_funds_pnl_bounds_kill_switch (realized P&L), " +
				"spot_funds_unrealized_pnl_bounds_kill_switch (unrealized P&L) and " +
				"spot_funds_total_pnl_bounds_kill_switch (total P&L), or spot_funds_limit_mode. " +
				"The other arguments are that kind's fields. A field of another kind is refused with validation. " +
				"Writes to rate, order-size, position and P&L-bound policies address the reject " +
				"barrier and refuse a mode argument. Review barriers are read-only for an agent. " +
				"Anything that loosens risk is refused with loosening_refused and changes nothing. " +
				"For rate_limit, the maximum order count cannot increase. The broker and asset " +
				"scopes require an unchanged window; the account and account_asset scopes require a " +
				"window at least as long. For order_size_limit, existing caps cannot be removed or raised. " +
				"For position_limit, the call replaces the whole barrier: send both current ceilings to keep them. " +
				"maxPosition can be added, kept or lowered. An existing maxShort can only be kept or lowered; " +
				"adding, raising or removing it is refused. A call with neither ceiling returns validation before loosening_refused. " +
				positionCeilingsText +
				"For a P&L-bound kill switch, the currency cannot change and existing bounds cannot be removed. " +
				"The lower bound can only stay the same or rise, and the upper bound can only stay the same or fall. " +
				"An account P&L bound must use the account's effective " +
				"currency: its own, else its group's, else the default group's. A different " +
				"bound currency or no resolved currency is refused with pnl_bound_currency_mismatch. " +
				"spot_funds_limit_mode is global and takes the one field mode. This tool " +
				"accepts enforce or track_only and refuses a switch down to track_only with " +
				"loosening_refused. review_with_hold and review_without_hold are set through " +
				"REST or the panel; this tool returns validation for either. Switching to enforce " +
				"resets no balance. P&L-bound, rate, order-size and position barriers apply in " +
				"all four modes. No barrier can be removed. " +
				limitGapsText +
				"Mutates Officer control-plane config; protected and disabled by default.",
		},
		{
			name: "create_account",
			description: "Create an account with a code, an optional title and an " +
				"optional realized P&L currency. Without its own currency the account " +
				"inherits its group's, then the default group's; with no tier set it " +
				"tracks no realized P&L. The create is refused with " +
				"loosening_refused, as a new account starts unblocked, with no " +
				"barrier of its own and no balance or P&L history, so it could bring " +
				"back a code that was deleted or renamed away. Mutates Officer " +
				"control-plane config; protected and disabled by default.",
		},
		{
			name: "update_account",
			description: "Archived accounts refuse edits with conflict. Change an account's code and title; the title replaces the " +
				"stored one and an empty title clears it. A code change is refused with " +
				"loosening_refused when the account is blocked, when it is in a blocked " +
				"group or in a group with a group-scoped Spot Funds P&L bound, or when " +
				"it carries a rate-limit, order-size, position or Spot Funds P&L barrier of its " +
				"own. Mutates Officer control-plane config; protected and disabled by " +
				"default.",
		},
		{
			name:        "set_account_status",
			description: "Change an account's administrative status without changing its kill switch. Archival conflicts with unfinished orders, reservations, explicit or implicit fee duties and single-account defaults. Any stored rate limit prevents an agent from changing status. Requesting active always returns loosening_refused to an agent, even when already active. Mutates Officer control-plane config. Protected and disabled by default.",
		},
		{
			name: "delete_account",
			description: "Delete an account. An archived account returns loosening_refused even with force. An account with dependent rows is refused " +
				"with has_dependents unless force deletes them with it; a trading " +
				"connection's fee account is refused with conflict, even with force. " +
				"The delete is refused with loosening_refused, even with force, when " +
				"the account is blocked, when it is in a blocked group or in a group " +
				"with a group-scoped Spot Funds P&L bound, when it carries a " +
				"rate-limit, order-size, position or Spot Funds P&L barrier of its own, or while " +
				"any rate-limit barrier is configured. Force-deleting removes the " +
				"account's venue-fee adjustments, so fees it received may be booked " +
				"again to the connection's current fee account on the next restart. " +
				"Mutates Officer control-plane config; protected and disabled by default.",
		},
		{
			name:        "arm_killswitch",
			description: "Block an existing account immediately, with an optional reason. An account with its own block is unchanged, including its reason and source. An account blocked only by its group receives its own block and an audit row, which remain after the group is unblocked. The block refuses every new order, including one that reduces a position. It does not cancel orders already sent: they stay at the venue, can still fill and must be cancelled there. Only an operator can unblock the account. Protected and disabled by default.",
		},
		{
			name: "set_account_currency",
			description: "Set or clear an account's own realized P&L currency; an " +
				"empty currency clears it, so the account inherits its group's, then " +
				"the default group's, and tracks no realized P&L when no tier is set. " +
				"A change of the account's effective currency is refused with " +
				"currency_change_blocked while the account holds any non-zero " +
				"balance, position, cost-basis, position P&L or short-sale proceeds, " +
				"a position P&L halt or an active order, or while a Spot Funds P&L " +
				"bound applies to it; a first effective currency may keep the " +
				"available cash already held in it. The change would reset a " +
				"non-zero or halted realized P&L of the account to 0, so it is " +
				"refused with loosening_refused while the account has one. Mutates " +
				"Officer control-plane config; protected and disabled by default.",
		},
		{
			name: "apply_adjustment",
			description: "Apply an adjustment to an account's balances of one asset " +
				"through the engine and return the recorded adjustment. An agent may " +
				"only lower the balance (available), held and incoming of the " +
				"account's own currency, each set to a value (absolute) or changed " +
				"by one (delta), given as exact decimal strings: another asset, a " +
				"position included, an account without a currency of its own, a " +
				"delta above zero or an absolute above the field's current value " +
				"refuses the whole adjustment with loosening_refused and changes " +
				"nothing, and so does an averageEntryPrice or a realizedPnl other " +
				"than the current one, or any realizedPnl while the position's P&L " +
				"calculation is halted, as it would restart it. A structurally valid shortProceeds object is refused with loosening_refused, even for zero or a stated costBasis. costBasis is the signed cost of the whole resulting amount in account currency. Null counts as absent. A bound " +
				"constrains the value the adjustment results in, not the change: a " +
				"result outside it records the adjustment as rejected with a " +
				"structured reason and changes no balance, a policy outcome rather " +
				"than an error. An adjustment that changes nothing, such as one " +
				"naming no field, is not recorded and returns no adjustment. Mutates " +
				"account balances; protected and disabled by default.",
		},
		{
			name: "create_asset",
			description: "Create an asset with a code, an optional title and the " +
				"optional code of an existing asset class. Mutates Officer " +
				"control-plane config; protected and disabled by default.",
		},
		{
			name: "update_asset",
			description: "Change an asset's code, title and asset class; the title " +
				"and the asset class replace the stored ones, and an omitted or empty " +
				"one clears it. A code change is refused with loosening_refused while " +
				"a rate-limit, order-size or position barrier references the asset or a Spot " +
				"Funds P&L bound is denominated in it. Mutates Officer control-plane " +
				"config; protected and disabled by default.",
		},
		{
			name: "delete_asset",
			description: "Delete an asset. With force, MCP always returns loosening_refused " +
				"because force would also delete dependent balances, orders, trades, " +
				"adjustments and barriers. Without force, a rate-limit, order-size or " +
				"position barrier referencing the asset or a Spot Funds P&L bound " +
				"denominated in it also causes loosening_refused. Otherwise, MCP returns " +
				"has_dependents if the asset is an account or group currency, is the " +
				"currency of short-sale proceeds (balance_short_proceeds), or has " +
				"other dependents such as balances or market-data or trading instruments. " +
				"Mutates Officer control-plane config; protected and disabled by default.",
		},
		{
			name: "create_group",
			description: "Create an account group with a code, an optional title, an " +
				"optional realized P&L currency and optional notes. A member account " +
				"without its own currency inherits the group's, then the default " +
				"group's; without a currency the group tier stays unset. The code - is " +
				"reserved for the default group and refused with validation. Mutates " +
				"Officer control-plane config; protected and disabled by default.",
		},
		{
			name: "update_group",
			description: "Change an account group's code and title; the title " +
				"replaces the stored one and an empty title clears it. The default " +
				"group cannot be changed, and the code - is reserved for it and refused " +
				"with validation. Mutates Officer control-plane config; protected and " +
				"disabled by default.",
		},
		{
			name: "delete_group",
			description: "Delete an account group. Its member accounts leave the group " +
				"and keep their trading and compliance history. The delete is refused " +
				"with loosening_refused, even with force, when the group is blocked, " +
				"when it carries a group-scoped Spot Funds P&L bound, or while any " +
				"rate-limit barrier is configured; it is refused with " +
				"currency_change_blocked, even with force, when leaving would " +
				"change the effective currency of a member carrying protected state, including short-sale proceeds. " +
				"The group's trading access grants are deleted with it; its former " +
				"members keep only their own. The default group cannot be deleted. " +
				"Mutates Officer control-plane config; protected and disabled by default.",
		},
		{
			name: "set_market_data_instrument",
			description: "Enable or disable one configured market-data instrument. " +
				"An enable is refused with loosening_refused, as it widens the quotes " +
				"the engine prices orders with. Mutates Officer control-plane config " +
				"only; protected and disabled by default.",
		},
		{
			name: "submit_order",
			description: "Submit an order locally for a pre-trade decision without sending it to a venue. " +
				"Returns the approval envelope. A permitted submission that returns review records awaiting_review pending operator approval. " +
				"Protected and disabled by default. Returns optional alertFailure (step and message) when the order succeeded but its alert failed.",
		},
		{
			name: "submit_drop_copy_order",
			description: "Submit a drop-copy order through the normal policy pipeline " +
				"while ignoring policy rejects and existing account or group kill-switch " +
				"blocks. Policies retain their normal state changes. The id is optional; " +
				"when omitted, the store assigns it. No lifecycle event is signed. " +
				"Mutates engine state; protected and disabled by default.",
		},
		{
			name: "confirm_execution",
			description: "Record confirmation history for a workflow order from the " +
				"signed hold approval Officer recorded at submit. The shortcut is " +
				"rejected after execution-report activity; protected and disabled by " +
				"default.",
		},
		{
			name: "cancel",
			description: "Cancel an untouched workflow order from the signed hold " +
				"approval Officer recorded at submit. Call only after the venue " +
				"has confirmed the cancellation: Officer sends nothing to the venue and " +
				"releases the reserve at once, so while the order still trades there the same " +
				"money can pay for another one. Optional caller-reported " +
				"leavesQuantity is recorded verbatim when supplied. For quantity " +
				"orders, the SDK receives the stored base reserve. For volume orders, " +
				"it receives the quote budget left after recorded trades, capped by " +
				"the stored base reserve at the lock price. After execution-report " +
				"activity, the shortcut is unavailable. " +
				"Protected and disabled by default.",
		},
		{
			name: "report_fill",
			description: "Apply an execution report - a fill, a commission or a " +
				"lifecycle status - to an order returned by submit_order or " +
				"submit_drop_copy_order; the instrument, account and side come from " +
				"the order. A report on an ordinary order is signed and attested " +
				"fail-closed and returns its attestation, unsigned under eSign-off; a " +
				"report on a drop-copy order stays unsigned and returns no " +
				"attestation, because drop-copy never enforced a pre-trade verdict. " +
				"filled and partially_filled carry a fill. The terminal statuses are " +
				"rejected, rolled_back, filled and cancelled. For quantity orders, " +
				"the SDK receives the stored base reserve. For volume orders, it " +
				"receives the quote budget left after recorded trades, capped by the " +
				"stored base reserve at the lock price. A report on a terminal order " +
				"is refused with " +
				"terminal_order, on a venue-linked order with venue_order_managed, " +
				"and a repeated id with conflict. Mutates engine state; protected " +
				"and disabled by default.",
		},
	}
	want = append(want,
		struct {
			name        string
			description string
		}{name: "send_paper_order", description: "Run pre-trade risk checks and send an accepted order to a paper venue. Review defers venue delivery until operator approval. Returns the approval and " +
			"acknowledged, refused or unknown send outcome. Mutating and enabled by " +
			"default; the operator can disable it. send_live_order is the live " +
			"counterpart. Returns optional alertFailure (step and message) when " +
			"the order succeeded but its alert failed."},
		struct {
			name        string
			description string
		}{name: "send_live_order", description: "Run pre-trade risk checks and send an accepted order to a live venue with real money. An Execution connection handles the order inside Officer and nothing reaches a venue. Review defers venue delivery until operator approval. Returns " +
			"the approval and acknowledged, refused or unknown send outcome. " +
			"Mutating, protected and disabled by default. Returns optional " +
			"alertFailure (step and message) when the order succeeded but its alert failed."},
		struct {
			name        string
			description string
		}{name: "get_trading", description: "Read trading providers and connections. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "get_credential_storage", description: "Report whether stored credentials are sealed under the master key and, when they are not, whether trading connections or market-data sources hold keys in plain text. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "create_trading_connection", description: "Create a trading connection with write-only credentials. The create is refused with loosening_refused, as a new connection widens what can be sent. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "update_trading_connection", description: "Update a trading connection label or write-only credentials. A credential change is refused with loosening_refused, as it restarts the trading runtime and so brings unavailable connections back. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "set_trading_connection_enabled", description: "Enable or disable a trading connection. An enable is refused with loosening_refused, as it widens what can be sent. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "check_trading_connection", description: "Check the venue identity and status of a trading connection. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "set_trading_instrument", description: "Set a trading instrument mapping. The change is refused with loosening_refused, as a mapping decides what can be sent and which asset a venue fee is booked in. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "delete_trading_instrument", description: "Delete a trading instrument mapping. The delete is refused with loosening_refused, as a mapping decides what can be sent and which asset a venue fee is booked in. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "verify_trading_symbol", description: "Verify whether a venue symbol exists and is tradable. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "search_trading_symbols", description: "Search venue symbols for a trading connection. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "grant_trading_access", description: "Grant an Officer account access to a trading connection, or an account group where the server offers account groups. The grant is refused with loosening_refused, as it widens what can be sent. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "revoke_trading_access", description: "Revoke the access of an Officer account to a trading connection, or of an account group where the server offers account groups. Revoking the last sender of a connection with no fee account on a provider with unlinked fees is refused with loosening_refused, as the connection's venue fees would then be skipped. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "set_trading_fee_account", description: "Set the Officer account receiving unlinked venue fees. The set is refused with loosening_refused, as it moves where future venue fees are debited. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "clear_trading_fee_account", description: "Clear the Officer account receiving unlinked venue fees. The clear is refused with loosening_refused, as it moves where future venue fees are debited. Mutates Officer control-plane config; protected and disabled by default."},
		struct {
			name        string
			description string
		}{name: "list_trading_destinations", description: "List the trading destinations available to an Officer account. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "get_test_execution_policy", description: "Read the execution policy and revision of an Execution connection. Read-only - credentials are never exposed."},
		struct {
			name        string
			description string
		}{name: "set_test_execution_policy", description: "Replace the complete execution policy of an Execution connection. Rules use current quotes, not historical replay. The first matching rule from the top wins; no match (including an empty policy) refuses the order. Venue connections are refused. Mutating, protected and disabled by default."},
	)
	if len(list.Tools) != len(want) {
		t.Fatalf("tool count: want %d got %d", len(want), len(list.Tools))
	}
	gotByName := make(map[string]*sdkmcp.Tool, len(list.Tools))
	for _, got := range list.Tools {
		gotByName[got.Name] = got
	}
	for _, name := range []string{"get_limits", "get_account_state"} {
		t.Run(name+"-duplicate-orders-schema", func(t *testing.T) {
			output := decodeSchema(t, gotByName[name].OutputSchema)
			threshold := output.Properties["limits"].Properties["duplicateOrders"].Properties["threshold"]
			if threshold == nil || threshold.Minimum == nil || *threshold.Minimum != 2 {
				t.Errorf("%s threshold minimum must be 2, got %+v", name, threshold)
			}
		})
	}
	t.Run("check-order-held-schema", func(t *testing.T) {
		tool := gotByName["check_order"]
		if tool == nil {
			t.Fatal("check_order tool is missing")
		}
		held := decodeSchema(t, tool.OutputSchema).Properties["held"]
		if held == nil || held.Type != "boolean" || held.Description != "True if a permitted submission with the same risk result would hold funds while awaiting review. False for accept and reject. The check reserves nothing." {
			t.Fatalf("check_order held schema = %+v", held)
		}
	})
	t.Run("adjustment-input", func(t *testing.T) {
		input := decodeSchema(t, gotByName["apply_adjustment"].InputSchema)
		p := input.Properties["adjustment"].Properties["shortProceeds"]
		if p == nil || !slices.Contains(p.Required, "currency") || !slices.Contains(p.Required, "amount") ||
			p.Properties["amount"].Properties["value"].Type != "string" ||
			p.Properties["costBasis"] == nil || p.Properties["costBasis"].Type != "string" || slices.Contains(p.Required, "costBasis") ||
			!strings.Contains(input.Properties["missingAsset"].Description, "must already exist") {
			t.Fatalf("shortProceeds input schema: %+v", p)
		}
	})
	t.Run("adjustment-output", func(t *testing.T) {
		output := decodeSchema(t, gotByName["apply_adjustment"].OutputSchema)
		accepted := output.Properties["adjustment"].Properties["outcome"].Properties["accepted"]
		p := accepted.Properties["shortProceeds"]
		if p == nil || p.Items == nil || !slices.Contains(accepted.Required, "shortProceeds") {
			t.Fatalf("shortProceeds output schema: %+v", p)
		}
		for _, k := range []string{"currency", "delta", "result", "costBasis"} {
			if !slices.Contains(p.Items.Required, k) || p.Items.Properties[k].Type != "string" {
				t.Fatalf("shortProceeds output missing %s", k)
			}
		}
	})
	t.Run("balances-schema", func(t *testing.T) {
		tool := gotByName["list_balances"]
		if tool == nil {
			t.Fatal("list_balances tool is missing")
		}
		input := decodeSchema(t, tool.InputSchema)
		for _, key := range []string{"account", "asset"} {
			matcher := input.Properties[key]
			if matcher == nil || (matcher.Type != "object" && !slices.Contains(matcher.Types, "object")) || matcher.Properties["fragments"] == nil || matcher.Properties["anchorStart"] == nil || matcher.Properties["anchorEnd"] == nil {
				t.Fatalf("list_balances %s is not a matcher object: %+v", key, matcher)
			}
		}
		output := decodeSchema(t, tool.OutputSchema)
		rows := output.Properties["balances"]
		if rows == nil || rows.Items == nil {
			t.Fatalf("balance output schema = %+v", output)
		}
		bucket := rows.Items.Properties["shortProceeds"]
		if !slices.Contains(rows.Items.Required, "shortProceeds") || bucket == nil || bucket.Items == nil ||
			(bucket.Type != "array" && !slices.Contains(bucket.Types, "array")) {
			t.Fatalf("required shortProceeds array missing: %+v", bucket)
		}
		for _, key := range []string{"currency", "amount", "costBasis"} {
			if field := bucket.Items.Properties[key]; field == nil || field.Type != "string" || !slices.Contains(bucket.Items.Required, key) {
				t.Fatalf("shortProceeds lacks required %s string", key)
			}
		}
		missing := rows.Items.Properties["unrealizedPnlMissingQuotes"]
		if missing == nil || missing.Items == nil || missing.Items.Type != "string" || slices.Contains(rows.Items.Required, "unrealizedPnlMissingQuotes") {
			t.Fatalf("missing quote assets schema: %+v", missing)
		}
		for _, key := range []string{"unrealizedPnl", "unrealizedPnlHaltReason"} {
			if field := rows.Items.Properties[key]; field == nil || field.Type != "string" {
				t.Fatalf("balance schema lacks %s string", key)
			}
			for _, required := range rows.Items.Required {
				if required == key {
					t.Fatalf("%s must be optional", key)
				}
			}
		}
	})
	t.Run("missing-asset-schema", func(t *testing.T) {
		for tool, phrase := range map[string]string{
			"create_account":         "currency asset",
			"set_account_currency":   "currency asset",
			"create_group":           "currency asset",
			"add_limit":              "Ignored for P&L-bound currency",
			"update_limit":           "Ignored for P&L-bound currency",
			"apply_adjustment":       "adjustment asset",
			"set_trading_instrument": "base or quote asset",
		} {
			input, _ := decodeInputShape(t, gotByName[tool])
			required := tool == "apply_adjustment" || tool == "set_trading_instrument"
			if slices.Contains(input.Required, "missingAsset") != required {
				t.Errorf("%s.missingAsset required = %t, want %t", tool, !required, required)
			}
			field, ok := input.Properties["missingAsset"]
			if !ok || !strings.Contains(field.Description, phrase) {
				t.Errorf("%s.missingAsset must describe %q", tool, phrase)
			}
		}
	})
	t.Run("position-limit-schema", func(t *testing.T) {
		for _, tool := range []string{"add_limit", "update_limit"} {
			input, _ := decodeInputShape(t, gotByName[tool])
			for field, guidance := range map[string]string{
				"policy":      "position_limit",
				"scope":       "account_asset for position_limit",
				"asset":       "position_limit: the asset whose position is bounded",
				"maxPosition": "position_limit: non-negative ceiling on the worst-case position on both sides as an exact decimal string in plain notation, without an exponent; zero is valid; empty when unset",
			} {
				if !strings.Contains(input.Properties[field].Description, guidance) {
					t.Errorf("%s.%s description must include %q", tool, field, guidance)
				}
			}
		}
	})
	t.Run("short-ceiling-schema", func(t *testing.T) {
		add, _ := decodeInputShape(t, gotByName["add_limit"])
		set, _ := decodeInputShape(t, gotByName["update_limit"])
		if _, ok := add.Properties["maxShort"]; ok {
			t.Error("add_limit schema includes maxShort")
		}
		const want = "position_limit: non-negative depth below zero a sale may reach, written as maxPosition is; " +
			"zero is valid; empty when unset. An agent can only keep or lower a stored one"
		if got := set.Properties["maxShort"].Description; got != want {
			t.Errorf("update_limit.maxShort description = %q, want %q", got, want)
		}
		if slices.Contains(set.Required, "maxShort") {
			t.Error("update_limit requires maxShort")
		}
		requireCeilings := func(tool string, barrier *jsonschema.Schema) {
			t.Helper()
			if barrier == nil {
				t.Fatalf("%s output schema lacks the position barrier", tool)
			}
			for _, key := range []string{"maxPosition", "maxShort"} {
				if field := barrier.Properties[key]; field == nil || field.Type != "string" || !slices.Contains(barrier.Required, key) {
					t.Errorf("%s output position barrier lacks required %s string", tool, key)
				}
			}
		}
		for _, name := range []string{"get_limits", "get_account_state"} {
			limits := decodeSchema(t, gotByName[name].OutputSchema).Properties["limits"]
			if limits == nil || limits.Properties["positionLimits"] == nil {
				t.Fatalf("%s output schema lacks limits.positionLimits", name)
			}
			requireCeilings(name, limits.Properties["positionLimits"].Items)
		}
		for _, name := range []string{"add_limit", "update_limit"} {
			requireCeilings(name, decodeSchema(t, gotByName[name].OutputSchema).Properties["positionLimit"])
		}
	})
	t.Run("limit-mode-schema", func(t *testing.T) {
		add, _ := decodeInputShape(t, gotByName["add_limit"])
		set, _ := decodeInputShape(t, gotByName["update_limit"])
		if _, ok := add.Properties["mode"]; ok {
			t.Error("add_limit schema includes mode")
		}
		if _, ok := set.Properties["mode"]; !ok {
			t.Error("update_limit schema lacks mode")
		}
		for _, field := range []string{"policy", "scope"} {
			if strings.Contains(add.Properties[field].Description, "spot_funds_limit_mode") {
				t.Errorf("add_limit.%s description lists spot_funds_limit_mode", field)
			}
			if !strings.Contains(set.Properties[field].Description, "spot_funds_limit_mode") {
				t.Errorf("update_limit.%s description omits spot_funds_limit_mode", field)
			}
		}
	})
	t.Run("venue-send-schema", func(t *testing.T) {
		type schema struct {
			Type        any                `json:"type"`
			Description string             `json:"description"`
			Required    []string           `json:"required"`
			Properties  map[string]*schema `json:"properties"`
		}
		var schemas []string
		for _, tool := range []string{"send_paper_order", "send_live_order"} {
			raw, err := json.Marshal(gotByName[tool].InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			schemas = append(schemas, string(raw))
			var input schema
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			dest := input.Properties["destination"]
			if dest == nil || dest.Type != "object" || dest.Properties["route"] == nil || dest.Properties["route"].Type != "object" {
				t.Fatalf("%s destination.route must advertise an object", tool)
			}
			for _, guidance := range []string{
				"timeInForce is case-sensitive",
				"only supported field",
				"Alpaca requires day, gtc, opg, cls, ioc or fok",
				"good till cancelled is gtc",
				"Alpaca crypto allows only gtc or ioc",
				"fractional equity requires day",
				"IB requires day, gtc or ioc",
				"Binance requires GTC, IOC or FOK for a limit order and {} for a market order",
				"Coinbase requires GTC, IOC or FOK for a limit order and {} for a market order",
				`eToro uses {} for market or {"timeInForce":"ioc"} for an IOC limit buy`,
				"Bybit requires GTC, IOC or FOK for a limit order and {} for a market order",
				"Kraken requires GTC or IOC for a limit order and {} for a market order",
				"Bitget requires GTC, IOC or FOK for a limit order and {} for a market sell, buys require a limit price",
				"OKX requires GTC, IOC or FOK for a limit order and {} for a market order",
				`OpenAlgo requires {"product":"CNC"} or {"product":"MIS"}, with no default or timeInForce field`,
			} {
				if !strings.Contains(dest.Properties["route"].Description, guidance) {
					t.Errorf("%s destination.route description must include %q", tool, guidance)
				}
			}
			for field, guidance := range map[string]string{
				"amountKind": "built-in Alpaca, Binance, Bybit, Coinbase, IB, eToro, OKX, Kraken, Bitget and OpenAlgo require quantity; OpenAlgo requires whole numbers in multiples of the lot size",
				"price":      "IB crypto buys require a limit price",
			} {
				property := input.Properties[field]
				if property == nil || !strings.Contains(property.Description, guidance) {
					t.Errorf("%s %s description must include %q", tool, field, guidance)
				}
			}
			for field, property := range dest.Properties {
				if property.Description == "" {
					t.Errorf("%s destination.%s has no description", tool, field)
				}
			}
			for _, name := range input.Required {
				if name == "id" || name == "price" {
					t.Fatalf("%s requires optional %s", tool, name)
				}
			}
			if len(dest.Required) != 1 || dest.Required[0] != "route" {
				t.Fatalf("%s must require route only in destination", tool)
			}
		}
		if schemas[0] != schemas[1] {
			t.Fatalf("paper and live sends must take the same input:\n%s\n%s", schemas[0], schemas[1])
		}
	})
	t.Run("trade-venue-trade-id-schema", func(t *testing.T) {
		for _, name := range []string{"list_trades", "get_order"} {
			trades := decodeSchema(t, gotByName[name].OutputSchema).Properties["trades"]
			if trades == nil || trades.Items == nil {
				t.Fatalf("%s has no trades array", name)
			}
			property := trades.Items.Properties["venueTradeId"]
			if property == nil || property.Type != "string" ||
				property.Description != "The venue's identifier of the fill, set when the connection's connector records it; absent otherwise." ||
				slices.Contains(trades.Items.Required, "venueTradeId") {
				t.Fatalf("%s venueTradeId schema = %+v, required = %v", name, property, trades.Items.Required)
			}
		}
		if decodeSchema(t, gotByName["report_fill"].InputSchema).Properties["venueTradeId"] != nil {
			t.Fatal("report_fill must not accept venueTradeId")
		}
	})
	t.Run("venue-route-schema", func(t *testing.T) {
		type schema struct {
			Type       any                `json:"type"`
			Properties map[string]*schema `json:"properties"`
		}
		raw, err := json.Marshal(gotByName["get_order"].OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var output schema
		if err := json.Unmarshal(raw, &output); err != nil {
			t.Fatal(err)
		}
		venue := output.Properties["venueOrder"]
		if venue == nil || venue.Properties["route"] == nil || venue.Properties["route"].Type != "object" {
			t.Fatalf("get_order venueOrder.route must advertise an object: %s", raw)
		}
	})
	t.Run("trading-input-descriptions", func(t *testing.T) {
		for name, tool := range gotByName {
			if !strings.Contains(name, "trading") && name != "send_paper_order" && name != "send_live_order" {
				continue
			}
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var input struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			for field, property := range input.Properties {
				if property.Description == "" {
					t.Errorf("%s.%s has no input description", name, field)
				}
				if field == "credentials" && (!strings.Contains(property.Description, "rite-only") || !strings.Contains(property.Description, "{apiKey, apiSecret}") || !strings.Contains(property.Description, "Coinbase uses {apiKeyId, apiKeySecret}")) {
					t.Errorf("%s credentials must describe write-only Alpaca and Coinbase credentials", name)
				}
				if name == "update_trading_connection" && (field == "label" || field == "credentials") && !strings.Contains(property.Description, "omitted keeps the stored value") {
					t.Errorf("%s.%s must describe omitted settings", name, field)
				}
				if field == "mode" && (!strings.Contains(property.Description, "paper") || !strings.Contains(property.Description, "live")) {
					t.Errorf("%s.mode must describe paper and live", name)
				}
				if name == "list_trading_destinations" && field == "mode" && !strings.Contains(property.Description, "omitted lists every mode") {
					t.Error("destination mode must describe listing every mode")
				}
				if field == "id" && !strings.Contains(property.Description, "store assign") {
					t.Errorf("%s.id must describe store assignment", name)
				}
				if strings.HasSuffix(name, "_trading_access") && (field == "account" || field == "accountGroup") &&
					!strings.Contains(property.Description, "exactly one of account or accountGroup") {
					t.Errorf("%s.%s must describe the one-subject rule", name, field)
				}
			}
		}
	})
	t.Run("output-schemas-have-no-opaque-objects", func(t *testing.T) {
		for _, tool := range list.Tools {
			if paths := opaqueObjects(t, "", decodeSchema(t, tool.OutputSchema)); len(paths) > 0 {
				t.Errorf("%s: output schema has opaque objects at %v", tool.Name, paths)
			}
		}
	})
	t.Run("list-orders-time-as-string", func(t *testing.T) {
		tool, ok := gotByName["list_orders"]
		if !ok {
			t.Fatal("list_orders not advertised")
		}
		orders := decodeSchema(t, tool.OutputSchema).Properties["orders"]
		if orders == nil || orders.Items == nil {
			t.Fatalf("%s output schema has no orders items", tool.Name)
		}
		at := orders.Items.Properties["at"]
		if at == nil {
			t.Fatalf("%s output schema has no orders[].at", tool.Name)
		}
		if at.Type != "string" || at.Format != "date-time" {
			raw, _ := json.Marshal(at)
			t.Fatalf("%s orders[].at schema = %s, want a date-time string", tool.Name, raw)
		}
	})
	for _, w := range want {
		got, ok := gotByName[w.name]
		if !ok {
			t.Fatalf("missing tool %q in tools/list: %+v", w.name, list.Tools)
		}
		if got.Description != w.description {
			t.Fatalf("tool %s description mismatch\nwant: %q\ngot:  %q",
				w.name, w.description, got.Description)
		}
		if got.InputSchema == nil || got.OutputSchema == nil {
			t.Fatalf("tool %s must advertise input and output schemas", w.name)
		}
	}
	for _, name := range []string{
		"get_order", "submit_order", "send_paper_order", "send_live_order", "submit_drop_copy_order", "confirm_execution", "cancel",
		"report_fill", "set_market_data_instrument",
	} {
		tool := gotByName[name]
		for schemaName, schema := range map[string]any{
			"input": tool.InputSchema, "output": tool.OutputSchema,
		} {
			raw, err := json.Marshal(schema)
			if err != nil {
				t.Fatalf("marshal %s %s schema: %v", name, schemaName, err)
			}
			wire := string(raw)
			if name == "submit_drop_copy_order" && schemaName == "input" {
				var shape struct {
					Required []string `json:"required"`
				}
				if err := json.Unmarshal(raw, &shape); err != nil {
					t.Fatalf("decode drop-copy input schema: %v", err)
				}
				for _, required := range shape.Required {
					if required == "id" {
						t.Fatalf("drop-copy input schema requires optional id: %s", wire)
					}
				}
			}
			if name == "cancel" && schemaName == "input" {
				var shape struct {
					Properties map[string]json.RawMessage `json:"properties"`
					Required   []string                   `json:"required"`
				}
				if err := json.Unmarshal(raw, &shape); err != nil {
					t.Fatalf("decode cancel input schema: %v", err)
				}
				if _, ok := shape.Properties["leavesQuantity"]; !ok {
					t.Fatalf("cancel input schema has no leavesQuantity: %s", wire)
				}
				if _, ok := shape.Properties["token"]; ok {
					t.Fatalf("cancel input schema still has token: %s", wire)
				}
				for _, required := range shape.Required {
					if required == "leavesQuantity" {
						t.Fatalf("cancel input schema requires optional leavesQuantity: %s", wire)
					}
				}
			}
			if name == "confirm_execution" && schemaName == "input" {
				var shape struct {
					Properties map[string]json.RawMessage `json:"properties"`
				}
				if err := json.Unmarshal(raw, &shape); err != nil {
					t.Fatalf("decode confirm input schema: %v", err)
				}
				if _, ok := shape.Properties["token"]; ok {
					t.Fatalf("confirm input schema still has token: %s", wire)
				}
			}
			if name == "report_fill" && schemaName == "input" {
				var shape struct {
					Properties map[string]json.RawMessage `json:"properties"`
				}
				if err := json.Unmarshal(raw, &shape); err != nil {
					t.Fatalf("decode report_fill input schema: %v", err)
				}
				if _, ok := shape.Properties["force"]; ok {
					t.Fatalf("report_fill input schema offers force: %s", wire)
				}
			}
			if !strings.Contains(wire, `"id"`) {
				t.Errorf("%s %s schema has no id: %s", name, schemaName, wire)
			}
			for _, alias := range []string{
				"externalId", "orderExternalId", "instanceExternalId",
			} {
				if strings.Contains(wire, alias) {
					t.Errorf("%s %s schema exposes %s: %s", name, schemaName, alias, wire)
				}
			}
		}
	}
}

// opaqueObjects returns the paths under s of every object schema with no
// properties that admits no additional property either: what the inference
// gives a struct whose fields are all unexported, such as time.Time, and a
// schema no marshalled value of it can match.
func opaqueObjects(t *testing.T, path string, s *jsonschema.Schema) []string {
	t.Helper()
	if s == nil {
		return nil
	}
	var found []string
	isObject := s.Type == "object" || slices.Contains(s.Types, "object")
	if isObject && len(s.Properties) == 0 && isFalseSchema(t, s.AdditionalProperties) {
		found = append(found, path)
	}
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		found = append(found, opaqueObjects(t, path+"."+name, s.Properties[name])...)
	}
	found = append(found, opaqueObjects(t, path+"[]", s.Items)...)
	if !isFalseSchema(t, s.AdditionalProperties) {
		found = append(found, opaqueObjects(t, path+"{}", s.AdditionalProperties)...)
	}
	return found
}

// isFalseSchema reports whether s is the schema that admits nothing, as it
// arrives over the wire.
func isFalseSchema(t *testing.T, s *jsonschema.Schema) bool {
	t.Helper()
	if s == nil {
		return false
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	return string(raw) == `{"not":{}}`
}

func decodeSchema(t *testing.T, value any) *jsonschema.Schema {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	return &schema
}

// listToolDescription spells out a list tool description: the tool's own
// lead, filters and sort columns around the text the four list tools share.
func listToolDescription(lead, filters, sortColumns string) string {
	return lead + " Read-only - no secrets, no order-flow control. Filters: " +
		filters + "; venue is the trading-connection filter: mode any (through " +
		"at least one trading connection), none (through no connection) or " +
		"connection (through the connection whose id is in connection). Sort " +
		"columns: " + sortColumns + ". Paging: limit rows per page (default 50, " +
		"capped at 500) and a 1-based page; total counts the matching rows " +
		"before paging. An invalid value fails with a validation error."
}

func TestStandaloneToolSnapshot(t *testing.T) {
	_, session, _ := standaloneSession(t, "multi")
	result, err := session.ListTools(testCtx(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, fields := range map[string][]string{"notify_operator": {"title", "text"}, "list_market_data_quotes": {"pair"}} {
		idx := slices.IndexFunc(result.Tools, func(tool *sdkmcp.Tool) bool { return tool.Name == name })
		if idx < 0 {
			t.Fatalf("missing %s", name)
		}
		if name == "notify_operator" && !strings.Contains(result.Tools[idx].Description, "Sending requires fewer than 20 open agent messages.") {
			t.Errorf("%s description = %q", name, result.Tools[idx].Description)
		}
		if name == "list_market_data_quotes" {
			const want = "Returns quotes by connection and instrument. Stale quotes retain their source and receipt timestamps. The engine excludes stale quotes from order pricing. For a specific order, check_order reports the settlement price the engine would lock, if any."
			if got := result.Tools[idx].Description; got != want {
				t.Errorf("%s description = %q, want %q", name, got, want)
			}
		}
		schema := decodeSchema(t, result.Tools[idx].InputSchema)
		if len(schema.Properties) != len(fields) {
			t.Fatalf("%s input properties = %v", name, schema.Properties)
		}
		for _, field := range fields {
			if schema.Properties[field] == nil {
				t.Errorf("%s input lacks %s", name, field)
			}
		}
	}
}
