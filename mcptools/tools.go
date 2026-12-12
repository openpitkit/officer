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

// Package mcptools registers the Pit Officer MCP tool set.
package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/trading"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
	"go.openpit.dev/officer/framework/web/httpapi/dto"
)

// listDefaultLimit and listMaxLimit are the default and the cap of the rows a
// read tool returns: get_audit's entries and the list tools' page size.
const listDefaultLimit = 50
const listMaxLimit = 500

const healthToolName = "health"
const healthToolDescription = "Report Pit Officer deployment health: per-node " +
	"engine version, build profile and liveness, and store reachability, " +
	"schema version and path. Read-only status only - exposes no secrets " +
	"and no order-flow control."

const getAccountStateToolName = "get_account_state"
const getAccountStateToolDescription = "Return the account row and its account-scoped " +
	"risk barriers alongside the realm-wide duplicate order limit. " +
	"list_accounts carries the account P&L and its pnlHaltReason; missing_fx " +
	"means a trade, commission or proceeds release needed a quote to the account currency that " +
	"was missing. See list_balances and its unrealizedPnlMissingQuotes for " +
	"currently missing quotes. For balances with neither an average entry price nor " +
	"halted P&L, ask an operator to inspect Market data. An operator adds the pair " +
	"under Market data, restarts the feeds, waits for its quote, then uses adjustments " +
	"to restore all lost average entry prices and short proceeds costs, then halted position realized P&L, " +
	"then resets account realized P&L and unblocks the account last if this stop blocked it. " +
	"Each barrier has the fields add_limit and update_limit take, " +
	"the rate window as windowMs in milliseconds. " +
	limitRuleModeDescription + positionCeilingsDescription + agentShortCeilingDescription + "Read-only - no secrets, no " +
	"order-flow control."

const getLimitsToolName = "get_limits"
const getLimitsToolDescription = "Return the realm-wide duplicate order limit even with an account filter. " +
	"Return risk barriers and P&L-bound currencies for the selected accounts. " +
	"Each barrier has the fields add_limit and " +
	"update_limit take, the rate window as windowMs in milliseconds. " +
	limitRuleModeDescription + positionCeilingsDescription + agentShortCeilingDescription + "Read-only - no " +
	"secrets, no order-flow control."

const limitRuleModeDescription = "Rate, order-size, position and P&L-bound barriers " +
	"carry read-only mode: reject, review_without_hold or review_with_hold. " +
	"add_limit and update_limit address only their reject barriers. MCP deletes no barrier. "

const agentShortCeilingDescription = "An agent can only keep or lower a stored maxShort, through update_limit. "

const getOrderToolName = "get_order"
const getOrderToolDescription = "Return one order addressed by its id: " +
	"its status, its 1:1 signed approval (when issued), and its fills with their " +
	"display prices, plus a review object while it awaits operator review. " +
	"Read-only - no secrets, no order-flow control. The opaque " +
	"pre-trade lock is never exposed; only backend-derived display prices are."

const getAuditToolName = "get_audit"
const getAuditToolDescription = "Return recent control-plane audit entries " +
	"(default 50, max 500). Read-only - no secrets, no order-flow control."

const checkOrderToolName = "check_order"
const checkOrderToolDescription = "Preview the current pre-trade verdict (accept, review or reject) without creating an order or reserving funds. " +
	"The result includes the would-be lock price, any review marks or rejects, and any would-be account block. " +
	"On review, held indicates whether a permitted submission with the same risk result would reserve funds. A disabled or unauthorized submit_order creates no order."

const setMarketDataInstrumentToolName = "set_market_data_instrument"
const setMarketDataInstrumentToolDescription = "Enable or disable one " +
	"configured market-data instrument. An enable is refused with " +
	"loosening_refused, as it widens the quotes the engine prices orders " +
	"with. Mutates Officer control-plane config only; protected and disabled " +
	"by default."

const submitOrderToolName = "submit_order"
const submitOrderToolDescription = "Submit an order locally for a pre-trade decision without sending it to a venue. " +
	"Returns the approval envelope. A permitted submission that returns review records awaiting_review pending operator approval. " +
	"Protected and disabled by default. Returns optional alertFailure (step and message) when the order succeeded but its alert failed."

const submitDropCopyOrderToolName = "submit_drop_copy_order"
const submitDropCopyOrderToolDescription = "Submit a drop-copy order through " +
	"the normal policy pipeline while ignoring policy rejects and existing " +
	"account or group kill-switch blocks. Policies retain their normal state " +
	"changes. The id is optional; when omitted, the store assigns it. No lifecycle " +
	"event is signed. Mutates engine state; protected and disabled by default."

const confirmExecutionToolName = "confirm_execution"
const confirmExecutionToolDescription = "Record confirmation history for a " +
	"workflow order from the signed hold approval Officer recorded at submit. " +
	"The shortcut is rejected after execution-report activity; protected and " +
	"disabled by default."

const cancelToolName = "cancel"
const cancelToolDescription = "Cancel an untouched workflow order from the " +
	"signed hold approval Officer recorded at submit. Call only after the venue " +
	"has confirmed the cancellation: Officer sends nothing to the venue and " +
	"releases the reserve at once, so while the order still trades there the same " +
	"money can pay for another one. Optional caller-reported " +
	"leavesQuantity is recorded verbatim when supplied. For quantity " +
	"orders, the SDK receives the stored base reserve. For volume orders, " +
	"it receives the quote budget left after recorded trades, capped by " +
	"the stored base reserve at the lock price. After execution-report " +
	"activity, the shortcut is unavailable. " +
	"Protected and disabled by default."

