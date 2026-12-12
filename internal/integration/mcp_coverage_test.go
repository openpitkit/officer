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
	"errors"
	"net/http"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

// callSetMarketDataInstrument calls the set_market_data_instrument tool with the
// given input and fails on a protocol-level error.
func callSetMarketDataInstrument(
	t *testing.T, src frameworkmcp.Source, in setMarketDataInstrumentInput,
) *toolResult[setMarketDataInstrumentOutput] {
	t.Helper()
	return callTool[setMarketDataInstrumentOutput](
		t, src, setMarketDataInstrumentToolName, in,
	)
}

// -- set_market_data_instrument: required-field validation --

// TestSetMarketDataInstrumentRequiredFields covers the two required-field
// validation branches: a missing id and a missing externalSymbol each
// yield the matching tool error, and neither reaches the source mutation. The
// command is enabled (default fakeSource) so the gate passes and validation
// runs.
func TestSetMarketDataInstrumentRequiredFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		in      setMarketDataInstrumentInput
		wantMsg string
	}{
		{
			name: "missing id",
			in: setMarketDataInstrumentInput{
				InstanceExternalID: "  ", ExternalSymbol: "AAPL", Enabled: true,
			},
			wantMsg: "id is required",
		},
		{
			name: "missing externalSymbol",
			in: setMarketDataInstrumentInput{
				InstanceExternalID: "mock-1", ExternalSymbol: "  ", Enabled: true,
			},
			wantMsg: "externalSymbol is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := &fakeSource{}
			res := callSetMarketDataInstrument(t, src, tc.in)
			requireToolError(t, res.IsError)
			if got := textContent(res.Content); got != tc.wantMsg {
				t.Fatalf("unexpected error text: got %q want %q", got, tc.wantMsg)
			}
			if len(src.setMDCalls) != 0 {
				t.Fatalf("invalid input must not mutate: %+v", src.setMDCalls)
			}
		})
	}
}

// -- set_market_data_instrument: source-error path --

// setMDErrSource is a Source whose SetMarketDataInstrumentEnabled fails. It is
// distinct from the fail-closed gate path (a CommandEnabled error): here the
// gate passes and the mutation itself returns an error, exercising the
// handler's source-error branch.
type setMDErrSource struct {
	setMDErr error
}

func (s *setMDErrSource) GetTestExecutionPolicy(context.Context, string) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) ReplaceTestExecutionPolicy(context.Context, string, domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) Status(context.Context) (frameworkmcp.Status, error) {
	return frameworkmcp.Status{}, nil
}

func (s *setMDErrSource) AccountFeatures() backend.AccountFeatures {
	return backend.EveryAccount{}.Features()
}

func (s *setMDErrSource) GetAccountState(
	context.Context, domain.AccountID,
) (domain.Account, node.AccountLimits, error) {
	return domain.Account{}, node.AccountLimits{}, nil
}

func (s *setMDErrSource) ListGroups(
	context.Context,
) ([]domain.AccountGroup, error) {
	return nil, nil
}

func (s *setMDErrSource) ListAccountRows(
	context.Context, store.AccountListFilter,
) (store.AccountListPage, error) {
	return store.AccountListPage{}, nil
}

func (s *setMDErrSource) ListGroupRows(
	context.Context, store.GroupListFilter,
) (store.GroupListPage, error) {
	return store.GroupListPage{}, nil
}

func (s *setMDErrSource) ListOrderRows(
	context.Context, store.OrderListFilter,
) (backend.OrderListPage, error) {
	return backend.OrderListPage{}, nil
}

func (s *setMDErrSource) ListTradeRows(
	context.Context, store.TradeListFilter,
) (store.TradeListPage, error) {
	return store.TradeListPage{}, nil
}

func (*setMDErrSource) ListBalanceRows(context.Context, store.BalanceListFilter) (store.BalanceListPage, error) {
	return store.BalanceListPage{}, nil
}

func (s *setMDErrSource) ListLimits(
	context.Context, domain.AccountID,
) (node.AccountLimits, error) {
	return node.AccountLimits{}, nil
}

func (s *setMDErrSource) GetOrder(
	context.Context, string,
) (domain.OrderDetail, error) {
	return domain.OrderDetail{}, nil
}

func (s *setMDErrSource) ListAudit(
	context.Context, int,
) ([]domain.AuditRow, error) {
	return nil, nil
}

func (s *setMDErrSource) ListAuditFiltered(
	context.Context, domain.AuditFilter, int,
) ([]domain.AuditRow, error) {
	return nil, nil
}

func (s *setMDErrSource) CheckOrder(
	context.Context, domain.OrderProbe,
) (domain.CheckResult, error) {
	return domain.CheckResult{Verdict: domain.VerdictAccept, Passed: true}, nil
}

func (s *setMDErrSource) SetMarketDataInstrumentEnabled(
	context.Context, string, string, bool,
) error {
	return s.setMDErr
}

func (s *setMDErrSource) CommandEnabled(context.Context, string) (bool, error) {
	return true, nil
}

func (s *setMDErrSource) SubmitOrder(
	context.Context, domain.Order, string, domain.MissingAccountPolicy,
) (frameworkmcp.SubmitOrderResult, error) {
	return frameworkmcp.SubmitOrderResult{}, nil
}

func (s *setMDErrSource) SubmitDropCopyOrder(
	context.Context, domain.Order, domain.MissingAccountPolicy,
) (frameworkmcp.SubmitDropCopyOrderResult, error) {
	return frameworkmcp.SubmitDropCopyOrderResult{}, nil
}

func (s *setMDErrSource) ConfirmExecution(
	context.Context, string,
) (domain.Order, frameworkmcp.Attestation, error) {
	return domain.Order{}, frameworkmcp.Attestation{}, nil
}

