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

package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

func TestToolRegistryReplaceAndUnregister(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(ToolDescriptor{
		Name:             "alpha",
		Title:            "Alpha",
		AgentDescription: "first",
		DefaultEnabled:   true,
	})
	reg.Register(ToolDescriptor{
		Name:             "beta",
		Title:            "Beta",
		AgentDescription: "second",
		Mutating:         true,
	})
	reg.Register(ToolDescriptor{
		Name:             "alpha",
		Title:            "Alpha replacement",
		AgentDescription: "replacement",
		Mutating:         true,
		Protective:       true,
		Implemented:      true,
	})

	got := reg.Descriptors()
	if len(got) != 2 {
		t.Fatalf("descriptor count: want 2 got %d", len(got))
	}
	if got[0].Name != "alpha" || got[0].Title != "Alpha replacement" {
		t.Fatalf("replace should preserve position and update descriptor: %+v", got)
	}
	if got[1].Name != "beta" {
		t.Fatalf("replace should not reorder later descriptors: %+v", got)
	}

	cat := reg.Catalog().All()
	if len(cat) != 2 || cat[0].Name != "alpha" || cat[0].Title != "Alpha replacement" {
		t.Fatalf("catalog should reflect replacement: %+v", cat)
	}

	reg.Unregister("alpha")
	got = reg.Descriptors()
	if len(got) != 1 || got[0].Name != "beta" {
		t.Fatalf("unregister should remove descriptor: %+v", got)
	}
	cat = reg.Catalog().All()
	if len(cat) != 1 || cat[0].Name != "beta" {
		t.Fatalf("catalog should reflect unregister: %+v", cat)
	}
}

