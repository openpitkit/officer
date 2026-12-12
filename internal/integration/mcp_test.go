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
	"fmt"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

// fakeSource is a controllable fake for the Source interface.
type fakeSource struct {
	testPolicy      domain.TestExecutionPolicyState
	testPolicyErr   error
	status          frameworkmcp.Status
	statusErr       error
	account         domain.Account
	groups          []domain.AccountGroup
	listGroupsErr   error
	limits          node.AccountLimits
	limitModeResult domain.LimitSpotFundsLimitMode
	orderDetail     domain.OrderDetail
	getOrderErr     error
	auditRows       []domain.AuditRow
	auditFilter     domain.AuditFilter
	checkResult     domain.CheckResult
	checkProbes     []domain.OrderProbe
	accStateErr     error
	listLimitsErr   error
	listAuditErr    error
	checkErr        error
	setMDCalls      []setMDCall

	spotFundsLimitMode       domain.SpotFundsLimitModeState
	spotFundsLimitModeErr    error
	putSpotFundsLimitModes   []domain.LimitSpotFundsLimitMode
	putSpotFundsLimitModeErr error

	// accountFeatures is what AccountFeatures reports; the zero value is the
	// default composition's (backend.EveryAccount), where clients see accounts.
	accountFeatures backend.AccountFeatures

	// disabledCommands lists command names the fake reports as disabled; any
	// command not listed is enabled. cmdEnabledErr, when set, is returned from
	// CommandEnabled so the fail-open path can be exercised.
	disabledCommands map[string]bool
	cmdEnabledErr    error
}

func (s *fakeSource) GetTestExecutionPolicy(context.Context, string) (domain.TestExecutionPolicyState, error) {
	return s.testPolicy, s.testPolicyErr
}

func (s *fakeSource) ReplaceTestExecutionPolicy(context.Context, string, domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error) {
	return s.testPolicy, s.testPolicyErr
}

func operatorCaller() domain.Caller {
	return domain.Caller{Principal: domain.PrincipalOperator}
}

type setMDCall struct {
	instanceID     string
	externalSymbol string
	enabled        bool
}

func (f *fakeSource) CommandEnabled(_ context.Context, command string) (bool, error) {
	if f.cmdEnabledErr != nil {
		return false, f.cmdEnabledErr
	}
	if f.disabledCommands[command] {
		return false, nil
	}
	return true, nil
}

func (f *fakeSource) Status(_ context.Context) (frameworkmcp.Status, error) {
	return f.status, f.statusErr
}

func (f *fakeSource) AccountFeatures() backend.AccountFeatures {
	return f.accountFeatures
}

func (f *fakeSource) GetAccountState(
	_ context.Context, id domain.AccountID,
) (domain.Account, node.AccountLimits, error) {
	if f.accStateErr != nil {
		return domain.Account{}, node.AccountLimits{}, f.accStateErr
	}
	// An omitted account is the composition's one account, as the account
	// scope resolves it; the default composition keeps it omitted.
	id = f.accountFeatures.AccountFor(id)
	if f.account.Code != id {
		return domain.Account{}, node.AccountLimits{},
			fmt.Errorf("account %q: %w", id, domain.ErrNotFound)
	}
	return f.account, f.limits, nil
}

func (f *fakeSource) ListGroups(
	_ context.Context,
) ([]domain.AccountGroup, error) {
	return f.groups, f.listGroupsErr
}

func (f *fakeSource) ListAccountRows(
	_ context.Context, _ store.AccountListFilter,
) (store.AccountListPage, error) {
	return store.AccountListPage{}, nil
}

func (f *fakeSource) ListGroupRows(
	_ context.Context, _ store.GroupListFilter,
) (store.GroupListPage, error) {
	return store.GroupListPage{}, nil
}

func (f *fakeSource) ListOrderRows(
	_ context.Context, _ store.OrderListFilter,
) (backend.OrderListPage, error) {
	return backend.OrderListPage{}, nil
}

func (f *fakeSource) ListTradeRows(
	_ context.Context, _ store.TradeListFilter,
) (store.TradeListPage, error) {
	return store.TradeListPage{}, nil
}

func (*fakeSource) ListBalanceRows(context.Context, store.BalanceListFilter) (store.BalanceListPage, error) {
	return store.BalanceListPage{}, nil
}

func (f *fakeSource) ListLimits(
	_ context.Context, _ domain.AccountID,
) (node.AccountLimits, error) {
	return f.limits, f.listLimitsErr
}

func (f *fakeSource) GetOrder(
	_ context.Context, _ string,
) (domain.OrderDetail, error) {
	return f.orderDetail, f.getOrderErr
}

func (f *fakeSource) ListAudit(_ context.Context, _ int) ([]domain.AuditRow, error) {
	return f.auditRows, f.listAuditErr
}

func (f *fakeSource) ListAuditFiltered(
	_ context.Context, filter domain.AuditFilter, _ int,
) ([]domain.AuditRow, error) {
	f.auditFilter = filter
	return f.auditRows, f.listAuditErr
}

func (f *fakeSource) CheckOrder(
	_ context.Context, probe domain.OrderProbe,
) (domain.CheckResult, error) {
	if f.checkErr != nil {
		return domain.CheckResult{}, f.checkErr
	}
	f.checkProbes = append(f.checkProbes, probe)
	return f.checkResult, nil
}

func (f *fakeSource) SetMarketDataInstrumentEnabled(
	_ context.Context, instanceID, externalSymbol string, enabled bool,
) error {
	f.setMDCalls = append(f.setMDCalls, setMDCall{
		instanceID:     instanceID,
		externalSymbol: externalSymbol,
		enabled:        enabled,
	})
	return nil
}

// fakeSource stubs for the order-approval methods. They are never called in
// the existing tests; approval_test.go overrides them via approvalFakeSource.
func (f *fakeSource) SubmitOrder(
	_ context.Context, _ domain.Order, _ string, _ domain.MissingAccountPolicy,
) (frameworkmcp.SubmitOrderResult, error) {
	return frameworkmcp.SubmitOrderResult{Verdict: domain.VerdictAccept}, nil
}

func (f *fakeSource) SubmitDropCopyOrder(
	context.Context, domain.Order, domain.MissingAccountPolicy,
) (frameworkmcp.SubmitDropCopyOrderResult, error) {
	return frameworkmcp.SubmitDropCopyOrderResult{}, nil
}

func (f *fakeSource) ConfirmExecution(
	_ context.Context, _ string,
) (domain.Order, frameworkmcp.Attestation, error) {
	return domain.Order{}, frameworkmcp.Attestation{}, nil
}

func (f *fakeSource) CancelOrder(
	_ context.Context, _, _, _ string,
) (domain.Order, frameworkmcp.Attestation, error) {
	return domain.Order{}, frameworkmcp.Attestation{}, nil
}

// callHealth calls the health tool.
func callHealth(t *testing.T, src frameworkmcp.Source) *toolResult[healthOutput] {
	t.Helper()
	return callTool[healthOutput](t, src, healthToolName, healthInput{})
}

// callGetAccountState calls the get_account_state tool.
func callGetAccountState(
	t *testing.T, src frameworkmcp.Source, account string,
) *toolResult[getAccountStateOutput] {
	t.Helper()
	return callTool[getAccountStateOutput](
		t, src, getAccountStateToolName, getAccountStateInput{Account: account},
	)
}

