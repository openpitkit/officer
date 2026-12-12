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
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/health"
	"go.openpit.dev/officer/framework/marketdata"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/openpit/param"
)

type testRestTimer struct {
	ticks    chan time.Time
	duration time.Duration
	stops    int
}

type testRestClock struct {
	mu    sync.Mutex
	at    time.Time
	armed chan *testRestTimer
}

func newTestRestClock() *testRestClock {
	return &testRestClock{at: testNow, armed: make(chan *testRestTimer, 256)}
}

func (c *testRestClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testRestClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

func (c *testRestClock) newTimer(d time.Duration) (<-chan time.Time, func() bool) {
	timer := &testRestTimer{ticks: make(chan time.Time, 4), duration: d}
	c.armed <- timer
	return timer.ticks, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		timer.stops++
		return timer.stops == 1
	}
}

func (c *testRestClock) schedule(ctx context.Context, at time.Time, run func(time.Time)) (func() bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	var guard sync.Mutex
	ticks, stop := c.newTimer(at.Sub(c.now()))
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
			}
			guard.Lock()
			if ctx.Err() != nil {
				guard.Unlock()
				return
			}
			now := c.now()
			if now.Before(at) {
				stop()
				ticks, stop = c.newTimer(at.Sub(now))
				guard.Unlock()
				continue
			}
			guard.Unlock()
			run(now)
			return
		}
	}()
	return func() bool {
		guard.Lock()
		defer guard.Unlock()
		cancel()
		return stop()
	}, nil
}

func (c *testRestClock) next(t *testing.T) *testRestTimer {
	t.Helper()
	timer := <-c.armed // Rest timer is armed.
	return timer
}

func restPolicy(t *testing.T, infinite bool) domain.TestExecutionPolicyState {
	t.Helper()
	state := executePolicy(t)
	rule := &state.Policy.Rules[0]
	rule.Mode = "rest"
	seconds := int64(10)
	rule.Wait = &domain.TestExecutionWait{Kind: "finite", Seconds: &seconds}
	if infinite {
		rule.Wait = &domain.TestExecutionWait{Kind: "infinite"}
		rule.PriceVariant = ""
	}
	return state
}

func buildRestConnector(t *testing.T, build fwtrading.BuildContext, clock *testRestClock) (*testConnector, <-chan fwtrading.Event, context.CancelFunc) {
	t.Helper()
	build.Schedule = clock.schedule
	connector, err := newTestConnector(build, clock.now)
	tradingE2EMust(t, err)
	c := connector.(*testConnector)
	ctx, cancel := context.WithCancel(context.Background())
	events, err := c.Subscribe(ctx)
	tradingE2EMust(t, err)
	t.Cleanup(func() { cancel(); c.Close() })
	if event := nextEvent(t, events); event.Kind != fwtrading.EventConnected {
		t.Fatalf("first event = %+v", event)
	}
	return c, events, cancel
}

func restSnapshot(t *testing.T, c *testConnector, id string) fwtrading.Snapshot {
	t.Helper()
	snapshot, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: id})
	requireTestBookLookup(t, found, err)
	if !found {
		t.Fatalf("rest entry %s missing", id)
	}
	return snapshot
}

func TestTestConnectorRestNoEarlyFill(t *testing.T) {
	build := testBuildContext(t)
	build.Store.(*testPolicyStore).state = restPolicy(t, false)
	quote := directTestQuote()
	quote.AsOf = testNow.Add(10 * time.Second)
	build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{quote}
	clock := newTestRestClock()
	c, events, _ := buildRestConnector(t, build, clock)
	order := testExecutionOrder()
	_, err := c.Send(context.Background(), order)
	tradingE2EMust(t, err)
	first := clock.next(t)
	if first.duration != 10*time.Second {
		t.Fatalf("duration = %v", first.duration)
	}
	assertOpen := func() {
		s := restSnapshot(t, c, order.ClientOrderID)
		if s.Status != fwtrading.VenueStatusOpen || s.FilledQuantity != "0" || len(s.Fills) != 0 {
			t.Fatalf("fill before deadline: %+v", s)
		}
	}
	assertOpen()
	clock.set(testNow.Add(10*time.Second - time.Nanosecond))
	assertOpen()
	first.ticks <- clock.now()
	second := clock.next(t)
	if second.duration != time.Nanosecond {
		t.Fatalf("early tick rearmed for %v, want 1ns", second.duration)
	}
	assertOpen()
	clock.set(testNow.Add(10 * time.Second))
	second.ticks <- clock.now()
	if event := nextEvent(t, events); event.Kind != fwtrading.EventOrder {
		t.Fatalf("terminal event = %+v", event)
	}
	c.handlers.Wait()
	s := restSnapshot(t, c, order.ClientOrderID)
	if s.Status != fwtrading.VenueStatusFilled || len(s.Fills) != 1 || s.Fills[0].Price != "101" || !s.Fills[0].At.Equal(clock.now()) {
		t.Fatalf("deadline did not fill exactly once: %+v", s)
	}
	second.ticks <- clock.now().Add(time.Hour)
	first.ticks <- clock.now().Add(time.Hour)
	if got := restSnapshot(t, c, order.ClientOrderID); !reflect.DeepEqual(got, s) {
		t.Fatalf("duplicate tick changed terminal: %+v", got)
	}
	clock.mu.Lock()
	stops := second.stops
	clock.mu.Unlock()
	if stops != 1 {
		t.Fatalf("terminal timer stops = %d, want 1", stops)
	}
}

func TestTestConnectorRestVolumeLimit(t *testing.T) {
	build := testBuildContext(t)
	build.Store.(*testPolicyStore).state = restPolicy(t, false)
	build.Quotes.(*testQuotes).onRead = func() { t.Fatal("limit order read quotes") }
	clock := newTestRestClock()
	c, events, _ := buildRestConnector(t, build, clock)
	order := testExecutionOrder()
	order.AmountKind, order.Quantity, order.LimitPrice = domain.OrderAmountKindVolume, "1000", "12500"
	_, err := c.Send(t.Context(), order)
	tradingE2EMust(t, err)
	timer := clock.next(t)
	clock.set(testNow.Add(10 * time.Second))
	timer.ticks <- clock.now()
	nextEvent(t, events)
	c.handlers.Wait()
	got := restSnapshot(t, c, order.ClientOrderID)
	if len(got.Fills) != 1 || got.Fills[0].Quantity != got.FilledQuantity || !decimal.RequireFromString(got.FilledQuantity).Equal(decimal.RequireFromString("0.08")) {
		t.Fatalf("resting volume fill = %+v", got)
	}
}

func TestTestConnectorRestSnapshot(t *testing.T) {
	build := testBuildContext(t)
	store := build.Store.(*testPolicyStore)
	store.state = restPolicy(t, false)
	percent := "0.1"
	store.state.Policy.Rules[0].CommissionPercent = &percent
	q := directTestQuote()
	q.AsOf = testNow.Add(10 * time.Second)
	build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{q}
	clock := newTestRestClock()
	c, events, _ := buildRestConnector(t, build, clock)
	order := testExecutionOrder()
	ack, err := c.Send(context.Background(), order)
	tradingE2EMust(t, err)
	timer := clock.next(t)
	// Mutate the source pointers as well as replacing the policy, to prove ownership.
	*store.state.Policy.Rules[0].Wait.Seconds = 1
	*store.state.Policy.Rules[0].CommissionPercent = "2"
	store.state = executePolicy(t)
	store.state.Revision++
	store.state.Policy.Rules[0].PriceVariant = "best"
	retry, err := c.Send(context.Background(), order)
	tradingE2EMust(t, err)
	if retry != ack {
		t.Fatal("retry changed accepted Ack")
	}
	clock.set(testNow.Add(10 * time.Second))
	timer.ticks <- clock.now()
	nextEvent(t, events)
	c.handlers.Wait()
	old := restSnapshot(t, c, order.ClientOrderID)
	if len(old.Fills) != 1 || old.Fills[0].Price != "101" || old.Fills[0].Commission == nil || old.Fills[0].Commission.Amount != "0.202" || old.Fills[0].CommissionLeg != fwtrading.CommissionLegQuote {
		t.Fatalf("accepted rule was replaced: %+v", old)
	}
	order.ClientOrderID = "new"
	_, err = c.Send(context.Background(), order)
	tradingE2EMust(t, err)
	newOrder := restSnapshot(t, c, order.ClientOrderID)
	if len(newOrder.Fills) != 1 || newOrder.Fills[0].Price != "99" || newOrder.Fills[0].Commission != nil || store.reads != 2 {
		t.Fatalf("new policy not applied: %+v reads=%d", newOrder, store.reads)
	}
}

