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
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"go.openpit.dev/officer/framework/domain"
	md "go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/backoff"
	"go.openpit.dev/officer/internal/vendorhttp"
)

// SpotStreams multiplexes a host's changing set of catalogue symbols.
// The host owns the catalogue and supplies one watch per external symbol.
type SpotStreams struct {
	ctx          context.Context
	cancel       context.CancelFunc
	report       func(string)
	name, url    string
	limit        int
	dialInterval time.Duration
	dialGate     chan struct{}
	nextDial     time.Time
	mu           sync.Mutex
	sockets      []*spotSocket
	refused      map[string]bool
	wg           sync.WaitGroup
}

type spotWatch struct {
	sub     md.Subscription
	deliver func(md.QuoteUpdate)
	reject  func()
	group   uint64
	cost    int
	retryAt time.Time // Owned by the socket reader after a refused removal.
}

type spotSocket struct {
	*SpotStreams
	cancel    context.CancelFunc
	wake      chan struct{}
	wanted    map[string]*spotWatch
	nextGroup uint64
	isolated  bool
}

// NewBinanceStreams uses the combined endpoint with live subscriptions.
func NewBinanceStreams(ctx context.Context, report func(string)) *SpotStreams {
	return newSpotStreams(ctx, report, domain.MarketDataProviderBinance, binanceStreamBaseURL, 1024, 1100*time.Millisecond)
}

// NewKrakenStreams shares one public ticker socket across all pairs.
func NewKrakenStreams(ctx context.Context, report func(string)) *SpotStreams {
	return newSpotStreams(ctx, report, domain.MarketDataProviderKraken, krakenStreamURL, 0, 5*time.Second)
}

func newSpotStreams(ctx context.Context, report func(string), name, url string, limit int, interval time.Duration) *SpotStreams {
	life, cancel := context.WithCancel(ctx)
	return &SpotStreams{ctx: life, cancel: cancel, report: report, name: name, url: url, limit: limit,
		dialInterval: interval, dialGate: make(chan struct{}, 1), refused: make(map[string]bool)}
}

// Watch adds a catalogue subscription without network I/O. Call the returned
// function to remove it. Callbacks run on the reader and must not block.
// An in-flight callback may finish after removal. Rejection ends the watch.
func (p *SpotStreams) Watch(sub md.Subscription, deliver func(md.QuoteUpdate), reject func()) (func(), error) {
	if sub.External == "" || deliver == nil || reject == nil || p.report == nil {
		return nil, errors.New("spot stream requires symbol and callbacks")
	}
	wire, err := json.Marshal(p.controlSymbol(sub.External))
	if err != nil || len(wire)+1 > controlBudget {
		return nil, errors.New("spot symbol exceeds control message limit")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	var socket *spotSocket
	isolated := p.refused[sub.External]
	for _, s := range p.sockets {
		if s.wanted[sub.External] != nil {
			return nil, errors.New("spot symbol already watched")
		}
		if !s.isolated && socket == nil && (p.limit == 0 || len(s.wanted) < p.limit) {
			socket = s
		}
	}
	w := &spotWatch{cost: len(wire) + 1, sub: sub, deliver: deliver, reject: reject}
	if socket == nil || isolated {
		ctx, cancel := context.WithCancel(p.ctx)
		socket = &spotSocket{SpotStreams: p, isolated: isolated, cancel: cancel, wake: make(chan struct{}, 1), wanted: make(map[string]*spotWatch)}
		p.sockets = append(p.sockets, socket)
		p.wg.Go(func() { socket.run(ctx) })
	}
	socket.wanted[sub.External] = w
	socket.notify()
	return func() { socket.remove(w, false) }, nil
}

func (s *spotSocket) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *spotSocket) remove(w *spotWatch, refused bool) *spotWatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.wanted[w.sub.External]
	if refused && s.name == domain.MarketDataProviderBinance {
		// A refusal can close the socket. A queued replacement must
		// retry in isolation too, even if the original watch left.
		s.refused[w.sub.External] = true
	} else if current != w {
		return nil
	}
	if current == nil {
		return nil
	}
	delete(s.wanted, w.sub.External)
	if len(s.wanted) == 0 {
		s.cancel()
		i := slices.Index(s.sockets, s)
		s.sockets = slices.Delete(s.sockets, i, i+1)
	} else {
		s.notify()
	}
	return current
}

// Close cancels pending dials and waits for every reader and callback.
func (p *SpotStreams) Close() {
	p.mu.Lock()
	p.cancel()
	p.mu.Unlock()
	p.wg.Wait()
	p.mu.Lock()
	for _, socket := range p.sockets {
		clear(socket.wanted)
	}
	p.sockets = nil
	p.mu.Unlock()
}