// callGetLimits calls the get_limits tool.
func callGetLimits(
	t *testing.T, src frameworkmcp.Source, account string,
) *toolResult[getLimitsOutput] {
	t.Helper()
	return callTool[getLimitsOutput](t, src, getLimitsToolName, getLimitsInput{Account: account})
}

// callGetAudit calls the get_audit tool.
func callGetAudit(
	t *testing.T, src frameworkmcp.Source, limit int,
) *toolResult[getAuditOutput] {
	t.Helper()
	return callTool[getAuditOutput](t, src, getAuditToolName, getAuditInput{Limit: limit})
}

// callGetOrder calls the get_order tool.
func callGetOrder(
	t *testing.T, src frameworkmcp.Source, orderExternalID string,
) *toolResult[getOrderOutput] {
	t.Helper()
	return callTool[getOrderOutput](
		t, src, getOrderToolName, getOrderInput{OrderExternalID: orderExternalID},
	)
}

// callCheckOrder calls the check_order tool.
func callCheckOrder(
	t *testing.T, src frameworkmcp.Source, in checkOrderInput,
) *toolResult[checkOrderOutput] {
	t.Helper()
	return callTool[checkOrderOutput](t, src, checkOrderToolName, in)
}

// requireNotToolError fails the test when the result carries IsError.
func requireNotToolError(t *testing.T, isErr bool) {
	t.Helper()
	if isErr {
		t.Fatal("expected success result, got tool error")
	}
}

// requireToolError fails the test when the result does not carry IsError.
func requireToolError(t *testing.T, isErr bool) {
	t.Helper()
	if !isErr {
		t.Fatal("expected tool error result, got success")
	}
}

// requireDisabledNotice fails the test unless the result refuses the call to
// command as a tool error carrying the panel's disabled notice.
func requireDisabledNotice(t *testing.T, isErr bool, content []sdkmcp.Content, command string) {
	t.Helper()
	requireToolError(t, isErr)
	notice := fmt.Sprintf("Command %q is disabled in the Pit Officer panel by the operator.", command)
	if text := textContent(content); text != notice {
		t.Fatalf("disabled %s = %q, want the panel notice", command, text)
	}
}

// textContent returns the first TextContent text of result content, or "".
func textContent(content []sdkmcp.Content) string {
	for _, c := range content {
		if tc, ok := c.(*sdkmcp.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}

// summaryText returns the summary line of a successful call's text: the text
// without the structured content serialized as JSON on its last line, which
// callTool checks on its own.
func summaryText(content []sdkmcp.Content) string {
	text := textContent(content)
	return text[:max(strings.LastIndex(text, "\n"), 0)]
}

// mustExternalID parses a 22-char wire form into an ExternalID, failing the test
// on a malformed handle. It lets the tests build machine-record fixtures keyed by
// their opaque public handle, the only id the MCP surface ever speaks.
func mustExternalID(t *testing.T, s string) domain.ExternalID {
	t.Helper()
	id, err := domain.ParseExternalID(s)
	if err != nil {
		t.Fatalf("parse external id %q: %v", s, err)
	}
	return id
}

// noSurrogateIDFields are JSON keys that would betray a leaked surrogate or
// engine id on the MCP wire. Public `id` fields are opaque caller-visible ids;
// structuredContent is checked here only for explicitly internal identifiers.
var noSurrogateIDFields = []string{
	`"engineId":`, `"engineAccountId":`, `"surrogate":`, `"rowId":`,
}

// assertNoSurrogateID fails if the structured tool payload, as the client
// received it, carries any forbidden id field. It returns true on a clean
// payload so callers can assert inline.
func assertNoSurrogateID(t *testing.T, wire json.RawMessage) bool {
	t.Helper()
	clean := true
	for _, field := range noSurrogateIDFields {
		if strings.Contains(string(wire), field) {
			t.Errorf("forbidden id field %s present in MCP output: %s", field, wire)
			clean = false
		}
	}
	return clean
}

// -- health --

func TestHealthHappyPath(t *testing.T) {
	src := &fakeSource{
		status: frameworkmcp.Status{
			Healthy: true,
			Node: frameworkmcp.NodeHealth{
				Engine: frameworkmcp.EngineHealth{Version: "v1.2.3", Running: true},
				Store:  frameworkmcp.StoreHealth{Path: "/tmp/db", Reachable: true},
			},
		},
	}
	res := callHealth(t, src)
	requireNotToolError(t, res.IsError)
	if !res.StructuredContent.Healthy {
		t.Error("want healthy:true")
	}
	if res.StructuredContent.Node.Engine.Version != "v1.2.3" {
		t.Error("wrong engine version")
	}
	if got := summaryText(res.Content); got != "officer healthy" {
		t.Errorf("unexpected text: %q", got)
	}
}

func TestHealthDegraded(t *testing.T) {
	src := &fakeSource{
		status: frameworkmcp.Status{Healthy: false},
	}
	res := callHealth(t, src)
	requireNotToolError(t, res.IsError)
	if res.StructuredContent.Healthy {
		t.Error("want healthy:false")
	}
	if got := summaryText(res.Content); got != "officer degraded" {
		t.Errorf("unexpected text: %q", got)
	}
}

func TestHealthSourceFailure(t *testing.T) {
	src := &fakeSource{statusErr: fmt.Errorf("db offline")}
	res := callHealth(t, src)
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Errorf("unexpected error text: %q", got)
	}
}

// -- get_account_state --

func TestGetAccountStateHappyPath(t *testing.T) {
	src := &fakeSource{
		account: domain.Account{
			Code:    "acc-1",
			Title:   "Desk One",
			Blocked: false,
		},
		limits: node.AccountLimits{
			RateLimits: []domain.LimitRate{
				{Mode: domain.RuleModeReject,
					Scope:     domain.ScopeAccount,
					Account:   "acc-1",
					MaxOrders: 100,
					Window:    time.Second,
				},
			},
		},
	}
	res := callGetAccountState(t, src, "acc-1")
	requireNotToolError(t, res.IsError)
	if res.StructuredContent.Account.Code != "acc-1" {
		t.Errorf("want code acc-1, got %q", res.StructuredContent.Account.Code)
	}
	if res.StructuredContent.Account.Title != "Desk One" {
		t.Errorf("want title Desk One, got %q", res.StructuredContent.Account.Title)
	}
	if res.StructuredContent.Account.Blocked {
		t.Error("want blocked:false")
	}
	if len(res.StructuredContent.Limits.RateLimits) != 1 {
		t.Fatalf("want 1 rate limit, got %d", len(res.StructuredContent.Limits.RateLimits))
	}
	rate := res.StructuredContent.Limits.RateLimits[0]
	if rate.MaxOrders != 100 {
		t.Errorf("wrong max_orders: %d", rate.MaxOrders)
	}
	if rate.WindowMs != 1000 {
		t.Errorf("wrong windowMs: %d", rate.WindowMs)
	}
	if rate.Account != "acc-1" {
		t.Errorf("wrong account: %q", rate.Account)
	}
	if !assertNoSurrogateID(t, res.Wire) {
		t.Error("account DTO leaked a surrogate/engine id")
	}
}

func TestGetAccountStateNotFound(t *testing.T) {
	src := &fakeSource{account: domain.Account{Code: "other"}}
	res := callGetAccountState(t, src, "acc-1")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != `not_found: account "acc-1": not found` {
		t.Errorf("unexpected error text: %q", got)
	}
}

func TestGetAccountStateSourceFailure(t *testing.T) {
	src := &fakeSource{
		accStateErr: fmt.Errorf("internal error"),
		account:     domain.Account{Code: "acc-1"},
	}
	res := callGetAccountState(t, src, "acc-1")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Errorf("unexpected error text: %q", got)
	}
}

