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
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/health"
	fwmarketdata "go.openpit.dev/officer/framework/marketdata"
)

func TestNormalizeBinanceSubscriptions(t *testing.T) {
	t.Parallel()

	subs, err := normalizeBinanceSubscriptions([]fwmarketdata.Subscription{
		{External: "btcusdt", Base: testMarketDataAssetID("BTC"), Quote: testMarketDataAssetID("USDT")},
		{External: "ethusd", Base: testMarketDataAssetID("Eth"), Quote: testMarketDataAssetID("Usd")},
	})
	if err != nil {
		t.Fatalf("normalizeBinanceSubscriptions: %v", err)
	}
	if len(subs) != 2 {
		t.Fatalf("len(subs) = %d, want 2", len(subs))
	}
	if subs[0].symbol != "BTCUSDT" || subs[0].stream != "btcusdt@ticker" {
		t.Fatalf("first sub = %+v", subs[0])
	}
	if subs[1].symbol != "ETHUSD" || subs[1].stream != "ethusd@ticker" {
		t.Fatalf("second sub = %+v", subs[1])
	}
}

func TestParseBinanceQuoteUpdate(t *testing.T) {
	t.Parallel()

	subs := mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{
		{External: "BTCUSDT", Base: testMarketDataAssetID("BTC"), Quote: testMarketDataAssetID("USDT")},
	})
	payload := []byte(`{"stream":"btcusdt@ticker","data":{"E":1710000000123,"s":"BTCUSDT","c":"65000.10","b":"65000.01","a":"65000.02"}}`)

	update, sub := parseBinanceQuoteUpdate(payload, subs)
	if sub == nil {
		t.Fatal("parseBinanceQuoteUpdate did not match a subscription")
	}
	if !update.AsOf.Equal(time.UnixMilli(1710000000123).UTC()) {
		t.Fatalf("AsOf = %s", update.AsOf)
	}
	if update.Base != testMarketDataAssetID("BTC") || update.Quote != testMarketDataAssetID("USDT") {
		t.Fatalf("instrument = %d/%d", update.Base, update.Quote)
	}
	if update.Mark != "65000.10" || update.Bid != "65000.01" || update.Ask != "65000.02" {
		t.Fatalf("prices = %+v", update)
	}
}

func TestBinanceConnector_ReconnectsAndResubscribes(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	subs := mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{
		{External: "BTCUSDT", Base: testMarketDataAssetID("BTC"), Quote: testMarketDataAssetID("USDT")},
	})
	first := &fakeBinanceConn{
		messages: [][]byte{
			[]byte(`{"stream":"btcusdt@ticker","data":{"E":1710000000123,"s":"BTCUSDT","c":"1","b":"0.9","a":"1.1"}}`),
		},
		err: errors.New("disconnect"),
	}
	second := &fakeBinanceConn{
		messages: [][]byte{
			[]byte(`{"stream":"btcusdt@ticker","data":{"E":1710000001123,"s":"BTCUSDT","c":"2","b":"1.9","a":"2.1"}}`),
		},
		err: context.Canceled,
	}

	var (
		mu    sync.Mutex
		dials int
	)
	connector := &binanceConnector{
		dial: func(context.Context, string) (binanceConn, error) {
			mu.Lock()
			defer mu.Unlock()
			if dials == 2 {
				cancel()
				return nil, ctx.Err()
			}
			dials++
			if dials == 1 {
				return first, nil
			}
			return second, nil
		},
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			known := make(map[string]symbolAssets, len(subs))
			for _, s := range subs {
				known[s.symbol] = symbolAssets{}
			}
			return known, nil
		},
		sleep:        func(context.Context, time.Duration) error { return nil },
		reconnectMin: time.Millisecond,
		reconnectMax: 2 * time.Millisecond,
	}

	ch := make(chan fwmarketdata.QuoteUpdate)
	done := make(chan struct{})
	go func() {
		defer close(done)
		connector.run(ctx, subs, ch)
		close(ch)
	}()

	got := make([]fwmarketdata.QuoteUpdate, 0, 2)
	for update := range ch {
		got = append(got, update)
		if len(got) == 2 {
			cancel()
		}
	}
	<-done

	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].Mark != "1" || got[1].Mark != "2" {
		t.Fatalf("updates = %+v", got)
	}
}

