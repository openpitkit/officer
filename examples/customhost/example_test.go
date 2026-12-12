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

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer"
	"go.openpit.dev/officer/accountmode"
	"go.openpit.dev/officer/framework/app"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
	"go.openpit.dev/officer/internal/access"
	"go.openpit.dev/officer/internal/access/accesstest"
	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/configure"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/reject"
)

func buildCustomHost(t *testing.T, composition customHostComposition) (*app.App, http.Handler, access.Store) {
	t.Helper()
	composition.Builder.SetSPAFactory(func() (fs.FS, error) {
		return fstest.MapFS{"index.html": {Data: []byte("<html>dashboard</html>")}}, nil
	})
	built, accessState := buildCustomHostApp(t, composition)
	router, err := built.BuildServeHandler(nil, "/mcp")
	if err != nil {
		t.Fatalf("BuildServeHandler: %v", err)
	}
	return built, router, accessState
}

func buildCustomHostApp(t *testing.T, composition customHostComposition) (*app.App, access.Store) {
	t.Helper()
	ctx := context.Background()
	var accessState access.Store
	composition.Builder.SetNodeBuilder(func(
		buildCtx context.Context, st store.Store, fatalHook app.FatalShutdownHook, options ...node.LocalOption,
	) (node.Node, engine.Engine, error) {
		state, ok := st.(access.Store)
		if !ok {
			return nil, nil, errors.New("the store holds no access state")
		}
		accessState = state
		return node.NewLocalNode(
			buildCtx,
			domain.DefaultRealm,
			st,
			func(engine.Snapshot) (engine.Engine, error) {
				return &fakeEngine{running: true, sink: &fakeSink{}}, nil
			},
			fatalHook, options...,
		)
	})
	built, err := composition.Builder.Build(ctx, slog.Default(), func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(func() { _ = built.Close() })

	return built, accessState
}

func TestCustomHostCompositionAddReplaceHideRemove(t *testing.T) {
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	built, router, accessState := buildCustomHost(t, composition)
	service := built.Service()
	ctx := auth.ContextWithCaller(context.Background(), auth.SystemCaller())
	accesstest.CompleteOpen(t, router, accountmode.Request{Mode: accountmode.ModeMulti}, false)

	assertHostRouteAdded(t, router)
	assertAccountModeServed(t, router)
	assertHostToolCatalogued(t, service)
	assertHostProvider(t, ctx, service)
	assertRouteAndToolReplacement(t, ctx, router, service)
	assertRouteAndToolHidden(t, router, composition.Authorizer, service)
	assertRouteAndToolRemoved(t, router, service)
	assertAccessModeServed(t, router, accessState)
}

func TestCustomHostAuthorizerKeepsSetupClosed(t *testing.T) {
	if app.NewBuilder().Authorizer() != nil {
		t.Fatal("a new builder already has an authorizer")
	}
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	composition.Builder.SetCallerResolver(func(*http.Request) (domain.Caller, error) {
		return domain.Caller{Principal: domain.PrincipalOperator}, nil
	})
	_, router, _ := buildCustomHost(t, composition)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"http://127.0.0.1/app/api/v1/assets", nil))
	var answer struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil ||
		rec.Code != http.StatusServiceUnavailable || answer.Error.Code != "setup_required" {
		t.Fatalf("host-admitted operator during setup = %d %s, want 503 setup_required",
			rec.Code, rec.Body)
	}
	accesstest.CompleteOpen(t, router, accountmode.Request{Mode: accountmode.ModeMulti}, false)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"http://127.0.0.1/app/api/v1/assets", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("host-admitted operator after setup = %d %s, want 200", rec.Code, rec.Body)
	}
}