// A rejected account id is the caller's mistake: the domain message must reach
// the agent so it corrects the id instead of retrying a supposed outage.
func TestGetAccountStateInvalidID(t *testing.T) {
	src := &fakeSource{accStateErr: fmt.Errorf(
		"account id %q is a reserved path segment: %w", ".", domain.ErrInvalid,
	)}
	res := callGetAccountState(t, src, ".")
	requireToolError(t, res.IsError)
	got := textContent(res.Content)
	if got != `validation: account id "." is a reserved path segment: invalid` {
		t.Errorf("expected the domain message, got %q", got)
	}
}

func TestGetAccountStateEmptyAccount(t *testing.T) {
	res := callGetAccountState(t, &fakeSource{}, "")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "account is required" {
		t.Errorf("unexpected error text: %q", got)
	}
}

func TestGetAccountStateBlockedAccount(t *testing.T) {
	src := &fakeSource{
		account: domain.Account{
			Code:        "acc-2",
			Blocked:     true,
			BlockReason: "compliance hold",
		},
	}
	res := callGetAccountState(t, src, "acc-2")
	requireNotToolError(t, res.IsError)
	if !res.StructuredContent.Account.Blocked {
		t.Error("want blocked:true")
	}
	if res.StructuredContent.Account.BlockReason != "compliance hold" {
		t.Errorf("wrong block reason: %q", res.StructuredContent.Account.BlockReason)
	}
	if res.StructuredContent.Account.BlockSource != "account" {
		t.Errorf("wrong block source: %q", res.StructuredContent.Account.BlockSource)
	}
}

// An agent that reads only `blocked` must learn that a member of a blocked
// group cannot trade: the engine rejects its every order.
func TestGetAccountStateGroupBlockedAccount(t *testing.T) {
	src := &fakeSource{
		account: domain.Account{Code: "acc-3", GroupCode: "desk"},
		groups: []domain.AccountGroup{
			{Code: "desk", Blocked: true, BlockReason: "desk halt"},
		},
	}
	res := callGetAccountState(t, src, "acc-3")
	requireNotToolError(t, res.IsError)
	account := res.StructuredContent.Account
	if !account.Blocked || account.BlockSource != "group" {
		t.Fatalf("blocked = %v, source = %q", account.Blocked, account.BlockSource)
	}
	if account.BlockReason != "desk halt" ||
		account.GroupBlockReason != "desk halt" {
		t.Errorf(
			"reasons = %q / %q", account.BlockReason, account.GroupBlockReason,
		)
	}
	if account.AccountBlocked || account.AccountBlockReason != "" {
		t.Errorf(
			"account tier = %v / %q",
			account.AccountBlocked, account.AccountBlockReason,
		)
	}
	if !account.GroupBlocked {
		t.Error("want groupBlocked:true")
	}
	const wantSummary = "account acc-3: 0 limit(s) - blocked (group)"
	if got := summaryText(res.Content); got != wantSummary {
		t.Errorf("summary hides the block: %q", got)
	}
}

// The account's own block wins reason attribution, mirroring the engine, so an
// operator is sent to the tier that actually holds the account rather than to
// the group.
func TestGetAccountStateBothTiersBlocked(t *testing.T) {
	src := &fakeSource{
		account: domain.Account{
			Code:        "acc-4",
			GroupCode:   "desk",
			Blocked:     true,
			BlockReason: "compliance hold",
		},
		groups: []domain.AccountGroup{
			{Code: "desk", Blocked: true, BlockReason: "desk halt"},
		},
	}
	res := callGetAccountState(t, src, "acc-4")
	requireNotToolError(t, res.IsError)
	account := res.StructuredContent.Account
	if !account.Blocked || account.BlockSource != "account" {
		t.Fatalf("blocked = %v, source = %q", account.Blocked, account.BlockSource)
	}
	if account.BlockReason != "compliance hold" {
		t.Errorf("effective reason = %q", account.BlockReason)
	}
	if !account.AccountBlocked ||
		account.AccountBlockReason != "compliance hold" {
		t.Errorf(
			"account tier = %v / %q",
			account.AccountBlocked, account.AccountBlockReason,
		)
	}
	if !account.GroupBlocked || account.GroupBlockReason != "desk halt" {
		t.Errorf(
			"group tier = %v / %q",
			account.GroupBlocked, account.GroupBlockReason,
		)
	}
	const wantSummary = "account acc-4: 0 limit(s) - blocked (account)"
	if got := summaryText(res.Content); got != wantSummary {
		t.Errorf("summary names the wrong tier: %q", got)
	}
}

// An account whose group is absent from the group store resolves through its
// own tier alone: no stale or default group block is inherited.
func TestGetAccountStateUnknownGroup(t *testing.T) {
	src := &fakeSource{
		account: domain.Account{Code: "acc-5", GroupCode: "gone"},
		groups: []domain.AccountGroup{
			{Code: "desk", Blocked: true, BlockReason: "desk halt"},
		},
	}
	res := callGetAccountState(t, src, "acc-5")
	requireNotToolError(t, res.IsError)
	account := res.StructuredContent.Account
	if account.Blocked || account.BlockSource != "none" {
		t.Fatalf("blocked = %v, source = %q", account.Blocked, account.BlockSource)
	}
	if account.GroupBlocked || account.GroupBlockReason != "" {
		t.Errorf(
			"group tier = %v / %q",
			account.GroupBlocked, account.GroupBlockReason,
		)
	}
	if got := summaryText(res.Content); strings.Contains(got, "blocked") {
		t.Errorf("summary reports a block: %q", got)
	}
}

// A failed group read must fail the tool closed: answering from the account's
// own flag alone would call a member of a blocked group tradeable.
func TestGetAccountStateGroupReadFailure(t *testing.T) {
	src := &fakeSource{
		account:       domain.Account{Code: "acc-6", GroupCode: "desk"},
		listGroupsErr: fmt.Errorf("store down"),
	}
	res := callGetAccountState(t, src, "acc-6")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Errorf("unexpected error text: %q", got)
	}
	if got := res.StructuredContent.Account; got.Code != "" {
		t.Errorf("partial account body returned: %+v", got)
	}
}

// -- get_limits --