func TestGuardAuthorizerAndPanelGates(t *testing.T) {
	ctx := context.Background()
	allowSrc := &guardSource{enabled: true}
	read := ToolDescriptor{Name: "read", DefaultEnabled: true}
	caller := domain.Caller{Principal: "alice"}
	handler := Guard(
		read,
		RegisterDeps{Source: allowSrc, Authorizer: allowAuthorizer{}, Caller: caller},
		func(context.Context, *sdkmcp.ServerSession, struct{}) (string, string, error) {
			return "ran", "ok", nil
		},
	)
	res, err := handler(ctx, &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
	if err != nil {
		t.Fatalf("allow handler returned error: %v", err)
	}
	if res.IsError || res.StructuredContent != "ok" {
		t.Fatalf("allow handler result mismatch: %+v", res)
	}

	deny := Guard(
		read,
		RegisterDeps{Source: allowSrc, Authorizer: denyAuthorizer{}, Caller: caller},
		func(context.Context, *sdkmcp.ServerSession, struct{}) (string, string, error) {
			t.Fatal("denied tool body must not run")
			return "", "", nil
		},
	)
	res, err = deny(ctx, &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
	if err != nil {
		t.Fatalf("deny handler returned transport error: %v", err)
	}
	if !res.IsError || !contentContains(res.Content, "permission denied") {
		t.Fatalf("deny should return permission error result: %+v", res)
	}

	missing := Guard(
		read,
		RegisterDeps{Source: allowSrc, Caller: caller},
		func(context.Context, *sdkmcp.ServerSession, struct{}) (string, string, error) {
			t.Fatal("tool without an authorizer must not run")
			return "", "", nil
		},
	)
	res, err = missing(ctx, &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
	if err != nil {
		t.Fatalf("missing authorizer returned transport error: %v", err)
	}
	if !res.IsError || !contentContains(res.Content, "permission denied") {
		t.Fatalf("missing authorizer should deny the tool: %+v", res)
	}

	disabled := Guard(
		read,
		RegisterDeps{
			Source: &guardSource{enabled: false}, Authorizer: allowAuthorizer{}, Caller: caller,
		},
		func(context.Context, *sdkmcp.ServerSession, struct{}) (string, string, error) {
			t.Fatal("disabled tool body must not run")
			return "", "", nil
		},
	)
	res, err = disabled(ctx, &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
	if err != nil {
		t.Fatalf("disabled handler returned transport error: %v", err)
	}
	if !res.IsError || !contentContains(res.Content, "disabled in the Pit Officer panel") {
		t.Fatalf("disabled should refuse with the panel notice as a tool error: %+v", res)
	}
}

func TestGuardRejectsCaseVariantArguments(t *testing.T) {
	for _, args := range []string{
		`{"Name":"alice"}`,
		`{"config":{"Enabled":true}}`,
	} {
		t.Run(args, func(t *testing.T) {
			ran := false
			handler := Guard(
				ToolDescriptor{Name: "read"},
				RegisterDeps{Source: &guardSource{enabled: true}, Authorizer: allowAuthorizer{}},
				func(context.Context, *sdkmcp.ServerSession, struct {
					Name   string `json:"name"`
					Config struct {
						Enabled bool `json:"enabled"`
					} `json:"config"`
				}) (string, string, error) {
					ran = true
					return "", "", nil
				},
			)
			_, err := handler(context.Background(), &sdkmcp.CallToolRequest{
				Params: &sdkmcp.CallToolParamsRaw{Arguments: []byte(args)},
			})
			var wireErr *jsonrpc.Error
			if !errors.As(err, &wireErr) || wireErr.Code != jsonrpc.CodeInvalidParams {
				t.Fatalf("case-variant arguments error = %v, want invalid params", err)
			}
			if ran {
				t.Fatal("case-variant argument reached the tool body")
			}
		})
	}
}

func TestGuardGatePolicy(t *testing.T) {
	ctx := context.Background()
	readRan := false
	read := Guard(
		ToolDescriptor{Name: "read"},
		RegisterDeps{
			Source:     &guardSource{err: errors.New("store down")},
			Authorizer: allowAuthorizer{},
			Caller:     domain.Caller{Principal: "alice"},
		},
		func(context.Context, *sdkmcp.ServerSession, struct{}) (string, string, error) {
			readRan = true
			return "read", "ok", nil
		},
	)
	res, err := read(ctx, &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
	if err != nil {
		t.Fatalf("read handler returned error: %v", err)
	}
	if !readRan || res.IsError {
		t.Fatalf("read gate should fail open and run: ran=%v res=%+v", readRan, res)
	}

	mutatingRan := false
	mutating := Guard(
		ToolDescriptor{Name: "write", Mutating: true},
		RegisterDeps{
			Source:     &guardSource{err: errors.New("store down")},
			Authorizer: allowAuthorizer{},
			Caller:     domain.Caller{Principal: "alice"},
		},
		func(context.Context, *sdkmcp.ServerSession, struct{}) (string, string, error) {
			mutatingRan = true
			return "write", "ok", nil
		},
	)
	res, err = mutating(ctx, &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
	if err != nil {
		t.Fatalf("mutating handler returned transport error: %v", err)
	}
	if mutatingRan {
		t.Fatal("mutating gate must fail closed and skip body")
	}
	if !res.IsError || !contentContains(res.Content, "command access check failed; command not executed") {
		t.Fatalf("mutating gate should return fail-closed tool error: %+v", res)
	}
}

func TestBuildRejectsNilAuthorizer(t *testing.T) {
	_, err := Build(NewToolRegistry(), &guardSource{}, nil, nil, domain.Caller{})
	if err == nil {
		t.Fatal("Build accepted a nil authorizer")
	}
	if !strings.Contains(err.Error(), "nil authorizer") {
		t.Fatalf("Build error = %v, want the missing authorizer named", err)
	}
}

func TestBuildRunsToolAsItsCaller(t *testing.T) {
	src := &callerSource{}
	caller := domain.Caller{Source: domain.SourcePanel, Principal: "build-caller"}
	server, err := Build(callerRegistry(), src, nil, allowAuthorizer{}, caller)
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.Run(ctx, serverTransport) }()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatalf("client connect: %v", err)
	}
	if _, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "caller"}); err != nil {
		cancel()
		t.Fatalf("call tool: %v", err)
	}
	// Stop the server before closing the client: the transport is a synchronous
	// pipe, and a client that hangs up while the server still writes the tail of
	// its last response fails the server's Run with a closed pipe.
	cancel()
	runErr := <-serverErr
	_ = session.Close()
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		t.Fatalf("server run: %v", runErr)
	}

	want := caller
	want.Source = domain.SourceMCP
	if got := src.onlyCaller(t); got != want {
		t.Fatalf("source caller = %+v, want %+v", got, want)
	}
}

func TestToolFilterAppliesToListsAndDirectCallsPerCaller(t *testing.T) {
	reg := callerRegistry()
	var revoked atomic.Bool
	reg.SetToolFilter(func(_ context.Context, caller domain.Caller, name string) bool {
		return caller.Source == domain.SourceMCP && caller.Principal == "owner" && name == "caller" && !revoked.Load()
	})
	src := &callerSource{}
	h, err := Handler(reg, src, nil, allowAuthorizer{}, func(r *http.Request) (domain.Caller, error) {
		return domain.Caller{Principal: r.Header.Get("X-Test-Principal")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	owner := connectHTTPClient(t, server.URL, &principalTransport{principal: "owner"})
	defer func() { _ = owner.Close() }()
	guest := connectHTTPClient(t, server.URL, &principalTransport{principal: "guest"})
	defer func() { _ = guest.Close() }()
	check := func(session *sdkmcp.ClientSession, visible bool) {
		t.Helper()
		result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "caller"})
		if err != nil || result.IsError == visible || (!visible && !contentContains(result.Content, "is disabled")) {
			t.Fatalf("direct call visible=%t: %+v, %v", visible, result, err)
		}
		list, err := session.ListTools(t.Context(), nil)
		if err != nil || (visible && (len(list.Tools) != 1 || list.Tools[0].Name != "caller")) || (!visible && len(list.Tools) != 0) {
			t.Fatalf("list visible=%t: %+v, %v", visible, list, err)
		}
	}
	check(guest, false)
	check(owner, true)
	revoked.Store(true)
	check(owner, false)
	if src.onlyCaller(t).Principal != "owner" {
		t.Fatal("filtered call reached source")
	}
}

func TestHandlerSessionRunsAsOpeningCaller(t *testing.T) {
	src := &callerSource{}
	h := newCallerHTTPHandler(t, src)
	httpServer := httptest.NewServer(h)
	defer httpServer.Close()

	transport := &principalTransport{principal: "session-owner"}
	session := connectHTTPClient(t, httpServer.URL, transport)
	defer func() { _ = session.Close() }()
	if _, err := session.CallTool(context.Background(), &sdkmcp.CallToolParams{Name: "caller"}); err != nil {
		t.Fatalf("call tool: %v", err)
	}

	want := domain.Caller{Source: domain.SourceMCP, Principal: "session-owner"}
	if got := src.onlyCaller(t); got != want {
		t.Fatalf("source caller = %+v, want %+v", got, want)
	}
}

func TestHandlerShutdownClosesStandaloneSSEAndDrainsToolCall(t *testing.T) {
	streamEnded := make(chan struct{})
	source := &drainingToolSource{started: make(chan struct{}), release: streamEnded}
	handler := newCallerHTTPHandler(t, source)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		if r.Method == http.MethodGet {
			close(streamEnded)
		}
	}))
	server.Config.RegisterOnShutdown(handler.OnShutdown)
	server.Start()
	defer server.Close()

	opened := make(chan bool, 1)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		response, err := http.DefaultTransport.RoundTrip(r)
		if r.Method == http.MethodGet {
			isSSE := err == nil && response.StatusCode == http.StatusOK &&
				response.Header.Get("Content-Type") == "text/event-stream"
			select {
			case opened <- isSSE:
			default:
			}
		}
		return response, err
	})
	session := connectHTTPClient(t, server.URL, transport)
	defer func() { _ = session.Close() }()
	if !<-opened {
		t.Fatal("client did not open a standalone SSE stream")
	}
	ctx := t.Context()
	call := make(chan error, 1)
	go func() {
		result, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "caller"})
		if err == nil && result.IsError {
			err = fmt.Errorf("tool failed: %v", result.Content)
		}
		call <- err
	}()
	select {
	case <-source.started:
	case err := <-call:
		t.Fatalf("tool call returned before shutdown: %v", err)
	}
	if err := server.Config.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown with a standalone SSE stream: %v", err)
	}
	if err := <-call; err != nil {
		t.Fatalf("in-flight POST did not finish: %v", err)
	}
	if got := source.callerCount(); got != 1 {
		t.Fatalf("completed tool calls = %d, want 1", got)
	}
}

