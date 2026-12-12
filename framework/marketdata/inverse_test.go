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
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/polltest"
)

func TestInvertQuoteUsesMarketConvention(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, time.July, 17, 10, 30, 0, 0, time.UTC)
	got, ok := InvertQuote(QuoteUpdate{
		AsOf: asOf, Base: testMarketDataAssetID("EUR"), Quote: testMarketDataAssetID("USD"), Mark: "2", Bid: "4", Ask: "8",
	})
	if !ok {
		t.Fatal("InvertQuote ok = false, want true")
	}
	want := QuoteUpdate{
		AsOf: asOf, Base: testMarketDataAssetID("USD"), Quote: testMarketDataAssetID("EUR"), Mark: "0.5", Bid: "0.125", Ask: "0.25",
	}
	if got != want {
		t.Fatalf("InvertQuote = %+v, want %+v", got, want)
	}
}

func TestInvertQuoteOmitsMissingZeroAndInvalidFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		update QuoteUpdate
		want   QuoteUpdate
		ok     bool
	}{
		{
			name:   "bid becomes ask",
			update: QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Bid: "5"},
			want:   QuoteUpdate{Base: testMarketDataAssetID("B"), Quote: testMarketDataAssetID("A"), Ask: "0.2"},
			ok:     true,
		},
		{
			name:   "ask becomes bid",
			update: QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Ask: "4"},
			want:   QuoteUpdate{Base: testMarketDataAssetID("B"), Quote: testMarketDataAssetID("A"), Bid: "0.25"},
			ok:     true,
		},
		{
			name:   "zero and invalid skipped beside valid field",
			update: QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Mark: "0", Bid: "bad", Ask: "10"},
			want:   QuoteUpdate{Base: testMarketDataAssetID("B"), Quote: testMarketDataAssetID("A"), Bid: "0.1"},
			ok:     true,
		},
		{
			name:   "no invertible fields",
			update: QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Mark: "0", Bid: "bad"},
			want:   QuoteUpdate{Base: testMarketDataAssetID("B"), Quote: testMarketDataAssetID("A")},
			ok:     false,
		},
		{
			name:   "negative prices are not invertible",
			update: QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Mark: "-2"},
			want:   QuoteUpdate{Base: testMarketDataAssetID("B"), Quote: testMarketDataAssetID("A")},
			ok:     false,
		},
		{
			name:   "empty quote",
			update: QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B")},
			want:   QuoteUpdate{Base: testMarketDataAssetID("B"), Quote: testMarketDataAssetID("A")},
			ok:     false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := InvertQuote(tt.update)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("InvertQuote = (%+v, %v), want (%+v, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestInvertQuotePreservesHugePriceReciprocal(t *testing.T) {
	t.Parallel()
	got, ok := InvertQuote(QuoteUpdate{
		Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Mark: "100000000000000000",
	})
	if !ok {
		t.Fatal("InvertQuote ok = false, want a representable reciprocal")
	}
	if got.Mark != "0.00000000000000001" {
		t.Fatalf("inverted mark = %q, want exact non-zero reciprocal", got.Mark)
	}
}

func TestSubscriptionsForSwapsAssetIDsForInversePair(t *testing.T) {
	t.Parallel()
	original := testMarketDataInstrumentWithAssetIDs(domain.MarketDataInstrument{
		ExternalSymbol: "EURUSD",
		BaseAsset:      "EUR",
		QuoteAsset:     "USD",
	})
	inverse := testMarketDataInstrumentWithAssetIDs(domain.MarketDataInstrument{
		ExternalSymbol: "USDEUR",
		BaseAsset:      original.QuoteAsset,
		QuoteAsset:     original.BaseAsset,
		BaseAssetID:    original.QuoteAssetID,
		QuoteAssetID:   original.BaseAssetID,
	})

	subs := subscriptionsFor([]domain.MarketDataInstrument{original, inverse}, nil)
	if len(subs) != 2 {
		t.Fatalf("subscription count = %d, want 2", len(subs))
	}
	if got := subs[1]; got.Base != subs[0].Quote ||
		got.Quote != subs[0].Base {
		t.Fatalf("inverse subscription = %+v, original = %+v", got, subs[0])
	}
}

func startSyntheticManager(t *testing.T, symbols ...string) (*Manager, *fakeConnector, *fakeSink, domain.ExternalID) {
	t.Helper()
	instanceID := testExternalID("mock-1")
	instance := domain.MarketDataInstance{
		ExternalID: instanceID, Provider: "mock", Enabled: true,
	}
	var instruments []domain.MarketDataInstrument
	for _, symbol := range symbols {
		instruments = append(instruments, domain.MarketDataInstrument{
			Instance: instanceID, ExternalSymbol: symbol,
			BaseAsset: "EUR", QuoteAsset: "USD", Enabled: true,
		})
	}
	connector := newFakeConnector()
	registry := NewRegistry()
	if err := registry.Register(Provider{
		Type: "mock",
		Build: func(domain.MarketDataInstance) (Connector, error) {
			return connector, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	store := &fakeStore{
		instances:             []domain.MarketDataInstance{instance},
		instruments:           map[string][]domain.MarketDataInstrument{instanceID.String(): instruments},
		configuredInstances:   []domain.MarketDataInstance{instance},
		configuredInstruments: map[string][]domain.MarketDataInstrument{instanceID.String(): instruments},
	}
	sink := &fakeSink{}
	manager := mustNewManager(t, registry, store, sink, nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(manager.Stop)
	return manager, connector, sink, instanceID
}

type resumedConnector struct {
	*fakeConnector
	priced []string
}

func (c *resumedConnector) RestorePricedSymbol(symbol string) {
	c.priced = append(c.priced, symbol)
}

func TestManagerWithdrawsDirectAndSyntheticPrices(t *testing.T) {
	for _, owner := range []string{"X", "Y"} {
		t.Run(owner, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				manager, connector, sink, id := startSyntheticManager(t, "X", "Y")
				subs := manager.AppliedConfig()[id.String()].Subscriptions
				first, last := subs[0], subs[1]
				if first.External == owner {
					first, last = last, first
				}
				mustPush(t, connector, first.BindQuote(QuoteUpdate{Mark: "2"}))
				mustPush(t, connector, last.BindQuote(QuoteUpdate{Bid: "4"}))
				mustPush(t, connector, first.BindQuote(QuoteUpdate{AsOf: time.Unix(1, 0)}))
				synctest.Wait()
				if got := sink.snapshot(); len(got) != 4 || got[2].Bid != "4" || got[3].Ask != "0.25" {
					t.Fatalf("non-owner withdrew the price: %+v", got)
				}
				if got := manager.QuoteSnapshots(); len(got) != 1 || got[0].ExternalSymbol != owner || got[0].Bid != "4" {
					t.Fatalf("want one snapshot for %s, got %+v", owner, got)
				}
				checkWithdrawal(t, manager, connector, sink, last)

				mustPush(t, connector, last.BindQuote(QuoteUpdate{Ask: "5"}))
				synctest.Wait()
				// A rejected replacement must not move ownership before restart.
				attempts := sink.attemptCount()
				sink.pushErr = errors.New("replacement rejected")
				mustPush(t, connector, first.BindQuote(QuoteUpdate{Mark: "6"}))
				synctest.Wait()
				sink.pushErr = nil
				if sink.attemptCount() != attempts+1 {
					t.Fatal("expected one attempt to replace the price")
				}
				resumed := restartSyntheticManager(t, manager)
				if len(resumed.priced) != 1 || resumed.priced[0] != owner {
					t.Fatalf("retained priced symbols = %v, want only %s", resumed.priced, owner)
				}
				mustPush(t, resumed, first.BindQuote(QuoteUpdate{AsOf: time.Unix(2, 0)}))
				synctest.Wait()
				if got := sink.count(); got != 8 {
					t.Fatalf("non-owner withdrew after restart: %d pushes", got)
				}
				checkWithdrawal(t, manager, resumed, sink, last)
			})
		})
	}
}

func checkWithdrawal(t *testing.T, manager *Manager, connector Pushable, sink *fakeSink, owner Subscription) {
	t.Helper()
	before := sink.count()
	blank := owner.BindQuote(QuoteUpdate{AsOf: time.Unix(3, 0).UTC()})
	mustPush(t, connector, blank)
	synctest.Wait()
	reverse := QuoteUpdate{Base: owner.Quote, Quote: owner.Base, AsOf: blank.AsOf}
	if got := sink.snapshot()[before:]; len(got) != 2 || got[0] != blank || got[1] != reverse {
		t.Fatalf("withdrawal updates = %+v", got)
	}
	got := manager.QuoteSnapshots()
	if len(got) != 1 || got[0].ExternalSymbol != owner.External || got[0].AsOf != blank.AsOf ||
		got[0].Mark != "" || got[0].Bid != "" || got[0].Ask != "" {
		t.Fatalf("snapshots after withdrawal = %+v", got)
	}
}

func restartSyntheticManager(t *testing.T, manager *Manager) *resumedConnector {
	t.Helper()
	resumed := &resumedConnector{fakeConnector: newFakeConnector()}
	if err := manager.Registry().Register(Provider{
		Type:  "mock",
		Build: func(domain.MarketDataInstance) (Connector, error) { return resumed, nil },
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Restart(); err != nil {
		t.Fatal(err)
	}
	return resumed
}

func TestManagerDeliversOriginalAndSyntheticAndStoresOnlyOriginal(t *testing.T) {
	t.Parallel()
	manager, connector, sink, instanceID := startSyntheticManager(t, "EURUSD")

	mustPush(t, connector, QuoteUpdate{
		Base: testMarketDataAssetID("EUR"), Quote: testMarketDataAssetID("USD"), Mark: "2", Bid: "4", Ask: "8",
	})
	polltest.Until(func() bool { return sink.count() == 2 })
	got := sink.snapshot()
	if got[0].Base != testMarketDataAssetID("EUR") || got[1].Base != testMarketDataAssetID("USD") ||
		got[1].Mark != "0.5" || got[1].Bid != "0.125" || got[1].Ask != "0.25" {
		t.Fatalf("sink updates = %+v", got)
	}

	mustPush(t, connector, QuoteUpdate{
		Base: testMarketDataAssetID("EUR"), Quote: testMarketDataAssetID("USD"), Mark: "100000000000000000",
	})
	polltest.Until(func() bool { return sink.count() == 4 })
	got = sink.snapshot()
	if got[3].Mark != "0.00000000000000001" {
		t.Fatalf("huge-price synthetic mark = %q, want non-zero reciprocal", got[3].Mark)
	}
	snapshots := manager.QuoteSnapshots()
	if len(snapshots) != 1 || snapshots[0].Mark != "100000000000000000" {
		t.Fatalf("quote snapshots = %+v, want latest direct quote only", snapshots)
	}
	applied := manager.AppliedConfig()[instanceID.String()].Subscriptions
	if len(applied) != 1 || !applied[0].SyntheticInverse {
		t.Fatalf("applied subscriptions = %+v, want synthetic inverse", applied)
	}
}

func TestManagerConfiguredReverseSuppressesUntilRemovalAndRestart(t *testing.T) {
	instanceID := testExternalID("byo-1")
	reverseID := testExternalID("dead-reverse")
	instance := domain.MarketDataInstance{
		ExternalID: instanceID, Provider: "byo", Enabled: true,
	}
	reverseInstance := domain.MarketDataInstance{
		ExternalID: reverseID, Provider: "mock", Enabled: false,
	}
	instrument := domain.MarketDataInstrument{
		Instance: instanceID, ExternalSymbol: "EURUSD",
		BaseAsset: "EUR", QuoteAsset: "USD", Enabled: true,
	}
	instrument = testMarketDataInstrumentWithAssetIDs(instrument)
	reverse := domain.MarketDataInstrument{
		Instance: reverseID, ExternalSymbol: "USD/EUR",
		BaseAsset: "USD", QuoteAsset: "EUR", Enabled: false,
	}
	registry := NewRegistry()
	if err := registry.Register(Provider{
		Type: "byo",
		Build: func(domain.MarketDataInstance) (Connector, error) {
			return newBlockingPushConnector(), nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	store := &fakeStore{
		instances:           []domain.MarketDataInstance{instance},
		instruments:         map[string][]domain.MarketDataInstrument{instanceID.String(): {instrument}},
		configuredInstances: []domain.MarketDataInstance{instance, reverseInstance},
		configuredInstruments: map[string][]domain.MarketDataInstrument{
			instanceID.String(): {instrument}, reverseID.String(): {reverse},
		},
	}
	sink := &fakeSink{}
	manager := mustNewManager(t, registry, store, sink, nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer manager.Stop()

	manual := instrument
	manual.ManualPrice = "2"
	if err := manager.PushManual(context.Background(), instanceID.String(), manual); err != nil {
		t.Fatalf("PushManual: %v", err)
	}
	polltest.Until(func() bool { return sink.count() == 1 })
	if manager.AppliedConfig()[instanceID.String()].Subscriptions[0].SyntheticInverse {
		t.Fatal("synthetic inverse active with configured reverse pair")
	}

	delete(store.configuredInstruments, reverseID.String())
	if err := manager.Restart(); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if err := manager.PushManual(context.Background(), instanceID.String(), manual); err != nil {
		t.Fatalf("PushManual after Restart: %v", err)
	}
	polltest.Until(func() bool { return sink.count() == 3 })
	got := sink.snapshot()
	if got[1].Mark != "2" || got[2].Base != testMarketDataAssetID("USD") || got[2].Quote != testMarketDataAssetID("EUR") ||
		got[2].Mark != "0.5" {
		t.Fatalf("post-restart sink updates = %+v", got)
	}
	if !manager.AppliedConfig()[instanceID.String()].Subscriptions[0].SyntheticInverse {
		t.Fatal("synthetic inverse inactive after reverse removal and restart")
	}
}

func TestManagerDoesNotEmitEmptySyntheticQuote(t *testing.T) {
	t.Parallel()
	instanceID := testExternalID("mock-1")
	instance := domain.MarketDataInstance{
		ExternalID: instanceID, Provider: "mock", Enabled: true,
	}
	instrument := domain.MarketDataInstrument{
		Instance: instanceID, ExternalSymbol: "A/B",
		BaseAsset: "A", QuoteAsset: "B", Enabled: true,
	}
	connector := newFakeConnector()
	registry := NewRegistry()
	if err := registry.Register(Provider{
		Type: "mock",
		Build: func(domain.MarketDataInstance) (Connector, error) {
			return connector, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	store := &fakeStore{
		instances:             []domain.MarketDataInstance{instance},
		instruments:           map[string][]domain.MarketDataInstrument{instanceID.String(): {instrument}},
		configuredInstances:   []domain.MarketDataInstance{instance},
		configuredInstruments: map[string][]domain.MarketDataInstrument{instanceID.String(): {instrument}},
	}
	sink := &fakeSink{}
	manager := mustNewManager(t, registry, store, sink, nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer manager.Stop()

	mustPush(t, connector, QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B")})
	mustPush(t, connector, QuoteUpdate{Base: testMarketDataAssetID("A"), Quote: testMarketDataAssetID("B"), Mark: "0", Bid: "bad"})
	polltest.Until(func() bool { return sink.count() == 2 })
	if got := sink.snapshot(); got[0].Base != testMarketDataAssetID("A") || got[1].Base != testMarketDataAssetID("A") {
		t.Fatalf("sink updates = %+v, want originals only", got)
	}
}
