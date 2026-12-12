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
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
)

// Only trading and group deletion use this realm. Restore and P&L reset
// require optional capabilities that the wrapper deliberately omits.
type proceedsStore struct {
	store.Store
	realm *proceedsRealm
}
type proceedsRealm struct {
	store.RealmStore
	lane   *proceedsLane
	mutate func(*domain.OrderSettlement)
}

func (s *proceedsStore) ForRealm(ctx context.Context, id domain.RealmID) (store.RealmStore, error) {
	r, err := s.Store.ForRealm(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.realm.RealmStore == nil {
		s.realm.RealmStore = r
	}
	return s.realm, nil
}

func (r *proceedsRealm) RecordOrderSubmission(ctx context.Context, o domain.Order, submitted domain.OrderEvent, apply func(domain.Order) (domain.OrderSettlement, error)) (domain.Order, error) {
	if r.lane != nil && o.ExternalID == r.lane.second {
		r.lane.event("submission entered")
		defer r.lane.event("submission returned")
	}
	return r.RealmStore.RecordOrderSubmission(ctx, o, submitted, func(order domain.Order) (domain.OrderSettlement, error) {
		st, err := apply(order)
		if err == nil && r.mutate != nil {
			st.Balances = slices.Clone(st.Balances)
			for i, b := range st.Balances {
				st.Balances[i].Outcome.ShortProceeds = slices.Clone(b.Outcome.ShortProceeds)
			}
			r.mutate(&st)
		}
		return st, err
	})
}

func TestProceedsCurrencyDeletion(t *testing.T) {
	const tiny = "0.0000000000000000000000000001"
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			r := &proceedsRealm{}
			h := newProceedsOracle(t, reverse, false, func(s store.Store) store.Store { return &proceedsStore{s, r} })
			h.sell("A", "X", "USD", "2", "100")
			h.sell("A", "X", "EUR", "1", tiny)
			eur, usd := bucketKey{"A", "X", "EUR"}, bucketKey{"A", "X", "USD"}
			if h.buckets[eur] != tiny || h.buckets[usd] != "200" {
				t.Fatalf("minimum sale %v", h.buckets)
			}
			h.rebuild()
			var order []domain.ShortProceedsOutcome
			r.mutate = func(st *domain.OrderSettlement) {
				for _, b := range st.Balances {
					order = append(order, b.Outcome.ShortProceeds...)
				}
			}
			c := h.buy("A", "X", "USD", "2", "50")
			if len(order) != 2 || len(h.buckets) != 1 || c.proceeds[eur] != (movement{"-" + tiny, "0"}) || !number(t, c.proceeds[usd].absolute).IsPositive() || h.buckets[usd] != c.proceeds[usd].absolute {
				t.Fatalf("currency deletion %+v order %+v rows %v", c, order, h.buckets)
			}
			first, last := "USD", "EUR"
			if reverse {
				first, last = last, first
			}
			if order[0].Currency != first || order[1].Currency != last {
				t.Fatalf("currency writes %+v, want %s then %s", order, first, last)
			}
			h.checkpoint("currency deletion")
		})
	}
}