type drainingToolSource struct {
	callerSource
	started chan struct{}
	release <-chan struct{}
}

func (s *drainingToolSource) CommandEnabled(ctx context.Context, name string) (bool, error) {
	close(s.started)
	select {
	case <-s.release:
		return s.callerSource.CommandEnabled(ctx, name)
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHandlerRejectsSessionReuseByDifferentCaller(t *testing.T) {
	src := &callerSource{}
	h := newCallerHTTPHandler(t, src)
	httpServer := httptest.NewServer(h)
	defer httpServer.Close()

	transport := &principalTransport{principal: "session-owner"}
	session := connectHTTPClient(t, httpServer.URL, transport)
	transport.setPrincipal("intruder")
	ctx := t.Context()
	if _, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "caller"}); err == nil {
		t.Fatal("tool call under a different caller succeeded")
	}
	if got := src.callerCount(); got != 0 {
		t.Fatalf("tool ran %d times, want 0", got)
	}
	transport.setPrincipal("session-owner")
	_ = session.Close()
}

// TestHandlerEndsSessionOpenedUnderOtherAccountFeatures switches the account
// features the source reports while a session is open: the session's next
// request answers 404 and ends it, and a new session opens under the features
// now in effect.
func TestHandlerEndsSessionOpenedUnderOtherAccountFeatures(t *testing.T) {
	src := &featuresSource{}
	src.set(backend.EveryAccount{}.Features())
	httpServer := httptest.NewServer(newCallerHTTPHandler(t, src))
	defer httpServer.Close()
	transport := &principalTransport{principal: "agent"}
	ctx := t.Context()

	stale := connectHTTPClient(t, httpServer.URL, transport)
	src.set(backend.AccountFeatures{Account: "default"})
	if _, err := stale.CallTool(ctx, &sdkmcp.CallToolParams{Name: "caller"}); !errors.Is(err, sdkmcp.ErrSessionMissing) {
		t.Fatalf("stale session CallTool: got %v, want sdkmcp.ErrSessionMissing", err)
	}
	_ = stale.Close()

	fresh := connectHTTPClient(t, httpServer.URL, transport)
	defer func() { _ = fresh.Close() }()
	if _, err := fresh.CallTool(ctx, &sdkmcp.CallToolParams{Name: "caller"}); err != nil {
		t.Fatalf("call tool over a new session: %v", err)
	}
	if got := src.callerCount(); got != 1 {
		t.Fatalf("tool ran %d times, want once, over the new session", got)
	}
}

