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
	"slices"
	"strings"
	"sync"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/internal/polltest"
	"go.openpit.dev/openpit/reject"
)

func TestPositionLimit_RuleModes(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.RuleMode{
		domain.RuleModeReject, domain.RuleModeReviewWithHold, domain.RuleModeReviewWithoutHold,
	} {
		for _, runtime := range []bool{false, true} {
			path := "build"
			if runtime {
				path = "runtime"
			}
			t.Run(string(mode)+"/"+path, func(t *testing.T) {
				limit := positionLimit("acc-1", "AAPL", "100")
				limit.Mode = mode
				snap := positionLimitSnapshot()
				if !runtime {
					snap.PositionLimits = []domain.LimitPosition{limit}
				}
				eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
				if err != nil {
					t.Fatal(err)
				}
				defer eng.Stop()
				if runtime {
					if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
						fwengine.LimitSet{PositionLimits: []domain.LimitPosition{limit}}); err != nil {
						t.Fatal(err)
					}
				}
				want := domain.VerdictReview
				if mode == domain.RuleModeReject {
					want = domain.VerdictReject
				}
				order := domain.Order{Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
					Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "11", Price: "1"}
				assertCountingLimitOrder(t, eng, order, want, mode, nameSpotFunds, domain.RejectCodePositionLimitExceeded)
			})
		}
	}
}

func TestPositionLimit_SamePairModesCoexist(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.RuleMode{domain.RuleModeReviewWithHold, domain.RuleModeReviewWithoutHold} {
		for _, runtime := range []bool{false, true} {
			for _, qty := range []string{"6", "11"} {
				path := "build"
				if runtime {
					path = "runtime"
				}
				t.Run(string(mode)+"/"+path+"/"+qty, func(t *testing.T) {
					rejectLimit := positionLimit("acc-1", "AAPL", "100")
					reviewLimit := positionLimit("acc-1", "AAPL", "95")
					reviewLimit.Mode = mode
					limits := []domain.LimitPosition{rejectLimit, reviewLimit}
					snap := positionLimitSnapshot()
					if !runtime {
						snap.PositionLimits = limits
					}
					eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
					if err != nil {
						t.Fatal(err)
					}
					defer eng.Stop()
					if runtime {
						if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
							fwengine.LimitSet{PositionLimits: limits}); err != nil {
							t.Fatal(err)
						}
					}
					if got := len(eng.(*openPitEngine).positionLimits); got != 2 {
						t.Fatalf("applied barriers = %d, want two modes for the same pair", got)
					}
					want := domain.VerdictReview
					if qty == "11" {
						want = domain.VerdictReject
					}
					order := domain.Order{Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
						Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: qty, Price: "1"}
					assertCountingLimitOrder(t, eng, order, want, mode, nameSpotFunds, domain.RejectCodePositionLimitExceeded)
				})
			}
		}
	}
}

