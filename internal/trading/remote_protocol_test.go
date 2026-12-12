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
		for _, outcome := range []string{"filled", "cancelled", "lost-ack", "refused", "reconnect", "before-ack"} {
			if venue == "bitget" && outcome == "before-ack" {
				continue
			}
			t.Run(venue+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				h := newVenueRuntime(t, ctx)
				var mu sync.Mutex
				clientID := ""
				filled := "0"
				terminal := false
				lagReads := 0
				sockets := make(chan *websocket.Conn, 4)
				var placementSocket *websocket.Conn
				streamRead := make(chan int, 10)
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
							if outcome == "before-ack" {
								filled, terminal = "1", true
								h.must(placementSocket.Write(ctx, websocket.MessageText, []byte(`{"channel":"executions","data":[{"order_id":"123","order_status":"filled","cum_qty":1}]}`)))
								select {
								case updates := <-streamRead:
									if updates == 0 {
										t.Error("fill before acknowledgement was ignored")
									}
								case <-r.Context().Done():
									return
								}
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
							reply(w, map[string]any{"count": 1, "closed": map[string]any{"123": map[string]any{"cl_ord_id": clientID}}})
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
								price := "9"
								if id == "b" {
									price = "10"
								}
								rows[id] = map[string]any{"ordertxid": "123", "pair": "XXBTZUSD", "type": "buy", "time": 1, "vol": "0.5", "price": price, "ledgers": []string{id}}
							}
							reply(w, rows)
						case "/0/private/QueryLedgers":
							rows := map[string]any{}
							for _, id := range strings.Split(r.Form.Get("id"), ",") {
								fee := "0.01"
								if id == "b" {
									fee = "0.02"
								}
								rows[id] = map[string]any{"asset": "ZUSD", "fee": fee}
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
					return newRemoteSpot(venue, "ws"+strings.TrimPrefix(srv.URL, "http")+"/stream", b.Connection, &observedSpotWire{spotWire: wire, read: streamRead})
				}})
				h.configureDesk(connection, "BTC", symbol, `{"timeInForce":"GTC"}`, map[string]string{"USD": "1000", "BTC": "10"})
				h.startVenue(nil, h.unexpectedFee)
				socket := <-sockets
				h.mark("BTC", "10")
				order := submitHeldOrder(t, ctx, h.service, h.realm, h.caller, domain.Order{Account: "desk", BaseAsset: "BTC", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "10"})
				placementSocket = socket
				if outcome == "before-ack" {
					// One runtime goroutine sends orders and takes stream events, and
					// the session reads frames only once its connected event is taken.
					// An order sent earlier would wait for its own placement.
					h.must(socket.Write(ctx, websocket.MessageText, []byte(`{"channel":"heartbeat"}`)))
					<-streamRead
				}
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
				if outcome == "before-ack" && venue == "kraken" {
					polltest.Until(func() bool {
						d, e := h.realm.GetOrder(ctx, order.ExternalID)
						h.must(e)
						return d.Order.Status == domain.OrderStatusFilled
					})
					return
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
						raw = fmt.Sprintf(`{"channel":"executions","data":[{"order_id":"123","order_status":%q,"cum_qty":%s}]}`, state, qty)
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
					socket = <-sockets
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
				seen := map[string]bool{}
				for _, trade := range d.Trades {
					if venue == "kraken" {
						if seen[trade.VenueTradeID] {
							t.Fatal("trade booked twice")
						}
						seen[trade.VenueTradeID] = true
						price, fee := "9", "0.01"
						if trade.VenueTradeID == "b" {
							price, fee = "10", "0.02"
						} else if trade.VenueTradeID != "a" {
							t.Fatal("unknown trade booked")
						}
						assertDecimal(t, trade.Price, price)
						if trade.Commission == nil || trade.Commission.Currency != "USD" {
							t.Fatal("commission missing")
						}
						assertDecimal(t, trade.Commission.Amount, fee)
					} else if trade.Commission != nil {
						t.Fatal("zero commission was booked")
					}
				}
				if venue == "kraken" && (!seen["b"] || (outcome != "cancelled" && !seen["a"])) {
					t.Fatal("execution missing")
				}
			})
		}
	}
}