func TestBinanceConnector_ResetsBackoffAfterRead(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	subs := mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{
		{External: "BTCUSDT", Base: testMarketDataAssetID("BTC"), Quote: testMarketDataAssetID("USDT")},
	})
	conns := []*fakeBinanceConn{
		{
			messages: [][]byte{
				[]byte(`{"stream":"btcusdt@ticker","data":{"E":1710000000123,"s":"BTCUSDT","c":"1","b":"0.9","a":"1.1"}}`),
			},
			err: errors.New("disconnect 1"),
		},
		{
			messages: [][]byte{
				[]byte(`{"stream":"btcusdt@ticker","data":{"E":1710000001123,"s":"BTCUSDT","c":"2","b":"1.9","a":"2.1"}}`),
			},
			err: errors.New("disconnect 2"),
		},
		{
			messages: [][]byte{
				[]byte(`{"stream":"btcusdt@ticker","data":{"E":1710000002123,"s":"BTCUSDT","c":"3","b":"2.9","a":"3.1"}}`),
			},
			err: context.Canceled,
		},
	}

	var (
		mu     sync.Mutex
		dials  int
		delays []time.Duration
	)
	connector := &binanceConnector{
		dial: func(context.Context, string) (binanceConn, error) {
			mu.Lock()
			defer mu.Unlock()
			if dials == len(conns) {
				cancel()
				return nil, ctx.Err()
			}
			conn := conns[dials]
			dials++
			return conn, nil
		},
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{"BTCUSDT": {}}, nil
		},
		sleep: func(_ context.Context, delay time.Duration) error {
			mu.Lock()
			defer mu.Unlock()
			delays = append(delays, delay)
			return nil
		},
		reconnectMin: time.Millisecond,
		reconnectMax: 4 * time.Millisecond,
	}

	ch := make(chan fwmarketdata.QuoteUpdate)
	go func() {
		connector.run(ctx, subs, ch)
		close(ch)
	}()

	var got []fwmarketdata.QuoteUpdate
	for update := range ch {
		got = append(got, update)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if len(delays) != 3 {
		t.Fatalf("delays = %v, want three reconnect sleeps", delays)
	}
	for i, delay := range delays {
		if delay != time.Millisecond {
			t.Fatalf("delay[%d] = %s, want %s", i, delay, time.Millisecond)
		}
	}
}

func TestBinanceConnector_AllInvalidSymbolsReportsStatusError(t *testing.T) {
	t.Parallel()

	subs := mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{
		{External: "NOPEUSDT", Base: testMarketDataAssetID("NOPE"), Quote: testMarketDataAssetID("USDT")},
	})
	var (
		statusOK bool
		status   string
		diags    []health.Diagnostic
	)
	connector := &binanceConnector{
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{"BTCUSDT": {}}, nil
		},
		report: func(ok bool, errMsg string) {
			statusOK = ok
			status = errMsg
		},
		diagReport: func(diag health.Diagnostic) {
			diags = append(diags, diag)
		},
	}

	connector.run(context.Background(), subs, make(chan fwmarketdata.QuoteUpdate))

	if statusOK {
		t.Fatal("status ok = true, want false")
	}
	if status != "binance: no valid symbols" {
		t.Fatalf("status = %q, want no valid symbols", status)
	}
	if len(diags) != 1 || diags[0].Code != health.CodeUnknownSymbol {
		t.Fatalf("diags = %+v, want one unknown-symbol diagnostic", diags)
	}
}

func TestBinanceConnector_DiagnoseUnknownSymbolSuggestsExternalPrefix(t *testing.T) {
	t.Parallel()

	subs := mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{{
		External: "BTCUSDTT",
		Base:     testMarketDataAssetID("opaque-base-key"),
		Quote:    testMarketDataAssetID("opaque-quote-key"),
	}})
	connector := &binanceConnector{
		subs: subs,
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{
				"BTC":     {},
				"BTCU":    {},
				"BTCUS":   {},
				"BTCUSDT": {},
			}, nil
		},
	}

	findings, err := connector.Diagnose(context.Background())
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 || findings[0].Code != health.CodeUnknownSymbol {
		t.Fatalf("findings = %+v, want one unknown_symbol", findings)
	}
	remediation := findings[0].Remediation
	if !strings.Contains(remediation, "Did you mean: BTCUSDT, BTCUS, BTCU?") {
		t.Fatalf("remediation = %q, want three closest external suggestions", remediation)
	}
	if strings.Contains(remediation, "opaque-base-key") ||
		strings.Contains(remediation, "opaque-quote-key") {
		t.Fatalf("remediation = %q, must not use asset keys", remediation)
	}
}