func TestGetLimitsHappyPath(t *testing.T) {
	src := &fakeSource{
		limits: node.AccountLimits{
			OrderSizeLimits: []domain.LimitOrderSize{
				{
					Mode:        domain.RuleModeReject,
					Scope:       domain.ScopeAccountSettlementAsset,
					Account:     "acc-1",
					Asset:       "USD",
					MaxNotional: "500",
				},
			},
			RateLimits: []domain.LimitRate{
				{
					Scope:     domain.ScopeAsset,
					Mode:      domain.RuleModeReject,
					Asset:     "AAPL",
					MaxOrders: 10,
					Window:    time.Minute,
				},
			},
		},
	}
	res := callGetLimits(t, src, "")
	requireNotToolError(t, res.IsError)
	got := res.StructuredContent.Limits
	if len(got.OrderSizeLimits) != 1 {
		t.Fatalf("want 1 order-size limit, got %d", len(got.OrderSizeLimits))
	}
	if len(got.RateLimits) != 1 {
		t.Fatalf("want 1 rate limit, got %d", len(got.RateLimits))
	}
	if rate := got.RateLimits[0]; rate.WindowMs != 60000 || rate.MaxOrders != 10 {
		t.Errorf("wrong rate limit: %+v", rate)
	}
	orderSize := got.OrderSizeLimits[0]
	if orderSize.Scope != "account_settlement_asset" ||
		orderSize.Account != "acc-1" || orderSize.Asset != "USD" ||
		orderSize.MaxQuantity != "" || orderSize.MaxNotional != "500" {
		t.Errorf("wrong order-size limit: %+v", orderSize)
	}
}

func TestGetLimitsWithAccount(t *testing.T) {
	src := &fakeSource{limits: node.AccountLimits{
		RateLimits: []domain.LimitRate{
			{Mode: domain.RuleModeReject,
				Scope:     domain.ScopeAccount,
				Account:   "acc-1",
				MaxOrders: 5,
				Window:    time.Second,
			},
		},
	}}
	res := callGetLimits(t, src, "acc-1")
	requireNotToolError(t, res.IsError)
	if len(res.StructuredContent.Limits.RateLimits) != 1 {
		t.Fatalf("want 1 rate limit, got %d", len(res.StructuredContent.Limits.RateLimits))
	}
	if res.StructuredContent.Limits.RateLimits[0].Account != "acc-1" {
		t.Errorf("wrong account: %q", res.StructuredContent.Limits.RateLimits[0].Account)
	}
}

func TestGetLimitsSpotFundsPnlBoundsOnly(t *testing.T) {
	src := &fakeSource{limits: node.AccountLimits{
		SpotFundsPnlBoundsLimits: []domain.LimitSpotFundsPnlBounds{
			{Mode: domain.RuleModeReject,
				Axis:       domain.SpotFundsPnlAxisRealized,
				Scope:      domain.ScopeAccount,
				Account:    "acc-spot",
				Currency:   "USD",
				LowerBound: "-10.25",
				UpperBound: "99.50",
			},
		},
	}}
	res := callGetLimits(t, src, "acc-spot")
	requireNotToolError(t, res.IsError)
	if got := summaryText(res.Content); got != "1 limit(s)" {
		t.Fatalf("summary = %q, want 1 limit(s)", got)
	}
	limits := res.StructuredContent.Limits
	if len(limits.RateLimits) != 0 ||
		len(limits.OrderSizeLimits) != 0 {
		t.Fatalf("spot-funds-only result included other limits: %+v", limits)
	}
	if len(limits.SpotFundsPnlBoundsLimits) != 1 {
		t.Fatalf(
			"want 1 spot-funds P&L limit, got %d",
			len(limits.SpotFundsPnlBoundsLimits),
		)
	}
	got := limits.SpotFundsPnlBoundsLimits[0]
	if got.Scope != string(domain.ScopeAccount) ||
		got.Account != "acc-spot" ||
		got.Currency != "USD" ||
		got.LowerBound != "-10.25" ||
		got.UpperBound != "99.50" {
		t.Fatalf("spot-funds P&L limit = %+v", got)
	}
}

func TestGetLimitsEmpty(t *testing.T) {
	res := callGetLimits(t, &fakeSource{}, "")
	requireNotToolError(t, res.IsError)
	got := res.StructuredContent.Limits
	if len(got.RateLimits)+len(got.OrderSizeLimits)+len(got.SpotFundsPnlBoundsLimits) != 0 {
		t.Errorf("want 0 limits, got %+v", got)
	}
}

func TestGetLimitsSourceFailure(t *testing.T) {
	src := &fakeSource{listLimitsErr: fmt.Errorf("store down")}
	res := callGetLimits(t, src, "")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Errorf("unexpected error text: %q", got)
	}
}

// -- get_spot_funds_limit_mode / update_limit spot_funds_limit_mode --

func TestGetSpotFundsLimitModeMapsSourceState(t *testing.T) {
	t.Parallel()
	src := &fakeSource{spotFundsLimitMode: domain.SpotFundsLimitModeState{
		Mode:                    domain.SpotFundsLimitModeTrackOnly,
		Stored:                  true,
		AccountsWithoutCurrency: []domain.AccountID{"desk-a", "desk-b"},
	}}
	wire := callToolOK(t, src, "get_spot_funds_limit_mode", map[string]any{})
	assertResultBody(t, wire, map[string]any{
		"mode": "track_only", "stored": true, "accountsWithoutCurrency": []string{"desk-a", "desk-b"},
	})
}

func TestSpotFundsLimitModeSourceFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tool string
		mode string
		err  error
		want string
	}{
		{"read failed", "get_spot_funds_limit_mode", "", fmt.Errorf("read spot funds limit mode: read unavailable"), "internal: internal error"},
		{"write failed", "update_limit", "enforce", fmt.Errorf("set spot funds limit mode: write unavailable"), "internal: internal error"},
		{"read-back missing", "update_limit", "enforce", domain.Internal(fmt.Errorf("limit mode write was stored but its read-back did not find it")), "internal: internal error"},
		{"loosening", "update_limit", "track_only",
			fmt.Errorf("set spot funds limit mode: %w",
				domain.SpotFundsLimitModeTrackOnly.NoLooserThan(domain.SpotFundsLimitModeEnforce)),
			"loosening_refused: set spot funds limit mode: mode track_only is looser than the current enforce: an agent may only tighten, never loosen"},
		{"restarting", "update_limit", "enforce",
			fmt.Errorf("engine restart in progress; mutating requests are rejected until rebuild completes: %w", domain.ErrEngineRestarting),
			"engine_restarting: engine restart in progress; mutating requests are rejected until rebuild completes: engine restarting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &fakeSource{}
			in := map[string]any{}
			if tc.tool == "get_spot_funds_limit_mode" {
				src.spotFundsLimitModeErr = tc.err
			} else {
				src.putSpotFundsLimitModeErr = tc.err
				in = map[string]any{
					"policy": "spot_funds_limit_mode", "scope": "global", "mode": tc.mode,
				}
			}
			res := callTool[map[string]any](t, src, tc.tool, in)
			requireToolError(t, res.IsError)
			if text := textContent(res.Content); text != tc.want {
				t.Errorf("%s source failure = %q, want %q", tc.tool, text, tc.want)
			}
		})
	}
}

