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

package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/polltest"
)

const restartProbeKey = "proceeds-restart-probe"

var errRestartProbe = errors.New("mutation admitted")
var errEarlyGroup = errors.New("group read before writes returned")

// Only corroborates the deterministic queue and gate checks in node.
const proceedsAbsenceWindow = 100 * time.Millisecond

type proceedsLane struct {
	mu                                sync.Mutex
	events                            []string
	first, second                     domain.ExternalID
	group                             string
	db                                *sql.DB
	admitted                          func()
	entered, resume, reading, publish chan struct{}
	firstAmount                       string
	readErr                           error
}

func (l *proceedsLane) event(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, name)
}

func (l *proceedsLane) order() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

func (r *proceedsRealm) RecordOrderSettlement(ctx context.Context, st domain.OrderSettlement) (domain.ExternalID, error) {
	l := r.lane
	if l == nil || st.Order != l.first {
		return r.RealmStore.RecordOrderSettlement(ctx, st)
	}
	l.event("settlement entered")
	close(l.entered)
	<-l.resume
	id, err := r.RealmStore.RecordOrderSettlement(ctx, st)
	l.readErr = l.db.QueryRowContext(ctx, `SELECT amount FROM balance_short_proceeds
 WHERE account_id=(SELECT id FROM account WHERE code='A') AND asset_id=(SELECT id FROM asset WHERE code='X')
 AND currency_asset_id=(SELECT id FROM asset WHERE code='USD')`).Scan(&l.firstAmount)
	l.event("settlement returned")
	return id, err
}

func (r *proceedsRealm) GetGroup(ctx context.Context, code string) (domain.AccountGroup, bool, error) {
	l := r.lane
	if l != nil && l.group == code {
		l.event("group")
		events := l.order()
		if !slices.Contains(events, "settlement returned") || l.second != "" && !slices.Contains(events, "submission returned") {
			return domain.AccountGroup{}, false, errEarlyGroup
		}
		close(l.reading)
		<-l.publish
	}
	return r.RealmStore.GetGroup(ctx, code)
}

func (r *proceedsRealm) SetSetting(ctx context.Context, key, value string) error {
	if key == restartProbeKey {
		return errRestartProbe
	}
	return r.RealmStore.SetSetting(ctx, key, value)
}