func TestBinanceConnector_CloseStopsSubscription(t *testing.T) {
	t.Parallel()

	blocked := &fakeBinanceConn{
		blockRead:     make(chan struct{}),
		ignoreContext: true,
	}
	connector := &binanceConnector{
		dial: func(context.Context, string) (binanceConn, error) {
			return blocked, nil
		},
		sleep:        func(context.Context, time.Duration) error { return nil },
		reconnectMin: time.Millisecond,
		reconnectMax: time.Millisecond,
	}

	ch, err := connector.Subscribe(context.Background(), []fwmarketdata.Subscription{
		{External: "BTCUSDT", Base: testMarketDataAssetID("BTC"), Quote: testMarketDataAssetID("USDT")},
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	connector.Close()
	connector.Close()

	if _, ok := <-ch; ok { // Quote or channel closure arrives.
		t.Fatal("channel should be closed")
	}
}

func TestBinanceConnector_CloseBeforeSubscribeDoesNotBreakLaterClose(t *testing.T) {
	t.Parallel()

	blocked := &fakeBinanceConn{blockRead: make(chan struct{})}
	connector := &binanceConnector{
		dial: func(context.Context, string) (binanceConn, error) {
			return blocked, nil
		},
		sleep:        func(context.Context, time.Duration) error { return nil },
		reconnectMin: time.Millisecond,
		reconnectMax: time.Millisecond,
	}

	connector.Close()
	ch, err := connector.Subscribe(context.Background(), []fwmarketdata.Subscription{
		{External: "BTCUSDT", Base: testMarketDataAssetID("BTC"), Quote: testMarketDataAssetID("USDT")},
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	connector.Close()

	if _, ok := <-ch; ok { // Quote or channel closure arrives.
		t.Fatal("channel should be closed")
	}
}

func TestBinanceConnector_VerifySymbolExists(t *testing.T) {
	t.Parallel()

	connector := &binanceConnector{
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{"BTCUSDT": {}, "ETHUSDT": {}}, nil
		},
	}

	got, err := connector.VerifySymbol(context.Background(), "ETHUSDT")
	if err != nil {
		t.Fatalf("VerifySymbol: %v", err)
	}
	if !got.Exists || got.Suggestion != "" {
		t.Fatalf("VerifySymbol = %+v, want Exists=true, no suggestion", got)
	}
}

func TestBinanceConnector_VerifySymbolNotFound(t *testing.T) {
	t.Parallel()

	connector := &binanceConnector{
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{"BTCUSDT": {}}, nil
		},
	}

	got, err := connector.VerifySymbol(context.Background(), "DOGEUSDT")
	if err != nil {
		t.Fatalf("VerifySymbol: %v", err)
	}
	if got.Exists || got.Suggestion != "" {
		t.Fatalf("VerifySymbol = %+v, want Exists=false, no suggestion", got)
	}
}

func TestBinanceConnector_VerifySymbolCaseFoldSuggestion(t *testing.T) {
	t.Parallel()

	connector := &binanceConnector{
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{"ETHUSDT": {}}, nil
		},
	}

	got, err := connector.VerifySymbol(context.Background(), "ethusdt")
	if err != nil {
		t.Fatalf("VerifySymbol: %v", err)
	}
	if got.Exists {
		t.Fatalf("VerifySymbol = %+v, want Exists=false", got)
	}
	if got.Suggestion != "ETHUSDT" {
		t.Fatalf("VerifySymbol suggestion = %q, want %q", got.Suggestion, "ETHUSDT")
	}
}

func TestBinanceConnector_SearchSymbolsCarriesCatalogueAssets(t *testing.T) {
	t.Parallel()

	connector := &binanceConnector{
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return map[string]symbolAssets{
				"ETHUSDT": newSymbolAssets("ETH", "USDT"),
			}, nil
		},
	}

	got, err := connector.SearchSymbols(
		context.Background(), fwmarketdata.SymbolSearchQuery{Query: "ETHUSDT"},
	)
	if err != nil {
		t.Fatalf("SearchSymbols: %v", err)
	}
	if len(got) != 1 || got[0].BaseAsset != "ETH" || got[0].QuoteAsset != "USDT" {
		t.Fatalf("SearchSymbols = %+v, want ETHUSDT as ETH/USDT", got)
	}
}

