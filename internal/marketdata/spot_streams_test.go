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
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	md "go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/vendorhttp"
)

func TestQuietSpotSocketProbesAndDetectsDeadPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var probes atomic.Int32
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(stopped)
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OnPingReceived: func(context.Context, []byte) bool {
				return probes.Add(1) <= 3
			},
		})
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		_, _, _ = conn.Read(ctx)
	}))
	defer server.Close()
	session := spotSession{spotSocket: &spotSocket{SpotStreams: NewBinanceStreams(ctx, func(string) {}), wake: make(chan struct{}, 1)}}
	conn, err := vendorhttp.DialObservedStream(ctx, "binance", server.URL, func() { session.traffic.Store(true) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	err = session.read(ctx, conn, 20*time.Millisecond, time.Second)
	if ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) || probes.Load() != 4 {
		t.Fatalf("probes=%d err=%v ctx=%v", probes.Load(), err, ctx.Err())
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("reader still running")
	}
}

func TestSpotBatchRefusalIsolation(t *testing.T) {
	for _, open := range []func(context.Context, func(string)) *SpotStreams{NewBinanceStreams, NewKrakenStreams} {
		p := open(t.Context(), func(string) {})
		sock := &spotSocket{SpotStreams: p, wanted: map[string]*spotWatch{}, wake: make(chan struct{}, 1)}
		var rejected []string
		for i := range 64 {
			symbol := fmt.Sprintf("PAIR%dUSD", i)
			sock.wanted[symbol] = &spotWatch{sub: md.Subscription{External: symbol}, reject: func() { rejected = append(rejected, symbol) }}
		}
		session := &spotSession{spotSocket: sock, active: map[string]*spotWatch{}}
		for range 24 {
			session.pending, session.adding, _ = session.change()
			if session.pending == nil {
				break
			}
			session.requestID++
			for symbol, w := range session.pending {
				session.active[symbol] = w
			}
			if p.limit != 0 {
				reply := `{"result":null,"id":%d}`
				refused := session.pending["PAIR7USD"] != nil
				if refused {
					reply = `{"error":{"code":2,"msg":"invalid"},"id":%d}`
				}
				if !session.frame([]byte(fmt.Sprintf(reply, session.requestID))) {
					t.Fatal("missing Binance ack")
				}
				if refused {
					session = &spotSession{spotSocket: sock, active: map[string]*spotWatch{}}
				}
			} else {
				for symbol := range session.pending {
					reply := `{"method":"subscribe","success":true,"result":{"symbol":%q},"req_id":%d}`
					if symbol == "PAIR7USD" {
						reply = `{"method":"subscribe","success":false,"symbol":%q,"req_id":%d}`
					}
					last := len(session.pending) == 1
					if session.frame([]byte(fmt.Sprintf(reply, symbol, session.requestID))) != last {
						t.Fatal("incorrect Kraken ack count")
					}
				}
			}
		}
		if len(rejected) != 1 || rejected[0] != "PAIR7USD" || len(session.active) != 63 || len(sock.wanted) != 63 {
			t.Fatalf("%s rejected=%v active=%d", p.name, rejected, len(session.active))
		}
		if p.limit != 0 {
			p.sockets = []*spotSocket{sock}
			// Prevent any external dial while inspecting retry placement.
			p.dialGate <- struct{}{}
			stop, err := p.Watch(md.Subscription{External: "PAIR7USD"}, func(md.QuoteUpdate) {}, func() {})
			if err != nil {
				t.Fatal(err)
			}
			if len(p.sockets) != 2 || !p.sockets[1].isolated || sock.wanted["PAIR7USD"] != nil {
				t.Fatal("refusal can disrupt healthy peers again")
			}
			stop()
		}
		p.Close()
	}
}

func TestBinanceRefusalOutlivesSocket(t *testing.T) {
	p := NewBinanceStreams(t.Context(), func(string) {})
	defer p.Close()
	p.dialGate <- struct{}{} // Drive acknowledgements without a dial.
	watch := func(symbol string) func() {
		t.Helper()
		stop, err := p.Watch(md.Subscription{External: symbol}, func(md.QuoteUpdate) {}, func() {})
		if err != nil {
			t.Fatal(err)
		}
		return stop
	}
	ack := func(socket *spotSocket, failed bool) {
		t.Helper()
		s := spotSession{spotSocket: socket}
		s.pending, s.adding, _ = s.change()
		if !s.ack(s.requestID, "", failed) {
			t.Fatal("missing Binance acknowledgement")
		}
	}
	watch("BADUSD")
	ack(p.sockets[0], true)
	if len(p.sockets) != 0 {
		t.Fatal("empty socket retained")
	}
	watch("GOODUSD")
	ack(p.sockets[0], false)
	stop := watch("BADUSD")
	if len(p.sockets) != 2 || !p.sockets[1].isolated || p.sockets[0].wanted["BADUSD"] != nil {
		t.Fatal("retry joined a healthy socket")
	}
	ack(p.sockets[1], false)
	stop()
	watch("BADUSD")
	if len(p.sockets) != 1 {
		t.Fatal("accepted symbol still isolated")
	}
}