// RegisterTools registers the Pit Officer MCP tools and catalog entries.
func RegisterTools(reg *frameworkmcp.ToolRegistry, src frameworkmcp.Source) {
	_ = src
	if reg == nil {
		return
	}
	registerTool(reg, descriptor(
		healthToolName,
		"Health",
		healthToolDescription,
		"Report Pit Officer deployment health (engine version/profile/liveness, store reachability).",
		false,
		false,
		true,
		true,
	), healthHandler)
	registerTool(reg, descriptor(
		getAccountStateToolName,
		"Get account state",
		getAccountStateToolDescription,
		"Read an account, its risk barriers and the realm-wide duplicate order limit.",
		false,
		false,
		true,
		true,
	), getAccountStateHandler)
	registerTool(reg, descriptor(
		getLimitsToolName,
		"Get limits",
		getLimitsToolDescription,
		"List risk barriers by account or for all accounts. Always include the realm-wide duplicate order limit.",
		false,
		false,
		true,
		true,
	), getLimitsHandler)
	registerTool(reg, descriptor(
		getSpotFundsLimitModeToolName,
		"Get Spot Funds limit mode",
		getSpotFundsLimitModeToolDescription,
		"Read the global Spot Funds limit mode and the accounts a P&L bound blocks for want of a currency.",
		false,
		false,
		true,
		true,
	), getSpotFundsLimitModeHandler)
	registerTool(reg, descriptor(
		getOrderToolName,
		"Get order",
		getOrderToolDescription,
		"Read one order by id with its approval envelope and fills.",
		false,
		false,
		true,
		true,
	), getOrderHandler)
	registerTool(reg, descriptor(
		getAuditToolName,
		"Get audit",
		getAuditToolDescription,
		"Read recent control-plane audit-log entries.",
		false,
		false,
		true,
		true,
	), getAuditHandler)
	registerTool(reg, descriptor(
		listOrdersToolName,
		"List orders",
		listOrdersToolDescription,
		"List orders with filters, including the trading-connection filter, sorting and paging.",
		false,
		false,
		true,
		true,
	), listOrdersHandler)
	registerTool(reg, descriptor(
		listTradesToolName,
		"List trades",
		listTradesToolDescription,
		"List trades with filters, including the trading-connection filter, sorting and paging.",
		false,
		false,
		true,
		true,
	), listTradesHandler)
	registerTool(reg, descriptor(
		listBalancesToolName,
		"List balances",
		listBalancesToolDescription,
		"Filter Positions by account, group, asset, amounts or update time. Sort and page through matching rows, including those with only held funds or only realized P&L. Positions show unrealized P&L when available.",
		false,
		false,
		true,
		true,
	), listBalancesHandler)
	registerTool(reg, descriptor(
		listAccountsToolName,
		"List accounts",
		listAccountsToolDescription,
		"List accounts with filters, including the trading-connection filter, sorting and paging.",
		false,
		false,
		true,
		true,
	), listAccountsHandler)
	registerTool(reg, descriptor(
		listGroupsToolName,
		"List groups",
		listGroupsToolDescription,
		"List account groups with filters, including the trading-connection filter, sorting and paging.",
		false,
		false,
		true,
		true,
	), listGroupsHandler)
	registerTool(reg, descriptor(
		checkOrderToolName,
		"Check order",
		checkOrderToolDescription,
		"Preview the current pre-trade verdict (accept, review or reject) without creating an order or reserving funds.",
		false,
		false,
		true,
		true,
	), checkOrderHandler)
	registerToolWithSchemas(reg, descriptor(
		addLimitToolName,
		"Add limit",
		addLimitToolDescription,
		"Add a risk barrier at a new address. A duplicate returns limit_exists. update_limit changes an existing barrier.",
		true,
		true,
		true,
		false,
	), addLimitHandler, restrictAddLimitInputSchema, nil)
	registerTool(reg, descriptor(
		updateLimitToolName,
		"Update limit",
		updateLimitToolDescription,
		"Tighten an existing risk barrier or switch Spot Funds back to Check funds. For keyed policies, a missing barrier returns not_found. add_limit creates a new barrier.",
		true,
		true,
		true,
		false,
	), updateLimitHandler)
	registerTool(reg, descriptor(
		createAccountToolName,
		"Create account",
		createAccountToolDescription,
		"Create an account with a code, an optional title and an optional currency; refused for an agent.",
		true,
		true,
		true,
		false,
	), createAccountHandler)
	registerTool(reg, descriptor(
		updateAccountToolName,
		"Update account",
		updateAccountToolDescription,
		"Archived accounts refuse edits. Change an account's code and title; a code change is refused while it or its group is blocked, its group carries a group-scoped P&L bound, or it carries its own barrier.",
		true,
		true,
		true,
		false,
	), updateAccountHandler)
	registerTool(reg, descriptor(
		setAccountStatusToolName,
		"Set account status",
		setAccountStatusToolDescription,
		"Archive without changing the block. Refused for unfinished orders, reservations, fee duties, single-account defaults or any rate limit. Agents cannot request active, even as a no-op.",
		true, true, true, false,
	), setAccountStatusHandler)
	registerTool(reg, descriptor(
		deleteAccountToolName,
		"Delete account",
		deleteAccountToolDescription,
		"Delete an account; refused if archived, while it or its group is blocked, its group carries a group-scoped P&L bound, it carries its own barrier, or a rate barrier is configured.",
		true,
		true,
		true,
		false,
	), deleteAccountHandler)
	registerTool(reg, descriptor(
		armKillswitchToolName,
		"Block an account",
		armKillswitchToolDescription,
		"Block an existing account immediately. MCP cannot unblock it.",
		true,
		true,
		true,
		false,
	), armKillswitchHandler)
	registerTool(reg, descriptor(
		setAccountCurrencyToolName,
		"Set account currency",
		setAccountCurrencyToolDescription,
		"Set or clear an account's realized P&L currency.",
		true,
		true,
		true,
		false,
	), setAccountCurrencyHandler)
	registerTool(reg, descriptor(
		applyAdjustmentToolName,
		"Apply adjustment",
		applyAdjustmentToolDescription,
		"Apply a withdrawal, venue fee or correction that lowers the balances of an account's own currency; any other asset, a raise, any shortProceeds object, or a change of the average entry price or realized P&L is refused for an agent.",
		true,
		true,
		true,
		false,
	), applyAdjustmentHandler)
	registerTool(reg, descriptor(
		createAssetToolName,
		"Create asset",
		createAssetToolDescription,
		"Create an asset with a code, an optional title and an optional asset class.",
		true,
		true,
		true,
		false,
	), createAssetHandler)
	registerTool(reg, descriptor(
		updateAssetToolName,
		"Update asset",
		updateAssetToolDescription,
		"Change an asset's code, title and asset class; a code change is refused while a barrier references the asset.",
		true,
		true,
		true,
		false,
	), updateAssetHandler)
	registerTool(reg, descriptor(
		deleteAssetToolName,
		"Delete asset",
		deleteAssetToolDescription,
		"Delete an asset; refused while a barrier references it, and always with force.",
		true,
		true,
		true,
		false,
	), deleteAssetHandler)
	registerTool(reg, descriptor(
		createGroupToolName,
		"Create group",
		createGroupToolDescription,
		"Create an account group with a code, an optional title, an optional currency and optional notes.",
		true,
		true,
		true,
		false,
	), createGroupHandler)
	registerTool(reg, descriptor(
		updateGroupToolName,
		"Update group",
		updateGroupToolDescription,
		"Change an account group's code and title.",
		true,
		true,
		true,
		false,
	), updateGroupHandler)
	registerTool(reg, descriptor(
		deleteGroupToolName,
		"Delete group",
		deleteGroupToolDescription,
		"Delete an account group; refused while it is blocked, carries a group-scoped P&L bound, or a rate barrier is configured.",
		true,
		true,
		true,
		false,
	), deleteGroupHandler)
	registerTool(reg, descriptor(
		setMarketDataInstrumentToolName,
		"Set market-data instrument",
		setMarketDataInstrumentToolDescription,
		"Enable or disable one configured market-data instrument; an enable is refused for an agent.",
		true,
		true,
		true,
		false,
	), setMarketDataInstrumentHandler)
	registerTool(reg, descriptor(
		submitOrderToolName,
		"Submit order",
		submitOrderToolDescription,
		"Submit an order locally for a pre-trade decision without sending it to a venue.",
		true,
		true,
		true,
		false,
	), submitOrderHandler)
	registerTool(reg, descriptor(
		submitDropCopyOrderToolName,
		"Submit drop-copy order",
		submitDropCopyOrderToolDescription,
		"Submit a drop-copy order through the normal policy pipeline while "+
			"ignoring policy rejects and existing account or group kill-switch "+
			"blocks; policies retain normal state changes, id is optional and "+
			"the store assigns it when omitted, and no lifecycle event is signed.",
		true,
		true,
		true,
		false,
	), submitDropCopyOrderHandler)
	registerTool(reg, descriptor(
		confirmExecutionToolName,
		"Confirm execution",
		confirmExecutionToolDescription,
		"Record confirmation history for an untouched workflow order.",
		true,
		true,
		true,
		false,
	), confirmExecutionHandler)
	registerTool(reg, descriptor(
		cancelToolName,
		"Cancel",
		cancelToolDescription,
		"Cancel an untouched workflow order from Officer's recorded approval.",
		true,
		true,
		true,
		false,
	), cancelHandler)
	registerTool(reg, descriptor(
		reportFillToolName,
		"Report fill",
		reportFillToolDescription,
		"Apply an execution report - a fill, a commission or a lifecycle "+
			"status - to an order; attested on an ordinary order, signed unless "+
			"eSign is off, and unattested on a drop-copy order.",
		true,
		true,
		true,
		false,
	), reportFillHandler)
	registerTool(reg, descriptor("send_paper_order", "Send paper order",
		"Run pre-trade risk checks and send an accepted order to a paper venue. Review defers venue delivery until operator approval. Returns the approval and "+
			"acknowledged, refused or unknown send outcome. Mutating and enabled by "+
			"default; the operator can disable it. send_live_order is the live "+
			"counterpart. Returns optional alertFailure (step and message) when "+
			"the order succeeded but its alert failed.",
		"Run pre-trade risk checks and send an accepted order to a paper venue.",
		true, false, true, true), sendVenueOrderHandler(frameworkmcp.Source.SendPaperOrder))
	registerTool(reg, descriptor("send_live_order", "Send live order",
		"Run pre-trade risk checks and send an accepted order to a live venue with real money. An Execution connection handles the order inside Officer and nothing reaches a venue. Review defers venue delivery until operator approval. Returns "+
			"the approval and acknowledged, refused or unknown send outcome. "+
			"Mutating, protected and disabled by default. Returns optional "+
			"alertFailure (step and message) when the order succeeded but its alert failed.",
		"Run pre-trade risk checks and send an accepted order to a live venue with real money. An Execution connection handles the order inside Officer and nothing reaches a venue.",
		true, true, true, false), sendVenueOrderHandler(frameworkmcp.Source.SendLiveOrder))
	registerTool(reg, descriptor("get_trading", "Get trading",
		"Read trading providers and connections. Read-only - credentials are never exposed.",
		"Read trading providers and connections.", false, false, true, true), getTradingHandler)
	registerTool(reg, descriptor("get_credential_storage", "Get credential storage",
		"Report whether stored credentials are sealed under the master key and, when they are not, whether trading connections or market-data sources hold keys in plain text. Read-only - credentials are never exposed.",
		"Read whether stored credentials are sealed and which hold plaintext keys.", false, false, true, true), getCredentialStorageHandler)
	registerTool(reg, descriptor("create_trading_connection", "Create trading connection",
		"Create a trading connection with write-only credentials. The create is refused with loosening_refused, as a new connection widens what can be sent. Mutates Officer control-plane config; protected and disabled by default.",
		"Create a trading connection with write-only credentials; refused for an agent.", true, true, true, false), createTradingConnectionHandler)
	registerTool(reg, descriptor("update_trading_connection", "Update trading connection",
		"Update a trading connection label or write-only credentials. A credential change is refused with loosening_refused, as it restarts the trading runtime and so brings unavailable connections back. Mutates Officer control-plane config; protected and disabled by default.",
		"Update a trading connection label or write-only credentials; a credential change is refused for an agent.", true, true, true, false), updateTradingConnectionHandler)
	registerTool(reg, descriptor("set_trading_connection_enabled", "Set trading connection enabled",
		"Enable or disable a trading connection. An enable is refused with loosening_refused, as it widens what can be sent. Mutates Officer control-plane config; protected and disabled by default.",
		"Enable or disable a trading connection; an enable is refused for an agent.", true, true, true, false), setTradingConnectionEnabledHandler)
	registerTool(reg, descriptor("check_trading_connection", "Check trading connection",
		"Check the venue identity and status of a trading connection. Read-only - credentials are never exposed.",
		"Check the venue identity and status of a trading connection.", false, false, true, true), checkTradingConnectionHandler)
	registerTool(reg, descriptor("set_trading_instrument", "Set trading instrument",
		"Set a trading instrument mapping. The change is refused with loosening_refused, as a mapping decides what can be sent and which asset a venue fee is booked in. Mutates Officer control-plane config; protected and disabled by default.",
		"Set a trading instrument mapping; refused for an agent.", true, true, true, false), setTradingInstrumentHandler)
	registerTool(reg, descriptor("delete_trading_instrument", "Delete trading instrument",
		"Delete a trading instrument mapping. The delete is refused with loosening_refused, as a mapping decides what can be sent and which asset a venue fee is booked in. Mutates Officer control-plane config; protected and disabled by default.",
		"Delete a trading instrument mapping; refused for an agent.", true, true, true, false), deleteTradingInstrumentHandler)
	registerTool(reg, descriptor("verify_trading_symbol", "Verify trading symbol",
		"Verify whether a venue symbol exists and is tradable. Read-only - credentials are never exposed.",
		"Verify whether a venue symbol exists and is tradable.", false, false, true, true), verifyTradingSymbolHandler)
	registerTool(reg, descriptor("search_trading_symbols", "Search trading symbols",
		"Search venue symbols for a trading connection. Read-only - credentials are never exposed.",
		"Search venue symbols for a trading connection.", false, false, true, true), searchTradingSymbolsHandler)
	registerTool(reg, descriptor("grant_trading_access", "Grant trading access",
		"Grant an Officer account access to a trading connection, or an account group where the server offers account groups. The grant is refused with loosening_refused, as it widens what can be sent. Mutates Officer control-plane config; protected and disabled by default.",
		"Grant an Officer account access to a trading connection, or an account group where the server offers account groups; refused for an agent.", true, true, true, false), grantTradingAccessHandler)
	registerTool(reg, descriptor("revoke_trading_access", "Revoke trading access",
		"Revoke the access of an Officer account to a trading connection, or of an account group where the server offers account groups. Revoking the last sender of a connection with no fee account on a provider with unlinked fees is refused with loosening_refused, as the connection's venue fees would then be skipped. Mutates Officer control-plane config; protected and disabled by default.",
		"Revoke the access of an Officer account to a trading connection, or of an account group where the server offers account groups; revoking the last sender of a connection with no fee account on a provider with unlinked fees is refused for an agent.", true, true, true, false), revokeTradingAccessHandler)
	registerTool(reg, descriptor("set_trading_fee_account", "Set trading fee account",
		"Set the Officer account receiving unlinked venue fees. The set is refused with loosening_refused, as it moves where future venue fees are debited. Mutates Officer control-plane config; protected and disabled by default.",
		"Set the Officer account receiving unlinked venue fees; refused for an agent.", true, true, true, false), setTradingFeeAccountHandler)
	registerTool(reg, descriptor("clear_trading_fee_account", "Clear trading fee account",
		"Clear the Officer account receiving unlinked venue fees. The clear is refused with loosening_refused, as it moves where future venue fees are debited. Mutates Officer control-plane config; protected and disabled by default.",
		"Clear the Officer account receiving unlinked venue fees; refused for an agent.", true, true, true, false), clearTradingFeeAccountHandler)
	registerTool(reg, descriptor("list_trading_destinations", "List trading destinations",
		"List the trading destinations available to an Officer account. Read-only - credentials are never exposed.",
		"List the trading destinations available to an Officer account.", false, false, true, true), listTradingDestinationsHandler)
	registerToolWithSchemas(reg, descriptor("get_test_execution_policy", "Get execution policy",
		getTestExecutionPolicyDescription, "Read an Execution connection's execution policy.",
		false, false, true, true), getTestExecutionPolicyHandler, nil, testExecutionPolicyOutputSchema)
	registerToolWithSchemas(reg, descriptor("set_test_execution_policy", "Set execution policy",
		setTestExecutionPolicyDescription, "Replace only an Execution connection's execution policy.",
		true, true, true, false), setTestExecutionPolicyHandler, nil, testExecutionPolicyOutputSchema)
}

func descriptor(
	name string,
	title string,
	description string,
	agentDescription string,
	mutating bool,
	protective bool,
	implemented bool,
	defaultEnabled bool,
) frameworkmcp.ToolDescriptor {
	return frameworkmcp.ToolDescriptor{
		Name:             name,
		Title:            title,
		Description:      description,
		AgentDescription: agentDescription,
		Mutating:         mutating,
		Protective:       protective,
		Implemented:      implemented,
		DefaultEnabled:   defaultEnabled,
	}
}

func registerTool[In, Out any](
	reg *frameworkmcp.ToolRegistry,
	d frameworkmcp.ToolDescriptor,
	handler func(frameworkmcp.Source) frameworkmcp.ToolBody[In, Out],
) {
	registerToolWithSchemas(reg, d, handler, nil, nil)
}