func TestTestConnectorCommission(t *testing.T) {
	for _, tc := range []struct {
		name, mode, price, quantity, percent string
		amounts                              []string
		overflow                             bool
	}{
		{name: "absent", price: "101", quantity: "1", amounts: []string{""}},
		{name: "zero", price: "101", quantity: "1", percent: "0", amounts: []string{""}},
		{name: "zero cost", price: "0", quantity: "1", percent: "0.1", amounts: []string{""}},
		{name: "execute", price: "101", quantity: "1", percent: "0.1", amounts: []string{"0.101"}},
		{name: "reject even accepted", mode: "reject_even", price: "99", quantity: "2", percent: "0.1", amounts: []string{"0.198"}},
		{name: "split", mode: "split", price: "101", quantity: "1.00", percent: "0.1", amounts: []string{"0.03434", "0.03333", "0.03333"}},
		{name: "rounded zero", price: "1", quantity: "0.0000000000000000000000000001", percent: "0.1", amounts: []string{""}},
		// (1 + 10^-28)^2 rounds to 1 + 2*10^-28 in the SDK.
		{name: "rounded cost", price: "1.0000000000000000000000000001", quantity: "1.0000000000000000000000000001", percent: "100", amounts: []string{"1.0000000000000000000000000002"}},
		{name: "overflow", price: "79228162514264337593543950335", quantity: "2", percent: "0.1", overflow: true},
		{name: "overflow absent", price: "79228162514264337593543950335", quantity: "2", amounts: []string{""}},
		{name: "overflow zero", price: "79228162514264337593543950335", quantity: "2", percent: "0", amounts: []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := testBuildContext(t)
			rule := &build.Store.(*testPolicyStore).state.Policy.Rules[0]
			if tc.percent != "" {
				rule.CommissionPercent = &tc.percent
			}
			if tc.mode != "" {
				rule.Mode = domain.TestExecutionMode(tc.mode)
			}
			if tc.mode == "split" {
				n := 3
				rule.Fills = &n
			}
			c := buildTestConnector(t, build)
			order := testExecutionOrder()
			order.Quantity, order.LimitPrice = tc.quantity, tc.price
			_, err := c.Send(t.Context(), order)
			if tc.overflow {
				assertTestRefusal(t, err, "execution_quantity_invalid", []int{0})
				if !strings.Contains(err.Error(), "commission") {
					t.Fatal(err)
				}
			} else {
				tradingE2EMust(t, err)
			}
			snapshot := restSnapshot(t, c.(*testConnector), order.ClientOrderID)
			if len(snapshot.Fills) != len(tc.amounts) {
				t.Fatalf("fills = %+v", snapshot)
			}
			for i, fill := range snapshot.Fills {
				if tc.amounts[i] == "" {
					if fill.Commission != nil || fill.CommissionLeg != "" {
						t.Fatalf("unexpected commission: %+v", fill)
					}
				} else if fill.Commission == nil || fill.Commission.Currency != "USD" || fill.CommissionLeg != fwtrading.CommissionLegQuote || !decimal.RequireFromString(fill.Commission.Amount).Equal(decimal.RequireFromString(tc.amounts[i])) {
					t.Fatalf("fill = %+v, want commission %s", fill, tc.amounts[i])
				}
			}
			if tc.percent != "" && !tc.overflow {
				rule.CommissionPercent = nil
				without := buildTestConnector(t, build)
				_, err := without.Send(t.Context(), order)
				tradingE2EMust(t, err)
				baseline := restSnapshot(t, without.(*testConnector), order.ClientOrderID)
				for i := range snapshot.Fills {
					snapshot.Fills[i].Commission, snapshot.Fills[i].CommissionLeg = nil, ""
				}
				if !reflect.DeepEqual(snapshot, baseline) {
					t.Fatalf("commission changed execution: %+v, baseline %+v", snapshot, baseline)
				}
			}
			if tc.mode == "reject_even" {
				order.ClientOrderID = "even"
				_, err := c.Send(t.Context(), order)
				assertTestRefusal(t, err, "execution_policy_even_rejected", []int{0})
			}
		})
	}
}

func TestTestConnectorRestCommissionOverflow(t *testing.T) {
	build := testBuildContext(t)
	state := restPolicy(t, false)
	percent := "0.1"
	state.Policy.Rules[0].CommissionPercent = &percent
	build.Store.(*testPolicyStore).state = state
	clock := newTestRestClock()
	c, events, _ := buildRestConnector(t, build, clock)
	diagnostics := make(chan health.Diagnostic, 1)
	c.SetDiagnosticReporter(func(d health.Diagnostic) { diagnostics <- d })
	order := testExecutionOrder()
	order.Quantity, order.LimitPrice = "2", "79228162514264337593543950335"
	_, err := c.Send(t.Context(), order)
	tradingE2EMust(t, err)
	timer := clock.next(t)
	clock.set(testNow.Add(10 * time.Second))
	timer.ticks <- clock.now()
	nextEvent(t, events)
	c.handlers.Wait()
	snapshot := restSnapshot(t, c, order.ClientOrderID)
	if snapshot.Status != fwtrading.VenueStatusCancelled || snapshot.FilledQuantity != "0" || len(snapshot.Fills) != 0 || !strings.Contains(snapshot.Reason, "commission") {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	diagnostic := <-diagnostics
	if diagnostic.Code != "execution_quantity_invalid" || diagnostic.Detail != snapshot.Reason {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
}

func TestTestConnectorRestLifecycle(t *testing.T) {
	for _, action := range []string{"stop", "close", "release"} {
		t.Run(action, func(t *testing.T) {
			build := testBuildContext(t)
			build.Store.(*testPolicyStore).state = restPolicy(t, false)
			entered, proceed := make(chan struct{}), make(chan struct{})
			build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{directTestQuote()}
			build.Quotes.(*testQuotes).onRead = func() { close(entered); <-proceed }
			clock := newTestRestClock()
			c, _, cancel := buildRestConnector(t, build, clock)
			_, err := c.Send(context.Background(), testExecutionOrder())
			tradingE2EMust(t, err)
			timer := clock.next(t)
			c.mu.Lock()
			entry := c.book["client"]
			c.mu.Unlock()
			clock.set(testNow.Add(10 * time.Second))
			timer.ticks <- clock.now()
			<-entered // Quote read starts.
			closed := make(chan struct{})
			switch action {
			case "stop":
				cancel()
			case "release":
				c.ReleaseOrder("client")
			case "close":
				go func() { c.Close(); close(closed) }()
				<-c.ctx.Done()
				select {
				case <-closed:
					t.Fatal("Close did not wait for quote handler")
				default:
				}
			}
			close(proceed)
			c.handlers.Wait()
			if action == "close" {
				<-closed
			}
			c.mu.Lock()
			snapshot := entry.snapshot
			c.mu.Unlock()
			if len(snapshot.Fills) != 0 || snapshot.Status != fwtrading.VenueStatusOpen {
				t.Fatalf("late commit after %s: %+v", action, snapshot)
			}
			timer.ticks <- clock.now()
			c.Close()
			c.Close()
		})
	}
}

func TestTestConnectorRestStoppedTick(t *testing.T) {
	build := testBuildContext(t)
	build.Store.(*testPolicyStore).state = restPolicy(t, false)
	build.Quotes.(*testQuotes).onRead = func() { t.Error("stopped timer read a quote") }
	clock := newTestRestClock()
	c, events, cancel := buildRestConnector(t, build, clock)
	_, err := c.Send(context.Background(), testExecutionOrder())
	tradingE2EMust(t, err)
	timer := clock.next(t)
	cancel()
	clock.set(testNow.Add(time.Hour))
	timer.ticks <- clock.now()
	c.handlers.Wait()
	if s := restSnapshot(t, c, "client"); len(s.Fills) != 0 {
		t.Fatalf("tick after Stop filled: %+v", s)
	}
	c.Close()
	if _, ok := <-events; ok {
		t.Fatal("Close left events open")
	}
	clock.mu.Lock()
	stops := timer.stops
	clock.mu.Unlock()
	if stops != 1 {
		t.Fatalf("Close timer stops = %d", stops)
	}
}

func TestTestConnectorRestAcceptance(t *testing.T) {
	for _, when := range []string{"before", "asset read", "infinite", "overflow"} {
		t.Run(when, func(t *testing.T) {
			build := testBuildContext(t)
			build.Store.(*testPolicyStore).state = restPolicy(t, when == "infinite")
			build.Quotes.(*testQuotes).onRead = func() { t.Error("rest read price at acceptance") }
			clock := newTestRestClock()
			if when == "overflow" {
				clock.set(time.Unix(math.MaxInt64-62135596800, 0))
			}
			c, _, _ := buildRestConnector(t, build, clock)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if when == "before" {
				cancel()
			}
			if when == "asset read" {
				build.Store.(*testPolicyStore).onAsset = cancel
			}
			ack, err := c.Send(ctx, testExecutionOrder())
			s, found, lookupErr := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: "client"})
			requireTestBookLookup(t, found, lookupErr)
			if when == "infinite" {
				tradingE2EMust(t, err)
				clock.set(testNow.Add(1000 * time.Hour))
				if !found || s.Status != fwtrading.VenueStatusOpen || len(s.Fills) != 0 || ack.VenueOrderID == "" {
					t.Fatalf("infinite = %+v %v", s, err)
				}
			} else if when == "overflow" {
				assertTestRefusal(t, err, "execution_deadline_overflow", []int{0})
				if !found || s.Status != fwtrading.VenueStatusCancelled {
					t.Fatalf("overflow = %+v", s)
				}
			} else if !errors.Is(err, context.Canceled) || found {
				t.Fatalf("ctx error left entry: %v %+v", err, s)
			}
			select {
			case <-clock.armed:
				t.Fatal("unexpected timer after refusal/infinite/cancellation")
			default:
			}
		})
	}
}

func requireTestBookLookup(t *testing.T, found bool, err error) {
	t.Helper()
	if found && err != nil || !found && !errors.Is(err, fwtrading.ErrOrderGone) {
		t.Fatalf("book lookup found=%t: %v", found, err)
	}
}

func TestTestConnectorRestMissingAsk(t *testing.T) {
	build := testBuildContext(t)
	build.Store.(*testPolicyStore).state = restPolicy(t, false)
	q := directTestQuote()
	q.AsOf, q.Ask = testNow.Add(10*time.Second), ""
	build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{q}
	clock := newTestRestClock()
	c, events, _ := buildRestConnector(t, build, clock)
	diagnostics := make(chan health.Diagnostic, 2)
	c.SetDiagnosticReporter(func(d health.Diagnostic) { diagnostics <- d })
	_, err := c.Send(context.Background(), testExecutionOrder())
	tradingE2EMust(t, err)
	timer := clock.next(t)
	deadline := testNow.Add(10 * time.Second)
	// The injected clock reports a local offset; the diagnostic must still be UTC.
	clock.set(deadline.In(time.FixedZone("EET", 2*60*60)))
	timer.ticks <- clock.now()
	nextEvent(t, events)
	c.handlers.Wait()
	s := restSnapshot(t, c, "client")
	if s.Status != fwtrading.VenueStatusCancelled || len(s.Fills) != 0 || !strings.Contains(s.Reason, "has no ask") {
		t.Fatalf("missing ask = %+v", s)
	}
	select {
	case d := <-diagnostics:
		if d.Code != "execution_quote_side_missing" || d.Instrument != "AAPL/USD" || d.Detail != s.Reason {
			t.Fatalf("diagnostic = %+v", d)
		}
		if d.At.Location() != time.UTC || !d.At.Equal(deadline) {
			t.Fatalf("diagnostic At = %v, want %v in UTC", d.At, deadline)
		}
	default:
		t.Fatal("delayed refusal diagnostic missing")
	}
	select {
	case d := <-diagnostics:
		t.Fatalf("duplicate diagnostic: %+v", d)
	default:
	}
}