func TestPositionLimit_ModeKeysRetuneAndClear(t *testing.T) {
	t.Parallel()
	for _, mode := range []domain.RuleMode{domain.RuleModeReviewWithHold, domain.RuleModeReviewWithoutHold} {
		for _, clearReject := range []bool{false, true} {
			removed := "review"
			if clearReject {
				removed = "reject"
			}
			t.Run(string(mode)+"/clear_"+removed, func(t *testing.T) {
				rejectLimit := positionLimit("acc-1", "AAPL", "100")
				reviewLimit := positionLimit("acc-1", "AAPL", "95")
				reviewLimit.Mode = mode
				snap := positionLimitSnapshot()
				snap.PositionLimits = []domain.LimitPosition{rejectLimit, reviewLimit}
				engine, err := newTestOpenPitEngineBuildFunc(t)(snap)
				if err != nil {
					t.Fatal(err)
				}
				eng := engine.(*openPitEngine)
				defer eng.Stop()
				configure := func(limits ...domain.LimitPosition) {
					t.Helper()
					if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
						fwengine.LimitSet{PositionLimits: limits}); err != nil {
						t.Fatal(err)
					}
				}
				assertApplied := func(wantReject, wantReview string) {
					t.Helper()
					account, err := eng.res.account("acc-1")
					if err != nil {
						t.Fatal(err)
					}
					asset, err := eng.res.asset("AAPL")
					if err != nil {
						t.Fatal(err)
					}
					sdkMode := reject.RuleModeReviewWithHold
					if mode == domain.RuleModeReviewWithoutHold {
						sdkMode = reject.RuleModeReviewWithoutHold
					}
					for sdkMode, maximum := range map[reject.RuleMode]string{
						reject.RuleModeReject: wantReject, sdkMode: wantReview,
					} {
						value, exists := eng.positionLimits[accountAssetKey{account: account, asset: asset.Safe(), mode: sdkMode}]
						if exists != (maximum != "") || value.maxPosition.text != maximum {
							t.Fatalf("mode %v applied = %+v, exists=%t; want %q", sdkMode, value, exists, maximum)
						}
					}
				}
				assertApplied("100", "95")
				probe := func(quantity string, want domain.Verdict) {
					t.Helper()
					out, err := materializeCheckedOrder(eng, checkProbe("acc-1", domain.OrderSideBuy, quantity, "1"))
					if err != nil {
						t.Fatal(err)
					}
					switch want {
					case domain.VerdictAccept:
						if !out.Passed || len(out.Reviews) != 0 || len(out.Rejects) != 0 {
							t.Fatalf("probe %s = %+v, want accept", quantity, out)
						}
					case domain.VerdictReview:
						if !out.Passed || len(out.Rejects) != 0 || len(out.Reviews) != 1 || out.Reviews[0].Mode != mode ||
							out.Reviews[0].Code != domain.RejectCodePositionLimitExceeded {
							t.Fatalf("probe %s = %+v, want %s review", quantity, out, mode)
						}
					case domain.VerdictReject:
						if out.Passed || len(out.Reviews) != 0 || !hasRejectCode(out.Rejects, domain.RejectCodePositionLimitExceeded) {
							t.Fatalf("probe %s = %+v, want position limit reject", quantity, out)
						}
					default:
						t.Fatalf("probe %s: unsupported expected verdict %q", quantity, want)
					}
				}
				reviewLimit.MaxPosition = "96"
				configure(rejectLimit, reviewLimit)
				assertApplied("100", "96")
				probe("6", domain.VerdictAccept)
				rejectLimit.MaxPosition = "101"
				configure(rejectLimit, reviewLimit)
				assertApplied("101", "96")
				probe("11", domain.VerdictReview)
				invalid := reviewLimit
				invalid.MaxPosition = "-1"
				if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
					fwengine.LimitSet{PositionLimits: []domain.LimitPosition{rejectLimit, invalid}}); err == nil {
					t.Fatal("invalid complete set accepted")
				}
				assertApplied("101", "96")
				want := domain.VerdictAccept
				quantity := "7"
				if clearReject {
					configure(reviewLimit)
					assertApplied("", "96")
					want = domain.VerdictReview
					quantity = "12"
				} else {
					configure(rejectLimit)
					assertApplied("101", "")
					probe("12", domain.VerdictReject)
				}
				probe(quantity, want)
				if len(eng.positionLimits) != 1 {
					t.Fatalf("applied = %+v, want one remaining mode", eng.positionLimits)
				}
				order := domain.Order{Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
					Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: quantity, Price: "1"}
				assertCountingLimitOrder(t, eng, order, want, mode, nameSpotFunds, domain.RejectCodePositionLimitExceeded)
			})
		}
	}
}

func positionLimit(acct, asset, maximum string) domain.LimitPosition {
	return domain.LimitPosition{Mode: domain.RuleModeReject,
		Scope: domain.ScopeAccountAsset, Account: domain.AccountID(acct),
		Asset: asset, MaxPosition: maximum,
	}
}

func positionLimitSnapshot() fwengine.Snapshot {
	return fwengine.Snapshot{
		SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce,
		Assets:             testAssets(),
		Accounts:           []domain.Account{account("acc-1"), account("acc-2")},
		Balances: []domain.Balance{
			fundedBalance("acc-1", "USD", "10000"),
			fundedBalance("acc-1", "AAPL", "90"),
			fundedBalance("acc-1", "MSFT", "90"),
			fundedBalance("acc-2", "USD", "10000"),
			fundedBalance("acc-2", "AAPL", "90"),
			fundedBalance("acc-2", "MSFT", "90"),
		},
	}
}

const (
	overLimit = domain.RejectCodePositionLimitExceeded
	noFunds   = domain.RejectCodeInsufficientFunds
)

