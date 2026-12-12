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
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/openpit/reject"
)

// ceilings builds the barrier of acc-1 on AAPL.
func ceilings(mode domain.RuleMode, maxPosition, maxShort string) domain.LimitPosition {
	return domain.LimitPosition{
		Mode: mode, Scope: domain.ScopeAccountAsset, Account: "acc-1", Asset: "AAPL",
		MaxPosition: maxPosition, MaxShort: maxShort,
	}
}

// flatSnapshot holds acc-1 with 10000 USD and no AAPL.
func flatSnapshot(mode domain.SpotFundsLimitMode, limits ...domain.LimitPosition) fwengine.Snapshot {
	return fwengine.Snapshot{
		SpotFundsLimitMode: mode,
		Assets:             testAssets(),
		Accounts:           []domain.Account{account("acc-1")},
		Balances:           []domain.Balance{fundedBalance("acc-1", "USD", "10000")},
		PositionLimits:     limits,
	}
}

func configureCeilings(t *testing.T, eng fwengine.Engine, limits ...domain.LimitPosition) {
	t.Helper()
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
		fwengine.LimitSet{PositionLimits: limits}); err != nil {
		t.Fatalf("configure %+v: %v", limits, err)
	}
}

// Each step replaces the complete set. The same expectations hold on the live
// engine and on one built from the set.
func TestShortLimit_Transitions(t *testing.T) {
	t.Parallel()
	type probe struct{ side, quantity, code string }
	const buy, sell = string(domain.OrderSideBuy), string(domain.OrderSideSell)
	for _, tc := range []struct {
		mode domain.SpotFundsLimitMode
		// ungated is the outcome of a sale beyond the holding without S.
		ungated string
	}{{domain.SpotFundsLimitModeEnforce, noFunds}, {domain.SpotFundsLimitModeTrackOnly, ""}} {
		steps := []struct {
			maxPosition, maxShort string
			probes                []probe
		}{
			{"", "10", []probe{{sell, "10", ""}, {sell, "10.00000001", overLimit}, {buy, "50", ""}}},
			{"", "5", []probe{{sell, "5", ""}, {sell, "6", overLimit}, {buy, "50", ""}}},
			{"3", "5", []probe{{sell, "3", ""}, {sell, "4", overLimit}, {buy, "3", ""}, {buy, "4", overLimit}}},
			{"8", "5", []probe{{sell, "5", ""}, {sell, "6", overLimit}, {buy, "8", ""}, {buy, "9", overLimit}}},
			{"8", "", []probe{{sell, "8", tc.ungated}, {buy, "8", ""}, {buy, "9", overLimit}}},
			{"8", "0", []probe{{sell, "1", overLimit}, {buy, "8", ""}, {buy, "9", overLimit}}},
			{"", "0", []probe{{sell, "1", overLimit}, {buy, "50", ""}}},
			{"", "", []probe{{sell, "1", tc.ungated}, {buy, "50", ""}}},
			{"", "2", []probe{{sell, "2", ""}, {sell, "3", overLimit}}},
			{"8", "", []probe{{sell, "8", tc.ungated}, {buy, "9", overLimit}}},
			{"", "", []probe{{sell, "9", tc.ungated}, {buy, "50", ""}}},
		}
		for _, path := range []string{"runtime", "build"} {
			t.Run(string(tc.mode)+"/"+path, func(t *testing.T) {
				t.Parallel()
				eng := buildOrderSizeInstanceEngine(t, flatSnapshot(tc.mode))
				current := 0
				defer func() {
					if t.Failed() {
						t.Logf("failed at step %d", current)
					}
				}()
				for i, step := range steps {
					current = i
					var limits []domain.LimitPosition
					if step.maxPosition != "" || step.maxShort != "" {
						limits = append(limits, ceilings(domain.RuleModeReject, step.maxPosition, step.maxShort))
					}
					if path == "build" {
						eng = buildOrderSizeInstanceEngine(t, flatSnapshot(tc.mode, limits...))
					} else {
						configureCeilings(t, eng, limits...)
					}
					applied := eng.positionLimits
					if len(applied) != len(limits) {
						t.Fatalf("step %d applied %+v, want %d entries", i, applied, len(limits))
					}
					for key, value := range applied {
						if key.mode != reject.RuleModeReject || value.maxPosition.text != step.maxPosition || value.maxShort.text != step.maxShort ||
							value.maxPosition.quantity.IsSet() != (step.maxPosition != "") || value.maxShort.quantity.IsSet() != (step.maxShort != "") {
							t.Fatalf("step %d applied %+v, want %q and %q", i, value, step.maxPosition, step.maxShort)
						}
					}
					for _, p := range step.probes {
						assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSide(p.side), p.quantity, "1"), p.code)
					}
				}
			})
		}
	}
}