func TestProceedsSameAccountRebuild(t *testing.T) {
	for _, pair := range []bool{false, true} {
		t.Run(fmt.Sprintf("pair=%v", pair), func(t *testing.T) {
			ctx, caller := systemCtx(), auth.SystemCaller()
			r := &proceedsRealm{}
			h := newProceedsOracle(t, false, false, func(s store.Store) store.Store { return &proceedsStore{s, r} })
			h.sell("A", "X", "USD", "1", "100")
			hold := h.open(h.order("A", "X", "USD", domain.OrderSideSell, "1", "80"))
			group := h.emptyGroup()
			h.checkpoint("before concurrent fills")
			old, dispatcher := h.live, h.live.AsyncEngine()
			admitted := make(chan struct{})
			l := &proceedsLane{first: hold.order.ExternalID, group: group, db: h.db, admitted: sync.OnceFunc(func() { close(admitted) }), entered: make(chan struct{}), resume: make(chan struct{}), reading: make(chan struct{}), publish: make(chan struct{})}
			second := h.order("A", "X", "USD", domain.OrderSideSell, "1", "70")
			if pair {
				l.second = second.ExternalID
			}
			r.lane, old.lane = l, l
			release := sync.OnceFunc(func() { close(l.resume) })
			publish := sync.OnceFunc(func() { close(l.publish) })
			var wg sync.WaitGroup
			t.Cleanup(func() { release(); publish(); wg.Wait() })
			start := func(f func() error) <-chan error {
				result := make(chan error, 1)
				wg.Go(func() { result <- f() })
				return result
			}
			in, w1 := h.execute(&hold, "1", rawTrade{})
			first := start(func() error {
				result, err := h.n.ApplyExecutionReport(ctx, node.NewMutationKey(), in, caller)
				if err == nil && (result.Persistence == nil || result.Persistence.OrderStatus != domain.OrderStatusFilled || result.Persistence.Trade == nil) {
					return fmt.Errorf("unfilled report %+v", result)
				}
				return err
			})
			select {
			case <-l.entered:
			case err := <-first:
				t.Fatalf("report returned before settlement: %v", err)
			}
			var submitted <-chan error
			var w2 rawTrade
			if pair {
				next, raw := h.reserve(second)
				_, w2 = h.execute(&next, "1", raw)
				submitted = start(func() error {
					result, _, err := h.n.SubmitImmediate(ctx, node.NewMutationKey(), second, domain.MissingAccountReject, caller, nil)
					if err == nil && (result.Status != domain.OrderStatusFilled || result.Verdict != domain.VerdictAccept) {
						return fmt.Errorf("second sale %+v", result)
					}
					return err
				})
				select {
				case <-admitted:
				case err := <-submitted:
					t.Fatalf("second not admitted: %v", err)
				}
				select {
				case err := <-submitted:
					t.Fatalf("early second %v", err)
				case <-time.After(proceedsAbsenceWindow):
				}
				if got := l.order(); !slices.Equal(got, []string{"settlement entered"}) {
					t.Fatalf("early submission %v", got)
				}
			}
			deleted := start(func() error { return h.n.DeleteGroup(ctx, node.NewMutationKey(), group, true, caller) })
			polltest.Until(func() bool {
				select {
				case err := <-deleted:
					t.Fatalf("early rebuild %v", err)
				default:
				}
				err := h.n.SetSetting(ctx, node.NewMutationKey(), restartProbeKey, "1", caller)
				if errors.Is(err, errRestartProbe) {
					return false
				}
				if !errors.Is(err, domain.ErrEngineRestarting) {
					t.Fatalf("restart probe %v", err)
				}
				return true
			})
			if !pair {
				select {
				case err := <-deleted:
					t.Fatalf("early delete %v", err)
				case <-time.After(proceedsAbsenceWindow):
				}
				if got := l.order(); !slices.Equal(got, []string{"settlement entered"}) {
					t.Fatalf("early group read %v", got)
				}
			}
			release()
			must(t, "first execution", <-first)
			must(t, "read settled proceeds", l.readErr)
			k := bucketKey{"A", "X", "USD"}
			c := h.compare(hold.order, w1)
			if c.proceeds[k] != (movement{"80", "180"}) || number(t, l.firstAmount).String() != c.proceeds[k].absolute {
				t.Fatalf("first physical %s, raw %+v", l.firstAmount, c)
			}
			want := []string{"settlement entered", "settlement returned"}
			if pair {
				must(t, "second submission", <-submitted)
				c = h.compare(second, w2)
				if c.proceeds[k] != (movement{"70", "250"}) {
					t.Fatalf("second raw %+v", c)
				}
				want = append(want, "submission entered", "prepare", "settle", "submission returned")
			}
			select {
			case <-l.reading:
			case err := <-deleted:
				t.Fatalf("rebuild did not park %v", err)
			}
			want = append(want, "group")
			if got := l.order(); !slices.Equal(got, want) {
				t.Fatalf("lane order %v want %v", got, want)
			}
			h.stored()
			if !maps.Equal(h.read(old, h.ids), h.read(h.ref, h.refIDs)) {
				t.Fatal("old engine differs before rebuild")
			}
			publish()
			must(t, "delete group", <-deleted)
			h.publish(old, dispatcher)
			snap := map[bucketKey]string{}
			for _, b := range h.snapshot {
				for _, p := range b.ShortProceeds {
					snap[bucketKey{b.Account, b.Asset, p.Currency}] = number(t, p.Amount).String()
				}
			}
			if !maps.Equal(snap, h.buckets) || snap[k] != c.proceeds[k].absolute {
				t.Fatalf("seed %v last %+v", snap, c)
			}
			h.checkpoint("after concurrent fills")
		})
	}
}