// assertPositionLimitCheck dry-runs probe and requires exactly the given
// outcome from Spot Funds: one order reject of code, or, when code is empty, a
// pass with one position-limit mark per review mode.
func assertPositionLimitCheck(
	t *testing.T, eng fwengine.Engine, probe domain.OrderProbe, code string, reviews ...domain.RuleMode,
) {
	t.Helper()
	out, err := materializeCheckedOrder(eng, probe)
	if err != nil {
		t.Fatalf("CheckOrder(%+v): %v", probe, err)
	}
	if out.Passed != (code == "") {
		t.Fatalf("CheckOrder(%s, %s, %s, %s) = %+v, want reject %q reviews %v",
			probe.Account, probe.Side, probe.BaseAsset, probe.AmountValue, out, code, reviews)
	}
	if out.WouldBlock != nil {
		t.Fatalf("position limit must not block the account: %+v", out.WouldBlock)
	}
	if code != "" {
		if len(out.Rejects) != 1 || len(out.Reviews) != 0 {
			t.Fatalf("want one %s reject, got %+v reviews %+v", code, out.Rejects, out.Reviews)
		}
		if got := out.Rejects[0]; got.Code != code || got.Policy != nameSpotFunds || got.Scope != "order" {
			t.Fatalf("reject = %+v, want code=%s policy=%s scope=order", got, code, nameSpotFunds)
		}
		return
	}
	if len(out.Rejects) != 0 {
		t.Fatalf("passing order has rejects: %+v", out.Rejects)
	}
	var marks []domain.RuleMode
	for _, got := range out.Reviews {
		if got.Code != overLimit || got.Policy != nameSpotFunds || got.Scope != "order" {
			t.Fatalf("review = %+v, want code=%s policy=%s scope=order", got, overLimit, nameSpotFunds)
		}
		marks = append(marks, got.Mode)
	}
	slices.Sort(marks)
	slices.Sort(reviews)
	if !slices.Equal(marks, reviews) {
		t.Fatalf("CheckOrder(%s, %s, %s, %s) review modes = %v, want %v",
			probe.Account, probe.Side, probe.BaseAsset, probe.AmountValue, marks, reviews)
	}
}

func TestPositionLimit_LongBoundaryAndNoAccountBlock(t *testing.T) {
	t.Parallel()
	eng, err := newTestOpenPitEngineBuildFunc(t)(positionLimitSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
		fwengine.LimitSet{PositionLimits: []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}},
	); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "10", "1"), "")
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "10.00000001", "1"), overLimit)
	order := testOrder()
	order.Account, order.AmountValue, order.Price = "acc-1", "10.00000001", "1"
	rejected, err := materializeOrderResult(eng, order)
	if err != nil {
		t.Fatal(err)
	}
	if (rejected.Verdict == domain.VerdictAccept) || len(rejected.Blocks) != 0 || len(rejected.Rejects) != 1 ||
		rejected.Rejects[0].Code != domain.RejectCodePositionLimitExceeded ||
		rejected.Rejects[0].Policy != nameSpotFunds || rejected.Rejects[0].Scope != "order" {
		t.Fatalf("submitted over-ceiling order = %+v, want order reject without account block", rejected)
	}
	order.AmountValue = "10"
	accepted, err := materializeOrderResult(eng, order)
	if err != nil || accepted.Verdict != domain.VerdictAccept || len(accepted.Blocks) != 0 {
		t.Fatalf("boundary order after rejection = %+v, %v, want accepted without block", accepted, err)
	}
}

func TestPositionLimit_ShortBoundary(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	// TrackOnly disables funds-shortfall gating, so the independent position
	// ceiling can judge an order increasing an existing short position.
	snap.SpotFundsLimitMode = domain.SpotFundsLimitModeTrackOnly
	snap.Balances[1].Available = "-90"
	eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
		fwengine.LimitSet{PositionLimits: []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}},
	); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideSell, "10", "1"), "")
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideSell, "10.00000001", "1"), overLimit)
	order := testOrder()
	order.Account, order.Side, order.AmountValue, order.Price = "acc-1", domain.OrderSideSell, "10.00000001", "1"
	rejected, err := materializeOrderResult(eng, order)
	if err != nil || (rejected.Verdict == domain.VerdictAccept) || len(rejected.Blocks) != 0 ||
		len(rejected.Rejects) != 1 || rejected.Rejects[0].Code != domain.RejectCodePositionLimitExceeded ||
		rejected.Rejects[0].Policy != nameSpotFunds || rejected.Rejects[0].Scope != "order" {
		t.Fatalf("submitted short order = %+v, %v, want position-limit reject without block", rejected, err)
	}
	order.AmountValue = "10"
	accepted, err := materializeOrderResult(eng, order)
	if err != nil || accepted.Verdict != domain.VerdictAccept {
		t.Fatalf("short boundary order after rejection = %+v, %v, want accepted", accepted, err)
	}
}

