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
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/openpit"
	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/reject"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/adjustoutcome"
)

func proceedsEngine(t *testing.T, mode domain.SpotFundsLimitMode) (*openPitEngine, *openpit.Engine) {
	t.Helper()
	return proceedsEngineWithLimits(t, mode, fwengine.LimitSet{})
}

func proceedsEngineWithLimits(t *testing.T, mode domain.SpotFundsLimitMode, limits fwengine.LimitSet) (*openPitEngine, *openpit.Engine) {
	t.Helper()
	eur := testAsset("EUR")
	eur.EngineAssetID = 10
	acct := account(testAccount)
	acct.Currency = testQuote
	snap := fwengine.Snapshot{
		SpotFundsLimitMode:       mode,
		Accounts:                 []domain.Account{acct},
		Assets:                   []domain.Asset{testAsset(testBase), testAsset(testQuote), eur, testAsset("GBP")},
		OrderSizeLimits:          limits.OrderSizeLimits,
		SpotFundsPnlBoundsLimits: limits.SpotFundsPnlBoundsLimits,
	}
	e, eng := newSnapshotTestEngine(t, snap)
	if err := hydrateCurrencies(eng, snap.Accounts, snap.Groups, e.res); err != nil {
		t.Fatal(err)
	}
	return e, eng
}

func proceedsRequest(currency, delta string) domain.AdjustmentRequest {
	return domain.AdjustmentRequest{Asset: testBase, ShortProceeds: &domain.ShortProceedsAdjustment{
		Currency: currency, Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: delta},
	}}
}

func requireSize(t *testing.T, got param.PositionSize, want string) {
	t.Helper()
	expected, err := param.NewPositionSizeFromString(want)
	if err != nil || !expected.Equal(got) {
		t.Fatalf("amount %s, want %s (%v)", got, want, err)
	}
}

func requireBucket(t *testing.T, e *openPitEngine, eur, usd string) {
	t.Helper()
	batch := rawRequestBatch(t, e, testAccount, proceedsRequest("EUR", "0"), proceedsRequest("USD", "0"))
	if batch.BatchError.IsSet() || len(batch.Outcomes) != 2 {
		t.Fatalf("bucket probe: %+v", batch)
	}
	for i, want := range []string{eur, usd} {
		entry := batch.Outcomes[i].Entry
		p, ok := entry.ShortProceeds.Get()
		if !ok || entry.Asset.Safe() != "1" || p.Currency.Safe() != []string{"10", "2"}[i] || !p.Amount.Delta.IsZero() {
			t.Fatalf("unexpected raw proceeds at %d: %+v", i, p)
		}
		requireSize(t, p.Amount.Absolute, want)
	}
}

func requireFree(t *testing.T, e *openPitEngine, eur, usd string) {
	t.Helper()
	zero := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}
	batch := rawRequestBatch(t, e, testAccount, domain.AdjustmentRequest{Asset: "EUR", Balance: zero},
		domain.AdjustmentRequest{Asset: "USD", Balance: zero})
	if len(batch.Outcomes) != 2 {
		t.Fatalf("free funds: %+v", batch)
	}
	for i, want := range []string{eur, usd} {
		amount, ok := batch.Outcomes[i].Entry.Balance.Get()
		if !ok {
			t.Fatal("missing free funds")
		}
		requireSize(t, amount.Absolute, want)
	}
}

func seedShort(t *testing.T, e *openPitEngine, eng *openpit.Engine, quantity, eur, usd string) {
	t.Helper()
	err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testBase, Available: quantity, AverageEntryPrice: "100", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: eur}, {Currency: "USD", Amount: usd}}}, e.res)
	if err != nil {
		t.Fatal(err)
	}
	requireBucket(t, e, eur, usd)
}

func TestShortProceedsSeed(t *testing.T) {
	for _, mode := range []domain.SpotFundsLimitMode{domain.SpotFundsLimitModeTrackOnly, domain.SpotFundsLimitModeEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			e, eng := proceedsEngine(t, mode)
			bucket := []domain.ShortProceeds{{Currency: "EUR", Amount: "+010.00"}, {Currency: "USD", Amount: "20"}}
			for _, b := range []domain.Balance{{Available: "0"}, {Available: "1"}, {Available: "-5", Held: "5"}} {
				b.Account, b.Asset, b.AccountCurrency, b.ShortProceeds = testAccount, testBase, testQuote, bucket
				err := seedBalance(eng, b, e.res)
				if err == nil || !strings.Contains(err.Error(), "adjustment 0 (EUR)") || !strings.Contains(err.Error(), "without a short") {
					t.Fatalf("non-short seed %+v: %v", b, err)
				}
			}
			if err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testQuote, Available: "-20", Held: "30"}, e.res); err != nil {
				t.Fatal(err)
			}
			b := domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testBase, Available: "-5", Held: "2", Incoming: "3", ShortProceeds: bucket}
			if err := seedBalance(eng, b, e.res); err != nil {
				t.Fatal(err)
			}
			requireBucket(t, e, "10", "20")
			if err := seedBalance(eng, b, e.res); err != nil {
				t.Fatalf("same absolute with zero delta: %v", err)
			}
			requireFree(t, e, "0", "-20")
			zero := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}
			probe := rawRequestBatch(t, e, testAccount, domain.AdjustmentRequest{Asset: testBase, Balance: zero, Held: zero, Incoming: zero})
			entry := probe.Outcomes[0].Entry
			requireSize(t, entry.Balance.MustGet().Absolute, "-5")
			requireSize(t, entry.Held.MustGet().Absolute, "2")
			requireSize(t, entry.Incoming.MustGet().Absolute, "3")
		})
	}
}

func TestShortProceedsThreeCurrencySeed(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	reqs := balanceSeedRequests(domain.Balance{AccountCurrency: testQuote, Asset: testBase, Available: "-5", Held: "2", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "10"}, {Currency: "USD", Amount: "20"}, {Currency: "GBP", Amount: "30"}}})
	if len(reqs) != 3 {
		t.Fatalf("seed requests: got %d, want 3", len(reqs))
	}
	for i, req := range reqs {
		if req.ShortProceeds == nil || req.ShortProceeds.Amount.Mode != domain.AdjustmentModeAbsolute {
			t.Fatalf("seed request %d: want absolute proceeds, got %+v", i, req.ShortProceeds)
		}
	}
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	if batch.BatchError.IsSet() || len(batch.Outcomes) != 3 {
		t.Fatalf("three-currency seed: %+v", batch)
	}
	for i, want := range []struct{ id, amount string }{{"10", "10"}, {"2", "20"}, {"7", "30"}} {
		entry := batch.Outcomes[i].Entry
		if entry.Asset.Safe() != "1" || entry.Balance.IsSet() != (i == 0) || entry.Held.IsSet() != (i == 0) ||
			entry.Incoming.IsSet() || entry.RealizedPnl.IsSet() || entry.AverageEntryPrice.IsSet() {
			t.Fatalf("seed fields at %d: %+v", i, entry)
		}
		p, ok := entry.ShortProceeds.Get()
		if !ok || p.Currency.Safe() != want.id {
			t.Fatalf("seed currency at %d: %+v, want id %s", i, p, want.id)
		}
		requireSize(t, p.Amount.Absolute, want.amount)
	}
}

func TestShortProceedsSeedRejectReason(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	req := domain.AdjustmentRequest{
		Asset: testBase, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"},
		BalanceBounds: &domain.AdjustmentBounds{Lower: "2"},
	}
	batch := rawRequestBatch(t, e, testAccount, req)
	rej := batch.BatchError.MustGet()
	cloneReject := func() reject.AccountAdjustmentBatchError {
		cloned := rej
		cloned.Rejects = slices.Clone(rej.Rejects)
		return cloned
	}
	reqs := []domain.AdjustmentRequest{req}
	const want = `adjustment 0 rejected: account_adjustment_bounds_exceeded account adjustment bounds exceeded asset "AAPL": balance 1, lower Some(PositionSize(2)), upper None`
	if err := seedRejectReason(cloneReject(), reqs, e.res); err == nil || !errors.Is(classifySeedError(err), domain.ErrInvalid) || err.Error() != want {
		t.Errorf("ordinary rejection: %v, want %q", err, want)
	}
	for _, i := range []int{-1, len(reqs)} {
		bad := cloneReject()
		bad.FailedAdjustmentIndex = i
		want := fmt.Sprintf("invalid rejected adjustment index %d", i)
		if err := seedRejectReason(bad, reqs, e.res); err == nil || errors.Is(classifySeedError(err), domain.ErrInvalid) || err.Error() != want {
			t.Errorf("rejection index %d: %v, want %q", i, err, want)
		}
	}
	bad := cloneReject()
	bad.Rejects[0].Details = "asset 1: proceeds in 999"
	const unknown = `adjustment 0 rejected: engine: engine text "asset 1: proceeds in 999" names unknown asset engine id 999`
	if err := seedRejectReason(bad, reqs, e.res); err == nil || errors.Is(classifySeedError(err), domain.ErrInvalid) || err.Error() != unknown {
		t.Errorf("unknown rejection currency: %v, want %q", err, unknown)
	}
	if _, err := adjustmentRejectFrom(rej.Rejects[0], idResolver{}); err == nil || err.Error() != "engine: asset resolver is not initialized" {
		t.Errorf("uninitialized rejection resolver: %v", err)
	}
	const missing = `engine: seed balance missing/AAPL: engine: unknown account resolver alias "missing": invalid`
	if err := seedBalances(eng, []domain.Balance{{Account: "missing", Asset: testBase}}, e.res); err == nil || err.Error() != missing {
		t.Errorf("seed balances: %v, want %q", err, missing)
	}
}

func TestShortProceedsSeedEqualAmounts(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	reqs := balanceSeedRequests(domain.Balance{AccountCurrency: testQuote, Asset: testBase, Available: "-1", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "5"}}})
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	five, err := param.NewPositionSizeFromString("5.00")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]param.PositionSize{"EUR": five}
	if err := verifySeedOutcomes(expectedSeedBalance(testBase, expected), reqs, batch.Outcomes, e.res); err != nil {
		t.Fatalf("seeded EUR 5, expected 5.00: %v", err)
	}
}

func TestShortProceedsSeedOutcome(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	reqs := balanceSeedRequests(domain.Balance{AccountCurrency: testQuote, Asset: testBase, Available: "-1", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "5"}, {Currency: "USD", Amount: "5"}}})
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	five, err := param.NewPositionSizeFromString("5")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]param.PositionSize{"EUR": five, "USD": five}
	if err := verifySeedOutcomes(expectedSeedBalance(testBase, expected), reqs[:1], batch.Outcomes[:1], e.res); err == nil ||
		!strings.Contains(err.Error(), "missing seeded short proceeds in \"USD\"") {
		t.Errorf("omitted USD operation and outcome: %v", err)
	}
	if err := verifySeedOutcomes(expectedSeedBalance(testBase, map[string]param.PositionSize{"EUR": five}), reqs, batch.Outcomes, e.res); err == nil ||
		!strings.Contains(err.Error(), "unexpected short proceeds in \"USD\"") {
		t.Errorf("unexpected USD operation and outcome: %v", err)
	}
	for name, damage := range map[string]func([]accountadjustment.Outcome){
		"missing balance":  func(v []accountadjustment.Outcome) { v[0].Entry.Balance.Unset() },
		"missing proceeds": func(v []accountadjustment.Outcome) { v[1].Entry.ShortProceeds.Unset() },
		"wrong absolute": func(v []accountadjustment.Outcome) {
			p := v[1].Entry.ShortProceeds.MustGet()
			p.Amount.Absolute = param.NewPositionSizeZero()
			v[1].Entry.ShortProceeds.Set(p)
		},
	} {
		outcomes := slices.Clone(batch.Outcomes)
		damage(outcomes)
		expected := map[string]param.PositionSize{"EUR": five, "USD": five}
		if err := verifySeedOutcomes(expectedSeedBalance(testBase, expected), reqs, outcomes, e.res); err == nil {
			t.Errorf("accepted seed with %s", name)
		}
	}
	six, err := param.NewPositionSizeFromString("6")
	if err != nil {
		t.Fatal(err)
	}
	corrupt := cloneAdjustmentBatch(batch)
	p := corrupt.Outcomes[1].Entry.ShortProceeds.MustGet()
	p.Amount.Absolute = six
	corrupt.Outcomes[1].Entry.ShortProceeds.Set(p)
	expected = map[string]param.PositionSize{"EUR": five, "USD": five}
	err = verifySeedOutcomes(expectedSeedBalance(testBase, expected), reqs, corrupt.Outcomes, e.res)
	if err == nil || err.Error() != `unexpected short proceeds in "USD": 6` {
		t.Errorf("USD absolute 6 instead of 5: %v", err)
	}

	// A missing map key also reads as zero.
	p.Amount.Absolute = param.NewPositionSizeZero()
	p.CostBasis.Unset()
	corrupt.Outcomes[1].Entry.ShortProceeds.Set(p)
	err = verifySeedOutcomes(expectedSeedBalance(testBase, map[string]param.PositionSize{"EUR": five}), reqs, corrupt.Outcomes, e.res)
	if err == nil || err.Error() != `unexpected short proceeds in "USD": 0` {
		t.Errorf("unrequested zero USD: %v", err)
	}
}

