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

package trading

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/coder/websocket"
	"go.openpit.dev/officer/framework/domain"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/bitget"
	"go.openpit.dev/officer/internal/kraken"
	"go.openpit.dev/officer/internal/polltest"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRemoteSpotRuntimeProtocol(t *testing.T) {
	for _, venue := range []string{"kraken", "bitget"} {
		for _, outcome := range []string{"filled", "cancelled", "lost-ack", "refused", "reconnect"} {
			t.Run(venue+"/"+outcome, func(t *testing.T) {
				ctx := t.Context()
				h := newVenueRuntime(t, ctx)
				var mu sync.Mutex
				clientID := ""
				filled := "0"
				terminal := false
				lagReads := 0
				sockets := make(chan *websocket.Conn, 4)
				reply := func(w http.ResponseWriter, data any) {
					var envelope any
					if venue == "kraken" {
						envelope = map[string]any{"error": []string{}, "result": data}
					} else {
						envelope = map[string]any{"code": "00000", "data": data}
					}
					if err := json.NewEncoder(w).Encode(envelope); err != nil {
						t.Error(err)
					}
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/stream" {
						c, err := websocket.Accept(w, r, nil)
						if err != nil {
							t.Error(err)
							return
						}
						defer func() { _ = c.CloseNow() }()
						if _, _, err = c.Read(ctx); err != nil {
							return
						}
						if venue == "bitget" {
							if c.Write(ctx, websocket.MessageText, []byte(`{"event":"login","code":"0"}`)) != nil {
								return
							}
							if _, _, err = c.Read(ctx); err != nil {
								return
							}
							err = c.Write(ctx, websocket.MessageText, []byte(`{"event":"subscribe","arg":{"instType":"SPOT","channel":"orders","instId":"default"}}`))
						} else {
							err = c.Write(ctx, websocket.MessageText, []byte(`{"method":"subscribe","success":true,"result":{"channel":"executions"}}`))
						}
						if err != nil {
							return
						}
						select {
						case sockets <- c:
						case <-ctx.Done():
							return
						}
						_, _, _ = c.Read(ctx)
						return
					}
					mu.Lock()
					defer mu.Unlock()
					if venue == "kraken" {
						if err := r.ParseForm(); err != nil {
							t.Error(err)
							return
						}
						switch r.URL.Path {
						case "/0/private/GetApiKeyInfo":
							reply(w, map[string]any{"iban": "account"})
						case "/0/private/GetWebSocketsToken":
							reply(w, map[string]any{"token": "token"})
						case "/0/public/AssetPairs":
							reply(w, map[string]any{"XXBTZUSD": map[string]any{"altname": "XBTUSD", "wsname": "XBT/USD", "base": "XXBT", "quote": "ZUSD", "status": "online", "ordermin": "0.001", "costmin": "0", "tick_size": "0.01", "lot_decimals": 8}})
						case "/0/private/AddOrder":
							clientID = r.Form.Get("cl_ord_id")
							if outcome == "refused" {
								_, _ = fmt.Fprint(w, `{"error":["EOrder:Tick size check failed"]}`)
								return
							}
							if outcome == "lost-ack" {
								w.WriteHeader(503)
								return
							}
							reply(w, map[string]any{"txid": []string{"123"}})
						case "/0/private/OpenOrders":
							if r.Form.Get("cl_ord_id") != clientID {
								t.Error("missing client filter")
							}
							reply(w, map[string]any{"open": map[string]any{}})
						case "/0/private/ClosedOrders":
							if r.Form.Get("cl_ord_id") != clientID || r.Form.Get("start") != "" || r.Form.Get("ofs") != "" {
								t.Error("unexpected recovery filter")
							}
							reply(w, map[string]any{"closed": map[string]any{"123": map[string]any{"cl_ord_id": clientID}}})
						case "/0/private/QueryOrders":
							if clientID != "" && filled == "0" {
								lagReads++
							}
							status := "open"
							if terminal {
								status = "closed"
								if outcome == "cancelled" {
									status = "canceled"
								}
							}
							trades := []string{}
							if filled != "0" {
								trades = []string{"b"}
								if filled == "1" {
									trades = []string{"a", "b"}
								}
							}
							reply(w, map[string]any{"123": map[string]any{"cl_ord_id": clientID, "status": status, "vol": "1", "vol_exec": filled, "trades": trades, "descr": map[string]any{"pair": "XBTUSD", "type": "buy"}}})
						case "/0/private/QueryTrades":
							if r.Form.Get("ledgers") != "true" {
								t.Error("missing ledgers")
							}
							rows := map[string]any{}
							for _, id := range strings.Split(r.Form.Get("txid"), ",") {
								at := 2
								if id == "b" {
									at = 1
								}
								rows[id] = map[string]any{"ordertxid": "123", "pair": "XXBTZUSD", "type": "buy", "time": at, "vol": "0.5", "price": "10", "ledgers": []string{id}}
							}
							reply(w, rows)
						case "/0/private/QueryLedgers":
							rows := map[string]any{}
							for _, id := range strings.Split(r.Form.Get("id"), ",") {
								rows[id] = map[string]any{"asset": "ZUSD", "fee": "0"}
							}
							reply(w, rows)
						default:
							t.Errorf("unexpected path %s", r.URL.Path)
							w.WriteHeader(500)
						}
					} else {
						switch r.URL.Path {
						case "/api/v2/spot/account/info":
							reply(w, map[string]any{"userId": "account"})
						case "/api/v2/spot/account/deduct-info":
							reply(w, map[string]any{"deduct": "off"})
						case "/api/v2/spot/public/symbols":
							reply(w, []any{map[string]any{"symbol": "BTCUSD", "baseCoin": "BTC", "quoteCoin": "USD", "status": "online", "pricePrecision": "2", "quantityPrecision": "8"}})
						case "/api/v2/spot/trade/place-order":
							var body map[string]string
							if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
								t.Error(err)
							}
							clientID = body["clientOid"]
							if outcome == "refused" {
								_, _ = fmt.Fprint(w, `{"code":"43005"}`)
								return
							}
							if outcome == "lost-ack" {
								w.WriteHeader(503)
								return
							}
							reply(w, map[string]any{"clientOid": clientID, "orderId": "123"})
						case "/api/v2/spot/trade/orderInfo":
							if clientID != "" && filled == "0" {
								lagReads++
							}
							status := "live"
							if terminal {
								status = "filled"
								if outcome == "cancelled" {
									status = "cancelled"
								}
							}
							reply(w, []any{map[string]any{"clientOid": clientID, "orderId": "123", "symbol": "BTCUSD", "side": "buy", "status": status, "size": "1", "baseVolume": filled}})
						case "/api/v2/spot/trade/fills":
							rows := []any{}
							ids := []string{"1"}
							if filled == "1" {
								ids = []string{"2", "1"}
							}
							for _, id := range ids {
								rows = append(rows, map[string]any{"tradeId": id, "orderId": "123", "symbol": "BTCUSD", "side": "buy", "size": "0.5", "priceAvg": "10", "cTime": "1695865232579", "feeDetail": map[string]any{"deduction": "no", "feeCoin": "USD", "totalFee": "0"}})
							}
							reply(w, rows)
						default:
							t.Errorf("unexpected path %s", r.URL.Path)
							w.WriteHeader(500)
						}
					}
				}))
				t.Cleanup(srv.Close)
				t.Cleanup(h.close)
				keys := `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`
				symbol := "BTC/USD"
				if venue == "bitget" {
					keys = `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`
					symbol = "BTCUSD"
				}
				connection := domain.TradingConnection{Provider: venue, Label: venue, Mode: domain.TradingModeLive, Credentials: keys, VenueIdentity: "account", Enabled: true}
				h.openVenue(fwtrading.Provider{Type: venue, Title: venue, Build: func(b fwtrading.BuildContext) (fwtrading.Connector, error) {
					var wire spotWire
					if venue == "kraken" {
						c, e := kraken.NewClient(srv.URL, keys)
						if e != nil {
							return nil, e
						}
						wire = &krakenSpot{c}
					} else {
						c, e := bitget.NewClient(srv.URL, keys, false)
						if e != nil {
							return nil, e
						}
						wire = &bitgetSpot{c}
					}
					return newRemoteSpot(venue, "ws"+strings.TrimPrefix(srv.URL, "http")+"/stream", b.Connection, wire)
				}})
				h.configureDesk(connection, "BTC", symbol, `{"timeInForce":"GTC"}`, map[string]string{"USD": "1000", "BTC": "10"})
				h.startVenue(nil, h.unexpectedFee)
				var socket *websocket.Conn
				select {
				case socket = <-sockets:
				case <-time.After(5 * time.Second):
					t.Fatal("stream not ready")
				}
				h.mark("BTC", "10")
				order := submitHeldOrder(t, ctx, h.service, h.realm, h.caller, domain.Order{Account: "desk", BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "10"})
				_, err := h.runtime.Send(ctx, order.ExternalID, h.dest)
				if outcome == "refused" {
					if !errors.Is(err, fwtrading.ErrRejected) {
						t.Fatalf("refusal: %v", err)
					}
					return
				}
				if outcome == "lost-ack" {
					if err == nil {
						t.Fatal("missing unknown outcome")
					}
				} else {
					h.must(err)
				}
				push := func(qty string, closed bool) {
					mu.Lock()
					id := clientID
					mu.Unlock()
					var raw string
					if venue == "kraken" {
						state := "partially_filled"
						if closed {
							state = "filled"
							if outcome == "cancelled" {
								state = "canceled"
							}
						}
						raw = fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"123","order_status":%q,"cum_qty":%s}]}`, id, state, qty)
					} else {
						state := "partially_filled"
						if closed {
							state = "filled"
							if outcome == "cancelled" {
								state = "cancelled"
							}
						}
						raw = fmt.Sprintf(`{"action":"update","arg":{"instType":"SPOT","channel":"orders"},"data":[{"clientOid":%q,"orderId":"123","status":%q,"accBaseVolume":%q}]}`, id, state, qty)
					}
					h.must(socket.Write(ctx, websocket.MessageText, []byte(raw)))
				}
				if venue == "kraken" {
					mu.Lock()
					id, before := clientID, lagReads
					mu.Unlock()
					raw := fmt.Sprintf(`{"channel":"executions","data":[{"cl_ord_id":%q,"order_id":"123","exec_type":"new","order_status":"new"}]}`, id)
					h.must(socket.Write(ctx, websocket.MessageText, []byte(raw)))
					polltest.Until(func() bool { mu.Lock(); defer mu.Unlock(); return lagReads > before })
				}
				// The fill notification precedes REST. Recovery must keep retrying it.
				mu.Lock()
				before := lagReads
				mu.Unlock()
				push("0.5", false)
				polltest.Until(func() bool { mu.Lock(); defer mu.Unlock(); return lagReads > before })
				mu.Lock()
				filled = "0.5"
				mu.Unlock()
				polltest.Until(func() bool { d, e := h.realm.GetOrder(ctx, order.ExternalID); h.must(e); return len(d.Trades) == 1 })
				mu.Lock()
				terminal = true
				if outcome != "cancelled" {
					filled = "1"
				}
				qty := filled
				mu.Unlock()
				if outcome == "reconnect" {
					_ = socket.CloseNow()
					select {
					case socket = <-sockets:
					case <-time.After(5 * time.Second):
						t.Fatal("no reconnect")
					}
				}
				push(qty, true)
				polltest.Until(func() bool {
					d, e := h.realm.GetOrder(ctx, order.ExternalID)
					h.must(e)
					want := domain.OrderStatusFilled
					if outcome == "cancelled" {
						want = domain.OrderStatusCancelled
					}
					return d.Order.Status == want
				})
				d, e := h.realm.GetOrder(ctx, order.ExternalID)
				h.must(e)
				for _, trade := range d.Trades {
					if trade.Commission != nil {
						t.Fatal("zero commission was booked")
					}
				}
			})
		}
	}
}

func TestKrakenLedgerCommissions(t *testing.T) {
	for _, kind := range []string{"base", "quote", "other", "zero", "missing", "unknown", "mixed", "batch"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/0/public/Assets" {
					_, _ = fmt.Fprint(w, `{"error":[],"result":{"KFEE":{"altname":"FEE"}}}`)
					return
				}
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				ids := strings.Split(r.Form.Get("id"), ",")
				if len(ids) > 20 {
					t.Error("ledger request exceeds limit")
				}
				rows := map[string]any{}
				for _, id := range ids {
					asset := "ZUSD"
					fee := "0.01"
					switch kind {
					case "base":
						asset = "XXBT"
					case "other":
						asset = "KFEE"
					case "unknown":
						asset = "UNKNOWN"
					case "zero":
						fee = "0"
					case "mixed":
						if id == "b" {
							asset = "XXBT"
						}
					case "missing":
						continue
					}
					rows[id] = map[string]any{"asset": asset, "fee": fee}
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": rows}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client, e := kraken.NewClient(server.URL, `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`)
			if e != nil {
				t.Fatal(e)
			}
			ids := []string{"a", "b"}
			if kind == "batch" {
				ids = nil
				for i := 0; i < 41; i++ {
					ids = append(ids, fmt.Sprint(i))
				}
			}
			amount, asset, e := (&krakenSpot{client}).commission(t.Context(), ids, remotePair{base: "BTC", quote: "USD", baseCode: "XXBT", quoteCode: "ZUSD"})
			if kind == "missing" || kind == "unknown" || kind == "mixed" {
				if e == nil {
					t.Fatal("accepted invalid ledger")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			wantAsset := "USD"
			switch kind {
			case "base":
				wantAsset = "BTC"
			case "other":
				wantAsset = "FEE"
			case "zero":
				wantAsset = ""
			}
			if asset != wantAsset {
				t.Fatalf("asset %s", asset)
			}
			want := "0.02"
			if kind == "zero" {
				want = "0"
			}
			if kind == "batch" {
				want = "0.41"
			}
			assertDecimal(t, amount, want)
		})
	}
}
func TestBitgetDeductionSetting(t *testing.T) {
	for _, setting := range []string{"on", "off", "", "unexpected"} {
		t.Run(setting, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data := map[string]string{"deduct": setting}
				if strings.HasSuffix(r.URL.Path, "/info") {
					data = map[string]string{"userId": "account"}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "00000", "data": data})
			}))
			defer server.Close()
			c, e := bitget.NewClient(server.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
			if e != nil {
				t.Fatal(e)
			}
			_, e = (&bitgetSpot{c}).account(t.Context())
			if (e == nil) != (setting == "off") {
				t.Fatalf("setting %q: %v", setting, e)
			}
		})
	}
}

func TestRemoteSpotPlaceRefusals(t *testing.T) {
	for _, venue := range []string{"bitget", "kraken"} {
		codes := []string{"43005", "43006", "43007", "43009", "43010", "43027", "45110", "40009", "40012", "40014", "40018", "40037", "429", "40010"}
		if venue == "kraken" {
			codes = []string{"EOrder:Rate limit exceeded", "EOrder:Orders limit exceeded", "EOrder:Domain rate limit exceeded", "EOrder:Tick size check failed", "EGeneral:Invalid arguments", "EGeneral:Temporary lockout", "EAPI:Rate limit exceeded", "EService:Market in cancel_only mode", "EService:Market in post_only mode", "EService:Unavailable", "EService:Deadline elapsed", "EGeneral:Internal error"}
		}
		for _, code := range codes {
			t.Run(venue+"/"+code, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if venue == "kraken" {
						_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{code}})
					} else {
						if code == "429" {
							w.WriteHeader(429)
							return
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"code": code})
					}
				}))
				defer srv.Close()
				var wire spotWire
				if venue == "kraken" {
					c, e := kraken.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`)
					if e != nil {
						t.Fatal(e)
					}
					wire = &krakenSpot{c}
				} else {
					c, e := bitget.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
					if e != nil {
						t.Fatal(e)
					}
					wire = &bitgetSpot{c}
				}
				_, err := wire.place(t.Context(), fwtrading.Order{Side: domain.OrderSideBuy, Symbol: "BTCUSD", Quantity: "1", LimitPrice: "10"}, remotePair{name: "XBTUSD"}, "client", "GTC")
				unknown := code == "40010" || code == "EService:Unavailable" || code == "EService:Deadline elapsed" || code == "EGeneral:Internal error"
				if err == nil || errors.Is(err, fwtrading.ErrRejected) == unknown {
					t.Fatalf("classification: %v", err)
				}
			})
		}
	}
}
func TestBitgetRejectsDeductedFill(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"code":"00000","data":[{"tradeId":"1","orderId":"123","symbol":"BTCUSD","side":"buy","size":"1","priceAvg":"10","cTime":"1695865232579","feeDetail":{"deduction":"yes","feeCoin":"BGB","totalFee":"-0.01","totalDeductionFee":"0.001"}}]}`)
	}))
	defer srv.Close()
	c, e := bitget.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
	if e != nil {
		t.Fatal(e)
	}
	order := bitgetOrder{OrderResponse: bitget.OrderResponse{OrderID: "123"}, Symbol: "BTCUSD", Side: domain.OrderSideBuy}
	if _, err := (&bitgetSpot{c}).trades(t.Context(), order); err == nil {
		t.Fatal("accepted BGB deduction")
	}
}
