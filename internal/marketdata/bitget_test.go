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
	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/health"
	fw "go.openpit.dev/officer/framework/marketdata"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBitgetOpenWaitsForAcknowledgements(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(map[bool]string{false: "none", true: "one"}[accepted], func(t *testing.T) {
			release := make(chan struct{})
			requested := make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/stream" {
					_, _ = w.Write([]byte(`{"code":"00000","data":[{"symbol":"BTCUSDT","baseCoin":"BTC","quoteCoin":"USDT","status":"online"},{"symbol":"ETHUSDT","baseCoin":"ETH","quoteCoin":"USDT","status":"online"}]}`))
					return
				}
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = c.CloseNow() }()
				if _, _, err = c.Read(ctx); err != nil {
					return
				}
				close(requested)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
				for _, symbol := range []string{"BTCUSDT", "ETHUSDT"} {
					event := "error"
					if accepted && symbol == "ETHUSDT" {
						event = "subscribe"
					}
					raw, _ := json.Marshal(map[string]any{"event": event, "arg": map[string]any{"instType": "SPOT", "channel": "ticker", "instId": symbol}})
					if c.Write(ctx, websocket.MessageText, raw) != nil {
						return
					}
				}
				if accepted {
					_ = c.Write(ctx, websocket.MessageText, []byte(`{"arg":{"instType":"SPOT","channel":"ticker","instId":"ETHUSDT"},"data":[{"instId":"ETHUSDT","lastPr":"2200.10","bidPr":"1792","askPr":"2200.1","ts":"1695702438018"}]}`))
				}
				_, _, _ = c.Read(ctx)
			}))
			defer func() { cancel(); server.Close() }()
			source := &bitgetSource{base: server.URL, stream: "ws" + strings.TrimPrefix(server.URL, "http") + "/stream"}
			type result struct {
				quotes <-chan fw.QuoteUpdate
				err    error
			}
			done := make(chan result, 1)
			var diagnostics []health.Diagnostic
			go func() {
				q, e := source.Open(ctx, []fw.Subscription{{External: "BTCUSDT"}, {External: "ETHUSDT"}}, func(d health.Diagnostic) { diagnostics = append(diagnostics, d) })
				done <- result{q, e}
			}()
			<-requested
			select {
			case <-done:
				t.Fatal("Open returned before acknowledgement")
			default:
			}
			close(release)
			opened := <-done
			if !accepted {
				if opened.err == nil {
					t.Fatal("accepted no subscriptions")
				}
				return
			}
			if opened.err != nil {
				t.Fatal(opened.err)
			}
			if len(diagnostics) != 1 || diagnostics[0].Instrument != "BTCUSDT" {
				t.Fatalf("diagnostics: %+v", diagnostics)
			}
			if quote := <-opened.quotes; quote.Mark != "2200.10" {
				t.Fatalf("quote: %+v", quote)
			}
		})
	}
}