func TestShortProceedsSeedVerifiesSDKAnswer(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	e.res.shared.mu.Lock()
	e.res.shared.assetAliases["2"] = "GBP"
	e.res.shared.mu.Unlock()
	err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testBase, Available: "-1", ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "5"}}}, e.res)
	if err == nil || errors.Is(classifySeedError(err), domain.ErrInvalid) || !strings.Contains(err.Error(), `short proceeds currency "GBP", want "USD"`) {
		t.Fatalf("seed with inconsistent reverse mapping: %v", err)
	}
}

func TestShortProceedsSeedWrongAsset(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	if err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: "GBP", Available: "-2"}, e.res); err != nil {
		t.Fatal(err)
	}
	balance := domain.Balance{AccountCurrency: testQuote, Asset: testBase, Available: "-1"}
	balance.ShortProceeds = []domain.ShortProceeds{{Currency: "EUR", Amount: "5"}, {Currency: "USD", Amount: "5"}}
	reqs := balanceSeedRequests(balance)
	reqs[1].Asset = "GBP"
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	five, err := param.NewPositionSizeFromString("5")
	if err != nil {
		t.Fatal(err)
	}
	err = verifySeedOutcomes(expectedSeedBalance(balance.Asset, map[string]param.PositionSize{"EUR": five, "USD": five}), reqs, batch.Outcomes, e.res)
	if err == nil || !strings.Contains(err.Error(), `seed returned asset "GBP", want "AAPL"`) {
		t.Fatalf("second currency routed to another short: %v", err)
	}
}

func TestShortProceedsInputErrors(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	_, pnlErr := param.NewPnlFromString("bad")
	if pnlErr == nil {
		t.Fatal("SDK accepted bad P&L")
	}
	_, parseErr := param.NewPositionSizeFromString("bad")
	if parseErr == nil {
		t.Fatal("SDK accepted bad position size")
	}
	for _, tc := range []struct {
		account                domain.AccountID
		currency, amount, want string
	}{
		{"missing", "USD", "1", `engine: unknown account resolver alias "missing": invalid`},
		{testAccount, "", "1", `empty or duplicate proceeds currency "": invalid`},
		{testAccount, "USD", "bad", `short proceeds amount for "USD": "bad" is not a valid decimal: ` + pnlErr.Error() + ": invalid"},
	} {
		err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: tc.account, Asset: testBase, Available: "-1", ShortProceeds: []domain.ShortProceeds{{Currency: tc.currency, Amount: tc.amount}}}, e.res)
		if err == nil || err.Error() != tc.want {
			t.Errorf("seed error %v, want %q", err, tc.want)
		}
	}
	_, err := e.AccountAdjustmentModels([]domain.AdjustmentRequest{proceedsRequest("USD", "bad")})
	want := `engine: adjustment short proceeds value "bad": ` + parseErr.Error() + ": invalid"
	if err == nil || err.Error() != want {
		t.Errorf("proceeds amount error %v, want %q", err, want)
	}
	err = seedBalance(&openpit.Engine{}, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testBase, Available: "-1"}, e.res)
	if err == nil || err.Error() != "engine is null" {
		t.Errorf("seed SDK error: %v", err)
	}
}

func TestShortProceedsInvalidSeed(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeEnforce)
	seedShort(t, e, eng, "-3", "100", "100")
	for _, tc := range []struct {
		currency string
		amount   string
		want     string
	}{
		{"EUR", "1", "duplicate"},
		{"", "1", "empty"},
		{"XYZ", "1", "unknown"},
		{"USD", "-0.00", "positive"},
		{"USD", "-1", "positive"},
		{"USD", "1e2", "short proceeds amount for"},
		{"USD", "", "short proceeds amount for"},
		{"USD", "bad", "short proceeds amount for"},
	} {
		err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testBase, Available: "-1", ShortProceeds: []domain.ShortProceeds{{Currency: "EUR", Amount: "5"}, {Currency: tc.currency, Amount: tc.amount}}}, e.res)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("invalid second seed %+v: %v", tc, err)
		}
		requireBucket(t, e, "100", "100")
	}
}

func requireChange(t *testing.T, asset string, entry accountadjustment.AccountOutcomeEntry, got domain.ShortProceedsOutcome) {
	t.Helper()
	p, ok := entry.ShortProceeds.Get()
	if !ok || map[string]string{"1": testBase, "2": testQuote, "7": "GBP", "10": "EUR"}[entry.Asset.Safe()] != asset {
		t.Fatalf("missing %s proceeds: %+v", asset, entry)
	}
	code := map[string]string{"1": testBase, "10": "EUR", "2": "USD", "7": "GBP"}[p.Currency.Safe()]
	if code == "" || code != got.Currency {
		t.Fatalf("currency %q for raw id %s", got.Currency, p.Currency)
	}
	requireSize(t, p.Amount.Delta, got.Delta)
	requireSize(t, p.Amount.Absolute, got.Absolute)
	if cost, known := p.CostBasis.Get(); known {
		actual, err := param.NewCashFlowFromString(got.CostBasis)
		if err != nil || !actual.Equal(cost) {
			t.Fatalf("mapped cost %q, want %s", got.CostBasis, cost)
		}
	} else if got.CostBasis != "" {
		t.Fatalf("invented cost %q", got.CostBasis)
	}
}

func TestShortProceedsBatch(t *testing.T) {
	valid := proceedsRequest("EUR", "-10.5")
	if err := valid.ValidateDecimals(domain.ValidateDecimalText); err != nil {
		t.Fatalf("rejected valid short proceeds: %v", err)
	}
	bad := proceedsRequest("USD", "1e2")
	if err := bad.ValidateDecimals(domain.ValidateDecimalText); err == nil ||
		!strings.Contains(err.Error(), "short proceeds") {
		t.Fatalf("expected short proceeds error for exponent, got %v", err)
	}

	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeEnforce)
	seedShort(t, e, eng, "-3", "100", "100")
	reqs := []domain.AdjustmentRequest{proceedsRequest("EUR", "-10"), proceedsRequest("USD", "-101")}
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	rej, ok := batch.BatchError.Get()
	if !ok || rej.FailedAdjustmentIndex != 1 || len(batch.Outcomes) != 0 || len(batch.AccountBlocks) != 0 {
		t.Fatalf("second adjustment refusal: %+v", batch)
	}
	if err := seedRejectReason(rej, reqs, e.res); !strings.Contains(err.Error(), "adjustment 1 (USD)") {
		t.Errorf("second currency diagnostic: %v", err)
	}
	results, refused, err := e.AppliedAccountAdjustmentBatch(testAccount, reqs, batch)
	if err != nil || len(results) != 0 || refused == nil || refused.FailedAdjustmentIndex != 1 ||
		!strings.Contains(refused.Details, "proceeds in \"USD\"") {
		t.Fatalf("mapped refusal: %+v, %v", refused, err)
	}
	unknown := rej.Rejects[0]
	unknown.Details = "asset 1: proceeds in 999 would be -1"
	if _, err := adjustmentRejectFrom(unknown, e.res); err == nil {
		t.Error("accepted unknown proceeds currency")
	}
	requireBucket(t, e, "100", "100")

	reqs = []domain.AdjustmentRequest{proceedsRequest("EUR", "-10"), proceedsRequest("EUR", "0"), proceedsRequest("USD", "20")}
	zero := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}
	reqs[0].Balance, reqs[0].Held, reqs[0].Incoming, reqs[0].RealizedPnl = zero, zero, zero, "0"
	batch = rawRequestBatch(t, e, testAccount, reqs...)
	results, refused, err = e.AppliedAccountAdjustmentBatch(testAccount, reqs, cloneAdjustmentBatch(batch))
	if err != nil || refused != nil || len(results) != 3 {
		t.Fatalf("repeat currency batch: %+v %v", refused, err)
	}
	for i, result := range results {
		if result.Accepted == nil || len(result.Accepted.ShortProceeds) != 1 {
			t.Fatalf("operation %d: %+v, want one movement", i, result.Accepted)
		}
		requireChange(t, testBase, batch.Outcomes[i].Entry, result.Accepted.ShortProceeds[0])
	}
	requireBucket(t, e, "90", "120")
	missing, err := param.NewAsset("999")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		damage     func(*accountadjustment.BatchResult)
	}{
		{"balance", "balance outcome presence mismatch", func(b *accountadjustment.BatchResult) { b.Outcomes[0].Entry.Balance.Unset() }},
		{"held", "held outcome presence mismatch", func(b *accountadjustment.BatchResult) { b.Outcomes[0].Entry.Held.Unset() }},
		{"incoming", "incoming outcome presence mismatch", func(b *accountadjustment.BatchResult) { b.Outcomes[0].Entry.Incoming.Unset() }},
		{"realized", "realized P&L outcome mismatch", func(b *accountadjustment.BatchResult) { b.Outcomes[0].Entry.RealizedPnl.Unset() }},
		{"unrequested held", "held outcome presence mismatch", func(b *accountadjustment.BatchResult) {
			b.Outcomes[1].Entry.Held = b.Outcomes[0].Entry.Held
		}},
		{"unrequested incoming", "incoming outcome presence mismatch", func(b *accountadjustment.BatchResult) {
			b.Outcomes[1].Entry.Incoming = b.Outcomes[0].Entry.Incoming
		}},
		{"unrequested P&L", "realized P&L outcome mismatch", func(b *accountadjustment.BatchResult) {
			b.Outcomes[1].Entry.RealizedPnl = b.Outcomes[0].Entry.RealizedPnl
		}},
		{"currency", `short proceeds currency "USD", want "EUR"`, func(b *accountadjustment.BatchResult) {
			b.Outcomes[0].Entry.ShortProceeds = b.Outcomes[2].Entry.ShortProceeds
		}},
		{"foreign", `adjustment 0 returned asset "EUR", want "AAPL"`, func(b *accountadjustment.BatchResult) {
			b.Outcomes[0].Entry.Asset = b.Outcomes[0].Entry.ShortProceeds.MustGet().Currency
		}},
		{"unknown asset", `engine: unknown asset engine id "999"`, func(b *accountadjustment.BatchResult) {
			b.Outcomes[0].Entry.Asset = missing
		}},
		{"unknown currency", `engine: short proceeds currency: engine: unknown asset engine id "999"`, func(b *accountadjustment.BatchResult) {
			p := b.Outcomes[0].Entry.ShortProceeds.MustGet()
			p.Currency = missing
			b.Outcomes[0].Entry.ShortProceeds.Set(p)
		}},
		{"missing", `missing adjustment outcome at index 0 for "AAPL"`, func(b *accountadjustment.BatchResult) {
			b.Outcomes = nil
		}},
		{"extra", "1 extra adjustment outcomes", func(b *accountadjustment.BatchResult) {
			b.Outcomes = append(b.Outcomes, b.Outcomes[0])
		}},
	} {
		corrupt := cloneAdjustmentBatch(batch)
		tc.damage(&corrupt)
		requireAdjustmentError(t, e, reqs, corrupt, tc.name, tc.want)
	}
}