func TestCustomHostSurface(t *testing.T) {
	for _, tc := range []struct {
		name             string
		resolverErr      error
		denyRoute        bool
		wantStatus       int
		wantError        string
		wantHandlerCalls int
	}{
		{name: "authorized", wantStatus: http.StatusOK, wantHandlerCalls: 1},
		{name: "resolver refused", resolverErr: domain.ErrUnauthorized,
			wantStatus: http.StatusUnauthorized, wantError: "unauthorized"},
		{name: "authorizer refused", denyRoute: true,
			wantStatus: http.StatusForbidden, wantError: "forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			composition, err := newCustomHostComposition(
				officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
			)
			if err != nil {
				t.Fatalf("newCustomHostComposition: %v", err)
			}
			var resolverCalls, handlerCalls int
			var resolverErr error
			composition.Builder.SetCallerResolver(func(*http.Request) (domain.Caller, error) {
				resolverCalls++
				return domain.Caller{Principal: domain.PrincipalOperator}, resolverErr
			})
			if tc.denyRoute {
				composition.Builder.SetAuthorizer(newDenyOneAuthorizer(
					hostSurfaceRouteID, hiddenToolID, composition.Authorizer,
				))
			}
			installed := composition.Builder.RouteConfigBuilder()
			composition.Builder.SetRouteConfigBuilder(func(
				svc backend.ControlPlane, logs httpx.LogSource,
			) app.RouteConfig {
				cfg := installed(svc, logs)
				for i := range cfg.Surfaces {
					for j := range cfg.Surfaces[i].Routes {
						route := &cfg.Surfaces[i].Routes[j]
						if route.ID == hostSurfaceRouteID {
							handler := route.Handler
							route.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
								handlerCalls++
								handler.ServeHTTP(w, r)
							})
						}
					}
				}
				return cfg
			})
			_, router, _ := buildCustomHost(t, composition)
			accesstest.CompleteOpen(t, router, accountmode.Request{Mode: accountmode.ModeMulti}, false)
			resolverCalls, handlerCalls = 0, 0
			resolverErr = tc.resolverErr

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
				"http://127.0.0.1"+hostSurfacePrefix+"/host", nil))
			if rec.Code != tc.wantStatus {
				t.Fatalf("surface response = %d %s, want %d", rec.Code, rec.Body, tc.wantStatus)
			}
			if resolverCalls != 1 {
				t.Fatalf("surface resolver calls = %d, want 1", resolverCalls)
			}
			if handlerCalls != tc.wantHandlerCalls {
				t.Fatalf("surface handler calls = %d, want %d", handlerCalls, tc.wantHandlerCalls)
			}
			if tc.wantError != "" {
				var answer struct {
					Error struct{ Code string } `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.Error.Code != tc.wantError {
					t.Fatalf("surface refusal = %s, want JSON %s (decode: %v)", rec.Body, tc.wantError, err)
				}
			} else {
				var answer map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer["example"] != "ok" {
					t.Fatalf("surface response = %s, want example ok (decode: %v)", rec.Body, err)
				}
			}
		})
	}
}

func TestCustomHostNotFound(t *testing.T) {
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	_, router, _ := buildCustomHost(t, composition)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/missing", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>dashboard</html>" {
		t.Fatalf("unknown root path response = %d %q, want SPA index", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"http://127.0.0.1"+hostSurfacePrefix+"/missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown surface path response = %d %s, want 404", rec.Code, rec.Body)
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("unknown surface path Content-Type = %q, want application/json", contentType)
	}
	var answer struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil ||
		answer.Error.Code != "not_found" || answer.Error.Message != domain.ErrNotFound.Error() {
		t.Fatalf("unknown surface path response = %s, want JSON not_found (decode: %v)", rec.Body, err)
	}
}

func TestCustomHostWithoutSPANotFound(t *testing.T) {
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	composition.Builder.SetSPAFactory(nil)
	built, _ := buildCustomHostApp(t, composition)
	router, err := built.BuildServeHandler(nil, "/mcp")
	if err != nil {
		t.Fatalf("BuildServeHandler: %v", err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown root path response = %d %s, want 404", rec.Code, rec.Body)
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("unknown root path Content-Type = %q, want application/json", contentType)
	}
	var answer struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil ||
		answer.Error.Code != "not_found" || answer.Error.Message != domain.ErrNotFound.Error() {
		t.Fatalf("unknown root path response = %s, want JSON not_found (decode: %v)", rec.Body, err)
	}
}

func TestCustomHostRequiresRouteRegistry(t *testing.T) {
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	composition.Builder.SetSPAFactory(func() (fs.FS, error) {
		return fstest.MapFS{"index.html": {Data: []byte("index")}}, nil
	})
	installed := composition.Builder.RouteConfigBuilder()
	composition.Builder.SetRouteConfigBuilder(func(
		svc backend.ControlPlane, logs httpx.LogSource,
	) app.RouteConfig {
		cfg := installed(svc, logs)
		cfg.Routes = nil
		return cfg
	})
	built, _ := buildCustomHostApp(t, composition)
	if _, err := built.BuildServeHandler(nil, "/mcp"); err == nil || err.Error() != "app: nil route registry" {
		t.Fatalf("BuildServeHandler error = %v, want app: nil route registry", err)
	}
}

func TestCustomHostRejectsNilSPAFilesystem(t *testing.T) {
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	composition.Builder.SetSPAFactory(func() (fs.FS, error) { return nil, nil })
	built, _ := buildCustomHostApp(t, composition)
	if _, err := built.BuildServeHandler(nil, "/mcp"); err == nil || err.Error() != "load embedded dashboard: nil filesystem" {
		t.Fatalf("BuildServeHandler error = %v, want load embedded dashboard: nil filesystem", err)
	}
}

func TestCustomHostRouterHooks(t *testing.T) {
	composition, err := newCustomHostComposition(
		officer.Config{SQLitePath: filepath.Join(t.TempDir(), "officer.db")},
	)
	if err != nil {
		t.Fatalf("newCustomHostComposition: %v", err)
	}
	installed := composition.Builder.RouteConfigBuilder()
	composition.Builder.SetRouteConfigBuilder(func(
		svc backend.ControlPlane, logs httpx.LogSource,
	) app.RouteConfig {
		cfg := installed(svc, logs)
		cfg.NotFound = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("host not found"))
		})
		cfg.MethodNotAllowed = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte("host method not allowed"))
		})
		return cfg
	})
	composition.Builder.SetSPAFactory(nil)
	built, _ := buildCustomHostApp(t, composition)
	router, err := built.BuildServeHandler(nil, "/mcp")
	if err != nil {
		t.Fatalf("BuildServeHandler: %v", err)
	}
	for _, tc := range []struct {
		method, path, wantBody, wantAllow string
		wantStatus                        int
	}{
		{http.MethodGet, "/missing", "host not found", "", http.StatusNotFound},
		{http.MethodGet, hostSurfacePrefix + "/missing", "host not found", "", http.StatusNotFound},
		{http.MethodPost, hostSurfacePrefix + "/host", "host method not allowed", http.MethodGet, http.StatusMethodNotAllowed},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://127.0.0.1"+tc.path, nil))
			if rec.Code != tc.wantStatus || rec.Body.String() != tc.wantBody {
				t.Fatalf("router hook response = %d %q, want %d %q", rec.Code, rec.Body.String(), tc.wantStatus, tc.wantBody)
			}
			if allow := rec.Header().Get("Allow"); allow != tc.wantAllow {
				t.Fatalf("router hook Allow = %q, want %q", allow, tc.wantAllow)
			}
		})
	}
}

func TestHostConnectorSubscribeEmptyClosesImmediately(t *testing.T) {
	t.Parallel()
	updates, err := newHostConnector().Subscribe(t.Context(), nil)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	select {
	case _, ok := <-updates:
		if ok {
			t.Fatal("empty subscription produced an update")
		}
	default:
		t.Fatal("empty subscription channel is not closed")
	}
}

func TestHostConnectorSubscribeReturnsRequestedAssetIDs(t *testing.T) {
	t.Parallel()
	const (
		base  domain.EngineAssetID = 17
		quote domain.EngineAssetID = 29
	)
	cases := []struct {
		name string
		stop func(*hostConnector, context.CancelFunc)
	}{
		{
			name: "context cancellation",
			stop: func(_ *hostConnector, cancel context.CancelFunc) {
				cancel()
			},
		},
		{
			name: "Close",
			stop: func(connector *hostConnector, _ context.CancelFunc) {
				connector.Close()
				connector.Close()
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			connector := newHostConnector()
			updates, err := connector.Subscribe(
				ctx,
				[]marketdata.Subscription{{
					External: "AAPL",
					Base:     base,
					Quote:    quote,
				}},
			)
			if err != nil {
				t.Fatalf("Subscribe: %v", err)
			}
			update, ok := <-updates // Subscription delivers its first quote.
			if !ok {
				t.Fatal("subscription channel closed before its update")
			}
			if update.Base != base || update.Quote != quote {
				t.Fatalf(
					"update asset ids = %d/%d, want %d/%d",
					update.Base,
					update.Quote,
					base,
					quote,
				)
			}
			select {
			case _, ok := <-updates:
				if !ok {
					t.Fatal("subscription channel closed after its update")
				}
				t.Fatal("subscription produced an unexpected extra update")
			default:
			}
			test.stop(connector, cancel)
			if _, ok := <-updates; ok { // Subscription closes after stop.
				t.Fatal("subscription channel remained open after stop")
			}
		})
	}
}

func assertHostRouteAdded(t *testing.T, router http.Handler) {
	t.Helper()

	rec := httptest.NewRecorder()
	router.ServeHTTP(
		rec,
		httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1"+hostRoutePattern, nil),
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("custom host route status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode custom host route: %v", err)
	}
	if body["example"] != "ok" {
		t.Fatalf("custom host route body = %#v", body)
	}
}

// assertAccountModeServed checks that the host, which wraps the route config
// Register installed, still serves the account mode Register enforces.
func assertAccountModeServed(t *testing.T, router http.Handler) {
	t.Helper()

	rec := httptest.NewRecorder()
	router.ServeHTTP(
		rec,
		httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/account-mode", nil),
	)
	const want = `{"mode":"multi","account":"",` +
		`"features":{"accounts":true,"account":"","accountPnlReset":true},"restartRequired":false,"live":false}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Fatalf("GET /account-mode = %d %s, want 200 %s", rec.Code, got, want)
	}
}

