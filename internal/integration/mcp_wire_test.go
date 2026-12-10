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
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"go.openpit.dev/officer"
	frameworkapp "go.openpit.dev/officer/framework/app"
	"go.openpit.dev/officer/framework/domain"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
	"go.openpit.dev/officer/mcptools"
)

// Tool names and audit limits of the Officer MCP tool set, as its wire
// contract states them.
const (
	auditDefaultLimit               = 50
	auditMaxLimit                   = 500
	healthToolName                  = "health"
	getAccountStateToolName         = "get_account_state"
	getLimitsToolName               = "get_limits"
	getOrderToolName                = "get_order"
	getAuditToolName                = "get_audit"
	checkOrderToolName              = "check_order"
	setMarketDataInstrumentToolName = "set_market_data_instrument"
	submitOrderToolName             = "submit_order"
	submitDropCopyOrderToolName     = "submit_drop_copy_order"
	confirmExecutionToolName        = "confirm_execution"
	cancelToolName                  = "cancel"
)

// The types below mirror the Officer MCP tool inputs and outputs by their JSON
// field names. The tests reach the tools only through an MCP session, so they
// encode inputs and decode structured results on the wire, the way an agent
// does. Inputs carry every field the tool schema requires; outputs carry the
// fields the tests read.

type healthInput struct{}

type healthOutput struct {
	Node    healthNode `json:"node"`
	Healthy bool       `json:"healthy"`
}

type healthNode struct {
	Engine healthEngine `json:"engine"`
}

type healthEngine struct {
	Version string `json:"version"`
}

type getAccountStateInput struct {
	Account string `json:"account"`
}

type getAccountStateOutput struct {
	Account accountDTO `json:"account"`
	Limits  limitsDTO  `json:"limits"`
}

type accountDTO struct {
	Status             string `json:"status"`
	Code               string `json:"code"`
	Title              string `json:"title"`
	BlockReason        string `json:"blockReason"`
	BlockSource        string `json:"blockSource"`
	AccountBlockReason string `json:"accountBlockReason"`
	GroupBlockReason   string `json:"groupBlockReason"`
	Blocked            bool   `json:"blocked"`
	AccountBlocked     bool   `json:"accountBlocked"`
	GroupBlocked       bool   `json:"groupBlocked"`
}

type limitsDTO struct {
	RateLimits               []rateLimitDTO               `json:"rateLimits"`
	OrderSizeLimits          []orderSizeLimitDTO          `json:"orderSizeLimits"`
	SpotFundsPnlBoundsLimits []spotFundsPnlBoundsLimitDTO `json:"spotFundsPnlBoundsLimits"`
}

type rateLimitDTO struct {
	Account   string `json:"account"`
	WindowMs  int64  `json:"windowMs"`
	MaxOrders uint64 `json:"maxOrders"`
}

type orderSizeLimitDTO struct {
	Scope       string `json:"scope"`
	Account     string `json:"account"`
	Asset       string `json:"asset"`
	MaxQuantity string `json:"maxQuantity"`
	MaxNotional string `json:"maxNotional"`
}

type spotFundsPnlBoundsLimitDTO struct {
	Scope      string `json:"scope"`
	Account    string `json:"account"`
	Currency   string `json:"currency"`
	LowerBound string `json:"lowerBound"`
	UpperBound string `json:"upperBound"`
}

type getLimitsInput struct {
	Account string `json:"account,omitempty"`
}

type getLimitsOutput struct {
	Limits limitsDTO `json:"limits"`
}

type getOrderInput struct {
	OrderExternalID string `json:"id"`
}

type getOrderOutput struct {
	Order    orderDTO          `json:"order"`
	Approval *orderApprovalDTO `json:"approval"`
	Trades   []tradeDTO        `json:"trades"`
}

type orderDTO struct {
	ExternalID          string          `json:"id"`
	CommissionSubtotals []commissionDTO `json:"commissionSubtotals"`
	LeavesQuantity      string          `json:"leavesQuantity"`
	Status              string          `json:"status"`
	DisplayPrice        string          `json:"displayPrice"`
}

type commissionDTO struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

type orderApprovalDTO struct {
	SignedEnvelope string `json:"signedEnvelope"`
	Signed         bool   `json:"signed"`
}

type tradeDTO struct {
	Price      string         `json:"price"`
	LockPrice  string         `json:"lockPrice"`
	Commission *commissionDTO `json:"commission,omitempty"`
}

type getAuditInput struct {
	Limit int `json:"limit,omitempty"`
}

type getAuditOutput struct {
	Entries []auditDTO `json:"entries"`
}