func TestKrakenLedgerCommissions(t *testing.T) {
	for _, kind := range []string{"base", "quote", "other", "zero", "missing", "unknown", "mixed", "batch"} {
		t.Run(kind, func(t *testing.T) {
			ids := []string{"a", "b"}
			if kind == "batch" {
				ids = nil
				for i := 0; i < 41; i++ {
					ids = append(ids, fmt.Sprint(i))
				}
			}
			ledgerCalls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/0/private/QueryTrades" {
					_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": map[string]any{"trade": map[string]any{"ordertxid": "order", "pair": "XBTUSD", "type": "buy", "time": 1, "vol": "1", "price": "2", "ledgers": ids}}})
					return
				}
				ledgerCalls++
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
			order := krakenOrder{Trades: []string{"trade"}}
			order.Description.Type = domain.OrderSideBuy
			trades, e := (&krakenSpot{client}).trades(t.Context(), "order", order, remotePair{name: "XBTUSD", base: "BTC", quote: "USD", baseCode: "XXBT", quoteCode: "ZUSD"})
			if kind == "missing" || kind == "unknown" || kind == "mixed" {
				if e == nil {
					t.Fatal("accepted invalid ledger")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			amount, asset := trades[0].fee, trades[0].currency
			if kind != "other" && ledgerCalls != (len(ids)+19)/20 {
				t.Fatalf("ledger calls=%d", ledgerCalls)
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

func TestKrakenOrderLedgerBatching(t *testing.T) {
	for _, count := range []int{20, 21, 41} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ledgerCalls, tradeCalls := 0, 0
			order := krakenOrder{}
			order.Description.Type = domain.OrderSideBuy
			for i := 0; i < count; i++ {
				order.Trades = append(order.Trades, fmt.Sprint(i))
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
					return
				}
				rows := map[string]any{}
				switch r.URL.Path {
				case "/0/private/QueryTrades":
					tradeCalls++
					ids := strings.Split(r.Form.Get("txid"), ",")
					if len(ids) > 20 || r.Form.Get("ledgers") != "true" {
						t.Error("invalid trade query")
					}
					for _, id := range ids {
						rows[id] = map[string]any{"ordertxid": "order", "pair": "XBTUSD", "type": "buy", "time": 1, "vol": "1", "price": "2", "ledgers": []string{id + "b", id + "q"}}
					}
				case "/0/private/QueryLedgers":
					ledgerCalls++
					ids := strings.Split(r.Form.Get("id"), ",")
					if len(ids) > 20 {
						t.Error("ledger batch exceeds limit")
					}
					for _, id := range ids {
						asset, fee := "XXBT", "0"
						if strings.HasSuffix(id, "q") {
							asset, fee = "ZUSD", "0.01"
						}
						rows[id] = map[string]string{"asset": asset, "fee": fee}
					}
				default:
					t.Error("unexpected request")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": rows})
			}))
			defer srv.Close()
			client, err := kraken.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`)
			if err != nil {
				t.Fatal(err)
			}
			trades, err := (&krakenSpot{client}).trades(t.Context(), "order", order, remotePair{name: "XBTUSD", base: "BTC", quote: "USD", baseCode: "XXBT", quoteCode: "ZUSD"})
			if err != nil {
				t.Fatal(err)
			}
			if len(trades) != count || tradeCalls != (count+19)/20 || ledgerCalls != (2*count+19)/20 {
				t.Fatalf("fills=%d trade calls=%d ledger calls=%d", len(trades), tradeCalls, ledgerCalls)
			}
			for _, trade := range trades {
				if trade.fee != "0.01" || trade.currency != "USD" {
					t.Fatal("incorrect fee mapping")
				}
			}
		})
	}
}

func TestBitgetValidationRefusalsAndMarketForce(t *testing.T) {
	for _, code := range []string{"45111", "45112", "45113", "45114", "45115", "40013", "40022", "40024", "40026", "40034", "40053", "40057", "40059", "40078", "40100", "40101", "43128", "45035", "45043", "45107", "40010", "45034", "40015"} {
		t.Run(code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["force"] != "gtc" || body["orderType"] != "market" {
					t.Error("missing market order fields")
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"code": code})
			}))
			defer srv.Close()
			client, err := bitget.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"phrase"}`, true)
			if err != nil {
				t.Fatal(err)
			}
			_, err = (&bitgetSpot{client}).place(t.Context(), fwtrading.Order{Symbol: "BTCUSDT", Side: domain.OrderSideSell, Quantity: "1"}, remotePair{}, "client", "")
			if err == nil || errors.Is(err, fwtrading.ErrRejected) != (code != "40010" && code != "45034" && code != "40015" && code != "45107") {
				t.Fatalf("wrong refusal classification: %v", err)
			}
		})
	}
}