// assertAccessModeServed checks that the host, which wraps the route config
// Register installed, keeps the access resolver and the route manifest's access
// mode: once the stored mode is token mode, the REST API refuses a request
// without the API token with the bearer challenge, answers one with it, and
// the manifest reports token mode.
func assertAccessModeServed(
	t *testing.T, router http.Handler, state access.Store,
) {
	t.Helper()

	const apiToken = "pit_api_customhost"
	now := time.Now()
	if err := state.EnableTokenMode(context.Background(), access.Credentials{
		Password:   access.Password{Hash: "$argon2id$customhost", SetAt: now},
		APIToken:   apiToken,
		AgentToken: "pit_mcp_customhost",
	}, access.Session{
		IDHash:     sha256.Sum256([]byte("customhost")),
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("EnableTokenMode: %v", err)
	}
	get := func(path, authorization string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1"+path, nil)
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	rec := get("/account-mode", "")
	if challenge := rec.Header().Get("WWW-Authenticate"); rec.Code != http.StatusUnauthorized ||
		challenge != `Bearer realm="pit-officer"` {
		t.Fatalf("GET /account-mode without a token = %d with WWW-Authenticate %q, "+
			"want 401 with the bearer challenge", rec.Code, challenge)
	}
	if rec = get("/account-mode", "Bearer "+apiToken); rec.Code != http.StatusOK {
		t.Fatalf("GET /account-mode with the API token = %d, want 200", rec.Code)
	}
	rec = get("/route-manifest.json", "Bearer "+apiToken)
	var manifest struct {
		AccessMode string `json:"accessMode"`
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /route-manifest.json = %d, want 200", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("decode route manifest: %v", err)
	}
	if manifest.AccessMode != "token" {
		t.Fatalf("access mode = %q, want token", manifest.AccessMode)
	}
}

func assertHostToolCatalogued(t *testing.T, service backend.ControlPlane) {
	t.Helper()

	cmd, ok := mcpCommand(t, service, hostToolID)
	if !ok {
		t.Fatalf("custom host tool missing from catalog")
	}
	if cmd.Command.DefaultEnabled {
		t.Fatalf("custom host tool should be disabled by default: %+v", cmd)
	}
}

func assertHostProvider(
	t *testing.T,
	ctx context.Context,
	service backend.ControlPlane,
) {
	t.Helper()

	status, err := service.ListMarketData(ctx)
	if err != nil {
		t.Fatalf("ListMarketData: %v", err)
	}
	for _, provider := range status.Providers {
		if provider.Type == hostProviderID {
			return
		}
	}
	t.Fatalf("custom host provider %q missing from %+v", hostProviderID, status.Providers)
}

func assertRouteAndToolReplacement(
	t *testing.T,
	ctx context.Context,
	router http.Handler,
	service backend.ControlPlane,
) {
	t.Helper()

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "replaced") {
		t.Fatalf("replacement route = %d %q", rec.Code, rec.Body.String())
	}
	cmd, ok := mcpCommand(t, service, replacedToolID)
	if !ok || cmd.Command.Title != "Custom host health replacement" {
		t.Fatalf("replacement tool catalog entry = %+v, ok=%v", cmd, ok)
	}
	if err := service.SetMcpAccess(ctx, replacedToolID, false); err != nil {
		t.Fatalf("SetMcpAccess(replaced): %v", err)
	}
}

func assertRouteAndToolHidden(
	t *testing.T,
	router http.Handler,
	authorizer httpx.Authorizer,
	service backend.ControlPlane,
) {
	t.Helper()

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/status", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("hidden route status = %d, want 403", rec.Code)
	}
	if _, ok := mcpCommand(t, service, hiddenToolID); !ok {
		t.Fatalf("hidden tool should remain catalogued")
	}

	hidden := mcp.Guard(
		mcp.ToolDescriptor{Name: hiddenToolID, DefaultEnabled: true},
		mcp.RegisterDeps{Source: &customHostSource{enabled: true}, Authorizer: authorizer},
		func(
			context.Context,
			*sdkmcp.ServerSession,
			struct{},
		) (string, string, error) {
			t.Fatal("hidden tool body must not run")
			return "", "", nil
		},
	)
	res, err := hidden(
		context.Background(),
		&sdkmcp.CallToolRequest{Params: &sdkmcp.CallToolParamsRaw{}},
	)
	if err != nil {
		t.Fatalf("hidden tool transport error: %v", err)
	}
	if !res.IsError || !toolContentContains(res.Content, "permission denied") {
		t.Fatalf("hidden tool result = %+v", res)
	}
}