type auditDTO struct {
	At         time.Time `json:"at"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Account    string    `json:"account"`
	Group      string    `json:"group"`
	ExternalID string    `json:"id"`
}

type checkOrderInput struct {
	Account     string `json:"account"`
	BaseAsset   string `json:"baseAsset"`
	QuoteAsset  string `json:"quoteAsset"`
	Side        string `json:"side"`
	AmountKind  string `json:"amountKind"`
	AmountValue string `json:"amountValue"`
	Price       string `json:"price,omitempty"`
}

type checkOrderOutput struct {
	WouldBlock        *checkOrderBlockDTO   `json:"wouldBlock"`
	Rejects           []checkOrderRejectDTO `json:"rejects"`
	WouldDisplayPrice string                `json:"wouldDisplayPrice"`
	Passed            bool                  `json:"passed"`
}

type checkOrderRejectDTO struct {
	Code string `json:"code"`
}

type checkOrderBlockDTO struct {
	Account string `json:"account"`
}

type setMarketDataInstrumentInput struct {
	InstanceExternalID string `json:"id"`
	ExternalSymbol     string `json:"externalSymbol"`
	Enabled            bool   `json:"enabled"`
}

type setMarketDataInstrumentOutput struct{}

type submitOrderInput struct {
	Account        string `json:"account"`
	BaseAsset      string `json:"baseAsset"`
	QuoteAsset     string `json:"quoteAsset"`
	Side           string `json:"side"`
	AmountKind     string `json:"amountKind"`
	AmountValue    string `json:"amountValue"`
	Price          string `json:"price,omitempty"`
	Mode           string `json:"mode"`
	ExternalID     string `json:"id,omitempty"`
	MissingAccount string `json:"missingAccount"`
}

type submitOrderOutput struct {
	SignedApproval  string                `json:"signedApproval"`
	KeyID           string                `json:"keyId"`
	OrderExternalID string                `json:"id"`
	Verdict         string                `json:"verdict"`
	Reasons         []checkOrderRejectDTO `json:"reasons,omitempty"`
}

type submitDropCopyOrderInput struct {
	Account        string `json:"account"`
	BaseAsset      string `json:"baseAsset"`
	QuoteAsset     string `json:"quoteAsset"`
	Side           string `json:"side"`
	AmountKind     string `json:"amountKind"`
	AmountValue    string `json:"amountValue"`
	Price          string `json:"price,omitempty"`
	ExternalID     string `json:"id,omitempty"`
	MissingAccount string `json:"missingAccount"`
}

type submitDropCopyOrderOutput struct {
	OrderExternalID string `json:"id"`
	Status          string `json:"status"`
}

type confirmExecutionInput struct {
	OrderExternalID string `json:"id"`
}

type confirmExecutionOutput struct {
	OrderExternalID string `json:"id"`
	Status          string `json:"status"`
}

type cancelInput struct {
	OrderExternalID string `json:"id"`
	LeavesQuantity  string `json:"leavesQuantity,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

type cancelOutput struct {
	OrderExternalID string `json:"id"`
	Status          string `json:"status"`
}

// toolResult is one tool call's outcome as an MCP client observes it:
// StructuredContent is the payload decoded into the test's mirror of the tool
// output, and Wire is the payload's JSON as the client received it.
type toolResult[Out any] struct {
	IsError           bool
	Content           []sdkmcp.Content
	StructuredContent Out
	Wire              json.RawMessage
}

// officerToolRegistry builds the Officer MCP tool registry and catalogue.
func officerToolRegistry() *frameworkmcp.ToolRegistry {
	reg := frameworkmcp.NewToolRegistry()
	mcptools.RegisterTools(reg, nil)
	return reg
}

// officerSession connects an MCP client over an in-memory transport to the
// framework server built over the Officer tool registry and src, both running
// under ctx. The returned close ends the session and the server, and fails the
// test when the server stopped with an error of its own.
func officerSession(
	t *testing.T, ctx context.Context, src frameworkmcp.Source,
) (session *sdkmcp.ClientSession, closeSession func()) {
	t.Helper()
	return officerSessionOver(t, ctx, officerToolRegistry(), src, operatorCaller())
}

// officerSessionOver is officerSession over the tool registry reg, for the
// caller the server serves.
func officerSessionOver(
	t *testing.T, ctx context.Context, reg *frameworkmcp.ToolRegistry,
	src frameworkmcp.Source, caller domain.Caller,
) (session *sdkmcp.ClientSession, closeSession func()) {
	t.Helper()
	// The caller's context bounds connection setup, not the server's lifetime.
	// Each request has its own context; closeSession explicitly stops the server.
	serverCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	server, err := frameworkmcp.Build(
		reg, src, nil, httpx.AllowAll{}, caller,
	)
	if err != nil {
		cancel()
		t.Fatalf("build MCP server: %v", err)
	}
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.Run(serverCtx, serverTransport)
	}()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test"}, nil)
	session, err = client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatalf("client connect: %v", err)
	}
	var closeOnce sync.Once
	closeSession = func() {
		t.Helper()
		closeOnce.Do(func() {
			// Stop the server before closing the client: the transport is a
			// synchronous pipe, and a client that hangs up while the server still
			// writes the tail of its last response fails the server's Run with a
			// closed pipe.
			// A shutdown that hangs is caught by go test's -timeout.
			cancel()
			if err := <-serverErr; err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("server run: %v", err)
			}
			if err := session.Close(); err != nil {
				t.Errorf("client close: %v", err)
			}
		})
	}
	t.Cleanup(closeSession)
	return session, closeSession
}