func TestBinanceRefusalAfterUnsubscribe(t *testing.T) {
	for _, replace := range []bool{false, true} {
		p := NewBinanceStreams(t.Context(), func(string) {})
		defer p.Close()
		p.dialGate <- struct{}{}
		watch := func(symbol string, reject func()) func() {
			t.Helper()
			stop, err := p.Watch(md.Subscription{External: symbol}, func(md.QuoteUpdate) {}, reject)
			if err != nil {
				t.Fatal(err)
			}
			return stop
		}
		watch("GOODUSD", func() { t.Error("peer rejected") })
		socket := p.sockets[0]
		s := spotSession{spotSocket: socket, active: map[string]*spotWatch{"GOODUSD": socket.wanted["GOODUSD"]}}
		stop := watch("BADUSD", func() { t.Error("removed watch rejected") })
		s.pending, s.adding, _ = s.change()
		s.active["BADUSD"] = s.pending["BADUSD"]
		stop()
		rejected := false
		if replace {
			watch("BADUSD", func() { rejected = true })
		}
		if !s.ack(s.requestID, "", true) || rejected != replace || socket.wanted["BADUSD"] != nil {
			t.Fatal("refusal left a replacement on the shared socket")
		}
		watch("BADUSD", func() {})
		if len(p.sockets) != 2 || !p.sockets[1].isolated || socket.wanted["GOODUSD"] == nil {
			t.Error("late refusal did not isolate the retry")
		}
	}
}

func TestKrakenRewatchAfterRefusedRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var events []string
		p := NewKrakenStreams(t.Context(), func(event string) { events = append(events, event) })
		defer p.Close()
		const symbol = "ETH/USD"
		var quotes []string
		watch := func(name string) *spotWatch {
			return &spotWatch{
				sub:     md.Subscription{External: name},
				deliver: func(md.QuoteUpdate) { quotes = append(quotes, name) },
				reject:  func() { t.Fatal("wanted watch rejected") },
			}
		}
		old, next, peer := watch(symbol), watch(symbol), watch("BTC/USD")
		s := spotSession{
			spotSocket: &spotSocket{SpotStreams: p, wanted: map[string]*spotWatch{"BTC/USD": peer}},
			active:     map[string]*spotWatch{symbol: old, "BTC/USD": peer},
		}
		control := func(adding bool, want *spotWatch, reason string) {
			t.Helper()
			s.pending, s.adding, _ = s.change()
			if s.adding != adding || len(s.pending) != 1 || s.pending[symbol] != want {
				t.Fatalf("unexpected control: adding=%t pending=%v", s.adding, s.pending)
			}
			s.requestID++
			s.wanted[symbol] = next
			if adding {
				s.active[symbol] = next
			}
			reply := `{"error":%q,"method":"subscribe","req_id":%d,"success":false,"symbol":"ETH/USD"}`
			if !s.frame([]byte(fmt.Sprintf(reply, reason, s.requestID))) {
				t.Fatal("missing acknowledgement")
			}
		}
		control(false, old, "Service unavailable")
		if batch, _, retry := s.change(); batch != nil || !retry {
			t.Fatal("unexpected refusal bypassed retry delay")
		}
		s.quote("BTC/USD", md.QuoteUpdate{Mark: "1"}, true)
		<-time.After(5 * time.Second)
		control(false, old, "Subscription Not Found")
		control(true, next, "Already subscribed")
		s.quote(symbol, md.QuoteUpdate{Mark: "1"}, true)
		if strings.Join(quotes, ",") != "BTC/USD,ETH/USD" || strings.Join(events, ",") != "rejected" {
			t.Fatalf("quotes %v, events %v", quotes, events)
		}
	})
}

func TestSpotSocketCapacityAndPacing(t *testing.T) {
	ctx := t.Context()
	opened := make(chan string, 3)
	closed := make(chan struct{}, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.CloseNow(); closed <- struct{}{} }()
		_, control, err := c.Read(ctx)
		if err != nil {
			if t.Context().Err() == nil {
				t.Error(err)
			}
			return
		}
		opened <- string(control)
		_, _, _ = c.Read(ctx)
	}))
	defer server.Close()
	attempts := make(chan time.Time, 3)
	p := NewBinanceStreams(ctx, func(event string) {
		if event == "dial" {
			attempts <- time.Now()
		}
	})
	defer p.Close()
	p.url = server.URL
	watch := func(i int) func() {
		t.Helper()
		remove, err := p.Watch(md.Subscription{External: fmt.Sprintf("ASSET%dUSD", i)}, func(md.QuoteUpdate) {}, func() { t.Error("unexpected rejection") })
		if err != nil {
			t.Fatal(err)
		}
		return remove
	}
	var stops []func()
	for i := range 1024 {
		stops = append(stops, watch(i))
	}
	checkSockets := func(want ...int) {
		t.Helper()
		p.mu.Lock()
		defer p.mu.Unlock()
		got := make([]int, len(p.sockets))
		for i, socket := range p.sockets {
			got[i] = len(socket.wanted)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("subscriptions per socket = %v, want %v", got, want)
		}
	}
	checkSockets(1024)
	stops = append(stops, watch(1024))
	checkSockets(1024, 1)
	var first time.Time
	overflow := 0
	for range 2 {
		stamp := <-attempts
		if !first.IsZero() && stamp.Sub(first) <= time.Second {
			t.Fatal("unpaced provider dial")
		}
		first = stamp
		if strings.Contains(<-opened, "asset1024usd@ticker") {
			overflow++
		}
	}
	// A reconnect of the first socket would not carry the last pair.
	if overflow != 1 {
		t.Fatalf("last pair subscribed on %d connections", overflow)
	}
	for _, stop := range stops {
		stop()
	}
	p.Close()
	for range 2 {
		<-closed
	}
	if len(attempts) != 0 {
		t.Fatal("extra dial")
	}
	if _, err := p.Watch(md.Subscription{External: "BTCUSD"}, func(md.QuoteUpdate) {}, func() {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("watch after close: %v", err)
	}
}