// TestUpdateLimitSpotFundsLimitModeForwardsVerbatim proves update_limit hands
// the meta-policy's scope and mode to the source verbatim, leaving validation to
// the core, and answers the stored row the source reads back, not the one
// sent.
func TestUpdateLimitSpotFundsLimitModeForwardsVerbatim(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"enforce", "track_only", " enforce ", "unsupported", ""} {
		src := &fakeSource{limitModeResult: domain.LimitSpotFundsLimitMode{
			Scope: domain.ScopeGlobal, Mode: domain.SpotFundsLimitModeEnforce,
		}}
		wire := callToolOK(t, src, "update_limit", map[string]any{
			"policy": "spot_funds_limit_mode", "scope": "global", "mode": mode,
		})
		assertResultBody(t, wire, map[string]any{
			"spotFundsLimitMode": map[string]any{"scope": "global", "mode": "enforce"},
		})
		want := domain.LimitSpotFundsLimitMode{Scope: domain.ScopeGlobal, Mode: domain.SpotFundsLimitMode(mode)}
		if len(src.putSpotFundsLimitModes) != 1 || src.putSpotFundsLimitModes[0] != want {
			t.Fatalf("mode %q delegated as %+v, want one verbatim call", mode, src.putSpotFundsLimitModes)
		}
	}
}

// -- get_audit --

func TestGetAuditHappyPath(t *testing.T) {
	ts := time.Date(2026, 6, 11, 10, 0, 0, 1, time.UTC)
	auditEID := mustExternalID(t, "AAAAAAAAAAAAAAAAAAAAAQ")
	src := &fakeSource{
		auditRows: []domain.AuditRow{
			{
				ExternalID: auditEID,
				At:         ts,
				Actor:      "operator",
				Action:     domain.AuditActionSetLimit,
				Account:    "acc-1",
				Detail: domain.NewAuditDetail(domain.AuditDetailSetLimit, domain.AuditDetailParams{
					"policy": domain.PolicyRateLimit,
					"scope":  string(domain.ScopeAccount),
				},
					domain.AuditDetailField{Name: "account", Value: "acc-1"},
					domain.AuditDetailField{Name: "max_orders", Value: "100"},
					domain.AuditDetailField{Name: "window", Value: "1s"},
				),
			},
		},
	}
	res := callGetAudit(t, src, 0)
	requireNotToolError(t, res.IsError)
	if len(res.StructuredContent.Entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(res.StructuredContent.Entries))
	}
	e := res.StructuredContent.Entries[0]
	if e.ExternalID != auditEID.String() {
		t.Errorf("wrong external id: %q", e.ExternalID)
	}
	if e.Actor != "operator" {
		t.Errorf("wrong actor: %q", e.Actor)
	}
	if e.Action != string(domain.AuditActionSetLimit) {
		t.Errorf("wrong action: %q", e.Action)
	}
	if e.Account != "acc-1" {
		t.Errorf("wrong account: %q", e.Account)
	}
	if !e.At.Equal(ts) {
		t.Errorf("wrong at: %v", e.At)
	}
}

// A group action carries its structured group handle onto the MCP wire, so an
// agent selects a group's rows by identity instead of matching the free-form
// detail text, where one group's code can appear inside another's.
func TestGetAuditGroupHandle(t *testing.T) {
	src := &fakeSource{
		auditRows: []domain.AuditRow{
			{
				ExternalID: mustExternalID(t, "AAAAAAAAAAAAAAAAAAAAAg"),
				At:         time.Date(2026, 6, 11, 10, 0, 0, 0, time.UTC),
				Actor:      "operator",
				Action:     domain.AuditActionBlockGroup,
				Group:      "desk",
				Detail: domain.NewAuditDetail(
					domain.AuditDetailBlockGroup, domain.AuditDetailParams{"group": "desk"},
				),
			},
		},
	}
	res := callGetAudit(t, src, 0)
	requireNotToolError(t, res.IsError)
	if len(res.StructuredContent.Entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(res.StructuredContent.Entries))
	}
	e := res.StructuredContent.Entries[0]
	if e.Group != "desk" {
		t.Errorf("group handle = %q, want desk", e.Group)
	}
	if e.Account != "" {
		t.Errorf("group row carries an account: %q", e.Account)
	}
}

func TestGetAuditDefaultLimit(t *testing.T) {
	// Source receives the default 50 when caller passes 0.
	src := &captureNSource{}
	callGetAudit(t, src, 0)
	if src.lastN != auditDefaultLimit {
		t.Errorf("want default %d, got %d", auditDefaultLimit, src.lastN)
	}
}

func TestGetAuditCapAt500(t *testing.T) {
	src := &captureNSource{}
	callGetAudit(t, src, 99999)
	if src.lastN != auditMaxLimit {
		t.Errorf("want cap %d, got %d", auditMaxLimit, src.lastN)
	}
}

func TestGetAuditSourceFailure(t *testing.T) {
	src := &fakeSource{listAuditErr: fmt.Errorf("db down")}
	res := callGetAudit(t, src, 10)
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Errorf("unexpected error text: %q", got)
	}
}

func TestGetAuditEmpty(t *testing.T) {
	res := callGetAudit(t, &fakeSource{}, 0)
	requireNotToolError(t, res.IsError)
	if len(res.StructuredContent.Entries) != 0 {
		t.Errorf("want 0 entries, got %d", len(res.StructuredContent.Entries))
	}
}

// captureNSource records the n passed to ListAudit for assertion in limit
// tests.
type captureNSource struct {
	lastN int
}

