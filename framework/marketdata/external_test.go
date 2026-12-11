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
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
)

type testFeed struct {
	address string
	links   []chan QuoteUpdate
}

func (f *testFeed) Open(ctx context.Context, subs []Subscription, report health.DiagnosticReporter) (<-chan QuoteUpdate, error) {
	if f.address != "https://quotes.test" || len(subs) != 1 || subs[0].External != "AAPL" {
		return nil, errors.New("wrong feed address or subscription")
	}
	if len(f.links) == 0 {
		report(health.Diagnostic{Level: health.DiagError, Code: "entitlement", Detail: "Symbol not permitted"})
	}
	link := make(chan QuoteUpdate, 1)
	f.links = append(f.links, link)
	link <- QuoteUpdate{Base: subs[0].Base, Quote: subs[0].Quote, Mark: "185.12", AsOf: time.Now()}
	return link, nil
}
func (*testFeed) ToleratesSilence() bool                                { return true }
func (*testFeed) Diagnose(context.Context) ([]health.Diagnostic, error) { return nil, nil }
func (*testFeed) VerifySymbol(_ context.Context, symbol string) (SymbolVerification, error) {
	return SymbolVerification{Exists: symbol == "AAPL"}, nil
}
func (*testFeed) SearchSymbols(_ context.Context, q SymbolSearchQuery) ([]SymbolMatch, error) {
	return []SymbolMatch{{Symbol: q.Query}}, nil
}

func TestExternalFeedRecoversWithoutRestartingManager(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := testExternalID("upstream")
		source := &testFeed{}
		registry := NewRegistry()
		feed := ExternalFeed{Type: "upstream", Title: "Test feed", VerifiesSymbols: true, SearchesSymbols: true,
			Configure: func(instance domain.MarketDataInstance) (FeedSource, error) {
				var settings struct{ Address string }
				if err := json.Unmarshal([]byte(instance.Credentials), &settings); err != nil || settings.Address == "" {
					return nil, errors.New("feed address required")
				}
				source.address = settings.Address
				return source, nil
			},
		}
		if err := registry.Register(feed.Provider()); err != nil {
			t.Fatal(err)
		}
		instance := domain.MarketDataInstance{ExternalID: id, Provider: feed.Type, Enabled: true}
		if err := registry.Validate(instance); err == nil {
			t.Fatal("missing address accepted")
		}
		instance.Credentials = `{"address":"https://quotes.test"}`
		store := &fakeStore{instances: []domain.MarketDataInstance{instance}, instruments: map[string][]domain.MarketDataInstrument{
			id.String(): {{Instance: id, ExternalSymbol: "AAPL", BaseAsset: "AAPL", QuoteAsset: "USD", Enabled: true}},
		}}
		sink := &fakeSink{}
		m := mustNewManager(t, registry, store, sink, nil)
		if err := m.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer m.Stop()
		synctest.Wait()
		status := m.InstanceStatuses()[id.String()]
		if len(source.links) != 1 || sink.count() != 1 || !status.VerifiesSymbols || !status.SearchesSymbols || len(status.Diagnostics) == 0 || status.Diagnostics[0].Detail != "Symbol not permitted" {
			t.Fatalf("first subscription: %d attempts, %d quotes, %+v", len(source.links), sink.count(), status)
		}
		close(source.links[0])
		synctest.Wait()
		if got := m.InstanceStatuses()[id.String()]; got.State != StateError {
			t.Fatalf("disconnect: %+v", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := m.InstanceStatuses()[id.String()]; got.State != StateOK || got.Error != "" || sink.count() != 2 || len(source.links) != 2 {
			t.Fatalf("reconnect: %d attempts, %d quotes, %+v", len(source.links), sink.count(), got)
		}
		close(source.links[1])
		synctest.Wait()
		m.Stop()
		time.Sleep(2 * time.Second)
		if len(source.links) != 2 {
			t.Fatal("reconnected after shutdown")
		}
	})
}

func TestExternalFeedExposesOnlyDeclaredCatalogueOperations(t *testing.T) {
	for _, verify := range []bool{false, true} {
		for _, search := range []bool{false, true} {
			feed := ExternalFeed{Type: "upstream", VerifiesSymbols: verify, SearchesSymbols: search,
				Configure: func(domain.MarketDataInstance) (FeedSource, error) { return &testFeed{}, nil }}
			registry := NewRegistry()
			if err := registry.Register(feed.Provider()); err != nil {
				t.Fatal(err)
			}
			instance := domain.MarketDataInstance{Provider: feed.Type}
			result, supported, err := registry.VerifySymbol(t.Context(), instance, "AAPL")
			if err != nil || supported != verify || result.Exists != verify {
				t.Fatalf("verification: %+v, %t, %v", result, supported, err)
			}
			rows, supported, err := registry.SearchSymbols(t.Context(), instance, SymbolSearchQuery{Query: "AAPL"})
			if err != nil || supported != search || search && (len(rows) != 1 || rows[0].Symbol != "AAPL") {
				t.Fatalf("search: %+v, %t, %v", rows, supported, err)
			}
			c, err := registry.Build(instance)
			if err != nil {
				t.Fatal(err)
			}
			c.Close()
			if _, ok := c.(Pushable); ok {
				t.Fatal("external feed accepts manual quotes")
			}
		}
	}
}

type failedFeed struct{ testFeed }

func (*failedFeed) Open(context.Context, []Subscription, health.DiagnosticReporter) (<-chan QuoteUpdate, error) {
	return nil, errors.New("authorization failed for abcdef0123")
}
func TestExternalFeedReportsRedactedOpenCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := ExternalFeed{Type: "failed", Configure: func(domain.MarketDataInstance) (FeedSource, error) { return &failedFeed{}, nil }}
		c, err := feed.build(domain.MarketDataInstance{Credentials: `{"token":"abcdef0123"}`})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var diagnostics []health.Diagnostic
		c.(health.DiagnosticReporting).SetDiagnosticReporter(func(d health.Diagnostic) { diagnostics = append(diagnostics, d) })
		_, err = c.Subscribe(t.Context(), []Subscription{{External: "BTCUSD"}})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Detail, "authorization failed for [redacted]") || strings.Contains(diagnostics[0].Detail, "abcdef0123") {
			t.Fatalf("diagnostics: %+v", diagnostics)
		}
	})
}

type disconnectedFeed struct{ testFeed }

func (*disconnectedFeed) Open(_ context.Context, _ []Subscription, report health.DiagnosticReporter) (<-chan QuoteUpdate, error) {
	report(health.Diagnostic{Level: health.DiagError, Code: health.CodeConnectionError, Detail: "feed timed out for abcdef0123"})
	quotes := make(chan QuoteUpdate)
	close(quotes)
	return quotes, nil
}
func TestExternalFeedKeepsDisconnectCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := ExternalFeed{Type: "disconnected", Configure: func(domain.MarketDataInstance) (FeedSource, error) { return &disconnectedFeed{}, nil }}
		c, err := feed.build(domain.MarketDataInstance{Credentials: `{"token":"abcdef0123"}`})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var diagnostics []health.Diagnostic
		c.(health.DiagnosticReporting).SetDiagnosticReporter(func(d health.Diagnostic) { diagnostics = append(diagnostics, d) })
		_, err = c.Subscribe(t.Context(), []Subscription{{External: "BTCUSD"}})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(diagnostics) != 2 || !strings.Contains(diagnostics[1].Detail, "feed timed out for [redacted]") {
			t.Fatalf("diagnostics: %+v", diagnostics)
		}
	})
}