func TestShortProceedsUnchangedAdjustment(t *testing.T) {
	res := testResolver()
	entry := testAdjustmentOutcome(t, testBase)
	absolute, err := param.NewPositionSizeFromString("20")
	if err != nil {
		t.Fatal(err)
	}
	entry.Entry.ShortProceeds.Set(accountadjustment.ShortProceedsOutcome{
		Currency: testAdjustmentOutcome(t, "USD").Entry.Asset,
		Amount:   accountadjustment.OutcomeAmount{Delta: param.NewPositionSizeZero(), Absolute: absolute},
	})
	entries := []accountadjustment.Outcome{entry}
	results, err := adjustmentOutcomes([]domain.AdjustmentRequest{proceedsRequest("USD", "0")}, entries, nil, res)
	if err != nil || len(results) != 1 || results[0].Accepted == nil || len(results[0].Accepted.ShortProceeds) != 1 {
		t.Fatalf("zero delta: %+v, %v", results, err)
	}
	requireChange(t, testBase, entry.Entry, results[0].Accepted.ShortProceeds[0])
	// reflect.DeepEqual also compares the padding bytes of the SDK's C structs.
	if entries[0] != entry {
		t.Fatal("decoder modified the raw adjustment")
	}
	unrequested := []domain.AdjustmentRequest{{Asset: testBase, AverageEntryPrice: "100"}}
	if _, err := adjustmentOutcomes(unrequested, []accountadjustment.Outcome{entry}, nil, res); err == nil {
		t.Error("accepted unrequested proceeds")
	}
	entry.Entry.ShortProceeds.Unset()
	results, err = adjustmentOutcomes([]domain.AdjustmentRequest{proceedsRequest("USD", "0")}, []accountadjustment.Outcome{entry}, nil, res)
	if err == nil || !strings.Contains(err.Error(), "missing short proceeds outcome") {
		t.Fatalf("accepted absent proceeds movement: %+v, %v", results, err)
	}
}

func TestShortProceedsHeldAdjustment(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "100", "100")
	reqs := []domain.AdjustmentRequest{{
		Asset: testBase, Held: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"},
	}}
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	if _, refused, err := e.AppliedAccountAdjustmentBatch(testAccount, reqs, cloneAdjustmentBatch(batch)); err != nil || refused != nil {
		t.Fatalf("held adjustment: refusal %+v, error %v", refused, err)
	}
	price, err := param.NewPriceFromString("101")
	if err != nil {
		t.Fatal(err)
	}
	averaged := cloneAdjustmentBatch(batch)
	averaged.Outcomes[0].Entry.AverageEntryPrice.Set(price)
	results, refused, err := e.AppliedAccountAdjustmentBatch(testAccount, reqs, averaged)
	if err != nil || refused != nil || len(results) != 1 || results[0].Accepted == nil || results[0].Accepted.AverageEntryPrice != "101" {
		t.Fatalf("held with average: %+v, refusal %+v, error %v", results, refused, err)
	}
	reqs = []domain.AdjustmentRequest{{
		Asset: testBase, Incoming: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"},
	}}
	corrupt := cloneAdjustmentBatch(rawRequestBatch(t, e, testAccount, reqs...))
	corrupt.Outcomes[0].Entry.AverageEntryPrice.Set(price)
	requireAdjustmentError(t, e, reqs, corrupt, "incoming with average", "unexpected average entry price outcome")
}

func TestShortProceedsHaltedAdjustment(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	reqs := []domain.AdjustmentRequest{
		{Asset: testBase, RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx},
		{
			Asset: testBase, RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis,
			Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
		},
		{Asset: testBase, RealizedPnl: "0"},
	}
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	results, refused, err := e.AppliedAccountAdjustmentBatch(testAccount, reqs, cloneAdjustmentBatch(batch))
	if err != nil || refused != nil || len(results) != len(reqs) ||
		results[0].Accepted == nil || results[0].Accepted.RealizedPnlHaltReason != domain.PnlHaltReasonMissingFx {
		t.Fatalf("halted adjustment batch: %+v, refusal %+v, %v", results, refused, err)
	}
	corrupt := cloneAdjustmentBatch(batch)
	corrupt.Outcomes[0].Entry.RealizedPnl = batch.Outcomes[1].Entry.RealizedPnl
	requireAdjustmentError(t, e, reqs, corrupt, "halt reason", "realized P&L outcome mismatch")

	corrupt = cloneAdjustmentBatch(batch)
	corrupt.Outcomes[0].Entry.RealizedPnl = batch.Outcomes[2].Entry.RealizedPnl
	requireAdjustmentError(t, e, reqs, corrupt, "numeric P&L", "realized P&L outcome mismatch")

	corrupt = cloneAdjustmentBatch(batch)
	corrupt.Outcomes[0].Entry.Balance = batch.Outcomes[1].Entry.Balance
	requireAdjustmentError(t, e, reqs, corrupt, "unrequested balance", "balance outcome presence mismatch")
}

func TestShortProceedsHaltPresence(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	reqs := []domain.AdjustmentRequest{
		{Asset: testBase, RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx},
		{Asset: testBase, Held: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"}},
	}
	batch := rawRequestBatch(t, e, testAccount, reqs...)
	missing := cloneAdjustmentBatch(batch)
	missing.Outcomes[0].Entry.RealizedPnl.Unset()
	const omitted = `engine: adjustment 0 for "AAPL": realized P&L outcome mismatch`
	if _, err := adjustmentOutcomes(reqs, missing.Outcomes, nil, e.res); err == nil || err.Error() != omitted {
		t.Errorf("missing halt: got %v, want %q", err, omitted)
	}
	extra := cloneAdjustmentBatch(batch)
	extra.Outcomes[1].Entry.RealizedPnl = batch.Outcomes[0].Entry.RealizedPnl
	const unsolicited = `engine: adjustment 1 for "AAPL": realized P&L outcome mismatch`
	if _, err := adjustmentOutcomes(reqs, extra.Outcomes, nil, e.res); err == nil || err.Error() != unsolicited {
		t.Errorf("unrequested halt: got %v, want %q", err, unsolicited)
	}
}

func TestShortProceedsPricedHalt(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "100", "100")
	reqs := []domain.AdjustmentRequest{
		{Asset: testBase, RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx},
		{Asset: testBase, AverageEntryPrice: "101", RealizedPnl: "5", RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis},
	}
	modelReqs := slices.Clone(reqs)
	batch := rawRequestBatch(t, e, testAccount, modelReqs...)
	if !slices.Equal(modelReqs, reqs) {
		t.Fatal("model construction modified halt requests")
	}
	for i, outcome := range batch.Outcomes {
		if price, ok := outcome.Entry.AverageEntryPrice.Get(); ok {
			t.Fatalf("SDK halt %d reported average %s", i, price)
		}
	}
	decodeReqs := slices.Clone(reqs)
	results, refused, err := e.AppliedAccountAdjustmentBatch(testAccount, decodeReqs, cloneAdjustmentBatch(batch))
	if !slices.Equal(decodeReqs, reqs) {
		t.Fatal("adapter modified halt requests")
	}
	if err != nil || refused != nil || len(results) != len(reqs) {
		t.Fatalf("priced halt: results %+v, refusal %+v, error %v", results, refused, err)
	}
	price, err := param.NewPriceFromString("101")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []domain.PnlHaltReason{domain.PnlHaltReasonMissingFx, domain.PnlHaltReasonMissingCostBasis} {
		got := results[i].Accepted
		if got == nil || got.AverageEntryPrice != "" || got.RealizedPnlHaltReason != want {
			t.Fatalf("halt %d: accepted %+v, want %s without average", i, got, want)
		}
		corrupt := cloneAdjustmentBatch(batch)
		corrupt.Outcomes[i].Entry.AverageEntryPrice.Set(price)
		requireAdjustmentError(t, e, slices.Clone(reqs), corrupt, fmt.Sprintf("halt %d with average", i), "unexpected average entry price outcome")
	}
}

func cloneAdjustmentBatch(batch accountadjustment.BatchResult) accountadjustment.BatchResult {
	batch.Outcomes = slices.Clone(batch.Outcomes)
	batch.AccountBlocks = slices.Clone(batch.AccountBlocks)
	return batch
}

func requireAdjustmentError(
	t *testing.T, e *openPitEngine, reqs []domain.AdjustmentRequest, batch accountadjustment.BatchResult, name, want string,
) {
	t.Helper()
	if _, _, err := e.AppliedAccountAdjustmentBatch(testAccount, reqs, batch); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: got %v, want %q", name, err, want)
	}
}

type cashLeg struct {
	delta, absolute, heldDelta, heldAbsolute string
}

func requireLegAmount(t *testing.T, source, asset, field, actual, expected string) {
	t.Helper()
	if actual == "" && expected == "" {
		return
	}
	value, err := param.NewPositionSizeFromString(actual)
	target, wantErr := param.NewPositionSizeFromString(expected)
	if err != nil || wantErr != nil || !value.Equal(target) {
		t.Errorf("%s %s %s = %q, want %q", source, asset, field, actual, expected)
	}
}

func requireCashLeg(t *testing.T, source, asset string, got domain.AdjustmentOutcomeAccepted, want cashLeg) {
	t.Helper()
	requireLegAmount(t, source, asset, "balance delta", got.BalanceDelta, want.delta)
	requireLegAmount(t, source, asset, "balance result", got.BalanceResult, want.absolute)
	requireLegAmount(t, source, asset, "held delta", got.HeldDelta, want.heldDelta)
	requireLegAmount(t, source, asset, "held result", got.HeldResult, want.heldAbsolute)
}

func requireMovements(
	t *testing.T, raw pretrade.PostTradeResult, outcomes []fwengine.BalanceOutcome,
	persistence *fwengine.ExecutionReportPersistence, cash map[string]cashLeg,
) []domain.ShortProceedsOutcome {
	t.Helper()
	var want []accountadjustment.AccountOutcomeEntry
	var got []domain.ShortProceedsOutcome
	var owners []string
	for _, op := range raw.AccountAdjustments {
		if op.Entry.ShortProceeds.IsSet() {
			want = append(want, op.Entry)
		}
	}
	if persistence == nil || len(persistence.Balances) != len(outcomes) {
		t.Fatal("incomplete settlement")
	}
	for i, o := range outcomes {
		s := persistence.Balances[i]
		if s.Asset != o.Asset {
			t.Fatalf("leg %d: outcome %s, persistence %s", i, o.Asset, s.Asset)
		}
		if !slices.Equal(o.Outcome.ShortProceeds, s.Outcome.ShortProceeds) {
			t.Fatalf("leg %d (%s): short proceeds differ between outcome and persistence", i, o.Asset)
		}
		if cash != nil && o.Asset != testBase {
			wantLeg, ok := cash[o.Asset]
			if !ok {
				t.Fatalf("unexpected cash leg %s", o.Asset)
			}
			delete(cash, o.Asset)
			requireCashLeg(t, "outcome", o.Asset, o.Outcome, wantLeg)
			requireCashLeg(t, "persistence", s.Asset, s.Outcome, wantLeg)
		}
		for range o.Outcome.ShortProceeds {
			owners = append(owners, o.Asset)
		}
		got = append(got, o.Outcome.ShortProceeds...)
	}
	if len(cash) != 0 {
		t.Fatalf("missing cash legs: %v", cash)
	}
	if len(got) != len(want) {
		t.Fatalf("movements: outcomes %d, raw %d", len(got), len(want))
	}
	for i, entry := range want {
		requireChange(t, owners[i], entry, got[i])
	}
	return got
}