func TestPositionLimit_IndependentPairs(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	snap.PositionLimits = []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}
	eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "11", "1"), overLimit)
	assertPositionLimitCheck(t, eng, checkProbe("acc-2", domain.OrderSideBuy, "11", "1"), "")
	probe := checkProbe("acc-1", domain.OrderSideBuy, "11", "1")
	probe.BaseAsset = "MSFT"
	assertPositionLimitCheck(t, eng, probe, "")
}

func TestPositionLimit_ChangeAndClear(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	snap.PositionLimits = []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}
	eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	probe := checkProbe("acc-1", domain.OrderSideBuy, "10.00000001", "1")
	assertPositionLimitCheck(t, eng, probe, overLimit)
	for _, maximum := range []string{"100.00000001", "100", "0", ""} {
		var limits []domain.LimitPosition
		if maximum != "" {
			limits = []domain.LimitPosition{positionLimit("acc-1", "AAPL", maximum)}
		}
		if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
			fwengine.LimitSet{PositionLimits: limits},
		); err != nil {
			t.Fatalf("configure maximum %q: %v", maximum, err)
		}
		code := overLimit
		if maximum == "" || maximum == "100.00000001" {
			code = ""
		}
		assertPositionLimitCheck(t, eng, probe, code)
	}
}

func TestPositionLimit_VanishedPair(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	snap.PositionLimits = []domain.LimitPosition{
		positionLimit("acc-1", "AAPL", "100"), positionLimit("acc-2", "AAPL", "100"),
	}
	eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	assertPositionLimitCheck(t, eng, checkProbe("acc-2", domain.OrderSideBuy, "11", "1"), overLimit)
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
		fwengine.LimitSet{PositionLimits: snap.PositionLimits[:1]},
	); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-2", domain.OrderSideBuy, "11", "1"), "")
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "11", "1"), overLimit)
}

func TestPositionLimit_RenameAndClear(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	snap.PositionLimits = []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}
	eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	acct := snap.Accounts[0]
	acct.Code = "renamed"
	if err := eng.RenameAccountResolverEntry("acc-1", acct); err != nil {
		t.Fatal(err)
	}
	asset := testAsset("AAPL")
	asset.Code = "renamed-asset"
	if err := eng.RenameAssetResolverEntry("AAPL", asset); err != nil {
		t.Fatal(err)
	}
	probe := checkProbe("renamed", domain.OrderSideBuy, "10.00000001", "1")
	probe.BaseAsset = asset.Code
	assertPositionLimitCheck(t, eng, probe, overLimit)
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
		fwengine.LimitSet{PositionLimits: []domain.LimitPosition{
			positionLimit("renamed", asset.Code, "100.00000001"),
		}},
	); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, probe, "")
	probe.AmountValue = "11"
	assertPositionLimitCheck(t, eng, probe, overLimit)
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit, fwengine.LimitSet{}); err != nil {
		t.Fatal(err)
	}
	probe.AmountValue = "100"
	assertPositionLimitCheck(t, eng, probe, "")
}

func TestPositionLimit_RemovedResolverAssetCanBeCleared(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	snap.PositionLimits = []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}
	eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	asset := testAsset("AAPL")
	if err := eng.RemoveAssetResolverEntry(asset); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit, fwengine.LimitSet{}); err != nil {
		t.Fatalf("clear pair without resolver asset: %v", err)
	}
	if err := eng.AddAssetResolverEntry(asset); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "100", "1"), "")
}

func TestPositionLimit_BuildAndRebuild(t *testing.T) {
	t.Parallel()
	snap := positionLimitSnapshot()
	snap.PositionLimits = []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}
	build := newTestOpenPitEngineBuildFunc(t)
	eng, err := build(snap)
	if err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "10.00000001", "1"), overLimit)
	eng.Stop()
	snap.PositionLimits = nil
	rebuilt, err := build(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer rebuilt.Stop()
	assertPositionLimitCheck(t, rebuilt, checkProbe("acc-1", domain.OrderSideBuy, "10.00000001", "1"), "")
}