func FuzzTestSequence(f *testing.F) {
	for _, seed := range [][]byte{
		{0, 5, 5, 5, 1, 2, 3},
		{0, 164, 64, 5, 5, 1},
		{0, 8, 5, 13, 5, 13, 6, 14, 7, 15, 3, 11},
		{20, 0, 5, 6, 7, 3},
		{52, 0, 1, 2, 5, 6, 7, 3},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, sequence []byte) {
		if len(sequence) > 128 {
			sequence = sequence[:128]
		}
		type expected struct {
			order    fwtrading.Order
			mode     domain.TestExecutionMode
			price    string
			deadline time.Time
			terminal bool
		}
		type connection struct {
			c      *testConnector
			events <-chan fwtrading.Event
			cancel context.CancelFunc
			clock  *testRestClock
			build  fwtrading.BuildContext
			orders map[string]expected
			timers map[string]*testRestTimer
			active bool
		}
		var connections [2]*connection
		for i := range connections {
			build := testBuildContext(t)
			build.Connection.ExternalID = domain.ExternalID(fmt.Sprintf("connection-%d", i))
			build.Store.(*testPolicyStore).state = restPolicy(t, false)
			build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{directTestQuote()}
			x := &connection{build: build, clock: newTestRestClock(), orders: map[string]expected{}, timers: map[string]*testRestTimer{}, active: true}
			x.c, x.events, x.cancel = buildRestConnector(t, build, x.clock)
			connections[i] = x
		}
		check := func(x *connection) {
			for id, want := range x.orders {
				s := restSnapshot(t, x.c, id)
				if s.VenueOrderID != "execution:"+x.build.Connection.ExternalID.String()+":"+id {
					t.Fatalf("connection identity lost: %+v", s)
				}
				if !want.terminal {
					if s.Status != fwtrading.VenueStatusOpen || len(s.Fills) != 0 || s.FilledQuantity != "0" {
						t.Fatalf("reference open, got %+v", s)
					}
					continue
				}
				count := 1
				if want.mode == "split" {
					count = 3
				}
				if s.Status != fwtrading.VenueStatusFilled || len(s.Fills) != count || s.FilledQuantity != want.order.Quantity {
					t.Fatalf("reference terminal count=%d, got %+v", count, s)
				}
				sum := decimal.Zero
				for j, fill := range s.Fills {
					q := decimal.RequireFromString(fill.Quantity)
					sum = sum.Add(q)
					leaves := decimal.RequireFromString(want.order.Quantity).Sub(sum)
					if !q.IsPositive() || !decimal.RequireFromString(fill.CumQuantity).Equal(sum) || !decimal.RequireFromString(fill.LeavesQuantity).Equal(leaves) || fill.Final != (j == count-1) || fill.Price != want.price {
						t.Fatalf("sequence fill invariant: %+v want price=%s", fill, want.price)
					}
					if want.mode == "rest" && fill.At.Before(want.deadline) {
						t.Fatalf("sequence early fill: %+v", fill)
					}
				}
				if !sum.Equal(decimal.RequireFromString(want.order.Quantity)) {
					t.Fatalf("sum = %s", sum)
				}
			}
		}
		for _, b := range sequence {
			x := connections[(b/8)%2]
			id := fmt.Sprintf("order-%d", (b/64)%2)
			op := b % 8
			if !x.active && op != 7 {
				_, found, err := x.c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: id})
				requireTestBookLookup(t, found, err)
				if found {
					t.Fatal("stopped book survived")
				}
				continue
			}
			switch op {
			case 0, 1:
				order := testExecutionOrder()
				order.ClientOrderID, order.Quantity = id, "1.00"
				want, exists := x.orders[id]
				var before fwtrading.Snapshot
				if exists {
					before = restSnapshot(t, x.c, id)
				}
				x.build.Quotes.(*testQuotes).snapshots[0].AsOf = x.clock.now()
				ack, err := x.c.Send(context.Background(), order)
				tradingE2EMust(t, err)
				if ack.VenueOrderID == "" {
					t.Fatal("missing Ack")
				}
				if exists {
					if after := restSnapshot(t, x.c, id); !reflect.DeepEqual(before, after) {
						t.Fatalf("retry changed result: %+v -> %+v", before, after)
					}
					break
				}
				rule := x.build.Store.(*testPolicyStore).state.Policy.Rules[0]
				want = expected{order: order, mode: rule.Mode, price: "101", terminal: rule.Mode != "rest"}
				if rule.PriceVariant == "best" {
					want.price = "99"
				}
				if rule.Mode == "rest" && rule.Wait.Kind == "finite" {
					want.deadline = x.clock.now().Add(10 * time.Second)
					x.timers[id] = x.clock.next(t)
				} else if want.terminal {
					nextEvent(t, x.events)
				}
				x.orders[id] = want
			case 2:
				if want, ok := x.orders[id]; ok {
					order := want.order
					order.Quantity = "2.00"
					_, err := x.c.Send(context.Background(), order)
					if !errors.Is(err, domain.ErrConflict) {
						t.Fatalf("conflict = %v", err)
					}
				}
			case 3:
				_, found, err := x.c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: id})
				requireTestBookLookup(t, found, err)
				_, exists := x.orders[id]
				if found != exists {
					t.Fatalf("reference existence=%v found=%v", exists, found)
				}
			case 4:
				store := x.build.Store.(*testPolicyStore)
				next := restPolicy(t, false)
				next.Revision = store.state.Revision + 1
				switch (b / 16) % 4 {
				case 1:
					next = restPolicy(t, true)
					next.Revision = store.state.Revision + 1
				case 2:
					next.Policy.Rules[0].Mode, next.Policy.Rules[0].Wait = "execute", nil
				case 3:
					fills := 3
					next.Policy.Rules[0].Mode, next.Policy.Rules[0].Wait, next.Policy.Rules[0].Fills = "split", nil, &fills
				}
				if next.Policy.Rules[0].PriceVariant != "" && b&128 != 0 {
					next.Policy.Rules[0].PriceVariant = "best"
				}
				store.state = next
			case 5:
				x.clock.set(x.clock.now().Add(5 * time.Second))
				x.build.Quotes.(*testQuotes).snapshots[0].AsOf = x.clock.now()
				for id, timer := range x.timers {
					want := x.orders[id]
					if want.terminal {
						select {
						case timer.ticks <- x.clock.now():
						default:
						}
						continue
					}
					timer.ticks <- x.clock.now()
					if x.clock.now().Before(want.deadline) {
						x.timers[id] = x.clock.next(t)
					} else {
						nextEvent(t, x.events)
						want.terminal = true
						x.orders[id] = want
					}
				}
			case 6:
				x.cancel()
				x.c.Close()
				for _, timer := range x.timers {
					select {
					case timer.ticks <- x.clock.now():
					default:
					}
				}
				x.active = false
				x.orders = map[string]expected{}
			case 7:
				if !x.active {
					x.c, x.events, x.cancel = buildRestConnector(t, x.build, x.clock)
					x.active = true
					x.timers = map[string]*testRestTimer{}
				}
			}
			for _, other := range connections {
				check(other)
			}
		}
	})
}

type testQuotes struct {
	snapshots []marketdata.QuoteSnapshot
	onRead    func()
}

func (q *testQuotes) QuoteSnapshots() []marketdata.QuoteSnapshot {
	if q.onRead != nil {
		q.onRead()
	}
	return q.snapshots
}

type testPolicyStore struct {
	state   domain.TestExecutionPolicyState
	reads   int
	err     error
	onAsset func()
}

func (s *testPolicyStore) GetTestExecutionPolicy(context.Context, domain.ExternalID) (domain.TestExecutionPolicyState, error) {
	s.reads++
	return s.state, s.err
}

func (s *testPolicyStore) GetAsset(_ context.Context, code string) (domain.Asset, bool, error) {
	if s.onAsset != nil {
		s.onAsset()
	}
	ids := map[string]domain.EngineAssetID{"AAPL": 1, "USD": 2}
	id, found := ids[code]
	return domain.Asset{Code: code, EngineAssetID: id}, found, nil
}

var testNow = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

func executePolicy(t *testing.T) domain.TestExecutionPolicyState {
	t.Helper()
	mask, err := domain.ParseInstrumentMask("AAPL", "USD")
	tradingE2EMust(t, err)
	return domain.TestExecutionPolicyState{Revision: 1, Policy: domain.TestExecutionPolicy{
		Rules: []domain.TestExecutionRule{{Mask: mask, Mode: "execute", PriceVariant: "normal"}},
	}}
}

func testBuildContext(t *testing.T) fwtrading.BuildContext {
	t.Helper()
	return fwtrading.BuildContext{Connection: domain.TradingConnection{
		ExternalID: "connection", Provider: "execution", Mode: domain.TradingModePaper,
		Credentials: "{}", Enabled: true}, Quotes: &testQuotes{},
		Store: &testPolicyStore{state: executePolicy(t)}}
}

func buildTestConnector(t *testing.T, build fwtrading.BuildContext) fwtrading.Connector {
	t.Helper()
	build.Schedule = func(context.Context, time.Time, func(time.Time)) (func() bool, error) {
		t.Fatal("execute scheduled a timer")
		return nil, nil
	}
	c, err := newTestConnector(build, func() time.Time { return testNow })
	tradingE2EMust(t, err)
	t.Cleanup(c.Close)
	return c
}

func TestTestConnectorMissingClientOrderIDIsInternal(t *testing.T) {
	connector := buildTestConnector(t, testBuildContext(t))
	order := testExecutionOrder()
	order.ClientOrderID = ""
	_, err := connector.Send(context.Background(), order)
	if !internalFailureAnswer(err) {
		t.Fatalf("missing runtime-generated client order id = %v, want internal error", err)
	}
}