func registerToolWithSchemas[In, Out any](
	reg *frameworkmcp.ToolRegistry,
	d frameworkmcp.ToolDescriptor,
	handler func(frameworkmcp.Source) frameworkmcp.ToolBody[In, Out],
	restrictInput func(*jsonschema.Schema),
	transformOutput func(*jsonschema.Schema) *jsonschema.Schema,
) {
	d.Register = func(server *sdkmcp.Server, deps frameworkmcp.RegisterDeps) {
		outputSchema, err := outputSchemaFor[Out]()
		if err != nil {
			// Register has no error path (frameworkmcp.ToolDescriptor), and
			// sdkmcp.AddTool already panics on this same failure - a schema it
			// cannot infer for In or Out - so a schema failure stays the one
			// failure mode registration has: a programming error, loud at
			// server build.
			panic(fmt.Errorf("adding tool %q: %w", d.Name, err))
		}
		tool := &sdkmcp.Tool{
			Name:         d.Name,
			Description:  d.Description,
			OutputSchema: outputSchema,
		}
		if transformOutput != nil {
			tool.OutputSchema = transformOutput(outputSchema)
		}
		makeInputSchema := inputSchemaFor[In]
		if !deps.Source.AccountFeatures().Accounts() {
			makeInputSchema = oneAccountInputSchema[In]
		}
		inputSchema := makeInputSchema()
		if restrictInput != nil {
			restrictInput(inputSchema)
		}
		tool.InputSchema = inputSchema
		frameworkmcp.AddTool[In, Out](server, tool, frameworkmcp.Guard(d, deps, handler(deps.Source)))
	}
	reg.Register(d)
}

func restrictAddLimitInputSchema(schema *jsonschema.Schema) {
	for _, name := range []string{"mode", "maxShort"} {
		if schema.Properties[name] == nil {
			panic(fmt.Errorf("add_limit input schema is missing the %s property", name))
		}
		delete(schema.Properties, name)
	}

	policy := schema.Properties["policy"]
	if policy == nil {
		panic("add_limit input schema is missing the policy property")
	}
	policySuffix := ", " + domain.PolicySpotFundsTotalPnlBoundsKillSwitch + " or " + domain.PolicySpotFundsLimitMode
	policies, ok := strings.CutSuffix(policy.Description, policySuffix)
	if !ok {
		panic(fmt.Errorf("policy description %q does not end with %q", policy.Description, policySuffix))
	}
	policy.Description = policies + " or " + domain.PolicySpotFundsTotalPnlBoundsKillSwitch

	scope := schema.Properties["scope"]
	if scope == nil {
		panic("add_limit input schema is missing the scope property")
	}
	scopeSuffix := "; global for " + domain.PolicySpotFundsLimitMode
	scopes, ok := strings.CutSuffix(scope.Description, scopeSuffix)
	if !ok {
		panic(fmt.Errorf("scope description %q does not end with %q", scope.Description, scopeSuffix))
	}
	scope.Description = scopes
}

// Input property descriptions of a composition that fixes one account. A
// required missingAccount opens with requiredDescriptionPrefix by default; with
// one account fixed it applies only when account is named, so that opening is
// replaced and the allowed values that follow it are kept.
const (
	oneAccountAccountDescription   = "Account code; may be omitted to act on the one account the server works with"
	requiredDescriptionPrefix      = "Required: "
	oneAccountMissingAccountPrefix = "Applies only when account is named, and is then required: "
)

// oneAccountInputSchema is the input schema inferred from In, edited for a
// composition that fixes one account: an omitted account means that account,
// so neither account nor its missingAccount policy is required, and account
// groups are not offered, so accountGroup is not a property. The descriptions
// of the properties it relaxes say so in place of the default text. A tool
// without these fields keeps the inferred schema unchanged.
func oneAccountInputSchema[In any]() *jsonschema.Schema {
	schema := inputSchemaFor[In]()
	_, group := schema.Properties["accountGroup"]
	delete(schema.Properties, "accountGroup")
	account := slices.Contains(schema.Required, "account")
	missing := slices.Contains(schema.Required, "missingAccount")
	schema.Required = slices.DeleteFunc(schema.Required, func(name string) bool {
		return name == "account" || name == "missingAccount"
	})
	if account || group {
		// The default text names the account as required, or as one of two
		// subjects with accountGroup.
		schema.Properties["account"].Description = oneAccountAccountDescription
	}
	if missing {
		property := schema.Properties["missingAccount"]
		values, ok := strings.CutPrefix(property.Description, requiredDescriptionPrefix)
		if !ok {
			panic(fmt.Errorf(
				"missingAccount description %q does not open with %q",
				property.Description, requiredDescriptionPrefix,
			))
		}
		property.Description = oneAccountMissingAccountPrefix + values
	}
	return schema
}

func inputSchemaFor[In any]() *jsonschema.Schema {
	policy, err := testExecutionPolicySchema()
	if err != nil {
		panic(err)
	}
	schema, err := jsonschema.For[In](&jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{
			reflect.TypeFor[dto.TestExecutionPolicyDTO](): policy,
		},
	})
	if err != nil {
		panic(err)
	}
	return schema
}

// outputSchemaFor preserves the duplicate threshold minimum and RFC 3339
// timestamps throughout nested outputs.
func outputSchemaFor[Out any]() (*jsonschema.Schema, error) {
	guard, err := jsonschema.For[domain.DuplicateOrderLimit](nil)
	if err != nil {
		return nil, err
	}
	guard.Properties["threshold"].Minimum = jsonschema.Ptr(2.0)
	return jsonschema.For[Out](&jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{
			reflect.TypeFor[time.Time]():                  {Type: "string", Format: "date-time"},
			reflect.TypeFor[domain.DuplicateOrderLimit](): guard,
		},
	})
}

type healthInput struct{}

type healthOutput struct {
	Node    healthNode `json:"node"`
	Healthy bool       `json:"healthy"`
}

type healthNode struct {
	Engine healthEngine `json:"engine"`
	Store  healthStore  `json:"store"`
}

type healthEngine struct {
	Version      string `json:"version"`
	BuildProfile string `json:"buildProfile"`
	Running      bool   `json:"running"`
}

type healthStore struct {
	Path          string `json:"path"`
	SchemaVersion int    `json:"schemaVersion"`
	Reachable     bool   `json:"reachable"`
}

type getAccountStateInput struct {
	Account string `json:"account" jsonschema:"Account code"`
}

type getAccountStateOutput struct {
	Account accountDTO             `json:"account"`
	Limits  httpx.AccountLimitsDTO `json:"limits"`
}

type getLimitsInput struct {
	Account string `json:"account,omitempty" jsonschema:"Optional account-code filter for barriers. The realm-wide duplicate order limit is always included."`
}

type getLimitsOutput struct {
	Limits httpx.AccountLimitsDTO `json:"limits"`
}

type getOrderInput struct {
	OrderExternalID string `json:"id" jsonschema:"Order id returned by submit_order"`
}

type getOrderOutput struct {
	Order      orderDTO                              `json:"order"`
	Approval   *orderApprovalDTO                     `json:"approval"`
	Trades     []tradeDTO                            `json:"trades"`
	VenueOrder *httpx.VenueOrderDTO[map[string]any]  `json:"venueOrder,omitempty"`
	Review     *httpx.OrderReviewDTO[map[string]any] `json:"review,omitempty"`
}

type getAuditInput struct {
	Category string `json:"category,omitempty" jsonschema:"Audit stream: control (default) | trading | all"`
	Account  string `json:"account,omitempty" jsonschema:"Account code filter (optional)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Max rows to return (default 50 cap 500)"`
}

type getAuditOutput struct {
	Entries []auditDTO `json:"entries"`
}

type checkOrderInput struct {
	Account     string `json:"account" jsonschema:"Account code"`
	BaseAsset   string `json:"baseAsset" jsonschema:"Asset being bought or sold"`
	QuoteAsset  string `json:"quoteAsset" jsonschema:"Asset used for pricing"`
	Side        string `json:"side" jsonschema:"buy or sell"`
	AmountKind  string `json:"amountKind" jsonschema:"quantity or volume"`
	AmountValue string `json:"amountValue" jsonschema:"Order size as an exact decimal string"`
	Price       string `json:"price,omitempty" jsonschema:"Limit price as an exact decimal string; omitted for an unpriced market order; a market buy given as a quantity is checked at the mark price plus 15%, or at the ask if the ask is higher"`
}

type checkOrderOutput struct {
	Verdict           domain.Verdict         `json:"verdict" jsonschema:"Current pre-trade decision: accept, review or reject"`
	Held              bool                   `json:"held" jsonschema:"True if a permitted submission with the same risk result would hold funds while awaiting review. False for accept and reject. The check reserves nothing."`
	WouldBlock        *checkOrderBlockDTO    `json:"wouldBlock"`
	Rejects           []httpx.OrderRejectDTO `json:"rejects"`
	Reviews           []httpx.ReviewMarkDTO  `json:"reviews,omitempty"`
	WouldDisplayPrice string                 `json:"wouldDisplayPrice"`
	Passed            bool                   `json:"passed" jsonschema:"True for accept and review, false for reject"`
}

type setMarketDataInstrumentInput struct {
	InstanceExternalID string `json:"id" jsonschema:"Market-data instance id"`
	ExternalSymbol     string `json:"externalSymbol" jsonschema:"Provider-side instrument symbol"`
	Enabled            bool   `json:"enabled" jsonschema:"Whether the instrument should be enabled"`
}

type setMarketDataInstrumentOutput struct {
	InstanceExternalID string `json:"id"`
	ExternalSymbol     string `json:"externalSymbol"`
	Enabled            bool   `json:"enabled"`
}

type submitOrderInput struct {
	Account     string `json:"account" jsonschema:"Account code"`
	BaseAsset   string `json:"baseAsset" jsonschema:"Asset being bought or sold"`
	QuoteAsset  string `json:"quoteAsset" jsonschema:"Asset used for pricing"`
	Side        string `json:"side" jsonschema:"buy or sell"`
	AmountKind  string `json:"amountKind" jsonschema:"quantity or volume"`
	AmountValue string `json:"amountValue" jsonschema:"Order size as an exact decimal string"`
	Price       string `json:"price,omitempty" jsonschema:"Limit price as an exact decimal string; required in immediate mode and omitted for a market order in hold mode; a market buy given as a quantity is checked and reserved at the mark price plus 15%, or at the ask if the ask is higher"`
	Mode        string `json:"mode" jsonschema:"Required: immediate commits and settles at the order price and requires price, hold waits for execution reports"`
	ExternalID  string `json:"id,omitempty" jsonschema:"Optional caller-supplied unique order id; the server generates one if omitted"`

	MissingAccount string `json:"missingAccount" jsonschema:"Required: create or reject; for an account that does not exist yet, create is refused for an agent with loosening_refused, and reject fails the submit instead"`
}

type submitDropCopyOrderInput struct {
	Account     string `json:"account" jsonschema:"Account code"`
	BaseAsset   string `json:"baseAsset" jsonschema:"Asset being bought or sold"`
	QuoteAsset  string `json:"quoteAsset" jsonschema:"Asset used for pricing"`
	Side        string `json:"side" jsonschema:"buy or sell"`
	AmountKind  string `json:"amountKind" jsonschema:"quantity or volume"`
	AmountValue string `json:"amountValue" jsonschema:"Order size as an exact decimal string"`
	Price       string `json:"price,omitempty" jsonschema:"Required limit price as an exact decimal string; market orders are rejected for drop-copy"`
	ExternalID  string `json:"id,omitempty" jsonschema:"Optional caller-supplied unique order id; the store assigns one if omitted"`

	MissingAccount string `json:"missingAccount" jsonschema:"Required: must be create, as a drop-copy reports an execution that already happened and cannot reject an account that does not exist yet; for such an account, create is refused for an agent with loosening_refused"`
}