func assertRouteAndToolRemoved(
	t *testing.T,
	router http.Handler,
	service backend.ControlPlane,
) {
	t.Helper()

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/accounts", nil))
	if rec.Code != http.StatusMethodNotAllowed || strings.TrimSpace(rec.Body.String()) != "" {
		t.Fatalf(
			"removed route response = %d %q, want method not allowed",
			rec.Code,
			rec.Body.String(),
		)
	}
	if _, ok := mcpCommand(t, service, removedToolID); ok {
		t.Fatalf("removed tool %q still catalogued", removedToolID)
	}
	if _, ok := mcpCommand(t, service, "get_account_state"); !ok {
		t.Fatalf("untouched framework tool get_account_state is missing")
	}
}

func mcpCommand(
	t *testing.T,
	service backend.ControlPlane,
	name string,
) (backend.McpCommand, bool) {
	t.Helper()

	commands, err := service.ListMcpAccess(context.Background())
	if err != nil {
		t.Fatalf("ListMcpAccess: %v", err)
	}
	for _, cmd := range commands {
		if cmd.Command.Name == name {
			return cmd, true
		}
	}
	return backend.McpCommand{}, false
}

type customHostSource struct {
	enabled bool
}

func (s *customHostSource) GetTestExecutionPolicy(context.Context, string) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (s *customHostSource) ReplaceTestExecutionPolicy(context.Context, string, domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error) {
	return domain.TestExecutionPolicyState{}, domain.ErrNotImplemented
}