func requireBaseReservation(t *testing.T, order domain.Order, outcomes []fwengine.BalanceOutcome, want string) string {
	t.Helper()
	var delta string
	for _, leg := range outcomes {
		if leg.Asset != order.BaseAsset {
			continue
		}
		switch order.Side {
		case domain.OrderSideBuy:
			delta = leg.Outcome.IncomingDelta
		case domain.OrderSideSell:
			delta = leg.Outcome.HeldDelta
		}
		if delta != "" {
			break
		}
	}
	if !equalReservation(delta, want) {
		t.Fatalf("%s %s reservation delta %q, want %q", order.Side, order.BaseAsset, delta, want)
	}
	return delta
}

func proceedsFill(t *testing.T, e *openPitEngine, order domain.Order, wantDelta string) (pretrade.PostTradeResult, []domain.ShortProceedsOutcome) {
	t.Helper()
	report, moves := proceedsFillAtPrice(t, e, order, wantDelta, order.Price, nil, nil)
	return report.PostTradeResult, moves
}

type proceedsReport struct {
	pretrade.PostTradeResult
	result fwengine.ExecutionReportResult
}

func proceedsFillAtPrice(
	t *testing.T, e *openPitEngine, order domain.Order, wantDelta, price string, fee *domain.Commission, cash map[string]cashLeg,
) (proceedsReport, []domain.ShortProceedsOutcome) {
	t.Helper()
	reserved, err := materializeOrderResult(e, order)
	if err != nil || reserved.Verdict != domain.VerdictAccept {
		t.Fatalf("reserve: %+v %v", reserved.Rejects, err)
	}
	order.ReservedQuantity = requireBaseReservation(t, order, reserved.Outcomes, wantDelta)
	order.Lock = reserved.Lock
	input := domain.ExecutionReportInput{
		FillQuantity: order.AmountValue, FillPrice: price, Commission: fee,
		LeavesQuantity: "0", OrderStatus: domain.OrderStatusFilled,
		LockPrice: reserved.SettlementLockPrice,
	}
	raw, changes, _ := settleProceedsReport(t, e, order, input, cash)
	return raw, changes
}

func settleProceedsReport(
	t *testing.T, e *openPitEngine, order domain.Order, input domain.ExecutionReportInput, cash map[string]cashLeg,
) (proceedsReport, []domain.ShortProceedsOutcome, *fwengine.ExecutionReportPersistence) {
	t.Helper()
	result, raw := settleReservedReport(t, e, domain.OrderDetail{Order: order}, input, order.AmountValue)
	if len(raw.AccountBlocks) != len(result.Blocks) {
		t.Fatalf("settlement blocks: %+v vs %+v", result.Blocks, raw.AccountBlocks)
	}
	changes := requireMovements(t, raw, result.Outcomes, result.Persistence, cash)
	leg := 0
	seenProceeds := make(map[string]bool)
	for _, op := range raw.AccountAdjustments {
		entry := op.Entry
		if entry.ShortProceeds.IsSet() {
			if seenProceeds[entry.Asset.Safe()] {
				continue
			}
			seenProceeds[entry.Asset.Safe()] = true
		}
		code := map[string]string{"1": testBase, "10": "EUR", "2": testQuote, "7": "GBP"}[entry.Asset.Safe()]
		if leg >= len(result.Outcomes) || code == "" || result.Outcomes[leg].Asset != code {
			t.Fatalf("leg %d: want %q, got %+v", leg, code, result.Outcomes)
		}
		for _, o := range []domain.AdjustmentOutcomeAccepted{
			result.Outcomes[leg].Outcome, result.Persistence.Balances[leg].Outcome,
		} {
			if b, ok := entry.Balance.Get(); ok {
				requireSize(t, b.Delta, o.BalanceDelta)
				requireSize(t, b.Absolute, o.BalanceResult)
			} else if o.BalanceDelta != "" || o.BalanceResult != "" {
				t.Fatalf("leg %d: unexpected Balance %q/%q", leg, o.BalanceDelta, o.BalanceResult)
			}
			if h, ok := entry.Held.Get(); ok {
				requireSize(t, h.Delta, o.HeldDelta)
				requireSize(t, h.Absolute, o.HeldResult)
			} else if o.HeldDelta != "" || o.HeldResult != "" {
				t.Fatalf("leg %d: unexpected Held %q/%q", leg, o.HeldDelta, o.HeldResult)
			}
			if i, ok := entry.Incoming.Get(); ok {
				requireSize(t, i.Delta, o.IncomingDelta)
				requireSize(t, i.Absolute, o.IncomingResult)
			} else if o.IncomingDelta != "" || o.IncomingResult != "" {
				t.Fatalf("leg %d: unexpected Incoming %q/%q", leg, o.IncomingDelta, o.IncomingResult)
			}
			if p, ok := entry.RealizedPnl.Get(); ok {
				if reason, halted := p.HaltReason(); halted {
					expected, known := testPnlHaltReasons[reason]
					if !known || o.RealizedPnlHaltReason != expected.want || o.RealizedPnlDelta != "" || o.RealizedPnlResult != "" {
						t.Fatalf("leg %d: raw halt %v, got %q with P&L %q/%q", leg, reason, o.RealizedPnlHaltReason, o.RealizedPnlDelta, o.RealizedPnlResult)
					}
				} else if amount, computed := p.Amount(); computed {
					delta, deltaErr := param.NewPnlFromString(o.RealizedPnlDelta)
					absolute, absoluteErr := param.NewPnlFromString(o.RealizedPnlResult)
					if o.RealizedPnlHaltReason != "" || deltaErr != nil || absoluteErr != nil || !amount.Delta.Equal(delta) || !amount.Absolute.Equal(absolute) {
						t.Fatalf("leg %d: raw P&L %+v, got %+v", leg, amount, o)
					}
				}
			} else if o.RealizedPnlHaltReason != "" || o.RealizedPnlDelta != "" || o.RealizedPnlResult != "" {
				t.Fatalf("leg %d: unexpected P&L %q/%q, halt %q", leg, o.RealizedPnlDelta, o.RealizedPnlResult, o.RealizedPnlHaltReason)
			}
			if price, ok := entry.AverageEntryPrice.Get(); ok {
				got, err := param.NewPriceFromString(o.AverageEntryPrice)
				if err != nil || !price.Equal(got) {
					t.Fatalf("leg %d: raw price %s, got %s", leg, price, o.AverageEntryPrice)
				}
			} else if o.AverageEntryPrice != "" {
				t.Fatalf("leg %d: unexpected price %q", leg, o.AverageEntryPrice)
			}
		}
		leg++
	}
	if leg != len(result.Outcomes) {
		t.Fatalf("lost balance leg: %+v", result.Outcomes)
	}
	return proceedsReport{raw, result}, changes, result.Persistence
}

func TestShortProceedsCovers(t *testing.T) {
	for _, mode := range []domain.SpotFundsLimitMode{domain.SpotFundsLimitModeTrackOnly, domain.SpotFundsLimitModeEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			o := testOrder()
			o.Side, o.AmountValue = domain.OrderSideSell, "1"
			_, first := proceedsFill(t, e, o, "1")
			o.QuoteAsset, o.AmountValue, o.Price = "EUR", "2", "50"
			_, next := proceedsFill(t, e, o, "2")
			if len(first) != 1 || len(next) != 1 || first[0].Currency != "USD" || next[0].Currency != "EUR" {
				t.Fatalf("opening movements %+v %+v", first, next)
			}
			if err := e.SetSpotFundsLimitMode(t.Context(), mode); err != nil {
				t.Fatal(err)
			}
			requireBucket(t, e, "100", "100")
			o = testOrder()
			o.AmountValue, o.Price = "1", "90"
			_, third := proceedsFill(t, e, o, "1")
			if len(third) != 2 || third[0].Currency != "EUR" || third[1].Currency != "USD" {
				t.Fatalf("first reported currencies: %+v", third)
			}
			const released = "-33.333333333333333333333333333"
			const remaining = "66.666666666666666666666666667"
			for _, change := range third {
				delta, err := param.NewPositionSizeFromString(change.Delta)
				if err != nil {
					t.Fatal(err)
				}
				requireSize(t, delta, released)
				absolute, err := param.NewPositionSizeFromString(change.Absolute)
				if err != nil {
					t.Fatal(err)
				}
				requireSize(t, absolute, remaining)
			}
			requireBucket(t, e, remaining, remaining)
			o.AmountValue = "2"
			_, rest := proceedsFill(t, e, o, "2")
			if len(rest) != 2 {
				t.Fatalf("final release: %+v", rest)
			}
			for _, change := range rest {
				v, err := param.NewPositionSizeFromString(change.Absolute)
				delta, deltaErr := param.NewPositionSizeFromString(change.Delta)
				if err != nil || !v.IsZero() || deltaErr != nil || delta.Compare(param.NewPositionSizeZero()) >= 0 {
					t.Fatalf("final movement: %+v", change)
				}
			}
			requireBucket(t, e, "0", "0")
			requireFree(t, e, "100", "-170")
		})
	}
}

func proceedsMark(t *testing.T, e *openPitEngine, base domain.EngineAssetID, mark string) {
	t.Helper()
	if err := e.MarketDataSink().Push(marketdata.QuoteUpdate{
		Base: base, Quote: 2, Mark: mark, Bid: mark, Ask: mark, AsOf: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

func seedProceedsAsset(t *testing.T, e *openPitEngine, eng *openpit.Engine, asset, quantity, average string, proceeds ...domain.ShortProceeds) {
	t.Helper()
	if err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote,
		Account: testAccount, Asset: asset, Available: quantity,
		AverageEntryPrice: average, ShortProceeds: proceeds,
	}, e.res); err != nil {
		t.Fatal(err)
	}
}

func requireProceedsLeg(t *testing.T, outcomes []fwengine.BalanceOutcome, asset, balance, average, pnl string, moves ...domain.ShortProceedsOutcome) {
	t.Helper()
	for _, o := range outcomes {
		if o.Asset != asset {
			continue
		}
		requireLegAmount(t, "outcome", asset, "balance", o.Outcome.BalanceResult, balance)
		requireLegAmount(t, "outcome", asset, "average", o.Outcome.AverageEntryPrice, average)
		requireLegAmount(t, "outcome", asset, "P&L", o.Outcome.RealizedPnlResult, pnl)
		if o.Outcome.RealizedPnlHaltReason != "" || !reflect.DeepEqual(o.Outcome.ShortProceeds, moves) {
			t.Fatalf("%s: %+v, want proceeds %+v", asset, o.Outcome, moves)
		}
		return
	}
	t.Fatalf("missing %s outcome", asset)
}

func TestShortProceedsSettlementAssetCover(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedProceedsAsset(t, e, eng, testBase, "-3", "100",
		domain.ShortProceeds{Currency: "USD", Amount: "60"}, domain.ShortProceeds{Currency: "GBP", Amount: "30", CostBasis: "30"})
	seedProceedsAsset(t, e, eng, "EUR", "3", "90")
	proceedsMark(t, e, 1, "90")
	proceedsMark(t, e, 7, "1")
	o := testOrder()
	o.BaseAsset, o.QuoteAsset, o.Side, o.AmountValue, o.Price = "EUR", testBase, domain.OrderSideSell, "1", "1"
	partial, _ := proceedsFillAtPrice(t, e, o, "1", "1", nil, nil)
	// Cover 1/3: 60/3 = 20 USD, 30/3 = 10 GBP; GBP cost 30-10 = 20.
	// Realized: (100-90)*1 + (10*1-10) = 10.
	requireProceedsLeg(t, partial.result.Outcomes, testBase, "-2", "100", "10",
		domain.ShortProceedsOutcome{Currency: "USD", Delta: "-20", Absolute: "40", CostBasis: "40"},
		domain.ShortProceedsOutcome{Currency: "GBP", Delta: "-10", Absolute: "20", CostBasis: "20"})
	o.AmountValue = "2"
	full, _ := proceedsFillAtPrice(t, e, o, "2", "1", nil, nil)
	// The last 2 units release both remainders; 10+(100-90)*2 = 30.
	requireProceedsLeg(t, full.result.Outcomes, testBase, "0", "", "30",
		domain.ShortProceedsOutcome{Currency: "USD", Delta: "-40", Absolute: "0"},
		domain.ShortProceedsOutcome{Currency: "GBP", Delta: "-20", Absolute: "0"})
}

func TestShortProceedsFeeAssetCover(t *testing.T) {
	for _, commissionOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("commission-only=%t", commissionOnly), func(t *testing.T) {
			e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			seedProceedsAsset(t, e, eng, "GBP", "-1", "100", domain.ShortProceeds{Currency: "USD", Amount: "120"})
			proceedsMark(t, e, 7, "90")
			o := testOrder()
			o.AmountValue = "1"
			fee := &domain.Commission{Currency: "GBP", Amount: "-1"}
			var report proceedsReport
			if commissionOnly {
				reserved, err := materializeOrderResult(e, o)
				if err != nil || reserved.Verdict != domain.VerdictAccept {
					t.Fatalf("reserve: %+v %v", reserved, err)
				}
				o.Lock, o.ReservedQuantity = reserved.Lock, "1"
				report, _, _ = settleProceedsReport(t, e, o, domain.ExecutionReportInput{
					OrderStatus: domain.OrderStatusAccepted, Commission: fee,
				}, nil)
				if report.result.Persistence.Trade != nil || report.result.Persistence.Commission == nil {
					t.Fatalf("commission-only persistence: %+v", report.result.Persistence)
				}
			} else {
				report, _ = proceedsFillAtPrice(t, e, o, "1", "100", fee, nil)
			}
			// Rebate closes 1 GBP: all 120 USD; (100-90)*1 = 10.
			requireProceedsLeg(t, report.result.Outcomes, "GBP", "0", "", "10",
				domain.ShortProceedsOutcome{Currency: "USD", Delta: "-120", Absolute: "0"})
		})
	}
}