// observedSpotWire reports the number of updates in each frame the stream read.
type observedSpotWire struct {
	spotWire
	read chan int
}

func (w *observedSpotWire) updates(raw []byte, orders map[string]string) ([]spotUpdate, error) {
	updates, err := w.spotWire.updates(raw, orders)
	select {
	case w.read <- len(updates):
	default:
	}
	return updates, err
}

func TestRemoteSpotAbsentLookup(t *testing.T) {
	for _, venue := range []string{"kraken", "bitget"} {
		for _, answer := range []string{"absent", "empty", "partial", "ambiguous", "error", "found"} {
			t.Run(venue+"/"+answer, func(t *testing.T) {
				id, err := domain.NewExternalID()
				if err != nil {
					t.Fatal(err)
				}
				clientID, err := spotClientID(id.String())
				if err != nil {
					t.Fatal(err)
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if answer == "error" {
						w.WriteHeader(503)
						return
					}
					var result any
					if venue == "kraken" {
						switch r.URL.Path {
						case "/0/private/OpenOrders":
							result = map[string]any{"open": map[string]any{}}
						case "/0/private/ClosedOrders":
							result = map[string]any{"closed": map[string]any{}, "count": 0}
							if answer == "partial" {
								result = map[string]any{"closed": nil, "count": 1}
							}
							if answer == "ambiguous" {
								result = map[string]any{"closed": map[string]any{"other": map[string]any{"cl_ord_id": "other"}}}
							}
							if answer == "found" {
								result = map[string]any{"closed": map[string]any{"123": map[string]any{"cl_ord_id": clientID}}, "count": 1}
							}
						case "/0/private/QueryOrders":
							result = map[string]any{"123": map[string]any{"cl_ord_id": clientID, "status": "open", "vol": "1", "vol_exec": "0", "descr": map[string]any{"pair": "BTCUSD", "type": "buy"}}}
						}
						if answer == "empty" {
							result = map[string]any{}
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": result})
					} else {
						code := "00000"
						result = []any{}
						if answer == "absent" {
							code = "43001"
						}
						if answer == "partial" {
							result = nil
						}
						if answer == "ambiguous" {
							code = "45001"
						}
						if answer == "found" {
							result = []any{map[string]any{"orderId": "123", "clientOid": clientID, "symbol": "BTCUSD", "side": "buy", "status": "live", "size": "1", "baseVolume": "0"}}
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "data": result})
					}
				}))
				defer srv.Close()
				var wire spotWire
				if venue == "kraken" {
					client, err := kraken.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`)
					if err != nil {
						t.Fatal(err)
					}
					wire = &krakenSpot{client}
				} else {
					client, err := bitget.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
					if err != nil {
						t.Fatal(err)
					}
					wire = &bitgetSpot{client}
				}
				pair := remotePair{base: "BTC", quote: "USD", name: "BTCUSD", key: "BTCUSD"}
				pairs := map[string]remotePair{"BTCUSD": pair}
				c := &remoteSpot{wire: wire}
				c.pairs.Store(&pairs)
				for _, known := range []bool{false, true} {
					ref := fwtrading.OrderRef{ClientOrderID: id.String(), Symbol: "BTCUSD", Side: domain.OrderSideBuy, CreatedAt: time.Now()}
					if known {
						ref.VenueOrderID = "123"
					}
					_, found, err := c.Lookup(t.Context(), ref)
					absent := !known && (answer == "absent" || (venue == "bitget" && answer == "empty"))
					wantFound := answer == "found" || (known && venue == "kraken" && answer != "error" && answer != "empty")
					if absent {
						if found || err != nil {
							t.Fatalf("absence: %v %v", found, err)
						}
					} else if wantFound {
						if !found || err != nil {
							t.Fatalf("found: %v %v", found, err)
						}
					} else if err == nil {
						t.Fatal("ambiguous lookup accepted")
					}
				}
				if answer == "absent" || (venue == "bitget" && answer == "empty") {
					ref := fwtrading.OrderRef{ClientOrderID: id.String(), Symbol: "BTCUSD", Side: domain.OrderSideBuy, CreatedAt: time.Now()}
					c.ReleaseOrder(ref.ClientOrderID)
					c.progress = map[string]spotUpdate{ref.ClientOrderID: {quantity: "0.5"}}
					if _, _, err := c.Lookup(t.Context(), ref); err == nil {
						t.Fatal("absence overrode stream progress")
					}
					c.ReleaseOrder(ref.ClientOrderID)
					answer = "found"
					if _, found, err := c.Lookup(t.Context(), ref); !found || err != nil {
						t.Fatalf("late order: found=%v err=%v", found, err)
					}
				}
			})
		}
	}
}

func TestBitgetClientIDAbsenceWindow(t *testing.T) {
	for _, code := range []string{"00000", "43001"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "data": []any{}})
		}))
		client, err := bitget.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name   string
			at     time.Time
			absent bool
		}{
			{"zero", time.Time{}, false}, {"young", time.Now().Add(-time.Minute), true},
			{"safe", time.Now().Add(-110 * time.Minute), true},
			{"margin", time.Now().Add(-116 * time.Minute), false},
			{"expired", time.Now().Add(-121 * time.Minute), false},
			{"day-old", time.Now().Add(-24 * time.Hour), false},
		} {
			t.Run(code+"/"+tc.name, func(t *testing.T) {
				_, err := (&bitgetSpot{client}).history(t.Context(), fwtrading.OrderRef{CreatedAt: tc.at}, remotePair{}, "client")
				if tc.absent {
					if !errors.Is(err, errSpotOrderAbsent) {
						t.Fatalf("err=%v", err)
					}
				} else if err == nil || !strings.Contains(err.Error(), "no longer answers") {
					t.Fatalf("err=%v", err)
				}
			})
		}
		srv.Close()
	}
}

func TestKrakenResolveMatchesBeforeAbsence(t *testing.T) {
	for _, source := range []string{"open", "closed"} {
		for _, count := range []any{nil, 999} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := "open"
				if strings.HasSuffix(r.URL.Path, "ClosedOrders") {
					key = "closed"
				}
				rows := map[string]any{}
				if key == source {
					rows["foreign"] = map[string]any{"cl_ord_id": "other"}
					rows["match"] = map[string]any{"cl_ord_id": "client"}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": map[string]any{key: rows, "count": count}})
			}))
			client, err := kraken.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`)
			if err != nil {
				t.Fatal(err)
			}
			id, err := (&krakenSpot{client}).resolve(t.Context(), "client", time.Time{})
			if err != nil || id != "match" {
				t.Fatalf("source=%s id=%s err=%v", source, id, err)
			}
			srv.Close()
		}
	}
}