func TestShortLimit_Modes(t *testing.T) {
	t.Parallel()
	sell := func(quantity string) domain.OrderProbe {
		return checkProbe("acc-1", domain.OrderSideSell, quantity, "1")
	}
	for _, review := range []domain.RuleMode{domain.RuleModeReviewWithHold, domain.RuleModeReviewWithoutHold} {
		t.Run(string(review), func(t *testing.T) {
			t.Parallel()
			eng := buildOrderSizeInstanceEngine(t, flatSnapshot(domain.SpotFundsLimitModeEnforce, ceilings(review, "", "5")))
			assertPositionLimitCheck(t, eng, sell("5"), "")
			assertPositionLimitCheck(t, eng, sell("6"), "", review)

			configureCeilings(t, eng, ceilings(domain.RuleModeReject, "", "10"), ceilings(review, "", "5"))
			assertPositionLimitCheck(t, eng, sell("5"), "")
			assertPositionLimitCheck(t, eng, sell("6"), "", review)
			assertPositionLimitCheck(t, eng, sell("10"), "", review)
			assertPositionLimitCheck(t, eng, sell("11"), overLimit)

			// A long ceiling alone in the reject mode still bounds the short that
			// the review S permits.
			configureCeilings(t, eng, ceilings(domain.RuleModeReject, "20", ""), ceilings(review, "", "10"))
			assertPositionLimitCheck(t, eng, sell("10"), "")
			assertPositionLimitCheck(t, eng, sell("11"), "", review)
			assertPositionLimitCheck(t, eng, sell("20"), "", review)
			assertPositionLimitCheck(t, eng, sell("21"), overLimit)

			// The remaining review S keeps the holding check lifted; the last one
			// removed restores it.
			configureCeilings(t, eng, ceilings(review, "", "5"))
			assertPositionLimitCheck(t, eng, sell("11"), "", review)
			configureCeilings(t, eng, ceilings(review, "7", ""))
			assertPositionLimitCheck(t, eng, sell("1"), noFunds)
		})
	}
}

func TestShortLimit_OpenSales(t *testing.T) {
	t.Parallel()
	eng := buildOrderSizeInstanceEngine(t, flatSnapshot(domain.SpotFundsLimitModeEnforce, ceilings(domain.RuleModeReject, "", "10")))
	order := testOrder()
	order.Account, order.Side, order.AmountValue, order.Price = "acc-1", domain.OrderSideSell, "6", "1"
	if out, err := materializeOrderResult(eng, order); err != nil || out.Verdict != domain.VerdictAccept {
		t.Fatalf("open sale of 6 = %+v, %v", out, err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideSell, "4", "1"), "")
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideSell, "5", "1"), overLimit)
}