// TestSessionBindingHandlerClosesStaleSession checks that a session found
// stale is closed in the SDK, as a DELETE from its client would, and
// forgotten.
func TestSessionBindingHandlerClosesStaleSession(t *testing.T) {
	var sdkMethods []string
	features := backend.EveryAccount{}.Features()
	h := &sessionBindingHandler{
		sdk: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sdkMethods = append(sdkMethods, r.Method+" "+r.Header.Get("Mcp-Session-Id"))
			w.WriteHeader(http.StatusNoContent)
		}),
		features: func() backend.AccountFeatures { return features },
		sessions: make(map[string]boundSession),
	}
	caller := domain.Caller{Principal: "caller"}
	h.sessions["open"] = boundSession{caller: caller, features: features}
	features = backend.AccountFeatures{Account: "default"}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	req.Header.Set("Mcp-Session-Id", "open")
	rec := httptest.NewRecorder()

	h.serveHTTP(rec, req, caller)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if !slices.Equal(sdkMethods, []string{"DELETE open"}) {
		t.Fatalf("SDK requests = %v, want the session's DELETE alone", sdkMethods)
	}
	if _, bound := h.sessions["open"]; bound {
		t.Fatal("stale session is still bound")
	}
}

func TestSessionBindingHandlerRejectsUnknownSession(t *testing.T) {
	sdkRan := false
	h := &sessionBindingHandler{
		sdk: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			sdkRan = true
		}),
		features: backend.EveryAccount{}.Features,
		sessions: make(map[string]boundSession),
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("Mcp-Session-Id", "unknown")
	rec := httptest.NewRecorder()

	h.serveHTTP(rec, req, domain.Caller{Principal: "caller"})

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want WriteErr JSON response", got)
	}
	if body := rec.Body.String(); !strings.Contains(body, `"code":"not_found"`) {
		t.Fatalf("body = %q, want WriteErr not_found envelope", body)
	}
	if sdkRan {
		t.Fatal("SDK handled a request for an unbound session")
	}
}