func (s *customHostSource) Status(context.Context) (mcp.Status, error) {
	return mcp.Status{}, nil
}

func (s *customHostSource) AccountFeatures() backend.AccountFeatures {
	return backend.EveryAccount{}.Features()
}

func (s *customHostSource) GetAccountState(context.Context, domain.AccountID) (
	domain.Account,
	node.AccountLimits,
	error,
) {
	return domain.Account{}, node.AccountLimits{}, nil
}

func (s *customHostSource) ListGroups(context.Context) (
	[]domain.AccountGroup,
	error,
) {
	return nil, nil
}

func (s *customHostSource) ListAccountRows(
	context.Context,
	store.AccountListFilter,
) (store.AccountListPage, error) {
	return store.AccountListPage{}, nil
}

func (s *customHostSource) ListGroupRows(
	context.Context,
	store.GroupListFilter,
) (store.GroupListPage, error) {
	return store.GroupListPage{}, nil
}

func (s *customHostSource) ListOrderRows(
	context.Context,
	store.OrderListFilter,
) (backend.OrderListPage, error) {
	return backend.OrderListPage{}, nil
}

func (s *customHostSource) ListTradeRows(
	context.Context,
	store.TradeListFilter,
) (store.TradeListPage, error) {
	return store.TradeListPage{}, nil
}

func (*customHostSource) ListBalanceRows(context.Context, store.BalanceListFilter) (store.BalanceListPage, error) {
	return store.BalanceListPage{}, nil
}

func (s *customHostSource) ListLimits(context.Context, domain.AccountID) (
	node.AccountLimits,
	error,
) {
	return node.AccountLimits{}, nil
}

