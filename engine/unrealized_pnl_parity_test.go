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
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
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
			value, halt, _, err := pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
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
				result := unrealizedBoundProbe(t, e, check.lower, check.upper)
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

func TestProceedsCostParity(t *testing.T) {
	const max = "79228162514264337593543950335"
	for _, tc := range []struct {
		name, asset, average, amount, cost, rate, value string
		halt, realized                                  domain.PnlHaltReason
		missing                                         []string
		second                                          bool
	}{
		{name: "one currency", asset: "AAPL", average: "2500", amount: "0.05", cost: "2500", rate: "60000", value: "0"},
		{name: "two currencies", asset: "AAPL", average: "2500", amount: "0.05", cost: "2500", rate: "60000", value: "2", second: true},
		{name: "account currency no average", asset: "USD", amount: "0.05", cost: "2500", rate: "60000", value: "500"},
		{name: "account currency average", asset: "USD", average: "1", amount: "0.05", cost: "2500", rate: "60000", value: "500"},
		{name: "missing basis ignores proceeds", asset: "AAPL", amount: "1", realized: domain.PnlHaltReasonMissingCostBasis, halt: domain.PnlHaltReasonMissingCostBasis},
		{name: "other halt counts proceeds", asset: "AAPL", amount: "1", realized: domain.PnlHaltReasonMissingFx, halt: domain.PnlHaltReasonMissingFx, missing: []string{"EUR"}},
		{name: "product before unknown", asset: "AAPL", average: "2500", amount: "2", rate: max, halt: domain.PnlHaltReasonArithmeticOverflow},
		{name: "subtraction overflow", asset: "AAPL", average: "2500", amount: "1", rate: "1", cost: "-" + max, halt: domain.PnlHaltReasonArithmeticOverflow},
		// EUR is missing, but the GBP contribution overflows the sum: no assets remain.
		{name: "running sum after missing quote", asset: "AAPL", average: max, amount: "1", halt: domain.PnlHaltReasonArithmeticOverflow, second: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			row := domain.Balance{Account: testAccount, Asset: tc.asset, Available: "-1", Held: "0", Incoming: "0", AverageEntryPrice: tc.average, AccountCurrency: "USD", RealizedPnlHaltReason: tc.realized}
			if err := json.Unmarshal([]byte(`[{"currency":"EUR","amount":"`+tc.amount+`","costBasis":"`+tc.cost+`"}]`), &row.ShortProceeds); err != nil {
				t.Fatal(err)
			}
			if tc.second {
				var extra domain.ShortProceeds
				if err := json.Unmarshal([]byte(`{"currency":"GBP","amount":"2","costBasis":"4"}`), &extra); err != nil {
					t.Fatal(err)
				}
				row.ShortProceeds = append(row.ShortProceeds, extra)
			}
			acct := account(testAccount)
			acct.Currency = "USD"
			acct.EffectiveCurrency = "USD"
			eng, err := newTestOpenPitEngineBuildFunc(t)(fwengine.Snapshot{SpotFundsLimitMode: domain.SpotFundsLimitModeTrackOnly, Accounts: []domain.Account{acct}, Assets: testAssets(), Balances: []domain.Balance{row}})
			if err != nil {
				t.Fatal(err)
			}
			e := eng.(*openPitEngine)
			mark := "3000"
			if tc.average == max {
				mark = "0"
			}
			for code, rate := range map[string]string{"AAPL": mark, "EUR": tc.rate, "GBP": "3"} {
				if rate == "" {
					continue
				}
				base, err := e.res.asset(code)
				if err != nil {
					t.Fatal(err)
				}
				currency, err := e.res.asset("USD")
				if err != nil {
					t.Fatal(err)
				}
				id, err := e.marketDataService.service.Register(param.NewInstrument(base, currency))
				if err != nil {
					t.Fatal(err)
				}
				price, err := param.NewPriceFromString(rate)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.marketDataService.service.Push(id, bindmd.NewQuote().WithMark(price), 0); err != nil {
					t.Fatal(err)
				}
			}
			value, halt, missing, err := pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
				return eng.AccountingMark(ctx, row.Account, base, quote)
			})
			// One currency: -500 + 500 = 0. GBP adds 2 * 3 - 4 = 2.
			if err != nil || halt != tc.halt || (tc.value == "" && value != "") || (tc.value != "" && !equalReservation(value, tc.value)) {
				t.Fatalf("read value=%q halt=%q err=%v, want %q %q", value, halt, err, tc.value, tc.halt)
			}
			if (halt == domain.PnlHaltReasonMissingFx) != (len(missing) != 0) || !slices.Equal(missing, tc.missing) {
				t.Fatalf("missing assets = %v for halt %s, want %v", missing, halt, tc.missing)
			}
			checks := []struct {
				lower, upper string
				breached     bool
			}{{"0", "", true}}
			if halt == "" {
				v, err := param.NewPriceFromString(value)
				if err != nil {
					t.Fatal(err)
				}
				one, err := param.NewPriceFromInt64(1)
				if err != nil {
					t.Fatal(err)
				}
				above, err := v.CheckedAdd(one)
				if err != nil {
					t.Fatal(err)
				}
				checks = []struct {
					lower, upper string
					breached     bool
				}{{value, "", false}, {"", value, false}, {above.String(), "", true}}
			}
			for _, check := range checks {
				result := unrealizedBoundProbe(t, e, check.lower, check.upper)
				if result.Passed == check.breached {
					t.Fatalf("bounds %s/%s value=%s halt=%s: %+v", check.lower, check.upper, value, halt, result)
				}
				if check.breached && halt == "" {
					details := fmt.Sprintf("%+v", result)
					if !strings.Contains(details, "position unrealized pnl") || !strings.Contains(details, "asset \""+row.Asset+"\"") {
						t.Fatalf("missing position-unrealized reason for %s: %+v", row.Asset, result)
					}
				}
				if halt != "" {
					want := map[domain.PnlHaltReason]string{domain.PnlHaltReasonMissingFx: "MissingFx", domain.PnlHaltReasonMissingCostBasis: "MissingCostBasis", domain.PnlHaltReasonArithmeticOverflow: "ArithmeticOverflow"}[halt]
					if want == "" {
						t.Fatalf("unexpected halt %s", halt)
					}
					if !strings.Contains(fmt.Sprintf("%+v", result), "halt reason "+want) {
						t.Fatalf("engine halt %+v want %v", result, want)
					}
				}
			}
		})
	}
}