func (s *spotSocket) run(ctx context.Context) {
	backoff.RunStream(ctx, s.dialInterval, 30*time.Second,
		func(ctx context.Context, d time.Duration) error {
			return backoff.Sleep(ctx, d+rand.N(d/2))
		}, func() (bool, error) {
			return s.stream(ctx)
		}, func(err error) {
			s.report("stream_error")
			s.report(SpotErrorClass(err))
		})
}

// The gate belongs to the provider, including while its last socket is down.
func (p *SpotStreams) pace(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.dialGate <- struct{}{}:
	}
	defer func() { <-p.dialGate }()
	if wait := time.Until(p.nextDial); wait > 0 {
		if err := backoff.Sleep(ctx, wait); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.report("dial")
	p.nextDial = time.Now().Add(p.dialInterval)
	return nil
}

func (s *spotSocket) stream(ctx context.Context) (bool, error) {
	if err := s.pace(ctx); err != nil {
		return false, err
	}
	dialCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	session := spotSession{spotSocket: s, active: make(map[string]*spotWatch)}
	conn, err := vendorhttp.DialObservedStream(dialCtx, s.name, s.url, func() { session.traffic.Store(true) })
	stop()
	if err != nil {
		return false, err
	}
	if s.name == domain.MarketDataProviderBinance {
		conn.SetReadLimit(binanceReadLimit)
	}
	s.report("connected")
	defer s.report("disconnected")
	err = session.read(ctx, conn, 20*time.Second, 10*time.Second)
	return session.progress, errors.Join(err, closeStreamError(conn))
}

// Active and pending belong to this connection only. A reconnect always
// reconciles from the current wanted set, never from a queue of old requests.
type spotSession struct {
	*spotSocket
	active    map[string]*spotWatch
	traffic   atomic.Bool
	progress  bool
	requestID int64
	pending   map[string]*spotWatch
	adding    bool
}

func (s *spotSession) read(parent context.Context, conn *websocket.Conn, interval, timeout time.Duration) error {
	ctx, cancel := context.WithCancel(parent)
	reads := websocketReadLoop(ctx, func(ctx context.Context) ([]byte, error) {
		_, data, err := conn.Read(ctx)
		if err == nil {
			s.traffic.Store(true)
		}
		return data, err
	})
	failures := make(chan error, 1)
	var ping sync.WaitGroup
	ping.Go(func() {
		vendorhttp.PingLoop(ctx, interval, func(ctx context.Context) error {
			if s.traffic.Swap(false) {
				return nil
			}
			probe, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			err := conn.Ping(probe)
			if err != nil && s.traffic.Swap(false) {
				return nil
			}
			return err
		}, failures)
	})
	defer func() {
		cancel()
		for range reads {
		}
		ping.Wait()
	}()

	// At most three controls per second leaves room for a ping and a pong.
	const controlInterval = 350 * time.Millisecond
	timer := time.NewTimer(0)
	defer timer.Stop()
	ready := timer.C
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failures:
			return err
		case <-s.wake:
			if ready == nil {
				timer.Reset(0)
				ready = timer.C
			}
		case <-ready:
			if s.pending != nil {
				return context.DeadlineExceeded
			}
			var retry bool
			s.pending, s.adding, retry = s.change()
			if s.pending == nil {
				if retry {
					timer.Reset(controlInterval)
				} else {
					ready = nil
				}
				continue
			}
			s.requestID++
			payload, err := s.control()
			if err != nil {
				return err
			}
			writeCtx, stop := context.WithTimeout(ctx, timeout)
			err = conn.Write(writeCtx, websocket.MessageText, payload)
			stop()
			if err != nil {
				return err
			}
			if s.adding {
				for symbol, w := range s.pending {
					s.active[symbol] = w
				}
			}
			timer.Reset(timeout)
		case frame, open := <-reads:
			if !open {
				return ctx.Err()
			}
			if frame.err != nil {
				return frame.err
			}
			if s.frame(frame.payload) {
				timer.Reset(controlInterval)
			}
		}
	}
}

// Leave room for the envelope and the largest request ID in a 4 KiB frame.
const controlBudget = 4096 - 160

func (p *SpotStreams) controlSymbol(symbol string) string {
	if p.name == domain.MarketDataProviderBinance {
		return strings.ToLower(symbol) + "@ticker"
	}
	return symbol
}

func (s *spotSession) change() (batch map[string]*spotWatch, adding, retry bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	remaining := controlBudget
	var group uint64
	include := func(symbol string, w *spotWatch) {
		if batch == nil {
			batch = make(map[string]*spotWatch)
			group = w.group
		}
		if w.group == group && w.cost <= remaining {
			batch[symbol] = w
			remaining -= w.cost
		}
	}
	for symbol, w := range s.active {
		if s.wanted[symbol] == w {
			continue
		}
		if time.Now().Before(w.retryAt) {
			retry = true
			continue
		}
		include(symbol, w)
		if len(batch) == 100 {
			break
		}
	}
	if batch != nil {
		return batch, false, false
	}
	// Resolve a split before restoring unrelated, already healthy pairs.
	var priority uint64
	for symbol, w := range s.wanted {
		if s.active[symbol] == nil {
			priority = max(priority, w.group)
		}
	}
	for symbol, w := range s.wanted {
		if w.group != priority {
			continue
		}
		if len(batch) == 100 || s.limit != 0 && len(s.active)+len(batch) >= s.limit {
			break
		}
		if s.active[symbol] == nil {
			include(symbol, w)
		}
	}
	return batch, true, retry
}