func TestSessionResponseWriterFlushesAfterBinding(t *testing.T) {
	caller := domain.Caller{Principal: "caller"}
	h := &sessionBindingHandler{
		features: backend.EveryAccount{}.Features,
		sessions: make(map[string]boundSession),
	}
	underlying := &flushResponseWriter{header: make(http.Header)}
	underlying.beforeFlush = func() {
		h.mu.Lock()
		bound, exists := h.sessions["opened"]
		h.mu.Unlock()
		if !exists || bound.caller != caller {
			t.Fatalf("binding at Flush = (%+v, %v), want caller %+v", bound, exists, caller)
		}
	}
	h.sdk = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("session response writer does not implement http.Flusher")
		}
		w.Header().Set("Mcp-Session-Id", "opened")
		flusher.Flush()
	})

	h.serveHTTP(underlying, httptest.NewRequest(http.MethodPost, "/", nil), caller)

	if !underlying.flushed {
		t.Fatal("Flush did not reach the underlying response writer")
	}
	if underlying.status != http.StatusOK {
		t.Fatalf("status = %d, want Flush to write %d first", underlying.status, http.StatusOK)
	}
}

func TestHandlerRejectsNilRegistry(t *testing.T) {
	_, err := Handler(
		nil, &guardSource{}, nil, allowAuthorizer{},
		func(*http.Request) (domain.Caller, error) { return domain.Caller{}, nil },
	)
	if err == nil {
		t.Fatal("Handler accepted a nil registry")
	}
	if !strings.Contains(err.Error(), "nil registry") {
		t.Fatalf("Handler error = %v, want the missing registry named", err)
	}
}

func TestHandlerResolverErrorNeverReachesSDK(t *testing.T) {
	h, err := Handler(
		callerRegistry(), &callerSource{}, nil, allowAuthorizer{},
		func(*http.Request) (domain.Caller, error) {
			return domain.Caller{}, domain.ErrForbidden
		},
	)
	if err != nil {
		t.Fatalf("Handler returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("not MCP JSON"))
	req.Header.Set("Accept", "invalid")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; SDK handled the request", rec.Code, http.StatusForbidden)
	}
	if strings.Contains(rec.Body.String(), "Accept must contain") {
		t.Fatalf("SDK handled the rejected request: %q", rec.Body.String())
	}
}

func TestCatalogCopy(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(ToolDescriptor{Name: "alpha", Title: "Alpha"})
	cat := reg.Catalog()

	got := cat.All()
	got[0].Title = "mutated"
	if again := cat.All(); len(again) != 1 || again[0].Title != "Alpha" {
		t.Fatalf("catalog All must return a copy: %+v", again)
	}
}

type allowAuthorizer struct{}

func (allowAuthorizer) Authorize(context.Context, domain.Caller, string) error {
	return nil
}

type denyAuthorizer struct{}

func (denyAuthorizer) Authorize(context.Context, domain.Caller, string) error {
	return domain.ErrForbidden
}

type guardSource struct {
	err     error
	enabled bool
}

func (s *guardSource) GetTestExecutionPolicy(context.Context, string) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (s *guardSource) ReplaceTestExecutionPolicy(context.Context, string, domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

type callerSource struct {
	guardSource
	mu      sync.Mutex
	callers []domain.Caller
}

// featuresSource is a callerSource whose account features a test switches.
type featuresSource struct {
	callerSource
	features atomic.Pointer[backend.AccountFeatures]
}

func (s *featuresSource) set(features backend.AccountFeatures) {
	s.features.Store(&features)
}

func (s *featuresSource) AccountFeatures() backend.AccountFeatures {
	return *s.features.Load()
}

func (s *callerSource) CommandEnabled(ctx context.Context, _ string) (bool, error) {
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	s.callers = append(s.callers, caller)
	s.mu.Unlock()
	return true, nil
}

func (s *callerSource) onlyCaller(t *testing.T) domain.Caller {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.callers) != 1 {
		t.Fatalf("source observed %d callers, want 1", len(s.callers))
	}
	return s.callers[0]
}

func (s *callerSource) callerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.callers)
}