func TestProceedsWriteMutations(t *testing.T) {
	key := bucketKey{"A", "X", "USD"}
	for _, mutation := range []string{"control", "single control", "stale", "double delta", "disabled"} {
		t.Run(mutation, func(t *testing.T) {
			r := &proceedsRealm{}
			h := newProceedsOracle(t, false, false, func(s store.Store) store.Store { return &proceedsStore{s, r} })
			if mutation != "disabled" && mutation != "single control" {
				h.sell("A", "X", "USD", "1", "100")
			}
			prior := h.buckets[key]
			r.mutate = func(st *domain.OrderSettlement) {
				for i, b := range st.Balances {
					if b.Asset != "X" || len(b.Outcome.ShortProceeds) != 1 {
						continue
					}
					v := &b.Outcome.ShortProceeds[0]
					switch mutation {
					case "control", "single control":
					case "stale":
						v.Absolute = prior
					case "double delta":
						a, err := decimal.NewFromString(v.Absolute)
						d, deltaErr := decimal.NewFromString(v.Delta)
						if err != nil || deltaErr != nil {
							t.Errorf("mutation %v %v", err, deltaErr)
							return
						}
						v.Absolute = a.Add(d).String()
					case "disabled":
						st.Balances[i].Outcome.ShortProceeds = nil
					}
				}
			}
			o := h.order("A", "X", "USD", domain.OrderSideSell, "1", "80")
			hold, w := h.reserve(o)
			_, w = h.execute(&hold, "1", w)
			out, _, err := h.n.SubmitImmediate(systemCtx(), node.NewMutationKey(), o, domain.MissingAccountReject, auth.SystemCaller(), nil)
			if err != nil || out.Status != domain.OrderStatusFilled {
				t.Fatalf("mutated sale %+v %v", out, err)
			}
			c := h.compare(o, w)
			want := "180"
			expected := map[bucketKey]discrepancy{}
			switch mutation {
			case "stale":
				expected[key] = discrepancy{"180", "100"}
			case "double delta":
				expected[key] = discrepancy{"180", "260"}
			case "disabled":
				want = "80"
				expected[key] = discrepancy{"80", ""}
			case "single control":
				want = "80"
			}
			got := differences(h.buckets, h.physical())
			if c.proceeds[key] != (movement{"80", want}) || len(h.buckets) != 1 || h.buckets[key] != want || !maps.Equal(got, expected) {
				t.Fatalf("after %s SQL differences %+v want %+v model %v", mutation, got, expected, h.buckets)
			}
			h.balances()
			if !maps.Equal(h.read(h.live, h.ids), h.read(h.ref, h.refIDs)) {
				t.Fatal("storage mutant changed engine")
			}
		})
	}
}

func TestProceedsEngineMutations(t *testing.T) {
	for _, mutation := range []string{"control", "double execution", "seed"} {
		t.Run(mutation, func(t *testing.T) {
			h := newProceedsOracle(t, false, false, nil)
			o := h.order("A", "X", "USD", domain.OrderSideSell, "1", "100")
			h.immediate(o)
			h.checkpoint("single sale")
			if mutation == "double execution" {
				_, err := h.live.AsyncEngine().ApplyExecutionReport(systemCtx(), h.live.trade(o.ExternalID).report).Await(systemCtx())
				must(t, "replay execution", err)
			} else {
				h.sell("A", "X", "EUR", "1", "80")
				group := h.emptyGroup()
				h.checkpoint("before seed")
				old, dispatcher := h.live, h.live.AsyncEngine()
				h.mutant = mutation
				must(t, "rebuild", h.n.DeleteGroup(systemCtx(), node.NewMutationKey(), group, true, auth.SystemCaller()))
				h.publish(old, dispatcher)
			}
			h.stored()
			w := h.read(h.ref, h.refIDs)
			expected := map[string]discrepancy{}
			if mutation == "double execution" {
				if w["A/X/available"] != "-1" || w["A/X/USD"] != "100" || w["A/X/held"] != "0" || w["A/X/incoming"] != "0" {
					t.Fatalf("single sale %v", w)
				}
				expected["A/X/available"] = discrepancy{"-1", "-2"}
				expected["A/X/USD"] = discrepancy{"100", "200"}
				expected["A/X/USD/cost"] = discrepancy{"100", "200"}
			}
			if mutation == "seed" {
				dropped := ""
				for _, b := range h.snapshot {
					if b.Asset == "X" && len(b.ShortProceeds) == 2 {
						dropped = "A/X/" + b.ShortProceeds[1].Currency
					}
				}
				if w[dropped] == "" || w[dropped] == "0" {
					t.Fatalf("no second seed currency %v", h.snapshot)
				}
				expected[dropped] = discrepancy{w[dropped], "0"}
				expected[dropped+"/cost"] = discrepancy{w[dropped+"/cost"], ""}
			}
			if g := differences(w, h.read(h.live, h.ids)); !maps.Equal(g, expected) {
				t.Fatalf("engine after %s differences %+v want only %+v", mutation, g, expected)
			}
		})
	}
}