func TestShortProceedsTwoAssetsSameCurrency(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedProceedsAsset(t, e, eng, testBase, "-1", "100", domain.ShortProceeds{Currency: "USD", Amount: "100"})
	seedProceedsAsset(t, e, eng, "GBP", "-1", "100", domain.ShortProceeds{Currency: "USD", Amount: "120"})
	proceedsMark(t, e, 7, "90")
	o := testOrder()
	o.AmountValue = "1"
	report, moves := proceedsFillAtPrice(t, e, o, "1", "90", &domain.Commission{Currency: "GBP", Amount: "-1"}, nil)
	// Both shorts close completely; the two USD buckets remain distinct.
	if len(moves) != 2 || moves[0].Currency != "USD" || moves[1].Currency != "USD" {
		t.Fatalf("two assets: %+v", moves)
	}
	requireProceedsLeg(t, report.result.Outcomes, "GBP", "0", "", "10",
		domain.ShortProceedsOutcome{Currency: "USD", Delta: "-120", Absolute: "0"})
	requireFree(t, e, "0", "130") // 100+120-90 = 130 USD.
}

func TestShortProceedsReleaseChain(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedProceedsAsset(t, e, eng, testBase, "-1", "100", domain.ShortProceeds{Currency: "EUR", Amount: "2"})
	seedProceedsAsset(t, e, eng, "EUR", "-2", "100", domain.ShortProceeds{Currency: "USD", Amount: "180"})
	proceedsMark(t, e, 10, "90")
	o := testOrder()
	o.AmountValue = "1"
	report, moves := proceedsFillAtPrice(t, e, o, "1", "90", nil, nil)
	// Released 2 EUR close the second short: (100-90)*2 = 20.
	if len(moves) != 2 || moves[0].Currency != "EUR" || moves[1].Currency != "USD" {
		t.Fatalf("chain: %+v", moves)
	}
	requireProceedsLeg(t, report.result.Outcomes, "EUR", "0", "", "20",
		domain.ShortProceedsOutcome{Currency: "USD", Delta: "-180", Absolute: "0"})
	requireFree(t, e, "0", "90") // 180-90 = 90 USD.
}

func TestShortProceedsSaleAndSettlementRelease(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedProceedsAsset(t, e, eng, testBase, "-1", "100", domain.ShortProceeds{Currency: "USD", Amount: "100"})
	seedProceedsAsset(t, e, eng, "EUR", "1", "90")
	proceedsMark(t, e, 1, "90")
	o := testOrder()
	o.BaseAsset, o.QuoteAsset, o.Side, o.AmountValue, o.Price = "EUR", testBase, domain.OrderSideSell, "2", "1"
	report, moves := proceedsFillAtPrice(t, e, o, "2", "1", nil, nil)
	// 2*1 AAPL: 1 goes to EUR proceeds, costing 1*90 = 90 USD;
	// 1 covers AAPL and releases 100 USD.
	if len(moves) != 2 || moves[0] != (domain.ShortProceedsOutcome{Currency: testBase, Delta: "1", Absolute: "1", CostBasis: "90"}) {
		t.Fatalf("sale and release: %+v", moves)
	}
	requireProceedsLeg(t, report.result.Outcomes, "EUR", "", "90", "0", moves[0])
	requireProceedsLeg(t, report.result.Outcomes, testBase, "0", "", "10",
		domain.ShortProceedsOutcome{Currency: "USD", Delta: "-100", Absolute: "0"})
	requireFree(t, e, "-1", "100")
}

func TestShortProceedsImmediateSettlementCover(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedProceedsAsset(t, e, eng, testBase, "-2", "100", domain.ShortProceeds{Currency: "USD", Amount: "200"})
	seedProceedsAsset(t, e, eng, "EUR", "1", "90")
	proceedsMark(t, e, 1, "90")
	o := testOrder()
	o.BaseAsset, o.QuoteAsset, o.Side, o.AmountValue, o.Price = "EUR", testBase, domain.OrderSideSell, "1", "1"
	result, raw, err := materializeImmediateWithRaw(e, o)
	if err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("immediate settlement cover: %+v %v", result, err)
	}
	requireMovements(t, raw, result.Outcomes, result.Persistence, nil)
	// Cover 1/2 releases 200/2 = 100 USD; (100-90)*1 = 10.
	requireProceedsLeg(t, result.Outcomes, testBase, "-1", "100", "10",
		domain.ShortProceedsOutcome{Currency: "USD", Delta: "-100", Absolute: "100", CostBasis: "100"})
}

func TestShortProceedsRounding(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	const tiny = "0.0000000000000000000000000001"
	seedShort(t, e, eng, "-3", tiny, "30")
	o := testOrder()
	o.AmountValue = "1"
	_, changes := proceedsFill(t, e, o, "1")
	if len(changes) != 1 || changes[0].Currency != "USD" {
		t.Fatalf("rounded release: %+v", changes)
	}
	requireBucket(t, e, tiny, "20")
	o.AmountValue = "2"
	_, changes = proceedsFill(t, e, o, "2")
	if len(changes) != 2 || changes[0].Currency != "EUR" {
		t.Fatalf("remainder: %+v", changes)
	}
	requireBucket(t, e, "0", "0")
}

func TestShortProceedsCommission(t *testing.T) {
	for _, tc := range []struct {
		fee                 domain.Commission
		eur, usd, usdResult string
	}{
		{domain.Commission{Currency: "EUR", Amount: "9"}, "1", "20", "-80"},
		{domain.Commission{Currency: "EUR", Amount: "10"}, "", "20", "-80"},
		{domain.Commission{Currency: "EUR", Amount: "11"}, "-1", "20", "-80"},
		{domain.Commission{Currency: "USD", Amount: "10"}, "10", "10", "-90"},
	} {
		fee := tc.fee
		t.Run(fee.Currency+fee.Amount, func(t *testing.T) {
			e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			seedShort(t, e, eng, "-3", "30", "60")
			o := testOrder()
			o.AmountValue = "1"
			cash := map[string]cashLeg{"USD": {tc.usd, tc.usdResult, "-100", "0"}}
			if tc.eur != "" {
				cash["EUR"] = cashLeg{delta: tc.eur, absolute: tc.eur}
			}
			_, moves := proceedsFillAtPrice(t, e, o, "1", o.Price, &fee, cash)
			if len(moves) != 2 {
				t.Fatalf("movements with fee: %+v", moves)
			}
			requireBucket(t, e, "20", "40")
		})
	}
}

func TestShortProceedsThreeCurrencyCover(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	o := testOrder()
	o.Side, o.AmountValue = domain.OrderSideSell, "1"
	for _, sale := range []struct{ currency, price string }{
		{"USD", "100"}, {"GBP", "90"}, {"EUR", "80"},
	} {
		o.QuoteAsset, o.Price = sale.currency, sale.price
		proceedsFill(t, e, o, "1")
	}
	o = testOrder()
	o.AmountValue = "3"
	_, moves := proceedsFill(t, e, o, "3")
	if len(moves) != 3 {
		t.Fatalf("want three cover movements, got %+v", moves)
	}
}

func TestShortProceedsExecutionLists(t *testing.T) {
	for _, tc := range []struct {
		name, currency, price string
		partial, full         int
	}{
		{"single", "USD", "75", 1, 1},
		// SDK order is USD (2), GBP (7), opposite to code order.
		{"mixed", "GBP", "90", 2, 2},
		// One third of the smallest GBP amount rounds to zero.
		{"rounded", "GBP", "0.0000000000000000000000000001", 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			o := testOrder()
			o.Side, o.AmountValue, o.Price = domain.OrderSideSell, "2", "100"
			sale, opening := proceedsFill(t, e, o, "2")
			o.QuoteAsset, o.AmountValue, o.Price = tc.currency, "1", tc.price
			_, next := proceedsFill(t, e, o, "1")
			if len(opening) != 1 || opening[0].Currency != "USD" || len(next) != 1 || next[0].Currency != tc.currency {
				t.Fatalf("sale currencies: %+v, %+v", opening, next)
			}
			o = testOrder()
			o.AmountValue = "1"
			partial, first := proceedsFill(t, e, o, "1")
			o.AmountValue = "2"
			full, rest := proceedsFill(t, e, o, "2")
			if len(first) != tc.partial || len(rest) != tc.full {
				t.Fatalf("partial and final releases: %+v, %+v", first, rest)
			}
			if tc.name == "mixed" {
				if first[0].Currency != "USD" || first[1].Currency != "GBP" {
					t.Fatalf("partial release: want USD then GBP, got %+v", first)
				}
				if rest[0].Currency != "USD" || rest[1].Currency != "GBP" {
					t.Fatalf("final release: want USD then GBP, got %+v", rest)
				}
			}
			other, err := e.res.asset("EUR")
			if err != nil {
				t.Fatal(err)
			}
			for name, raw := range map[string]pretrade.PostTradeResult{"sale": sale, "partial": partial, "full": full} {
				foreign := slices.Clone(raw.AccountAdjustments)
				for i := range foreign {
					if foreign[i].Entry.Asset.Safe() == "1" {
						foreign[i].Entry.Asset = other
					}
				}
				_, err := balanceOutcomesFromList(foreign, testBase, testQuote, e.res)
				if (name == "sale") != (err != nil) {
					t.Fatalf("%s: foreign proceeds asset: %v", name, err)
				}
			}
		})
	}
}