func (s *captureNSource) GetTestExecutionPolicy(context.Context, string) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (s *captureNSource) ReplaceTestExecutionPolicy(context.Context, string, domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (c *captureNSource) Status(_ context.Context) (frameworkmcp.Status, error) {
	return frameworkmcp.Status{}, nil
}
func (c *captureNSource) AccountFeatures() backend.AccountFeatures {
	return backend.EveryAccount{}.Features()
}
func (c *captureNSource) GetAccountState(_ context.Context, _ domain.AccountID) (
	domain.Account, node.AccountLimits, error) {
	return domain.Account{}, node.AccountLimits{}, nil
}
func (c *captureNSource) ListGroups(_ context.Context) (
	[]domain.AccountGroup, error) {
	return nil, nil
}
func (c *captureNSource) ListAccountRows(
	_ context.Context, _ store.AccountListFilter,
) (store.AccountListPage, error) {
	return store.AccountListPage{}, nil
}
func (c *captureNSource) ListGroupRows(
	_ context.Context, _ store.GroupListFilter,
) (store.GroupListPage, error) {
	return store.GroupListPage{}, nil
}
func (c *captureNSource) ListOrderRows(
	_ context.Context, _ store.OrderListFilter,
) (backend.OrderListPage, error) {
	return backend.OrderListPage{}, nil
}
func (c *captureNSource) ListTradeRows(
	_ context.Context, _ store.TradeListFilter,
) (store.TradeListPage, error) {
	return store.TradeListPage{}, nil
}

func (*captureNSource) ListBalanceRows(context.Context, store.BalanceListFilter) (store.BalanceListPage, error) {
	return store.BalanceListPage{}, nil
}
func (c *captureNSource) ListLimits(_ context.Context, _ domain.AccountID) (
	node.AccountLimits, error) {
	return node.AccountLimits{}, nil
}
func (c *captureNSource) GetOrder(_ context.Context, _ string) (
	domain.OrderDetail, error) {
	return domain.OrderDetail{}, nil
}
func (c *captureNSource) ListAudit(_ context.Context, n int) ([]domain.AuditRow, error) {
	c.lastN = n
	return nil, nil
}
func (c *captureNSource) ListAuditFiltered(
	_ context.Context, _ domain.AuditFilter, n int,
) ([]domain.AuditRow, error) {
	c.lastN = n
	return nil, nil
}
func (c *captureNSource) CheckOrder(_ context.Context, _ domain.OrderProbe) (
	domain.CheckResult, error) {
	return domain.CheckResult{Verdict: domain.VerdictAccept, Passed: true}, nil
}
func (c *captureNSource) SetMarketDataInstrumentEnabled(
	context.Context, string, string, bool,
) error {
	return nil
}
func (c *captureNSource) CommandEnabled(context.Context, string) (bool, error) {
	return true, nil
}
func (c *captureNSource) SubmitOrder(
	context.Context, domain.Order, string, domain.MissingAccountPolicy,
) (frameworkmcp.SubmitOrderResult, error) {
	return frameworkmcp.SubmitOrderResult{}, nil
}

func (c *captureNSource) SubmitDropCopyOrder(
	context.Context, domain.Order, domain.MissingAccountPolicy,
) (frameworkmcp.SubmitDropCopyOrderResult, error) {
	return frameworkmcp.SubmitDropCopyOrderResult{}, nil
}
func (c *captureNSource) ConfirmExecution(
	context.Context, string,
) (domain.Order, frameworkmcp.Attestation, error) {
	return domain.Order{}, frameworkmcp.Attestation{}, nil
}
func (c *captureNSource) CancelOrder(
	context.Context, string, string, string,
) (domain.Order, frameworkmcp.Attestation, error) {
	return domain.Order{}, frameworkmcp.Attestation{}, nil
}

// -- get_order --

// TestGetOrderHappyPath: get_order returns the order keyed by its external id,
// its submit-verdict attestation read back from the verdict event, and its fills
// with their display prices. It asserts the opaque lock is never serialized and
// no surrogate or engine id appears anywhere in the structured output.
func TestGetOrderHappyPath(t *testing.T) {
	orderEID := mustExternalID(t, "b3JkZXItZXh0ZXJuYWwtMQ")
	tradeEID := mustExternalID(t, "dHJhZGUtZXh0ZXJuYWwtMQ")
	eventEID := mustExternalID(t, "ZXZlbnQtZXh0ZXJuYWwtMQ")
	src := &fakeSource{
		orderDetail: domain.OrderDetail{
			DisplayPrice: "50000",
			Order: domain.Order{
				ExternalID:  orderEID,
				Account:     "acc-1",
				BaseAsset:   "BTC",
				QuoteAsset:  "USD",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindQuantity,
				AmountValue: "0.5",
				Leaves:      "0",
				Price:       "50000",
				Status:      domain.OrderStatusFilled,
				// Lock is the opaque pre-trade blob; it must never reach the wire.
				Lock: []byte{0x01, 0x02, 0x03, 0x04},
			},
			Events: []domain.OrderEvent{
				{
					ExternalID: eventEID,
					Order:      orderEID,
					Type:       domain.OrderEventPreTradeAccepted,
					Attestation: &domain.EventAttestation{
						SignedEnvelope: "eyAPPROVAL",
						KeyID:          "key-1",
						Alg:            "ed25519",
						RequestType:    domain.AttestationRequestSubmit,
						Mode:           "hold",
						IssuedAt:       "2026-06-11T10:00:00Z",
					},
				},
			},
			Trades: []domain.Trade{
				{
					ExternalID: tradeEID,
					Order:      orderEID,
					Side:       domain.OrderSideBuy,
					Quantity:   "0.5",
					Price:      "49995",
					LockPrice:  "50000",
				},
			},
		},
	}

	res := callGetOrder(t, src, orderEID.String())
	requireNotToolError(t, res.IsError)
	out := res.StructuredContent
	if out.Order.ExternalID != orderEID.String() {
		t.Errorf("order external id: want %q got %q", orderEID.String(), out.Order.ExternalID)
	}
	if out.Order.Status != string(domain.OrderStatusFilled) {
		t.Errorf("status: want filled got %q", out.Order.Status)
	}
	if out.Order.LeavesQuantity != "0" || out.Order.DisplayPrice != "50000" {
		t.Errorf("cancel inputs not surfaced: %+v", out.Order)
	}
	if out.Approval == nil {
		t.Fatal("approval read-back: want non-nil approval")
	}
	if out.Approval.SignedEnvelope != "eyAPPROVAL" {
		t.Errorf("approval signed envelope: want eyAPPROVAL got %q", out.Approval.SignedEnvelope)
	}
	if !out.Approval.Signed {
		t.Error("approval signed: want true for alg ed25519")
	}
	if len(out.Trades) != 1 {
		t.Fatalf("want 1 trade, got %d", len(out.Trades))
	}
	if out.Trades[0].Price != "49995" || out.Trades[0].LockPrice != "50000" {
		t.Errorf("display prices not surfaced: %+v", out.Trades[0])
	}

	// The opaque lock blob must never be serialized.
	raw := res.Wire
	for _, banned := range []string{
		`"lock"`, `"Lock"`, "AQIDBA", `"externalId"`, `"orderExternalId"`,
	} {
		if strings.Contains(string(raw), banned) {
			t.Errorf("opaque lock leaked into MCP output (%q): %s", banned, raw)
		}
	}
	assertNoSurrogateID(t, res.Wire)
}

// TestGetOrderCommission: get_order surfaces the same commission data the HTTP
// DTOs expose - per-order commission subtotals on the order and the per-fill
// commission on each trade - so an MCP client is not blind to it.
func TestGetOrderCommission(t *testing.T) {
	orderEID := mustExternalID(t, "b3JkZXItY29tbWlzc2lvbg")
	tradeEID := mustExternalID(t, "dHJhZGUtY29tbWlzc2lvbg")
	src := &fakeSource{
		orderDetail: domain.OrderDetail{
			Order: domain.Order{
				ExternalID:  orderEID,
				Account:     "acc-1",
				BaseAsset:   "BTC",
				QuoteAsset:  "USD",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindQuantity,
				AmountValue: "0.5",
				Status:      domain.OrderStatusFilled,
				CommissionSubtotals: []domain.Commission{
					{Amount: "-0.12", Currency: "USD"},
				},
			},
			Trades: []domain.Trade{
				{
					ExternalID: tradeEID,
					Order:      orderEID,
					Side:       domain.OrderSideBuy,
					Quantity:   "0.5",
					Price:      "49995",
					Commission: &domain.Commission{Amount: "-0.12", Currency: "USD"},
				},
			},
		},
	}

	res := callGetOrder(t, src, orderEID.String())
	requireNotToolError(t, res.IsError)
	out := res.StructuredContent
	if len(out.Order.CommissionSubtotals) != 1 {
		t.Fatalf("want 1 order commission subtotal, got %+v", out.Order.CommissionSubtotals)
	}
	if sub := out.Order.CommissionSubtotals[0]; sub.Amount != "-0.12" || sub.Currency != "USD" {
		t.Fatalf("order commission subtotal = %+v, want -0.12/USD", sub)
	}
	if len(out.Trades) != 1 {
		t.Fatalf("want 1 trade, got %d", len(out.Trades))
	}
	if c := out.Trades[0].Commission; c == nil || c.Amount != "-0.12" || c.Currency != "USD" {
		t.Fatalf("trade commission = %+v, want -0.12/USD", out.Trades[0].Commission)
	}
}

// TestGetOrderUnsigned: an order with no approval read-back yields a nil approval
// (the order is unsigned), not a zero-value envelope.
func TestGetOrderUnsigned(t *testing.T) {
	orderEID := mustExternalID(t, "b3JkZXItZXh0ZXJuYWwtMg")
	src := &fakeSource{
		orderDetail: domain.OrderDetail{
			Order: domain.Order{
				ExternalID: orderEID,
				Account:    "acc-1",
				Status:     domain.OrderStatusSubmitted,
			},
		},
	}
	res := callGetOrder(t, src, orderEID.String())
	requireNotToolError(t, res.IsError)
	if res.StructuredContent.Approval != nil {
		t.Errorf("want nil approval for unsigned order, got %+v", res.StructuredContent.Approval)
	}
}

// TestGetOrderMissingID: get_order rejects an empty external id before reaching
// the source.
func TestGetOrderMissingID(t *testing.T) {
	res := callGetOrder(t, &fakeSource{}, "   ")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "id is required" {
		t.Errorf("unexpected error text: %q", got)
	}
}

// TestGetOrderNotFound: an unknown external id maps onto the not_found code
// with the source's message, as over REST.
func TestGetOrderNotFound(t *testing.T) {
	src := &fakeSource{getOrderErr: fmt.Errorf("order: %w", domain.ErrNotFound)}
	res := callGetOrder(t, src, "b3JkZXItZXh0ZXJuYWwteA")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "not_found: order: not found" {
		t.Errorf("unexpected error text: %q", got)
	}
}

// TestGetOrderSourceFailure: a source error that is not a domain error surfaces
// as an internal error, as over REST.
func TestGetOrderSourceFailure(t *testing.T) {
	src := &fakeSource{getOrderErr: fmt.Errorf("store down")}
	res := callGetOrder(t, src, "b3JkZXItZXh0ZXJuYWwteQ")
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Errorf("unexpected error text: %q", got)
	}
}