func testExecutionOrder() fwtrading.Order {
	return fwtrading.Order{ClientOrderID: "client", Symbol: "opaque-route-id",
		BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, Quantity: "2", Route: "{}"}
}

func requireExecutionName(t *testing.T, field, value string) {
	t.Helper()
	lower := strings.ToLower(value)
	if !strings.Contains(lower, "execution") || strings.Contains(lower, "test") || strings.Contains(lower, "simulator") {
		t.Errorf("%s = %q, want execution naming without test or simulator", field, value)
	}
}

func TestExecutionProviderModesAndIDs(t *testing.T) {
	for _, mode := range []domain.TradingMode{domain.TradingModePaper, domain.TradingModeLive} {
		t.Run(string(mode), func(t *testing.T) {
			build := testBuildContext(t)
			build.Connection.Provider, build.Connection.Mode = "execution", mode
			c, err := ExecutionProvider().Build(build)
			if err != nil {
				t.Fatalf("building execution in %s mode: %v", mode, err)
			}
			t.Cleanup(c.Close)
			ctx := context.Background()
			account, err := c.(fwtrading.AccountChecker).CheckAccount(ctx)
			tradingE2EMust(t, err)
			name, suffix, found := strings.Cut(account.Identity, ":")
			requireExecutionName(t, "venue identity provider", name)
			if name != "execution" || !found || len(suffix) != domain.ExternalIDStringLen {
				t.Errorf("venue identity = %q, want execution:<id>", account.Identity)
			}
			for _, kind := range []domain.OrderAmountKind{domain.OrderAmountKindQuantity, domain.OrderAmountKindVolume} {
				order := testExecutionOrder()
				order.ClientOrderID = string(kind)
				order.AmountKind, order.LimitPrice = kind, "100"
				if !ExecutionProvider().VolumeOrders {
					t.Fatal("execution provider does not advertise volume orders")
				}
				tradingE2EMust(t, c.(fwtrading.PreChecker).PreCheck(ctx, order))
				ack, err := c.Send(ctx, order)
				tradingE2EMust(t, err)
				requireExecutionName(t, "venue order ID", ack.VenueOrderID)
				if want := "execution:connection:" + order.ClientOrderID; ack.VenueOrderID != want {
					t.Errorf("venue order ID = %q, want %q", ack.VenueOrderID, want)
				}
				snapshot, found, err := c.Lookup(ctx, fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
				tradingE2EMust(t, err)
				want := "2"
				if kind == domain.OrderAmountKindVolume {
					want = "0.02"
				}
				if !found || len(snapshot.Fills) != 1 || snapshot.Fills[0].Quantity != want {
					t.Fatalf("%s in %s: snapshot = %+v, want fill %s", kind, mode, snapshot, want)
				}
			}
		})
	}
}

func TestExecutionProviderRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, suffix, message string
	}{
		{"missing asset", "quote_invalid", "Execution asset identity is missing: MISSING"},
		{"no rule", "policy_no_match", "Unknown execution symbol: AAPL/USD"},
		{"invalid quantity", "quantity_invalid", "Execution quantity is invalid: "},
		{"deadline overflow", "deadline_overflow", "Execution rest deadline overflow"},
		{"ordinal overflow", "policy_ordinal_overflow", "Execution policy order counter overflow"},
		{"even order", "policy_even_rejected", "Execution policy rejected every second order"},
		{"split", "split_unrepresentable", "Execution split is unrepresentable: "},
		{"missing quote", "quote_missing", "Execution quote is missing"},
		{"ambiguous quotes", "quote_ambiguous", "Execution quote is ambiguous: feed/symbol, feed/second"},
		{"zero timestamp", "quote_invalid", "Execution quote has no source timestamp"},
		{"stale quote", "quote_stale", "Execution quote is stale"},
		{"invalid inverse", "quote_invalid", "Execution inverse quote is invalid"},
		{"missing ask", "quote_side_missing", "Execution quote for AAPL/USD has no ask: feed/symbol"},
		{"invalid price", "quote_invalid", "Execution price is invalid: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := testBuildContext(t)
			build.Connection.Provider, build.Connection.Mode = "execution", domain.TradingModeLive
			store := build.Store.(*testPolicyStore)
			clock := newTestRestClock()
			order := testExecutionOrder()
			quote := directTestQuote()
			quotes := []marketdata.QuoteSnapshot{quote}
			switch tc.name {
			case "missing asset":
				order.BaseAsset = "MISSING"
				mask, err := domain.ParseInstrumentMask("MISSING", "USD")
				tradingE2EMust(t, err)
				store.state.Policy.Rules[0].Mask = mask
			case "no rule":
				store.state.Policy.Rules = nil
			case "invalid quantity":
				order.Quantity = "invalid"
			case "deadline overflow":
				store.state = restPolicy(t, false)
				clock.set(time.Unix(math.MaxInt64-62135596800, 0))
			case "ordinal overflow", "even order":
				store.state.Policy.Rules[0].Mode = "reject_even"
			case "split":
				fills := 3
				store.state.Policy.Rules[0].Mode = "split"
				store.state.Policy.Rules[0].Fills = &fills
			case "missing quote":
				quotes = nil
			case "ambiguous quotes":
				quote.ExternalSymbol = "second"
				quotes = append(quotes, quote)
			case "zero timestamp":
				quotes[0].AsOf = time.Time{}
			case "stale quote":
				quotes[0].AsOf = testNow.Add(-marketdata.FreshnessTTL)
			case "invalid inverse":
				quotes[0].BaseAssetID, quotes[0].QuoteAssetID = 2, 1
				quotes[0].Bid, quotes[0].Ask = "", "invalid"
			case "missing ask":
				quotes[0].Ask = ""
			case "invalid price":
				order.LimitPrice = "invalid"
			}
			build.Quotes.(*testQuotes).snapshots = quotes
			c, _, _ := buildRestConnector(t, build, clock)
			ctx := context.Background()
			if tc.name == "ordinal overflow" || tc.name == "even order" {
				first := order
				first.ClientOrderID = "first"
				_, err := c.Send(ctx, first)
				tradingE2EMust(t, err)
				if tc.name == "ordinal overflow" {
					c.ordinal = math.MaxUint64
				}
			}
			_, err := c.Send(ctx, order)
			var refusal *fwtrading.TestExecutionRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("send error = %v, want execution_%s refusal", err, tc.suffix)
			}
			requireExecutionName(t, "refusal code", refusal.Code)
			requireExecutionName(t, "refusal message", refusal.Message)
			if want := "execution_" + tc.suffix; refusal.Code != want {
				t.Errorf("refusal code = %q, want %q", refusal.Code, want)
			}
			if !strings.HasPrefix(refusal.Message, tc.message) {
				t.Errorf("refusal message = %q, want prefix %q", refusal.Message, tc.message)
			}
		})
	}
}

func TestExecutionProviderDiagnostic(t *testing.T) {
	build := testBuildContext(t)
	build.Connection.Provider, build.Connection.Mode = "execution", domain.TradingModeLive
	build.Store.(*testPolicyStore).state = restPolicy(t, false)
	clock := newTestRestClock()
	c, events, _ := buildRestConnector(t, build, clock)
	diagnostics := make(chan health.Diagnostic, 1)
	c.SetDiagnosticReporter(func(d health.Diagnostic) { diagnostics <- d })
	_, err := c.Send(context.Background(), testExecutionOrder())
	tradingE2EMust(t, err)
	timer := clock.next(t)
	clock.set(testNow.Add(10 * time.Second))
	timer.ticks <- clock.now()
	nextEvent(t, events)
	select {
	case d := <-diagnostics:
		requireExecutionName(t, "diagnostic title", d.Title)
		requireExecutionName(t, "diagnostic code", d.Code)
		requireExecutionName(t, "diagnostic detail", d.Detail)
		if d.Title != "Execution order cancelled" || d.Code != "execution_quote_missing" || d.Detail != "Execution quote is missing" {
			t.Errorf("missing quote diagnostic = %+v", d)
		}
	default:
		t.Fatal("delayed execution diagnostic missing")
	}
}

func directTestQuote() marketdata.QuoteSnapshot {
	return marketdata.QuoteSnapshot{BaseAssetID: 1, QuoteAssetID: 2,
		MarketDataQuote: domain.MarketDataQuote{Instance: "feed", ExternalSymbol: "symbol",
			AsOf: testNow, ReceivedAt: testNow, Bid: "99", Ask: "101"}}
}

func TestTestConnectorPrices(t *testing.T) {
	for _, side := range []domain.OrderSide{domain.OrderSideBuy, domain.OrderSideSell} {
		for _, variant := range []domain.TestPriceVariant{"normal", "best", "worst"} {
			t.Run(string(side)+"/"+string(variant), func(t *testing.T) {
				build := testBuildContext(t)
				build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{directTestQuote()}
				build.Store.(*testPolicyStore).state.Policy.Rules[0].PriceVariant = variant
				c := buildTestConnector(t, build)
				order := testExecutionOrder()
				order.Side = side
				_, err := c.Send(context.Background(), order)
				tradingE2EMust(t, err)
				snapshot, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
				requireTestBookLookup(t, found, err)
				want := "101"
				if (side == domain.OrderSideSell) != (variant == "best") {
					want = "99"
				}
				if !found || len(snapshot.Fills) != 1 || snapshot.Fills[0].Price != want ||
					snapshot.Fills[0].Quantity != "2" || !snapshot.Fills[0].Final || snapshot.Fills[0].LeavesQuantity != "0" {
					t.Fatalf("execution = %+v, want price %s", snapshot, want)
				}
			})
		}
	}
	t.Run("limit without quotes", func(t *testing.T) {
		build := testBuildContext(t)
		build.Quotes.(*testQuotes).onRead = func() { t.Fatal("limit read quotes") }
		c := buildTestConnector(t, build)
		order := testExecutionOrder()
		order.LimitPrice = "105"
		_, err := c.Send(context.Background(), order)
		tradingE2EMust(t, err)
		snapshot, _, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
		tradingE2EMust(t, err)
		if len(snapshot.Fills) != 1 || snapshot.Fills[0].Price != "105" {
			t.Fatalf("limit execution = %+v", snapshot)
		}
	})
}