func unrealizedBoundProbe(t *testing.T, e *openPitEngine, lower, upper string) domain.CheckResult {
	t.Helper()
	ctx := t.Context()
	limit := domain.LimitSpotFundsPnlBounds{
		Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisUnrealized,
		Scope: domain.ScopeAccount, Currency: testQuote, Account: testAccount,
		LowerBound: lower, UpperBound: upper,
	}
	barrier, err := spotFundsPnlBoundsBarrier(limit, e.res)
	if err != nil {
		t.Fatal(err)
	}
	err = fwengine.RunExclusive(ctx, e.AsyncEngine(), func(driver asyncengine.Driver) error {
		_, err := driver.Configure().SpotFundsPnlBoundsAxis(policies.SpotFundsPolicyName,
			policies.SpotFundsPnlBoundsAxisPositionUnrealized,
			[]policies.SpotFundsPnlBoundsBarrier{barrier}, nil, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Retuning Reject barriers may latch a block. Clear it before each probe;
	// dry runs themselves never persist their block.
	if err := unblockAccountOnLane(ctx, e, testAccount); err != nil {
		t.Fatal(err)
	}
	result, err := materializeCheckedOrder(e, checkProbe(testAccount, domain.OrderSideBuy, "1", "1"))
	if err != nil {
		t.Fatal(err)
	}
	return result
}