func TestMCPSessionSeparatesConnectionAndRequestLifetimes(t *testing.T) {
	t.Parallel()
	connectCtx, cancelConnect := context.WithCancel(testCtx(t))
	defer cancelConnect()
	session, closeSession := officerSession(t, connectCtx, &fakeSource{})
	defer closeSession()
	cancelConnect()

	canceledRequest, cancelRequest := context.WithCancel(testCtx(t))
	cancelRequest()
	if _, err := session.ListTools(canceledRequest, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListTools error = %v, want context.Canceled", err)
	}
	if _, err := session.ListTools(testCtx(t), nil); err != nil {
		t.Fatalf("ListTools after connection and request cancellation: %v", err)
	}
}

// callTool calls one Officer MCP tool over an in-memory MCP session with the
// framework server built over the Officer tool registry, and fails the test on
// a protocol-level error.
func callTool[Out any](
	t *testing.T, src frameworkmcp.Source, name string, in any,
) *toolResult[Out] {
	t.Helper()
	session, closeSession := officerSession(t, testCtx(t), src)
	defer closeSession()
	res, wire := callSessionTool(t, session, name, in)
	out := &toolResult[Out]{IsError: res.IsError, Content: res.Content, Wire: wire}
	if res.StructuredContent != nil {
		if err := json.Unmarshal(wire, &out.StructuredContent); err != nil {
			t.Fatalf("decode %s structured content: %v", name, err)
		}
	}
	if !res.IsError {
		requireTextCarriesStructuredContent(t, name, textContent(res.Content), out.Wire)
	}
	return out
}

// requireTextCarriesStructuredContent fails the test unless the text of a
// successful call to the tool name ends with its structured content wire
// serialized as JSON, after the summary line when there is one: a client that
// hands its model only the text passes on every field of the structure.
func requireTextCarriesStructuredContent(
	t *testing.T, name, text string, wire json.RawMessage,
) {
	t.Helper()
	serialized := text[strings.LastIndex(text, "\n")+1:]
	var fromText, fromStructure any
	if err := json.Unmarshal([]byte(serialized), &fromText); err != nil {
		t.Fatalf("%s text %q does not end with the structured content as JSON: %v",
			name, text, err)
	}
	if wire == nil {
		// The client decodes an absent or null structuredContent to nil.
		wire = json.RawMessage("null")
	}
	if err := json.Unmarshal(wire, &fromStructure); err != nil {
		t.Fatalf("decode %s structured content: %v", name, err)
	}
	if !reflect.DeepEqual(fromText, fromStructure) {
		t.Fatalf("%s text carries %s, structured content is %s", name, serialized, wire)
	}
}

func callSessionTool(
	t *testing.T, session *sdkmcp.ClientSession, name string, in any,
) (*sdkmcp.CallToolResult, json.RawMessage) {
	t.Helper()
	res, err := session.CallTool(testCtx(t), &sdkmcp.CallToolParams{Name: name, Arguments: in})
	if err != nil {
		t.Fatalf("%s returned protocol error: %v", name, err)
	}
	var wire json.RawMessage
	if res.StructuredContent != nil {
		wire, err = json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("marshal %s structured content: %v", name, err)
		}
	}
	return res, wire
}

// standaloneSession exercises the real composition, including its private tool registrars.
func standaloneSession(t *testing.T, mode string, hooks ...frameworkapp.NodeHook) (*frameworkapp.App, *sdkmcp.ClientSession, string) {
	t.Helper()
	ctx := testCtx(t)
	path := filepath.Join(t.TempDir(), "officer.db")
	b := frameworkapp.NewBuilder()
	cfg := officer.Config{SQLitePath: path, InitialSetup: &officer.InitialSetup{AccountMode: mode, FundsLimitMode: domain.SpotFundsLimitModeEnforce, Encryption: "disabled", Signing: "disabled", Access: "open"}}
	if err := officer.Register(b, cfg); err != nil {
		t.Fatal(err)
	}
	b.SetSPAFactory(nil) // This fixture serves MCP without a dashboard bundle.
	for _, hook := range hooks {
		b.AddNodeHook(hook)
	}
	app, err := b.Build(ctx, slog.Default(), func(err error) { t.Errorf("fatal: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	handler, err := app.BuildServeHandler(nil, "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(handler)
	t.Cleanup(host.Close)
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "fixture"}, nil)
	session, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: host.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return app, session, path
}