func TestTestConnectorExponentPrice(t *testing.T) {
	c := buildTestConnector(t, testBuildContext(t))
	order := testExecutionOrder()
	order.LimitPrice = "1e3"
	_, err := c.Send(context.Background(), order)
	assertTestRefusal(t, err, "execution_quote_invalid", []int{0})
}

func TestTestConnectorQuoteSelection(t *testing.T) {
	direct := directTestQuote()
	inverse := direct
	inverse.BaseAssetID, inverse.QuoteAssetID = 2, 1
	inverse.Bid, inverse.Ask = "0.01", "0.02"
	mark := direct
	mark.Bid, mark.Ask, mark.Mark = "", "", "100"
	second := direct
	second.ExternalSymbol, second.ReceivedAt = "second", testNow.Add(time.Hour)
	for _, tc := range []struct {
		name   string
		quotes []marketdata.QuoteSnapshot
		side   domain.OrderSide
		price  string
		code   string
	}{
		{"missing", nil, domain.OrderSideBuy, "", "execution_quote_missing"},
		{"mark only", []marketdata.QuoteSnapshot{mark}, domain.OrderSideBuy, "", "execution_quote_side_missing"},
		{"direct beats inverse", []marketdata.QuoteSnapshot{inverse, direct}, domain.OrderSideBuy, "101", ""},
		{"inverse buy", []marketdata.QuoteSnapshot{inverse}, domain.OrderSideBuy, "100", ""},
		{"inverse sell", []marketdata.QuoteSnapshot{inverse}, domain.OrderSideSell, "50", ""},
		{"ambiguous", []marketdata.QuoteSnapshot{direct, second}, domain.OrderSideBuy, "", "execution_quote_ambiguous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := testBuildContext(t)
			build.Quotes.(*testQuotes).snapshots = tc.quotes
			c := buildTestConnector(t, build)
			order := testExecutionOrder()
			order.Side = tc.side
			_, err := c.Send(context.Background(), order)
			snapshot, found, lookupErr := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
			requireTestBookLookup(t, found, lookupErr)
			if !found || snapshot.VenueOrderID != "execution:connection:client" {
				t.Fatalf("snapshot = %+v, found=%v", snapshot, found)
			}
			if tc.code != "" {
				refusal := requireTestRefusal(t, err, tc.code, []int{0})
				if tc.code == "execution_quote_ambiguous" && (!strings.Contains(refusal.Message, "feed/symbol") || !strings.Contains(refusal.Message, "feed/second")) {
					t.Fatal("ambiguity omitted its sources")
				}
				if len(snapshot.Fills) != 0 || snapshot.FilledQuantity != "0" || snapshot.Status != fwtrading.VenueStatusCancelled {
					t.Fatalf("refusal invented execution: %+v", snapshot)
				}
			} else {
				tradingE2EMust(t, err)
				if len(snapshot.Fills) != 1 || snapshot.Fills[0].Price != tc.price {
					t.Fatalf("execution = %+v, want price %s", snapshot, tc.price)
				}
			}
		})
	}
}

func TestTestConnectorFreshness(t *testing.T) {
	for _, inverse := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			asOf time.Time
			code string
		}{
			{"within", testNow.Add(-marketdata.FreshnessTTL + time.Nanosecond), ""},
			{"boundary", testNow.Add(-marketdata.FreshnessTTL), "execution_quote_stale"},
			{"past", testNow.Add(-marketdata.FreshnessTTL - time.Nanosecond), "execution_quote_stale"},
			{"future", testNow.Add(time.Second), ""},
			{"zero", time.Time{}, "execution_quote_invalid"},
		} {
			name := tc.name
			if inverse {
				name += "/inverse"
			}
			t.Run(name, func(t *testing.T) {
				quote := directTestQuote()
				quote.AsOf = tc.asOf
				if inverse {
					quote.BaseAssetID, quote.QuoteAssetID = 2, 1
					quote.Bid, quote.Ask = "0.01", "0.02"
				}
				build := testBuildContext(t)
				build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{quote}
				c := buildTestConnector(t, build)
				_, err := c.Send(context.Background(), testExecutionOrder())
				if tc.code != "" {
					assertTestRefusal(t, err, tc.code, []int{0})
				} else {
					tradingE2EMust(t, err)
				}
			})
		}
	}
}

func assertTestRefusal(t *testing.T, err error, code string, indexes []int) {
	t.Helper()
	var refusal *fwtrading.TestExecutionRefusal
	if !errors.As(err, &refusal) || !errors.Is(err, fwtrading.ErrRejected) {
		t.Fatalf("refusal = %v, want %s", err, code)
	}
	if refusal.Code != code || refusal.BaseAsset != "AAPL" || refusal.QuoteAsset != "USD" || !reflect.DeepEqual(refusal.RuleIndexes, indexes) {
		t.Fatalf("refusal = %+v, want %s indexes %v", refusal, code, indexes)
	}
}

// requireTestRefusal asserts the refusal like assertTestRefusal and returns it
// for a test that inspects or mutates it.
func requireTestRefusal(t *testing.T, err error, code string, indexes []int) *fwtrading.TestExecutionRefusal {
	t.Helper()
	assertTestRefusal(t, err, code, indexes)
	var refusal *fwtrading.TestExecutionRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("refusal = %v, want %s", err, code)
	}
	return refusal
}

func TestTestConnectorFirstMatchingSymbol(t *testing.T) {
	for _, masks := range [][]string{{"*", "AAPL"}, {"AAPL", "*"}, {"MSFT", "A*", "*"}} {
		t.Run(strings.Join(masks, ","), func(t *testing.T) {
			build := testBuildContext(t)
			store := build.Store.(*testPolicyStore)
			store.state.Policy.Rules = nil
			first := -1
			for i, mask := range masks {
				mode := domain.TestExecutionMode("execute")
				variant := domain.TestPriceVariant("normal")
				var wait *domain.TestExecutionWait
				if first >= 0 {
					mode = "rest"
					variant = ""
					wait = &domain.TestExecutionWait{Kind: "infinite"}
				} else if mask != "MSFT" {
					first = i
				}
				parsed, err := domain.ParseInstrumentMask(mask, "USD")
				tradingE2EMust(t, err)
				store.state.Policy.Rules = append(store.state.Policy.Rules, domain.TestExecutionRule{
					Mask: parsed,
					Mode: mode, PriceVariant: variant, Wait: wait,
				})
			}
			c := buildTestConnector(t, build)
			order := testExecutionOrder()
			order.LimitPrice = "105"
			_, err := c.Send(context.Background(), order)
			tradingE2EMust(t, err)
			snapshot, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
			requireTestBookLookup(t, found, err)
			if !found || snapshot.Status != fwtrading.VenueStatusFilled || c.(*testConnector).book[order.ClientOrderID].ruleIndex != first {
				t.Fatalf("first matching rule %d was not executed: %+v", first, snapshot)
			}
		})
	}
}

func TestTestConnectorRetriesAndLookup(t *testing.T) {
	for _, outcome := range []string{"execute", "no_match", "overlap"} {
		t.Run(outcome, func(t *testing.T) {
			build := testBuildContext(t)
			st := build.Store.(*testPolicyStore)
			switch outcome {
			case "no_match":
				st.state.Policy.Rules = []domain.TestExecutionRule{}
			case "overlap":
				st.state.Policy.Rules = append(st.state.Policy.Rules, st.state.Policy.Rules[0])
			}
			c := buildTestConnector(t, build)
			order := testExecutionOrder()
			order.LimitPrice = "105"
			ack, err := c.Send(context.Background(), order)
			switch outcome {
			case "execute", "overlap":
				tradingE2EMust(t, err)
			case "no_match":
				assertTestRefusal(t, err, "execution_policy_no_match", []int{})
			}
			st.state.Policy.Rules = nil
			st.err = errors.New("a retry must not re-read policy")
			retryAck, retryErr := c.Send(context.Background(), order)
			if retryAck != ack || (err == nil) != (retryErr == nil) || st.reads != 1 {
				t.Fatalf("retry = %+v %v, policy reads %d", retryAck, retryErr, st.reads)
			}
			snapshot, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
			requireTestBookLookup(t, found, err)
			if !found || (outcome != "no_match" && len(snapshot.Fills) != 1) {
				t.Fatalf("retry snapshot = %+v", snapshot)
			}
			if len(snapshot.Fills) != 0 {
				snapshot.Fills[0].Price = "999"
				copy, _, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
				tradingE2EMust(t, err)
				if copy.Fills[0].Price != "105" {
					t.Fatal("Lookup shared its fills")
				}
			}
			order.Quantity = "3"
			if _, err := c.Send(context.Background(), order); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("conflicting retry = %v", err)
			}
			c.(interface{ ReleaseOrder(string) }).ReleaseOrder(order.ClientOrderID)
			c.(interface{ ReleaseOrder(string) }).ReleaseOrder(order.ClientOrderID)
			snapshot, found, err = c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
			requireTestBookLookup(t, found, err)
			if found || !reflect.DeepEqual(snapshot, fwtrading.Snapshot{}) {
				t.Fatalf("missing Lookup = %+v, %v", snapshot, found)
			}
		})
	}
}

func TestTestConnectorAcceptanceContext(t *testing.T) {
	for _, when := range []string{"before", "asset read", "transient", "after acceptance"} {
		t.Run(when, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			build := testBuildContext(t)
			build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{directTestQuote()}
			switch when {
			case "before":
				cancel()
			case "asset read":
				build.Store.(*testPolicyStore).onAsset = cancel
			case "transient":
				build.Store.(*testPolicyStore).err = errors.New("temporary store failure")
			case "after acceptance":
				build.Quotes.(*testQuotes).onRead = cancel
			}
			c := buildTestConnector(t, build)
			ack, err := c.Send(ctx, testExecutionOrder())
			_, found, lookupErr := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: "client"})
			requireTestBookLookup(t, found, lookupErr)
			if when == "after acceptance" {
				if err != nil || !found || ack.VenueOrderID == "" {
					t.Fatalf("accepted outcome lost to cancellation: %+v %v found=%v", ack, err, found)
				}
			} else if err == nil || found {
				t.Fatalf("pre-acceptance error left an entry: %v found=%v", err, found)
			}
		})
	}
}

