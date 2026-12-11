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

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-chi/chi/v5"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	fwmarketdata "go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	internalmarketdata "go.openpit.dev/officer/internal/marketdata"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
)

// sampleMarketData builds a non-empty MarketDataStatus snapshot so the happy
// paths can assert the wire envelope carries the providers, instances, and the
// freshness window.
func sampleMarketData() backend.MarketDataStatus {
	return backend.MarketDataStatus{
		Providers: []backend.MarketDataProvider{
			{Type: "binance", Title: "Binance"},
		},
		Instances: []backend.MarketDataInstanceStatus{
			{
				Instance: domain.MarketDataInstance{
					ExternalID:  extID("bn-1"),
					Provider:    "finnhub",
					Label:       "Primary",
					Credentials: `{"token":"secret"}`,
					Enabled:     true,
				},
				State: "ok",
				Instruments: []backend.MarketDataInstrumentStatus{{
					Instrument: domain.MarketDataInstrument{
						Instance: extID("bn-1"), ExternalSymbol: "EURUSD",
						BaseAsset: "EUR", QuoteAsset: "USD", Enabled: true,
					},
					Quote: &domain.MarketDataQuote{
						Mark: "2", Bid: "4", Ask: "8",
					},
					InverseQuote: &domain.MarketDataQuote{
						Mark: "0.5", Bid: "0.125", Ask: "0.25",
					},
					SyntheticInverse: true,
				}},
			},
		},
		FreshnessSeconds: 30,
		RestartRequired:  true,
	}
}

// --- GET /market-data -------------------------------------------------------

func TestListMarketData_OK(t *testing.T) {
	svc := &fakeService{marketData: sampleMarketData()}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/market-data", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	m := bodyMap(t, rec.Result())
	md, ok := m["marketData"].(map[string]any)
	if !ok {
		t.Fatalf("want marketData object, got %v", m["marketData"])
	}
	providers, _ := md["providers"].([]any)
	if len(providers) != 1 {
		t.Fatalf("want 1 provider, got %v", md["providers"])
	}
	instances, _ := md["instances"].([]any)
	if len(instances) != 1 {
		t.Fatalf("want 1 instance, got %v", md["instances"])
	}
	inst := instances[0].(map[string]any)
	if inst["id"] != extID("bn-1").String() || inst["state"] != "ok" {
		t.Fatalf("unexpected instance: %v", inst)
	}
	if _, leaked := inst["externalId"]; leaked {
		t.Fatalf("market-data instance leaked externalId: %v", inst)
	}
	if _, present := inst["credentials"]; present {
		t.Fatalf("market-data instance carries credentials: %v", inst)
	}
	instruments, _ := inst["instruments"].([]any)
	if len(instruments) != 1 {
		t.Fatalf("want 1 instrument, got %v", inst["instruments"])
	}
	instrument := instruments[0].(map[string]any)
	if instrument["instanceId"] != extID("bn-1").String() {
		t.Fatalf("instrument instanceId = %v", instrument["instanceId"])
	}
	if _, leaked := instrument["instanceExternalId"]; leaked {
		t.Fatalf("instrument leaked instanceExternalId: %v", instrument)
	}
	if instrument["syntheticInverse"] != true {
		t.Fatalf("syntheticInverse = %v, want true", instrument["syntheticInverse"])
	}
	inverseQuote, _ := instrument["inverseQuote"].(map[string]any)
	if inverseQuote["mark"] != "0.5" || inverseQuote["bid"] != "0.125" ||
		inverseQuote["ask"] != "0.25" {
		t.Fatalf("inverseQuote = %v", inverseQuote)
	}
	secrets, _ := inst["secrets"].(map[string]any)
	if secrets["token"] != true {
		t.Fatalf("secret state = %v, want token=true", secrets)
	}
	if md["freshnessSeconds"].(float64) != 30 {
		t.Fatalf("want freshnessSeconds=30, got %v", md["freshnessSeconds"])
	}
	if md["restartRequired"] != true {
		t.Fatalf("want restartRequired=true, got %v", md["restartRequired"])
	}
}

func TestListMarketData_ServiceError(t *testing.T) {
	// ListMarketData returns stateErr; a generic error maps to 500/internal.
	svc := &fakeService{stateErr: fmt.Errorf("boom")}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/market-data", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "internal" {
		t.Fatalf("want code=internal, got %v", errObj["code"])
	}
}