func (s *setMDErrSource) CancelOrder(
	context.Context, string, string, string,
) (domain.Order, frameworkmcp.Attestation, error) {
	return domain.Order{}, frameworkmcp.Attestation{}, nil
}

// TestSetMarketDataInstrumentSourceFailure covers the path where the gate
// passes, both required fields are present, but the source mutation returns an
// error that is not a domain error: the handler must surface it as an internal
// error, as REST does.
func TestSetMarketDataInstrumentSourceFailure(t *testing.T) {
	t.Parallel()
	src := &setMDErrSource{setMDErr: errors.New("store write rejected")}
	res := callSetMarketDataInstrument(t, src, setMarketDataInstrumentInput{
		InstanceExternalID: "mock-1", ExternalSymbol: "AAPL", Enabled: true,
	})
	requireToolError(t, res.IsError)
	if got := textContent(res.Content); got != "internal: internal error" {
		t.Fatalf("unexpected error text: %q", got)
	}
}

// -- NewServer nil-source guard --

// TestNewServerNilSource verifies the nil-source guard: NewServer rejects a nil
// Source with an error naming the package, before any tool registration.
func TestNewServerNilSource(t *testing.T) {
	t.Parallel()
	srv, err := frameworkmcp.Build(
		officerToolRegistry(), nil, nil, httpx.AllowAll{}, operatorCaller(),
	)
	if err == nil {
		t.Fatal("NewServer(nil, ...) must return an error")
	}
	if srv != nil {
		t.Fatalf("NewServer(nil, ...) must return a nil server, got %v", srv)
	}
	if !strings.Contains(err.Error(), "mcp: nil source") {
		t.Fatalf("error should contain %q, got %q", "mcp: nil source", err.Error())
	}
}

// -- Handler factory smoke test --

// TestHandlerReturnsHTTPHandler is a serve-mode factory smoke test: Handler
// builds the server and the streamable-HTTP handler entirely in memory (no
// network listener, no real I/O), so it must return a non-nil http.Handler and
// no error.
func TestHandlerReturnsHTTPHandler(t *testing.T) {
	t.Parallel()
	h, err := frameworkmcp.Handler(
		officerToolRegistry(), &fakeSource{}, nil, httpx.AllowAll{},
		func(*http.Request) (domain.Caller, error) { return operatorCaller(), nil },
	)
	if err != nil {
		t.Fatalf("Handler returned error: %v", err)
	}
	if h == nil {
		t.Fatal("Handler returned a nil http.Handler")
	}
}

// TestHandlerNilSource verifies the factory propagates the nil-source guard
// from NewServer instead of returning a usable handler.
func TestHandlerNilSource(t *testing.T) {
	t.Parallel()
	h, err := frameworkmcp.Handler(
		officerToolRegistry(), nil, nil, httpx.AllowAll{},
		func(*http.Request) (domain.Caller, error) { return operatorCaller(), nil },
	)
	if err == nil {
		t.Fatal("Handler(nil, ...) must return an error")
	}
	if h != nil {
		t.Fatalf("Handler(nil, ...) must return a nil handler, got %v", h)
	}
	if !strings.Contains(err.Error(), "mcp: nil source") {
		t.Fatalf("error should contain %q, got %q", "mcp: nil source", err.Error())
	}
}

func (s *setMDErrSource) GetTrading(ctx context.Context) (backend.TradingStatus, error) {
	return backend.TradingStatus{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) CredentialStorage(ctx context.Context) (backend.CredentialStorage, error) {
	return backend.CredentialStorage{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	return domain.TradingConnection{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	return trading.AccountInfo{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, _ domain.MissingAssetPolicy) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error) {
	return backend.TradingSymbolVerification{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error) {
	return backend.TradingSymbolSearch{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) PutTradingAccess(ctx context.Context, access domain.TradingAccess) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error) {
	return nil, domain.ErrNotImplemented
}

func (s *setMDErrSource) SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) UpdateAccount(ctx context.Context, oldID domain.AccountID, account domain.Account) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) SetAccountStatus(context.Context, domain.AccountID, domain.AccountStatus) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) DeleteAsset(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) CreateGroup(ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) UpdateGroup(ctx context.Context, oldCode string, group domain.AccountGroup) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) DeleteGroup(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *setMDErrSource) BlockAccount(_ context.Context, id domain.AccountID, reason string) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) ApplyExecutionReport(ctx context.Context, in domain.ExecutionReportInput) (engine.ExecutionReportResult, frameworkmcp.Attestation, error) {
	return engine.ExecutionReportResult{}, frameworkmcp.Attestation{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) ApplyAdjustment(ctx context.Context, account domain.AccountID, externalID domain.ExternalID, req domain.AdjustmentRequest, missing domain.MissingAccountPolicy, _ domain.MissingAssetPolicy) (domain.AccountAdjustmentRecord, error) {
	return domain.AccountAdjustmentRecord{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) PutRateLimit(ctx context.Context, limit domain.LimitRate, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitRate, error) {
	return domain.LimitRate{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) PutOrderSizeLimit(ctx context.Context, limit domain.LimitOrderSize, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitOrderSize, error) {
	return domain.LimitOrderSize{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) PutPositionLimit(ctx context.Context, limit domain.LimitPosition, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitPosition, error) {
	return domain.LimitPosition{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite, missing domain.MissingAccountPolicy) (domain.LimitSpotFundsPnlBounds, error) {
	return domain.LimitSpotFundsPnlBounds{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error) {
	return domain.SpotFundsLimitModeState{}, domain.ErrNotImplemented
}

func (s *setMDErrSource) PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error) {
	return domain.LimitSpotFundsLimitMode{}, domain.ErrNotImplemented
}