func TestExecutionProviderValidationAndDisabledSubscribe(t *testing.T) {
	provider := ExecutionProvider()
	if provider.Type != "execution" || provider.Title != "Execution" || !provider.VolumeOrders || !provider.ExecutionPolicy ||
		provider.VenueAccounts || provider.UnlinkedFees || provider.VerifiesSymbols || provider.SearchesSymbols {
		t.Fatalf("execution provider capabilities = %+v", provider)
	}
	for _, invalid := range []string{"Quotes", "Store", "credentials"} {
		t.Run(invalid, func(t *testing.T) {
			build := testBuildContext(t)
			switch invalid {
			case "Quotes":
				build.Quotes = nil
			case "Store":
				build.Store = nil
			case "credentials":
				build.Connection.Credentials = `{"token":"secret"}`
			}
			if c, err := ExecutionProvider().Build(build); err == nil {
				c.Close()
				t.Fatal("invalid Build accepted")
			} else if invalid == "credentials" && (domain.ValidationPointer(err) != "/credentials/token" || domain.ValidationConstraint(err) != "forbidden") {
				t.Fatalf("credential error = %v", err)
			}
		})
	}
	build := testBuildContext(t)
	build.Connection.Enabled = false
	c := buildTestConnector(t, build)
	checker := c.(fwtrading.AccountChecker)
	first, err := checker.CheckAccount(context.Background())
	tradingE2EMust(t, err)
	second, err := checker.CheckAccount(context.Background())
	tradingE2EMust(t, err)
	if !strings.HasPrefix(first.Identity, "execution:") || first.Identity == second.Identity {
		t.Fatalf("identities = %+v, %+v", first, second)
	}
	volumeOrder := testExecutionOrder()
	volumeOrder.AmountKind = domain.OrderAmountKindVolume
	volumeOrder.LimitPrice = "2"
	tradingE2EMust(t, c.(fwtrading.PreChecker).PreCheck(t.Context(), volumeOrder))
	for _, kind := range []string{"unknown", "route"} {
		order := testExecutionOrder()
		if kind == "unknown" {
			order.AmountKind = "unknown"
		} else {
			order.Route = `{"timeInForce":"day"}`
		}
		err := c.(fwtrading.PreChecker).PreCheck(context.Background(), order)
		if err == nil || !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("%s pre-check = %v", kind, err)
		}
		if kind == "unknown" && (!errors.Is(err, fwtrading.ErrUnsupported) || domain.ValidationPointer(err) != "/amountKind" || domain.ValidationConstraint(err) != "enum") {
			t.Fatalf("volume pre-check = %v", err)
		}
		if kind == "route" && domain.ValidationConstraint(err) != "forbidden" {
			t.Fatalf("route pre-check = %v", err)
		}
	}
	if build.Store.(*testPolicyStore).reads != 0 {
		t.Fatal("Build/CheckAccount/PreCheck read the policy")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events, err := c.Subscribe(ctx)
	tradingE2EMust(t, err)
	event := <-events // Stream connects for reconciliation.
	if event.Kind != fwtrading.EventConnected {
		t.Fatalf("first event = %+v", event)
	}
}

func testSplitOracle(t testing.TB, raw string, n int) ([]string, bool) {
	t.Helper()
	value, err := decimal.NewFromString(raw)
	if err != nil {
		t.Fatal(err)
	}
	exponent := value.Exponent()
	units := value.Coefficient()
	if exponent > 0 {
		units.Mul(units, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil))
		exponent = 0
	}
	if units.Cmp(big.NewInt(int64(n))) < 0 {
		return nil, false
	}
	// The ith chunk is ceil((U-i)/n), independently of QuoRem.
	want := make([]string, n)
	for i := range want {
		numerator := new(big.Int).Add(units, big.NewInt(int64(n-1-i)))
		coefficient := new(big.Int).Quo(numerator, big.NewInt(int64(n)))
		want[i] = decimal.NewFromBigInt(coefficient, exponent).StringFixed(-exponent)
	}
	return want, true
}

func checkTestSplit(t *testing.T, raw string, n int, percent string) {
	t.Helper()
	build := testBuildContext(t)
	rule := &build.Store.(*testPolicyStore).state.Policy.Rules[0]
	rule.Mode, rule.Fills = "split", &n
	reads := 0
	build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{directTestQuote()}
	build.Quotes.(*testQuotes).onRead = func() { reads++ }
	c := buildTestConnector(t, build)
	order := testExecutionOrder()
	order.Quantity = raw
	price, wantReads := "101", 1
	if percent != "" {
		rule.CommissionPercent = &percent
		order.LimitPrice, price, wantReads = "1", "1", 0
	}
	_, err := c.Send(context.Background(), order)
	snapshot, found, lookupErr := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
	requireTestBookLookup(t, found, lookupErr)
	if !found {
		t.Fatal("split result missing from book")
	}
	want, representable := testSplitOracle(t, raw, n)
	if !representable {
		assertTestRefusal(t, err, "execution_split_unrepresentable", []int{0})
		if len(snapshot.Fills) != 0 || snapshot.FilledQuantity != "0" || snapshot.Status != fwtrading.VenueStatusCancelled {
			t.Fatalf("refused split emitted fills: %+v", snapshot)
		}
		return
	}
	tradingE2EMust(t, err)
	if snapshot.Status != fwtrading.VenueStatusFilled || len(snapshot.Fills) != n || reads != wantReads {
		t.Fatalf("split result = %+v, quote reads = %d", snapshot, reads)
	}
	total := decimal.RequireFromString(raw)
	sum := decimal.Zero
	for i, fill := range snapshot.Fills {
		sum = sum.Add(decimal.RequireFromString(want[i]))
		leaves := total.Sub(sum)
		if fill.Quantity != want[i] || !decimal.RequireFromString(fill.CumQuantity).Equal(sum) ||
			!decimal.RequireFromString(fill.LeavesQuantity).Equal(leaves) ||
			fill.Final != (i == n-1) || fill.Price != price || (percent == "" && fill.Commission != nil) ||
			!fill.At.Equal(testNow) {
			t.Fatalf("fill %d = %+v, want %s cum %s leaves %s", i, fill, want[i], sum, leaves)
		}
		if percent != "" {
			assertTestCommissionInvariant(t, fill, percent)
		}
		if i < n-1 && !leaves.IsPositive() {
			t.Fatal("partial report has no positive leaves")
		}
		if fill.Final && fill.LeavesQuantity != "0" {
			t.Fatal("final report leaves is not zero")
		}
	}
	if !sum.Equal(total) {
		t.Fatalf("split sum = %s, want %s", sum, total)
	}
}