func TestShortProceedsDamagedExecution(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "10", "20")
	raw, _ := proceedsFill(t, e, testOrder(), "5")
	unknown, err := param.NewAsset("999")
	if err != nil {
		t.Fatal(err)
	}
	fields := rawRequestBatch(t, e, testAccount, domain.AdjustmentRequest{
		Asset: testBase, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "-1"},
		RealizedPnl: "1", AverageEntryPrice: "100",
	}).Outcomes[0].Entry
	for _, owner := range []string{testBase, "GBP"} {
		t.Run(owner, func(t *testing.T) {
			original := slices.Clone(raw.AccountAdjustments)
			asset, err := e.res.asset(owner)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				original[i].Entry.Asset = asset
			}
			if _, err := balanceOutcomesFromList(original, testBase, testQuote, e.res); err != nil {
				t.Fatalf("undamaged %s release: %v", owner, err)
			}
			for _, tc := range []struct {
				name, want string
				damage     func([]accountadjustment.Outcome) []accountadjustment.Outcome
			}{
				{"second ordinary", fmt.Sprintf("engine: repeated balance outcome for %q", owner), func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					v[1].Entry.ShortProceeds.Unset()
					v[1].Entry.Balance = v[0].Entry.Balance
					return v
				}},
				{"repeated currency", `engine: repeated short proceeds currency "EUR"`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					v[1].Entry.ShortProceeds = v[0].Entry.ShortProceeds
					return v
				}},
				{"unknown asset", `engine: unknown asset engine id "999"`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					v[1].Entry.Asset = unknown
					return v
				}},
				{"unknown currency", `engine: short proceeds currency: engine: unknown asset engine id "999"`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					p := v[1].Entry.ShortProceeds.MustGet()
					p.Currency = unknown
					v[1].Entry.ShortProceeds.Set(p)
					return v
				}},
				{"unknown first currency", `engine: short proceeds currency: engine: unknown asset engine id "999"`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					p := v[0].Entry.ShortProceeds.MustGet()
					p.Currency = unknown
					v[0].Entry.ShortProceeds.Set(p)
					return v
				}},
				{"empty asset", `engine: unknown asset engine id ""`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					v[2].Entry.Asset = param.Asset{}
					return v
				}},
				{"empty currency", `engine: short proceeds currency: engine: unknown asset engine id ""`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					p := v[1].Entry.ShortProceeds.MustGet()
					p.Currency = param.Asset{}
					v[1].Entry.ShortProceeds.Set(p)
					return v
				}},
				{"negative absolute", `engine: negative short proceeds in "USD"`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					p := v[1].Entry.ShortProceeds.MustGet()
					p.Amount.Absolute = p.Amount.Delta
					v[1].Entry.ShortProceeds.Set(p)
					return v
				}},
				{"ordinary settlement repeated", `engine: repeated balance outcome for "USD"`, func(v []accountadjustment.Outcome) []accountadjustment.Outcome {
					return append(v, v[2])
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, err := balanceOutcomesFromList(tc.damage(slices.Clone(original)), testBase, testQuote, e.res)
					if err == nil || err.Error() != tc.want {
						t.Fatalf("got %v, want %q", err, tc.want)
					}
				})
			}
			for _, field := range []string{"missing first proceeds", "balance", "held", "incoming", "realized", "average"} {
				t.Run(field, func(t *testing.T) {
					v := slices.Clone(original)
					switch field {
					case "missing first proceeds":
						v[0].Entry.ShortProceeds.Unset()
					case "balance":
						v[1].Entry.Balance = v[0].Entry.Balance
					case "held":
						v[1].Entry.Held = v[0].Entry.Balance
					case "incoming":
						v[1].Entry.Incoming = v[0].Entry.Balance
					case "realized":
						v[1].Entry.RealizedPnl = fields.RealizedPnl
					case "average":
						v[1].Entry.AverageEntryPrice = fields.AverageEntryPrice
					}
					want := fmt.Sprintf("engine: invalid additional short proceeds entry for %q", owner)
					if _, err := balanceOutcomesFromList(v, testBase, testQuote, e.res); err == nil || err.Error() != want {
						t.Fatalf("got %v, want %q", err, want)
					}
				})
			}
		})
	}
}

func TestShortProceedsNonBaseDirection(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "10", "20")
	raw, _ := proceedsFill(t, e, testOrder(), "5")
	asset, err := e.res.asset("GBP")
	if err != nil {
		t.Fatal(err)
	}
	for _, amount := range []string{"-1.00", "0.00", "-0.00", "0.01"} {
		t.Run(amount, func(t *testing.T) {
			v := raw.AccountAdjustments[0]
			v.Entry.Asset = asset
			p := v.Entry.ShortProceeds.MustGet()
			p.Amount.Delta, err = param.NewPositionSizeFromString(amount)
			if err != nil {
				t.Fatal(err)
			}
			p.Amount.Absolute, err = param.NewPositionSizeFromString("1")
			if err != nil {
				t.Fatal(err)
			}
			// The mapper does not enforce fee accounting or currency ownership.
			p.Currency = asset
			v.Entry.ShortProceeds.Set(p)
			_, err := balanceOutcomesFromList([]accountadjustment.Outcome{v}, testBase, testQuote, e.res)
			if amount == "-1.00" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != `engine: non-decreasing short proceeds on non-base asset "GBP"` {
				t.Fatalf("non-decreasing proceeds: %v", err)
			}
		})
	}
}

func TestShortProceedsMissingAssetCodes(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "10", "20")
	ordinary := rawRequestBatch(t, e, testAccount, domain.AdjustmentRequest{
		Asset: testBase, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
	})
	probe := rawRequestBatch(t, e, testAccount, proceedsRequest("USD", "0"))
	for _, tc := range []struct{ code, other string }{{testBase, ""}, {"", testBase}} {
		res := testResolver()
		if tc.code == "" {
			asset := testAsset(testBase)
			asset.Code = ""
			if err := res.renameAssetResolverEntry(testBase, asset); err != nil {
				t.Fatal(err)
			}
			const want = `engine: short proceeds on asset without a code`
			if _, err := balanceOutcomesFromList(slices.Clone(probe.Outcomes), "", "", res); err == nil || err.Error() != want {
				t.Errorf("empty same-asset outcome: %v, want %q", err, want)
			}
		}
		req := domain.AdjustmentRequest{
			Asset: tc.other, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"},
		}
		want := fmt.Sprintf("engine: adjustment 0 returned asset %q, want %q", tc.code, tc.other)
		if _, err := adjustmentOutcomes([]domain.AdjustmentRequest{req}, slices.Clone(ordinary.Outcomes), nil, res); err == nil || err.Error() != want {
			t.Errorf("asset: got %v, want %q", err, want)
		}
		req.Asset = tc.code
		want = fmt.Sprintf("seed returned asset %q, want %q", tc.code, tc.other)
		err := verifySeedOutcomes(expectedSeedBalance(tc.other, nil), []domain.AdjustmentRequest{req}, slices.Clone(ordinary.Outcomes), res)
		if err == nil || err.Error() != want {
			t.Errorf("seed asset: %v, want %q", err, want)
		}
		want = fmt.Sprintf("engine: non-decreasing short proceeds on non-base asset %q", tc.code)
		if tc.code == "" {
			want = "engine: short proceeds on asset without a code"
		}
		if _, err := balanceOutcomesFromList(slices.Clone(probe.Outcomes), tc.other, testQuote, res); err == nil || err.Error() != want {
			t.Errorf("proceeds asset: %v, want %q", err, want)
		}
		want = fmt.Sprintf("engine: repeated balance outcome for %q", tc.code)
		for _, legs := range [][2]string{{tc.code, tc.other}, {tc.other, tc.code}} {
			two := append(slices.Clone(ordinary.Outcomes), ordinary.Outcomes[0])
			if _, err := balanceOutcomesFromList(two, legs[0], legs[1], res); err == nil || err.Error() != want {
				t.Errorf("legs %q: %v, want %q", legs, err, want)
			}
		}
	}
}

func TestShortProceedsMissingCurrencyCodes(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "10", "20")
	batch := rawRequestBatch(t, e, testAccount, proceedsRequest("USD", "0"))
	const missing = `engine: adjustment 0 for "AAPL": short proceeds currency "USD", want ""`
	if _, err := adjustmentOutcomes([]domain.AdjustmentRequest{proceedsRequest("", "0")}, slices.Clone(batch.Outcomes), nil, e.res); err == nil || err.Error() != missing {
		t.Errorf("missing request currency: got %v, want %q", err, missing)
	}
	got, err := outcomeAcceptedFromEntry(batch.Outcomes[0].Entry, e.res)
	if err != nil {
		t.Fatal(err)
	}
	got.ShortProceeds[0].Currency = ""
	const want = `short proceeds currency "", want "USD"`
	if err := adjustoutcome.Validate(proceedsRequest("USD", "0"), got); err == nil || err.Error() != want {
		t.Errorf("missing outcome currency: %v, want %q", err, want)
	}
	next := got
	next.ShortProceeds = slices.Clone(got.ShortProceeds)
	const repeated = `repeated short proceeds currency "" across phases`
	if _, err := mergeAcceptedOutcomes(got, next); err == nil || err.Error() != repeated {
		t.Errorf("empty phase currencies: %v, want %q", err, repeated)
	}
}

func TestShortProceedsEmptyCurrencyCode(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "10", "20")
	batch := rawRequestBatch(t, e, testAccount, proceedsRequest("USD", "0"))
	usd := testAsset("USD")
	usd.Code = ""
	if err := e.res.renameAssetResolverEntry("USD", usd); err != nil {
		t.Fatal(err)
	}
	if _, err := e.AccountAdjustmentModels([]domain.AdjustmentRequest{proceedsRequest("", "1")}); err == nil ||
		!strings.Contains(err.Error(), "missing short proceeds currency") {
		t.Errorf("empty request currency: %v", err)
	}
	if _, err := outcomeAcceptedFromEntry(batch.Outcomes[0].Entry, e.res); err == nil {
		t.Fatal("accepted empty proceeds currency code")
	}
}

func TestShortProceedsSettlementErrors(t *testing.T) {
	e, _ := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	o := testOrder()
	o.BaseAsset = testQuote
	var prepared fwengine.ImmediatePreparation
	result, raw, err := materializeImmediateWithPreparation(e, o, &prepared)
	if err != nil || result.Verdict != domain.VerdictAccept {
		t.Fatalf("same-asset immediate settlement: verdict %q, error %v", result.Verdict, err)
	}
	reservation := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
	entries, err := reservation.AccountAdjustments()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("own-asset reservation entries: %+v", entries)
	}
	damaged := heldOperationResult{adjustments: append(slices.Clone(entries), entries[0])}
	if _, err := e.reservationOutcomes(o, damaged); err == nil {
		t.Fatal("accepted third reservation leg")
	}
	if len(raw.AccountAdjustments) != 1 {
		t.Fatalf("same-asset settlement: %+v", raw.AccountAdjustments)
	}
	account, err := e.AccountID(testAccount)
	if err != nil {
		t.Fatal(err)
	}
	bad := snapshotPostTrade(raw)
	bad.AccountAdjustments = append(bad.AccountAdjustments, raw.AccountAdjustments[0])
	const want = `engine: repeated balance outcome for "USD"`
	if _, err := e.SettledExecutionReport(prepared.ReportInput, account, snapshotPostTrade(bad)); err == nil || err.Error() != want {
		t.Errorf("repeated settlement asset: %v, want %q", err, want)
	}
	const immediate = "engine: reservation committed for order <unassigned> (account 1), but the settled outcome is unmappable; " +
		"engine state needs manual reconciliation - do not retry blindly: " + want
	if _, err := e.SettleImmediate(o, prepared, bad); err == nil || err.Error() != immediate {
		t.Errorf("repeated immediate asset: %v, want %q", err, immediate)
	}
}

func TestShortProceedsSameAsset(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	o := testOrder()
	o.BaseAsset = testQuote
	// A price improvement is included in the single asset outcome.
	raw, moves := proceedsFillAtPrice(t, e, o, "5", "90", nil, nil)
	if len(raw.AccountAdjustments) != 1 || len(moves) != 0 || !raw.AccountAdjustments[0].Entry.Balance.IsSet() {
		t.Fatalf("same-asset outcome: %+v", raw.AccountAdjustments)
	}
	repeated := append(slices.Clone(raw.AccountAdjustments), raw.AccountAdjustments[0])
	if _, err := balanceOutcomesFromList(repeated, testQuote, testQuote, e.res); err == nil {
		t.Fatal("accepted repeated ordinary asset")
	}
	seedShort(t, e, eng, "-5", "10", "20")
	probe := rawRequestBatch(t, e, testAccount, proceedsRequest("EUR", "0"))
	withProceeds := slices.Clone(raw.AccountAdjustments)
	withProceeds[0].Entry.ShortProceeds = probe.Outcomes[0].Entry.ShortProceeds
	outcomes, err := balanceOutcomesFromList(withProceeds, testQuote, testQuote, e.res)
	if err != nil || len(outcomes) != 1 || len(outcomes[0].Outcome.ShortProceeds) != 1 {
		t.Fatalf("same-asset proceeds: %+v, %v", outcomes, err)
	}
}

