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

package marketdata

import (
	"reflect"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fwmarketdata "go.openpit.dev/officer/framework/marketdata"
)

func TestFirstPartyCredentialParsersRejectUnknownFields(t *testing.T) {
	t.Parallel()
	for _, provider := range FirstPartyProviders() {
		t.Run(provider.Type, func(t *testing.T) {
			var settings string
			switch provider.Type {
			case domain.MarketDataProviderIB:
				settings = `"port":4002`
			case domain.MarketDataProviderBybit:
				settings = `"category":"linear"`
			case domain.MarketDataProviderOANDA:
				settings = `"token":"secret-value","accountID":"demo"`
			case domain.MarketDataProviderFinnhub:
				settings = `"token":"secret-value"`
			case domain.MarketDataProviderAlpaca:
				settings = `"apiKey":"test","apiSecret":"secret-value"`
			case domain.MarketDataProviderOpenAlgo:
				settings = `"apiKey":"secret-value","url":"https://example.com","wsUrl":"wss://example.com"`
			case domain.MarketDataProviderBinance, domain.MarketDataProviderKraken,
				domain.MarketDataProviderCoinbase, domain.MarketDataProviderOKX,
				domain.MarketDataProviderBitget, domain.MarketDataProviderBYO, domain.MarketDataProviderMock:
				return // These connectors do not parse credentials.
			default:
				t.Fatalf("classify the credential contract of %s", provider.Type)
			}
			instance := domain.MarketDataInstance{Provider: provider.Type, ExternalID: "feed"}
			registry := firstPartyRegistry(t)
			instance.Credentials = "{" + settings + "}"
			if err := registry.Validate(instance); err != nil {
				t.Fatalf("valid credential fixture: %v", err)
			}
			instance.Credentials = "{" + settings + `,"typo":"secret-value"}`
			if provider.ValidateSettings != nil {
				if err := provider.ValidateSettings(instance.Credentials); err == nil || strings.Contains(err.Error(), "secret-value") {
					t.Fatalf("expected request rejection without a credential value, got %v", err)
				}
				if err := registry.Validate(instance); err != nil {
					t.Fatalf("stored settings rejected: %v", err)
				}
			} else if err := registry.Validate(instance); err == nil || strings.Contains(err.Error(), "secret-value") {
				t.Fatalf("expected rejection without a credential value, got %v", err)
			}
		})
	}
}

func TestFirstPartyRegistryOrderTitlesAndCapabilities(t *testing.T) {
	t.Parallel()

	registry := firstPartyRegistry(t)
	want := []struct {
		typ      string
		title    string
		verifies bool
		searches bool
	}{
		{domain.MarketDataProviderIB, "Interactive Brokers", false, true},
		{domain.MarketDataProviderBinance, "Binance", true, true},
		{domain.MarketDataProviderKraken, "Kraken", true, true},
		{domain.MarketDataProviderCoinbase, "Coinbase", true, true},
		{domain.MarketDataProviderAlpaca, "Alpaca", true, false},
		{domain.MarketDataProviderOKX, "OKX", true, true},
		{domain.MarketDataProviderBitget, "Bitget", true, true},
		{domain.MarketDataProviderBybit, "Bybit", true, true},
		{domain.MarketDataProviderOANDA, "OANDA", false, false},
		{domain.MarketDataProviderFinnhub, "Finnhub", true, true},
		{domain.MarketDataProviderOpenAlgo, "OpenAlgo", true, true},
		{domain.MarketDataProviderBYO, "BYO", false, false},
		{domain.MarketDataProviderMock, "Mock", false, false},
	}
	got := registry.List()
	if len(got) != len(want) {
		t.Fatalf("providers = %d, want %d: %+v", len(got), len(want), got)
	}
	for i, wantProvider := range want {
		gotProvider := got[i]
		if gotProvider.Type != wantProvider.typ || gotProvider.Title != wantProvider.title {
			t.Fatalf("provider[%d] = %s/%s, want %s/%s",
				i, gotProvider.Type, gotProvider.Title,
				wantProvider.typ, wantProvider.title)
		}
		if registry.VerifiesSymbols(wantProvider.typ) != wantProvider.verifies {
			t.Fatalf("VerifiesSymbols(%s) = %v, want %v",
				wantProvider.typ, registry.VerifiesSymbols(wantProvider.typ),
				wantProvider.verifies)
		}
		if registry.SearchesSymbols(wantProvider.typ) != wantProvider.searches {
			t.Fatalf("SearchesSymbols(%s) = %v, want %v",
				wantProvider.typ, registry.SearchesSymbols(wantProvider.typ),
				wantProvider.searches)
		}
		if title, ok := registry.Title(wantProvider.typ); !ok || title != wantProvider.title {
			t.Fatalf("Title(%s) = %q/%v, want %q/true",
				wantProvider.typ, title, ok, wantProvider.title)
		}
		if !registry.Known(wantProvider.typ) {
			t.Fatalf("Known(%s) = false", wantProvider.typ)
		}
	}
	if registry.Known("nope") || registry.VerifiesSymbols("nope") ||
		registry.SearchesSymbols("nope") {
		t.Fatalf("unknown provider reported known/capable")
	}
}