// TestMarketDataInstanceDTOSecrets pins the secret markers a market-data
// instance carries on the wire, list and create alike, for every provider
// branch and stored credentials that hold no secret or are not a JSON object.
func TestMarketDataInstanceDTOSecrets(t *testing.T) {
	for _, tc := range []struct {
		name        string
		provider    string
		credentials string
		want        string
	}{
		{"alpaca", domain.MarketDataProviderAlpaca, `{"apiKey":"k","apiSecret":"s"}`, `{"apiKey":true,"apiSecret":true}`},
		{"alpaca-key-only", domain.MarketDataProviderAlpaca, `{"apiKey":"k"}`, `{"apiKey":true,"apiSecret":false}`},
		{"alpaca-blank", domain.MarketDataProviderAlpaca, `{"apiKey":" ","apiSecret":""}`, `null`},
		{"oanda", domain.MarketDataProviderOANDA, `{"token":"t","accountID":"a"}`, `{"token":true}`},
		{"openalgo", domain.MarketDataProviderOpenAlgo, `{"url":"http://localhost:5000","wsUrl":"ws://localhost:8765","apiKey":"fake-key"}`, `{"apiKey":true}`},
		{"openalgo-blank", domain.MarketDataProviderOpenAlgo, `{"apiKey":" "}`, `null`},
		{"openalgo-number", domain.MarketDataProviderOpenAlgo, `{"apiKey":1}`, `null`},
		{"finnhub", domain.MarketDataProviderFinnhub, `{"token":"t"}`, `{"token":true}`},
		{"finnhub-number-token", domain.MarketDataProviderFinnhub, `{"token":1}`, `null`},
		{"ib", domain.MarketDataProviderIB, `{"host":"127.0.0.1","port":4002}`, `null`},
		{"bybit", domain.MarketDataProviderBybit, `{"token":"t"}`, `null`},
		{"empty", domain.MarketDataProviderFinnhub, ``, `null`},
		{"blank", domain.MarketDataProviderFinnhub, "  ", `null`},
		{"empty-object", domain.MarketDataProviderFinnhub, `{}`, `null`},
		{"json-null", domain.MarketDataProviderFinnhub, `null`, ""},
		{"json-string", domain.MarketDataProviderFinnhub, `"t"`, ""},
		{"json-array", domain.MarketDataProviderFinnhub, `["t"]`, ""},
		{"truncated", domain.MarketDataProviderFinnhub, `{"token":`, ""},
		{"trailing-value", domain.MarketDataProviderFinnhub, `{"token":"t"} {}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dto, err := toMarketDataInstanceDTO(backend.MarketDataInstanceStatus{
				Instance: domain.MarketDataInstance{
					ExternalID:  extID("md-1"),
					Provider:    tc.provider,
					Credentials: tc.credentials,
				},
			})
			if tc.want == "" {
				if err == nil {
					t.Fatal("invalid stored credentials must fail the response")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(dto.Secrets)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("secrets = %s, want %s", got, tc.want)
			}
		})
	}
}

// --- POST /market-data/restart ----------------------------------------------

func TestRestartMarketData_OK(t *testing.T) {
	svc := &fakeService{marketData: sampleMarketData()}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/restart", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	// The refreshed snapshot is returned in the same envelope as the other
	// market-data mutations.
	m := bodyMap(t, rec.Result())
	if _, ok := m["marketData"].(map[string]any); !ok {
		t.Fatalf("want marketData object, got %v", m["marketData"])
	}
}

func TestRestartMarketData_ServiceError(t *testing.T) {
	// RestartMarketData returns stateErr; the refresh ListMarketData is never
	// reached and the error maps to 500/internal.
	svc := &fakeService{stateErr: fmt.Errorf("boom")}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/restart", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
}

// --- POST /market-data/instances --------------------------------------------

func TestCreateMarketDataInstance_Created(t *testing.T) {
	created := domain.MarketDataInstance{
		ExternalID: extID("md-created"),
		Provider:   "ib",
		Label:      "Backup",
		Enabled:    true,
	}
	svc := &fakeService{mdCreateResult: created}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(
		`{"provider":"ib","label":"Backup","credentials":"{\"host\":\"127.0.0.1\",\"port\":7496}","enabled":true}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d", rec.Code)
	}
	m := bodyMap(t, rec.Result())
	instance, ok := m["instance"].(map[string]any)
	if !ok {
		t.Fatalf("want instance object, got %v", m["instance"])
	}
	if instance["id"] != created.ExternalID.String() {
		t.Fatalf("want created id, got %v", instance["id"])
	}
	if _, present := instance["credentials"]; present {
		t.Fatalf("created market-data instance carries credentials: %v", instance)
	}
	// The public create request carries no instance id; the backend assigns it.
	want := `create:ib:Backup:{"host":"127.0.0.1","port":7496}:true`
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != want {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestCreateMarketDataInstance_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{bad`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestMarketDataMutationsRequireExplicitValues(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{
			"create missing enabled",
			http.MethodPost,
			"/api/v1/market-data/instances",
			`{"provider":"ib"}`,
		},
		{
			"create null enabled",
			http.MethodPost,
			"/api/v1/market-data/instances",
			`{"provider":"ib","enabled":null}`,
		},
		{
			"instance toggle missing enabled",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/enabled",
			`{}`,
		},
		{
			"instance toggle null enabled",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/enabled",
			`{"enabled":null}`,
		},
		{
			"upsert missing manual price",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/instruments",
			`{"externalSymbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","enabled":true}`,
		},
		{
			"upsert null manual price",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/instruments",
			`{"externalSymbol":"BTCUSDT","baseAsset":"BTC",` +
				`"quoteAsset":"USDT","manualPrice":null,"enabled":true}`,
		},
		{
			"upsert missing enabled",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/instruments",
			`{"externalSymbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","manualPrice":""}`,
		},
		{
			"upsert null enabled",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/instruments",
			`{"externalSymbol":"BTCUSDT","baseAsset":"BTC",` +
				`"quoteAsset":"USDT","manualPrice":"","enabled":null}`,
		},
		{
			"instrument toggle missing enabled",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/instruments/enabled",
			`{"externalSymbol":"BTCUSDT"}`,
		},
		{
			"instrument toggle null enabled",
			http.MethodPut,
			"/api/v1/market-data/instances/bn-1/instruments/enabled",
			`{"externalSymbol":"BTCUSDT","enabled":null}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{}
			r, err := newRouter(svc)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(
				tc.method, tc.path, bytes.NewBufferString(tc.body),
			))
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("want 400, got %d body=%s", rec.Code, rec.Body.String())
			}
			if len(svc.mdCalls) != 0 {
				t.Fatalf("invalid request reached service: %v", svc.mdCalls)
			}
		})
	}
}

