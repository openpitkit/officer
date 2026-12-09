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

package engine

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/internal/pnl"
	"go.openpit.dev/openpit/asyncengine"
	bindmd "go.openpit.dev/openpit/marketdata"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade/policies"
)

func TestUnrealizedPnlParity(t *testing.T) {
	const seed int64 = 564300
	random := rand.New(rand.NewSource(seed))
	for i := 0; i < 32; i++ {
		t.Run(fmt.Sprintf("seed_%d_case_%d", seed, i), func(t *testing.T) {
			ctx := context.Background()
			owned := fmt.Sprint(random.Intn(19) + 1)
			if random.Intn(2) == 1 {
				owned = "-" + owned
			}
			avg := fmt.Sprint(random.Intn(20))
			row := domain.Balance{Account: testAccount, Asset: testBase, Available: owned, Held: "0", AverageEntryPrice: avg, AccountCurrency: testQuote}
			acct := account(testAccount)
			acct.Currency = testQuote
			acct.EffectiveCurrency = testQuote
			snapshot := fwengine.Snapshot{SpotFundsLimitMode: domain.SpotFundsLimitModeTrackOnly, Assets: testAssets(), Accounts: []domain.Account{acct},
				Balances: []domain.Balance{row, fundedBalance(testAccount, testQuote, "1000000")}}
			eng, err := newTestOpenPitEngineBuildFunc(t)(snapshot)
			if err != nil {
				t.Fatalf("seed %d build: %v", seed, err)
			}
			e := eng.(*openPitEngine)
			base, err := e.res.asset(testBase)
			if err != nil {
				t.Fatal(err)
			}
			quote, err := e.res.asset(testQuote)
			if err != nil {
				t.Fatal(err)
			}
			instrument := param.NewInstrument(base, quote)
			service := e.marketDataService.service
			if i%4 == 0 {
				id, err := service.Register(instrument)
				if err != nil {
					t.Fatal(err)
				}
				mark, err := param.NewPriceFromString(fmt.Sprintf("%d.%02d", random.Intn(30)+1, random.Intn(100)))
				if err != nil {
					t.Fatal(err)
				}
				if err := service.Push(id, bindmd.NewQuote().WithMark(mark), 0); err != nil {
					t.Fatal(err)
				}
			} else {
				if i%4 == 2 {
					id, err := service.Register(instrument)
					if err != nil {
						t.Fatal(err)
					}
					// A resolved quote without a mark must fall through to reverse.
					if err := service.Push(id, bindmd.NewQuote(), 0); err != nil {
						t.Fatal(err)
					}
				}
				id, err := service.Register(param.NewInstrument(quote, base))
				if err != nil {
					t.Fatal(err)
				}
				marks := []string{"3", "7", "11", "536870912", "0.0000000000000000000000000003", "0"}
				mark, err := param.NewPriceFromString(marks[(i/4)%len(marks)])
				if err != nil {
					t.Fatal(err)
				}
				if err := service.Push(id, bindmd.NewQuote().WithMark(mark), 0); err != nil {
					t.Fatal(err)
				}
			}
			value, halt, err := pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
				return eng.AccountingMark(ctx, row.Account, base, quote)
			})
			if err != nil || halt != "" || value == "" {
				t.Fatalf("seed %d valuation = %q, %q, %v", seed, value, halt, err)
			}
			price, err := param.NewPriceFromString(value)
			if err != nil {
				t.Fatal(err)
			}
			stepText := "1"
			if point := strings.IndexByte(value, '.'); point >= 0 {
				stepText = "0." + strings.Repeat("0", len(value)-point-2) + "1"
			}
			step, err := param.NewPriceFromString(stepText)
			if err != nil {
				t.Fatal(err)
			}
			above, err := price.CheckedAdd(step)
			if err != nil {
				t.Fatal(err)
			}
			below, err := price.CheckedSub(step)
			if err != nil {
				t.Fatal(err)
			}
			for _, check := range []struct {
				name, lower, upper string
				breached           bool
			}{
				{"lower equality", value, "", false}, {"upper equality", "", value, false},
				{"lower one step past", above.String(), "", true}, {"upper one step past", "", below.String(), true},
			} {
				limit := domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisUnrealized,
					Scope: domain.ScopeAccount, Currency: testQuote, Account: testAccount, LowerBound: check.lower, UpperBound: check.upper}
				barrier, err := spotFundsPnlBoundsBarrier(limit, e.res)
				if err != nil {
					t.Fatal(err)
				}
				err = fwengine.RunExclusive(ctx, e.AsyncEngine(), func(driver asyncengine.Driver) error {
					_, err := driver.Configure().SpotFundsPnlBoundsAxis(policies.SpotFundsPolicyName, policies.SpotFundsPnlBoundsAxisPositionUnrealized,
						[]policies.SpotFundsPnlBoundsBarrier{barrier}, nil, nil)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				// Retuning Reject barriers may latch a block. Clear it before each
				// independent dry run; dry runs themselves never persist their block.
				if err := unblockAccountOnLane(ctx, eng, testAccount); err != nil {
					t.Fatal(err)
				}
				result, err := materializeCheckedOrder(eng, checkProbe(testAccount, domain.OrderSideBuy, "1", "1"))
				if err != nil {
					t.Fatalf("seed %d %s: %v", seed, check.name, err)
				}
				if result.Passed == check.breached {
					t.Fatalf("seed %d %s V=%s step=%s: passed=%v, want breached=%v; result=%+v", seed, check.name, value, stepText, result.Passed, check.breached, result)
				}
				if check.breached {
					details := fmt.Sprintf("%+v", result)
					if !strings.Contains(details, "position unrealized pnl") || !strings.Contains(details, "asset \""+testBase+"\"") {
						t.Fatalf("seed %d %s: missing position-unrealized reason for %s: %+v", seed, check.name, testBase, result)
					}
				}
			}
		})
	}
}