func TestShortProceedsSameAssetShortClose(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-1", "10", "20")
	o := testOrder()
	o.QuoteAsset = testBase
	o.AmountValue, o.Price, o.ReservedQuantity = "10", "1", "0"
	price, err := param.NewPriceFromString("1")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := pretrade.NewLockFromEntries([]pretrade.Entry{{Price: price}})
	if err != nil {
		t.Fatal(err)
	}
	o.Lock, err = marshalLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	result, raw := settleReservedReport(t, e, domain.OrderDetail{Order: o}, domain.ExecutionReportInput{
		FillQuantity: "10", FillPrice: "0.5", LeavesQuantity: "0", LockPrice: "1", OrderStatus: domain.OrderStatusFilled,
	}, "0")
	if len(raw.AccountBlocks) != 0 {
		t.Fatalf("blocks: %+v", raw.AccountBlocks)
	}
	var changes []domain.ShortProceedsOutcome
	for _, outcome := range result.Outcomes {
		if outcome.Asset == testBase {
			changes = outcome.Outcome.ShortProceeds
		}
	}
	if len(changes) != 2 {
		t.Fatalf("own-asset short close: %+v", result.Outcomes)
	}
	for _, change := range changes {
		if change.Absolute != "0" {
			t.Fatalf("unreleased proceeds: %+v", change)
		}
	}
}

func requireImmediateCover(
	t *testing.T, raw pretrade.PostTradeResult, result fwengine.ImmediateResult,
	cash map[string]cashLeg, balanceDelta, balanceResult, incomingDelta, average string,
) {
	t.Helper()
	moves := requireMovements(t, raw, result.Outcomes, result.Persistence, cash)
	if len(moves) != 2 {
		t.Fatalf("want two movements, got %+v", moves)
	}
	check := func(source string, got domain.AdjustmentOutcomeAccepted) {
		t.Helper()
		requireLegAmount(t, source, testBase, "balance delta", got.BalanceDelta, balanceDelta)
		requireLegAmount(t, source, testBase, "balance result", got.BalanceResult, balanceResult)
		requireLegAmount(t, source, testBase, "incoming delta", got.IncomingDelta, incomingDelta)
		requireLegAmount(t, source, testBase, "incoming result", got.IncomingResult, "0")
		// Releasing EUR needs EUR/USD before its unknown cost can be checked.
		// No EUR/USD quote is installed, so the cover halts instead of booking zero.
		requireLegAmount(t, source, testBase, "realized P&L delta", got.RealizedPnlDelta, "")
		requireLegAmount(t, source, testBase, "realized P&L result", got.RealizedPnlResult, "")
		if got.RealizedPnlHaltReason != domain.PnlHaltReasonMissingFx {
			t.Errorf("%s unexpected P&L halt %q", source, got.RealizedPnlHaltReason)
		}
		if average != "" {
			requireAveragePrice(t, got.AverageEntryPrice, average)
		} else if got.AverageEntryPrice != "" {
			t.Errorf("%s flat position average %q", source, got.AverageEntryPrice)
		}
	}
	for i, o := range result.Outcomes {
		if o.Asset == testBase {
			check("outcome", o.Outcome)
			check("persistence", result.Persistence.Balances[i].Outcome)
		}
	}
}

func TestShortProceedsImmediate(t *testing.T) {
	for _, tc := range []struct {
		mode domain.SpotFundsLimitMode
		drop bool
	}{
		{domain.SpotFundsLimitModeTrackOnly, false},
		{domain.SpotFundsLimitModeTrackOnly, true},
		{domain.SpotFundsLimitModeEnforce, false},
	} {
		t.Run(fmt.Sprintf("%s/drop=%t", tc.mode, tc.drop), func(t *testing.T) {
			e, eng := proceedsEngine(t, tc.mode)
			seedShort(t, e, eng, "-5", "100", "250")
			requireFree(t, e, "0", "0")
			o := testOrder()
			o.DropCopy, o.AmountKind, o.AmountValue = tc.drop, domain.OrderAmountKindVolume, "200"
			result, raw, err := materializeImmediateWithRaw(e, o)
			if err != nil || !equalReservation(result.FillQuantity, "2") {
				t.Fatalf("volume cover: quantity %q, rejects %+v, error %v", result.FillQuantity, result.Rejects, err)
			}
			requireImmediateCover(t, raw, result, map[string]cashLeg{
				"EUR": {delta: "40", absolute: "40"},
				"USD": {"-100", "-100", "0", "0"},
			}, "2", "-3", "0", "100")
			requireBucket(t, e, "60", "150")
			requireFree(t, e, "40", "-100")
		})
	}
}

func TestShortProceedsClosedReservation(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
	seedShort(t, e, eng, "-5", "10", "20")
	o := testOrder()
	reservation := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
	if _, err := reservation.RollbackAndClose(t.Context()).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.reservationOutcomes(o, reservation); err != pretrade.ErrReservationClosed {
		t.Fatalf("closed reservation: %v, want %v", err, pretrade.ErrReservationClosed)
	}
}

func TestShortProceedsPreTrade(t *testing.T) {
	e, eng := proceedsEngine(t, domain.SpotFundsLimitModeEnforce)
	seedShort(t, e, eng, "-5", "10", "20")
	probe := rawRequestBatch(t, e, testAccount, proceedsRequest("USD", "0"))
	o := testOrder()
	reservation := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
	entries, err := reservation.AccountAdjustments()
	if err != nil {
		t.Fatal(err)
	}
	marks, err := reservation.Reviews()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := reservation.Lock()
	if err != nil {
		t.Fatal(err)
	}
	damaged := heldOperationResult{marks: marks, lock: lock, adjustments: slices.Clone(entries)}
	for i, entry := range entries {
		if entry.Entry.Asset.Safe() == probe.Outcomes[0].Entry.Asset.Safe() {
			damaged.adjustments[i].Entry.ShortProceeds = probe.Outcomes[0].Entry.ShortProceeds
		}
	}
	if _, err := e.ReservedOrder(o, damaged); err == nil || !strings.Contains(err.Error(), "pre-trade short proceeds") {
		t.Errorf("reservation with proceeds: %v", err)
	}
	if _, err := e.PrepareImmediateReservation(o, damaged); err == nil || !strings.Contains(err.Error(), "pre-trade short proceeds") {
		t.Errorf("immediate reservation with proceeds: %v", err)
	}
}

func TestShortProceedsReservation(t *testing.T) {
	for _, mode := range []domain.SpotFundsLimitMode{domain.SpotFundsLimitModeTrackOnly, domain.SpotFundsLimitModeEnforce} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := t.Context()
			e, eng := proceedsEngine(t, mode)
			seedShort(t, e, eng, "-5", "100", "100")
			if err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testQuote, Available: "1000"}, e.res); err != nil {
				t.Fatal(err)
			}
			o := testOrder()
			res := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
			if _, err := res.RollbackAndClose(ctx).Await(ctx); err != nil {
				t.Fatal(err)
			}
			requireBucket(t, e, "100", "100")
			o.DropCopy = true
			source, err := e.OrderModel(o, fwengine.ReviewFlags{})
			if err != nil {
				t.Fatal(err)
			}
			op, rejects, err := e.AsyncEngine().ApplyDropCopy(ctx, source).Await(ctx)
			if err != nil || op == nil || len(rejects) > 0 {
				t.Fatalf("drop copy: %v %v", rejects, err)
			}
			if _, err := op.RollbackAndClose(ctx).Await(ctx); err != nil {
				t.Fatal(err)
			}
			requireBucket(t, e, "100", "100")
			for _, drop := range []bool{false, true} {
				o.DropCopy = drop
				held, err := materializeOrderResult(e, o)
				if err != nil || held.Verdict != domain.VerdictAccept {
					t.Fatalf("reserve: %v %v", held.Rejects, err)
				}
				requireBucket(t, e, "100", "100")
				for _, b := range held.Outcomes {
					if len(b.Outcome.ShortProceeds) > 0 {
						t.Fatal("reservation moved proceeds")
					}
				}
				order := o
				order.ReservedQuantity = requireBaseReservation(t, order, held.Outcomes, "5")
				order.Lock = held.Lock
				var input domain.ExecutionReportInput
				if !drop {
					input.OrderStatus = domain.OrderStatusAccepted
					input.Commission = &domain.Commission{Currency: "USD", Amount: "2"}
					raw, moves, saved := settleProceedsReport(t, e, order, input, nil)
					if saved.Trade != nil || saved.Commission == nil ||
						*saved.Commission != (domain.Commission{Currency: "USD", Amount: "2"}) {
						t.Fatalf("commission-only report: trade %+v, commission %+v", saved.Trade, saved.Commission)
					}
					debits := 0
					for _, op := range raw.AccountAdjustments {
						entry := op.Entry
						if entry.Held.IsSet() || entry.Incoming.IsSet() {
							t.Fatalf("commission released reservation: %+v", entry)
						}
						if balance, ok := entry.Balance.Get(); ok {
							if entry.Asset.Safe() != "2" {
								t.Fatalf("expected USD debit: %+v", entry)
							}
							requireSize(t, balance.Delta, "-2")
							debits++
						}
					}
					if len(moves) != 0 || debits != 1 {
						t.Fatalf("commission-only legs: %+v", raw.AccountAdjustments)
					}
					requireBucket(t, e, "100", "100")
					input.Commission = nil
				} else {
					input.Commission = &domain.Commission{Currency: "USD", Amount: "1"}
				}
				input.OrderStatus, input.LeavesQuantity = domain.OrderStatusCancelled, "0"
				_, moves, saved := settleProceedsReport(t, e, order, input, nil)
				if saved.Trade != nil || len(moves) != 0 {
					t.Fatalf("cancel: trade %+v, movements %+v", saved.Trade, moves)
				}
				if drop {
					if saved.Commission == nil || *saved.Commission != (domain.Commission{Currency: "USD", Amount: "1"}) {
						t.Fatalf("cancel commission: %+v", saved.Commission)
					}
				} else if saved.Commission != nil {
					t.Fatalf("unexpected cancel commission: %+v", saved.Commission)
				}
				requireBucket(t, e, "100", "100")
			}
			requireFree(t, e, "0", "997")
		})
	}
}

func TestShortProceedsExecutionBlock(t *testing.T) {
	e, eng := proceedsEngineWithLimits(t, domain.SpotFundsLimitModeTrackOnly, fwengine.LimitSet{
		SpotFundsPnlBoundsLimits: []domain.LimitSpotFundsPnlBounds{
			pnlModeLimit(domain.RuleModeReject, domain.ScopeGlobal, "-1"),
		},
	})
	proceedsMark(t, e, 10, "1")
	seedProceedsAsset(t, e, eng, testBase, "-5", "100",
		domain.ShortProceeds{Currency: "EUR", Amount: "100", CostBasis: "100"},
		domain.ShortProceeds{Currency: "USD", Amount: "100"})
	o := testOrder()
	o.Price = "110"
	// -5 * (110 - 100) + (100 * 1 - 100) = -50 USD, below -1 USD.
	raw, moves := proceedsFillAtPrice(t, e, o, "5", o.Price, nil, nil)
	result := raw.result
	if len(result.Blocks) != len(raw.AccountBlocks) || len(result.Persistence.Blocks) != len(raw.AccountBlocks) {
		t.Fatalf("blocks raw=%d result=%d persistence=%d", len(raw.AccountBlocks), len(result.Blocks), len(result.Persistence.Blocks))
	}
	for i, block := range raw.AccountBlocks {
		if block.Reason != "pnl kill switch triggered" ||
			block.Details != "lower bound breached: realized pnl -50, lower bound -1, currency 2" {
			t.Fatalf("raw details %q", block.Details)
		}
		want := domain.AccountBlock{Account: "1", Policy: "SpotFundsPolicy", Code: "pnl_kill_switch_triggered", Reason: block.Reason,
			Details: `lower bound breached: realized pnl -50, lower bound -1, currency "USD"`}
		if result.Blocks[i] != want || result.Persistence.Blocks[i] != want {
			t.Fatalf("block %d result=%+v persistence=%+v want=%+v", i, result.Blocks[i], result.Persistence.Blocks[i], want)
		}
	}
	if len(raw.AccountBlocks) == 0 || len(moves) != 2 {
		t.Fatalf("want block with two movements, got %+v %+v", raw.AccountBlocks, moves)
	}
	requireBucket(t, e, "0", "0")
}

