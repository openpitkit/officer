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
	"fmt"
	"maps"
	"math/rand/v2"
	"strconv"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestProceedsGenerated(t *testing.T) {
	const steps = 14
	for _, seed := range []uint64{17, 83, 151} {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, seed+1))
			step := 1
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("seed=%d step=%d", seed, step)
				}
			})
			h := newProceedsOracle(t, false, false, nil)
			// EUR/USD = 10, GBP/USD = 1, so EUR/GBP = 10.
			h.eurUSD = "10"
			x := []string{"X", "Y"}[rng.IntN(2)]
			usd, eur := bucketKey{"A", x, "USD"}, bucketKey{"A", x, "EUR"}
			other := bucketKey{"B", x, "USD"}
			var hold proceedsHold
			advance := func() {
				h.stored()
				for k, amount := range h.buckets {
					if k.currency == "USD" && h.buckets[bucketKey{k.account, k.asset, "EUR"}] == amount {
						t.Fatalf("indistinguishable currencies %v", h.buckets)
					}
				}
				step++
			}
			// Disjoint price ranges keep both currencies distinguishable in either order.
			sale := func(k bucketKey, base int) {
				price := strconv.Itoa(base + rng.IntN(19))
				prev, exists := h.buckets[k]
				c := h.sell(k.account, k.asset, k.currency, "1", price)
				if m := c.proceeds[k]; m.delta != price || m.absolute == prev || m.absolute == "0" || exists && !number(t, m.absolute).GreaterThan(number(t, prev)) {
					t.Fatalf("sale %+v prior %s raw %+v", k, prev, c)
				}
				// The whole cost is EUR amount * 10 USD/EUR, or USD amount * 1.
				rate := "1"
				if k.currency == "EUR" {
					rate = "10"
				}
				cost := number(t, c.proceeds[k].absolute).Mul(number(t, rate))
				if !number(t, c.costs[k]).Equal(cost) {
					t.Fatalf("sale cost %q want %s", c.costs[k], cost)
				}
				advance()
			}
			rebuild := func() { h.rebuild(); advance() }
			for _, i := range rng.Perm(3) {
				sale([]bucketKey{usd, eur, other}[i], []int{110, 60, 150}[i])
			}
			if h.buckets[usd] == "" {
				t.Fatal("missing first USD sale")
			}
			sale(usd, 110)
			if len(h.buckets) != 3 || h.buckets[other] == "" || h.buckets[eur] == "" {
				t.Fatalf("multi-account checkpoint %v", h.buckets)
			}
			rebuild()
			h.switchMode(domain.SpotFundsLimitModeEnforce)
			advance()
			cur := []string{"USD", "EUR"}[rng.IntN(2)]
			price := strconv.Itoa(30 + rng.IntN(20))
			hold = h.open(h.order("A", x, cur, domain.OrderSideBuy, "3", price))
			advance()
			rebuild()
			h.reservation(hold)
			_, partial := h.report(&hold, "1")
			h.requireCover(partial, 2, false)
			advance()
			before := maps.Clone(h.buckets)
			h.report(&hold, "")
			if len(before) != 3 || !maps.Equal(before, h.buckets) || hold.left != "0" {
				t.Fatalf("cancel with proceeds %v -> %v", before, h.buckets)
			}
			advance()
			rebuild()
			h.requireCover(h.buy("A", x, cur, "2", price), 2, true)
			if len(h.buckets) != 1 || h.buckets[other] != before[other] {
				t.Fatalf("full cover touched neighbour %v", h.buckets)
			}
			advance()
			h.switchMode(domain.SpotFundsLimitModeTrackOnly)
			advance()
			sale(bucketKey{"B", x, "EUR"}, 50)
			h.checkpoint("generated continuation")
			if step-1 != steps {
				t.Fatalf("sequence length %d want %d", step-1, steps)
			}
		})
	}
}