func callerRegistry() *ToolRegistry {
	reg := NewToolRegistry()
	d := ToolDescriptor{Name: "caller", DefaultEnabled: true}
	d.Register = func(server *sdkmcp.Server, deps RegisterDeps) {
		AddTool[struct{}, struct{}](server, &sdkmcp.Tool{Name: d.Name}, Guard(
			d,
			deps,
			func(context.Context, *sdkmcp.ServerSession, struct{}) (string, struct{}, error) {
				return "ok", struct{}{}, nil
			},
		))
	}
	reg.Register(d)
	return reg
}

func newCallerHTTPHandler(t *testing.T, src Source) *httpx.ServeHandler {
	t.Helper()
	h, err := Handler(
		callerRegistry(), src, nil, allowAuthorizer{},
		func(r *http.Request) (domain.Caller, error) {
			return domain.Caller{Principal: r.Header.Get("X-Test-Principal")}, nil
		},
	)
	if err != nil {
		t.Fatalf("Handler returned error: %v", err)
	}
	return h
}

type principalTransport struct {
	mu        sync.Mutex
	principal string
}

type flushResponseWriter struct {
	header      http.Header
	status      int
	flushed     bool
	beforeFlush func()
}

func (w *flushResponseWriter) Header() http.Header {
	return w.header
}

func (w *flushResponseWriter) WriteHeader(status int) {
	w.status = status
}

func (w *flushResponseWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *flushResponseWriter) Flush() {
	if w.beforeFlush != nil {
		w.beforeFlush()
	}
	w.flushed = true
}

func (t *principalTransport) setPrincipal(principal string) {
	t.mu.Lock()
	t.principal = principal
	t.mu.Unlock()
}

func (t *principalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	principal := t.principal
	t.mu.Unlock()
	req = req.Clone(req.Context())
	req.Header.Set("X-Test-Principal", principal)
	return http.DefaultTransport.RoundTrip(req)
}