func TestSpotPriceEngineRange(t *testing.T) {
	const overflow = "79228162514264337593543950336"
	price := json.RawMessage(`"1.2300"`)
	if got, ok := spotPrice(price, nil); !ok || got != "1.2300" {
		t.Fatalf("wire decimal = %q, valid = %t", got, ok)
	}
	if _, ok := spotPrice(json.RawMessage(overflow), nil); ok {
		t.Error("accepted an out-of-range price")
	}
	if _, ok := spotPrice(price, json.RawMessage(overflow)); ok {
		t.Error("accepted an out-of-range size")
	}
}

func FuzzSpotTickerNeverPublishesZero(f *testing.F) {
	for _, seed := range []string{"0", "-0.00", "0.00000001", "12.300", "", "bad"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, price string) {
		data := fmt.Appendf(nil, `{"E":1,"s":"BTCUSD","c":%q,"b":"1.0"}`, price)
		_, q, ok := binanceTicker(data)
		if ok && q.Mark != "" {
			if q.Mark != price || strings.Trim(q.Mark, "+-.0") == "" {
				t.Fatalf("published %q for %q", q.Mark, price)
			}
		}
	})
}

func TestSpotUpgradeRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "secret BTCUSD", http.StatusTooManyRequests)
	}))
	defer server.Close()
	events := make(chan string, 8)
	streams := NewBinanceStreams(t.Context(), func(event string) { events <- event })
	defer streams.Close()
	streams.url = server.URL
	stop, err := streams.Watch(md.Subscription{External: "BTCUSD"}, func(md.QuoteUpdate) { t.Error("unexpected quote") }, func() { t.Error("dial refused, not a symbol rejection") })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for _, want := range []string{"dial", "stream_error", "rate_limited"} {
		if got := <-events; got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}

func TestSpotRestoreBatches(t *testing.T) {
	for _, open := range []func(context.Context, func(string)) *SpotStreams{NewBinanceStreams, NewKrakenStreams} {
		p := open(t.Context(), func(string) {})
		sock := &spotSocket{SpotStreams: p, wanted: map[string]*spotWatch{}, wake: make(chan struct{}, 1)}
		p.sockets = []*spotSocket{sock}
		for i := range 400 {
			symbol := fmt.Sprintf("PAIR%dUSD", i)
			if _, err := p.Watch(md.Subscription{External: symbol}, func(md.QuoteUpdate) {}, func() {}); err != nil {
				t.Fatal(err)
			}
		}
		session := &spotSession{spotSocket: sock, active: map[string]*spotWatch{}}
		for _, adding := range []bool{true, false} {
			if !adding {
				clear(sock.wanted)
			}
			for range 4 {
				session.pending, session.adding, _ = session.change()
				payload, err := session.control()
				if err != nil {
					t.Fatal(err)
				}
				var symbols []string
				if p.limit == 0 {
					var req krakenSubscribeRequest
					if err := json.Unmarshal(payload, &req); err != nil {
						t.Fatal(err)
					}
					symbols = req.Params.Symbol
				} else {
					var req struct{ Params []string }
					if err := json.Unmarshal(payload, &req); err != nil {
						t.Fatal(err)
					}
					symbols = req.Params
				}
				if len(symbols) != 100 || len(payload) > 4096 || session.adding != adding {
					t.Fatalf("%s changed %d symbols in %d bytes", p.name, len(symbols), len(payload))
				}
				for symbol, w := range session.pending {
					if adding {
						session.active[symbol] = w
					} else {
						delete(session.active, symbol)
					}
				}
			}
		}
		for i := range 100 {
			symbol := strings.Repeat("X", 100) + fmt.Sprint(i)
			if _, err := p.Watch(md.Subscription{External: symbol}, func(md.QuoteUpdate) {}, func() {}); err != nil {
				t.Fatal(err)
			}
		}
		session.pending, session.adding, _ = session.change()
		if payload, err := session.control(); err != nil || len(payload) > 4096 || len(session.pending) == 0 {
			t.Fatalf("oversized request: %d bytes, %v", len(payload), err)
		}
		p.Close()
	}
}