func (s *spotSession) control() ([]byte, error) {
	symbols := make([]string, 0, len(s.pending))
	for symbol := range s.pending {
		symbols = append(symbols, s.controlSymbol(symbol))
	}
	if s.name == domain.MarketDataProviderKraken {
		return krakenControlPayload(symbols, s.requestID, s.adding)
	}
	method := "UNSUBSCRIBE"
	if s.adding {
		method = "SUBSCRIBE"
	}
	return json.Marshal(struct {
		Method string   `json:"method"`
		Params []string `json:"params"`
		ID     int64    `json:"id"`
	}{method, symbols, s.requestID})
}

func (s *spotSession) ack(id int64, symbol string, failed bool) bool {
	binance := s.name == domain.MarketDataProviderBinance
	if s.pending == nil || id != s.requestID || !binance && s.pending[symbol] == nil {
		s.report("decode")
		return false
	}
	if failed {
		s.report("rejected")
	}
	// Binance can close immediately after a refusal. Keep the two halves
	// apart across reconnects until each is accepted or isolated.
	split := binance && failed && len(s.pending) > 1
	if split {
		s.nextGroup += 2
		s.progress = true
	}
	half := len(s.pending) / 2
	for key, w := range s.pending {
		if !binance && key != symbol {
			continue
		}
		delete(s.pending, key)
		if split {
			w.group = s.nextGroup
			if len(s.pending) < half {
				w.group--
			}
			if s.adding {
				delete(s.active, key)
			}
			continue
		}
		w.group = 0
		if binance && !failed && s.adding {
			s.mu.Lock()
			if s.isolated && s.wanted[key] == w {
				s.isolated = false
				delete(s.refused, key)
			}
			s.mu.Unlock()
		}
		if failed && s.adding {
			delete(s.active, key)
			if removed := s.remove(w, true); removed != nil {
				removed.reject()
			}
		} else if failed {
			// A refused removal still occupies a venue slot.
			w.retryAt = time.Now().Add(5 * time.Second)
		} else if !s.adding {
			delete(s.active, key)
		}
	}
	if len(s.pending) != 0 {
		return false
	}
	s.pending = nil
	return true
}

func (s *spotSession) quote(symbol string, q md.QuoteUpdate, ok bool) {
	if !ok {
		s.report("decode")
		return
	}
	if !hasSpotPrice(q) {
		return
	}
	if w := s.active[symbol]; w != nil {
		s.mu.Lock()
		wanted := s.wanted[symbol] == w
		s.mu.Unlock()
		if !wanted {
			return
		}
		q.Base, q.Quote = w.sub.Base, w.sub.Quote
		w.deliver(q)
		s.progress = true
	}
}

func (s *spotSession) frame(payload []byte) bool {
	if s.name == domain.MarketDataProviderBinance {
		var frame binanceControlFrame
		if json.Unmarshal(payload, &frame) != nil {
			s.report("decode")
			return false
		}
		if frame.Error != nil || frame.Code != nil {
			return s.ack(frame.ID, "", true)
		}
		if string(frame.Result) == "null" {
			return s.ack(frame.ID, "", false)
		}
		s.quote(binanceTicker(frame.Data))
		return false
	}
	var frame krakenFrameHeader
	if json.Unmarshal(payload, &frame) != nil {
		s.report("decode")
		return false
	}
	if frame.Method == "subscribe" || frame.Method == "unsubscribe" {
		if frame.Success == nil {
			s.report("decode")
			return false
		}
		symbol := frame.Symbol
		if *frame.Success {
			symbol = frame.Result.Symbol
		} else if !s.adding && frame.Error == "Subscription Not Found" ||
			s.adding && frame.Error == "Already subscribed" {
			// Kraken may label a failed removal "subscribe". The pending
			// request tells us which state the venue just confirmed.
			return s.ack(frame.ReqID, symbol, false)
		}
		return s.ack(frame.ReqID, symbol, !*frame.Success)
	}
	if frame.Channel == "heartbeat" || frame.Channel == "status" {
		return false
	}
	var rows []map[string]json.RawMessage
	if frame.Channel != "ticker" || json.Unmarshal(frame.Data, &rows) != nil || len(rows) == 0 {
		s.report("decode")
		return false
	}
	for _, fields := range rows {
		s.quote(krakenTicker(fields))
	}
	return false
}