// -- check_order --

func TestCheckOrderPass(t *testing.T) {
	t.Parallel()
	src := &fakeSource{checkResult: domain.CheckResult{
		Verdict: domain.VerdictAccept, Passed: true, WouldLockPrice: "100",
	}}
	res := callCheckOrder(t, src, checkOrderInput{
		Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
		Side: "buy", AmountKind: "quantity", AmountValue: "1", Price: "100",
	})
	requireNotToolError(t, res.IsError)
	if !res.StructuredContent.Passed {
		t.Fatalf("want passed:true")
	}
	if res.StructuredContent.WouldDisplayPrice != "100" {
		t.Fatalf("want display price 100, got %q", res.StructuredContent.WouldDisplayPrice)
	}
	if len(src.checkProbes) != 1 || src.checkProbes[0].Side != domain.OrderSideBuy {
		t.Fatalf("probe not forwarded with mapped fields: %+v", src.checkProbes)
	}
	if got := summaryText(res.Content); got != "check acc-1: accept" {
		t.Fatalf("unexpected text: %q", got)
	}
}

func TestCheckOrderReject(t *testing.T) {
	t.Parallel()
	src := &fakeSource{checkResult: domain.CheckResult{
		Verdict: domain.VerdictReject, Passed: false,
		Rejects: []domain.OrderReject{
			{Code: "insufficient_funds", Scope: "account", Policy: "spot_funds"},
		},
		WouldBlock: &domain.AccountBlock{Account: "acc-1", Code: "account_blocked"},
	}}
	res := callCheckOrder(t, src, checkOrderInput{
		Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
		Side: "buy", AmountKind: "quantity", AmountValue: "1", Price: "100",
	})
	requireNotToolError(t, res.IsError)
	if res.StructuredContent.Passed {
		t.Fatalf("want passed:false")
	}
	if len(res.StructuredContent.Rejects) != 1 ||
		res.StructuredContent.Rejects[0].Code != "insufficient_funds" {
		t.Fatalf("reject not mapped: %+v", res.StructuredContent.Rejects)
	}
	if res.StructuredContent.WouldBlock == nil ||
		res.StructuredContent.WouldBlock.Account != "acc-1" {
		t.Fatalf("would-block not mapped: %+v", res.StructuredContent.WouldBlock)
	}
	if got := summaryText(res.Content); got != "check acc-1: reject - 1 reason(s)" {
		t.Fatalf("unexpected text: %q", got)
	}
}

func TestCheckOrderMissingAccount(t *testing.T) {
	t.Parallel()
	src := &fakeSource{}
	res := callCheckOrder(t, src, checkOrderInput{Account: "  "})
	requireToolError(t, res.IsError)
	if len(src.checkProbes) != 0 {
		t.Fatalf("missing account must not reach the source")
	}
}

// TestCheckOrderSourceFailure: a Source failure that is not a refusal reaches
// the agent as the internal code REST answers, never with its cause.
func TestCheckOrderSourceFailure(t *testing.T) {
	t.Parallel()
	src := &fakeSource{checkErr: fmt.Errorf("boom")}
	res := callCheckOrder(t, src, checkOrderInput{
		Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
		Side: "buy", AmountKind: "quantity", AmountValue: "1",
	})
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Fatalf("error text = %q, want %q", got, "internal: internal error")
	}
}

// -- set_market_data_instrument --

func TestSetMarketDataInstrumentGatedAndDelegates(t *testing.T) {
	t.Parallel()
	disabled := &fakeSource{
		disabledCommands: map[string]bool{setMarketDataInstrumentToolName: true},
	}
	res := callSetMarketDataInstrument(t, disabled, setMarketDataInstrumentInput{
		InstanceExternalID: "mock-1", ExternalSymbol: "AAPL", Enabled: true,
	})
	requireDisabledNotice(t, res.IsError, res.Content, setMarketDataInstrumentToolName)
	if len(disabled.setMDCalls) != 0 {
		t.Fatalf("disabled command must not mutate: %+v", disabled.setMDCalls)
	}

	enabled := &fakeSource{}
	res = callSetMarketDataInstrument(t, enabled, setMarketDataInstrumentInput{
		InstanceExternalID: "mock-1", ExternalSymbol: "AAPL", Enabled: true,
	})
	requireNotToolError(t, res.IsError)
	if len(enabled.setMDCalls) != 1 || enabled.setMDCalls[0].instanceID != "mock-1" ||
		enabled.setMDCalls[0].externalSymbol != "AAPL" || !enabled.setMDCalls[0].enabled {
		t.Fatalf("toggle not delegated: %+v", enabled.setMDCalls)
	}
}

// -- NewServer construction --

// TestNewServerSucceeds guards against panics from bad struct tags or other
// registration errors that only surface when AddTool infers the input schema.
func TestNewServerSucceeds(t *testing.T) {
	srv, err := frameworkmcp.Build(
		officerToolRegistry(), &fakeSource{}, nil, httpx.AllowAll{}, operatorCaller(),
	)
	if err != nil {
		t.Fatalf("NewServer returned error: %v", err)
	}
	if srv == nil {
		t.Fatal("NewServer returned nil server")
	}
}