type submitOrderOutput struct {
	AlertFailure    *httpx.AlertFailureDTO `json:"alertFailure,omitempty"`
	SignedApproval  string                 `json:"signedApproval"`
	KeyID           string                 `json:"keyId"`
	OrderExternalID string                 `json:"id"`
	Verdict         string                 `json:"verdict"`
	Reasons         []httpx.OrderRejectDTO `json:"reasons,omitempty"`
	Reviews         []httpx.ReviewMarkDTO  `json:"reviews,omitempty"`
}

type submitDropCopyOrderOutput struct {
	OrderExternalID string `json:"id"`
	Status          string `json:"status"`
}

type confirmExecutionInput struct {
	OrderExternalID string `json:"id" jsonschema:"Order id returned by submit_order"`
}

type confirmExecutionOutput struct {
	OrderExternalID   string `json:"id"`
	Status            string `json:"status"`
	SignedAttestation string `json:"signedAttestation,omitempty"`
	KeyID             string `json:"keyId,omitempty"`
}

type cancelInput struct {
	OrderExternalID string `json:"id" jsonschema:"Order id returned by submit_order"`
	LeavesQuantity  string `json:"leavesQuantity,omitempty" jsonschema:"Optional caller-reported open base quantity recorded verbatim when supplied. For quantity orders, the SDK receives the stored base reserve. For volume orders, it receives the quote budget left after recorded trades, capped by the stored base reserve at the lock price. Whitespace is supplied data and is validated by the report contract"`
	Reason          string `json:"reason,omitempty" jsonschema:"Human-readable cancellation reason"`
}

type cancelOutput struct {
	OrderExternalID   string `json:"id"`
	Status            string `json:"status"`
	SignedAttestation string `json:"signedAttestation,omitempty"`
	KeyID             string `json:"keyId,omitempty"`
}

// accountDTO mirrors the HTTP account shape for the block state: blocked,
// blockReason and blockSource are EFFECTIVE (the account's own block joined
// with its group's). Trading also requires active administrative status.
// The per-tier fields carry the two independent
// underlying blocks.
type accountDTO struct {
	Status             domain.AccountStatus `json:"status"`
	Code               string               `json:"code"`
	Title              string               `json:"title"`
	Group              string               `json:"group"`
	BlockReason        string               `json:"blockReason"`
	BlockSource        string               `json:"blockSource"`
	AccountBlockReason string               `json:"accountBlockReason"`
	GroupBlockReason   string               `json:"groupBlockReason"`
	Blocked            bool                 `json:"blocked"`
	AccountBlocked     bool                 `json:"accountBlocked"`
	GroupBlocked       bool                 `json:"groupBlocked"`
}

type auditDTO struct {
	At      time.Time `json:"at"`
	Actor   string    `json:"actor"`
	Action  string    `json:"action"`
	Account string    `json:"account"`
	Asset   string    `json:"asset"`
	// Group is the structured group handle of a group action, so an agent
	// selects a group's rows by identity instead of matching the free-form
	// detail text, where one group's code can appear inside another's.
	Group string `json:"group"`
	// Detail is the English line; DetailCode, DetailParams and DetailFields
	// are what it was rendered from, for a reader that renders it itself.
	Detail       string                   `json:"detail"`
	DetailCode   string                   `json:"detailCode"`
	DetailParams domain.AuditDetailParams `json:"detailParams"`
	DetailFields domain.AuditDetailFields `json:"detailFields"`
	ExternalID   string                   `json:"id"`
}

type orderDTO struct {
	At                  time.Time       `json:"at"`
	ExternalID          string          `json:"id"`
	Account             string          `json:"account"`
	BaseAsset           string          `json:"baseAsset"`
	QuoteAsset          string          `json:"quoteAsset"`
	Side                string          `json:"side"`
	AmountKind          string          `json:"amountKind"`
	AmountValue         string          `json:"amountValue"`
	CommissionSubtotals []commissionDTO `json:"commissionSubtotals"`
	LeavesQuantity      string          `json:"leavesQuantity"`
	Price               string          `json:"price"`
	Status              string          `json:"status"`
	Source              string          `json:"source"`
	DisplayPrice        string          `json:"displayPrice"`
	DropCopy            bool            `json:"dropCopy"`
}

// commissionDTO mirrors the HTTP commission shape (amount + currency) so an MCP
// client sees the same commission data as the REST surface.
type commissionDTO struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

type orderApprovalDTO struct {
	SignedEnvelope string `json:"signedEnvelope"`
	KeyID          string `json:"keyId"`
	Alg            string `json:"alg"`
	Mode           string `json:"mode"`
	IssuedAt       string `json:"issuedAt"`
	Signed         bool   `json:"signed"`
}

type tradeDTO struct {
	VenueTradeID string         `json:"venueTradeId,omitempty" jsonschema:"The venue's identifier of the fill, set when the connection's connector records it; absent otherwise."`
	At           time.Time      `json:"at"`
	ExternalID   string         `json:"id"`
	Side         string         `json:"side"`
	Quantity     string         `json:"quantity"`
	Price        string         `json:"price"`
	LockPrice    string         `json:"lockPrice"`
	Commission   *commissionDTO `json:"commission,omitempty"`
}

type checkOrderBlockDTO struct {
	Account string `json:"account"`
	Code    string `json:"code"`
	Reason  string `json:"reason"`
	Details string `json:"details"`
}

func toAccountDTO(a domain.Account, block domain.AccountBlockState) accountDTO {
	return accountDTO{
		Status:             a.Status(),
		Code:               string(a.Code),
		Title:              a.Title,
		Group:              a.GroupCode,
		BlockReason:        block.Reason,
		BlockSource:        string(block.Source),
		AccountBlockReason: block.AccountReason,
		GroupBlockReason:   block.GroupReason,
		Blocked:            block.Blocked,
		AccountBlocked:     block.AccountBlocked,
		GroupBlocked:       block.GroupBlocked,
	}
}

// accountBlock resolves the account's effective block. An account in no group
// needs no group read: nothing but its own flag can block it.
func accountBlock(
	ctx context.Context, src frameworkmcp.Source, a domain.Account,
) (domain.AccountBlockState, error) {
	if a.GroupCode == "" {
		return domain.ResolveAccountBlock(a, domain.AccountGroup{}), nil
	}
	groups, err := src.ListGroups(ctx)
	if err != nil {
		return domain.AccountBlockState{}, err
	}
	return domain.NewGroupBlockIndex(groups).Resolve(a), nil
}

func limitsCount(l node.AccountLimits) int {
	return len(l.RateLimits) + len(l.OrderSizeLimits) + len(l.PositionLimits) +
		len(l.SpotFundsPnlBoundsLimits) + len(l.SpotFundsLimitModes)
}

func toAuditDTO(row domain.AuditRow) auditDTO {
	return auditDTO{
		ExternalID:   row.ExternalID.String(),
		At:           row.At,
		Actor:        row.Actor,
		Action:       string(row.Action),
		Account:      string(row.Account),
		Asset:        row.Asset,
		Group:        row.Group,
		Detail:       row.Detail.Text,
		DetailCode:   string(row.Detail.Code),
		DetailParams: row.Detail.Params,
		DetailFields: row.Detail.Fields,
	}
}

func toOrderDTO(detail domain.OrderDetail) orderDTO {
	o := detail.Order
	return orderDTO{
		At:                  o.At,
		ExternalID:          o.ExternalID.String(),
		Account:             string(o.Account),
		BaseAsset:           o.BaseAsset,
		QuoteAsset:          o.QuoteAsset,
		Side:                string(o.Side),
		AmountKind:          string(o.AmountKind),
		AmountValue:         o.AmountValue,
		CommissionSubtotals: toCommissionDTOs(o.CommissionSubtotals),
		LeavesQuantity:      o.Leaves,
		Price:               o.Price,
		Status:              string(o.Status),
		Source:              string(o.Source),
		DisplayPrice:        detail.DisplayPrice,
		DropCopy:            o.DropCopy,
	}
}

func toCommissionDTO(c *domain.Commission) *commissionDTO {
	if c == nil {
		return nil
	}
	return &commissionDTO{Amount: c.Amount, Currency: c.Currency}
}

func toCommissionDTOs(in []domain.Commission) []commissionDTO {
	if in == nil {
		return []commissionDTO{}
	}
	out := make([]commissionDTO, 0, len(in))
	for i := range in {
		out = append(out, *toCommissionDTO(&in[i]))
	}
	return out
}

// toOrderApprovalDTO maps the latest signed verdict (submit, review confirm or
// review force), in history order, onto the MCP approval DTO. It falls back
// to the first attested accept/reject event of any request type, then the
// first attested event, or nil when no event carries an attestation.
func toOrderApprovalDTO(detail domain.OrderDetail) *orderApprovalDTO {
	att := latestVerdictAttestation(detail)
	if att == nil {
		return nil
	}
	return &orderApprovalDTO{
		SignedEnvelope: att.SignedEnvelope,
		KeyID:          att.KeyID,
		Alg:            att.Alg,
		Mode:           att.Mode,
		IssuedAt:       att.IssuedAt,
		Signed:         att.Alg == "ed25519",
	}
}

// latestVerdictAttestation returns the latest signed verdict (submit, review
// confirm or review force), in history order. It falls back to the first
// attested accept/reject event of any request type, then the first attested
// event, or nil when no event carries an attestation.
func latestVerdictAttestation(detail domain.OrderDetail) *domain.EventAttestation {
	var first *domain.EventAttestation
	var firstAcceptReject *domain.EventAttestation
	var lastVerdict *domain.EventAttestation
	for i := range detail.Events {
		att := detail.Events[i].Attestation
		if att == nil {
			continue
		}
		if first == nil {
			first = att
		}
		switch detail.Events[i].Type {
		case domain.OrderEventPreTradeAccepted, domain.OrderEventPreTradeRejected:
			if firstAcceptReject == nil {
				firstAcceptReject = att
			}
			fallthrough
		case domain.OrderEventPreTradeReview:
			if att.RequestType == domain.AttestationRequestSubmit ||
				att.RequestType == domain.AttestationRequestReviewConfirm ||
				att.RequestType == domain.AttestationRequestReviewForce {
				lastVerdict = att
			}
		}
	}
	if lastVerdict != nil {
		return lastVerdict
	}
	if firstAcceptReject != nil {
		return firstAcceptReject
	}
	return first
}

func toTradeDTOs(trades []domain.Trade) []tradeDTO {
	out := make([]tradeDTO, 0, len(trades))
	for _, t := range trades {
		out = append(out, tradeDTO{
			VenueTradeID: t.VenueTradeID,
			At:           t.At,
			ExternalID:   t.ExternalID.String(),
			Side:         string(t.Side),
			Quantity:     t.Quantity,
			Price:        t.Price,
			LockPrice:    t.LockPrice,
			Commission:   toCommissionDTO(t.Commission),
		})
	}
	return out
}

func toAuditDTOs(rows []domain.AuditRow) []auditDTO {
	out := make([]auditDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAuditDTO(r))
	}
	return out
}