func holdImmediateCover(t *testing.T, e *openPitEngine, o domain.Order) fwengine.HeldReservation {
	t.Helper()
	reservation := executeReviewReservation(t, e, o, fwengine.ReviewFlags{})
	first, err := e.PrepareImmediateReservation(o, reservation)
	if err != nil || !first.Held || first.Verdict != domain.VerdictReview || len(first.Outcomes) == 0 {
		t.Fatalf("held review: verdict %v, held %t, outcomes %v, error %v", first.Verdict, first.Held, first.Outcomes, err)
	}
	requireBaseReservation(t, o, first.Outcomes, "5")
	quantity, err := immediateFillQuantity(o, first.Outcomes)
	if err != nil || !equalReservation(quantity, testQty) {
		t.Fatalf("held quantity %q, error %v", quantity, err)
	}
	if _, err := reservation.CommitAndClose(t.Context()).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return fwengine.HeldReservation{Lock: first.Lock, Quantity: quantity}
}

func TestShortProceedsHeldReview(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		kind                 domain.OrderAmountKind
		amount, funding, usd string
		force                bool
	}{
		{"quantity_confirm", domain.OrderAmountKindQuantity, testQty, testQuoteFund, "600", false},
		{"quantity_force", domain.OrderAmountKindQuantity, testQty, testQuoteFund, "600", true},
		{"volume_confirm", domain.OrderAmountKindVolume, "500", "0", "-400", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, eng := proceedsEngineWithLimits(t, domain.SpotFundsLimitModeEnforce, fwengine.LimitSet{
				OrderSizeLimits: []domain.LimitOrderSize{{
					Mode: domain.RuleModeReviewWithHold, Scope: domain.ScopeBroker, MaxQuantity: "4",
				}},
			})
			seedShort(t, e, eng, "-5", "100", "100")
			if tc.funding != "0" {
				if err := seedBalance(eng, domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testQuote, Available: tc.funding}, e.res); err != nil {
					t.Fatal(err)
				}
			}
			requireFree(t, e, "0", tc.funding)
			ctx := t.Context()
			o := testOrder()
			o.AmountKind, o.AmountValue = tc.kind, tc.amount
			held := holdImmediateCover(t, e, o)
			requireBucket(t, e, "100", "100")
			o.Lock, o.ReservedQuantity = held.Lock, held.Quantity
			prepared, err := e.PrepareHeldImmediate(o, held)
			if err != nil || len(prepared.Outcomes) != 0 {
				t.Fatalf("held confirmation: %+v %v", prepared.Outcomes, err)
			}
			requireReportAmount(t, prepared.ExecutionReport, tc.kind, tc.amount)
			if tc.force {
				accepted, forceErr := e.ForcedHeldOrder(o, held)
				if forceErr != nil || len(accepted.Outcomes) != 0 {
					t.Fatalf("forced hold: %+v %v", accepted.Outcomes, forceErr)
				}
			} else {
				rerun := executeReviewReservation(t, e, o, fwengine.ReviewFlags{Confirmed: true, AlreadyHeld: true})
				if err := e.ValidateHeldRerun(rerun); err != nil {
					t.Fatal(err)
				}
				if _, commitErr := rerun.CommitAndClose(ctx).Await(ctx); commitErr != nil {
					t.Fatal(commitErr)
				}
			}
			requireBucket(t, e, "100", "100")
			raw, err := e.AsyncEngine().ApplyExecutionReport(ctx, prepared.ExecutionReport).Await(ctx)
			if err != nil {
				t.Fatal(err)
			}
			settled, err := e.SettleImmediate(o, prepared, snapshotPostTrade(raw))
			if err != nil || !equalReservation(settled.FillQuantity, testQty) {
				t.Fatalf("confirmed quantity %q, error %v", settled.FillQuantity, err)
			}
			requireImmediateCover(t, raw, settled, map[string]cashLeg{
				"EUR": {delta: "100", absolute: "100"},
				"USD": {"100", tc.usd, "-500", "0"},
			}, "5", "0", "-5", "")
			requireBucket(t, e, "0", "0")
			requireFree(t, e, "100", tc.usd)
		})
	}
}

func requireAveragePrice(t *testing.T, got, want string) {
	t.Helper()
	actual, err := param.NewPriceFromString(got)
	expected, wantErr := param.NewPriceFromString(want)
	if err != nil || wantErr != nil || !actual.Equal(expected) {
		t.Errorf("average price %q, want %q", got, want)
	}
}

func TestShortProceedsAdjustmentShapes(t *testing.T) {
	requests := func() map[string][]domain.AdjustmentRequest {
		bounds := domain.AdjustmentRequest{Asset: testBase, BalanceBounds: &domain.AdjustmentBounds{Lower: "-10"}}
		change := domain.AdjustmentRequest{Asset: testBase, Balance: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"}}
		return map[string][]domain.AdjustmentRequest{
			"bounds":   {bounds},
			"mixed":    {bounds, change},
			"average":  {{Asset: testBase, AverageEntryPrice: "101"}},
			"balance":  {change},
			"pnl":      {{Asset: testBase, RealizedPnl: "5"}},
			"incoming": {{Asset: testBase, Incoming: &domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"}}},
		}
	}
	for name, want := range requests() {
		t.Run(name, func(t *testing.T) {
			e, eng := proceedsEngine(t, domain.SpotFundsLimitModeTrackOnly)
			seedShort(t, e, eng, "-5", "100", "100")
			batch := rawRequestBatch(t, e, testAccount, requests()[name]...)
			reqs := requests()[name]
			results, refused, err := e.AppliedAccountAdjustmentBatch(testAccount, reqs, batch)
			if err != nil || refused != nil || len(results) != len(want) {
				t.Fatalf("batch: %d raw outcomes, %d results, refusal %+v, error %v", len(batch.Outcomes), len(results), refused, err)
			}
			if !reflect.DeepEqual(reqs, want) {
				t.Error("adapter modified the adjustment requests")
			}
			for i, req := range want {
				got := results[i].Accepted
				switch {
				case req.BalanceBounds != nil:
					if got != nil {
						t.Errorf("bounds consumed an outcome: %+v", got)
					}
				case req.AverageEntryPrice != "":
					if got == nil {
						t.Fatal("missing average outcome")
					}
					requireAveragePrice(t, got.AverageEntryPrice, req.AverageEntryPrice)
				case req.RealizedPnl != "":
					if got == nil {
						t.Fatal("missing realized P&L outcome")
					}
					requireLegAmount(t, "adjustment", req.Asset, "realized P&L result", got.RealizedPnlResult, "5")
					requireAveragePrice(t, got.AverageEntryPrice, "100")
				case req.Incoming != nil:
					if got == nil {
						t.Fatal("missing incoming outcome")
					}
					requireLegAmount(t, "adjustment", req.Asset, "incoming result", got.IncomingResult, "1")
				case req.Balance != nil:
					if got == nil || got.RealizedPnlDelta != "" || got.RealizedPnlResult != "" || got.RealizedPnlHaltReason != "" {
						t.Fatalf("balance without P&L: %+v", got)
					}
					requireCashLeg(t, "adjustment", req.Asset, *got, cashLeg{delta: "1", absolute: "-4"})
				}
			}
		})
	}
}

func TestCheckBalanceSeed(t *testing.T) {
	accounts := []domain.Account{account(testAccount)}
	assets := []domain.Asset{testAsset(testBase), testAsset(testQuote), {Code: "EUR", EngineAssetID: 10}}
	pair := []domain.ShortProceeds{{Currency: "EUR", Amount: "4"}, {Currency: "USD", Amount: "7"}}
	for _, tc := range []struct {
		name    string
		row     domain.Balance
		assets  []domain.Asset
		refused bool
	}{
		{"fully held", domain.Balance{AccountCurrency: testQuote, Available: "-5", Held: "5", Incoming: "0", ShortProceeds: pair}, assets, true},
		{"incoming", domain.Balance{AccountCurrency: testQuote, Available: "-5", Held: "2", Incoming: "3", ShortProceeds: pair}, assets, false},
		{"zero position as stored", domain.Balance{AccountCurrency: testQuote, Available: "0", Held: "0", Incoming: "0", ShortProceeds: pair}, assets, true},
		{"halted", domain.Balance{AccountCurrency: testQuote, Available: "-5", Held: "0", Incoming: "0", ShortProceeds: pair, RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx}, assets, false},
		{"short and cash", domain.Balance{AccountCurrency: testQuote, Available: "-5", Held: "0", Incoming: "0", ShortProceeds: pair[1:]}, assets[:2], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.row
			b.Account, b.Asset = testAccount, testBase
			rows := []domain.Balance{b, {Account: testAccount, Asset: testQuote, Available: "50", Held: "0", Incoming: "0"}}
			err := CheckBalanceSeed(rows, accounts, tc.assets)
			var want *seedRefusal
			if (err != nil) != tc.refused || errors.Is(err, domain.ErrInvalid) != tc.refused ||
				errors.As(err, &want) != tc.refused {
				t.Fatalf("isolated seed refusal=%t, got %v", tc.refused, err)
			}
			for _, mode := range []domain.SpotFundsLimitMode{
				domain.SpotFundsLimitModeEnforce, domain.SpotFundsLimitModeReviewWithHold,
				domain.SpotFundsLimitModeReviewWithoutHold, domain.SpotFundsLimitModeTrackOnly,
			} {
				t.Run(string(mode), func(t *testing.T) {
					res, err := newIDResolver(accounts, nil, tc.assets)
					if err != nil {
						t.Fatal(err)
					}
					eng, service, _, _, _, err := buildEngine(fwengine.Snapshot{SpotFundsLimitMode: mode}, res, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer service.Close()
					defer eng.Stop()
					for _, row := range rows {
						if err = seedBalance(eng, row, res); err != nil {
							break
						}
					}
					var got *seedRefusal
					if (err != nil) != tc.refused || errors.As(err, &got) != tc.refused ||
						got != nil && (got.currency != want.currency || got.rejected.FailedAdjustmentIndex != want.rejected.FailedAdjustmentIndex) {
						t.Fatalf("mode %s: %v, want %v", mode, err, want)
					}
				})
			}
		})
	}
	b := domain.Balance{AccountCurrency: testQuote, Account: testAccount, Asset: testBase, Available: "-1", ShortProceeds: pair}
	for _, dict := range [][]domain.Asset{assets[:2], append(assets, assets[0]),
		append(assets, domain.Asset{Code: "CAD", EngineAssetID: 10})} {
		if err := CheckBalanceSeed([]domain.Balance{b}, accounts, dict); err == nil || errors.Is(err, domain.ErrInvalid) {
			t.Errorf("inconsistent assets %+v: %v", dict, err)
		}
	}
	b.ShortProceeds[0].Amount = "0"
	if err := CheckBalanceSeed([]domain.Balance{b}, accounts, assets); err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Errorf("pre-SDK amount failure: %v", err)
	}
}

func expectedSeedBalance(asset string, amounts map[string]param.PositionSize) domain.Balance {
	row := domain.Balance{Asset: asset, AccountCurrency: testQuote}
	for currency, amount := range amounts {
		row.ShortProceeds = append(row.ShortProceeds, domain.ShortProceeds{Currency: currency, Amount: amount.String()})
	}
	return row
}