func TestKrakenResolveContradictoryCount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := "open"
		if strings.HasSuffix(r.URL.Path, "ClosedOrders") {
			key = "closed"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": map[string]any{key: map[string]any{}, "count": 1}})
	}))
	defer srv.Close()
	client, err := kraken.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"c2VjcmV0"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&krakenSpot{client}).resolve(t.Context(), "client", time.Time{}); err == nil || errors.Is(err, errSpotOrderAbsent) {
		t.Fatalf("err=%v", err)
	}
}

func TestBitgetLookupRememberedIDAfterClientWindow(t *testing.T) {
	id, err := domain.NewExternalID()
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := spotClientID(id.String())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("orderId") != "123" || r.URL.Query().Get("clientOid") != "" {
			t.Errorf("query=%s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "00000", "data": []any{map[string]any{"clientOid": clientID, "orderId": "123", "symbol": "BTCUSD", "side": "buy", "status": "live", "size": "1", "baseVolume": "0"}}})
	}))
	defer srv.Close()
	client, err := bitget.NewClient(srv.URL, `{"apiKey":"sample","apiSecret":"secret","passphrase":"pass"}`, false)
	if err != nil {
		t.Fatal(err)
	}
	c := &remoteSpot{wire: &bitgetSpot{client}}
	pairs := map[string]remotePair{"BTCUSD": {base: "BTC", quote: "USD"}}
	c.pairs.Store(&pairs)
	if err := c.rememberOrder(id.String(), "123"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := c.Lookup(t.Context(), fwtrading.OrderRef{ClientOrderID: id.String(), Symbol: "BTCUSD", Side: domain.OrderSideBuy, CreatedAt: time.Now().Add(-3 * time.Hour)}); err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
}
