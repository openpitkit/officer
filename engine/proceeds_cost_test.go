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
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"

	"go.openpit.dev/officer/framework/domain"
)

func TestProceedsCostSeed(t *testing.T) {
	for _, cost := range []string{"2500", "0", "-12.5", ""} {
		t.Run("cost="+cost, func(t *testing.T) {
			e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			row := domain.Balance{Account: testAccount, Asset: testBase, Available: "-1", Held: "0", AccountCurrency: "USD"}
			row.ShortProceeds = []domain.ShortProceeds{{Currency: "EUR", Amount: "0.05", CostBasis: cost}}
			if err := seedBalance(eng, row, e.res); err != nil {
				t.Fatal(err)
			}
			batch := rawRequestBatch(t, e, testAccount, proceedsRequest("EUR", "0"))
			p := batch.Outcomes[0].Entry.ShortProceeds.MustGet()
			got, known := p.CostBasis.Get()
			if known != (cost != "") {
				t.Fatalf("seeded cost known=%v, want %q", known, cost)
			}
			if known && got.String() != cost {
				t.Fatalf("seeded cost=%s, want %q", got, cost)
			}
		})
	}
}

func TestProceedsCostHaltedSeedAverage(t *testing.T) {
	for _, available := range []string{"-2", "0"} {
		for _, incoming := range []string{"0", "3"} {
			t.Run(available+"/"+incoming, func(t *testing.T) {
				e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
				row := domain.Balance{Account: testAccount, Asset: testBase, Available: available, Held: "0", Incoming: incoming,
					AverageEntryPrice: "100", RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis}
				if available != "0" {
					row.ShortProceeds = []domain.ShortProceeds{{Currency: "EUR", Amount: "2"}, {Currency: "GBP", Amount: "3"}}
				}
				if err := seedBalance(eng, row, e.res); err != nil {
					t.Fatal(err)
				}
				if err := CheckBalanceSeed([]domain.Balance{row}, []domain.Account{account(testAccount)}, []domain.Asset{testAsset(testBase), testAsset("EUR"), testAsset("GBP")}); err != nil {
					t.Fatal(err)
				}
				batch := rawRequestBatch(t, e, testAccount, domain.AdjustmentRequest{Asset: testBase, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}})
				price, known := batch.Outcomes[0].Entry.AverageEntryPrice.Get()
				if available != "0" && (!known || price.String() != "100") {
					t.Fatalf("average = %s known=%v, want 100", price, known)
				}
			})
		}
	}
}

func TestProceedsCostAccountCurrencyGuard(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	row := domain.Balance{Account: testAccount, Asset: testBase, Available: "-1", Held: "0", AccountCurrency: "USD", ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "5"}}}
	if err := seedBalance(eng, row, e.res); err != nil {
		t.Fatal(err)
	}
	if err := CheckBalanceSeed([]domain.Balance{row}, []domain.Account{account(testAccount)}, []domain.Asset{testAsset(testBase), testAsset("USD")}); err != nil {
		t.Fatal(err)
	}
}

func TestProceedsCostSeedVerification(t *testing.T) {
	for _, tc := range []struct {
		name, stored, published string
		valid                   bool
	}{
		{"equal by value", "-3.00", "-3", true},
		{"unknown", "", "", true},
		{"zero is known", "0", "", false},
		{"unexpected known", "", "0", false},
		{"different cost", "-3", "-4", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			row := domain.Balance{Asset: testBase, Available: "-1", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "5", CostBasis: tc.stored}}}
			reqs := balanceSeedRequests(row)
			batch := rawRequestBatch(t, e, testAccount, reqs...)
			outcomes := slices.Clone(batch.Outcomes)
			proceeds := outcomes[0].Entry.ShortProceeds.MustGet()
			proceeds.CostBasis.Unset()
			if tc.published != "" {
				cost, err := param.NewCashFlowFromString(tc.published)
				if err != nil {
					t.Fatal(err)
				}
				proceeds.CostBasis = optional.Some(cost)
			}
			outcomes[0].Entry.ShortProceeds.Set(proceeds)
			err := verifySeedOutcomes(row, reqs, outcomes, e.res)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v: %v", tc.valid, err)
			}
			if err != nil && !strings.Contains(err.Error(), "short proceeds cost") {
				t.Fatal(err)
			}
		})
	}
}
