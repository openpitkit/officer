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
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	fwmarketdata "go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/bitget"
	"go.openpit.dev/officer/internal/vendorhttp"
)

// BitgetProvider uses Classic Spot public tickers independently of trading keys.
func BitgetProvider() fwmarketdata.Provider {
	return fwmarketdata.ExternalFeed{
		Type: domain.MarketDataProviderBitget, Title: "Bitget", VerifiesSymbols: true, SearchesSymbols: true,
		Configure: func(domain.MarketDataInstance) (fwmarketdata.FeedSource, error) {
			return &bitgetSource{base: bitget.REST, stream: bitget.PublicStream}, nil
		},
	}.Provider()
}

type bitgetSource struct{ base, stream string }

func (*bitgetSource) ToleratesSilence() bool { return false }
func (b *bitgetSource) catalogue(ctx context.Context) (map[string]symbolAssets, error) {
	rows, err := bitget.Instruments(ctx, b.base)
	if err != nil {
		return nil, err
	}
	known := make(map[string]symbolAssets, len(rows))
	for _, r := range rows {
		if r.Status == "online" {
			known[r.Symbol] = newSymbolAssets(r.Base, r.Quote)
		}
	}
	return known, nil
}
func (b *bitgetSource) Diagnose(ctx context.Context) ([]health.Diagnostic, error) {
	_, err := b.catalogue(ctx)
	return nil, err
}
func (b *bitgetSource) VerifySymbol(ctx context.Context, external string) (fwmarketdata.SymbolVerification, error) {
	known, err := b.catalogue(ctx)
	if err != nil {
		return fwmarketdata.SymbolVerification{}, err
	}
	return verifySymbolFromSet(known, external), nil
}
func (b *bitgetSource) SearchSymbols(ctx context.Context, query fwmarketdata.SymbolSearchQuery) ([]fwmarketdata.SymbolMatch, error) {
	known, err := b.catalogue(ctx)
	if err != nil {
		return nil, err
	}
	return withSymbolAssets(searchSymbolsFromSet(known, query, "SPOT"), known), nil
}

type bitgetTicker struct {
	Event string       `json:"event"`
	Arg   bitget.Topic `json:"arg"`
	Data  []struct {
		ID   string `json:"instId"`
		Last string `json:"lastPr"`
		Bid  string `json:"bidPr"`
		Ask  string `json:"askPr"`
		Time string `json:"ts"`
	} `json:"data"`
}

func (b *bitgetSource) Open(ctx context.Context, subs []fwmarketdata.Subscription, report health.DiagnosticReporter) (<-chan fwmarketdata.QuoteUpdate, error) {
	known, err := b.catalogue(ctx)
	if err != nil {
		return nil, err
	}
	bindings := map[string]fwmarketdata.Subscription{}
	var symbols []string
	for _, sub := range subs {
		name := strings.ToUpper(strings.TrimSpace(sub.External))
		if _, ok := known[name]; !ok {
			report(providerUnknownSymbolDiag("Bitget", sub.External))
			continue
		}
		if _, duplicate := bindings[name]; duplicate {
			return nil, errors.New("bitget: duplicate instrument")
		}
		bindings[name] = sub
		symbols = append(symbols, name)
	}
	if len(symbols) == 0 {
		return nil, errors.New("bitget: no active spot instruments")
	}
	dial, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	conn, err := vendorhttp.DialStream(dial, "Bitget", b.stream)
	if err != nil {
		return nil, err
	}
	closeStream := func() {
		if err := conn.CloseNow(); err != nil {
			slog.Debug("bitget: close market data stream failed")
		}
	}
	for start := 0; start < len(symbols); start += 40 {
		if err := bitget.Subscribe(dial, conn, "ticker", symbols[start:min(start+40, len(symbols))]); err != nil {
			closeStream()
			return nil, err
		}
	}
	var initial [][]byte
	pending := make(map[string]bool, len(bindings))
	for symbol := range bindings {
		pending[symbol] = true
	}
	for len(pending) > 0 {
		kind, raw, err := conn.Read(dial)
		if err != nil {
			closeStream()
			return nil, err
		}
		var ack bitgetTicker
		if kind != websocket.MessageText || json.Unmarshal(raw, &ack) != nil {
			closeStream()
			return nil, errors.New("bitget: invalid ticker acknowledgement")
		}
		if ack.Event != "subscribe" && ack.Event != "error" {
			initial = append(initial, raw)
			continue
		}
		if !pending[ack.Arg.Symbol] || ack.Arg.Type != "SPOT" || ack.Arg.Channel != "ticker" {
			closeStream()
			return nil, errors.New("bitget: unmatched ticker acknowledgement")
		}
		delete(pending, ack.Arg.Symbol)
		if ack.Event == "error" {
			report(providerUnknownSymbolDiag("Bitget", ack.Arg.Symbol))
			delete(bindings, ack.Arg.Symbol)
		}
	}
	if len(bindings) == 0 {
		closeStream()
		return nil, errors.New("bitget: no ticker subscriptions accepted")
	}
	out := make(chan fwmarketdata.QuoteUpdate)
	go func() {
		defer close(out)
		defer closeStream()
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		var awaitingPong atomic.Bool
		pingErrors := make(chan error, 1)
		go vendorhttp.PingLoop(run, 25*time.Second, func(c context.Context) error {
			if awaitingPong.Swap(true) {
				return errors.New("bitget: ticker heartbeat timed out")
			}
			write, stop := context.WithTimeout(c, 5*time.Second)
			defer stop()
			return conn.Write(write, websocket.MessageText, []byte("ping"))
		}, pingErrors)
		reads := websocketReadLoop(run, func(c context.Context) ([]byte, error) {
			_, payload, err := conn.Read(c)
			return payload, err
		})
		var tracker unparsableTracker
		for {
			var data []byte
			var err error
			if len(initial) > 0 {
				data = initial[0]
				initial = initial[1:]
			} else {
				data, err = nextWebsocketRead(run, reads, 45*time.Second, pingErrors)
			}
			if err != nil {
				report(health.Diagnostic{Level: health.DiagError, Code: health.CodeConnectionError, Kind: health.DiagKindEnvironment, Title: "Bitget ticker disconnected", Detail: err.Error()})
				return
			}
			if string(data) == "pong" {
				awaitingPong.Store(false)
				continue
			}
			var msg bitgetTicker
			if json.Unmarshal(data, &msg) != nil {
				tracker.recordUnparsed(report)
				continue
			}
			if msg.Event == "error" {
				return
			}
			if msg.Event == "subscribe" {
				continue
			}
			sub, found := bindings[msg.Arg.Symbol]
			if msg.Arg.Type != "SPOT" || msg.Arg.Channel != "ticker" || !found || len(msg.Data) == 0 {
				tracker.recordUnparsed(report)
				continue
			}
			for _, row := range msg.Data {
				ts, err := parseMillis(row.Time)
				if err != nil || row.ID != msg.Arg.Symbol || row.Last == "" || row.Bid == "" || row.Ask == "" {
					tracker.recordUnparsed(report)
					continue
				}
				update := fwmarketdata.QuoteUpdate{Base: sub.Base, Quote: sub.Quote, Mark: row.Last, Bid: row.Bid, Ask: row.Ask, AsOf: time.UnixMilli(ts).UTC()}
				tracker.recordParsed()
				select {
				case out <- update:
				case <-run.Done():
					return
				}
			}
		}
	}()
	return out, nil
}