func (s *fakeSource) GetTrading(ctx context.Context) (backend.TradingStatus, error) {
	return backend.TradingStatus{}, domain.ErrNotImplemented
}

func (s *fakeSource) CredentialStorage(ctx context.Context) (backend.CredentialStorage, error) {
	return backend.CredentialStorage{}, domain.ErrNotImplemented
}

func (s *fakeSource) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	return domain.TradingConnection{}, domain.ErrNotImplemented
}

func (s *fakeSource) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	return trading.AccountInfo{}, domain.ErrNotImplemented
}

func (s *fakeSource) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, _ domain.MissingAssetPolicy) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error) {
	return backend.TradingSymbolVerification{}, domain.ErrNotImplemented
}

func (s *fakeSource) SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error) {
	return backend.TradingSymbolSearch{}, domain.ErrNotImplemented
}

func (s *fakeSource) PutTradingAccess(ctx context.Context, access domain.TradingAccess) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error) {
	return nil, domain.ErrNotImplemented
}

func (s *captureNSource) GetTrading(ctx context.Context) (backend.TradingStatus, error) {
	return backend.TradingStatus{}, domain.ErrNotImplemented
}

func (s *captureNSource) CredentialStorage(ctx context.Context) (backend.CredentialStorage, error) {
	return backend.CredentialStorage{}, domain.ErrNotImplemented
}

func (s *captureNSource) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	return domain.TradingConnection{}, domain.ErrNotImplemented
}

func (s *captureNSource) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	return trading.AccountInfo{}, domain.ErrNotImplemented
}

func (s *captureNSource) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, _ domain.MissingAssetPolicy) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error) {
	return backend.TradingSymbolVerification{}, domain.ErrNotImplemented
}

func (s *captureNSource) SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error) {
	return backend.TradingSymbolSearch{}, domain.ErrNotImplemented
}

func (s *captureNSource) PutTradingAccess(ctx context.Context, access domain.TradingAccess) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error) {
	return nil, domain.ErrNotImplemented
}

func (s *fakeSource) SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *fakeSource) SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *captureNSource) SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *captureNSource) SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *fakeSource) CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *captureNSource) CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *fakeSource) UpdateAccount(ctx context.Context, oldID domain.AccountID, account domain.Account) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *captureNSource) UpdateAccount(ctx context.Context, oldID domain.AccountID, account domain.Account) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *fakeSource) SetAccountStatus(context.Context, domain.AccountID, domain.AccountStatus) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *fakeSource) DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) SetAccountStatus(context.Context, domain.AccountID, domain.AccountStatus) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *captureNSource) DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *captureNSource) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *fakeSource) UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *captureNSource) UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *fakeSource) DeleteAsset(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) DeleteAsset(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) CreateGroup(ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *captureNSource) CreateGroup(ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *fakeSource) UpdateGroup(ctx context.Context, oldCode string, group domain.AccountGroup) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *captureNSource) UpdateGroup(ctx context.Context, oldCode string, group domain.AccountGroup) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *fakeSource) DeleteGroup(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *captureNSource) DeleteGroup(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *fakeSource) BlockAccount(_ context.Context, id domain.AccountID, reason string) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *fakeSource) SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *captureNSource) BlockAccount(_ context.Context, id domain.AccountID, reason string) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *captureNSource) SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *fakeSource) ApplyExecutionReport(ctx context.Context, in domain.ExecutionReportInput) (engine.ExecutionReportResult, frameworkmcp.Attestation, error) {
	return engine.ExecutionReportResult{}, frameworkmcp.Attestation{}, domain.ErrNotImplemented
}

func (s *captureNSource) ApplyExecutionReport(ctx context.Context, in domain.ExecutionReportInput) (engine.ExecutionReportResult, frameworkmcp.Attestation, error) {
	return engine.ExecutionReportResult{}, frameworkmcp.Attestation{}, domain.ErrNotImplemented
}

func (s *fakeSource) ApplyAdjustment(ctx context.Context, account domain.AccountID, externalID domain.ExternalID, req domain.AdjustmentRequest, missing domain.MissingAccountPolicy, _ domain.MissingAssetPolicy) (domain.AccountAdjustmentRecord, error) {
	return domain.AccountAdjustmentRecord{}, domain.ErrNotImplemented
}

func (s *captureNSource) ApplyAdjustment(ctx context.Context, account domain.AccountID, externalID domain.ExternalID, req domain.AdjustmentRequest, missing domain.MissingAccountPolicy, _ domain.MissingAssetPolicy) (domain.AccountAdjustmentRecord, error) {
	return domain.AccountAdjustmentRecord{}, domain.ErrNotImplemented
}

func (s *fakeSource) PutRateLimit(ctx context.Context, limit domain.LimitRate, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitRate, error) {
	return domain.LimitRate{}, domain.ErrNotImplemented
}

func (s *captureNSource) PutRateLimit(ctx context.Context, limit domain.LimitRate, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitRate, error) {
	return domain.LimitRate{}, domain.ErrNotImplemented
}

func (s *fakeSource) PutOrderSizeLimit(ctx context.Context, limit domain.LimitOrderSize, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitOrderSize, error) {
	return domain.LimitOrderSize{}, domain.ErrNotImplemented
}

func (s *fakeSource) PutPositionLimit(ctx context.Context, limit domain.LimitPosition, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitPosition, error) {
	return domain.LimitPosition{}, domain.ErrNotImplemented
}

func (s *captureNSource) PutOrderSizeLimit(ctx context.Context, limit domain.LimitOrderSize, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitOrderSize, error) {
	return domain.LimitOrderSize{}, domain.ErrNotImplemented
}

func (s *captureNSource) PutPositionLimit(ctx context.Context, limit domain.LimitPosition, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitPosition, error) {
	return domain.LimitPosition{}, domain.ErrNotImplemented
}

func (s *fakeSource) PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite, missing domain.MissingAccountPolicy) (domain.LimitSpotFundsPnlBounds, error) {
	return domain.LimitSpotFundsPnlBounds{}, domain.ErrNotImplemented
}

func (s *captureNSource) PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite, missing domain.MissingAccountPolicy) (domain.LimitSpotFundsPnlBounds, error) {
	return domain.LimitSpotFundsPnlBounds{}, domain.ErrNotImplemented
}

func (s *fakeSource) SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error) {
	return s.spotFundsLimitMode, s.spotFundsLimitModeErr
}

func (s *fakeSource) PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error) {
	s.putSpotFundsLimitModes = append(s.putSpotFundsLimitModes, limit)
	if s.putSpotFundsLimitModeErr != nil {
		return domain.LimitSpotFundsLimitMode{}, s.putSpotFundsLimitModeErr
	}
	return s.limitModeResult, nil
}

func (s *captureNSource) SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error) {
	return domain.SpotFundsLimitModeState{}, domain.ErrNotImplemented
}

func (s *captureNSource) PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error) {
	return domain.LimitSpotFundsLimitMode{}, domain.ErrNotImplemented
}