func (s *customHostSource) ListAudit(context.Context, int) ([]domain.AuditRow, error) {
	return nil, nil
}

func (s *customHostSource) ListAuditFiltered(
	context.Context,
	domain.AuditFilter,
	int,
) ([]domain.AuditRow, error) {
	return nil, nil
}

func (s *customHostSource) CheckOrder(
	context.Context,
	domain.OrderProbe,
) (domain.CheckResult, error) {
	return domain.CheckResult{}, nil
}

func (s *customHostSource) GetOrder(
	context.Context,
	string,
) (domain.OrderDetail, error) {
	return domain.OrderDetail{}, nil
}

func (s *customHostSource) SetMarketDataInstrumentEnabled(
	context.Context,
	string,
	string,
	bool,
) error {
	return nil
}

func (s *customHostSource) CommandEnabled(context.Context, string) (bool, error) {
	return s.enabled, nil
}

func (s *customHostSource) SubmitOrder(
	context.Context,
	domain.Order,
	string,
	domain.MissingAccountPolicy,
) (mcp.SubmitOrderResult, error) {
	return mcp.SubmitOrderResult{}, nil
}

func (s *customHostSource) SubmitDropCopyOrder(
	context.Context, domain.Order, domain.MissingAccountPolicy,
) (mcp.SubmitDropCopyOrderResult, error) {
	return mcp.SubmitDropCopyOrderResult{}, nil
}

func (s *customHostSource) ConfirmExecution(
	context.Context,
	string,
) (domain.Order, mcp.Attestation, error) {
	return domain.Order{}, mcp.Attestation{}, nil
}

func (s *customHostSource) CancelOrder(
	context.Context,
	string,
	string,
	string,
) (domain.Order, mcp.Attestation, error) {
	return domain.Order{}, mcp.Attestation{}, nil
}

func toolContentContains(content []sdkmcp.Content, needle string) bool {
	for _, item := range content {
		text, ok := item.(*sdkmcp.TextContent)
		if ok && strings.Contains(text.Text, needle) {
			return true
		}
	}
	return false
}

type fakeSink struct{}

func (s *fakeSink) Push(marketdata.QuoteUpdate) error { return nil }

type fakeEngine struct {
	sink    marketdata.Sink
	running bool
}

var errUnexpectedOrderChain = errors.New("unexpected order chain call")

func (*fakeEngine) AsyncEngine() *asyncengine.AsyncEngine {
	panic(errUnexpectedOrderChain)
}

func (*fakeEngine) AccountID(domain.AccountID) (param.AccountID, error) {
	return param.AccountID{}, errUnexpectedOrderChain
}

func (*fakeEngine) ExecutionReportModel(
	domain.ExecutionReportInput, domain.OrderDetail,
) (model.ExecutionReport, error) {
	return model.ExecutionReport{}, errUnexpectedOrderChain
}

func (*fakeEngine) SettledExecutionReport(
	domain.ExecutionReportInput,
	param.AccountID,
	pretrade.PostTradeResult,
) (engine.ExecutionReportResult, error) {
	return engine.ExecutionReportResult{}, errUnexpectedOrderChain
}

func (*fakeEngine) AccountAdjustmentModels(
	[]domain.AdjustmentRequest,
) ([]model.AccountAdjustment, error) {
	return nil, errUnexpectedOrderChain
}

func (*fakeEngine) AppliedAccountAdjustmentBatch(
	domain.AccountID,
	[]domain.AdjustmentRequest,
	accountadjustment.BatchResult,
) ([]engine.AdjustmentResult, *domain.AdjustmentOutcomeRejected, error) {
	return nil, nil, errUnexpectedOrderChain
}

func (*fakeEngine) SpotFundsAccountPnlAssignment(
	string,
	domain.PnlHaltReason,
) (asyncengine.SpotFundsAccountPnlAssignment, error) {
	return asyncengine.SpotFundsAccountPnlAssignment{}, errUnexpectedOrderChain
}

func (*fakeEngine) AppliedSpotFundsAccountPnl(
	domain.AccountID,
	string,
	domain.PnlHaltReason,
	configure.PolicyConfigurationResult,
) ([]domain.AccountBlock, error) {
	return nil, errUnexpectedOrderChain
}

func (*fakeEngine) OrderModel(domain.Order, engine.ReviewFlags) (model.Order, error) {
	return model.Order{}, errUnexpectedOrderChain
}