func TestBinanceConnector_VerifySymbolFetchError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("exchangeInfo down")
	connector := &binanceConnector{
		fetchSymbols: func(context.Context) (map[string]symbolAssets, error) {
			return nil, wantErr
		},
	}

	if _, err := connector.VerifySymbol(context.Background(), "BTCUSDT"); !errors.Is(err, wantErr) {
		t.Fatalf("VerifySymbol error = %v, want %v", err, wantErr)
	}
}

func mustNormalizeBinanceSubscriptions(
	t *testing.T, subs []fwmarketdata.Subscription,
) []binanceSubscription {
	t.Helper()
	normalized, err := normalizeBinanceSubscriptions(subs)
	if err != nil {
		t.Fatalf("normalizeBinanceSubscriptions: %v", err)
	}
	return normalized
}

type fakeBinanceConn struct {
	messages      [][]byte
	err           error
	blockRead     chan struct{}
	ignoreContext bool
	index         int
	closeOnce     sync.Once
}

func (c *fakeBinanceConn) Read(ctx context.Context) ([]byte, error) {
	if c.blockRead != nil {
		if c.ignoreContext {
			<-c.blockRead
		} else {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-c.blockRead:
			}
		}
	}
	if c.index >= len(c.messages) {
		if c.err != nil {
			return nil, c.err
		}
		return nil, io.EOF
	}
	message := c.messages[c.index]
	c.index++
	return message, nil
}

func (c *fakeBinanceConn) Close(websocket.StatusCode, string) error {
	c.closeOnce.Do(func() {
		if c.blockRead != nil {
			close(c.blockRead)
		}
	})
	return nil
}

func TestSpotTickerMissingPrices(t *testing.T) {
	b := mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{{External: "ABCUSD", Base: 1, Quote: 2}})
	k := mustNormalizeKrakenSubscriptions(t, []fwmarketdata.Subscription{{External: "ABC/USD", Base: 1, Quote: 2}})
	for _, tc := range []struct{ binance, kraken, mark, bid, ask string }{
		{`"c":"0.00000000","n":0,"b":"1.20","a":"1.30"`, `"last":0,"bid":1.20,"ask":1.30`, "", "1.20", "1.30"},
		{`"c":"1.25","n":1,"b":"0.00","a":"1.30"`, `"last":1.25,"bid":"0.000","ask":1.30`, "1.25", "", "1.30"},
		{`"c":"1.25","b":"1.20","a":"0"`, `"last":1.25,"bid":1.20,"ask":0`, "1.25", "1.20", ""},
		{`"c":"0","b":"0","a":"0"`, `"last":0,"bid":0.0,"ask":0`, "", "", ""},
		{`"c":"1.0","b":"0.9","B":"0","a":"1.1","A":"0.00"`, `"last":1.0,"bid":0.9,"bid_qty":0,"ask":1.1,"ask_qty":0`, "1.0", "", ""},
		{`"c":"12","n":0,"b":"0.01","a":"0"`, `"last":12,"volume":0,"bid":0.01,"ask":0`, "", "0.01", ""},
	} {
		want := tc.mark != "" || tc.bid != "" || tc.ask != ""
		check := func(venue string, q fwmarketdata.QuoteUpdate, ok bool) {
			t.Helper()
			if !ok || hasSpotPrice(q) != want || q.Mark != tc.mark || q.Bid != tc.bid || q.Ask != tc.ask {
				t.Errorf("%s %v = %+v, published %t", venue, tc, q, ok)
			}
		}
		q, sub := parseBinanceQuoteUpdate([]byte(`{"data":{"s":"ABCUSD","E":1710000000123,`+tc.binance+`}}`), b)
		check("binance", q, sub != nil)
		quotes, ok := parseKrakenQuoteUpdates([]byte(`{"channel":"ticker","data":[{"symbol":"ABC/USD","timestamp":"2026-06-20T09:04:31Z",`+tc.kraken+`}]}`), k)
		var first fwmarketdata.QuoteUpdate
		if len(quotes) > 0 {
			first = quotes[0]
		}
		check("kraken", first, ok)
	}
}