func TestPositionLimit_BuildRejectsInvalidStoredSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		limits []domain.LimitPosition
	}{
		{
			name:   "unknown account",
			limits: []domain.LimitPosition{positionLimit("unknown", "AAPL", "100")},
		},
		{
			name:   "unknown asset",
			limits: []domain.LimitPosition{positionLimit("acc-1", "unknown", "100")},
		},
		{
			name: "duplicate pair",
			limits: []domain.LimitPosition{
				positionLimit("acc-1", "AAPL", "100"),
				positionLimit("acc-1", "AAPL", "200"),
			},
		},
		{
			name:   "invalid value",
			limits: []domain.LimitPosition{positionLimit("acc-1", "AAPL", "-1")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := positionLimitSnapshot()
			snap.PositionLimits = tc.limits
			eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
			if eng != nil {
				defer eng.Stop()
			}
			if !internalFailureAnswer(err) {
				t.Errorf("build invalid stored position limits = %v, want internal error", err)
			}
			if eng != nil {
				t.Error("build invalid stored position limits returned a non-nil engine")
			}
		})
	}
}

func TestPositionLimit_AtomicValidation(t *testing.T) {
	t.Parallel()
	for _, bad := range []domain.LimitPosition{
		positionLimit("acc-2", "unknown", "100"),
		positionLimit("unknown", "AAPL", "100"),
		positionLimit("acc-2", "AAPL", "-1"),
		positionLimit("acc-2", "AAPL", ""),
		{Mode: domain.RuleModeReject, Scope: domain.ScopeGlobal, MaxPosition: "100"},
		positionLimit("acc-1", "AAPL", "200"),
	} {
		t.Run(string(bad.Account)+"/"+bad.Asset+"/"+bad.MaxPosition, func(t *testing.T) {
			snap := positionLimitSnapshot()
			snap.PositionLimits = []domain.LimitPosition{
				positionLimit("acc-1", "AAPL", "100"), positionLimit("acc-2", "MSFT", "100"),
			}
			eng, err := newTestOpenPitEngineBuildFunc(t)(snap)
			if err != nil {
				t.Fatal(err)
			}
			defer eng.Stop()
			_, err = eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
				fwengine.LimitSet{PositionLimits: []domain.LimitPosition{
					positionLimit("acc-1", "AAPL", "110"), bad,
				}},
			)
			if !internalFailureAnswer(err) || !strings.Contains(err.Error(), domain.PolicyPositionLimit) {
				t.Fatalf("invalid complete set = %v, want position_limit 500 internal", err)
			}
			assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "11", "1"), overLimit)
			probe := checkProbe("acc-2", domain.OrderSideBuy, "11", "1")
			probe.BaseAsset = "MSFT"
			assertPositionLimitCheck(t, eng, probe, overLimit)
		})
	}
}