func (*fakeEngine) CheckOrderModel(domain.OrderProbe) (model.Order, error) {
	return model.Order{}, errUnexpectedOrderChain
}

func (*fakeEngine) RejectedOrder(
	domain.Order, []reject.Reject,
) (engine.OrderResult, error) {
	panic(errUnexpectedOrderChain)
}

func (*fakeEngine) ReservedOrder(
	domain.Order, asyncengine.OperationResult,
) (engine.OrderResult, error) {
	return engine.OrderResult{}, errUnexpectedOrderChain
}

func (*fakeEngine) ReservedHeldOrder(domain.Order, asyncengine.OperationResult, engine.HeldReservation) (engine.OrderResult, error) {
	return engine.OrderResult{}, errors.New("fakeEngine: held review rerun is not supported")
}

func (*fakeEngine) ValidateHeldRerun(asyncengine.OperationResult) error {
	return errors.New("fakeEngine: held review rerun is not supported")
}

func (*fakeEngine) ForcedHeldOrder(domain.Order, engine.HeldReservation) (engine.OrderResult, error) {
	return engine.OrderResult{}, errors.New("fakeEngine: held review force is not supported")
}

func (*fakeEngine) PrepareHeldImmediate(domain.Order, engine.HeldReservation) (engine.ImmediatePreparation, error) {
	return engine.ImmediatePreparation{}, errors.New("fakeEngine: held review force is not supported")
}

func (*fakeEngine) AppliedDropCopyOrder(
	domain.Order, asyncengine.DropCopyResult,
) (engine.OrderResult, error) {
	return engine.OrderResult{}, errUnexpectedOrderChain
}

func (*fakeEngine) RejectedImmediate(
	domain.Order, []reject.Reject,
) (engine.ImmediateResult, error) {
	panic(errUnexpectedOrderChain)
}

func (*fakeEngine) PrepareImmediateReservation(
	domain.Order, asyncengine.OperationResult,
) (engine.ImmediatePreparation, error) {
	return engine.ImmediatePreparation{}, errUnexpectedOrderChain
}

func (*fakeEngine) PrepareImmediateDropCopy(
	domain.Order, asyncengine.DropCopyResult,
) (engine.ImmediatePreparation, error) {
	return engine.ImmediatePreparation{}, errUnexpectedOrderChain
}

func (*fakeEngine) SettleImmediate(
	domain.Order, engine.ImmediatePreparation, pretrade.PostTradeResult,
) (engine.ImmediateResult, error) {
	return engine.ImmediateResult{}, errUnexpectedOrderChain
}

func (*fakeEngine) CheckedOrder(
	domain.OrderProbe, asyncengine.OrderCheckResult,
) (domain.CheckResult, error) {
	return domain.CheckResult{}, errUnexpectedOrderChain
}

func (e *fakeEngine) Version() string      { return "fake" }
func (e *fakeEngine) BuildProfile() string { return "test" }
func (e *fakeEngine) Running() bool        { return e.running }

func (e *fakeEngine) ConfigurePolicy(
	context.Context,
	string,
	engine.LimitSet,
) (engine.PolicyConfigurationResult, error) {
	return engine.PolicyConfigurationResult{}, nil
}

func (*fakeEngine) SetSpotFundsLimitMode(context.Context, domain.SpotFundsLimitMode) error {
	return nil
}

func (*fakeEngine) AddAccountResolverEntry(domain.Account) error { return nil }
func (*fakeEngine) AddAssetResolverEntry(domain.Asset) error     { return nil }
func (*fakeEngine) AddGroupResolverEntry(domain.AccountGroup) error {
	return nil
}
func (*fakeEngine) RenameAccountResolverEntry(domain.AccountID, domain.Account) error {
	return nil
}
func (*fakeEngine) RenameAssetResolverEntry(string, domain.Asset) error { return nil }
func (*fakeEngine) RenameGroupResolverEntry(string, domain.AccountGroup) error {
	return nil
}
func (*fakeEngine) RemoveAssetResolverEntry(domain.Asset) error { return nil }
func (*fakeEngine) RemoveGroupResolverEntry(domain.AccountGroup) error {
	return nil
}
func (*fakeEngine) ResolveAsset(string) (param.Asset, error) {
	return param.Asset{}, errUnexpectedOrderChain
}
func (*fakeEngine) ResolveGroup(string) (param.AccountGroupID, error) {
	return param.AccountGroupID{}, errUnexpectedOrderChain
}