func TestShortLimit_RenameAndRemovedAsset(t *testing.T) {
	t.Parallel()
	snap := flatSnapshot(domain.SpotFundsLimitModeEnforce, ceilings(domain.RuleModeReject, "", "10"))
	eng := buildOrderSizeInstanceEngine(t, snap)
	acct, asset := snap.Accounts[0], testAsset("AAPL")
	acct.Code, asset.Code = "renamed", "renamed-asset"
	if err := eng.RenameAccountResolverEntry("acc-1", acct); err != nil {
		t.Fatal(err)
	}
	if err := eng.RenameAssetResolverEntry("AAPL", asset); err != nil {
		t.Fatal(err)
	}
	sell := checkProbe("renamed", domain.OrderSideSell, "11", "1")
	sell.BaseAsset = asset.Code
	assertPositionLimitCheck(t, eng, sell, overLimit)
	limit := ceilings(domain.RuleModeReject, "", "11")
	limit.Account, limit.Asset = acct.Code, asset.Code
	configureCeilings(t, eng, limit)
	assertPositionLimitCheck(t, eng, sell, "")
	if err := eng.RemoveAssetResolverEntry(asset); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
		fwengine.LimitSet{PositionLimits: []domain.LimitPosition{limit}}); !internalFailureAnswer(err) {
		t.Fatalf("configure an asset without a resolver entry = %v, want an internal error", err)
	}
	configureCeilings(t, eng)
	if err := eng.AddAssetResolverEntry(asset); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, sell, noFunds)
}

// A bad ceiling anywhere in the set is found before the first SDK call.
func TestShortLimit_AtomicValidation(t *testing.T) {
	t.Parallel()
	for _, bad := range []domain.LimitPosition{
		ceilings(domain.RuleModeReject, "", "-1"),
		ceilings(domain.RuleModeReject, "20", "ten"),
		ceilings(domain.RuleModeReject, "ten", "20"),
		ceilings(domain.RuleModeReject, "", "1e1"),
	} {
		t.Run(bad.MaxPosition+"/"+bad.MaxShort, func(t *testing.T) {
			t.Parallel()
			snap := flatSnapshot(domain.SpotFundsLimitModeEnforce)
			valid := ceilings(domain.RuleModeReject, "", "10")
			valid.Asset = "MSFT"
			snap.PositionLimits = []domain.LimitPosition{valid}
			eng := buildOrderSizeInstanceEngine(t, snap)
			valid.MaxShort = "20"
			for _, limits := range [][]domain.LimitPosition{{valid, bad}, {bad, valid}} {
				if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
					fwengine.LimitSet{PositionLimits: limits}); !internalFailureAnswer(err) || !strings.Contains(err.Error(), domain.PolicyPositionLimit) {
					t.Fatalf("configure %+v = %v, want a position_limit internal error", limits, err)
				}
				probe := checkProbe("acc-1", domain.OrderSideSell, "11", "1")
				assertPositionLimitCheck(t, eng, probe, noFunds)
				probe.BaseAsset = "MSFT"
				assertPositionLimitCheck(t, eng, probe, overLimit)
			}
		})
	}
}

// A short sale credits the proceeds bucket, not free money.
func TestShortLimit_ShortFromFlat(t *testing.T) {
	t.Parallel()
	limit := domain.LimitPosition{Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset, Account: testAccount, Asset: testBase, MaxShort: "10"}
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeEnforce)
	configureCeilings(t, e, limit)
	if err := seedBalance(eng, domain.Balance{Account: testAccount, Asset: testQuote, Available: "10000"}, e.res); err != nil {
		t.Fatal(err)
	}
	sell := checkProbe(testAccount, domain.OrderSideSell, "11", "100")
	assertPositionLimitCheck(t, e, sell, overLimit)
	sell.AmountValue = "10"
	assertPositionLimitCheck(t, e, sell, "")
	order := domain.Order{
		Account: testAccount, BaseAsset: testBase, QuoteAsset: testQuote, Side: domain.OrderSideSell,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "10", Price: "100",
	}
	proceedsFill(t, e, order, "10")
	requireBucket(t, e, "0", "1000")
	requireFree(t, e, "0", "10000")
	other := checkProbe(testAccount, domain.OrderSideBuy, "105", "100")
	other.BaseAsset = "GBP"
	assertPositionLimitCheck(t, e, other, noFunds)
	other.AmountValue = "100"
	assertPositionLimitCheck(t, e, other, "")
	sell.AmountValue = "0.00000001"
	assertPositionLimitCheck(t, e, sell, overLimit)
}