func connectHTTPClient(
	t *testing.T,
	url string,
	transport http.RoundTripper,
) *sdkmcp.ClientSession {
	t.Helper()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test"}, nil)
	session, err := client.Connect(
		context.Background(),
		&sdkmcp.StreamableClientTransport{
			Endpoint:   url,
			HTTPClient: &http.Client{Transport: transport},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	return session
}

func (s *guardSource) Status(context.Context) (Status, error) {
	return Status{}, nil
}

func (s *guardSource) AccountFeatures() backend.AccountFeatures {
	return backend.EveryAccount{}.Features()
}

func (s *guardSource) GetAccountState(context.Context, domain.AccountID) (
	domain.Account,
	node.AccountLimits,
	error,
) {
	return domain.Account{}, node.AccountLimits{}, nil
}

func (s *guardSource) ListGroups(context.Context) (
	[]domain.AccountGroup,
	error,
) {
	return nil, nil
}

func (s *guardSource) ListAccountRows(
	context.Context,
	store.AccountListFilter,
) (store.AccountListPage, error) {
	return store.AccountListPage{}, nil
}

func (s *guardSource) ListGroupRows(
	context.Context,
	store.GroupListFilter,
) (store.GroupListPage, error) {
	return store.GroupListPage{}, nil
}

func (s *guardSource) ListOrderRows(
	context.Context,
	store.OrderListFilter,
) (backend.OrderListPage, error) {
	return backend.OrderListPage{}, nil
}

func (s *guardSource) ListTradeRows(
	context.Context,
	store.TradeListFilter,
) (store.TradeListPage, error) {
	return store.TradeListPage{}, nil
}

func (*guardSource) ListBalanceRows(context.Context, store.BalanceListFilter) (store.BalanceListPage, error) {
	return store.BalanceListPage{}, nil
}

func (s *guardSource) ListLimits(context.Context, domain.AccountID) (
	node.AccountLimits,
	error,
) {
	return node.AccountLimits{}, nil
}

func (s *guardSource) ListAudit(context.Context, int) ([]domain.AuditRow, error) {
	return nil, nil
}

func (s *guardSource) ListAuditFiltered(
	context.Context,
	domain.AuditFilter,
	int,
) ([]domain.AuditRow, error) {
	return nil, nil
}

func (s *guardSource) CheckOrder(context.Context, domain.OrderProbe) (domain.CheckResult, error) {
	return domain.CheckResult{}, nil
}

func (s *guardSource) GetOrder(context.Context, string) (domain.OrderDetail, error) {
	return domain.OrderDetail{}, nil
}

func (s *guardSource) SetMarketDataInstrumentEnabled(
	context.Context,
	string,
	string,
	bool,
) error {
	return nil
}

func (s *guardSource) CommandEnabled(context.Context, string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return s.enabled, nil
}

func (s *guardSource) SubmitOrder(
	context.Context,
	domain.Order,
	string,
	domain.MissingAccountPolicy,
) (SubmitOrderResult, error) {
	return SubmitOrderResult{}, nil
}

func (s *guardSource) SubmitDropCopyOrder(
	context.Context, domain.Order, domain.MissingAccountPolicy,
) (SubmitDropCopyOrderResult, error) {
	return SubmitDropCopyOrderResult{}, nil
}

func (s *guardSource) ConfirmExecution(
	context.Context,
	string,
) (domain.Order, Attestation, error) {
	return domain.Order{}, Attestation{}, nil
}

func (s *guardSource) CancelOrder(
	context.Context,
	string,
	string,
	string,
) (domain.Order, Attestation, error) {
	return domain.Order{}, Attestation{}, nil
}

func contentContains(content []sdkmcp.Content, needle string) bool {
	for _, c := range content {
		if text, ok := c.(*sdkmcp.TextContent); ok && strings.Contains(text.Text, needle) {
			return true
		}
	}
	return false
}

func (s *guardSource) GetTrading(ctx context.Context) (backend.TradingStatus, error) {
	return backend.TradingStatus{}, domain.ErrNotImplemented
}

func (s *guardSource) CredentialStorage(ctx context.Context) (backend.CredentialStorage, error) {
	return backend.CredentialStorage{}, domain.ErrNotImplemented
}

func (s *guardSource) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	return domain.TradingConnection{}, domain.ErrNotImplemented
}

func (s *guardSource) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	return trading.AccountInfo{}, domain.ErrNotImplemented
}

func (s *guardSource) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, _ domain.MissingAssetPolicy) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error) {
	return backend.TradingSymbolVerification{}, domain.ErrNotImplemented
}

func (s *guardSource) SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error) {
	return backend.TradingSymbolSearch{}, domain.ErrNotImplemented
}

func (s *guardSource) PutTradingAccess(ctx context.Context, access domain.TradingAccess) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error) {
	return nil, domain.ErrNotImplemented
}

func (s *guardSource) SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *guardSource) SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *guardSource) CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *guardSource) UpdateAccount(ctx context.Context, oldID domain.AccountID, account domain.Account) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *guardSource) SetAccountStatus(context.Context, domain.AccountID, domain.AccountStatus) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *guardSource) DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *guardSource) UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *guardSource) DeleteAsset(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) CreateGroup(ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *guardSource) UpdateGroup(ctx context.Context, oldCode string, group domain.AccountGroup) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *guardSource) DeleteGroup(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *guardSource) BlockAccount(_ context.Context, id domain.AccountID, reason string) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *guardSource) SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *guardSource) ApplyExecutionReport(ctx context.Context, in domain.ExecutionReportInput) (engine.ExecutionReportResult, Attestation, error) {
	return engine.ExecutionReportResult{}, Attestation{}, domain.ErrNotImplemented
}