func (e *fakeEngine) MarketDataSink() marketdata.Sink { return e.sink }

func (*fakeEngine) AccountingMark(context.Context, domain.AccountID, string, string) (param.Price, bool, error) {
	return param.Price{}, false, nil
}

func (e *fakeEngine) Stop() { e.running = false }

func (*fakeEngine) CloseMarketDataService() {}

func (s *customHostSource) GetTrading(ctx context.Context) (backend.TradingStatus, error) {
	return backend.TradingStatus{}, domain.ErrNotImplemented
}

func (s *customHostSource) CredentialStorage(ctx context.Context) (backend.CredentialStorage, error) {
	return backend.CredentialStorage{}, domain.ErrNotImplemented
}

func (s *customHostSource) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	return domain.TradingConnection{}, domain.ErrNotImplemented
}

func (s *customHostSource) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	return trading.AccountInfo{}, domain.ErrNotImplemented
}

func (s *customHostSource) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, _ domain.MissingAssetPolicy) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error) {
	return backend.TradingSymbolVerification{}, domain.ErrNotImplemented
}

func (s *customHostSource) SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error) {
	return backend.TradingSymbolSearch{}, domain.ErrNotImplemented
}

func (s *customHostSource) PutTradingAccess(ctx context.Context, access domain.TradingAccess) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error) {
	return nil, domain.ErrNotImplemented
}

func (s *customHostSource) SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *customHostSource) SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return backend.VenueSendResult{}, domain.ErrNotImplemented
}

func (s *customHostSource) CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *customHostSource) UpdateAccount(ctx context.Context, oldID domain.AccountID, account domain.Account) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *customHostSource) SetAccountStatus(context.Context, domain.AccountID, domain.AccountStatus) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *customHostSource) DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *customHostSource) UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error) {
	return domain.Asset{}, domain.ErrNotImplemented
}

func (s *customHostSource) DeleteAsset(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) CreateGroup(ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *customHostSource) UpdateGroup(ctx context.Context, oldCode string, group domain.AccountGroup) (domain.AccountGroup, error) {
	return domain.AccountGroup{}, domain.ErrNotImplemented
}

func (s *customHostSource) DeleteGroup(ctx context.Context, code string, force bool) error {
	return domain.ErrNotImplemented
}

func (s *customHostSource) BlockAccount(_ context.Context, id domain.AccountID, reason string) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *customHostSource) SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error) {
	return domain.Account{}, domain.ErrNotImplemented
}

func (s *customHostSource) ApplyExecutionReport(ctx context.Context, in domain.ExecutionReportInput) (engine.ExecutionReportResult, mcp.Attestation, error) {
	return engine.ExecutionReportResult{}, mcp.Attestation{}, domain.ErrNotImplemented
}

func (s *customHostSource) ApplyAdjustment(ctx context.Context, account domain.AccountID, externalID domain.ExternalID, req domain.AdjustmentRequest, missing domain.MissingAccountPolicy, _ domain.MissingAssetPolicy) (domain.AccountAdjustmentRecord, error) {
	return domain.AccountAdjustmentRecord{}, domain.ErrNotImplemented
}

func (s *customHostSource) PutRateLimit(ctx context.Context, limit domain.LimitRate, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitRate, error) {
	return domain.LimitRate{}, domain.ErrNotImplemented
}

func (s *customHostSource) PutOrderSizeLimit(ctx context.Context, limit domain.LimitOrderSize, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitOrderSize, error) {
	return domain.LimitOrderSize{}, domain.ErrNotImplemented
}

func (s *customHostSource) PutPositionLimit(ctx context.Context, limit domain.LimitPosition, write domain.LimitWrite, missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy) (domain.LimitPosition, error) {
	return domain.LimitPosition{}, domain.ErrNotImplemented
}

func (s *customHostSource) PutSpotFundsPnlBoundsLimit(ctx context.Context, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite, missing domain.MissingAccountPolicy) (domain.LimitSpotFundsPnlBounds, error) {
	return domain.LimitSpotFundsPnlBounds{}, domain.ErrNotImplemented
}

func (s *customHostSource) SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error) {
	return domain.SpotFundsLimitModeState{}, domain.ErrNotImplemented
}

func (s *customHostSource) PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error) {
	return domain.LimitSpotFundsLimitMode{}, domain.ErrNotImplemented
}