func TestFirstPartyRegistryBuildsFirstPartyConnectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		instance domain.MarketDataInstance
		wantType any
	}{
		{
			name:     "ib",
			instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderIB, Credentials: `{"clientId":109}`},
			wantType: (*ibConnector)(nil),
		},
		{name: "binance", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderBinance}, wantType: (*binanceConnector)(nil)},
		{name: "kraken", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderKraken}, wantType: (*krakenConnector)(nil)},
		{name: "coinbase", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderCoinbase}, wantType: (*coinbaseConnector)(nil)},
		{
			name:     "alpaca",
			instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderAlpaca, Credentials: `{"apiKey":"key","apiSecret":"secret"}`},
			wantType: (*alpacaConnector)(nil),
		},
		{name: "okx", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderOKX}, wantType: (*okxConnector)(nil)},
		{
			name:     "bybit",
			instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderBybit, Credentials: `{"category":"linear"}`},
			wantType: (*bybitConnector)(nil),
		},
		{
			name:     "oanda",
			instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderOANDA, Credentials: `{"token":"token","accountID":"account","environment":"practice"}`},
			wantType: (*oandaConnector)(nil),
		},
		{
			name:     "finnhub",
			instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderFinnhub, Credentials: `{"token":"token"}`},
			wantType: (*finnhubConnector)(nil),
		},
		{name: "openalgo", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderOpenAlgo, Credentials: `{"url":"http://localhost:5000","wsUrl":"ws://localhost:8765","apiKey":"fake-key"}`}, wantType: (*openAlgoConnector)(nil)},
		{name: "byo", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderBYO}, wantType: (*byoConnector)(nil)},
		{name: "mock", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderMock}, wantType: (*mockConnector)(nil)},
	}
	registry := firstPartyRegistry(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.instance.ExternalID = testProviderExternalID(tt.name + "-1")
			connector, err := registry.Build(tt.instance)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			defer connector.Close()
			if reflect.TypeOf(connector) != reflect.TypeOf(tt.wantType) {
				t.Fatalf("connector type = %T, want %T", connector, tt.wantType)
			}
		})
	}
}

func TestFirstPartyRegistryCapabilitiesMatchConnectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		instance domain.MarketDataInstance
	}{
		{name: "ib", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderIB, Credentials: `{"clientId":109}`}},
		{name: "binance", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderBinance}},
		{name: "kraken", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderKraken}},
		{name: "coinbase", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderCoinbase}},
		{name: "alpaca", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderAlpaca, Credentials: `{"apiKey":"key","apiSecret":"secret"}`}},
		{name: "okx", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderOKX}},
		{name: "bybit", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderBybit, Credentials: `{"category":"linear"}`}},
		{name: "oanda", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderOANDA, Credentials: `{"token":"token","accountID":"account","environment":"practice"}`}},
		{name: "finnhub", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderFinnhub, Credentials: `{"token":"token"}`}},
		{name: "openalgo", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderOpenAlgo, Credentials: `{"url":"http://localhost:5000","wsUrl":"ws://localhost:8765","apiKey":"fake-key"}`}},
		{name: "byo", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderBYO}},
		{name: "mock", instance: domain.MarketDataInstance{Provider: domain.MarketDataProviderMock}},
	}
	registry := firstPartyRegistry(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.instance.ExternalID = testProviderExternalID(tt.name + "-1")
			provider, ok := registry.Lookup(tt.instance.Provider)
			if !ok {
				t.Fatalf("Lookup(%s) = false", tt.instance.Provider)
			}
			connector, err := registry.Build(tt.instance)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			defer connector.Close()

			_, verifies := connector.(fwmarketdata.SymbolVerifier)
			if provider.VerifiesSymbols != verifies {
				t.Fatalf("%s VerifiesSymbols = %v, connector implements = %v",
					provider.Type, provider.VerifiesSymbols, verifies)
			}
			_, searches := connector.(fwmarketdata.SymbolSearcher)
			if provider.SearchesSymbols != searches {
				t.Fatalf("%s SearchesSymbols = %v, connector implements = %v",
					provider.Type, provider.SearchesSymbols, searches)
			}
		})
	}
}

func testProviderExternalID(label string) domain.ExternalID {
	return domain.ExternalID(label)
}

// firstPartyRegistry registers the first-party providers in the order the
// default composition registers them.
func firstPartyRegistry(t *testing.T) *fwmarketdata.Registry {
	t.Helper()
	registry := fwmarketdata.NewRegistry()
	for _, provider := range FirstPartyProviders() {
		if err := registry.Register(provider); err != nil {
			t.Fatalf("register provider %s: %v", provider.Type, err)
		}
	}
	return registry
}

func TestSettingNamesRejectCaseDuplicates(t *testing.T) {
	for _, tc := range []struct{ provider, raw string }{
		{domain.MarketDataProviderOANDA, `{"token":"secret","accountID":"a","accountId":"b"}`},
		{domain.MarketDataProviderIB, `{"contracts":{"BTC":{"symbol":"a","Symbol":"b"}}}`},
	} {
		for _, p := range FirstPartyProviders() {
			if p.Type != tc.provider {
				continue
			}
			if err := p.ValidateSettings(tc.raw); err == nil {
				t.Fatalf("accepted %s", tc.raw)
			}
			if err := firstPartyRegistry(t).Validate(domain.MarketDataInstance{Provider: tc.provider, ExternalID: "feed", Credentials: tc.raw}); err != nil {
				t.Fatalf("stored settings rejected: %v", err)
			}
		}
	}
	if err := IBProvider().ValidateSettings(`{"contracts":{"spy":{"symbol":"a"},"SPY":{"symbol":"b"}}}`); err != nil {
		t.Fatalf("symbols that differ by case refused: %v", err)
	}
	var settings oandaSettings
	if err := decodeProviderSettings(`{"token":"secret","accountID":"a","accountId":"b"}`, &settings); err != nil {
		t.Fatal(err)
	}
}