func TestTestConnectorVolume(t *testing.T) {
	for _, tc := range []struct {
		name, volume, limit, ask, wantQuantity, wantCode string
		split                                            bool
	}{
		{name: "market", volume: "1000", ask: "32000", wantQuantity: "0.03125"},
		{name: "limit", volume: "1000", limit: "-12500", wantQuantity: "0.08"},
		{name: "split", volume: "1000", limit: "200", wantQuantity: "5", split: true},
		{name: "recurring", volume: "1", ask: "3", wantQuantity: "0.3333333333333333333333333333"},
		{name: "real price", volume: "1000", ask: "63412.57", wantQuantity: "0.0157697440744003909634950925"},
		// The nearest quotients end in 7 and 6 and cost more than the volume.
		{name: "rounded down", volume: "2", ask: "3", wantQuantity: "0.6666666666666666666666666666"},
		{name: "rounded down wide", volume: "100", limit: "-7", wantQuantity: "14.285714285714285714285714285"},
		// The nearest quotient is 1.
		{name: "rounded down across digits", volume: "79228162514264337593543950334", limit: "79228162514264337593543950335",
			wantQuantity: "0.9999999999999999999999999999"},
		{name: "no quote", volume: "1000", wantCode: "execution_quote_missing"},
		{name: "zero", volume: "1000", ask: "0", wantCode: "execution_volume_quantity_invalid"},
		{name: "malformed price", volume: "1000", ask: "x", wantCode: "execution_quote_invalid"},
		{name: "underflow", volume: "0.0000000000000000000000000001", ask: "100", wantCode: "execution_volume_quantity_invalid"},
		{name: "rounded down to zero", volume: "0.0000000000000000000000000002", ask: "3", wantCode: "execution_volume_quantity_invalid"},
		{name: "overflow", volume: "79228162514264337593543950335", ask: "0.1", wantCode: "execution_volume_quantity_invalid"},
		{name: "zero limit", volume: "1000", limit: "0", wantCode: "execution_volume_quantity_invalid"},
		{name: "malformed volume", volume: "x", limit: "1", wantCode: "execution_volume_quantity_invalid"},
		{name: "malformed market volume", volume: "x", ask: "101", wantCode: "execution_volume_quantity_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := testBuildContext(t)
			if tc.ask != "" {
				q := directTestQuote()
				q.Ask = tc.ask
				build.Quotes.(*testQuotes).snapshots = []marketdata.QuoteSnapshot{q}
			}
			if tc.split {
				count := 2
				rule := &build.Store.(*testPolicyStore).state.Policy.Rules[0]
				rule.Mode, rule.Fills = "split", &count
			}
			c := buildTestConnector(t, build)
			order := testExecutionOrder()
			order.AmountKind, order.Quantity, order.LimitPrice = domain.OrderAmountKindVolume, tc.volume, tc.limit
			preErr := c.(fwtrading.PreChecker).PreCheck(t.Context(), order)
			ack, err := c.Send(t.Context(), order)
			if tc.limit == "" {
				var before, sent *fwtrading.TestExecutionRefusal
				errors.As(preErr, &before)
				errors.As(err, &sent)
				if !reflect.DeepEqual(before, sent) {
					t.Fatalf("pre-check refusal = %+v, send refusal = %+v", before, sent)
				}
			} else {
				tradingE2EMust(t, preErr)
			}
			if tc.wantCode != "" {
				var refusal *fwtrading.TestExecutionRefusal
				if !errors.As(err, &refusal) || refusal.Code != tc.wantCode || ack.VenueOrderID != "" {
					t.Fatalf("ack=%+v refusal=%v, want %s", ack, err, tc.wantCode)
				}
				requireExecutionName(t, "volume refusal message", refusal.Message)
				return
			}
			tradingE2EMust(t, err)
			snapshot, found, err := c.Lookup(t.Context(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
			requireTestBookLookup(t, found, err)
			want := decimal.RequireFromString(tc.wantQuantity)
			total := decimal.Zero
			for _, fill := range snapshot.Fills {
				total = total.Add(decimal.RequireFromString(fill.Quantity))
			}
			if !total.Equal(want) || !decimal.RequireFromString(snapshot.FilledQuantity).Equal(want) ||
				(tc.split && len(snapshot.Fills) != 2) {
				t.Fatalf("snapshot = %+v, want %s", snapshot, want)
			}
		})
	}
}

func TestTestConnectorVolumePreCheckReadsOnly(t *testing.T) {
	fills := 2
	for _, rule := range []domain.TestExecutionRule{
		{Mode: "reject_even"}, {Mode: "split", Fills: &fills}, {Mode: "rest", Wait: &domain.TestExecutionWait{Kind: "infinite"}},
	} {
		t.Run(string(rule.Mode), func(t *testing.T) {
			build := testBuildContext(t)
			rules := build.Store.(*testPolicyStore).state.Policy.Rules
			rule.Mask, rule.PriceVariant = rules[0].Mask, rules[0].PriceVariant
			rules[0] = rule
			quotes := build.Quotes.(*testQuotes)
			c := buildTestConnector(t, build).(*testConnector)
			order := testExecutionOrder()
			order.AmountKind, order.Quantity = domain.OrderAmountKindVolume, "1010"
			for _, ask := range []string{"101", "", "0", "101"} {
				quote := directTestQuote()
				quote.Ask = ask
				quotes.snapshots = []marketdata.QuoteSnapshot{quote}
				err := c.PreCheck(t.Context(), order)
				if refused := errors.Is(err, fwtrading.ErrRejected); refused != (rule.Mode != "rest" && ask != "101") || !refused && err != nil {
					t.Fatalf("pre-check with ask %q = %v", ask, err)
				}
			}
			if len(c.book) != 0 || len(c.events) != 0 || c.ordinal != 0 || c.currentRevision != 0 {
				t.Fatalf("pre-check changed the connector: book %v, events %v, ordinal %d", c.book, c.events, c.ordinal)
			}
			_, err := c.Send(t.Context(), order)
			tradingE2EMust(t, err) // The first counted order executes.
		})
	}
}

func assertTestCommissionInvariant(t *testing.T, fill fwtrading.Fill, percent string) {
	t.Helper()
	price, err := param.NewPriceFromString(fill.Price)
	tradingE2EMust(t, err)
	quantity, err := param.NewQuantityFromString(fill.Quantity)
	tradingE2EMust(t, err)
	cost, err := price.CalculateVolume(quantity)
	tradingE2EMust(t, err)
	exact := cost.Decimal().Mul(decimal.RequireFromString(percent).Shift(-2))
	if fill.Commission == nil {
		if fill.CommissionLeg != "" || exact.GreaterThanOrEqual(decimal.New(1, -28)) {
			t.Fatalf("missing commission for %+v, exact %s", fill, exact)
		}
		return
	}
	text := fill.Commission.Amount
	amount, err := domain.ParseEngineDecimal(text)
	tradingE2EMust(t, err)
	// One SDK unit, including a possible carry at the 96-bit boundary.
	tolerance := decimal.New(1, -28)
	for exact.Shift(-tolerance.Exponent()).Ceil().BigInt().BitLen() > 96 {
		tolerance = tolerance.Shift(1)
	}
	if len(text) > 40 || !amount.IsPositive() || amount.GreaterThan(cost.Decimal()) || amount.Sub(exact).Abs().GreaterThan(tolerance) ||
		fill.Commission.Currency != "USD" || fill.CommissionLeg != fwtrading.CommissionLegQuote {
		t.Fatalf("commission = %+v, cost %s exact %s", fill, cost, exact)
	}
}

// The quantity is checked against integer division and the plan against the
// budget left after each fill's SDK cost.
func FuzzTestVolumeFills(f *testing.F) {
	for _, seed := range []struct {
		volume, price int64
		fills         uint8
	}{
		{100000, 6341257, 1}, {200, 300, 1}, {29600, 4215, 3}, {32800, -9218, 3}, {33800, 11903, 3},
		{22800, 9591, 3}, {43500, 10463, 3}, {80300, 9693, 3}, {80300, 9783, 2}, {100000, 1, 2},
	} {
		f.Add(seed.volume, uint8(2), seed.price, uint8(2), seed.fills)
	}
	// One last-place unit of cost buys very many units of quantity here.
	f.Add(int64(29600), uint8(7), int64(4215), uint8(9), uint8(2))
	f.Add(int64(1), uint8(11), int64(3), uint8(0), uint8(1))
	f.Fuzz(func(t *testing.T, volumeUnits int64, volumeScale uint8, priceUnits int64, priceScale, fills uint8) {
		volume := decimal.New(volumeUnits, -int32(volumeScale%12))
		price := decimal.New(priceUnits, -int32(priceScale%12))
		if !volume.IsPositive() || price.IsZero() {
			t.Skip()
		}
		quotient := new(big.Rat).Quo(volume.Rat(), price.Abs().Rat())
		limit := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(1))
		scale := int32(28)
		units := new(big.Int)
		for ; ; scale-- {
			scaled := new(big.Rat).Mul(quotient, decimal.New(1, scale).Rat())
			units.Quo(scaled.Num(), scaled.Denom())
			if units.Cmp(limit) <= 0 {
				break
			}
		}
		want := decimal.NewFromBigInt(units, -scale)

		build := testBuildContext(t)
		percent := fmt.Sprint(fills % 101)
		build.Store.(*testPolicyStore).state.Policy.Rules[0].CommissionPercent = &percent
		count := int(fills%3) + 1
		if count > 1 {
			rule := &build.Store.(*testPolicyStore).state.Policy.Rules[0]
			rule.Mode, rule.Fills = "split", &count
		}
		c := buildTestConnector(t, build)
		order := testExecutionOrder()
		order.AmountKind, order.Quantity, order.LimitPrice = domain.OrderAmountKindVolume, volume.String(), price.String()
		_, err := c.Send(t.Context(), order)
		var refusal *fwtrading.TestExecutionRefusal
		if errors.As(err, &refusal) && (refusal.Code == "execution_volume_quantity_invalid" && want.IsZero() ||
			refusal.Code == "execution_split_unrepresentable" && count > 1) {
			return
		}
		tradingE2EMust(t, err)
		snapshot, found, err := c.Lookup(t.Context(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID})
		requireTestBookLookup(t, found, err)
		if len(snapshot.Fills) != count {
			t.Fatalf("fills = %+v, want %d", snapshot.Fills, count)
		}
		budget, err := param.NewVolumeFromString(order.Quantity)
		tradingE2EMust(t, err)
		px, err := param.NewPriceFromString(order.LimitPrice)
		tradingE2EMust(t, err)
		total, last, left := decimal.Zero, decimal.Zero, budget
		for _, fill := range snapshot.Fills {
			assertTestCommissionInvariant(t, fill, percent)
			quantity, err := param.NewQuantityFromString(fill.Quantity)
			tradingE2EMust(t, err)
			cost, err := px.CalculateVolume(quantity)
			tradingE2EMust(t, err)
			left, last = budget, quantity.Decimal()
			budget, err = budget.CheckedSub(cost)
			if err != nil {
				t.Fatalf("fill %+v costs %s, more than the budget left: %v", fill, cost, err)
			}
			total = total.Add(last)
			if !total.Equal(decimal.RequireFromString(fill.CumQuantity)) {
				t.Fatalf("fill %+v, cumulative quantity %s", fill, total)
			}
		}
		filled := decimal.RequireFromString(snapshot.FilledQuantity)
		for _, fill := range snapshot.Fills {
			if !filled.Equal(decimal.RequireFromString(fill.CumQuantity).Add(decimal.RequireFromString(fill.LeavesQuantity))) {
				t.Fatalf("fill %+v does not add up to %s", fill, filled)
			}
		}
		if total.Equal(want) {
			return
		}
		// Only the last fill of a split may fall short, by less than one unit.
		unit := decimal.New(1, decimal.RequireFromString(snapshot.Fills[0].Quantity).Exponent())
		next := new(big.Rat).Add(last.Rat(), unit.Rat())
		if count == 1 || total.GreaterThan(want) || next.Mul(next, price.Abs().Rat()).Cmp(left.Decimal().Rat()) <= 0 {
			t.Fatalf("quantity = %s, want %s", total, want)
		}
	})
}

func TestTestConnectorSplit(t *testing.T) {
	for _, raw := range []string{
		"1.00", "1", "0.02", "0.03", "1.0000", "20",
		"100000000000000000000", "79228162514264337593543950335",
		"0.0000000000000000000000000003", "1.0000000000000000000000000000",
	} {
		for _, n := range []int{2, 3} {
			t.Run(fmt.Sprintf("%s/%d", raw, n), func(t *testing.T) {
				if _, err := param.NewQuantityFromString(raw); err != nil {
					t.Fatalf("SDK boundary fixture is invalid: %v", err)
				}
				checkTestSplit(t, raw, n, "")
			})
		}
	}
}

func FuzzTestSplit(f *testing.F) {
	for _, raw := range []string{"1.00", "1", "0.02", "0.03", "1.0000",
		"100000000000000000000", "79228162514264337593543950335",
		"0.0000000000000000000000000003"} {
		for _, n := range []uint8{2, 3} {
			f.Add(raw, n)
		}
	}
	f.Fuzz(func(t *testing.T, raw string, n uint8) {
		if err := domain.ValidateDecimalText(raw); err != nil {
			t.Skip()
		}
		if len(raw) > 128 || (n != 2 && n != 3) {
			t.Skip()
		}
		value, err := decimal.NewFromString(raw)
		if err != nil || !value.IsPositive() || value.Exponent() < -28 || value.Exponent() > 28 {
			t.Skip()
		}
		quantity, err := param.NewQuantityFromString(raw)
		if err != nil || !quantity.Decimal().Equal(value) {
			t.Skip()
		}
		checkTestSplit(t, raw, int(n), "0.1")
	})
}