func TestSpotTickerKeepsConfiguredAlias(t *testing.T) {
	first := fwmarketdata.Subscription{External: "XBT/USD", Base: 1, Quote: 2}
	second := first
	second.External = "BTC/USD"
	subs := mustNormalizeKrakenSubscriptions(t, []fwmarketdata.Subscription{first, second})
	for _, row := range []struct{ last, want string }{{"2", "2"}, {"0", ""}} {
		frame := `{"channel":"ticker","data":[{"symbol":"BTC/USD","timestamp":"1970-01-01T00:00:01Z","last":` + row.last + `}]}`
		updates, ok := parseKrakenQuoteUpdates([]byte(frame), subs)
		want := first.BindQuote(fwmarketdata.QuoteUpdate{AsOf: time.Unix(1, 0).UTC(), Mark: row.want})
		if !ok || len(updates) != 1 || updates[0] != want {
			t.Fatalf("got %+v, want configured source %+v", updates, want)
		}
	}
}

func TestPricelessTickersAreRoutine(t *testing.T) {
	b := []byte(`{"data":{"s":"ABCUSD","E":1710000000123,"c":"0","b":"0","a":"0"}}`)
	k := []byte(`{"channel":"ticker","data":[{"symbol":"ABC/USD","timestamp":"2026-06-20T09:00:00Z","last":0,"bid":0,"ask":0}]}`)
	diag := func(d health.Diagnostic) { t.Errorf("unexpected diagnostic %v", d.Code) }
	out := make(chan fwmarketdata.QuoteUpdate, 6)
	bc := &binanceConnector{diagReport: diag, readTimeout: time.Second, dial: func(context.Context, string) (binanceConn, error) {
		return &fakeBinanceConn{messages: [][]byte{b, b, b}}, nil
	}}
	kc := &krakenConnector{diagReport: diag, readTimeout: time.Second, dial: func(context.Context, string) (krakenConn, error) {
		return &fakeKrakenConn{messages: [][]byte{k, k, k}}, nil
	}}
	if _, err := bc.stream(t.Context(), mustNormalizeBinanceSubscriptions(t, []fwmarketdata.Subscription{{External: "ABCUSD", Base: 1, Quote: 2}}), out); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if _, err := kc.stream(t.Context(), mustNormalizeKrakenSubscriptions(t, []fwmarketdata.Subscription{{External: "ABC/USD", Base: 1, Quote: 2}}), out); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatal("published empty ticker")
	}
}