func TestCreateMarketDataInstance_ServiceError(t *testing.T) {
	// The backend rejects a malformed instance with ErrInvalid -> 400.
	svc := &fakeService{stateErr: domain.ErrInvalid}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"provider":"binance","enabled":false}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
}

// TestCreateMarketDataInstance_SuppliedExternalID checks an optional supplied id
// is threaded onto the instance entity as-is.
func TestCreateMarketDataInstance_SuppliedExternalID(t *testing.T) {
	supplied := extID("md-supplied")
	svc := &fakeService{marketData: sampleMarketData()}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(fmt.Sprintf(
		`{"id":%q,"provider":"ib","label":"Backup","enabled":false}`,
		supplied.String()))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if svc.mdCreateInstance.ExternalID != supplied {
		t.Errorf("supplied id not threaded: got %s, want %s",
			svc.mdCreateInstance.ExternalID, supplied)
	}
}

// TestCreateMarketDataInstance_AbsentExternalID checks omitting the id leaves the
// backend to generate one (a zero id is passed through).
func TestCreateMarketDataInstance_AbsentExternalID(t *testing.T) {
	svc := &fakeService{marketData: sampleMarketData()}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(
		`{"provider":"ib","label":"Backup","enabled":false}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if !svc.mdCreateInstance.ExternalID.IsZero() {
		t.Errorf("absent id should pass a zero id to the backend, got %s",
			svc.mdCreateInstance.ExternalID)
	}
}

// TestCreateMarketDataInstance_DuplicateConflict checks a duplicate supplied id
// maps to 409 (the backend rejects with domain.ErrAlreadyExists).
func TestCreateMarketDataInstance_DuplicateConflict(t *testing.T) {
	svc := &fakeService{stateErr: domain.ErrAlreadyExists}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(fmt.Sprintf(
		`{"id":%q,"provider":"ib","label":"Backup","enabled":false}`,
		extID("md-dup").String()))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d: %s", rec.Code, rec.Body.String())
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "conflict" {
		t.Errorf("want code=conflict, got %v", errObj["code"])
	}
}

// TestCreateMarketDataInstance_OpaqueExternalID checks a caller-supplied id is
// accepted verbatim without a base64url shape requirement.
func TestCreateMarketDataInstance_OpaqueExternalID(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	supplied := "bad-id"
	body := bytes.NewBufferString(
		`{"id":"` + supplied +
			`","provider":"ib","label":"Backup","enabled":false}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := svc.mdCreateInstance.ExternalID.String(); got != supplied {
		t.Fatalf("id: want %q got %q", supplied, got)
	}
}

// --- PUT /market-data/instances/{id}/settings -------------------------------

func TestUpdateMarketDataInstanceSettings_OK(t *testing.T) {
	svc := &fakeService{marketData: sampleMarketData()}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(
		`{"label":"Primary IB","credentials":"{\"host\":\"127.0.0.1\",\"clientId\":7}"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/ib-1/settings", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	m := bodyMap(t, rec.Result())
	if _, ok := m["marketData"].(map[string]any); !ok {
		t.Fatalf("want marketData object, got %v", m["marketData"])
	}
	want := `settings:ib-1:Primary IB:{"host":"127.0.0.1","clientId":7}`
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != want {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestUpdateMarketDataInstanceSettings_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/ib-1/settings",
		bytes.NewBufferString(`{bad`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestUpdateMarketDataInstanceSettings_NotFound(t *testing.T) {
	svc := &fakeService{stateErr: domain.ErrNotFound}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/missing/settings",
		bytes.NewBufferString(`{"label":"Missing","credentials":"{}"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
}

// --- PUT /market-data/instances/{id}/enabled --------------------------------

func TestSetMarketDataInstanceEnabled_Toggle(t *testing.T) {
	tests := []struct {
		name             string
		body             string
		persistedEnabled bool
	}{
		{"enable", `{"enabled":true}`, true},
		{"disable response uses persisted enabled", `{"enabled":false}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status := sampleMarketData()
			status.Instances[0].Instance.Enabled = tc.persistedEnabled
			id := status.Instances[0].Instance.ExternalID.String()
			svc := &fakeService{marketData: status}
			r, err := newRouter(svc)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
				"/api/v1/market-data/instances/"+id+"/enabled",
				bytes.NewBufferString(tc.body)))
			if rec.Code != http.StatusOK {
				t.Fatalf("want 200, got %d", rec.Code)
			}
			if bodyMap(t, rec.Result())["enabled"] != tc.persistedEnabled {
				t.Fatalf("want persisted enabled=%v body", tc.persistedEnabled)
			}
			want := fmt.Sprintf("instance:%s:%v", id, strings.Contains(tc.body, "true"))
			if len(svc.mdCalls) != 1 || svc.mdCalls[0] != want {
				t.Fatalf("unexpected service calls: %v", svc.mdCalls)
			}
		})
	}
}

func TestSetMarketDataInstanceEnabled_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/bn-1/enabled",
		bytes.NewBufferString(`{bad`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestSetMarketDataInstanceEnabled_NotFound(t *testing.T) {
	// A wrapped ErrNotFound from the service maps to 404/not_found.
	id := extID("bn-x").String()
	svc := &fakeService{
		stateErr: fmt.Errorf("instance %q: %w", id, domain.ErrNotFound),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/"+id+"/enabled",
		bytes.NewBufferString(`{"enabled":true}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "not_found" {
		t.Fatalf("want code=not_found, got %v", errObj["code"])
	}
}

// --- DELETE /market-data/instances/{id} -------------------------------------

func TestDeleteMarketDataInstance_NoContent(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete,
		"/api/v1/market-data/instances/bn-1", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "delete-instance:bn-1" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestDeleteMarketDataInstance_URLEncodedID(t *testing.T) {
	// The {id} path parameter is URL-decoded before reaching the service;
	// %2F decodes to '/'.
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete,
		"/api/v1/market-data/instances/bn%2F1", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "delete-instance:bn/1" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestDeleteMarketDataInstance_NotFound(t *testing.T) {
	svc := &fakeService{
		stateErr: fmt.Errorf("instance %q: %w", "bn-x", domain.ErrNotFound),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete,
		"/api/v1/market-data/instances/bn-x", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
}

// --- PUT /market-data/instances/{id}/instruments ----------------------------

func TestUpsertMarketDataInstrument_OK(t *testing.T) {
	tests := []struct {
		name        string
		manualPrice string
		enabled     bool
	}{
		{"enabled without manual price", "", true},
		{"disabled with manual price", "150", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{marketData: sampleMarketData()}
			r, err := newRouter(svc)
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{
				"externalSymbol": "BTCUSDT",
				"baseAsset":      "BTC",
				"quoteAsset":     "USDT",
				"manualPrice":    tc.manualPrice,
				"enabled":        tc.enabled,
			})
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			instanceID := extID("bn-1")
			r.ServeHTTP(rec, httptest.NewRequest(
				http.MethodPut,
				"/api/v1/market-data/instances/"+
					instanceID.String()+"/instruments?missingAsset=create",
				bytes.NewReader(body),
			))
			if rec.Code != http.StatusOK {
				t.Fatalf("want 200, got %d", rec.Code)
			}
			m := bodyMap(t, rec.Result())
			if _, ok := m["marketData"].(map[string]any); !ok {
				t.Fatalf("want marketData object, got %v", m["marketData"])
			}
			got := svc.mdUpsertInstrument
			if got.Instance != instanceID ||
				got.ExternalSymbol != "BTCUSDT" ||
				got.BaseAsset != "BTC" ||
				got.QuoteAsset != "USDT" ||
				got.ManualPrice != tc.manualPrice ||
				got.Enabled != tc.enabled {
				t.Fatalf("upsert input = %+v", got)
			}
		})
	}
}

func TestUpsertMarketDataInstrument_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/bn-1/instruments",
		bytes.NewBufferString(`{bad`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestUpsertMarketDataInstrument_ServiceError(t *testing.T) {
	// A malformed instrument the backend rejects with ErrInvalid -> 400.
	svc := &fakeService{stateErr: domain.ErrInvalid}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(
		`{"externalSymbol":"BTCUSDT","baseAsset":"BTC",` +
			`"quoteAsset":"USDT","manualPrice":"","enabled":true}`)
	rec := httptest.NewRecorder()
	// A valid external-id path reaches the service so the ErrInvalid the backend
	// returns drives the 400, not the path-parse guard.
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/"+extID("bn-1").String()+"/instruments?missingAsset=create", body))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
}

// --- PUT /market-data/instances/{id}/instruments/enabled --------------------

func TestSetMarketDataInstrumentEnabled_Toggle(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		enabled bool
	}{
		{"enable", `{"externalSymbol":"BTCUSDT","enabled":true}`, true},
		{"disable", `{"externalSymbol":"BTCUSDT","enabled":false}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{}
			r, err := newRouter(svc)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
				"/api/v1/market-data/instances/bn-1/instruments/enabled",
				bytes.NewBufferString(tc.body)))
			if rec.Code != http.StatusOK {
				t.Fatalf("want 200, got %d", rec.Code)
			}
			if bodyMap(t, rec.Result())["enabled"] != tc.enabled {
				t.Fatalf("want enabled=%v body", tc.enabled)
			}
			want := fmt.Sprintf("instrument:bn-1/BTCUSDT:%v", tc.enabled)
			if len(svc.mdCalls) != 1 || svc.mdCalls[0] != want {
				t.Fatalf("unexpected service calls: %v", svc.mdCalls)
			}
		})
	}
}

func TestSetMarketDataInstrumentEnabled_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/bn-1/instruments/enabled",
		bytes.NewBufferString(`{bad`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestSetMarketDataInstrumentEnabled_NotFound(t *testing.T) {
	svc := &fakeService{
		stateErr: fmt.Errorf("instrument %q: %w", "BTCUSDT", domain.ErrNotFound),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/v1/market-data/instances/bn-1/instruments/enabled",
		bytes.NewBufferString(`{"externalSymbol":"BTCUSDT","enabled":true}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
}

// --- DELETE /market-data/instances/{id}/instruments -------------------------

func TestDeleteMarketDataInstrument_NoContent(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete,
		"/api/v1/market-data/instances/bn-1/instruments?externalSymbol=BTCUSDT",
		nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", rec.Code)
	}
	// The external symbol comes off the query string; the id from the path.
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "delete-instrument:bn-1/BTCUSDT" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestDeleteMarketDataInstrument_MissingSymbol(t *testing.T) {
	// A missing externalSymbol query param is passed through as empty; the
	// handler does not pre-validate it, so the service decides. With a nil
	// stateErr the call succeeds with 204 and an empty symbol tag.
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete,
		"/api/v1/market-data/instances/bn-1/instruments", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", rec.Code)
	}
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "delete-instrument:bn-1/" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestDeleteMarketDataInstrument_NotFound(t *testing.T) {
	svc := &fakeService{
		stateErr: fmt.Errorf("instrument %q: %w", "BTCUSDT", domain.ErrNotFound),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete,
		"/api/v1/market-data/instances/bn-1/instruments?externalSymbol=BTCUSDT",
		nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
}

// --- POST /market-data/instances/{id}/verify-symbol -------------------------

func TestVerifyMarketDataSymbol_Exists(t *testing.T) {
	// Happy path with the symbol present: supported=true, exists=true, and no
	// suggestion (omitempty drops the field).
	svc := &fakeService{
		mdVerify: backend.MarketDataSymbolVerification{
			Supported: true, Exists: true, Details: "APPLE INC, Common Stock",
		},
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"externalSymbol":"BTCUSDT"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/verify-symbol", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	v, _ := bodyMap(t, rec.Result())["verification"].(map[string]any)
	if v["supported"] != true || v["exists"] != true {
		t.Fatalf("want supported=true exists=true, got %v", v)
	}
	if _, ok := v["suggestion"]; ok {
		t.Fatalf("want suggestion omitted, got %v", v["suggestion"])
	}
	if v["details"] != "APPLE INC, Common Stock" {
		t.Fatalf("want details, got %v", v["details"])
	}
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "verify-symbol:bn-1/BTCUSDT" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestVerifyMarketDataSymbol_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/verify-symbol",
		bytes.NewBufferString(`{bad`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestVerifyMarketDataSymbol_ServiceError(t *testing.T) {
	// VerifyMarketDataSymbol returns mdVerifyErr; a generic error maps to
	// 500/internal (a provider that cannot verify returns supported=false, not
	// an error, so a real error here is a genuine failure).
	svc := &fakeService{mdVerifyErr: fmt.Errorf("boom")}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"externalSymbol":"BTCUSDT"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/verify-symbol", body))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "internal" {
		t.Fatalf("want code=internal, got %v", errObj["code"])
	}
}

func TestVerifyMarketDataSymbol_Upstream(t *testing.T) {
	// A provider/transport failure wraps domain.ErrUpstream and must map to a
	// 502/upstream with a plain message, not a 500 "unhandled internal error",
	// so the operator gets an actionable reaction instead of a cryptic failure.
	svc := &fakeService{
		mdVerifyErr: fmt.Errorf(
			"%w: verify market-data symbol: finnhub quote: unexpected status 403",
			domain.ErrUpstream,
		),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"externalSymbol":"EUR.WA"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/verify-symbol", body))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("want 502, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "upstream" {
		t.Fatalf("want code=upstream, got %v", errObj["code"])
	}
	msg, _ := errObj["message"].(string)
	if msg != "The provider couldn't complete the request." {
		t.Fatalf("unexpected upstream message: %q", msg)
	}
	if strings.Contains(msg, "403") || strings.Contains(msg, "finnhub") {
		t.Fatalf("message leaks provider jargon: %q", msg)
	}
}

func TestVerifyMarketDataSymbol_NotFound(t *testing.T) {
	// A wrapped ErrNotFound (e.g. unknown instance id) maps to 404/not_found.
	svc := &fakeService{
		mdVerifyErr: fmt.Errorf("instance %q: %w", "bn-x", domain.ErrNotFound),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"externalSymbol":"BTCUSDT"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-x/verify-symbol", body))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "not_found" {
		t.Fatalf("want code=not_found, got %v", errObj["code"])
	}
}

func TestMarketDataSafeSettings_OpenAlgo(t *testing.T) {
	instance := domain.MarketDataInstance{
		Provider:    domain.MarketDataProviderOpenAlgo,
		Credentials: `{"url":"http://localhost:5000","wsUrl":"ws://localhost:8765","apiKey":"fake-key","extra":"private"}`,
	}
	settings := marketDataSafeSettings(instance)
	if len(settings) != 2 || settings["url"] != "http://localhost:5000" ||
		settings["wsUrl"] != "ws://localhost:8765" {
		t.Fatal("OpenAlgo settings must expose only url and wsUrl")
	}
	dto, err := toMarketDataInstanceDTO(backend.MarketDataInstanceStatus{Instance: instance})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(dto)
	if err != nil {
		t.Fatal("could not marshal OpenAlgo instance")
	}
	if strings.Contains(string(encoded), "fake-key") || strings.Contains(string(encoded), "private") {
		t.Fatal("OpenAlgo instance exposed a secret")
	}
}

func TestMarketDataSafeSettings_IBExposesContracts(t *testing.T) {
	// Per-instrument IB contract overrides carry no secrets, so contracts are
	// exposed verbatim through the safe settings. The user-facing contractDefaults
	// is no longer a setting and is never surfaced even if present in credentials.
	instance := domain.MarketDataInstance{
		Provider: domain.MarketDataProviderIB,
		Credentials: `{
			"host": "127.0.0.1",
			"clientId": 7,
			"contractDefaults": {"secType": "STK", "exchange": "SMART"},
			"contracts": {"AAPL": {"secType": "STK", "primaryExchange": "NASDAQ"}}
		}`,
	}
	settings := marketDataSafeSettings(instance)
	if _, ok := settings["contractDefaults"]; ok {
		t.Fatalf("contractDefaults present, want absent: %v", settings["contractDefaults"])
	}
	contracts, ok := settings["contracts"].(map[string]any)
	if !ok {
		t.Fatalf("contracts = %v", settings["contracts"])
	}
	aapl, ok := contracts["AAPL"].(map[string]any)
	if !ok || aapl["secType"] != "STK" || aapl["primaryExchange"] != "NASDAQ" {
		t.Fatalf("contracts[AAPL] = %v", contracts["AAPL"])
	}
}

func TestMarketDataSafeSettings_IBOmitsAbsentContracts(t *testing.T) {
	// With no contract overrides stored, the contracts key is absent
	// (copyObjectSetting only copies non-empty maps).
	instance := domain.MarketDataInstance{
		Provider:    domain.MarketDataProviderIB,
		Credentials: `{"host": "127.0.0.1", "clientId": 7}`,
	}
	settings := marketDataSafeSettings(instance)
	if _, ok := settings["contracts"]; ok {
		t.Fatalf("contracts present, want absent: %v", settings)
	}
}

// --- POST /market-data/instances/{id}/search-symbols ------------------------

func TestSearchMarketDataSymbols_OK(t *testing.T) {
	// Happy path: supported=true with one resolved contract; the secType/exchange/
	// currency criteria reach the service and the match round-trips through the
	// DTO with its contract specifics.
	svc := &fakeService{
		mdSearch: backend.MarketDataSymbolSearch{
			Supported: true,
			Matches: []backend.MarketDataSymbolMatch{{
				Symbol:       "BTC",
				Name:         "Bitcoin",
				BaseAsset:    "BTC",
				QuoteAsset:   "USD",
				SecType:      "CRYPTO",
				Exchange:     "PAXOS",
				Currency:     "USD",
				ConID:        "12345",
				LocalSymbol:  "BTC.USD",
				TradingClass: "BTC",
			}},
		},
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(
		`{"query":"BTC","secType":"CRYPTO","exchange":"PAXOS","currency":"USD"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/search-symbols", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	out := bodyMap(t, rec.Result())
	if out["supported"] != true {
		t.Fatalf("want supported=true, got %v", out["supported"])
	}
	matches, _ := out["matches"].([]any)
	if len(matches) != 1 {
		t.Fatalf("want 1 match, got %v", out["matches"])
	}
	match, _ := matches[0].(map[string]any)
	if match["symbol"] != "BTC" || match["secType"] != "CRYPTO" ||
		match["exchange"] != "PAXOS" || match["currency"] != "USD" ||
		match["localSymbol"] != "BTC.USD" ||
		match["baseAsset"] != "BTC" || match["quoteAsset"] != "USD" {
		t.Fatalf("unexpected match: %v", match)
	}
	if svc.mdSearchInput.SecType != "CRYPTO" ||
		svc.mdSearchInput.Exchange != "PAXOS" ||
		svc.mdSearchInput.Currency != "USD" {
		t.Fatalf("decoded search input = %+v", svc.mdSearchInput)
	}
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "search-symbols:bn-1/BTC" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

func TestSearchMarketDataSymbols_InvalidJSON(t *testing.T) {
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/search-symbols",
		bytes.NewBufferString(`{bad`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid JSON must not reach service: %v", svc.mdCalls)
	}
}

func TestSearchMarketDataSymbols_EmptyQuery(t *testing.T) {
	// An empty (whitespace-only) query is a validation error and never reaches
	// the service.
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"query":"   ","secType":"STK"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/search-symbols", body))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("empty query must not reach service: %v", svc.mdCalls)
	}
}

func TestSearchMarketDataSymbols_ServiceError(t *testing.T) {
	// A generic service error (e.g. TWS unreachable) maps to 500/internal.
	svc := &fakeService{mdSearchErr: fmt.Errorf("boom")}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"query":"AAPL"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/search-symbols", body))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "internal" {
		t.Fatalf("want code=internal, got %v", errObj["code"])
	}
}

func TestSearchMarketDataSymbols_NotFound(t *testing.T) {
	// A wrapped ErrNotFound (unknown instance id) maps to 404/not_found.
	svc := &fakeService{
		mdSearchErr: fmt.Errorf("instance %q: %w", "bn-x", domain.ErrNotFound),
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"query":"AAPL"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-x/search-symbols", body))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "not_found" {
		t.Fatalf("want code=not_found, got %v", errObj["code"])
	}
}

func TestSearchMarketDataSymbols_InvalidStrike(t *testing.T) {
	// A malformed client-supplied strike is a pure input error: the boundary
	// rejects it as 400/validation and the request never reaches the service, so
	// it cannot be mislabelled as a 502 upstream/provider failure.
	svc := &fakeService{}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"query":"AAPL","secType":"OPT","strike":"abc"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/search-symbols", body))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
	if errObj["code"] != "validation" {
		t.Fatalf("want code=validation, got %v", errObj["code"])
	}
	msg, _ := errObj["message"].(string)
	if !strings.Contains(msg, "strike") {
		t.Fatalf("message should name the offending field: %q", msg)
	}
	if len(svc.mdCalls) != 0 {
		t.Fatalf("invalid strike must not reach service: %v", svc.mdCalls)
	}
}

func TestSearchMarketDataSymbols_NonFiniteStrike(t *testing.T) {
	// A non-finite strike (e.g. "NaN", "Inf") is also a client input error and
	// must map to 400, never reaching the service or surfacing as upstream.
	for _, strike := range []string{"NaN", "Inf"} {
		svc := &fakeService{}
		r, err := newRouter(svc)
		if err != nil {
			t.Fatal(err)
		}
		body := bytes.NewBufferString(
			fmt.Sprintf(`{"query":"AAPL","secType":"OPT","strike":%q}`, strike))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
			"/api/v1/market-data/instances/bn-1/search-symbols", body))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("strike %q: want 400, got %d", strike, rec.Code)
		}
		errObj, _ := bodyMap(t, rec.Result())["error"].(map[string]any)
		if errObj["code"] != "validation" {
			t.Fatalf("strike %q: want code=validation, got %v", strike, errObj["code"])
		}
		if len(svc.mdCalls) != 0 {
			t.Fatalf("strike %q must not reach service: %v", strike, svc.mdCalls)
		}
	}
}

func TestSearchMarketDataSymbols_ValidStrike(t *testing.T) {
	// A well-formed decimal strike is a legitimate criterion: it passes the
	// boundary check, reaches the service, and round-trips on the search input.
	svc := &fakeService{
		mdSearch: backend.MarketDataSymbolSearch{Supported: true},
	}
	r, err := newRouter(svc)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(
		`{"query":"AAPL","secType":"OPT","right":"C","strike":"185.5"}`)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/v1/market-data/instances/bn-1/search-symbols", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if svc.mdSearchInput.Strike != "185.5" {
		t.Fatalf("decoded strike = %q, want 185.5", svc.mdSearchInput.Strike)
	}
	if len(svc.mdCalls) != 1 || svc.mdCalls[0] != "search-symbols:bn-1/AAPL" {
		t.Fatalf("unexpected service calls: %v", svc.mdCalls)
	}
}

type storedSettingsNode struct {
	node.Node
	instance domain.MarketDataInstance
}

func (n *storedSettingsNode) GetMarketDataInstance(context.Context, domain.ExternalID) (domain.MarketDataInstance, bool, error) {
	return n.instance, true, nil
}
func (n *storedSettingsNode) ListMarketDataInstances(context.Context) ([]domain.MarketDataInstance, error) {
	return []domain.MarketDataInstance{n.instance}, nil
}
func (n *storedSettingsNode) UpdateMarketDataInstanceSettings(_ context.Context, _ node.MutationKey, _ domain.ExternalID, label, credentials string, _ domain.Caller) error {
	n.instance.Label = label
	n.instance.Credentials = credentials
	return nil
}

type storedSettingsService struct {
	*fakeService
	service *backend.Service
}

func (s *storedSettingsService) UpdateMarketDataInstanceSettings(ctx context.Context, id, label, credentials string) error {
	return s.service.UpdateMarketDataInstanceSettings(ctx, id, label, credentials)
}
func TestUpdateMarketDataStoredCaseVariantThroughAPI(t *testing.T) {
	id, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	n := &storedSettingsNode{instance: domain.MarketDataInstance{ExternalID: id, Provider: domain.MarketDataProviderIB, Label: "IB", Credentials: `{"clientID":7,"unknown":true}`}}
	registry := fwmarketdata.NewRegistry()
	if err := registry.Register(internalmarketdata.IBProvider()); err != nil {
		t.Fatal(err)
	}
	service, err := backend.New(n, nil, nil, engine.LockSettlementPrice, backend.WithMarketDataRegistry(registry))
	if err != nil {
		t.Fatal(err)
	}
	svc := &storedSettingsService{fakeService: &fakeService{marketData: sampleMarketData()}, service: service}
	for _, tc := range []struct {
		settings string
		status   int
	}{{`{"host":"localhost"}`, 200}, {`{"clientId":9}`, 200}, {`{"clientID":10}`, 200}} {
		payload, err := json.Marshal(map[string]string{"label": "IB", "credentials": tc.settings})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader(payload))
		req = req.WithContext(auth.ContextWithCaller(req.Context(), domain.Caller{Principal: domain.PrincipalOperator, Source: domain.SourceAPI}))
		// The router supplies the path value before the handler runs.
		route := chi.NewRouteContext()
		route.URLParams.Add("id", id.String())
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, route))
		response := httptest.NewRecorder()
		handleUpdateMarketDataInstanceSettings(svc)(response, req)
		if response.Code != tc.status {
			t.Fatalf("settings %s: %d %s", tc.settings, response.Code, response.Body.String())
		}
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(n.instance.Credentials), &stored); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored["clientId"]; ok || stored["clientID"] != float64(10) {
		t.Fatalf("stored settings: %v", stored)
	}
}