func (s *guardSource) ApplyAdjustment(ctx context.Context, account domain.AccountID, externalID domain.ExternalID, req domain.AdjustmentRequest, missing domain.MissingAccountPolicy, _ domain.MissingAssetPolicy) (domain.AccountAdjustmentRecord, error) {
	return domain.AccountAdjustmentRecord{}, domain.ErrNotImplemented
}

func (s *guardSource) PutRateLimit(ctx context.Context, limit domain.LimitRate, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitRate, error) {
	return domain.LimitRate{}, domain.ErrNotImplemented
}

func (s *guardSource) PutOrderSizeLimit(ctx context.Context, limit domain.LimitOrderSize, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitOrderSize, error) {
	return domain.LimitOrderSize{}, domain.ErrNotImplemented
}

func (s *guardSource) PutPositionLimit(ctx context.Context, limit domain.LimitPosition, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitPosition, error) {
	return domain.LimitPosition{}, domain.ErrNotImplemented
}

func (s *guardSource) PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite, missing domain.MissingAccountPolicy) (domain.LimitSpotFundsPnlBounds, error) {
	return domain.LimitSpotFundsPnlBounds{}, domain.ErrNotImplemented
}

func (s *guardSource) SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error) {
	return domain.SpotFundsLimitModeState{}, domain.ErrNotImplemented
}

func (s *guardSource) PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error) {
	return domain.LimitSpotFundsLimitMode{}, domain.ErrNotImplemented
}

func TestGuardPublicToolErrorAndLegacyTransport(t *testing.T) {
	type output struct {
		Value string `json:"value"`
	}
	body := map[string]any{"error": map[string]string{"code": "internal", "message": "internal error"}}
	for _, tc := range []struct {
		name    string
		err     error
		want    any
		message string
	}{
		{"public", &PublicToolError{Body: body, Message: "internal error"}, body, "internal error"},
		{"wrapped public", fmt.Errorf("private wrapper: %w", &PublicToolError{Body: body, Message: "internal error"}), body, "internal error"},
		{"plain", errors.New("validation: old message"), nil, "validation: old message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := Guard(ToolDescriptor{Name: "test"}, RegisterDeps{Source: &guardSource{enabled: true}, Authorizer: allowAuthorizer{}},
				func(context.Context, *sdkmcp.ServerSession, struct{}) (string, output, error) {
					return "", output{}, tc.err
				})
			got, err := handler(context.Background(), &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}})
			if err != nil || got == nil || !got.IsError {
				t.Fatalf("result=%+v err=%v", got, err)
			}
			if !reflect.DeepEqual(got.StructuredContent, tc.want) {
				t.Fatalf("body=%+v, want %+v", got.StructuredContent, tc.want)
			}
			if len(got.Content) != 1 {
				t.Fatalf("content=%+v", got.Content)
			}
			text, ok := got.Content[0].(*sdkmcp.TextContent)
			if !ok || text.Text != tc.message {
				t.Fatalf("text=%+v, want %q", got.Content, tc.message)
			}
		})
	}
}

func TestGuardMalformedArgumentsRemainProtocolErrors(t *testing.T) {
	type input struct {
		Connection string `json:"connection"`
	}
	ran := false
	handler := Guard(ToolDescriptor{Name: "test"}, RegisterDeps{Source: &guardSource{}, Authorizer: denyAuthorizer{}},
		func(context.Context, *sdkmcp.ServerSession, input) (string, struct{}, error) {
			ran = true
			return "", struct{}{}, nil
		})
	for _, raw := range []string{`{"connection":`, `{"connection":2}`, `{"connection":"x","unknown":1}`} {
		got, err := handler(context.Background(), &sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{Arguments: []byte(raw)}})
		var protocol *jsonrpc.Error
		if got != nil || ran || !errors.As(err, &protocol) || protocol.Code != -32602 || !strings.HasPrefix(protocol.Message, "unmarshaling: ") {
			t.Fatalf("args=%s result=%+v ran=%t err=%v", raw, got, ran, err)
		}
	}
}