func toCheckOrderOutput(r domain.CheckResult) checkOrderOutput {
	rejects := make([]httpx.OrderRejectDTO, 0, len(r.Rejects))
	for _, rej := range r.Rejects {
		rejects = append(rejects, httpx.ToOrderRejectDTO(rej))
	}
	var block *checkOrderBlockDTO
	if r.WouldBlock != nil {
		block = &checkOrderBlockDTO{
			Account: string(r.WouldBlock.Account),
			Code:    r.WouldBlock.Code,
			Reason:  r.WouldBlock.Reason,
			Details: r.WouldBlock.Details,
		}
	}
	return checkOrderOutput{
		Verdict:           r.Verdict,
		Held:              r.Held,
		WouldBlock:        block,
		Rejects:           rejects,
		Reviews:           httpx.ToReviewMarkDTOs(r.Reviews),
		WouldDisplayPrice: r.WouldLockPrice,
		Passed:            r.Passed,
	}
}

func healthHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[healthInput, healthOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		_ healthInput,
	) (string, healthOutput, error) {
		status, err := src.Status(ctx)
		if err != nil {
			return "", healthOutput{}, toolError(err)
		}
		out := toHealthOutput(status)
		return summarizeHealth(out), out, nil
	}
}

func getAccountStateHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[getAccountStateInput, getAccountStateOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in getAccountStateInput,
	) (string, getAccountStateOutput, error) {
		id := domain.AccountID(strings.TrimSpace(in.Account))
		// A composition that fixes one account resolves an omitted one in the
		// Source.
		if id == "" && src.AccountFeatures().Accounts() {
			return "", getAccountStateOutput{}, fmt.Errorf("account is required")
		}
		acc, limits, err := src.GetAccountState(ctx, id)
		if err != nil {
			return "", getAccountStateOutput{}, toolError(err)
		}
		block, err := accountBlock(ctx, src, acc)
		if err != nil {
			return "", getAccountStateOutput{}, toolError(err)
		}
		out := getAccountStateOutput{
			Account: toAccountDTO(acc, block),
			Limits:  httpx.ToAccountLimitsDTO(limits),
		}
		summary := fmt.Sprintf(
			"account %s: %d limit(s)", acc.Code, limitsCount(limits),
		)
		if block.Blocked {
			// Name the blocking tier only; the operator-supplied reason stays
			// in the structured content.
			summary += fmt.Sprintf(" - blocked (%s)", block.Source)
		}
		return summary, out, nil
	}
}

func getLimitsHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[getLimitsInput, getLimitsOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in getLimitsInput,
	) (string, getLimitsOutput, error) {
		account := domain.AccountID(strings.TrimSpace(in.Account))
		limits, err := src.ListLimits(ctx, account)
		if err != nil {
			return "", getLimitsOutput{}, toolError(err)
		}
		out := getLimitsOutput{Limits: httpx.ToAccountLimitsDTO(limits)}
		return fmt.Sprintf("%d limit(s)", limitsCount(limits)), out, nil
	}
}

func getOrderHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[getOrderInput, getOrderOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in getOrderInput,
	) (string, getOrderOutput, error) {
		id := strings.TrimSpace(in.OrderExternalID)
		if id == "" {
			return "", getOrderOutput{}, fmt.Errorf("id is required")
		}
		detail, err := src.GetOrder(ctx, id)
		if err != nil {
			return "", getOrderOutput{}, toolError(err)
		}
		view, err := backend.OrderReviewView(detail)
		if err != nil {
			return "", getOrderOutput{}, toolError(err)
		}
		out := getOrderOutput{
			Order:    toOrderDTO(detail),
			Approval: toOrderApprovalDTO(detail),
			Trades:   toTradeDTOs(detail.Trades),
		}
		if view != nil {
			review, err := httpx.ToOrderReviewDTO(view, storedTradingRouteDTO)
			if err != nil {
				return "", getOrderOutput{}, toolError(err)
			}
			out.Review = &review
		}
		if detail.Venue != nil {
			venue, err := httpx.ToVenueOrderDTO(*detail.Venue, storedTradingRouteDTO)
			if err != nil {
				return "", getOrderOutput{}, toolError(errStoredVenueOrderRoute)
			}
			out.VenueOrder = &venue
		}
		return fmt.Sprintf(
			"order %s: %s (%d fill(s))",
			detail.Order.ExternalID.String(),
			detail.Order.Status,
			len(detail.Trades),
		), out, nil
	}
}

func auditCategoryActions(category string) []domain.AuditAction {
	actions, known := domain.AuditActionsForCategory(strings.TrimSpace(category))
	if !known {
		return domain.AuditActionsByCategory(domain.AuditCategoryControl)
	}
	return actions
}

func getAuditHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[getAuditInput, getAuditOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in getAuditInput,
	) (string, getAuditOutput, error) {
		n := in.Limit
		if n <= 0 {
			n = listDefaultLimit
		}
		if n > listMaxLimit {
			n = listMaxLimit
		}
		filter := domain.AuditFilter{
			Account: domain.AccountID(strings.TrimSpace(in.Account)),
			Actions: auditCategoryActions(in.Category),
		}
		rows, err := src.ListAuditFiltered(ctx, filter, n)
		if err != nil {
			return "", getAuditOutput{}, toolError(err)
		}
		out := getAuditOutput{Entries: toAuditDTOs(rows)}
		return fmt.Sprintf("%d audit entry/entries", len(rows)), out, nil
	}
}

func checkOrderHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[checkOrderInput, checkOrderOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in checkOrderInput,
	) (string, checkOrderOutput, error) {
		features := src.AccountFeatures()
		account := domain.AccountID(strings.TrimSpace(in.Account))
		// A composition that fixes one account resolves an omitted one in the
		// Source.
		if account == "" && features.Accounts() {
			return "", checkOrderOutput{}, fmt.Errorf("account is required")
		}
		probe := domain.OrderProbe{
			Account:     account,
			BaseAsset:   strings.TrimSpace(in.BaseAsset),
			QuoteAsset:  strings.TrimSpace(in.QuoteAsset),
			Side:        domain.OrderSide(strings.TrimSpace(in.Side)),
			AmountKind:  domain.OrderAmountKind(strings.TrimSpace(in.AmountKind)),
			AmountValue: strings.TrimSpace(in.AmountValue),
			Price:       strings.TrimSpace(in.Price),
		}
		result, err := src.CheckOrder(ctx, probe)
		if err != nil {
			return "", checkOrderOutput{}, toolError(err)
		}
		// The Source checked the composition's one account when none was named.
		account = features.AccountFor(account)
		out := toCheckOrderOutput(result)
		switch result.Verdict {
		case domain.VerdictAccept:
			return fmt.Sprintf("check %s: accept", account), out, nil
		case domain.VerdictReject:
			return fmt.Sprintf("check %s: reject - %d reason(s)", account, len(result.Rejects)), out, nil
		case domain.VerdictReview:
			hold := "without funds held"
			if result.Held {
				hold = "with funds held"
			}
			return fmt.Sprintf("check %s: review - %d reason(s); if submit_order is permitted and the risk result is unchanged, it records awaiting_review %s",
				account, len(result.Reviews), hold), out, nil
		default:
			return "", checkOrderOutput{}, fmt.Errorf("unknown check verdict %q", result.Verdict)
		}
	}
}

func setMarketDataInstrumentHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[setMarketDataInstrumentInput, setMarketDataInstrumentOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in setMarketDataInstrumentInput,
	) (string, setMarketDataInstrumentOutput, error) {
		instanceID := strings.TrimSpace(in.InstanceExternalID)
		externalSymbol := strings.TrimSpace(in.ExternalSymbol)
		if instanceID == "" {
			return "", setMarketDataInstrumentOutput{}, fmt.Errorf("id is required")
		}
		if externalSymbol == "" {
			return "", setMarketDataInstrumentOutput{}, fmt.Errorf("externalSymbol is required")
		}
		if err := src.SetMarketDataInstrumentEnabled(
			ctx, instanceID, externalSymbol, in.Enabled,
		); err != nil {
			return "", setMarketDataInstrumentOutput{}, toolError(err)
		}
		out := setMarketDataInstrumentOutput{
			InstanceExternalID: instanceID,
			ExternalSymbol:     externalSymbol,
			Enabled:            in.Enabled,
		}
		state := "disabled"
		if in.Enabled {
			state = "enabled"
		}
		return fmt.Sprintf(
			"market-data instrument %s/%s %s",
			instanceID,
			externalSymbol,
			state,
		), out, nil
	}
}

// missingAccountPolicy is the missing-account policy a tool passes the core:
// the missingAccount argument when the call names account, and none when it
// names no account, as REST ignores the query parameter of a request that
// names none. A composition that fixes one account resolves an omitted
// account to that account, and the core would apply a policy passed with it
// there.
func missingAccountPolicy(
	account domain.AccountID, missingAccount string,
) domain.MissingAccountPolicy {
	if account == "" {
		return ""
	}
	return domain.MissingAccountPolicy(missingAccount)
}

func submitOrderHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[submitOrderInput, submitOrderOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in submitOrderInput,
	) (string, submitOrderOutput, error) {
		// A composition that fixes one account resolves an omitted one in the
		// Source. The missing-account policy belongs to an account the caller
		// named, so only then is it passed and parsed, as over REST.
		account := domain.AccountID(strings.TrimSpace(in.Account))
		if account == "" && src.AccountFeatures().Accounts() {
			return "", submitOrderOutput{}, fmt.Errorf("account is required")
		}
		missing := missingAccountPolicy(account, strings.TrimSpace(in.MissingAccount))
		if account != "" {
			if err := domain.ValidateMissingAccountPolicy(missing); err != nil {
				return "", submitOrderOutput{}, err
			}
		}
		o := domain.Order{
			Account:     account,
			BaseAsset:   strings.TrimSpace(in.BaseAsset),
			QuoteAsset:  strings.TrimSpace(in.QuoteAsset),
			Side:        domain.OrderSide(strings.TrimSpace(in.Side)),
			AmountKind:  domain.OrderAmountKind(strings.TrimSpace(in.AmountKind)),
			AmountValue: strings.TrimSpace(in.AmountValue),
			Price:       strings.TrimSpace(in.Price),
		}
		if supplied := strings.TrimSpace(in.ExternalID); supplied != "" {
			id, err := domain.ParseExternalID(supplied)
			if err != nil {
				return "", submitOrderOutput{}, fmt.Errorf("invalid id: %s", err)
			}
			o.ExternalID = id
		}
		mode := strings.TrimSpace(in.Mode)
		res, err := src.SubmitOrder(ctx, o, mode, missing)
		if err != nil {
			return "", submitOrderOutput{}, toolError(err)
		}
		out := submitOrderOutput{
			AlertFailure:    httpx.ToAlertFailureDTO(res.AlertFailure),
			SignedApproval:  res.SignedApproval,
			KeyID:           res.KeyID,
			OrderExternalID: res.OrderExternalID,
			Verdict:         string(res.Verdict),
			Reasons:         httpx.ToOrderRejectDTOs(res.Reasons),
			Reviews:         httpx.ToReviewMarkDTOs(res.Reviews),
		}
		switch res.Verdict {
		case domain.VerdictAccept:
			return fmt.Sprintf(
				"order %s approved - approval envelope issued",
				res.OrderExternalID,
			), out, nil
		case domain.VerdictReject:
			return fmt.Sprintf(
				"order %s rejected - %d reason(s)",
				res.OrderExternalID,
				len(res.Reasons),
			), out, nil
		case domain.VerdictReview:
			return fmt.Sprintf("order %s: awaiting_review - %d reason(s); external routing requires operator approval; get_order reports the order status and approval",
				res.OrderExternalID, len(res.Reviews)), out, nil
		default:
			return "", submitOrderOutput{}, fmt.Errorf("unknown order verdict %q", res.Verdict)
		}
	}
}

func submitDropCopyOrderHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[submitDropCopyOrderInput, submitDropCopyOrderOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in submitDropCopyOrderInput,
	) (string, submitDropCopyOrderOutput, error) {
		// A composition that fixes one account resolves an omitted one in the
		// Source. The missing-account policy belongs to an account the caller
		// named, so only then is it passed and checked, as over REST.
		account := domain.AccountID(strings.TrimSpace(in.Account))
		if account == "" && src.AccountFeatures().Accounts() {
			return "", submitDropCopyOrderOutput{}, fmt.Errorf("account is required")
		}
		missing := missingAccountPolicy(account, strings.TrimSpace(in.MissingAccount))
		if account != "" {
			if err := domain.ValidateDropCopyMissingAccountPolicy(missing); err != nil {
				return "", submitDropCopyOrderOutput{}, err
			}
		}
		o := domain.Order{
			Account:     account,
			BaseAsset:   strings.TrimSpace(in.BaseAsset),
			QuoteAsset:  strings.TrimSpace(in.QuoteAsset),
			Side:        domain.OrderSide(strings.TrimSpace(in.Side)),
			AmountKind:  domain.OrderAmountKind(strings.TrimSpace(in.AmountKind)),
			AmountValue: strings.TrimSpace(in.AmountValue),
			Price:       strings.TrimSpace(in.Price),
		}
		if supplied := strings.TrimSpace(in.ExternalID); supplied != "" {
			id, err := domain.ParseExternalID(supplied)
			if err != nil {
				return "", submitDropCopyOrderOutput{}, fmt.Errorf("invalid id: %s", err)
			}
			o.ExternalID = id
		}
		res, err := src.SubmitDropCopyOrder(ctx, o, missing)
		if err != nil {
			return "", submitDropCopyOrderOutput{}, toolError(err)
		}
		out := submitDropCopyOrderOutput{
			OrderExternalID: res.OrderExternalID,
			Status:          string(res.Status),
		}
		return fmt.Sprintf(
			"drop-copy order %s recorded without approval envelope",
			res.OrderExternalID,
		), out, nil
	}
}

func confirmExecutionHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[confirmExecutionInput, confirmExecutionOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in confirmExecutionInput,
	) (string, confirmExecutionOutput, error) {
		orderExternalID := strings.TrimSpace(in.OrderExternalID)
		if orderExternalID == "" {
			return "", confirmExecutionOutput{}, fmt.Errorf("id is required")
		}
		order, att, err := src.ConfirmExecution(ctx, orderExternalID)
		if err != nil {
			return "", confirmExecutionOutput{}, toolError(err)
		}
		out := confirmExecutionOutput{
			OrderExternalID:   order.ExternalID.String(),
			Status:            string(order.Status),
			SignedAttestation: att.SignedAttestation,
			KeyID:             att.KeyID,
		}
		return fmt.Sprintf(
			"order %s confirmed: %s",
			order.ExternalID.String(),
			order.Status,
		), out, nil
	}
}

func cancelHandler(
	src frameworkmcp.Source,
) frameworkmcp.ToolBody[cancelInput, cancelOutput] {
	return func(
		ctx context.Context,
		_ *sdkmcp.ServerSession,
		in cancelInput,
	) (string, cancelOutput, error) {
		orderExternalID := strings.TrimSpace(in.OrderExternalID)
		if orderExternalID == "" {
			return "", cancelOutput{}, fmt.Errorf("id is required")
		}
		order, att, err := src.CancelOrder(
			ctx,
			orderExternalID,
			in.LeavesQuantity,
			strings.TrimSpace(in.Reason),
		)
		if err != nil {
			return "", cancelOutput{}, toolError(err)
		}
		out := cancelOutput{
			OrderExternalID:   order.ExternalID.String(),
			Status:            string(order.Status),
			SignedAttestation: att.SignedAttestation,
			KeyID:             att.KeyID,
		}
		return fmt.Sprintf(
			"order %s cancelled: %s",
			order.ExternalID.String(),
			order.Status,
		), out, nil
	}
}

func toHealthOutput(status frameworkmcp.Status) healthOutput {
	n := status.Node
	return healthOutput{
		Node: healthNode{
			Engine: healthEngine{
				Version:      n.Engine.Version,
				BuildProfile: n.Engine.BuildProfile,
				Running:      n.Engine.Running,
			},
			Store: healthStore{
				Path:          n.Store.Path,
				SchemaVersion: n.Store.SchemaVersion,
				Reachable:     n.Store.Reachable,
			},
		},
		Healthy: status.Healthy,
	}
}

func summarizeHealth(out healthOutput) string {
	if out.Healthy {
		return "officer healthy"
	}
	return "officer degraded"
}

// errStoredVenueOrderRoute replaces the route converter's error when a stored
// venue order's route fails to encode.
var errStoredVenueOrderRoute = errors.New("stored venue order route is invalid")

func storedTradingRouteDTO(raw string) (map[string]any, error) {
	if err := domain.ValidateTradingRoute(raw); err != nil {
		return nil, fmt.Errorf("stored trading route is invalid")
	}
	var route map[string]any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&route); err != nil {
		return nil, fmt.Errorf("stored trading route is invalid")
	}
	return route, nil
}

type tradingConnectionOutput struct {
	Connection httpx.TradingConnectionDTO `json:"connection"`
}
type tradingConnectionInput struct {
	Connection string `json:"connection" jsonschema:"Trading connection id"`
}
type createTradingConnectionInput struct {
	ID          string             `json:"id,omitempty" jsonschema:"Optional connection id; omitted lets the store assign one"`
	Provider    string             `json:"provider" jsonschema:"Trading provider type; e.g. alpaca, binance, bybit, coinbase, ib, etoro, okx, kraken, bitget or openalgo"`
	Label       string             `json:"label" jsonschema:"Display label for the trading connection"`
	Mode        domain.TradingMode `json:"mode" jsonschema:"paper or live"`
	Credentials map[string]any     `json:"credentials" jsonschema:"Write-only provider credential object; Alpaca, Binance and Bybit use {apiKey, apiSecret} (Binance and Bybit: an HMAC key pair); Coinbase uses {apiKeyId, apiKeySecret} (apiKeyId: the CDP API key ID organizations/{org}/apiKeys/{id}; apiKeySecret: the Secret, an EC P-256 private key as an unencrypted SEC1 PEM ('-----BEGIN EC PRIVATE KEY-----'), with line breaks or with the escaped newline sequences the Coinbase key dialog shows; Ed25519 keys are refused); IB uses {host, port, clientId?}; eToro uses {apiKey, userKey}; Kraken spot uses {apiKey, apiSecret} in live mode only; Bitget spot uses {apiKey, apiSecret, passphrase} with demo keys in paper mode or live keys in live mode; OKX uses {apiKey, apiSecret, passphrase, site} (all required); site is the OKX site the account is registered on: www.okx.com (global accounts), my.okx.com (EEA accounts) or app.okx.com (US and Australian accounts); OKX paper mode uses demo trading with demo API keys and live mode uses live trading; OKX supports spot cash trading only, with no venue account binding; OpenAlgo uses {url, wsUrl, apiKey}, with non-secret url and wsUrl returned under settings and a write-only key"`
	Enabled     *bool              `json:"enabled" jsonschema:"Required: whether the trading connection is enabled"`
}
type updateTradingConnectionInput struct {
	Connection  string         `json:"connection" jsonschema:"Trading connection id"`
	Label       *string        `json:"label,omitempty" jsonschema:"Optional display label; omitted keeps the stored value"`
	Credentials map[string]any `json:"credentials,omitempty" jsonschema:"Optional write-only provider credential object; Alpaca, Binance and Bybit use {apiKey, apiSecret} (Binance and Bybit: an HMAC key pair); Coinbase uses {apiKeyId, apiKeySecret} (apiKeyId: the CDP API key ID organizations/{org}/apiKeys/{id}; apiKeySecret: the Secret, an EC P-256 private key as an unencrypted SEC1 PEM ('-----BEGIN EC PRIVATE KEY-----'), with line breaks or with the escaped newline sequences the Coinbase key dialog shows; Ed25519 keys are refused); IB uses {host, port, clientId?}; eToro uses {apiKey, userKey}; Kraken spot uses {apiKey, apiSecret} in live mode only; Bitget spot uses {apiKey, apiSecret, passphrase} with demo keys in paper mode or live keys in live mode; OKX uses {apiKey, apiSecret, passphrase, site} (all required); site is the OKX site the account is registered on: www.okx.com (global accounts), my.okx.com (EEA accounts) or app.okx.com (US and Australian accounts); OKX paper mode uses demo trading with demo API keys and live mode uses live trading; OKX supports spot cash trading only, with no venue account binding; OpenAlgo uses {url, wsUrl, apiKey}, with non-secret url and wsUrl returned under settings and a write-only key; omitted keeps the stored value; an OpenAlgo update that changes url is refused; a changed wsUrl must carry apiKey"`
}