func TestUpdateFinnhubStoredTokenThroughAPI(t *testing.T) {
	id, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	n := &storedSettingsNode{instance: domain.MarketDataInstance{ExternalID: id, Provider: domain.MarketDataProviderFinnhub, Label: "Finnhub", Credentials: `{"Token":"old"}`}}
	registry := fwmarketdata.NewRegistry()
	if err := registry.Register(internalmarketdata.FinnhubProvider()); err != nil {
		t.Fatal(err)
	}
	service, err := backend.New(n, nil, nil, engine.LockSettlementPrice, backend.WithMarketDataRegistry(registry))
	if err != nil {
		t.Fatal(err)
	}
	svc := &storedSettingsService{fakeService: &fakeService{}, service: service}
	req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"label":"Finnhub","credentials":"{\"token\":\"new\"}"}`))
	req = req.WithContext(auth.ContextWithCaller(req.Context(), domain.Caller{Principal: domain.PrincipalOperator, Source: domain.SourceAPI}))
	route := chi.NewRouteContext()
	route.URLParams.Add("id", id.String())
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, route))
	response := httptest.NewRecorder()
	handleUpdateMarketDataInstanceSettings(svc)(response, req)
	if response.Code != 200 || n.instance.Credentials != `{"Token":"new"}` {
		t.Fatalf("response=%d %s stored=%s", response.Code, response.Body.String(), n.instance.Credentials)
	}
}