func TestSpotTickerWithdrawsOnlyPreviouslyPricedSymbols(t *testing.T) {
	for _, venue := range []struct {
		name, symbol, alias, peer string
		open                      func(context.Context, func(string)) *SpotStreams
		priced, blank, idle       string
	}{
		{
			"binance", "ABCUSD", "abcusd", "DEFUSD", NewBinanceStreams,
			`{"data":{"s":"ABCUSD","E":1000,"c":"0","b":"4","a":"0"}}`,
			`{"data":{"s":"ABCUSD","E":2000,"c":"0","b":"0","a":"0"}}`,
			`{"data":{"s":"DEFUSD","E":2000,"c":"0","b":"0","a":"0"}}`,
		},
		{
			"kraken", "BTC/USD", "XBT/USD", "DEF/USD", NewKrakenStreams,
			`{"channel":"ticker","data":[{"symbol":"BTC/USD","timestamp":"1970-01-01T00:00:01Z","last":0,"bid":4,"ask":0}]}`,
			`{"channel":"ticker","data":[{"symbol":"BTC/USD","timestamp":"1970-01-01T00:00:02Z","last":0,"bid":0,"ask":0}]}`,
			`{"channel":"ticker","data":[{"symbol":"DEF/USD","timestamp":"1970-01-01T00:00:02Z","last":0,"bid":0,"ask":0}]}`,
		},
	} {
		t.Run(venue.name, func(t *testing.T) {
			subs := []fwmarketdata.Subscription{
				{External: venue.symbol, Base: 1, Quote: 2},
				{External: venue.peer, Base: 1, Quote: 2},
			}
			frames := [][]byte{[]byte(venue.blank), []byte(venue.priced), []byte(venue.idle),
				[]byte(venue.blank), []byte(venue.blank), []byte(venue.priced)}
			priced := subs[0].BindQuote(fwmarketdata.QuoteUpdate{Bid: "4", AsOf: time.Unix(1, 0).UTC()})
			blank := subs[0].BindQuote(fwmarketdata.QuoteUpdate{AsOf: time.Unix(2, 0).UTC()})
			want := []fwmarketdata.QuoteUpdate{priced, blank, priced}

			// Reconnect between the priced ticker and its withdrawal.
			batches := [][][]byte{frames[:3], frames[3:]}
			check := func(subs []fwmarketdata.Subscription, retained string, messages [][][]byte, expected []fwmarketdata.QuoteUpdate) {
				t.Helper()
				next := func() [][]byte {
					batch := messages[0]
					messages = messages[1:]
					return batch
				}
				retry := func(context.Context, time.Duration) error {
					if len(messages) == 0 {
						return io.EOF
					}
					return nil
				}
				var c interface {
					fwmarketdata.Connector
					RestorePricedSymbol(string)
				}
				if venue.name == "binance" {
					c = &binanceConnector{sleep: retry, dial: func(context.Context, string) (binanceConn, error) {
						return &fakeBinanceConn{messages: next()}, nil
					}}
				} else {
					c = &krakenConnector{sleep: retry, dial: func(context.Context, string) (krakenConn, error) {
						return &fakeKrakenConn{messages: next()}, nil
					}}
				}
				if retained != "" {
					c.RestorePricedSymbol(retained)
				}
				out, err := c.Subscribe(t.Context(), subs)
				if err != nil {
					t.Fatal(err)
				}
				var got []fwmarketdata.QuoteUpdate
				for q := range out {
					got = append(got, q)
				}
				c.Close()
				if !slices.Equal(got, expected) {
					t.Errorf("subs=%+v retained=%q: got %+v, want %+v", subs, retained, got, expected)
				}
			}
			check(subs, "", batches, want)
			check(subs, venue.symbol, batches, append([]fwmarketdata.QuoteUpdate{blank}, want...))

			// A newly added alias sorts before the restored owner. Only the
			// withdrawal belongs to the owner, then normal order resumes.
			alias := fwmarketdata.Subscription{External: venue.alias, Base: 1, Quote: 2}
			afterRestart := [][][]byte{frames[3:]}
			check([]fwmarketdata.Subscription{subs[0], alias}, venue.alias, afterRestart,
				[]fwmarketdata.QuoteUpdate{alias.BindQuote(blank), priced})
			for _, other := range []fwmarketdata.Subscription{
				{External: venue.alias, Base: 3, Quote: 2},
				{External: venue.alias, Base: 1, Quote: 3},
			} {
				check([]fwmarketdata.Subscription{subs[0], other}, venue.alias, afterRestart,
					[]fwmarketdata.QuoteUpdate{priced})
			}

			p := venue.open(t.Context(), func(event string) { t.Errorf("unexpected event %s", event) })
			defer p.Close()
			var shared []fwmarketdata.QuoteUpdate
			watches := make(map[string]*spotWatch)
			for _, sub := range subs {
				watches[sub.External] = &spotWatch{sub: sub, deliver: func(q fwmarketdata.QuoteUpdate) {
					shared = append(shared, q)
				}}
			}
			sock := &spotSocket{SpotStreams: p, wanted: watches}
			for _, batch := range batches {
				session := spotSession{spotSocket: sock, active: watches}
				for _, frame := range batch {
					session.frame(frame)
				}
			}
			if !slices.Equal(shared, want) {
				t.Fatalf("shared = %+v, want %+v", shared, want)
			}
		})
	}
}