func (in *updateTradingConnectionInput) UnmarshalJSON(data []byte) error {
	var raw struct {
		Connection  string          `json:"connection"`
		Label       json.RawMessage `json:"label"`
		Credentials json.RawMessage `json:"credentials"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	*in = updateTradingConnectionInput{Connection: raw.Connection}
	if len(raw.Label) != 0 {
		var label string
		if err := json.Unmarshal(raw.Label, &label); err != nil {
			return fmt.Errorf("label must be a string")
		}
		in.Label = &label
	}
	if len(raw.Credentials) != 0 {
		if err := json.Unmarshal(raw.Credentials, &in.Credentials); err != nil || in.Credentials == nil {
			return fmt.Errorf("credentials must be a JSON object")
		}
	}
	return nil
}

type setTradingConnectionEnabledInput struct {
	Connection string `json:"connection" jsonschema:"Trading connection id"`
	Enabled    *bool  `json:"enabled" jsonschema:"Required: whether the trading connection is enabled"`
}
type checkTradingConnectionOutput struct {
	VenueIdentity string `json:"venueIdentity"`
	VenueStatus   string `json:"venueStatus"`
}
type setTradingInstrumentInput struct {
	MissingAsset string `json:"missingAsset" jsonschema:"Required: reject an unknown base or quote asset (asset_missing) or create each missing asset. An agent cannot change mappings."`
	tradingInstrumentMapping
}

type tradingInstrumentMapping struct {
	Connection     string `json:"connection" jsonschema:"Trading connection id"`
	ExternalSymbol string `json:"externalSymbol" jsonschema:"Provider's venue symbol"`
	BaseAsset      string `json:"baseAsset" jsonschema:"Officer asset being bought or sold"`
	QuoteAsset     string `json:"quoteAsset" jsonschema:"Officer asset used for pricing"`
	Enabled        *bool  `json:"enabled" jsonschema:"Required: whether the instrument mapping is enabled"`
}
type tradingSymbolInput struct {
	Connection     string `json:"connection" jsonschema:"Trading connection id"`
	ExternalSymbol string `json:"externalSymbol" jsonschema:"Provider's venue symbol"`
}
type verifyTradingSymbolOutput struct {
	Supported bool   `json:"supported"`
	Exists    bool   `json:"exists"`
	Tradable  bool   `json:"tradable"`
	Details   string `json:"details,omitempty"`
}
type searchTradingSymbolsInput struct {
	Connection string `json:"connection" jsonschema:"Trading connection id"`
	Query      string `json:"query" jsonschema:"Venue symbol search query"`
}
type tradingSymbolMatchDTO struct {
	Symbol     string `json:"symbol"`
	Name       string `json:"name,omitempty"`
	Class      string `json:"class,omitempty"`
	Exchange   string `json:"exchange,omitempty"`
	BaseAsset  string `json:"baseAsset,omitempty"`
	QuoteAsset string `json:"quoteAsset,omitempty"`
	Tradable   bool   `json:"tradable"`
}
type searchTradingSymbolsOutput struct {
	Supported bool                    `json:"supported"`
	Matches   []tradingSymbolMatchDTO `json:"matches"`
}
type grantTradingAccessInput struct {
	Connection   string `json:"connection" jsonschema:"Trading connection id"`
	Account      string `json:"account,omitempty" jsonschema:"Officer account code; set exactly one of account or accountGroup"`
	AccountGroup string `json:"accountGroup,omitempty" jsonschema:"Account group code; set exactly one of account or accountGroup"`
	VenueAccount string `json:"venueAccount,omitempty" jsonschema:"Optional provider venue account id"`
}
type revokeTradingAccessInput struct {
	Connection   string `json:"connection" jsonschema:"Trading connection id"`
	Account      string `json:"account,omitempty" jsonschema:"Officer account code; set exactly one of account or accountGroup"`
	AccountGroup string `json:"accountGroup,omitempty" jsonschema:"Account group code; set exactly one of account or accountGroup"`
}
type tradingAccountInput struct {
	Connection string `json:"connection" jsonschema:"Trading connection id"`
	Account    string `json:"account" jsonschema:"Officer account code"`
}
type listTradingDestinationsInput struct {
	Account string             `json:"account" jsonschema:"Officer account code"`
	Mode    domain.TradingMode `json:"mode,omitempty" jsonschema:"Optional paper or live filter; omitted lists every mode"`
}
type listTradingDestinationsOutput struct {
	Destinations []httpx.TradingDestinationDTO `json:"destinations"`
}

func toolError(err error) error { return frameworkmcp.ToolError(err) }

func tradingConnectionSnapshot(ctx context.Context, src frameworkmcp.Source, id string) (httpx.TradingConnectionDTO, error) {
	status, err := src.GetTrading(ctx)
	if err != nil {
		return httpx.TradingConnectionDTO{}, err
	}
	for _, c := range status.Connections {
		if c.ExternalID.String() == id {
			return httpx.ToTradingConnectionDTO(c), nil
		}
	}
	return httpx.TradingConnectionDTO{}, fmt.Errorf("trading connection is missing from the snapshot")
}

func getTradingHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[struct{}, httpx.TradingDTO] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in struct{}) (string, httpx.TradingDTO, error) {
		status, err := src.GetTrading(ctx)
		if err != nil {
			return "", httpx.TradingDTO{}, toolError(err)
		}
		return "trading connections", httpx.ToTradingDTO(status), nil
	}
}

func getCredentialStorageHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[struct{}, httpx.CredentialStorageDTO] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, _ struct{}) (string, httpx.CredentialStorageDTO, error) {
		storage, err := src.CredentialStorage(ctx)
		if err != nil {
			return "", httpx.CredentialStorageDTO{}, toolError(err)
		}
		return "credential storage", httpx.ToCredentialStorageDTO(storage), nil
	}
}
func createTradingConnectionHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[createTradingConnectionInput, tradingConnectionOutput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in createTradingConnectionInput) (string, tradingConnectionOutput, error) {
		if strings.TrimSpace(in.Provider) == "" {
			return "", tradingConnectionOutput{}, fmt.Errorf("provider is required")
		}
		if strings.TrimSpace(in.Label) == "" {
			return "", tradingConnectionOutput{}, fmt.Errorf("label is required")
		}
		if strings.TrimSpace(string(in.Mode)) == "" {
			return "", tradingConnectionOutput{}, fmt.Errorf("mode is required")
		}

		if !domain.TradingModeSupported(in.Mode) {
			return "", tradingConnectionOutput{}, fmt.Errorf("mode must be paper or live")
		}
		if in.Credentials == nil {
			return "", tradingConnectionOutput{}, fmt.Errorf("credentials is required")
		}
		if in.Enabled == nil {
			return "", tradingConnectionOutput{}, fmt.Errorf("enabled is required")
		}
		credentials, err := json.Marshal(in.Credentials)
		if err != nil {
			return "", tradingConnectionOutput{}, fmt.Errorf("credentials must be a JSON object")
		}
		connection := domain.TradingConnection{ExternalID: domain.ExternalID(in.ID), Provider: in.Provider, Label: in.Label, Mode: in.Mode, Credentials: string(credentials), Enabled: *in.Enabled}
		created, err := src.CreateTradingConnection(ctx, connection)
		if err != nil {
			return "", tradingConnectionOutput{}, toolError(err)
		}
		snapshot, err := tradingConnectionSnapshot(ctx, src, created.ExternalID.String())
		if err != nil {
			return "", tradingConnectionOutput{}, toolError(err)
		}
		return "trading connection created", tradingConnectionOutput{Connection: snapshot}, nil
	}
}
func updateTradingConnectionHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[updateTradingConnectionInput, tradingConnectionOutput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in updateTradingConnectionInput) (string, tradingConnectionOutput, error) {
		connection := strings.TrimSpace(in.Connection)
		if connection == "" {
			return "", tradingConnectionOutput{}, fmt.Errorf("connection is required")
		}

		label := ""
		if in.Label != nil {
			label = *in.Label
			if strings.TrimSpace(label) == "" {
				return "", tradingConnectionOutput{}, fmt.Errorf("label is required")
			}
		}
		credentials := ""
		if in.Credentials != nil {
			raw, err := json.Marshal(in.Credentials)
			if err != nil {
				return "", tradingConnectionOutput{}, fmt.Errorf("credentials must be a JSON object")
			}
			credentials = string(raw)
		}
		if err := src.UpdateTradingConnectionSettings(ctx, connection, label, credentials); err != nil {
			return "", tradingConnectionOutput{}, toolError(err)
		}
		snapshot, err := tradingConnectionSnapshot(ctx, src, connection)
		if err != nil {
			return "", tradingConnectionOutput{}, toolError(err)
		}
		return "trading connection updated", tradingConnectionOutput{Connection: snapshot}, nil
	}
}
func checkTradingConnectionHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[tradingConnectionInput, checkTradingConnectionOutput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in tradingConnectionInput) (string, checkTradingConnectionOutput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", checkTradingConnectionOutput{}, fmt.Errorf("connection is required")
		}

		info, err := src.CheckTradingConnection(ctx, in.Connection)
		if err != nil {
			return "", checkTradingConnectionOutput{}, toolError(err)
		}
		return "trading connection checked", checkTradingConnectionOutput{VenueIdentity: info.Identity, VenueStatus: info.Status}, nil
	}
}
func setTradingConnectionEnabledHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[setTradingConnectionEnabledInput, setTradingConnectionEnabledInput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in setTradingConnectionEnabledInput) (string, setTradingConnectionEnabledInput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", setTradingConnectionEnabledInput{}, fmt.Errorf("connection is required")
		}
		if in.Enabled == nil {
			return "", setTradingConnectionEnabledInput{}, fmt.Errorf("enabled is required")
		}
		if err := src.SetTradingConnectionEnabled(ctx, in.Connection, *in.Enabled); err != nil {
			return "", setTradingConnectionEnabledInput{}, toolError(err)
		}
		return "set trading connection enabled", in, nil
	}
}
func setTradingInstrumentHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[setTradingInstrumentInput, tradingInstrumentMapping] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in setTradingInstrumentInput) (string, tradingInstrumentMapping, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", tradingInstrumentMapping{}, fmt.Errorf("connection is required")
		}
		if strings.TrimSpace(in.ExternalSymbol) == "" {
			return "", tradingInstrumentMapping{}, fmt.Errorf("externalSymbol is required")
		}
		if strings.TrimSpace(in.BaseAsset) == "" {
			return "", tradingInstrumentMapping{}, fmt.Errorf("baseAsset is required")
		}
		if strings.TrimSpace(in.QuoteAsset) == "" {
			return "", tradingInstrumentMapping{}, fmt.Errorf("quoteAsset is required")
		}
		if in.Enabled == nil {
			return "", tradingInstrumentMapping{}, fmt.Errorf("enabled is required")
		}
		if err := src.UpsertTradingInstrument(ctx, domain.TradingInstrument{Connection: domain.ExternalID(in.Connection), ExternalSymbol: in.ExternalSymbol, BaseAsset: in.BaseAsset, QuoteAsset: in.QuoteAsset, Enabled: *in.Enabled}, domain.MissingAssetPolicy(in.MissingAsset)); err != nil {
			return "", tradingInstrumentMapping{}, toolError(err)
		}
		return "set trading instrument", in.tradingInstrumentMapping, nil
	}
}
func deleteTradingInstrumentHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[tradingSymbolInput, tradingSymbolInput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in tradingSymbolInput) (string, tradingSymbolInput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", tradingSymbolInput{}, fmt.Errorf("connection is required")
		}
		if strings.TrimSpace(in.ExternalSymbol) == "" {
			return "", tradingSymbolInput{}, fmt.Errorf("externalSymbol is required")
		}
		if err := src.DeleteTradingInstrument(ctx, in.Connection, in.ExternalSymbol); err != nil {
			return "", tradingSymbolInput{}, toolError(err)
		}
		return "delete trading instrument", in, nil
	}
}
func grantTradingAccessHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[grantTradingAccessInput, grantTradingAccessInput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in grantTradingAccessInput) (string, grantTradingAccessInput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", grantTradingAccessInput{}, fmt.Errorf("connection is required")
		}
		// Both subjects reach the Source, whose validation refuses them; a
		// second rule here would drift from it, as in the REST handler. When
		// the composition fixes one account, an omitted subject reaches the
		// Source, whose account scope supplies that account.
		if src.AccountFeatures().Accounts() &&
			strings.TrimSpace(in.Account) == "" && strings.TrimSpace(in.AccountGroup) == "" {
			return "", grantTradingAccessInput{}, fmt.Errorf("account or accountGroup is required")
		}
		if err := src.PutTradingAccess(ctx, domain.TradingAccess{Connection: domain.ExternalID(in.Connection), Account: domain.AccountID(in.Account), AccountGroup: in.AccountGroup, VenueAccount: in.VenueAccount}); err != nil {
			return "", grantTradingAccessInput{}, toolError(err)
		}
		return "grant trading access", in, nil
	}
}
func revokeTradingAccessHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[revokeTradingAccessInput, revokeTradingAccessInput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in revokeTradingAccessInput) (string, revokeTradingAccessInput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", revokeTradingAccessInput{}, fmt.Errorf("connection is required")
		}
		// Both subjects reach the Source, whose validation refuses them; a
		// second rule here would drift from it, as in the REST handler. When
		// the composition fixes one account, an omitted subject reaches the
		// Source, whose account scope supplies that account.
		if src.AccountFeatures().Accounts() &&
			strings.TrimSpace(in.Account) == "" && strings.TrimSpace(in.AccountGroup) == "" {
			return "", revokeTradingAccessInput{}, fmt.Errorf("account or accountGroup is required")
		}
		if err := src.RemoveTradingAccess(ctx, domain.ExternalID(in.Connection), domain.AccountID(in.Account), in.AccountGroup); err != nil {
			return "", revokeTradingAccessInput{}, toolError(err)
		}
		return "revoke trading access", in, nil
	}
}
func setTradingFeeAccountHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[tradingAccountInput, tradingAccountInput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in tradingAccountInput) (string, tradingAccountInput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", tradingAccountInput{}, fmt.Errorf("connection is required")
		}
		features := src.AccountFeatures()
		if features.Accounts() && strings.TrimSpace(in.Account) == "" {
			return "", tradingAccountInput{}, fmt.Errorf("account is required")
		}
		// The Source reads an empty fee account as a clear, so an omitted one
		// is named here as the composition's one account, as over REST.
		account := features.AccountFor(domain.AccountID(in.Account))
		if err := src.SetTradingFeeAccount(ctx, domain.ExternalID(in.Connection), account); err != nil {
			return "", tradingAccountInput{}, toolError(err)
		}
		in.Account = string(account)
		return "set trading fee account", in, nil
	}
}
func clearTradingFeeAccountHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[tradingConnectionInput, tradingConnectionInput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in tradingConnectionInput) (string, tradingConnectionInput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", tradingConnectionInput{}, fmt.Errorf("connection is required")
		}
		if err := src.SetTradingFeeAccount(ctx, domain.ExternalID(in.Connection), ""); err != nil {
			return "", tradingConnectionInput{}, toolError(err)
		}
		return "clear trading fee account", in, nil
	}
}
func verifyTradingSymbolHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[tradingSymbolInput, verifyTradingSymbolOutput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in tradingSymbolInput) (string, verifyTradingSymbolOutput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", verifyTradingSymbolOutput{}, fmt.Errorf("connection is required")
		}
		if strings.TrimSpace(in.ExternalSymbol) == "" {
			return "", verifyTradingSymbolOutput{}, fmt.Errorf("externalSymbol is required")
		}

		result, err := src.VerifyTradingSymbol(ctx, in.Connection, in.ExternalSymbol)
		if err != nil {
			return "", verifyTradingSymbolOutput{}, toolError(err)
		}
		return "trading symbol verified", verifyTradingSymbolOutput{Supported: result.Supported, Exists: result.Exists, Tradable: result.Tradable, Details: result.Details}, nil
	}
}
func searchTradingSymbolsHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[searchTradingSymbolsInput, searchTradingSymbolsOutput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in searchTradingSymbolsInput) (string, searchTradingSymbolsOutput, error) {
		if strings.TrimSpace(in.Connection) == "" {
			return "", searchTradingSymbolsOutput{}, fmt.Errorf("connection is required")
		}
		if strings.TrimSpace(in.Query) == "" {
			return "", searchTradingSymbolsOutput{}, fmt.Errorf("query is required")
		}

		result, err := src.SearchTradingSymbols(ctx, in.Connection, in.Query)
		if err != nil {
			return "", searchTradingSymbolsOutput{}, toolError(err)
		}
		out := searchTradingSymbolsOutput{Supported: result.Supported, Matches: make([]tradingSymbolMatchDTO, 0, len(result.Matches))}
		for _, m := range result.Matches {
			out.Matches = append(out.Matches, tradingSymbolMatchDTO{Symbol: m.Symbol, Name: m.Name, Class: m.Class, Exchange: m.Exchange, BaseAsset: m.BaseAsset, QuoteAsset: m.QuoteAsset, Tradable: m.Tradable})
		}
		return "trading symbols", out, nil
	}
}
func listTradingDestinationsHandler(src frameworkmcp.Source) frameworkmcp.ToolBody[listTradingDestinationsInput, listTradingDestinationsOutput] {
	return func(ctx context.Context, _ *sdkmcp.ServerSession, in listTradingDestinationsInput) (string, listTradingDestinationsOutput, error) {
		// A composition that fixes one account resolves an omitted one in the
		// Source.
		if strings.TrimSpace(in.Account) == "" && src.AccountFeatures().Accounts() {
			return "", listTradingDestinationsOutput{}, fmt.Errorf("account is required")
		}

		if in.Mode != "" && !domain.TradingModeSupported(in.Mode) {
			return "", listTradingDestinationsOutput{}, fmt.Errorf("mode must be paper or live")
		}
		destinations, err := src.ListTradingDestinations(ctx, domain.AccountID(in.Account), in.Mode)
		if err != nil {
			return "", listTradingDestinationsOutput{}, toolError(err)
		}
		out := listTradingDestinationsOutput{Destinations: httpx.ToTradingDestinationDTOs(destinations)}
		return "trading destinations", out, nil
	}
}

// sendVenueOrderInput is the input of both venue sends, paper and live.
type sendVenueOrderInput struct {
	ExternalID  string               `json:"id,omitempty" jsonschema:"Optional unique order id; omitted lets the store assign one"`
	Account     string               `json:"account" jsonschema:"Officer account code"`
	BaseAsset   string               `json:"baseAsset" jsonschema:"Asset being bought or sold"`
	QuoteAsset  string               `json:"quoteAsset" jsonschema:"Asset used for pricing"`
	Side        string               `json:"side" jsonschema:"buy or sell"`
	AmountKind  string               `json:"amountKind" jsonschema:"quantity or volume; Execution accepts volume in the quote asset and fills the quantity it covers at the execution price, rounded down; consult the destination volumeOrders capability; built-in Alpaca, Binance, Bybit, Coinbase, IB, eToro, OKX, Kraken, Bitget and OpenAlgo require quantity; OpenAlgo requires whole numbers in multiples of the lot size"`
	AmountValue string               `json:"amountValue" jsonschema:"Order size as an exact decimal string"`
	Price       string               `json:"price,omitempty" jsonschema:"Limit price as an exact decimal string; omitted for market orders; a market buy given as a quantity is checked and reserved at the mark price plus 15%, or at the ask if the ask is higher; IB crypto buys require a limit price"`
	Destination sendDestinationInput `json:"destination" jsonschema:"Venue destination of the tool's mode (paper or live) with an explicit route"`
}

type sendDestinationInput struct {
	Connection   string         `json:"connection,omitempty" jsonschema:"Connection id; omit only when one enabled destination of the tool's mode exists"`
	VenueAccount string         `json:"venueAccount,omitempty" jsonschema:"Venue account; omitted uses the binding, supplied must match it"`
	Route        map[string]any `json:"route" jsonschema:"Required venue route JSON object; timeInForce is case-sensitive and is the only supported field for built-in Alpaca, Binance, Bybit, Coinbase, IB, eToro, Kraken, Bitget and OKX; Alpaca requires day, gtc, opg, cls, ioc or fok (good till cancelled is gtc); Alpaca crypto allows only gtc or ioc and fractional equity requires day; IB requires day, gtc or ioc; Binance requires GTC, IOC or FOK for a limit order and {} for a market order; Bybit requires GTC, IOC or FOK for a limit order and {} for a market order; Coinbase requires GTC, IOC or FOK for a limit order and {} for a market order; eToro uses {} for market or {\"timeInForce\":\"ioc\"} for an IOC limit buy; Kraken requires GTC or IOC for a limit order and {} for a market order; Bitget requires GTC, IOC or FOK for a limit order and {} for a market sell, buys require a limit price; OKX requires GTC, IOC or FOK for a limit order and {} for a market order; OpenAlgo requires {\"product\":\"CNC\"} or {\"product\":\"MIS\"}, with no default or timeInForce field"`
}

type sendVenueOrderOutput struct {
	AlertFailure    *httpx.AlertFailureDTO `json:"alertFailure,omitempty"`
	SignedApproval  string                 `json:"signedApproval"`
	KeyID           string                 `json:"keyId"`
	OrderExternalID string                 `json:"id"`
	Verdict         string                 `json:"verdict"`
	Reasons         []httpx.OrderRejectDTO `json:"reasons,omitempty"`
	Reviews         []httpx.ReviewMarkDTO  `json:"reviews,omitempty"`
	VenueSend       *venueSendDTO          `json:"venueSend,omitempty"`
}

type venueSendDTO struct {
	Status     string                               `json:"status"`
	Error      string                               `json:"error,omitempty"`
	VenueOrder *httpx.VenueOrderDTO[map[string]any] `json:"venueOrder,omitempty"`
	Refusal    *trading.TestExecutionRefusal        `json:"refusal,omitempty"`
}

// venueSend is the Source method that pre-checks, holds and sends an order
// through a connection of one mode: Source.SendPaperOrder or SendLiveOrder.
type venueSend func(frameworkmcp.Source, context.Context, domain.Order, backend.SendDestination) (backend.VenueSendResult, error)

// sendVenueOrderHandler serves send_paper_order and send_live_order: send
// fixes the mode; the input, output and text are the same.
func sendVenueOrderHandler(send venueSend) func(frameworkmcp.Source) frameworkmcp.ToolBody[sendVenueOrderInput, sendVenueOrderOutput] {
	return func(src frameworkmcp.Source) frameworkmcp.ToolBody[sendVenueOrderInput, sendVenueOrderOutput] {
		return func(ctx context.Context, _ *sdkmcp.ServerSession, in sendVenueOrderInput) (string, sendVenueOrderOutput, error) {
			return sendVenueOrder(ctx, src, send, in)
		}
	}
}

func sendVenueOrder(ctx context.Context, src frameworkmcp.Source, send venueSend, in sendVenueOrderInput) (string, sendVenueOrderOutput, error) {
	if in.Destination.Route == nil {
		return "", sendVenueOrderOutput{}, fmt.Errorf("destination route must be a JSON object")
	}
	route, err := json.Marshal(in.Destination.Route)
	if err != nil {
		return "", sendVenueOrderOutput{}, fmt.Errorf("destination route must be a JSON object")
	}
	o := domain.Order{Account: domain.AccountID(in.Account),
		BaseAsset: in.BaseAsset, QuoteAsset: in.QuoteAsset,
		Side: domain.OrderSide(in.Side), AmountKind: domain.OrderAmountKind(in.AmountKind),
		AmountValue: in.AmountValue, Price: in.Price}
	if in.ExternalID != "" {
		o.ExternalID, err = domain.ParseExternalID(in.ExternalID)
		if err != nil {
			return "", sendVenueOrderOutput{}, err
		}
	}
	dest := backend.SendDestination{VenueAccount: in.Destination.VenueAccount, Route: string(route)}
	if in.Destination.Connection != "" {
		dest.Connection, err = domain.ParseExternalID(in.Destination.Connection)
		if err != nil {
			return "", sendVenueOrderOutput{}, err
		}
	}
	result, err := send(src, ctx, o, dest)
	if err != nil {
		return "", sendVenueOrderOutput{}, toolError(err)
	}
	approval := result.Approval
	out := sendVenueOrderOutput{
		AlertFailure:   httpx.ToAlertFailureDTO(approval.AlertFailure),
		SignedApproval: approval.SignedApproval, KeyID: approval.KeyID, OrderExternalID: approval.OrderExternalID,
		Verdict: string(approval.Verdict), Reasons: httpx.ToOrderRejectDTOs(approval.Reasons),
		Reviews: httpx.ToReviewMarkDTOs(approval.Reviews),
	}
	switch approval.Verdict {
	case domain.VerdictAccept:
		if result.Send == nil {
			return "", sendVenueOrderOutput{}, fmt.Errorf("accepted order has no venue send result")
		}
		out.VenueSend = &venueSendDTO{Status: result.Send.Status, Error: result.Send.Error, Refusal: result.Send.Refusal}
		if result.Send.Order != nil {
			link, err := httpx.ToVenueOrderDTO(*result.Send.Order, storedTradingRouteDTO)
			if err != nil {
				return "", sendVenueOrderOutput{}, toolError(errStoredVenueOrderRoute)
			}
			out.VenueSend.VenueOrder = &link
		}
		outcome := "accept; venue send " + result.Send.Status
		if result.Send.Error != "" {
			outcome += ": " + result.Send.Error
		}
		return fmt.Sprintf("order %s: %s", approval.OrderExternalID, outcome), out, nil
	case domain.VerdictReject:
		return fmt.Sprintf("order %s: reject", approval.OrderExternalID), out, nil
	case domain.VerdictReview:
		return fmt.Sprintf("order %s: awaiting_review - %d reason(s); Officer attempts venue delivery after operator approval",
			approval.OrderExternalID, len(approval.Reviews)), out, nil
	default:
		return "", sendVenueOrderOutput{}, fmt.Errorf("unknown order verdict %q", approval.Verdict)
	}
}