func TestTestConnectorRejectEven(t *testing.T) {
	build := testBuildContext(t)
	store := build.Store.(*testPolicyStore)
	store.state.Policy.Rules[0].Mode = "reject_even"
	c := buildTestConnector(t, build)
	send := func(key, base, quote string, rejected bool) {
		t.Helper()
		order := testExecutionOrder()
		order.ClientOrderID, order.BaseAsset, order.QuoteAsset, order.LimitPrice = key, base, quote, "100"
		ack, err := c.Send(context.Background(), order)
		if rejected {
			var refusal *fwtrading.TestExecutionRefusal
			if !errors.As(err, &refusal) || refusal.Code != "execution_policy_even_rejected" ||
				refusal.Message != "Execution policy rejected every second order" {
				t.Fatalf("key %s refusal = %v", key, err)
			}
		} else if err != nil || ack.VenueOrderID == "" {
			t.Fatalf("key %s ack = %+v, error = %v", key, ack, err)
		}
	}
	order := testExecutionOrder()
	for range 3 {
		tradingE2EMust(t, c.(*testConnector).PreCheck(context.Background(), order))
		_, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: "missing"})
		requireTestBookLookup(t, found, err)
	}
	for _, tc := range []struct {
		key      string
		rejected bool
	}{{"a", false}, {"b", true}, {"a", false}, {"c", false}, {"d", true}, {"b", true}} {
		send(tc.key, "AAPL", "USD", tc.rejected)
		_, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: tc.key})
		requireTestBookLookup(t, found, err)
		if !found {
			t.Fatal("counter result missing")
		}
	}
	otherBuild := build
	otherBuild.Connection.ExternalID = "other-connection"
	other := buildTestConnector(t, otherBuild)
	_, err := other.Send(context.Background(), fwtrading.Order{
		ClientOrderID: "other", BaseAsset: "AAPL", QuoteAsset: "USD",
		AmountKind: domain.OrderAmountKindQuantity, Quantity: "1", LimitPrice: "100", Route: "{}",
	})
	tradingE2EMust(t, err)
	restarted := buildTestConnector(t, build)
	restartOrder := testExecutionOrder()
	restartOrder.ClientOrderID, restartOrder.LimitPrice = "restart", "100"
	_, err = restarted.Send(context.Background(), restartOrder)
	tradingE2EMust(t, err)

	// Separate rules and instruments still share the connection's ordinal.
	mask, err := domain.ParseInstrumentMask("USD", "AAPL")
	tradingE2EMust(t, err)
	store.state.Policy.Rules = append(store.state.Policy.Rules, domain.TestExecutionRule{
		Mask: mask, Mode: "reject_even", PriceVariant: "normal",
	})
	send("e", "USD", "AAPL", false)
	send("f", "AAPL", "USD", true)
	store.state.Revision++
	send("g", "AAPL", "USD", false)
	send("a", "AAPL", "USD", false)
	send("b", "AAPL", "USD", true)
	send("h", "USD", "AAPL", true)
	for range 100 {
		store.state.Revision++
		send(fmt.Sprintf("revision-%d", store.state.Revision), "AAPL", "USD", false)
	}
	connector := c.(*testConnector)
	if connector.currentRevision != store.state.Revision || connector.ordinal != 1 {
		t.Fatalf("current counter = %d/%d", connector.currentRevision, connector.ordinal)
	}
	// The book is the only map; a revision history would grow for no purpose.
	shape := reflect.TypeOf(connector).Elem()
	for i := 0; i < shape.NumField(); i++ {
		field := shape.Field(i)
		if field.Type.Kind() == reflect.Map && field.Name != "book" {
			t.Fatalf("connector retains counter history in %s", field.Name)
		}
	}
}

func TestTestConnectorRejectEvenInvalidRequest(t *testing.T) {
	for _, tc := range []struct {
		name, base, quote, quantity, code, message string
	}{
		{"exponent", "AAPL", "USD", "1e3", "execution_quantity_invalid", ""},
		{"invalid_quantity", "AAPL", "USD", "invalid", "execution_quantity_invalid", ""},
		{"missing_base_identity", "MISSING", "USD", "2", "execution_quote_invalid", "Execution asset identity is missing: MISSING"},
		{"missing_quote_identity", "AAPL", "MISSING", "2", "execution_quote_invalid", "Execution asset identity is missing: MISSING"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for validBefore := range 2 {
				t.Run(fmt.Sprintf("after_%d_valid", validBefore), func(t *testing.T) {
					build := testBuildContext(t)
					store := build.Store.(*testPolicyStore)
					store.state.Policy.Rules[0].Mode = "reject_even"
					if tc.code == "execution_quote_invalid" {
						mask, err := domain.ParseInstrumentMask(tc.base, tc.quote)
						tradingE2EMust(t, err)
						store.state.Policy.Rules = append(store.state.Policy.Rules, domain.TestExecutionRule{
							Mask: mask, Mode: "reject_even", PriceVariant: "normal",
						})
					}
					c := buildTestConnector(t, build)
					sendValid := func(key string, rejected bool) {
						t.Helper()
						order := testExecutionOrder()
						order.ClientOrderID, order.LimitPrice = key, "100"
						ack, err := c.Send(context.Background(), order)
						if rejected {
							assertTestRefusal(t, err, "execution_policy_even_rejected", []int{0})
							return
						}
						tradingE2EMust(t, err)
						if ack.VenueOrderID == "" {
							t.Fatal("valid request has no venue order ID")
						}
						snapshot, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: key})
						requireTestBookLookup(t, found, err)
						if !found || snapshot.Status != fwtrading.VenueStatusFilled || snapshot.FilledQuantity != order.Quantity {
							t.Fatalf("valid request did not execute: found=%v snapshot=%+v", found, snapshot)
						}
					}
					if validBefore == 1 {
						sendValid("first", false)
					}
					order := testExecutionOrder()
					order.ClientOrderID, order.LimitPrice = "invalid", "100"
					order.BaseAsset, order.QuoteAsset, order.Quantity = tc.base, tc.quote, tc.quantity
					_, err := c.Send(context.Background(), order)
					var refusal *fwtrading.TestExecutionRefusal
					if !errors.As(err, &refusal) || !errors.Is(err, fwtrading.ErrRejected) {
						t.Fatalf("invalid request refusal = %v, want %s", err, tc.code)
					}
					if refusal.Code != tc.code {
						t.Errorf("invalid request refusal code = %s, want %s", refusal.Code, tc.code)
					}
					if tc.code == "execution_quote_invalid" && refusal.Message != tc.message {
						t.Errorf("invalid request refusal message = %q, want %q", refusal.Message, tc.message)
					}
					sendValid("next", validBefore == 1)
					sendValid("following", validBefore == 0)
				})
			}
		})
	}
}

func TestTestConnectorRejectEvenSelectionAndPrice(t *testing.T) {
	build := testBuildContext(t)
	store := build.Store.(*testPolicyStore)
	rules := store.state.Policy.Rules
	rules[0].Mode = "reject_even"
	c := buildTestConnector(t, build)
	order := testExecutionOrder()
	store.state.Policy.Rules = nil
	_, err := c.Send(context.Background(), order)
	assertTestRefusal(t, err, "execution_policy_no_match", []int{})
	if c.(*testConnector).ordinal != 0 {
		t.Fatal("no-match moved ordinal")
	}
	store.state.Policy.Rules = rules
	order.ClientOrderID = "odd-no-price"
	_, err = c.Send(context.Background(), order)
	assertTestRefusal(t, err, "execution_quote_missing", []int{0})
	build.Quotes.(*testQuotes).onRead = func() { t.Fatal("even request read a price") }
	order.ClientOrderID = "even-no-price"
	_, err = c.Send(context.Background(), order)
	assertTestRefusal(t, err, "execution_policy_even_rejected", []int{0})
	connector := c.(*testConnector)
	connector.ordinal = math.MaxUint64
	order.ClientOrderID = "overflow"
	_, err = c.Send(context.Background(), order)
	assertTestRefusal(t, err, "execution_policy_ordinal_overflow", []int{0})
	if connector.ordinal != math.MaxUint64 {
		t.Fatal("overflow moved ordinal")
	}
}

func TestTestConnectorRejectEvenAcceptance(t *testing.T) {
	for _, failure := range []string{"ctx", "transient"} {
		t.Run(failure, func(t *testing.T) {
			build := testBuildContext(t)
			store := build.Store.(*testPolicyStore)
			store.state.Policy.Rules[0].Mode = "reject_even"
			c := buildTestConnector(t, build).(*testConnector)
			order := testExecutionOrder()
			order.LimitPrice = "100"
			_, err := c.Send(context.Background(), order)
			tradingE2EMust(t, err)
			store.state.Revision++
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if failure == "ctx" {
				store.onAsset = cancel
			} else {
				store.err = errors.New("temporary policy read failure")
			}
			order.ClientOrderID = "new-revision"
			if _, err := c.Send(ctx, order); err == nil {
				t.Fatal("pre-acceptance failure was lost")
			}
			if c.currentRevision != 1 || c.ordinal != 1 {
				t.Fatalf("failed request committed counter: %d/%d", c.currentRevision, c.ordinal)
			}
			if _, found, err := c.Lookup(context.Background(), fwtrading.OrderRef{ClientOrderID: order.ClientOrderID}); !errors.Is(err, fwtrading.ErrOrderGone) || found {
				t.Fatalf("failed request entered book: found=%v err=%v", found, err)
			}
			store.onAsset, store.err = nil, nil
			_, err = c.Send(context.Background(), order)
			tradingE2EMust(t, err)
			if c.currentRevision != 2 || c.ordinal != 1 {
				t.Fatalf("retry did not start revision: %d/%d", c.currentRevision, c.ordinal)
			}
		})
	}
}