// Every round replaces the complete set with independent ceilings per pair and
// mode. Within a mode the smaller ceiling bounds a sale and only MaxPosition
// bounds a buy; without MaxShort in any mode a sale beyond the holding lacks
// funds.
func TestPositionLimit_RandomizedCompleteSets(t *testing.T) {
	t.Parallel()
	eng, err := newTestOpenPitEngineBuildFunc(t)(positionLimitSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	rng := rand.New(rand.NewSource(281))
	// Quantities are counted in units of 1e-8, exact in int64.
	const held = 90e8
	type ceiling struct {
		text  string
		units int64
	}
	values := []ceiling{
		{}, {}, {}, {}, {"0", 0}, {"05.0", 5e8}, {"5.00000001", 5e8 + 1},
		{"99.99999999", 100e8 - 1}, {"100", 100e8}, {"100.00000001", 100e8 + 1},
	}
	type barrier struct {
		mode                  domain.RuleMode
		maxPosition, maxShort ceiling
	}
	for round := range 50 {
		var limits []domain.LimitPosition
		var sets [4][]barrier
		for pair := range sets {
			for _, mode := range []domain.RuleMode{
				domain.RuleModeReject, domain.RuleModeReviewWithHold, domain.RuleModeReviewWithoutHold,
			} {
				b := barrier{mode, values[rng.Intn(len(values))], values[rng.Intn(len(values))]}
				if b.maxPosition.text == "" && b.maxShort.text == "" {
					continue
				}
				limit := positionLimit(
					[]string{"acc-1", "acc-2"}[pair/2], []string{"AAPL", "MSFT"}[pair%2], b.maxPosition.text,
				)
				limit.Mode, limit.MaxShort = mode, b.maxShort.text
				sets[pair], limits = append(sets[pair], b), append(limits, limit)
			}
		}
		rng.Shuffle(len(limits), func(i, j int) { limits[i], limits[j] = limits[j], limits[i] })
		for repeat := range 2 {
			if _, err := eng.ConfigurePolicy(context.Background(), domain.PolicyPositionLimit,
				fwengine.LimitSet{PositionLimits: limits},
			); err != nil {
				t.Fatalf("round %d repeat %d: %v", round, repeat, err)
			}
			for pair, set := range sets {
				// check places an order that takes the position to the given
				// distance from zero on its side.
				check := func(side domain.OrderSide, position int64) {
					defer func() {
						if t.Failed() {
							t.Logf("round %d repeat %d pair %d set %+v", round, repeat, pair, set)
						}
					}()
					quantity, code := position-held, ""
					var reviews []domain.RuleMode
					if side == domain.OrderSideSell {
						quantity = position + held
						if position > 0 && !slices.ContainsFunc(set, func(b barrier) bool { return b.maxShort.text != "" }) {
							code = noFunds
						}
					}
					if quantity <= 0 {
						return
					}
					for _, b := range set {
						if (b.maxPosition.text == "" || position <= b.maxPosition.units) &&
							(side == domain.OrderSideBuy || b.maxShort.text == "" || position <= b.maxShort.units) {
							continue
						}
						if b.mode != domain.RuleModeReject {
							reviews = append(reviews, b.mode)
						} else if code == "" {
							code = overLimit
						}
					}
					probe := checkProbe([]string{"acc-1", "acc-2"}[pair/2], side,
						fmt.Sprintf("%d.%08d", quantity/1e8, quantity%1e8), "1")
					probe.BaseAsset = []string{"AAPL", "MSFT"}[pair%2]
					assertPositionLimitCheck(t, eng, probe, code, reviews...)
				}
				edges := []int64{0, held}
				for _, b := range set {
					edges = append(edges, b.maxPosition.units, b.maxShort.units)
				}
				slices.Sort(edges)
				for _, edge := range slices.Compact(edges) {
					for _, position := range []int64{edge, edge + 1} {
						check(domain.OrderSideBuy, position)
						check(domain.OrderSideSell, position)
					}
				}
			}
		}
	}
}

func TestPositionLimit_RetuneWaitsForLaneAndFinishesAfterCancellation(t *testing.T) {
	eng, err := newTestOpenPitEngineBuildFunc(t)(positionLimitSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	acct, err := eng.AccountID("acc-1")
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	freeLane := func() { releaseOnce.Do(func() { close(release) }) }
	defer freeLane()
	held := eng.AsyncEngine().Submit(context.Background(), acct, func() error {
		close(started)
		<-release
		return nil
	})
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retuned := make(chan error, 1)
	go func() {
		_, err := eng.ConfigurePolicy(ctx, domain.PolicyPositionLimit,
			fwengine.LimitSet{PositionLimits: []domain.LimitPosition{positionLimit("acc-1", "AAPL", "100")}},
		)
		retuned <- err
	}()
	adapter := eng.(*openPitEngine)
	polltest.Until(func() bool {
		if !adapter.mu.TryLock() {
			return true
		}
		adapter.mu.Unlock()
		return false
	}) // Position retune acquired the adapter mutex.
	select {
	case err := <-retuned:
		t.Fatalf("position retune finished while a lane was busy: %v", err)
	default:
	}
	cancel()
	freeLane()
	if err := <-retuned; err != nil {
		t.Fatalf("position retune after cancellation = %v, want completed update", err)
	}
	waitCtx := t.Context()
	if _, err := held.Await(waitCtx); err != nil {
		t.Fatal(err)
	}
	assertPositionLimitCheck(t, eng, checkProbe("acc-1", domain.OrderSideBuy, "11", "1"), overLimit)
}
