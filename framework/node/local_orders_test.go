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

package node

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	openpit "go.openpit.dev/openpit"
	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/accounts"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/configure"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/pretrade/policies"
	"go.openpit.dev/openpit/reject"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/polltest"
	"go.openpit.dev/officer/internal/store/storetest"
)

var fakeOrderAsyncEngines sync.Map

type fakeOrderAsyncRuntime struct {
	async  *asyncengine.AsyncEngine
	driver asyncengine.Driver
}

type fakeOrderChainDriver struct {
	owner   *fakeEngine
	admin   asyncengine.Driver
	trading asyncengine.Driver
}

type verdictAfterReservationEngine struct {
	*fakeEngine
	verdict          domain.Verdict
	reviews          []domain.ReviewMark
	confirmedVerdict domain.Verdict
	confirmed        bool
	reviewFlags      []engine.ReviewFlags
	held             bool
	heldReservations []engine.HeldReservation
}

func (e *verdictAfterReservationEngine) OrderModel(order domain.Order, flags engine.ReviewFlags) (model.Order, error) {
	e.stateMu.Lock()
	e.confirmed = flags.Confirmed
	e.reviewFlags = append(e.reviewFlags, flags)
	e.stateMu.Unlock()
	return e.fakeEngine.OrderModel(order, flags)
}

func (e *verdictAfterReservationEngine) ReservedOrder(
	order domain.Order, reservation asyncengine.OperationResult,
) (engine.OrderResult, error) {
	e.stateMu.Lock()
	accepted := e.confirmed && e.confirmedVerdict == domain.VerdictAccept
	e.stateMu.Unlock()
	if accepted {
		return e.fakeEngine.ReservedOrder(order, reservation)
	}
	if err := e.recordChainSubmit(order); err != nil {
		return engine.OrderResult{}, err
	}
	result := engine.OrderResult{Verdict: e.verdict, Reviews: e.reviews, Held: e.held}
	if e.held {
		result.Lock, result.Outcomes = e.submitLock, e.submitOutcomes
		result.SettlementLockPrice = e.submitSettlementLockPrice
	}
	return result, nil
}

func (e *verdictAfterReservationEngine) PrepareImmediateReservation(
	order domain.Order, reservation asyncengine.OperationResult,
) (engine.ImmediatePreparation, error) {
	e.stateMu.Lock()
	accepted := e.confirmed && e.confirmedVerdict == domain.VerdictAccept
	e.stateMu.Unlock()
	if accepted {
		return e.fakeEngine.PrepareImmediateReservation(order, reservation)
	}
	if err := e.recordChainSubmit(order); err != nil {
		return engine.ImmediatePreparation{}, err
	}
	result := engine.ImmediatePreparation{Verdict: e.verdict, Reviews: e.reviews, Held: e.held}
	if e.held {
		result.Lock, result.Outcomes = e.submitLock, e.submitOutcomes
		result.SettlementLockPrice = e.submitSettlementLockPrice
	}
	return result, nil
}

func (e *verdictAfterReservationEngine) ReservedHeldOrder(
	order domain.Order, _ asyncengine.OperationResult, held engine.HeldReservation,
) (engine.OrderResult, error) {
	e.heldReservations = append(e.heldReservations, held)
	return engine.OrderResult{Verdict: e.confirmedVerdict, Lock: held.Lock, Outcomes: e.submitOutcomes}, nil
}

func (e *verdictAfterReservationEngine) PrepareHeldImmediate(
	order domain.Order, held engine.HeldReservation,
) (engine.ImmediatePreparation, error) {
	e.heldReservations = append(e.heldReservations, held)
	order.AmountValue = held.Quantity
	lock := e.submitLock
	e.submitLock = nil
	prepared, err := e.prepareFakeImmediate(order, nil)
	e.submitLock = lock
	if err != nil {
		return engine.ImmediatePreparation{}, err
	}
	prepared.ReportInput.Lock = held.Lock
	prepared.ReconciliationState = "held reservation committed"
	prepared.ExecutionReport, err = e.fakeImmediateReportModel(order, prepared.ReportInput)
	return prepared, err
}

func (e *verdictAfterReservationEngine) ForcedHeldOrder(
	order domain.Order, held engine.HeldReservation,
) (engine.OrderResult, error) {
	return e.ReservedHeldOrder(order, nil, held)
}

func (*verdictAfterReservationEngine) ValidateHeldRerun(asyncengine.OperationResult) error {
	return nil
}

type changedSubmissionRealm struct {
	store.RealmStore
	change func(*domain.Order)
}

func (s *changedSubmissionRealm) RecordOrderSubmission(
	ctx context.Context,
	o domain.Order,
	submitted domain.OrderEvent,
	apply func(domain.Order) (domain.OrderSettlement, error),
) (domain.Order, error) {
	return s.RealmStore.RecordOrderSubmission(
		ctx,
		o,
		submitted,
		func(persisted domain.Order) (domain.OrderSettlement, error) {
			s.change(&persisted)
			return apply(persisted)
		},
	)
}

func newPersistedAccountMismatchNode(
	t *testing.T,
) (*localNode, *fakeEngine) {
	t.Helper()
	st := newRealmWrapStore(
		newMemoryStore("persisted-account-mismatch.db"),
		func(realm store.RealmStore) store.RealmStore {
			return &changedSubmissionRealm{RealmStore: realm, change: func(o *domain.Order) { o.Account = "acc-2" }}
		},
	)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	eng := newFakeEngine()
	return newTestNodeWithStore(t, st, eng, failOnFatal(t)), eng
}

func persistedAccountMismatchOrder(dropCopy bool) domain.Order {
	return domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
		DropCopy:    dropCopy,
	}
}

func fakeStoredLock(t *testing.T) []byte {
	t.Helper()
	price, err := param.NewPriceFromString("100")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := pretrade.NewLockFromEntries([]pretrade.Entry{{Price: price}})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := lock.MarshalMsgpack()
	if err != nil {
		t.Fatalf("marshal fake stored lock: %v", err)
	}
	return payload
}

func TestLocalNode_HeldReviewRequiresBaseDelta(t *testing.T) {
	for _, mode := range []string{domain.SubmitModeHold, domain.SubmitModeImmediate} {
		t.Run(mode, func(t *testing.T) {
			base := newFakeEngine()
			base.submitLock = fakeStoredLock(t)
			base.submitOutcomes = []engine.BalanceOutcome{{Asset: "USD", Outcome: domain.AdjustmentOutcomeAccepted{HeldDelta: "100", HeldResult: "100"}}}
			n, _ := newTestNode(t, base)
			t.Cleanup(func() { _ = n.Close() })
			n.engine = &verdictAfterReservationEngine{fakeEngine: base, verdict: domain.VerdictReview, held: true,
				reviews: []domain.ReviewMark{{OrderReject: domain.OrderReject{Code: "order_size_limit"}, Mode: domain.RuleModeReviewWithHold}}}
			order := domain.Order{ExternalID: "no-held-base", Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100"}
			ctx := context.Background()
			var err error
			if mode == domain.SubmitModeImmediate {
				_, _, err = n.SubmitImmediate(ctx, NewMutationKey(), order, domain.MissingAccountCreate, testCaller, nil)
			} else {
				_, err = n.SubmitOrder(ctx, NewMutationKey(), order, domain.MissingAccountCreate, testCaller, nil)
			}
			if err == nil || !strings.Contains(err.Error(), "no reserved quantity") {
				t.Fatalf("held review without base delta error = %v", err)
			}
			if _, err := n.GetOrder(ctx, order.ExternalID); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("held review without reservation persisted: %v", err)
			}
		})
	}
}

func (e *fakeEngine) AsyncEngine() *asyncengine.AsyncEngine {
	if existing, ok := fakeOrderAsyncEngines.Load(e); ok {
		return existing.(*fakeOrderAsyncRuntime).async
	}
	admin, err := openpit.NewEngineBuilder().
		AccountSync().
		Builtin(policies.BuildOrderValidation()).
		Builtin(policies.BuildSpotFunds()).
		Build()
	if err != nil {
		panic(fmt.Sprintf("build fake administrative engine: %v", err))
	}
	trading, err := openpit.NewEngineBuilder().
		AccountSync().
		Builtin(policies.BuildOrderValidation()).
		Build()
	if err != nil {
		admin.Stop()
		panic(fmt.Sprintf("build fake trading engine: %v", err))
	}
	if err := e.seedAdministrativeDriver(admin); err != nil {
		admin.Stop()
		trading.Stop()
		panic(fmt.Sprintf("seed fake administrative engine: %v", err))
	}
	async, err := asyncengine.NewBuilder(
		&fakeOrderChainDriver{owner: e, admin: admin, trading: trading},
	).WithObserver(&e.queueObserver).WithStopUnderlying(func() {
		admin.Stop()
		trading.Stop()
	}).Dynamic().MaxQueues(0).Build()
	if err != nil {
		panic(fmt.Sprintf("build fake order async engine: %v", err))
	}
	runtime := &fakeOrderAsyncRuntime{async: async, driver: admin}
	actual, loaded := fakeOrderAsyncEngines.LoadOrStore(e, runtime)
	if loaded {
		_ = async.StopGraceful(context.Background())
		return actual.(*fakeOrderAsyncRuntime).async
	}
	return async
}

func (e *fakeEngine) RestoredAccountBlockCause(
	block domain.AccountBlock,
) (reject.AccountBlock, error) {
	var code reject.Code
	switch block.Code {
	case domain.RejectCodePnlKillSwitchTriggered:
		code = reject.CodePnlKillSwitchTriggered
	case domain.RejectCodeRiskLimitExceeded:
		code = reject.CodeRiskLimitExceeded
	default:
		return reject.AccountBlock{}, fmt.Errorf("unknown persisted account block code %q", block.Code)
	}
	return reject.AccountBlock{
		Policy: block.Policy, Code: code, Reason: block.Reason, Details: block.Details,
	}, nil
}

func (e *fakeEngine) administrativeDriver() asyncengine.Driver {
	e.AsyncEngine()
	runtime, ok := fakeOrderAsyncEngines.Load(e)
	if !ok {
		panic("fake administrative driver was not initialized")
	}
	return runtime.(*fakeOrderAsyncRuntime).driver
}

func stopFakeAdministrativeDriver(t *testing.T, eng *fakeEngine) {
	t.Helper()
	driver, ok := eng.administrativeDriver().(*openpit.Engine)
	if !ok {
		t.Fatalf("administrative driver type = %T, want *openpit.Engine", driver)
	}
	driver.Stop()
}

func assertFakeAccountGroup(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	group string,
) {
	t.Helper()
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	got, ok := eng.administrativeDriver().Accounts().GroupOf(accountID).Get()
	if group == "" {
		if ok {
			t.Fatalf("GroupOf(%s) = %v, want no group", account, got)
		}
		return
	}
	want, err := eng.ResolveGroup(group)
	if err != nil {
		t.Fatalf("ResolveGroup(%s): %v", group, err)
	}
	if !ok || got != want {
		t.Fatalf(
			"GroupOf(%s) = (%v, %v), want (%v, true)",
			account,
			got,
			ok,
			want,
		)
	}
}

func assertFakeOrderBlock(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	wantBlocked bool,
	wantReason string,
) {
	t.Helper()
	order, err := eng.OrderModel(domain.Order{
		Account:     account,
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "1",
		Price:       "100",
	}, engine.ReviewFlags{})
	if err != nil {
		t.Fatalf("OrderModel(%s): %v", account, err)
	}
	request, rejects, err := eng.administrativeDriver().StartPreTrade(order)
	if request != nil {
		request.Close()
	}
	if err != nil {
		t.Fatalf("StartPreTrade(%s): %v", account, err)
	}
	if !wantBlocked {
		if len(rejects) != 0 {
			t.Fatalf("StartPreTrade(%s) rejects = %+v, want none", account, rejects)
		}
		return
	}
	if len(rejects) != 1 || rejects[0].Code != reject.CodeAccountBlocked {
		t.Fatalf(
			"StartPreTrade(%s) rejects = %+v, want account block",
			account,
			rejects,
		)
	}
	if rejects[0].Reason != wantReason {
		t.Fatalf(
			"StartPreTrade(%s) block reason = %q, want %q",
			account,
			rejects[0].Reason,
			wantReason,
		)
	}
}

func assertFakeTypedOrderBlock(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	want domain.AccountBlock,
) {
	t.Helper()
	order, err := eng.OrderModel(domain.Order{
		Account: account, BaseAsset: "AAPL", QuoteAsset: "USD",
		Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity,
		AmountValue: "1", Price: "100",
	}, engine.ReviewFlags{})
	if err != nil {
		t.Fatalf("OrderModel(%s): %v", account, err)
	}
	request, rejects, err := eng.administrativeDriver().StartPreTrade(order)
	if request != nil {
		request.Close()
	}
	if err != nil {
		t.Fatalf("StartPreTrade(%s): %v", account, err)
	}
	wantCause, err := eng.RestoredAccountBlockCause(want)
	if err != nil {
		t.Fatalf("RestoredAccountBlockCause(%s): %v", account, err)
	}
	if len(rejects) != 1 || rejects[0].Policy != want.Policy ||
		rejects[0].Code != wantCause.Code ||
		rejects[0].Reason != want.Reason || rejects[0].Details != want.Details {
		t.Fatalf("StartPreTrade(%s) reject = %+v, want typed cause %+v", account, rejects, want)
	}
}

func assertFakeEffectiveCurrency(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	want string,
) {
	t.Helper()
	driver := eng.administrativeDriver()
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	currency, err := eng.ResolveAsset(want)
	if err != nil {
		t.Fatalf("ResolveAsset(%s): %v", want, err)
	}
	wasBlocked := fakeAdministrativeAccountBlocked(t, eng, account)
	previous := fakeAccountPnlState(t, eng, account)
	pnl, err := param.NewPnlFromString("-150")
	if err != nil {
		t.Fatalf("NewPnlFromString: %v", err)
	}
	if _, err := driver.Configure().SetSpotFundsAccountPnl(
		policies.SpotFundsPolicyName,
		accountID,
		model.NewPnlState(pnl),
	); err != nil {
		t.Fatalf("SetSpotFundsAccountPnl(%s): %v", account, err)
	}
	probeBlocked := false
	defer func() {
		restoreFakeCurrencyProbe(
			t, driver, accountID, previous, wasBlocked, probeBlocked,
		)
	}()
	lowerBound, err := param.NewPnlFromString("-100")
	if err != nil {
		t.Fatalf("NewPnlFromString: %v", err)
	}
	barrier := policies.SpotFundsPnlBoundsBarrier{
		Currency:   currency,
		LowerBound: optional.Some(lowerBound),
	}
	outcomes, err := driver.Configure().SpotFundsPnlBoundsKillSwitch(
		policies.SpotFundsPolicyName,
		nil,
		nil,
		[]policies.SpotFundsPnlBoundsAccountBarrier{{
			AccountID: accountID,
			Barrier:   barrier,
		}},
	)
	if err != nil {
		t.Fatalf("SpotFundsPnlBoundsKillSwitch(%s): %v", account, err)
	}
	probeBlocked = len(outcomes.AccountBlocks) != 0
	if len(outcomes.AccountBlocks) != 1 ||
		outcomes.AccountBlocks[0].AccountID != accountID ||
		outcomes.AccountBlocks[0].Block.Code != reject.CodePnlKillSwitchTriggered {
		t.Fatalf(
			"effective currency probe for %s = %+v, want %s P&L block",
			account,
			outcomes.AccountBlocks,
			want,
		)
	}
}

func fakeAdministrativeAccountBlocked(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
) bool {
	t.Helper()
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	base, _ := param.NewAsset("PROBE_BASE")
	quote, _ := param.NewAsset("PROBE_QUOTE")
	quantity, _ := param.NewQuantityFromString("1")
	price, _ := param.NewPriceFromString("1")
	order := model.NewOrder()
	operation := order.EnsureOperationView()
	operation.SetInstrument(param.NewInstrument(base, quote))
	operation.SetAccountID(accountID)
	operation.SetSide(param.SideBuy)
	operation.SetTradeAmount(param.NewQuantityTradeAmount(quantity))
	operation.SetPrice(price)
	request, rejects, err := eng.administrativeDriver().StartPreTrade(order)
	if request != nil {
		request.Close()
	}
	if err != nil {
		t.Fatalf("StartPreTrade(%s): %v", account, err)
	}
	for _, item := range rejects {
		if item.Code == reject.CodeAccountBlocked {
			return true
		}
	}
	return false
}

func fakeAccountPnlState(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
) model.PnlState {
	t.Helper()
	eng.stateMu.Lock()
	state, ok := eng.accountPnlStates[account]
	eng.stateMu.Unlock()
	if ok {
		return state
	}
	zero, err := param.NewPnlFromString("0")
	if err != nil {
		t.Fatalf("NewPnlFromString(0): %v", err)
	}
	return model.NewPnlState(zero)
}

func restoreFakeCurrencyProbe(
	t *testing.T,
	driver asyncengine.Driver,
	account param.AccountID,
	previous model.PnlState,
	wasBlocked bool,
	probeBlocked bool,
) {
	t.Helper()
	if _, err := driver.Configure().SpotFundsPnlBoundsKillSwitch(
		policies.SpotFundsPolicyName,
		nil,
		nil,
		[]policies.SpotFundsPnlBoundsAccountBarrier{},
	); err != nil {
		t.Errorf("clear currency probe barrier: %v", err)
	}
	if _, err := driver.Configure().SetSpotFundsAccountPnl(
		policies.SpotFundsPolicyName,
		account,
		previous,
	); err != nil {
		t.Errorf("restore currency probe P&L: %v", err)
	}
	if probeBlocked && !wasBlocked {
		driver.Accounts().Unblock(account)
	}
}

func assertFakeAccountPnl(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	currencyCode string,
	want string,
) {
	t.Helper()
	driver := eng.administrativeDriver()
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	currency, err := eng.ResolveAsset(currencyCode)
	if err != nil {
		t.Fatalf("ResolveAsset(%s): %v", currencyCode, err)
	}
	pnl, err := param.NewPnlFromString(want)
	if err != nil {
		t.Fatalf("NewPnlFromString(%s): %v", want, err)
	}
	barrier := policies.SpotFundsPnlBoundsBarrier{
		Currency:   currency,
		LowerBound: optional.Some(pnl),
		UpperBound: optional.Some(pnl),
	}
	wasBlocked := fakeAdministrativeAccountBlocked(t, eng, account)
	outcomes, err := driver.Configure().SpotFundsPnlBoundsKillSwitch(
		policies.SpotFundsPolicyName,
		nil,
		nil,
		[]policies.SpotFundsPnlBoundsAccountBarrier{{
			AccountID: accountID,
			Barrier:   barrier,
		}},
	)
	if err != nil {
		t.Fatalf("probe account P&L for %s: %v", account, err)
	}
	if _, err := driver.Configure().SpotFundsPnlBoundsKillSwitch(
		policies.SpotFundsPolicyName,
		nil,
		nil,
		[]policies.SpotFundsPnlBoundsAccountBarrier{},
	); err != nil {
		t.Fatalf("clear account P&L probe: %v", err)
	}
	if len(outcomes.AccountBlocks) != 0 {
		if !wasBlocked {
			driver.Accounts().Unblock(accountID)
		}
		t.Fatalf(
			"account P&L probe for %s = %+v, want exact %s %s",
			account,
			outcomes.AccountBlocks,
			want,
			currencyCode,
		)
	}
}

func assertFakeBalances(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	assetCode string,
	wantBalance string,
	wantHeld string,
	wantIncoming string,
) {
	t.Helper()
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	asset, err := eng.ResolveAsset(assetCode)
	if err != nil {
		t.Fatalf("ResolveAsset(%s): %v", assetCode, err)
	}
	zero, err := param.NewPositionSizeFromString("0")
	if err != nil {
		t.Fatalf("NewPositionSizeFromString(0): %v", err)
	}
	delta := param.NewDeltaAdjustmentAmount(zero)
	adjustment, err := model.NewAccountAdjustmentFromValues(
		model.AccountAdjustmentValues{
			BalanceOperation: optional.Some(
				model.NewAccountAdjustmentBalanceOperationFromValues(
					model.AccountAdjustmentBalanceOperationValues{
						Asset: optional.Some(asset),
					},
				),
			),
			Amount: optional.Some(
				model.NewAccountAdjustmentAmountFromValues(
					model.AccountAdjustmentAmountValues{
						Balance:  optional.Some(delta),
						Held:     optional.Some(delta),
						Incoming: optional.Some(delta),
					},
				),
			),
		},
	)
	if err != nil {
		t.Fatalf("build balance probe: %v", err)
	}
	result, err := eng.administrativeDriver().ApplyAccountAdjustment(
		accountID,
		[]model.AccountAdjustment{adjustment},
	)
	if err != nil {
		t.Fatalf("apply balance probe: %v", err)
	}
	if batchErr, ok := result.BatchError.Get(); ok {
		t.Fatalf("balance probe rejected: %+v", batchErr)
	}
	for _, outcome := range result.Outcomes {
		if outcome.Entry.Asset.String() != asset.String() {
			continue
		}
		assertFakeOutcomeAmount(
			t, "balance", outcome.Entry.Balance, wantBalance,
		)
		assertFakeOutcomeAmount(t, "held", outcome.Entry.Held, wantHeld)
		assertFakeOutcomeAmount(
			t, "incoming", outcome.Entry.Incoming, wantIncoming,
		)
		return
	}
	t.Fatalf(
		"balance probe outcomes = %+v, want asset %s",
		result.Outcomes,
		assetCode,
	)
}

func assertFakeOutcomeAmount(
	t *testing.T,
	field string,
	got optional.Option[accountadjustment.OutcomeAmount],
	want string,
) {
	t.Helper()
	value, ok := got.Get()
	if !ok || value.Absolute.String() != want {
		t.Fatalf(
			"balance probe %s = (%v, %v), want %s",
			field,
			value.Absolute,
			ok,
			want,
		)
	}
}

func assertFakeNoEffectiveCurrency(
	t *testing.T,
	eng *fakeEngine,
	account domain.AccountID,
	probeCurrency string,
) {
	t.Helper()
	driver := eng.administrativeDriver()
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	currency, err := eng.ResolveAsset(probeCurrency)
	if err != nil {
		t.Fatalf("ResolveAsset(%s): %v", probeCurrency, err)
	}
	wasBlocked := fakeAdministrativeAccountBlocked(t, eng, account)
	previous := fakeAccountPnlState(t, eng, account)
	pnl, _ := param.NewPnlFromString("-150")
	if _, err := driver.Configure().SetSpotFundsAccountPnl(
		policies.SpotFundsPolicyName,
		accountID,
		model.NewPnlState(pnl),
	); err != nil {
		t.Fatalf("seed no-currency probe P&L: %v", err)
	}
	probeBlocked := false
	defer func() {
		if _, clearErr := driver.Configure().SpotFundsPnlBoundsKillSwitch(
			policies.SpotFundsPolicyName,
			[]policies.SpotFundsPnlBoundsBarrier{},
			nil,
			nil,
		); clearErr != nil {
			t.Errorf("clear no-currency probe barrier: %v", clearErr)
		}
		if _, restoreErr := driver.Configure().SetSpotFundsAccountPnl(
			policies.SpotFundsPolicyName,
			accountID,
			previous,
		); restoreErr != nil {
			t.Errorf("restore no-currency probe P&L: %v", restoreErr)
		}
		if probeBlocked && !wasBlocked {
			driver.Accounts().Unblock(accountID)
		}
	}()
	lower, _ := param.NewPnlFromString("-100")
	barrier := policies.SpotFundsPnlBoundsBarrier{
		Currency:   currency,
		LowerBound: optional.Some(lower),
	}
	outcomes, err := driver.Configure().SpotFundsPnlBoundsKillSwitch(
		policies.SpotFundsPolicyName,
		[]policies.SpotFundsPnlBoundsBarrier{barrier},
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("probe absent effective currency: %v", err)
	}
	probeBlocked = len(outcomes.AccountBlocks) != 0
	if len(outcomes.AccountBlocks) != 1 ||
		outcomes.AccountBlocks[0].AccountID != accountID {
		t.Fatalf(
			"no-currency probe for %s = %+v, want one fallback block",
			account,
			outcomes.AccountBlocks,
		)
	}
}

func TestAssertFakeEffectiveCurrencyRestoresPnl(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := newFakeEngine()
	n, _ := newTestNode(t, eng)
	const account domain.AccountID = "probe"
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code:     account,
		Currency: "USD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	accountID, err := eng.AccountID(account)
	if err != nil {
		t.Fatalf("AccountID(%s): %v", account, err)
	}
	pnl, _ := param.NewPnlFromString("5")
	result, err := eng.administrativeDriver().Configure().SetSpotFundsAccountPnl(
		policies.SpotFundsPolicyName,
		accountID,
		model.NewPnlState(pnl),
	)
	if err != nil {
		t.Fatalf("SetSpotFundsAccountPnl: %v", err)
	}
	if _, err := eng.AppliedSpotFundsAccountPnl(account, "5", "", result); err != nil {
		t.Fatalf("AppliedSpotFundsAccountPnl: %v", err)
	}
	assertFakeEffectiveCurrency(t, eng, account, "USD")
	assertFakeAccountPnl(t, eng, account, "USD", "5")
}

func (e *fakeEngine) seedAdministrativeDriver(driver asyncengine.Driver) error {
	e.resolverMu.RLock()
	accountIDs := maps.Clone(e.accountResolverIDs)
	groupIDs := maps.Clone(e.groupResolverIDs)
	accountGroups := maps.Clone(e.accountGroups)
	e.resolverMu.RUnlock()

	admin := driver.Accounts()
	for code, groupCode := range accountGroups {
		if groupCode == "" {
			continue
		}
		account, err := fakeAdministrativeAccountID(code, accountIDs)
		if err != nil {
			return err
		}
		group, err := fakeAdministrativeGroupID(groupCode, groupIDs)
		if err != nil {
			return err
		}
		if err := admin.RegisterGroup([]param.AccountID{account}, group); err != nil {
			return fmt.Errorf("register account %q with group %q: %w", code, groupCode, err)
		}
	}
	return nil
}

func fakeAdministrativeAccountID(
	code domain.AccountID,
	ids map[domain.AccountID]domain.EngineAccountID,
) (param.AccountID, error) {
	id, ok := ids[code]
	if !ok {
		return param.AccountID{}, fmt.Errorf("account %q has no fake engine id", code)
	}
	return param.NewAccountIDFromUint64(id.Uint64()), nil
}

func fakeAdministrativeGroupID(
	code string,
	ids map[string]domain.EngineGroupID,
) (param.AccountGroupID, error) {
	if code == "" {
		return param.DefaultAccountGroup, nil
	}
	id, ok := ids[code]
	if !ok {
		return param.AccountGroupID{}, fmt.Errorf("group %q has no fake engine id", code)
	}
	return param.NewAccountGroupIDFromUint32(id.Uint32())
}

func (d *fakeOrderChainDriver) StartPreTrade(
	order model.Order,
) (*pretrade.Request, []reject.Reject, error) {
	return d.trading.StartPreTrade(order)
}

func (d *fakeOrderChainDriver) ExecutePreTrade(
	order model.Order,
) (*pretrade.Reservation, []reject.Reject, error) {
	d.owner.stateMu.Lock()
	d.owner.preTradeCalls++
	d.owner.stateMu.Unlock()
	if d.owner.failSubmit {
		return nil, nil, errors.New("submit failed")
	}
	if d.owner.submitReject != nil {
		return nil, []reject.Reject{{}}, nil
	}
	return d.trading.ExecutePreTrade(order)
}

func (d *fakeOrderChainDriver) ExecutePreTradeDryRun(
	order model.Order,
) (*pretrade.DryRunReport, error) {
	d.owner.stateMu.Lock()
	d.owner.dryRunCalls++
	d.owner.stateMu.Unlock()
	return d.trading.ExecutePreTradeDryRun(order)
}

func (d *fakeOrderChainDriver) ApplyDropCopy(
	order model.Order,
) (*pretrade.DropCopyOperation, []reject.Reject, error) {
	d.owner.stateMu.Lock()
	d.owner.dropCopyCalls++
	d.owner.stateMu.Unlock()
	if d.owner.failSubmit {
		return nil, nil, errors.New("submit failed")
	}
	if d.owner.submitReject != nil {
		return nil, []reject.Reject{{}}, nil
	}
	return d.trading.ApplyDropCopy(order)
}

func (d *fakeOrderChainDriver) ApplyExecutionReport(
	report model.ExecutionReport,
) (pretrade.PostTradeResult, error) {
	if d.owner.failExecReport {
		return pretrade.PostTradeResult{}, errors.New("exec report failed")
	}
	d.owner.stateMu.Lock()
	d.owner.execReportModels = append(d.owner.execReportModels, report)
	d.owner.stateMu.Unlock()
	return d.trading.ApplyExecutionReport(report)
}

func (d *fakeOrderChainDriver) ApplyAccountAdjustment(
	account param.AccountID, adjustments []model.AccountAdjustment,
) (accountadjustment.BatchResult, error) {
	if d.owner.failAdjustment {
		return accountadjustment.BatchResult{}, errors.New("adjustment failed")
	}
	return d.admin.ApplyAccountAdjustment(account, adjustments)
}

func (d *fakeOrderChainDriver) RetireAccount(account param.AccountID) error {
	return d.admin.RetireAccount(account)
}

func (d *fakeOrderChainDriver) Accounts() accounts.Accounts {
	return d.admin.Accounts()
}

func (e *fakeEngine) AccountID(
	account domain.AccountID,
) (param.AccountID, error) {
	if err := e.checkKnownAccount(account); err != nil {
		return param.AccountID{}, err
	}
	e.resolverMu.RLock()
	accountID, ok := e.accountResolverIDs[account]
	e.resolverMu.RUnlock()
	if !ok {
		hash := fnv.New64a()
		_, _ = hash.Write([]byte(account))
		accountID = domain.EngineAccountID(hash.Sum64())
		if accountID == 0 {
			accountID = 1
		}
	}
	return param.NewAccountIDFromUint64(accountID.Uint64()), nil
}

func (e *fakeEngine) OrderModel(
	o domain.Order, _ engine.ReviewFlags,
) (model.Order, error) {
	if err := e.checkKnownOrderAssets(o.BaseAsset, o.QuoteAsset); err != nil {
		return model.Order{}, err
	}
	accountID, err := e.AccountID(o.Account)
	if err != nil {
		return model.Order{}, err
	}
	e.resolverMu.RLock()
	baseID, baseOK := e.assetResolverIDs[o.BaseAsset]
	quoteID, quoteOK := e.assetResolverIDs[o.QuoteAsset]
	e.resolverMu.RUnlock()
	baseAlias := o.BaseAsset
	if baseOK {
		baseAlias = strconv.FormatUint(baseID.Uint64(), 10)
	}
	base, err := param.NewAsset(baseAlias)
	if err != nil {
		return model.Order{}, err
	}
	quoteAlias := o.QuoteAsset
	if quoteOK {
		quoteAlias = strconv.FormatUint(quoteID.Uint64(), 10)
	}
	quote, err := param.NewAsset(quoteAlias)
	if err != nil {
		return model.Order{}, err
	}
	var side param.Side
	switch o.Side {
	case domain.OrderSideBuy:
		side = param.SideBuy
	case domain.OrderSideSell:
		side = param.SideSell
	default:
		return model.Order{}, fmt.Errorf(
			"engine: unknown order side %q: %w", o.Side, domain.ErrInvalid,
		)
	}
	var amount param.TradeAmount
	switch o.AmountKind {
	case domain.OrderAmountKindQuantity:
		quantity, quantityErr := param.NewQuantityFromString(o.AmountValue)
		if quantityErr != nil {
			return model.Order{}, quantityErr
		}
		amount = param.NewQuantityTradeAmount(quantity)
	case domain.OrderAmountKindVolume:
		volume, volumeErr := param.NewVolumeFromString(o.AmountValue)
		if volumeErr != nil {
			return model.Order{}, volumeErr
		}
		amount = param.NewVolumeTradeAmount(volume)
	default:
		return model.Order{}, fmt.Errorf(
			"engine: unknown order amount kind %q: %w",
			o.AmountKind, domain.ErrInvalid,
		)
	}
	order := model.NewOrder()
	operation := order.EnsureOperationView()
	operation.SetInstrument(param.NewInstrument(base, quote))
	operation.SetAccountID(accountID)
	operation.SetSide(side)
	operation.SetTradeAmount(amount)
	if o.Price != "" {
		price, priceErr := param.NewPriceFromString(o.Price)
		if priceErr != nil {
			return model.Order{}, priceErr
		}
		operation.SetPrice(price)
	}
	if e.afterOrderModel != nil {
		e.afterOrderModel()
	}
	return order, nil
}

func (e *fakeEngine) ExecutionReportModel(
	in domain.ExecutionReportInput,
	detail domain.OrderDetail,
) (model.ExecutionReport, error) {
	reservationRemainder := detail.Order.ReservedQuantity
	e.stateMu.Lock()
	e.execReportRemainders = append(e.execReportRemainders, reservationRemainder)
	e.execReportTrades = append(e.execReportTrades, len(detail.Trades))
	e.stateMu.Unlock()
	if in.Commission != nil {
		if err := e.checkKnownAsset(in.Commission.Currency); err != nil {
			return model.ExecutionReport{}, err
		}
	}
	order, err := e.OrderModel(domain.Order{
		Account:     in.Account,
		BaseAsset:   in.BaseAsset,
		QuoteAsset:  in.QuoteAsset,
		Side:        in.Side,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "1",
	}, engine.ReviewFlags{})
	if err != nil {
		return model.ExecutionReport{}, err
	}
	orderOperation, _ := order.Operation().Get()
	instrument, _ := orderOperation.Instrument().Get()
	accountID, _ := orderOperation.AccountID().Get()
	if e.execReportAccountMismatch {
		accountID = param.NewAccountIDFromUint64(
			uint64(accountID.Handle()) + 1,
		)
	}
	orderSide, err := orderOperation.Side()
	if err != nil {
		return model.ExecutionReport{}, err
	}
	side, present := orderSide.Get()
	if !present {
		return model.ExecutionReport{}, errors.New("missing order side")
	}
	report := model.NewExecutionReport()
	operation := report.EnsureOperationView()
	operation.SetInstrument(instrument)
	operation.SetAccountID(accountID)
	operation.SetSide(side)
	fill := report.EnsureFillView()
	if in.FillQuantity != "" && in.FillPrice != "" {
		price, err := param.NewPriceFromString(in.FillPrice)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		quantity, err := param.NewQuantityFromString(in.FillQuantity)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		fill.SetLastTrade(model.NewExecutionReportTrade(price, quantity))
	}
	fill.SetIsFinal(domain.OrderStatusTerminal(in.OrderStatus))
	if len(in.Lock) == 0 {
		in.Lock = detail.Order.Lock
	}
	if len(in.Lock) > 0 {
		lock, err := pretrade.NewLockFromMsgPack(in.Lock)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		if err := fill.SetLock(lock.Bytes()); err != nil {
			return model.ExecutionReport{}, err
		}
	}
	if detail.Order.AmountKind == domain.OrderAmountKindVolume {
		volume, err := param.NewVolumeFromString(e.execReportVolume)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		fill.SetReservedAmountBefore(param.NewVolumeTradeAmount(volume))
	} else {
		stored, err := param.NewQuantityFromString(reservationRemainder)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		fill.SetReservedAmountBefore(param.NewQuantityTradeAmount(stored))
	}
	return report, nil
}

func (e *fakeEngine) AccountAdjustmentModels(
	reqs []domain.AdjustmentRequest,
) ([]model.AccountAdjustment, error) {
	adjustments := make([]model.AccountAdjustment, 0, len(reqs))
	for _, req := range reqs {
		adjustment, err := e.fakeAccountAdjustmentModel(req)
		if err != nil {
			return nil, err
		}
		adjustments = append(adjustments, adjustment)
	}
	return adjustments, nil
}

func (e *fakeEngine) fakeAccountAdjustmentModel(
	req domain.AdjustmentRequest,
) (model.AccountAdjustment, error) {
	if err := e.checkKnownAsset(req.Asset); err != nil {
		return model.AccountAdjustment{}, err
	}
	asset, err := e.ResolveAsset(req.Asset)
	if err != nil {
		return model.AccountAdjustment{}, err
	}
	operation := model.AccountAdjustmentBalanceOperationValues{
		Asset: optional.Some(asset),
	}
	if req.AverageEntryPrice != "" {
		price, parseErr := param.NewPriceFromString(req.AverageEntryPrice)
		if parseErr != nil {
			return model.AccountAdjustment{}, parseErr
		}
		operation.AverageEntryPrice = optional.Some(price)
	}
	if req.RealizedPnl != "" || req.RealizedPnlHaltReason != "" {
		state, stateErr := fakePnlState(
			req.RealizedPnl,
			req.RealizedPnlHaltReason,
		)
		if stateErr != nil {
			return model.AccountAdjustment{}, stateErr
		}
		operation.RealizedPnl = optional.Some(state)
	}
	if p := req.ShortProceeds; p != nil {
		currency, err := e.ResolveAsset(p.Currency)
		if err != nil {
			return model.AccountAdjustment{}, err
		}
		amount, err := fakeAdjustmentAmount(p.Amount)
		if err != nil {
			return model.AccountAdjustment{}, err
		}
		mapped := model.AccountAdjustmentShortProceeds{Currency: currency, Amount: amount}
		if p.CostBasis != "" {
			cost, err := param.NewCashFlowFromString(p.CostBasis)
			if err != nil {
				return model.AccountAdjustment{}, err
			}
			mapped.CostBasis = optional.Some(cost)
		}
		operation.ShortProceeds = optional.Some(mapped)
	}
	amounts, err := fakeAdjustmentAmounts(req)
	if err != nil {
		return model.AccountAdjustment{}, err
	}
	values := model.AccountAdjustmentValues{
		BalanceOperation: optional.Some(
			model.NewAccountAdjustmentBalanceOperationFromValues(operation),
		),
		Amount: optional.Some(
			model.NewAccountAdjustmentAmountFromValues(amounts),
		),
	}
	bounds, hasBounds, err := fakeAdjustmentBounds(req)
	if err != nil {
		return model.AccountAdjustment{}, err
	}
	if hasBounds {
		values.Bounds = optional.Some(
			model.NewAccountAdjustmentBoundsFromValues(bounds),
		)
	}
	return model.NewAccountAdjustmentFromValues(values)
}

func fakePnlState(
	value string,
	haltReason domain.PnlHaltReason,
) (model.PnlState, error) {
	if haltReason == "" {
		pnl, err := param.NewPnlFromString(value)
		if err != nil {
			return model.PnlState{}, err
		}
		return model.NewPnlState(pnl), nil
	}
	reasons := map[domain.PnlHaltReason]model.PnlHaltReason{
		domain.PnlHaltReasonMissingFx:              model.PnlHaltReasonMissingFx,
		domain.PnlHaltReasonMissingAccountCurrency: model.PnlHaltReasonMissingAccountCurrency,
		domain.PnlHaltReasonMissingInitialPnl:      model.PnlHaltReasonMissingInitialPnl,
		domain.PnlHaltReasonMissingCostBasis:       model.PnlHaltReasonMissingCostBasis,
		domain.PnlHaltReasonArithmeticOverflow:     model.PnlHaltReasonArithmeticOverflow,
	}
	reason, ok := reasons[haltReason]
	if !ok {
		return model.PnlState{}, domain.ErrInvalid
	}
	return model.NewPnlHaltedState(reason)
}

func fakeAdjustmentAmounts(
	req domain.AdjustmentRequest,
) (model.AccountAdjustmentAmountValues, error) {
	var values model.AccountAdjustmentAmountValues
	fields := []struct {
		input *domain.AdjustmentAmount
		set   func(param.AdjustmentAmount)
	}{
		{req.Balance, func(value param.AdjustmentAmount) {
			values.Balance = optional.Some(value)
		}},
		{req.Held, func(value param.AdjustmentAmount) {
			values.Held = optional.Some(value)
		}},
		{req.Incoming, func(value param.AdjustmentAmount) {
			values.Incoming = optional.Some(value)
		}},
	}
	for _, field := range fields {
		if field.input == nil {
			continue
		}
		amount, err := fakeAdjustmentAmount(*field.input)
		if err != nil {
			return values, err
		}
		field.set(amount)
	}
	return values, nil
}

func fakeAdjustmentAmount(
	amount domain.AdjustmentAmount,
) (param.AdjustmentAmount, error) {
	value, err := param.NewPositionSizeFromString(amount.Value)
	if err != nil {
		return param.AdjustmentAmount{}, err
	}
	switch amount.Mode {
	case domain.AdjustmentModeAbsolute:
		return param.NewAbsoluteAdjustmentAmount(value), nil
	case domain.AdjustmentModeDelta:
		return param.NewDeltaAdjustmentAmount(value), nil
	default:
		return param.AdjustmentAmount{}, domain.ErrInvalid
	}
}

func fakeAdjustmentBounds(
	req domain.AdjustmentRequest,
) (model.AccountAdjustmentBoundsValues, bool, error) {
	var values model.AccountAdjustmentBoundsValues
	hasBounds := false
	fields := []struct {
		input        *domain.AdjustmentBounds
		lower, upper *optional.Option[param.PositionSize]
	}{
		{req.BalanceBounds, &values.BalanceLower, &values.BalanceUpper},
		{req.HeldBounds, &values.HeldLower, &values.HeldUpper},
		{req.IncomingBounds, &values.IncomingLower, &values.IncomingUpper},
	}
	for _, field := range fields {
		if field.input == nil {
			continue
		}
		if field.input.Lower != "" {
			value, err := param.NewPositionSizeFromString(field.input.Lower)
			if err != nil {
				return values, false, err
			}
			*field.lower = optional.Some(value)
			hasBounds = true
		}
		if field.input.Upper != "" {
			value, err := param.NewPositionSizeFromString(field.input.Upper)
			if err != nil {
				return values, false, err
			}
			*field.upper = optional.Some(value)
			hasBounds = true
		}
	}
	return values, hasBounds, nil
}

func (e *fakeEngine) AppliedAccountAdjustmentBatch(
	account domain.AccountID,
	reqs []domain.AdjustmentRequest,
	_ accountadjustment.BatchResult,
) ([]engine.AdjustmentResult, *domain.AdjustmentOutcomeRejected, error) {
	return e.materializeFakeAccountAdjustmentBatch(account, reqs)
}

func (e *fakeEngine) SpotFundsAccountPnlAssignment(
	pnl string,
	haltReason domain.PnlHaltReason,
) (asyncengine.SpotFundsAccountPnlAssignment, error) {
	if pnl != "" && haltReason != "" {
		return asyncengine.SpotFundsAccountPnlAssignment{}, domain.ErrInvalid
	}
	var state model.PnlState
	if haltReason == "" {
		value, err := param.NewPnlFromString(pnl)
		if err != nil {
			return asyncengine.SpotFundsAccountPnlAssignment{}, err
		}
		state = model.NewPnlState(value)
	} else {
		reasons := map[domain.PnlHaltReason]model.PnlHaltReason{
			domain.PnlHaltReasonMissingFx:              model.PnlHaltReasonMissingFx,
			domain.PnlHaltReasonMissingAccountCurrency: model.PnlHaltReasonMissingAccountCurrency,
			domain.PnlHaltReasonMissingInitialPnl:      model.PnlHaltReasonMissingInitialPnl,
			domain.PnlHaltReasonMissingCostBasis:       model.PnlHaltReasonMissingCostBasis,
			domain.PnlHaltReasonArithmeticOverflow:     model.PnlHaltReasonArithmeticOverflow,
		}
		reason, ok := reasons[haltReason]
		if !ok {
			return asyncengine.SpotFundsAccountPnlAssignment{}, domain.ErrInvalid
		}
		var err error
		state, err = model.NewPnlHaltedState(reason)
		if err != nil {
			return asyncengine.SpotFundsAccountPnlAssignment{}, err
		}
	}
	return asyncengine.SpotFundsAccountPnlAssignment{
		PolicyName: policies.SpotFundsPolicyName,
		State:      state,
	}, nil
}

func (e *fakeEngine) AppliedSpotFundsAccountPnl(
	account domain.AccountID,
	pnl string,
	haltReason domain.PnlHaltReason,
	_ configure.PolicyConfigurationResult,
) ([]domain.AccountBlock, error) {
	if e.accountPnlErr != nil {
		return nil, e.accountPnlErr
	}
	assignment, err := e.SpotFundsAccountPnlAssignment(pnl, haltReason)
	if err != nil {
		return nil, err
	}
	e.stateMu.Lock()
	if e.accountPnlStates == nil {
		e.accountPnlStates = make(map[domain.AccountID]model.PnlState)
	}
	e.accountPnlStates[account] = assignment.State
	e.stateMu.Unlock()
	e.accountPnlStateCalls = append(e.accountPnlStateCalls, accountPnlStateCall{
		id: account, pnl: pnl, haltReason: haltReason,
	})
	if haltReason == "" {
		e.accountPnlCalls = append(e.accountPnlCalls, accountPnlCall{account, pnl})
	}
	return e.accountPnlBlocks[account], nil
}

func (e *fakeEngine) CheckOrderModel(
	probe domain.OrderProbe,
) (model.Order, error) {
	return e.OrderModel(domain.Order{
		Account:     probe.Account,
		BaseAsset:   probe.BaseAsset,
		QuoteAsset:  probe.QuoteAsset,
		Side:        probe.Side,
		AmountKind:  probe.AmountKind,
		AmountValue: probe.AmountValue,
		Price:       probe.Price,
	}, engine.ReviewFlags{})
}

func (e *fakeEngine) recordChainSubmit(o domain.Order) error {
	e.stateMu.Lock()
	e.submitCalls = append(e.submitCalls, o)
	e.stateMu.Unlock()
	if e.afterSubmitDecision != nil {
		e.afterSubmitDecision()
	}
	return nil
}

func (e *fakeEngine) RejectedOrder(
	o domain.Order, _ []reject.Reject,
) (engine.OrderResult, error) {
	_ = e.recordChainSubmit(o)
	return engine.OrderResult{
		Verdict: domain.VerdictReject,
		Rejects: []domain.OrderReject{*e.submitReject},
	}, nil
}

func (e *fakeEngine) ReservedOrder(
	o domain.Order, _ asyncengine.OperationResult,
) (engine.OrderResult, error) {
	if err := e.recordChainSubmit(o); err != nil {
		return engine.OrderResult{}, err
	}
	return engine.OrderResult{
		Verdict:             domain.VerdictAccept,
		Lock:                append([]byte(nil), e.submitLock...),
		Blocks:              append([]domain.AccountBlock(nil), e.submitBlocks...),
		Outcomes:            append([]engine.BalanceOutcome(nil), e.submitOutcomes...),
		SettlementLockPrice: o.Price,
	}, nil
}

func (*fakeEngine) ReservedHeldOrder(domain.Order, asyncengine.OperationResult, engine.HeldReservation) (engine.OrderResult, error) {
	return engine.OrderResult{}, errors.New("fakeEngine: held review rerun is not supported")
}

func (*fakeEngine) ForcedHeldOrder(domain.Order, engine.HeldReservation) (engine.OrderResult, error) {
	return engine.OrderResult{}, errors.New("fakeEngine: held review force is not supported")
}

func (*fakeEngine) PrepareHeldImmediate(domain.Order, engine.HeldReservation) (engine.ImmediatePreparation, error) {
	return engine.ImmediatePreparation{}, errors.New("fakeEngine: held review force is not supported")
}

func (*fakeEngine) ValidateHeldRerun(asyncengine.OperationResult) error {
	return errors.New("fakeEngine: held review rerun is not supported")
}

func (e *fakeEngine) AppliedDropCopyOrder(
	o domain.Order, result asyncengine.DropCopyResult,
) (engine.OrderResult, error) {
	return e.ReservedOrder(o, result)
}

func (e *fakeEngine) RejectedImmediate(
	o domain.Order, _ []reject.Reject,
) (engine.ImmediateResult, error) {
	_ = e.recordChainSubmit(o)
	result := engine.ImmediateResult{Verdict: domain.VerdictReject}
	if e.submitReject != nil &&
		*e.submitReject != (domain.OrderReject{}) {
		result.Rejects = []domain.OrderReject{*e.submitReject}
	}
	return result, nil
}

func (e *fakeEngine) PrepareImmediateReservation(
	o domain.Order, _ asyncengine.OperationResult,
) (engine.ImmediatePreparation, error) {
	return e.prepareFakeImmediate(o, nil)
}

func (e *fakeEngine) PrepareImmediateDropCopy(
	o domain.Order, _ asyncengine.DropCopyResult,
) (engine.ImmediatePreparation, error) {
	return e.prepareFakeImmediate(o, e.submitBlocks)
}

func (e *fakeEngine) prepareFakeImmediate(
	o domain.Order, blocks []domain.AccountBlock,
) (engine.ImmediatePreparation, error) {
	if err := e.recordChainSubmit(o); err != nil {
		return engine.ImmediatePreparation{}, err
	}
	settlementPrice := e.submitSettlementLockPrice
	if settlementPrice == "" {
		settlementPrice = o.Price
	}
	tradePrice := e.submitTradePrice
	if tradePrice == "" {
		if o.Price == "" {
			return engine.ImmediatePreparation{}, fmt.Errorf(
				"fake engine: immediate order has no price to settle at: %w",
				domain.ErrInvalid,
			)
		}
		tradePrice = o.Price
	}
	reportInput := domain.ExecutionReportInput{
		BaseAsset:      o.BaseAsset,
		QuoteAsset:     o.QuoteAsset,
		FillQuantity:   o.AmountValue,
		FillPrice:      tradePrice,
		LeavesQuantity: "0",
		LockPrice:      settlementPrice,
		Lock:           append([]byte(nil), e.submitLock...),
		Order:          o.ExternalID,
		Account:        o.Account,
		Side:           o.Side,
		OrderStatus:    domain.OrderStatusFilled,
	}
	report, err := e.fakeImmediateReportModel(o, reportInput)
	if err != nil {
		return engine.ImmediatePreparation{}, err
	}
	state := "reservation committed"
	if o.DropCopy {
		state = "drop-copy committed"
	}
	return engine.ImmediatePreparation{
		Verdict:             domain.VerdictAccept,
		ExecutionReport:     report,
		ReportInput:         reportInput,
		Outcomes:            append([]engine.BalanceOutcome(nil), e.submitOutcomes...),
		Blocks:              append([]domain.AccountBlock(nil), blocks...),
		ReconciliationState: state,
	}, nil
}

func (e *fakeEngine) fakeImmediateReportModel(
	o domain.Order, in domain.ExecutionReportInput,
) (model.ExecutionReport, error) {
	if e.immediateAmountKind != "" {
		o.AmountKind = e.immediateAmountKind
	}
	order, err := e.OrderModel(o, engine.ReviewFlags{})
	if err != nil {
		return model.ExecutionReport{}, err
	}
	orderOperation, _ := order.Operation().Get()
	instrument, _ := orderOperation.Instrument().Get()
	accountID, _ := orderOperation.AccountID().Get()
	orderSide, err := orderOperation.Side()
	if err != nil {
		return model.ExecutionReport{}, err
	}
	side, present := orderSide.Get()
	if !present {
		return model.ExecutionReport{}, errors.New("missing order side")
	}
	report := model.NewExecutionReport()
	operation := report.EnsureOperationView()
	operation.SetInstrument(instrument)
	operation.SetAccountID(accountID)
	operation.SetSide(side)
	fill := report.EnsureFillView()
	priceValue := in.FillPrice
	if priceValue == "" {
		priceValue = "1"
	}
	price, err := param.NewPriceFromString(priceValue)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	quantity, err := param.NewQuantityFromString(in.FillQuantity)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	fill.SetLastTrade(model.NewExecutionReportTrade(price, quantity))
	amount, ok := orderOperation.TradeAmount().Get()
	if !ok {
		return model.ExecutionReport{}, errors.New("missing immediate amount")
	}
	if !e.omitImmediateAmount {
		fill.SetReservedAmountBefore(amount)
	}
	fill.SetIsFinal(true)
	if len(in.Lock) > 0 {
		lock, err := pretrade.NewLockFromMsgPack(in.Lock)
		if err != nil {
			return model.ExecutionReport{}, err
		}
		if err := fill.SetLock(lock.Bytes()); err != nil {
			return model.ExecutionReport{}, err
		}
	}
	return report, nil
}

func (e *fakeEngine) SettleImmediate(
	o domain.Order,
	prepared engine.ImmediatePreparation,
	_ pretrade.PostTradeResult,
) (engine.ImmediateResult, error) {
	if e.settleImmediateErr != nil {
		return engine.ImmediateResult{}, e.settleImmediateErr
	}
	in := prepared.ReportInput
	request := domain.ExecutionReportRequestFromInput(in)
	persistence := engine.ExecutionReportPersistence{
		Trade: &domain.Trade{
			Order:      o.ExternalID,
			Account:    o.Account,
			BaseAsset:  o.BaseAsset,
			QuoteAsset: o.QuoteAsset,
			Side:       o.Side,
			Quantity:   in.FillQuantity,
			Price:      in.FillPrice,
			LockPrice:  in.LockPrice,
		},
		OrderStatus:          domain.OrderStatusFilled,
		AccountPnl:           e.submitAccountPnl,
		AccountPnlHaltReason: e.submitAccountPnlHaltReason,
		Leaves:               in.LeavesQuantity,
		Balances:             balanceSettlementsFrom(e.submitOutcomes),
		Events: []domain.OrderEvent{{
			Order: o.ExternalID,
			Type:  domain.OrderEventFill,
			Payload: domain.OrderEventPayload{
				FillQuantity:   in.FillQuantity,
				FillPrice:      in.FillPrice,
				FillLockPrice:  in.LockPrice,
				LeavesQuantity: in.LeavesQuantity,
				OrderStatus:    string(in.OrderStatus),
			},
		}},
	}
	var persistenceResult *engine.ExecutionReportPersistence
	if !e.emptyImmediatePersistence {
		persistenceResult = &persistence
	}
	return engine.ImmediateResult{
		Verdict:              domain.VerdictAccept,
		Persistence:          persistenceResult,
		ExecutionReport:      request,
		Lock:                 append([]byte(nil), e.submitLock...),
		Blocks:               append([]domain.AccountBlock(nil), prepared.Blocks...),
		Outcomes:             append([]engine.BalanceOutcome(nil), e.submitOutcomes...),
		AccountPnl:           e.submitAccountPnl,
		AccountPnlHaltReason: e.submitAccountPnlHaltReason,
		SettlementLockPrice:  in.LockPrice,
		FillQuantity:         in.FillQuantity,
		TradePrice:           in.FillPrice,
	}, nil
}

func (e *fakeEngine) CheckedOrder(
	probe domain.OrderProbe, _ asyncengine.OrderCheckResult,
) (domain.CheckResult, error) {
	e.checkProbes = append(e.checkProbes, probe)
	return e.checkResult, nil
}

func TestPreTradeLatchedBlocks(t *testing.T) {
	t.Parallel()
	order := domain.Order{Account: "acc-1"}
	sizeReject := domain.OrderReject{
		Code: "order_size", Scope: "order", Policy: "size",
	}
	pnlReject := domain.OrderReject{
		Code: domain.RejectCodePnlKillSwitchTriggered, Scope: "account",
		Policy: "SpotFundsPolicy", Reason: "pnl kill switch triggered",
		Details: "account unrealized pnl -50",
	}
	laterReject := domain.OrderReject{
		Code: "rate_limit", Scope: "account", Policy: "rate",
	}
	blockedSetReject := domain.OrderReject{
		Code: domain.RejectCodeAccountBlocked, Scope: "account",
		Policy: domain.EngineRejectPolicy, Reason: "group halted",
	}
	engineHaltReject := domain.OrderReject{
		Code: domain.RejectCodeSystemUnavailable, Scope: "account",
		Policy: domain.EngineRejectPolicy, Reason: "mutation finalizer failed",
	}
	want := []domain.AccountBlock{{
		Account: "acc-1", Policy: pnlReject.Policy, Code: pnlReject.Code,
		Reason: pnlReject.Reason, Details: pnlReject.Details,
	}}
	for _, tc := range []struct {
		name           string
		order          domain.Order
		accountBlocked bool
		rejects        []domain.OrderReject
		want           []domain.AccountBlock
	}{
		{
			name:    "first account-scope reject latches",
			order:   order,
			rejects: []domain.OrderReject{sizeReject, pnlReject, laterReject},
			want:    want,
		},
		{
			name:    "order-scope rejects latch nothing",
			order:   order,
			rejects: []domain.OrderReject{sizeReject},
		},
		{
			name:           "blocked account answers from the blocked set",
			order:          order,
			accountBlocked: true,
			rejects:        []domain.OrderReject{pnlReject},
		},
		{
			name:    "operator, group or engine-wide cause latches nothing",
			order:   order,
			rejects: []domain.OrderReject{blockedSetReject},
		},
		{
			name:    "engine-wide typed halt latches nothing",
			order:   order,
			rejects: []domain.OrderReject{engineHaltReject},
		},
		{
			name:    "drop copy latches nothing",
			order:   domain.Order{Account: "acc-1", DropCopy: true},
			rejects: []domain.OrderReject{pnlReject},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := preTradeLatchedBlocks(tc.order, tc.accountBlocked, tc.rejects)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("blocks = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestOrderRejectedSettlementPreservesOrderedRejects(t *testing.T) {
	t.Parallel()
	rejects := []domain.OrderReject{
		{Code: "rate", Scope: "account", Policy: "rate", Details: "first"},
		{Code: "size", Scope: "order", Policy: "size", Details: "second"},
	}
	settlement := orderRejectedSettlement(
		"acc-1", domain.Order{ExternalID: "order-1"}, rejects, nil, testCaller,
	)
	if len(settlement.Events) != 1 {
		t.Fatalf("events = %+v, want one reject event", settlement.Events)
	}
	got := settlement.Events[0].Payload.Rejects
	if len(got) != len(rejects) {
		t.Fatalf("rejects = %+v, want %+v", got, rejects)
	}
	for i := range rejects {
		if got[i] != rejects[i] {
			t.Fatalf("reject %d = %+v, want %+v", i, got[i], rejects[i])
		}
	}
}

// A pre-trade reject reserved nothing, so the submit records a zero open
// quantity rather than an empty one. The empty value would read as "unknown"
// and make a later forced terminal report demand a leaves the order never had.
func TestLocalNode_SubmitOrderRejectedRecordsZeroLeaves(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitReject = &domain.OrderReject{
		Code: "limit", Scope: "account", Policy: "order-size",
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.Status != domain.OrderStatusRejected {
		t.Fatalf("order status = %q, want rejected", order.Status)
	}
	if order.Leaves != "0" {
		t.Fatalf("rejected order leaves = %q, want a recorded zero", order.Leaves)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "0" {
		t.Fatalf("stored leaves = %q, want a recorded zero", detail.Order.Leaves)
	}

	// A rejected order has no stored lock. With a caller lock the forced
	// terminal report must forward the recorded zero without caller leaves.
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
		Order:       order.ExternalID,
		Force:       true,
		Lock:        fakeStoredLock(t),
		OrderStatus: domain.OrderStatusCancelled,
	}, testCaller); err != nil {
		t.Fatalf("forced terminal report after reject: %v", err)
	}
	if len(eng.execReportRemainders) != 1 || eng.execReportRemainders[0] != "0" {
		t.Fatalf(
			"adapter stored reservation = %+v, want recorded zero",
			eng.execReportRemainders,
		)
	}
}

func TestLocalNode_SubmitOrderRejectsPersistedAccountMismatchBeforeEngine(
	t *testing.T,
) {
	t.Parallel()
	n, eng := newPersistedAccountMismatchNode(t)

	_, err := n.SubmitOrder(context.Background(), NewMutationKey(), persistedAccountMismatchOrder(false), domain.MissingAccountCreate, testCaller, nil)
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SubmitOrder error = %v, want internal error", err)
	}
	if len(eng.submitCalls) != 0 {
		t.Fatalf("engine mutations = %+v, want none", eng.submitCalls)
	}
}

func TestImmediateInvalidRegisteredBase(t *testing.T) {
	ctx := context.Background()
	for _, drop := range []bool{false, true} {
		t.Run(strconv.FormatBool(drop), func(t *testing.T) {
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			t.Cleanup(func() { _ = n.Close() })
			order := persistedAccountMismatchOrder(drop)
			order.ExternalID = "invalid-base"
			order.BaseAsset = "A B"
			if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount(order.Account), testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatal(err)
			}
			asset, err := st.CreateAsset(ctx, domain.Asset{Code: order.BaseAsset})
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.AddAssetResolverEntry(asset); err != nil {
				t.Fatal(err)
			}
			_, _, err = n.SubmitImmediate(ctx, NewMutationKey(), order, domain.MissingAccountReject, testCaller, nil)
			if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "order invalid-base base asset: asset contains whitespace") ||
				eng.preTradeCalls != 0 || eng.dropCopyCalls != 0 {
				t.Fatalf("want internal base asset error before trading, got %v, pre-trade %d, drop-copy %d", err, eng.preTradeCalls, eng.dropCopyCalls)
			}
			if _, err := st.GetOrder(ctx, order.ExternalID); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("order persisted after refusal: %v", err)
			}
		})
	}
}

func TestImmediateInitialReservation(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(strconv.FormatBool(drop), func(t *testing.T) {
			eng := newFakeEngine()
			n, _ := newTestNode(t, eng)
			n.realm = &changedSubmissionRealm{RealmStore: n.realm, change: func(o *domain.Order) {
				o.ReservedQuantity = "1"
			}}
			_, _, err := n.SubmitImmediate(context.Background(), NewMutationKey(), persistedAccountMismatchOrder(drop), domain.MissingAccountCreate, testCaller, nil)
			if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "reserved quantity") ||
				eng.preTradeCalls != 0 || eng.dropCopyCalls != 0 || len(eng.submitCalls) != 0 || len(eng.execReportModels) != 0 {
				t.Fatalf("initial reservation error = %v, pre-trade %d, drop-copy %d, submissions %d, reports %d", err, eng.preTradeCalls, eng.dropCopyCalls, len(eng.submitCalls), len(eng.execReportModels))
			}
		})
	}
}

func TestLocalNode_SubmitImmediateReservationRejectsPersistedAccountMismatchBeforeEngine(
	t *testing.T,
) {
	t.Parallel()
	n, eng := newPersistedAccountMismatchNode(t)

	_, _, err := n.SubmitImmediate(context.Background(), NewMutationKey(), persistedAccountMismatchOrder(false), domain.MissingAccountCreate, testCaller, nil)
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SubmitImmediate error = %v, want internal error", err)
	}
	if len(eng.submitCalls) != 0 {
		t.Fatalf("engine mutations = %+v, want none", eng.submitCalls)
	}
}

func TestLocalNode_SubmitImmediateDropCopyRejectsPersistedAccountMismatchBeforeEngine(
	t *testing.T,
) {
	t.Parallel()
	n, eng := newPersistedAccountMismatchNode(t)

	_, _, err := n.SubmitImmediate(context.Background(), NewMutationKey(), persistedAccountMismatchOrder(true), domain.MissingAccountCreate, testCaller, nil)
	if err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SubmitImmediate error = %v, want internal error", err)
	}
	if len(eng.submitCalls) != 0 {
		t.Fatalf("engine mutations = %+v, want none", eng.submitCalls)
	}
}

// TestLocalNode_SubmitImmediateWithoutPriceRefusedBeforeWrite verifies an
// immediate order without a price is refused as a validation error at /price
// before the missing account is created, the order is recorded, or the engine
// is reached.
func TestLocalNode_SubmitImmediateWithoutPriceRefusedBeforeWrite(t *testing.T) {
	t.Parallel()
	for _, dropCopy := range []bool{false, true} {
		t.Run(fmt.Sprintf("dropCopy=%v", dropCopy), func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			const id = domain.ExternalID("priceless-immediate")

			_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
				ExternalID:  id,
				Account:     "fresh",
				BaseAsset:   "AAPL",
				QuoteAsset:  "USD",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindQuantity,
				AmountValue: "2",
				DropCopy:    dropCopy,
			}, domain.MissingAccountCreate, testCaller, nil)
			if !errors.Is(err, domain.ErrInvalid) ||
				domain.ValidationPointer(err) != "/price" ||
				domain.ValidationConstraint(err) != "required" {
				t.Fatalf(
					"SubmitImmediate error = %v (pointer %q, constraint %q), want ErrInvalid at /price required",
					err, domain.ValidationPointer(err), domain.ValidationConstraint(err),
				)
			}
			if _, ok, getErr := st.GetAccount(ctx, "fresh"); getErr != nil || ok {
				t.Fatalf("GetAccount(fresh) = ok %v err %v, want not created", ok, getErr)
			}
			if _, getErr := st.GetOrder(ctx, id); !errors.Is(getErr, domain.ErrNotFound) {
				t.Fatalf("GetOrder(%s) error = %v, want ErrNotFound", id, getErr)
			}
			if len(eng.submitCalls) != 0 {
				t.Fatalf("engine mutations = %+v, want none", eng.submitCalls)
			}
		})
	}
}

// TestLocalNode_SubmitOrderPersistsPreTradeBalances verifies the direct submit
// path mirrors the engine's balance effects into the snapshot, so held funds
// and incoming quantity show up before any fill settles.
func TestLocalNode_SubmitOrderPersistsPreTradeBalances(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitLock = fakeStoredLock(t)
	eng.submitOutcomes = []engine.BalanceOutcome{
		{
			Asset: "USD",
			Outcome: domain.AdjustmentOutcomeAccepted{
				BalanceResult: "8000",
				HeldDelta:     "2000",
				HeldResult:    "2000",
			},
		},
		{
			Asset: "AAPL",
			Outcome: domain.AdjustmentOutcomeAccepted{
				IncomingDelta:  "20",
				IncomingResult: "20",
			},
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := st.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "10000",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.Status != domain.OrderStatusCommitted {
		t.Fatalf("order status = %q, want committed", order.Status)
	}
	if order.Leaves != "20" {
		t.Fatalf("order leaves = %q, want engine delta 20", order.Leaves)
	}

	quote, ok, err := st.GetBalance(ctx, "acc-1", "USD")
	if err != nil || !ok {
		t.Fatalf("GetBalance USD: %v ok=%v", err, ok)
	}
	if quote.Held != "2000" {
		t.Fatalf("USD held = %q, want 2000", quote.Held)
	}
	base, ok, err := st.GetBalance(ctx, "acc-1", "AAPL")
	if err != nil || !ok {
		t.Fatalf("GetBalance AAPL: %v ok=%v", err, ok)
	}
	if base.Incoming != "20" {
		t.Fatalf("AAPL incoming = %q, want 20", base.Incoming)
	}
}

func TestOpeningLeavesComeFromEngineBaseDelta(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		side     domain.OrderSide
		outcomes []engine.BalanceOutcome
		want     string
		wantErr  bool
	}{
		{
			name: "buy incoming", side: domain.OrderSideBuy,
			outcomes: []engine.BalanceOutcome{
				{
					Asset:   "USD",
					Outcome: domain.AdjustmentOutcomeAccepted{HeldDelta: "200"},
				},
				{
					Asset: "AAPL",
					Outcome: domain.AdjustmentOutcomeAccepted{
						HeldDelta: "999", IncomingDelta: "2",
					},
				},
			},
			want: "2",
		},
		{
			name: "sell held", side: domain.OrderSideSell,
			outcomes: []engine.BalanceOutcome{{
				Asset: "AAPL",
				Outcome: domain.AdjustmentOutcomeAccepted{
					HeldDelta: "2", IncomingDelta: "999",
				},
			}},
			want: "2",
		},
		{name: "missing base delta", side: domain.OrderSideBuy, want: "0"},
		{
			name: "unsupported side", side: domain.OrderSide("swap"),
			outcomes: []engine.BalanceOutcome{{
				Asset:   "AAPL",
				Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "2"},
			}},
			wantErr: true,
		},
		{
			name: "several base deltas", side: domain.OrderSideBuy,
			outcomes: []engine.BalanceOutcome{
				{
					Asset:   "AAPL",
					Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "2"},
				},
				{
					Asset:   "AAPL",
					Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "3"},
				},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := openingLeavesFromOutcomes(domain.Order{
				BaseAsset: "AAPL",
				Side:      tt.side,
			}, tt.outcomes)
			if tt.wantErr {
				if err == nil {
					t.Fatal("openingLeavesFromOutcomes accepted an unusable engine outcome")
				}
				if errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("engine outcome error = %v, want internal error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("openingLeavesFromOutcomes: %v", err)
			}
			if got != tt.want {
				t.Fatalf("opening leaves = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLocalNode_SubmitImmediateNilPersistenceIsInternal(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.emptyImmediatePersistence = true
	n, _ := newTestNode(t, eng)
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err == nil {
		t.Fatal("SubmitImmediate succeeded with no persistence write set")
	}
	if errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SubmitImmediate error = %v, want internal error", err)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("submit calls = %+v, want one engine apply", eng.submitCalls)
	}
	if fatalErr == nil {
		t.Fatal("fatal hook not invoked for incomplete immediate persistence")
	}
}

// An accepted engine delta sets opening leaves; execution reports later replace
// them with the venue's reported value unchanged.
func TestLocalNode_VolumeOrderRecordsEngineOpeningLeaves(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportVolume = "500"
	eng.submitLock = fakeStoredLock(t)
	eng.submitOutcomes = []engine.BalanceOutcome{{
		Asset:   "AAPL",
		Outcome: domain.AdjustmentOutcomeAccepted{IncomingDelta: "5"},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:   "acc-1",
		BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindVolume, AmountValue: "500", Price: "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.Leaves != "5" {
		t.Fatalf("volume order leaves = %q, want engine delta 5", order.Leaves)
	}

	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(),
		domain.ExecutionReportInput{
			Order: order.ExternalID, FillQuantity: "2", FillPrice: "100",
			LeavesQuantity: "3", OrderStatus: domain.OrderStatusPartiallyFilled,
		}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if detail.Order.Leaves != "3" {
		t.Fatalf("reported leaves = %q, want 3", detail.Order.Leaves)
	}

	// The engine replays recorded trades to find the remaining budget.
	if _, err := n.ApplyExecutionReport(ctx, NewMutationKey(),
		domain.ExecutionReportInput{
			Order: order.ExternalID, FillQuantity: "1", FillPrice: "100",
			LeavesQuantity: "2", OrderStatus: domain.OrderStatusPartiallyFilled,
		}, testCaller); err != nil {
		t.Fatalf("ApplyExecutionReport: %v", err)
	}
	if want := []int{0, 1}; !slices.Equal(eng.execReportTrades, want) {
		t.Fatalf("recorded trades sent to the engine = %v, want %v", eng.execReportTrades, want)
	}
}

// An engine block does not make Officer derive, withhold, or annotate a
// different pre-report cancellation leaves value.
func TestLocalNode_CancelBlockOnlyResultAuditsPreReportLeaves(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.execReportBlocks = []domain.AccountBlock{
		{
			Account: "acc-1", Policy: "SpotFundsPolicy",
			Code: domain.RejectCodePnlKillSwitchTriggered, Reason: "account block triggered",
			Details: "account pnl below lower bound",
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	order := testOrder(t, st, "acc-1")

	if _, _, err := n.CancelOrder(ctx, NewMutationKey(), order.ExternalID, "0", "", testCaller); err != nil {
		t.Fatalf("CancelOrder: %v", err)
	}
	if len(eng.execReportCalls) != 1 {
		t.Fatalf("engine calls = %+v, want one", eng.execReportCalls)
	}
	if got := eng.execReportRemainders[0]; got != "2" {
		t.Fatalf("cancellation stored reservation = %q, want stored reservation 2", got)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(execution report): %v", err)
	}
	if len(rows) != 1 ||
		!strings.Contains(rows[0].Detail.Text, "remaining 0,") ||
		!strings.Contains(rows[0].Detail.Text, "reservedAmountKind=quantity") ||
		strings.Contains(rows[0].Detail.Text, "releaseApplied=") {
		t.Fatalf(
			"blocked cancellation audit = %+v, want no local release marker",
			rows,
		)
	}
}

func TestLocalNode_SubmitImmediatePassesVolumeToEngine(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, _ := newTestNode(t, eng)
	_, result, err := n.SubmitImmediate(context.Background(), NewMutationKey(), domain.Order{
		Account:   "acc-1",
		BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindVolume, AmountValue: "500", Price: "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate(volume): %v", err)
	}
	if result.Verdict != domain.VerdictAccept {
		t.Fatalf("SubmitImmediate(volume) = %+v, want accepted", result)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("volume immediate engine calls = %+v, want one", eng.submitCalls)
	}
	got := eng.submitCalls[0]
	if got.AmountKind != domain.OrderAmountKindVolume || got.AmountValue != "500" {
		t.Fatalf(
			"volume immediate engine amount = (%q, %q), want (volume, 500)",
			got.AmountKind,
			got.AmountValue,
		)
	}
}

func TestLocalNode_SubmitImmediateSeparatesTradeAndLockPrices(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitTradePrice = "99"
	eng.submitSettlementLockPrice = "101"
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	order, result, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:   "acc-1",
		BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "2", Price: "99",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if result.TradePrice != "99" || result.SettlementLockPrice != "101" {
		t.Fatalf("immediate result = %+v, want trade 99 and lock 101", result)
	}
	if order.Status != domain.OrderStatusFilled || order.Leaves != "0" {
		t.Fatalf("immediate order = %+v, want filled with zero leaves", order)
	}
	detail, err := st.GetOrder(ctx, order.ExternalID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(detail.Trades) != 1 || detail.Trades[0].Price != "99" ||
		detail.Trades[0].LockPrice != "101" {
		t.Fatalf("trades = %+v, want price 99 and lock price 101", detail.Trades)
	}
	if detail.Order.Status != domain.OrderStatusFilled || detail.Order.Leaves != "0" {
		t.Fatalf("stored immediate order = %+v, want filled with zero leaves", detail.Order)
	}
	if result.ExecutionReport == nil || result.ExecutionReport.ExternalID.IsZero() {
		t.Fatalf("immediate execution report identity = %+v, want assigned id", result.ExecutionReport)
	}
	foundReport := false
	for _, event := range detail.Events {
		if event.Type != domain.OrderEventFill {
			continue
		}
		foundReport = true
		if event.Payload.FillPrice != "99" ||
			event.Payload.FillLockPrice != "101" ||
			event.Payload.LeavesQuantity != "0" ||
			event.Payload.OrderStatus != string(domain.OrderStatusFilled) ||
			event.Payload.ExecutionReport == nil ||
			event.Payload.ExecutionReport.ExternalID !=
				result.ExecutionReport.ExternalID {
			t.Fatalf("fill event = %+v, want complete linked execution report", event)
		}
	}
	if !foundReport {
		t.Fatal("immediate fill event missing")
	}
	audit, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionExecutionReport},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(execution report): %v", err)
	}
	// The immediate report settles its own fill, so the audited leaves are the
	// zero in the adapter-built report request.
	if len(audit) != 1 || audit[0].Account != "acc-1" ||
		!strings.Contains(audit[0].Detail.Text, "qty 2, remaining 0, filled") ||
		!strings.Contains(audit[0].Detail.Text, "reservedAmountKind=quantity") {
		t.Fatalf("immediate execution-report audit = %+v", audit)
	}
}

func TestLocalNode_SubmitDropCopyPersistsBlockCallerAndAudit(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitBlocks = []domain.AccountBlock{{
		Account: "acc-1", Policy: "pnl_bounds", Code: "account_blocked",
		Reason: "kill-switch tripped", Details: "daily loss",
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	caller := domain.Caller{
		Source: domain.SourceAPI, Principal: domain.PrincipalOperator,
	}
	id := domain.ExternalID("drop-copy-order")
	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		ExternalID: id, Account: "acc-1", DropCopy: true,
		BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
		AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100",
	}, domain.MissingAccountCreate, caller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.Source != domain.SourceAPI || !order.DropCopy {
		t.Fatalf("order = %+v", order)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if !account.Blocked || !strings.Contains(account.BlockReason, "kill-switch tripped") {
		t.Fatalf("account = %+v", account)
	}
	detail, err := st.GetOrder(ctx, id)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	for _, event := range detail.Events {
		if event.Source != domain.SourceAPI {
			t.Fatalf("event = %+v, want api source", event)
		}
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Source:  domain.SourceAPI,
		Actions: []domain.AuditAction{domain.AuditActionSubmitDropCopy},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered: %v", err)
	}
	if len(rows) != 1 || rows[0].Account != "acc-1" ||
		rows[0].Actor != domain.PrincipalOperator {
		t.Fatalf("drop-copy audit rows = %+v", rows)
	}
}

func TestLocalNode_SubmitOrderAndImmediateRecordDecisionAudit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		submitImmediate bool
		externalID      domain.ExternalID
		dropCopy        bool
		rejected        bool
		action          domain.AuditAction
		wantExecution   int
		wantBlocks      int
	}{
		{
			name:       "submit order/accepted order",
			externalID: "regular-accepted-order",
			action:     domain.AuditActionSubmitOrder,
			wantBlocks: 1,
		},
		{
			// The account-scope pre-trade reject latches the account block.
			name:       "submit order/rejected order",
			externalID: "regular-rejected-order",
			rejected:   true,
			action:     domain.AuditActionSubmitOrder,
			wantBlocks: 1,
		},
		{
			name:       "submit order/accepted drop copy",
			externalID: "regular-accepted-drop-copy",
			dropCopy:   true,
			action:     domain.AuditActionSubmitDropCopy,
			wantBlocks: 1,
		},
		{
			name:       "submit order/rejected drop copy",
			externalID: "regular-rejected-drop-copy",
			dropCopy:   true,
			rejected:   true,
			action:     domain.AuditActionSubmitDropCopy,
		},
		{
			name:            "submit immediate/accepted order",
			submitImmediate: true,
			externalID:      "immediate-accepted-order",
			action:          domain.AuditActionSubmitOrder,
			wantExecution:   1,
		},
		{
			name:            "submit immediate/rejected order",
			submitImmediate: true,
			externalID:      "immediate-rejected-order",
			rejected:        true,
			action:          domain.AuditActionSubmitOrder,
			wantBlocks:      1,
		},
		{
			name:            "submit immediate/accepted drop copy",
			submitImmediate: true,
			externalID:      "immediate-accepted-drop-copy",
			dropCopy:        true,
			action:          domain.AuditActionSubmitDropCopy,
			wantExecution:   1,
			wantBlocks:      1,
		},
		{
			name:            "submit immediate/rejected drop copy",
			submitImmediate: true,
			externalID:      "immediate-rejected-drop-copy",
			dropCopy:        true,
			rejected:        true,
			action:          domain.AuditActionSubmitDropCopy,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eng := newFakeEngine()
			eng.submitBlocks = []domain.AccountBlock{{
				Account: "acc-1", Policy: "pnl_bounds",
				Code: "account_blocked", Reason: "kill-switch tripped",
			}}
			if tc.rejected {
				eng.submitReject = &domain.OrderReject{
					Code: "order_size", Scope: "account",
					Policy: "order-size",
				}
			}
			n, st := newTestNode(t, eng)
			ctx := context.Background()
			caller := domain.Caller{
				Source:    domain.SourceAPI,
				Principal: domain.PrincipalOperator,
			}
			input := domain.Order{
				ExternalID: tc.externalID,
				Account:    "acc-1", DropCopy: tc.dropCopy,
				BaseAsset: "AAPL", QuoteAsset: "USD",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindQuantity,
				AmountValue: "1", Price: "100",
			}
			var order domain.Order
			var err error
			if tc.submitImmediate {
				var result engine.ImmediateResult
				var submitted OrderOutcome
				submitted, result, err = n.SubmitImmediate(ctx, NewMutationKey(), input, domain.MissingAccountCreate, caller, nil)
				order = submitted.Order
				if err != nil {
					t.Fatalf("SubmitImmediate: %v", err)
				}
				if (result.Verdict == domain.VerdictAccept) == tc.rejected {
					t.Fatalf(
						"accepted = %v, want %v",
						(result.Verdict == domain.VerdictAccept),
						!tc.rejected,
					)
				}
			} else {
				var submitted OrderOutcome
				submitted, err = n.SubmitOrder(ctx, NewMutationKey(), input, domain.MissingAccountCreate, caller, nil)
				order = submitted.Order
				if err != nil {
					t.Fatalf("SubmitOrder: %v", err)
				}
			}

			decisionRows, err := st.ListAuditFiltered(
				ctx,
				domain.AuditFilter{Actions: []domain.AuditAction{
					domain.AuditActionSubmitOrder,
					domain.AuditActionSubmitDropCopy,
				}},
				10,
			)
			if err != nil {
				t.Fatalf("ListAuditFiltered(decisions): %v", err)
			}
			if len(decisionRows) != 1 {
				t.Fatalf(
					"decision audit rows = %+v, want exactly one",
					decisionRows,
				)
			}
			got := decisionRows[0]
			wantVerdict := domain.VerdictAccept
			wantRejectCode := ""
			if tc.rejected {
				wantVerdict = domain.VerdictReject
				wantRejectCode = "order_size"
			}
			if got.Action != tc.action ||
				got.OrderID != order.ExternalID.String() ||
				got.Verdict != wantVerdict ||
				got.RejectCode != wantRejectCode ||
				got.Account != "acc-1" ||
				got.Actor != domain.PrincipalOperator ||
				got.Source != domain.SourceAPI {
				t.Fatalf(
					"decision audit row = %+v, want action=%q order=%q "+
						"verdict=%q reject=%q account and caller",
					got,
					tc.action,
					order.ExternalID,
					wantVerdict,
					wantRejectCode,
				)
			}

			executionRows, err := st.ListAuditFiltered(
				ctx,
				domain.AuditFilter{Actions: []domain.AuditAction{
					domain.AuditActionExecutionReport,
				}},
				10,
			)
			if err != nil {
				t.Fatalf("ListAuditFiltered(execution): %v", err)
			}
			if len(executionRows) != tc.wantExecution {
				t.Fatalf(
					"execution audit rows = %+v, want %d",
					executionRows,
					tc.wantExecution,
				)
			}
			blockRows, err := st.ListAuditFiltered(
				ctx,
				domain.AuditFilter{Actions: []domain.AuditAction{
					domain.AuditActionBlock,
				}},
				10,
			)
			if err != nil {
				t.Fatalf("ListAuditFiltered(blocks): %v", err)
			}
			if len(blockRows) != tc.wantBlocks {
				t.Fatalf(
					"block audit rows = %+v, want %d",
					blockRows,
					tc.wantBlocks,
				)
			}
		})
	}
}

func TestLocalNode_SubmissionAuditPanicFatalsAfterPersistence(t *testing.T) {
	tests := []struct {
		name       string
		immediate  bool
		verdict    domain.Verdict
		held       bool
		wantStatus domain.OrderStatus
	}{
		{name: "order accept", verdict: domain.VerdictAccept, wantStatus: domain.OrderStatusCommitted},
		{name: "order held review", verdict: domain.VerdictReview, held: true, wantStatus: domain.OrderStatusAwaitingReview},
		{name: "order rejected", verdict: domain.VerdictReject, wantStatus: domain.OrderStatusRejected},
		{name: "order unheld review", verdict: domain.VerdictReview, wantStatus: domain.OrderStatusAwaitingReview},
		{name: "immediate accept", immediate: true, verdict: domain.VerdictAccept, wantStatus: domain.OrderStatusFilled},
		{name: "immediate held review", immediate: true, verdict: domain.VerdictReview, held: true, wantStatus: domain.OrderStatusAwaitingReview},
		{name: "immediate rejected", immediate: true, verdict: domain.VerdictReject, wantStatus: domain.OrderStatusRejected},
		{name: "immediate unheld review", immediate: true, verdict: domain.VerdictReview, wantStatus: domain.OrderStatusAwaitingReview},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cause := errors.New("submission decision audit panic")
			st := newRealmWrapStore(newMemoryStore("node.db"), func(realm store.RealmStore) store.RealmStore {
				return &panicActionAuditRealm{
					RealmStore: realm,
					action:     domain.AuditActionSubmitOrder,
					err:        cause,
				}
			})
			ctx := context.Background()
			if err := st.Migrate(ctx); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			eng := newFakeEngine()
			eng.submitLock = fakeStoredLock(t)
			eng.submitOutcomes = []engine.BalanceOutcome{{
				Asset: "AAPL",
				Outcome: domain.AdjustmentOutcomeAccepted{
					IncomingDelta: "1", IncomingResult: "1",
				},
			}}
			if test.verdict == domain.VerdictReject {
				eng.submitReject = &domain.OrderReject{Code: "order_size_limit"}
			}
			var fatalErr error
			fatalCalls := 0
			n := newTestNodeWithStore(t, st, eng, func(err error) {
				fatalErr = err
				fatalCalls++
			})
			t.Cleanup(func() { _ = n.Close() })
			if test.verdict == domain.VerdictReview {
				mode := domain.RuleModeReviewWithoutHold
				if test.held {
					mode = domain.RuleModeReviewWithHold
				}
				n.engine = &verdictAfterReservationEngine{
					fakeEngine: eng, verdict: test.verdict, held: test.held,
					reviews: []domain.ReviewMark{{
						OrderReject: domain.OrderReject{Code: "order_size_limit"},
						Mode:        mode,
					}},
				}
			}
			input := domain.Order{
				ExternalID: "audit-panic-order", Account: "acc-1",
				BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100",
			}
			var err error
			if test.immediate {
				_, _, err = n.SubmitImmediate(ctx, NewMutationKey(), input, domain.MissingAccountCreate, testCaller, nil)
			} else {
				_, err = n.SubmitOrder(ctx, NewMutationKey(), input, domain.MissingAccountCreate, testCaller, nil)
			}
			if !errors.Is(err, cause) || !strings.Contains(err.Error(), cause.Error()) {
				t.Fatalf("submission error = %v, want panic cause %v", err, cause)
			}
			if fatalErr == nil || !errors.Is(fatalErr, cause) ||
				!strings.Contains(fatalErr.Error(), "post-commit audit failure") {
				t.Fatalf("fatal error = %v, want panic cause and family %q", fatalErr, "post-commit audit failure")
			}
			if fatalCalls != 1 {
				t.Fatalf("fatal calls = %d, want 1", fatalCalls)
			}
			detail, err := st.realm.GetOrder(ctx, input.ExternalID)
			if err != nil {
				t.Fatalf("GetOrder: %v", err)
			}
			if detail.Order.Status != test.wantStatus {
				t.Fatalf("order status = %q, want %q", detail.Order.Status, test.wantStatus)
			}
			rows, err := st.realm.ListAuditFiltered(ctx, domain.AuditFilter{
				Actions: []domain.AuditAction{domain.AuditActionSubmitOrder},
			}, 10)
			if err != nil {
				t.Fatalf("ListAuditFiltered: %v", err)
			}
			if len(rows) != 0 {
				t.Fatalf("submission audit rows = %+v, want none", rows)
			}
		})
	}
}

func TestLocalNode_SubmitImmediateDecisionAuditFailureFatals(t *testing.T) {
	t.Parallel()
	auditCause := errors.New("immediate decision audit failed")
	st := newRealmWrapStore(
		newMemoryStore("node.db"),
		func(r store.RealmStore) store.RealmStore {
			return &failActionAuditRealm{
				RealmStore: r,
				action:     domain.AuditActionSubmitOrder,
				err:        auditCause,
			}
		},
	)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	var fatalErr error
	n := newTestNodeWithStore(
		t,
		st,
		eng,
		func(err error) {
			fatalErr = err
		},
	)
	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:   "acc-1",
		BaseAsset: "AAPL", QuoteAsset: "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "1", Price: "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if !errors.Is(err, auditCause) {
		t.Fatalf("SubmitImmediate error = %v, want audit cause", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("SubmitImmediate error = %v, want retry-unsafe marker", err)
	}
	if fatalErr == nil || !errors.Is(fatalErr, auditCause) {
		t.Fatalf("fatal error = %v, want audit cause", fatalErr)
	}
	if !strings.Contains(fatalErr.Error(), `operation="audit submit order"`) {
		t.Fatalf("fatal error = %q, want audit operation", fatalErr)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("submit calls = %+v, want one engine apply", eng.submitCalls)
	}
}

func TestLocalNode_SubmitImmediateRejectWithoutReasonFailsBeforePersistence(
	t *testing.T,
) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitReject = &domain.OrderReject{}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	const externalID domain.ExternalID = "immediate-reject-without-reason"

	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:    "acc-1",
		ExternalID: externalID,
		BaseAsset:  "AAPL", QuoteAsset: "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "1", Price: "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err == nil ||
		!strings.Contains(err.Error(), "engine rejection has no reject reason") {
		t.Fatalf("SubmitImmediate error = %v, want missing reject reason", err)
	}
	if _, getErr := st.GetOrder(ctx, externalID); !errors.Is(
		getErr,
		domain.ErrNotFound,
	) {
		t.Fatalf("GetOrder after rejected submission = %v, want not found", getErr)
	}
	decisionRows, listErr := st.ListAuditFiltered(
		ctx,
		domain.AuditFilter{Actions: []domain.AuditAction{
			domain.AuditActionSubmitOrder,
			domain.AuditActionSubmitDropCopy,
		}},
		10,
	)
	if listErr != nil {
		t.Fatalf("ListAuditFiltered: %v", listErr)
	}
	if len(decisionRows) != 0 {
		t.Fatalf(
			"missing-reason submission persisted decision rows: %+v",
			decisionRows,
		)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("submit calls = %+v, want one engine rejection", eng.submitCalls)
	}
}

func TestLocalNode_SubmitOrderReservationRejectVerdictRollsBack(
	t *testing.T,
) {
	t.Parallel()
	ctx := context.Background()
	st := newMemoryStore("node.db")
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	baseEngine := newFakeEngine()
	eng := &verdictAfterReservationEngine{
		fakeEngine: baseEngine,
		verdict:    domain.VerdictReject,
	}
	var captured engine.Snapshot
	baseBuild := fakeBuild(baseEngine, &captured)
	build := func(snapshot engine.Snapshot) (engine.Engine, error) {
		if _, err := baseBuild(snapshot); err != nil {
			return nil, err
		}
		return eng, nil
	}
	var fatalErr error
	service, _, err := NewLocalNode(
		ctx,
		domain.DefaultRealm,
		st,
		build,
		func(err error) {
			fatalErr = err
		},
	)
	if err != nil {
		t.Fatalf("NewLocalNode: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	n := service.(*localNode)
	seedTestPrincipal(t, n)

	const externalID domain.ExternalID = "reservation-reject-verdict"
	_, err = n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		ExternalID:  externalID,
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "1",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err == nil ||
		!strings.Contains(err.Error(), `unexpected reservation verdict "reject"`) {
		t.Fatalf("SubmitOrder error = %v, want unexpected reject verdict", err)
	}
	if len(baseEngine.submitCalls) != 1 {
		t.Fatalf(
			"submit calls = %+v, want one attempted reservation",
			baseEngine.submitCalls,
		)
	}
	if fatalErr != nil {
		t.Fatalf("fatal error = %v, want none after rollback", fatalErr)
	}
	decisionRows, listErr := n.realm.ListAuditFiltered(
		ctx,
		domain.AuditFilter{Actions: []domain.AuditAction{
			domain.AuditActionSubmitOrder,
			domain.AuditActionSubmitDropCopy,
		}},
		10,
	)
	if listErr != nil {
		t.Fatalf("ListAuditFiltered: %v", listErr)
	}
	if len(decisionRows) != 0 {
		t.Fatalf("decision audit rows = %+v, want none after rollback", decisionRows)
	}
	if _, getErr := n.realm.GetOrder(ctx, externalID); !errors.Is(getErr, domain.ErrNotFound) {
		t.Fatalf("GetOrder after rollback = %v, want not found", getErr)
	}
}

func TestLocalNode_ReservationReviewFailures(t *testing.T) {
	t.Parallel()
	storeCause := fmt.Errorf("review store failure: %w", domain.ErrInvalid)
	signerCause := errors.New("review signer failure")
	auditCause := errors.New("review decision audit failure")
	for _, mode := range []string{domain.SubmitModeHold, domain.SubmitModeImmediate} {
		for _, tc := range []struct {
			name      string
			noMarks   bool
			storeErr  error
			signerErr error
			auditErr  error
		}{
			{name: "no marks", noMarks: true},
			{name: "store failure", storeErr: storeCause},
			{name: "signer failure", signerErr: signerCause},
			{name: "audit failure", auditErr: auditCause},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				memory := newMemoryStore("node.db")
				st := newRealmWrapStore(memory, func(r store.RealmStore) store.RealmStore {
					if tc.storeErr != nil {
						return &failOrderSubmissionAfterApplyRealm{RealmStore: r, err: tc.storeErr}
					}
					if tc.auditErr != nil {
						return &failActionAuditRealm{RealmStore: r, action: domain.AuditActionSubmitOrder, err: tc.auditErr}
					}
					return r
				})
				if err := st.Migrate(ctx); err != nil {
					t.Fatalf("Migrate: %v", err)
				}
				t.Cleanup(func() { _ = st.Close() })
				baseEngine := newFakeEngine()
				eng := &verdictAfterReservationEngine{
					fakeEngine: baseEngine,
					verdict:    domain.VerdictReview,
				}
				if !tc.noMarks {
					eng.reviews = []domain.ReviewMark{{
						OrderReject: domain.OrderReject{Code: "order_size_limit", Reason: "large order"},
						Mode:        domain.RuleModeReviewWithoutHold,
					}}
				}
				var snapshot engine.Snapshot
				baseBuild := fakeBuild(baseEngine, &snapshot)
				build := func(snapshot engine.Snapshot) (engine.Engine, error) {
					if _, err := baseBuild(snapshot); err != nil {
						return nil, err
					}
					return eng, nil
				}
				var fatalErr error
				service, _, err := NewLocalNode(ctx, domain.DefaultRealm, st, build, func(err error) { fatalErr = err })
				if err != nil {
					t.Fatalf("NewLocalNode: %v", err)
				}
				t.Cleanup(func() { _ = service.Close() })
				n := service.(*localNode)
				seedTestPrincipal(t, n)
				input := domain.Order{
					Account: "acc-1", ExternalID: "review-failure",
					BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
					AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100",
				}
				attest := func(context.Context, domain.OrderEvent) (domain.EventAttestation, bool, error) {
					return domain.EventAttestation{SignedEnvelope: "review-envelope"}, true, tc.signerErr
				}
				if mode == domain.SubmitModeHold {
					var attestFor func(domain.Order, engine.OrderResult) store.EventAttestor
					if tc.storeErr == nil {
						attestFor = func(domain.Order, engine.OrderResult) store.EventAttestor {
							return attest
						}
					}
					_, _, err = n.submitOrder(ctx, input, domain.MissingAccountCreate, testCaller, nil, attestFor)
				} else {
					var attestFor func(domain.Order, engine.ImmediateResult) store.EventAttestor
					if tc.storeErr == nil {
						attestFor = func(domain.Order, engine.ImmediateResult) store.EventAttestor {
							return attest
						}
					}
					_, _, err = n.submitImmediate(ctx, input, domain.MissingAccountCreate, testCaller, nil, attestFor)
				}
				if err == nil {
					t.Fatal("submit review succeeded, want failure")
				}
				if tc.auditErr != nil {
					if !errors.Is(err, auditCause) || !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
						t.Errorf("submit error = %v, want retry-unsafe audit cause", err)
					}
					if !errors.Is(fatalErr, auditCause) || !strings.Contains(fatalErr.Error(), `operation="audit submit order"`) {
						t.Errorf("fatal error = %v, want audit operation and cause", fatalErr)
					}
					detail, getErr := n.realm.GetOrder(ctx, input.ExternalID)
					if getErr != nil || detail.Order.Status != domain.OrderStatusAwaitingReview || detail.Review == nil || len(detail.Events) != 2 {
						t.Fatalf("order after audit failure = %+v, err=%v, want committed waiting order", detail, getErr)
					}
				} else {
					if fatalErr != nil {
						t.Errorf("fatal error = %v, want none before review record commits", fatalErr)
					}
					if tc.noMarks {
						if !strings.Contains(err.Error(), "engine review has no review mark") {
							t.Errorf("submit error = %v, want missing marks error", err)
						}
					}
					for _, cause := range []error{tc.storeErr, tc.signerErr} {
						if cause != nil && !errors.Is(err, cause) {
							t.Errorf("submit error = %v, want cause %v", err, cause)
						}
					}
					if tc.storeErr != nil && !errors.Is(err, domain.ErrInvalid) {
						t.Errorf("submit error = %v, want invalid domain class", err)
					}
					if _, getErr := n.realm.GetOrder(ctx, input.ExternalID); !errors.Is(getErr, domain.ErrNotFound) {
						t.Errorf("GetOrder = %v, want no order", getErr)
					}
					memory.realm.mu.RLock()
					defer memory.realm.mu.RUnlock()
					if len(memory.realm.orders) != 0 || len(memory.realm.events) != 0 || len(memory.realm.orderReviews) != 0 || len(memory.realm.attestations) != 0 {
						t.Errorf("recorded orders/events/reviews/attestations = %d/%d/%d/%d, want nothing recorded", len(memory.realm.orders), len(memory.realm.events), len(memory.realm.orderReviews), len(memory.realm.attestations))
					}
				}
				if len(baseEngine.execReportCalls) != 0 {
					t.Errorf("review applied execution reports: %+v", baseEngine.execReportCalls)
				}
			})
		}
	}
}

func TestLocalNode_ReservationReviewWaitsWithoutHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode        string
		destination *domain.TradingDestination
	}{
		{domain.SubmitModeHold, nil},
		{domain.SubmitModeHold, &domain.TradingDestination{Connection: "paper", VenueAccount: "paper-account", Route: "{}"}},
		{domain.SubmitModeImmediate, nil},
		{domain.SubmitModeImmediate, &domain.TradingDestination{Connection: "paper", VenueAccount: "paper-account", Route: "{}"}},
	} {
		name := tc.mode + "/gateway"
		if tc.destination != nil {
			name = tc.mode + "/trading"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			st := newMemoryStore("node.db")
			if err := st.Migrate(ctx); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			baseEngine := newFakeEngine()
			eng := &verdictAfterReservationEngine{
				fakeEngine: baseEngine,
				verdict:    domain.VerdictReview,
				reviews: []domain.ReviewMark{
					{OrderReject: domain.OrderReject{Code: "order_size_limit", Scope: "account", Policy: "order-size", Reason: "large order", Details: "quantity=1"}, Mode: domain.RuleModeReviewWithoutHold},
					{OrderReject: domain.OrderReject{Code: "another_review", Reason: "second mark"}, Mode: domain.RuleModeReviewWithoutHold},
				},
			}
			var captured engine.Snapshot
			baseBuild := fakeBuild(baseEngine, &captured)
			build := func(snapshot engine.Snapshot) (engine.Engine, error) {
				if _, err := baseBuild(snapshot); err != nil {
					return nil, err
				}
				return eng, nil
			}
			var fatalErr error
			service, _, err := NewLocalNode(
				ctx, domain.DefaultRealm, st, build,
				func(err error) { fatalErr = err },
			)
			if err != nil {
				t.Fatalf("NewLocalNode: %v", err)
			}
			t.Cleanup(func() { _ = service.Close() })
			n := service.(*localNode)
			seedTestPrincipal(t, n)

			const externalID domain.ExternalID = "reservation-review-verdict"
			input := domain.Order{
				Account:     "acc-1",
				ExternalID:  externalID,
				BaseAsset:   "AAPL",
				QuoteAsset:  "USD",
				Side:        domain.OrderSideBuy,
				AmountKind:  domain.OrderAmountKindQuantity,
				AmountValue: "1",
				Price:       "100",
				Lock:        []byte("caller-supplied-lock"),
			}
			attest := func(_ context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
				return domain.EventAttestation{SignedEnvelope: "envelope-" + string(event.Type)}, true, nil
			}
			var order domain.Order
			if tc.mode == domain.SubmitModeImmediate {
				var result engine.ImmediateResult
				order, result, err = n.submitImmediate(
					ctx, input, domain.MissingAccountCreate, testCaller, tc.destination,
					func(_ domain.Order, result engine.ImmediateResult) store.EventAttestor {
						if result.Verdict != domain.VerdictReview || !reflect.DeepEqual(result.Reviews, eng.reviews) {
							t.Errorf("immediate attestor result = %+v, want review marks", result)
						}
						return attest
					},
				)
				if result.Verdict != domain.VerdictReview || !reflect.DeepEqual(result.Reviews, eng.reviews) || result.ExecutionReport != nil {
					t.Fatalf("immediate result = %+v, want review without execution report", result)
				}
			} else {
				var result engine.OrderResult
				order, result, err = n.submitOrder(
					ctx, input, domain.MissingAccountCreate, testCaller, tc.destination,
					func(_ domain.Order, result engine.OrderResult) store.EventAttestor {
						if result.Verdict != domain.VerdictReview || !reflect.DeepEqual(result.Reviews, eng.reviews) {
							t.Errorf("hold attestor result = %+v, want review marks", result)
						}
						return attest
					},
				)
				if result.Verdict != domain.VerdictReview || !reflect.DeepEqual(result.Reviews, eng.reviews) {
					t.Fatalf("hold result = %+v, want review marks", result)
				}
			}
			if err != nil {
				t.Fatalf("submit review: %v", err)
			}
			if order.Status != domain.OrderStatusAwaitingReview || order.Leaves != "0" || order.ReservedQuantity != "0" || len(order.Lock) != 0 {
				t.Fatalf("returned order = %+v, want waiting with zero leaves/reserved and no lock", order)
			}
			if len(baseEngine.submitCalls) != 1 {
				t.Fatalf(
					"submit calls = %+v, want one attempted reservation",
					baseEngine.submitCalls,
				)
			}
			if fatalErr != nil {
				t.Fatalf("fatal error = %v, want none after rollback", fatalErr)
			}
			if len(baseEngine.execReportCalls) != 0 || len(baseEngine.execReportModels) != 0 {
				t.Fatalf("review reached execution report: calls=%+v reports=%v", baseEngine.execReportCalls, baseEngine.execReportModels)
			}
			decisionRows, listErr := n.realm.ListAuditFiltered(
				ctx,
				domain.AuditFilter{Actions: []domain.AuditAction{
					domain.AuditActionSubmitOrder,
					domain.AuditActionSubmitDropCopy,
				}},
				10,
			)
			if listErr != nil {
				t.Fatalf("ListAuditFiltered: %v", listErr)
			}
			if len(decisionRows) != 1 || decisionRows[0].Action != domain.AuditActionSubmitOrder || decisionRows[0].Verdict != domain.VerdictReview || decisionRows[0].RejectCode != eng.reviews[0].Code || decisionRows[0].Detail.Code != domain.AuditDetailSubmitOrderReview {
				t.Fatalf("decision audit rows = %+v, want one submit_order review with first mark and review detail", decisionRows)
			}
			detail, getErr := n.realm.GetOrder(ctx, externalID)
			if getErr != nil {
				t.Fatalf("GetOrder after review rollback: %v", getErr)
			}
			if !reflect.DeepEqual(detail.Order, order) || !reflect.DeepEqual(detail.Review, &domain.OrderReview{Mode: tc.mode, Destination: tc.destination}) {
				t.Fatalf("persisted review = %+v, order=%+v", detail.Review, detail.Order)
			}
			wantEvents := []domain.OrderEventType{domain.OrderEventSubmitted, domain.OrderEventPreTradeReview}
			if len(detail.Events) != len(wantEvents) || len(detail.Trades) != 0 {
				t.Fatalf("review events/trades = %+v / %+v, want only submitted and pre_trade_review", detail.Events, detail.Trades)
			}
			for i, event := range detail.Events {
				if event.Type != wantEvents[i] || event.Attestation == nil || event.Attestation.SignedEnvelope != "envelope-"+string(event.Type) {
					t.Fatalf("event %d = %+v, want attested %s", i, event, wantEvents[i])
				}
			}
		})
	}
}

func TestLocalNode_SubmitImmediatePanelDoesNotInferAccountPnl(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitOutcomes = []engine.BalanceOutcome{
		{
			Asset: "AAPL",
			Outcome: domain.AdjustmentOutcomeAccepted{
				BalanceResult: "2", RealizedPnlResult: "9",
			},
		},
		{
			Asset: "USD",
			Outcome: domain.AdjustmentOutcomeAccepted{
				BalanceResult: "800", RealizedPnlResult: "2.5",
			},
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "acc-1", Currency: "USD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	panelCaller := testCaller
	panelCaller.Source = domain.SourcePanel
	order, result, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, panelCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if result.Verdict != domain.VerdictAccept || order.Source != domain.SourcePanel {
		t.Fatalf("immediate result=%+v order=%+v, want accepted panel order", result, order)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "0" {
		t.Fatalf("account pnl = %q, want unchanged 0", account.Pnl)
	}
	quote, ok, err := st.GetBalance(ctx, "acc-1", "USD")
	if err != nil || !ok {
		t.Fatalf("GetBalance USD: ok=%v err=%v", ok, err)
	}
	if quote.RealizedPnl != "2.5" {
		t.Fatalf("quote realized pnl = %q, want 2.5", quote.RealizedPnl)
	}
}

func TestLocalNode_SubmitImmediatePersistsAuthoritativeAccountPnl(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitAccountPnl = "12.340"
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code:          "acc-1",
		Currency:      "USD",
		Pnl:           "7",
		PnlHaltReason: domain.PnlHaltReasonMissingFx,
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, result, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if result.AccountPnl != "12.340" || result.AccountPnlHaltReason != "" {
		t.Fatalf("immediate result = %+v, want authoritative account pnl", result)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "12.340" || account.PnlHaltReason != "" {
		t.Fatalf("account = %+v, want pnl 12.340 and cleared halt", account)
	}
}

func TestLocalNode_SubmitImmediatePersistsAuthoritativeAccountPnlHalt(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitAccountPnlHaltReason = domain.PnlHaltReasonArithmeticOverflow
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "acc-1", Currency: "USD", Pnl: "7",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, result, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if result.AccountPnl != "" ||
		result.AccountPnlHaltReason != domain.PnlHaltReasonArithmeticOverflow {
		t.Fatalf("immediate result = %+v, want arithmetic-overflow halt", result)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "7" ||
		account.PnlHaltReason != domain.PnlHaltReasonArithmeticOverflow {
		t.Fatalf("account = %+v, want preserved pnl and arithmetic-overflow halt", account)
	}
}

func TestLocalNode_SubmitImmediateLeavesAccountPnlWithoutMatchingOutcome(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitOutcomes = []engine.BalanceOutcome{{
		Asset: "AAPL",
		Outcome: domain.AdjustmentOutcomeAccepted{
			BalanceResult: "2", RealizedPnlResult: "99",
		},
	}}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "acc-1", Currency: "USD", Pnl: "7",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "7" {
		t.Fatalf("account pnl = %q, want unchanged 7", account.Pnl)
	}
}

func TestLocalNode_SubmitImmediateDoesNotSelectAccountPnlFromBalanceOutcomes(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitOutcomes = []engine.BalanceOutcome{
		{
			Asset: "USD",
			Outcome: domain.AdjustmentOutcomeAccepted{
				BalanceResult: "800", RealizedPnlResult: "2.5",
			},
		},
		{
			Asset: "USD",
			Outcome: domain.AdjustmentOutcomeAccepted{
				RealizedPnlResult: "3.5",
			},
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "acc-1", Currency: "USD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.Pnl != "0" {
		t.Fatalf("account pnl = %q, want unchanged 0", account.Pnl)
	}
}

func TestLocalNode_SubmitImmediateDoesNotUseEffectiveCurrencyToInferAccountPnl(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	eng.submitOutcomes = []engine.BalanceOutcome{
		{
			Asset: "USD",
			Outcome: domain.AdjustmentOutcomeAccepted{
				RealizedPnlResult: "2.5",
			},
		},
		{
			Asset: "EUR",
			Outcome: domain.AdjustmentOutcomeAccepted{
				RealizedPnlResult: "4.5",
			},
		},
	}
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code: "acc-1", Currency: "USD",
	}, testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	n.engineMu.Lock()
	n.engine = &currencyChangingOrderModelEngine{
		fakeEngine: eng,
		beforeLane: func() error {
			return st.SetAccountCurrency(ctx, "acc-1", store.CurrencyChange{Currency: "EUR"})
		},
	}
	n.engineMu.Unlock()

	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	account, ok, err := st.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if account.EffectiveCurrency != "EUR" || account.Pnl != "0" {
		t.Fatalf("account = %+v, want effective EUR and unchanged pnl", account)
	}
}

type currencyChangingOrderModelEngine struct {
	*fakeEngine
	beforeLane func() error
}

func (e *currencyChangingOrderModelEngine) OrderModel(
	order domain.Order,
	flags engine.ReviewFlags,
) (model.Order, error) {
	if err := e.beforeLane(); err != nil {
		return model.Order{}, err
	}
	return e.fakeEngine.OrderModel(order, flags)
}

func TestLocalNode_SubmitOrderPostEngineStoreFailureFatals(t *testing.T) {
	t.Parallel()
	storeErr := errors.New("record order submission failed")
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		return &failOrderSubmissionAfterApplyRealm{RealmStore: r, err: storeErr}
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	var fatalErr error
	n := newTestNodeWithStore(t, st, eng, func(err error) {
		fatalErr = err
	})
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if !errors.Is(err, storeErr) {
		t.Fatalf("SubmitOrder error = %v, want store failure", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("SubmitOrder error = %v, want retry-unsafe marker", err)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("submit calls = %+v, want one engine apply", eng.submitCalls)
	}
	if !errors.Is(fatalErr, storeErr) {
		t.Fatalf("fatal order persistence error: got %v, want %v", fatalErr, storeErr)
	}
	msg := fatalErr.Error()
	if !strings.Contains(msg, `operation="record order submission"`) ||
		!strings.Contains(msg, "account=acc-1") ||
		!strings.Contains(msg, "record order submission failed") {
		t.Fatalf("fatal error = %q, want operation and cause", msg)
	}
}

// TestLocalNode_SubmitImmediateDoesNotReadAccountDuringSubmissionApply guards
// against reading the realm while RecordOrderSubmission owns its transaction.
func TestLocalNode_SubmitImmediateDoesNotReadAccountDuringSubmissionApply(
	t *testing.T,
) {
	t.Parallel()
	var guard *accountReadGuardRealm
	st := newRealmWrapStore(
		newMemoryStore("node.db"),
		func(realm store.RealmStore) store.RealmStore {
			guard = &accountReadGuardRealm{RealmStore: realm}
			return guard
		},
	)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	n := newTestNodeWithStore(t, st, newFakeEngine(), failOnFatal(t))
	if _, err := n.CreateAccount(
		ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate,
	); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	order, result, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitImmediate: %v", err)
	}
	if result.Verdict != domain.VerdictAccept {
		t.Fatalf("order=%+v result=%+v, want accepted", order, result)
	}
	if guard == nil {
		t.Fatal("account read guard was not installed")
	}
	if guard.accountReadDuringApply {
		t.Fatal("GetAccount was called during order submission apply")
	}
}

// TestLocalNode_SubmitImmediatePostEngineStoreFailureFatals proves the engine evaluates
// inside RecordOrderSubmission's apply callback, then the store write fails, so
// the settlement can never be persisted and the node must fail-stop with the
// "record immediate submission" operation label.
func TestLocalNode_SubmitImmediatePostEngineStoreFailureFatals(t *testing.T) {
	t.Parallel()
	storeErr := errors.New("record immediate submission failed")
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		return &failOrderSubmissionAfterApplyRealm{RealmStore: r, err: storeErr}
	})
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := newFakeEngine()
	var fatalErr error
	n := newTestNodeWithStore(t, st, eng, func(err error) {
		fatalErr = err
	})
	if _, err := n.CreateAccount(ctx, NewMutationKey(), testAccount("acc-1"), testCaller, domain.MissingAssetCreate); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if !errors.Is(err, storeErr) {
		t.Fatalf("SubmitImmediate error = %v, want store failure", err)
	}
	if !errors.Is(err, asyncengine.ErrChainRetryUnsafe) {
		t.Fatalf("SubmitImmediate error = %v, want retry-unsafe marker", err)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("submit calls = %+v, want one engine apply", eng.submitCalls)
	}
	if !errors.Is(fatalErr, storeErr) {
		t.Fatalf("fatal immediate persistence error: got %v, want %v", fatalErr, storeErr)
	}
	msg := fatalErr.Error()
	if !strings.Contains(msg, `operation="record immediate submission"`) ||
		!strings.Contains(msg, "account=acc-1") ||
		!strings.Contains(msg, "record immediate submission failed") {
		t.Fatalf("fatal error = %q, want operation and cause", msg)
	}
}

func TestLocalNode_SubmitOrderAutoCreatesUnknownAsset(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "GOLD",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.Status != domain.OrderStatusCommitted {
		t.Fatalf("order status = %q, want committed", order.Status)
	}

	asset, ok, err := st.GetAsset(ctx, "GOLD")
	if err != nil || !ok {
		t.Fatalf("GetAsset(GOLD) = ok %v err %v, want auto-created", ok, err)
	}
	if asset.AssetClass != autoCreatedAssetClassCode {
		t.Fatalf("auto-created asset class = %q, want %q", asset.AssetClass,
			autoCreatedAssetClassCode)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionCreateAsset},
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(create asset): %v", err)
	}
	if len(rows) != 1 ||
		rows[0].Asset != "GOLD" ||
		!strings.Contains(rows[0].Detail.Text, "Asset GOLD created automatically by submit order") {
		t.Fatalf("create-asset audit rows = %+v, want submit-order auto-create", rows)
	}
}

type failingAssetResolverEngine struct {
	*fakeEngine
	err error
}

func (e *failingAssetResolverEngine) AddAssetResolverEntry(domain.Asset) error {
	return e.err
}

// TestLocalNode_SubmitOrderAutoCreateAssetRollbackSuccessIsInternal covers the
// successful-rollback branch of rollbackAutoCreatedAssetPublication: the store
// write for the auto-created asset already committed before the resolver
// publish failed, so even though the compensating delete restores a consistent
// state, the failure is Officer's to own. The caller must not see it classified
// as the domain sentinel the resolver failure carried (which would surface as a
// 409 for an order that referenced a perfectly fine, if unknown, asset code),
// while the underlying diagnostic cause must still be reachable for logs.
func TestLocalNode_SubmitOrderAutoCreateAssetRollbackSuccessIsInternal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newMemoryStore("auto-create-asset-rollback.db")
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	base := newFakeEngine()
	diagnosticCause := errors.New("asset dictionary desync detail")
	resolverErr := fmt.Errorf(
		"engine: asset resolver alias %q already exists: %w: %w",
		"GOLD", domain.ErrAlreadyExists, diagnosticCause,
	)
	var captured engine.Snapshot
	inner := fakeBuild(base, &captured)
	nn, _, err := NewLocalNode(ctx, domain.DefaultRealm, st, func(snap engine.Snapshot) (engine.Engine, error) {
		if _, buildErr := inner(snap); buildErr != nil {
			return nil, buildErr
		}
		return &failingAssetResolverEngine{fakeEngine: base, err: resolverErr}, nil
	}, failOnFatal(t))
	if err != nil {
		t.Fatalf("NewLocalNode: %v", err)
	}
	n := nn.(*localNode)
	seedTestPrincipal(t, n)
	seedTestAccount(t, n.realm, "acc-1")
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }

	_, submitErr := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "GOLD",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if submitErr == nil {
		t.Fatal("SubmitOrder succeeded, want asset resolver publication failure")
	}
	if errors.Is(submitErr, domain.ErrAlreadyExists) {
		t.Fatalf(
			"SubmitOrder error = %v, must not expose the domain sentinel after a "+
				"committed auto-create rollback",
			submitErr,
		)
	}
	if !errors.Is(submitErr, diagnosticCause) {
		t.Fatalf("SubmitOrder error = %v, want diagnostic cause preserved", submitErr)
	}
	if _, ok, getErr := n.realm.GetAsset(ctx, "GOLD"); getErr != nil || ok {
		t.Fatalf("GetAsset(GOLD) after rollback: ok=%v err=%v, want removed", ok, getErr)
	}
	if fatalErr != nil {
		t.Fatalf(
			"fatal error = %v, want successful rollback without a fatal", fatalErr,
		)
	}
}

func TestLocalNode_AutoCreatedAssetAuditSurvivesRequestCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng := newFakeEngine()
	n, _ := newTestNode(t, eng)
	eng.afterAssetResolverAdd = cancel
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }

	if err := ctx.Err(); err != nil {
		t.Fatalf("request cancelled before mutation: %v", err)
	}
	if _, err := n.CreateAccount(ctx, NewMutationKey(), domain.Account{
		Code:     "asset-audit-cancel",
		Currency: "GOLD",
	}, testCaller, domain.MissingAssetCreate); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateAccount error = %v, want context cancellation", err)
	}
	if ctx.Err() == nil {
		t.Fatal("asset resolver publication did not cancel the request context")
	}
	if fatalErr != nil {
		t.Fatalf("auto-created asset audit triggered fatal path: %v", fatalErr)
	}
	rows, err := n.ListAudit(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, row := range rows {
		if row.Action == domain.AuditActionCreateAsset && row.Asset == "GOLD" {
			return
		}
	}
	t.Fatalf("audit rows = %+v, want auto-created GOLD asset", rows)
}

// TestLocalNode_SubmitOrderAutoCreatesUnknownAccount checks that an order
// submitted for an account Officer does not know yet auto-creates it (like a
// fresh adjustment target), so the engine resolves the account and the order
// is processed rather than rejected as invalid, and the creation is audited.
func TestLocalNode_SubmitOrderAutoCreatesUnknownAccount(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	// Enforce the resolver so a submit against an unknown account would error
	// unless the auto-create publishes the account before the lane starts.
	eng.enforceResolver = true
	n, st := newTestNode(t, eng)
	ctx := context.Background()

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "fresh",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "2",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.Status != domain.OrderStatusCommitted {
		t.Fatalf("order status = %q, want committed", order.Status)
	}

	if _, ok, err := st.GetAccount(ctx, "fresh"); err != nil || !ok {
		t.Fatalf("GetAccount(fresh) = ok %v err %v, want auto-created", ok, err)
	}
	rows, err := st.ListAuditFiltered(ctx, domain.AuditFilter{
		Actions: []domain.AuditAction{domain.AuditActionCreateAccount},
		Account: "fresh",
	}, 10)
	if err != nil {
		t.Fatalf("ListAuditFiltered(create account): %v", err)
	}
	if len(rows) != 1 || !strings.Contains(rows[0].Detail.Text, "Account fresh created automatically by submit order") {
		t.Fatalf("create-account audit rows = %+v, want submit-order auto-create", rows)
	}
}

// TestLocalNode_SubmitOrderHonorsSuppliedExternalID covers the create-once
// id-honoring path end-to-end through the real store: a caller-supplied order
// external id is used verbatim and the returned order carries it, and exactly
// one order row is created under it.
func TestLocalNode_SubmitOrderHonorsSuppliedExternalID(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	supplied := externalID(t, "supplied-order-id")
	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		ExternalID:  supplied,
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.ExternalID != supplied {
		t.Fatalf("returned order id = %q, want supplied %q", order.ExternalID, supplied)
	}
	detail, err := st.GetOrder(ctx, supplied)
	if err != nil {
		t.Fatalf("GetOrder by supplied id: %v", err)
	}
	if detail.Order.ExternalID != supplied {
		t.Fatalf("stored order id = %q, want supplied %q", detail.Order.ExternalID, supplied)
	}
}

// TestLocalNode_SubmitOrderGeneratesExternalIDWhenAbsent covers the absent-id
// path: a zero id leaves the store to mint a canonical one.
func TestLocalNode_SubmitOrderGeneratesExternalIDWhenAbsent(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	order, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
		Account:     "acc-1",
		BaseAsset:   "AAPL",
		QuoteAsset:  "USD",
		Side:        domain.OrderSideBuy,
		AmountKind:  domain.OrderAmountKindQuantity,
		AmountValue: "20",
		Price:       "100",
	}, domain.MissingAccountCreate, testCaller, nil)
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if order.ExternalID.IsZero() {
		t.Fatalf("order id is zero, want a generated id")
	}
	if err := domain.ValidateExternalID(order.ExternalID.String()); err != nil {
		t.Fatalf("generated order id not canonical: %v", err)
	}
}

// TestLocalNode_SubmitOrderDuplicateSuppliedIDConflicts covers the conflict
// path: a second submit reusing a supplied id surfaces domain.ErrAlreadyExists
// from the store, propagated unchanged.
func TestLocalNode_SubmitOrderDuplicateSuppliedIDConflicts(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	supplied := externalID(t, "dup-order-id")
	mk := func() domain.Order {
		return domain.Order{
			Account:     "acc-1",
			ExternalID:  supplied,
			BaseAsset:   "AAPL",
			QuoteAsset:  "USD",
			Side:        domain.OrderSideBuy,
			AmountKind:  domain.OrderAmountKindQuantity,
			AmountValue: "20",
			Price:       "100",
		}
	}
	if _, err := n.SubmitOrder(ctx, NewMutationKey(), mk(), domain.MissingAccountCreate, testCaller, nil); err != nil {
		t.Fatalf("first SubmitOrder: %v", err)
	}
	_, err := n.SubmitOrder(ctx, NewMutationKey(), mk(), domain.MissingAccountCreate, testCaller, nil)
	if !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate supplied id error = %v, want ErrAlreadyExists", err)
	}
}

type parkedSubmissionRealm struct {
	report   domain.ExternalID
	settled  chan struct{}
	complete chan domain.OrderSettlement
	finish   <-chan struct{}
	events   []string
	store.RealmStore
	mu       sync.Mutex
	inFlight map[domain.AccountID]int
	overlap  bool
	prices   []string
	entered  chan<- domain.AccountID
	resume   <-chan struct{}
}

func (r *parkedSubmissionRealm) recordLaneEvent(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *parkedSubmissionRealm) RecordAccountAdjustment(ctx context.Context, in store.AccountAdjustmentPersistence) (domain.AccountAdjustmentRecord, error) {
	r.recordLaneEvent("adjustment entered")
	return r.RealmStore.RecordAccountAdjustment(ctx, in)
}

func (r *parkedSubmissionRealm) RecordOrderSettlement(ctx context.Context, s domain.OrderSettlement) (domain.ExternalID, error) {
	if r.report == "" || s.Order != r.report {
		return r.RealmStore.RecordOrderSettlement(ctx, s)
	}
	close(r.settled)
	<-r.resume
	id, err := r.RealmStore.RecordOrderSettlement(ctx, s)
	r.recordLaneEvent("settlement returned")
	return id, err
}

func (r *parkedSubmissionRealm) GetGroup(ctx context.Context, code string) (domain.AccountGroup, bool, error) {
	if r.report != "" && code == "empty" {
		r.recordLaneEvent("group")
	}
	return r.RealmStore.GetGroup(ctx, code)
}

func (r *parkedSubmissionRealm) RecordOrderSubmission(ctx context.Context, o domain.Order, submitted domain.OrderEvent, apply func(domain.Order) (domain.OrderSettlement, error)) (domain.Order, error) {
	if r.report != "" {
		r.recordLaneEvent("submission entered")
		defer r.recordLaneEvent("submission returned")
		return r.RealmStore.RecordOrderSubmission(ctx, o, submitted, func(order domain.Order) (domain.OrderSettlement, error) {
			s, err := apply(order)
			if r.complete != nil {
				r.complete <- s
				<-r.finish
			}
			return s, err
		})
	}
	r.mu.Lock()
	r.inFlight[o.Account]++
	overlap := r.inFlight[o.Account] > 1
	r.overlap = r.overlap || overlap
	r.mu.Unlock()
	r.entered <- o.Account
	<-r.resume
	// A second transaction could take the store lock while waiting for the first lane.
	var order domain.Order
	var err error
	if overlap {
		err = errors.New("overlapping same-account submission")
	} else {
		order, err = r.RealmStore.RecordOrderSubmission(ctx, o, submitted, apply)
	}
	r.mu.Lock()
	r.inFlight[o.Account]--
	if err == nil {
		r.prices = append(r.prices, order.Price)
	}
	r.mu.Unlock()
	return order, err
}

// Park inside the account lane but before SQLite's single-writer boundary.
func parkedSubmissionNode(t *testing.T, eng *fakeEngine, entered chan<- domain.AccountID, resume <-chan struct{}) *localNode {
	t.Helper()
	st := newRealmWrapStore(newMemoryStore("node.db"), func(r store.RealmStore) store.RealmStore {
		return &parkedSubmissionRealm{RealmStore: r, entered: entered, resume: resume, inFlight: make(map[domain.AccountID]int)}
	})
	n := newTestNodeWithStore(t, st, eng, failOnFatal(t))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func TestLocalNode_SubmitOrderDifferentAccountsProceedConcurrently(t *testing.T) {
	t.Parallel()
	entered := make(chan domain.AccountID, 2)
	release := make(chan struct{})
	eng := newFakeEngine()
	n := parkedSubmissionNode(t, eng, entered, release)
	st := n.realm
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")
	seedTestAccount(t, st, "acc-2")

	submit := func(account domain.AccountID, errs chan<- error) {
		_, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
			Account:   account,
			BaseAsset: "AAPL", QuoteAsset: "USD",
			Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity,
			AmountValue: "1", Price: "10",
		}, domain.MissingAccountCreate, testCaller, nil)
		errs <- err
	}
	errs := make(chan error, 2)
	first := eng.queueObserver.observeNextEnqueue()
	go submit("acc-1", errs)
	firstID := <-first
	if got := <-entered; got != "acc-1" {
		t.Fatalf("first entered account = %s, want acc-1", got)
	}
	second := eng.queueObserver.observeNextEnqueue()
	go submit("acc-2", errs)
	if <-second == firstID {
		close(release)
		t.Fatal("two accounts shared one queue")
	}
	if got := <-entered; got != "acc-2" {
		close(release)
		t.Fatalf("second entered account = %s, want acc-2", got)
	}
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("SubmitOrder #%d: %v", i, err)
		}
	}
}

func TestLocalNode_SubmitOrderSameAccountSerializes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"two submissions", testTwoSubmissions},
		{"report then immediate", func(t *testing.T) { testReportLane(t, false, false, false) }},
	} {
		t.Run(tc.name, func(t *testing.T) { synctest.Test(t, tc.run) })
	}
}

func testTwoSubmissions(t *testing.T) {
	entered := make(chan domain.AccountID, 2)
	release := make(chan struct{})
	eng := newFakeEngine()
	n := parkedSubmissionNode(t, eng, entered, release)
	st := n.realm
	ctx := context.Background()
	seedTestAccount(t, st, "acc-1")

	submit := func(price string, errs chan<- error) {
		_, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
			Account:   "acc-1",
			BaseAsset: "AAPL", QuoteAsset: "USD",
			Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity,
			AmountValue: "1", Price: price,
		}, domain.MissingAccountCreate, testCaller, nil)
		errs <- err
	}
	errs := make(chan error, 2)
	first := eng.queueObserver.observeNextEnqueue()
	go submit("10", errs)
	firstID := <-first
	if got := <-entered; got != "acc-1" {
		t.Fatalf("first entered account = %s, want acc-1", got)
	}
	enqueued := eng.queueObserver.observeNextEnqueue()
	go submit("11", errs)
	if <-enqueued != firstID {
		close(release)
		t.Fatal("same account entered different queues")
	}
	// Let the second submit run until it blocks on the account lane.
	synctest.Wait()
	close(release)
	if got := <-entered; got != "acc-1" {
		t.Fatalf("second entered account = %s, want acc-1", got)
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Errorf("SubmitOrder #%d: %v", i, err)
		}
	}
	parked := st.(*parkedSubmissionRealm)
	if parked.overlap || !reflect.DeepEqual(parked.prices, []string{"10", "11"}) {
		t.Fatalf("same-account submissions overlap=%v recorded=%v", parked.overlap, parked.prices)
	}
}

func occupyOrderChainLane(
	t *testing.T, n *localNode, eng *fakeEngine, entered <-chan domain.AccountID, release chan struct{},
) (func(), <-chan error, param.AccountID) {
	t.Helper()
	var releaseOnce sync.Once
	releaseLane := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseLane)
	result := make(chan error, 1)
	first := eng.queueObserver.observeNextEnqueue()
	go func() {
		_, err := n.SubmitOrder(context.Background(), NewMutationKey(), domain.Order{
			Account:   "acc-1",
			BaseAsset: "AAPL", QuoteAsset: "USD",
			Side:        domain.OrderSideBuy,
			AmountKind:  domain.OrderAmountKindQuantity,
			AmountValue: "1", Price: "10",
		}, domain.MissingAccountCreate, testCaller, nil)
		result <- err
	}()
	firstID := <-first
	if account := <-entered; account != "acc-1" {
		t.Fatalf("occupied lane account = %s, want acc-1", account)
	}
	return releaseLane, result, firstID
}

func TestLocalNode_SubmitOrderCancellationWhileLaneOccupied(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	entered := make(chan domain.AccountID, 2)
	resume := make(chan struct{})
	n := parkedSubmissionNode(t, eng, entered, resume)
	seedTestAccount(t, n.realm, "acc-1")
	release, first, firstID := occupyOrderChainLane(t, n, eng, entered, resume)
	ctx, cancel := context.WithCancel(context.Background())
	enqueued := eng.queueObserver.observeNextEnqueue()
	result := make(chan error, 1)
	go func() {
		_, err := n.SubmitOrder(ctx, NewMutationKey(), domain.Order{
			Account:   "acc-1",
			BaseAsset: "AAPL", QuoteAsset: "USD",
			Side:        domain.OrderSideBuy,
			AmountKind:  domain.OrderAmountKindQuantity,
			AmountValue: "1", Price: "10",
		}, domain.MissingAccountCreate, testCaller, nil)
		result <- err
	}()
	if <-enqueued != firstID {
		cancel()
		t.Fatal("cancelled request queued outside the occupied lane")
	}
	cancel()
	release()
	if err := <-first; err != nil {
		t.Fatalf("occupying SubmitOrder: %v", err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled SubmitOrder error = %v, want context.Canceled", err)
	}
	if eng.preTradeCalls != 1 {
		t.Fatalf("pre-trade calls = %d, want only the occupying call", eng.preTradeCalls)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("engine submissions = %d, want only the occupying call", len(eng.submitCalls))
	}
}

func TestLocalNode_SubmitImmediateCancellationWhileLaneOccupied(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	entered := make(chan domain.AccountID, 2)
	resume := make(chan struct{})
	n := parkedSubmissionNode(t, eng, entered, resume)
	seedTestAccount(t, n.realm, "acc-1")
	release, first, firstID := occupyOrderChainLane(t, n, eng, entered, resume)
	ctx, cancel := context.WithCancel(context.Background())
	enqueued := eng.queueObserver.observeNextEnqueue()
	result := make(chan error, 1)
	go func() {
		_, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{
			Account:   "acc-1",
			BaseAsset: "AAPL", QuoteAsset: "USD",
			Side:        domain.OrderSideBuy,
			AmountKind:  domain.OrderAmountKindQuantity,
			AmountValue: "1", Price: "10",
		}, domain.MissingAccountCreate, testCaller, nil)
		result <- err
	}()
	if <-enqueued != firstID {
		cancel()
		t.Fatal("cancelled request queued outside the occupied lane")
	}
	cancel()
	release()
	if err := <-first; err != nil {
		t.Fatalf("occupying SubmitOrder: %v", err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled SubmitImmediate error = %v, want context.Canceled", err)
	}
	if eng.preTradeCalls != 1 {
		t.Fatalf("pre-trade calls = %d, want only the occupying call", eng.preTradeCalls)
	}
	if len(eng.submitCalls) != 1 {
		t.Fatalf("engine submissions = %d, want only the occupying call", len(eng.submitCalls))
	}
}

func TestLocalNode_CheckOrderCancellationWhileLaneOccupied(t *testing.T) {
	t.Parallel()
	eng := newFakeEngine()
	n, st := newTestNode(t, eng)
	seedTestAccount(t, st, "acc-1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	order := domain.Order{Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "10"}
	var result error
	runCancelledQueuedDecision(t, eng, order, cancel, func() {
		_, err := n.CheckOrder(ctx, domain.OrderProbe{
			Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
			Side:        domain.OrderSideBuy,
			AmountKind:  domain.OrderAmountKindQuantity,
			AmountValue: "1", Price: "10",
		})

		result = err
	})
	if err := result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled CheckOrder error = %v, want context.Canceled", err)
	}
	if eng.dryRunCalls != 0 || len(eng.checkProbes) != 0 {
		t.Fatalf("engine dry-runs = %d, want none", eng.dryRunCalls)
	}
}

func TestLocalNode_SubmitOrderDecisionPhases(t *testing.T) {
	testSubmissionDecisionPhases(t, false)
}

func TestLocalNode_SubmitImmediateDecisionPhases(t *testing.T) {
	testSubmissionDecisionPhases(t, true)
}

func testSubmissionDecisionPhases(t *testing.T, immediate bool) {
	t.Helper()
	cases := []string{
		"uncancelled", "already cancelled", "cancelled before enqueue",
		"cancelled while queued", "cancelled at decision",
		"rejected, cancelled at decision",
	}
	if immediate {
		cases = append(cases, "execution report failure", "settlement adapter failure")
	}
	for _, phase := range cases {
		t.Run(phase, func(t *testing.T) {
			eng := newFakeEngine()
			n, realm := newTestNode(t, eng)
			n.realm = &cancellationAwareOrderRealm{RealmStore: realm}
			t.Cleanup(func() { _ = n.Close() })
			background := context.Background()
			if _, err := n.CreateAccount(background, NewMutationKey(), testAccount("phase-account"), testCaller, domain.MissingAssetCreate); err != nil {
				t.Fatal(err)
			}
			input := domain.Order{
				ExternalID: "phase-order", Account: "phase-account",
				BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
				AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "100",
			}
			if !immediate {
				eng.submitOutcomes = []engine.BalanceOutcome{{
					Asset: "AAPL", Outcome: domain.AdjustmentOutcomeAccepted{
						IncomingDelta: "1", IncomingResult: "1", BalanceResult: "0", HeldResult: "0",
					},
				}}
			}
			ctx, cancel := context.WithCancel(background)
			defer cancel()
			switch phase {
			case "already cancelled":
				cancel()
			case "cancelled before enqueue":
				eng.afterOrderModel = cancel
			case "cancelled at decision":
				eng.afterSubmitDecision = cancel
			case "rejected, cancelled at decision":
				eng.submitReject = &domain.OrderReject{Code: "limit", Scope: "account", Policy: "order-size"}
				eng.afterSubmitDecision = cancel
			case "execution report failure":
				eng.failExecReport = true
			case "settlement adapter failure":
				eng.settleImmediateErr = errors.New("adapter could not materialize applied report")
			}
			var fatalErr error
			n.fatal = func(err error) { fatalErr = err }
			var order domain.Order
			var err error
			run := func() {
				if immediate {
					var submitted OrderOutcome
					submitted, _, err = n.SubmitImmediate(ctx, NewMutationKey(), input, domain.MissingAccountReject, testCaller, nil)
					order = submitted.Order
				} else {
					var submitted OrderOutcome
					submitted, err = n.SubmitOrder(ctx, NewMutationKey(), input, domain.MissingAccountReject, testCaller, nil)
					order = submitted.Order
				}
			}
			if phase == "cancelled while queued" {
				runCancelledQueuedDecision(t, eng, input, cancel, run)
			} else {
				run()
			}
			failedReport := phase == "settlement adapter failure" || phase == "execution report failure"
			if failedReport {
				if fatalErr == nil || !strings.Contains(fatalErr.Error(), "post-engine persistence failure") {
					t.Fatalf("fatal error = %v, want post-engine persistence failure; returned %v", fatalErr, err)
				}
				var fatalMutation internalPostCommitNodeMutationFailure
				if !errors.As(err, &fatalMutation) || !strings.Contains(err.Error(), "the execution report failed and the fill is unsettled") || !strings.Contains(err.Error(), "manual reconciliation") {
					t.Fatalf("returned error = %v, want fatal mutation with reconciliation framing", err)
				}
				cause := "exec report failed"
				if eng.settleImmediateErr != nil {
					cause = eng.settleImmediateErr.Error()
				}
				if !strings.Contains(err.Error(), cause) {
					t.Fatalf("returned error = %v, want cause %q", err, cause)
				}
			} else if fatalErr != nil {
				t.Fatalf("client cancellation stopped node: %v", fatalErr)
			}
			detail, readErr := realm.GetOrder(background, input.ExternalID)
			rows := reviewTestAudit(t, n, domain.AuditActionSubmitOrder)
			executions := reviewTestAudit(t, n, domain.AuditActionExecutionReport)
			if phase == "already cancelled" || phase == "cancelled before enqueue" || phase == "cancelled while queued" || failedReport {
				if phase == "cancelled before enqueue" && !errors.Is(eng.queueObserver.submitCancellation(), context.Canceled) {
					t.Fatal("request was not refused by the SDK queue")
				}
				if !failedReport && !errors.Is(err, context.Canceled) {
					t.Fatalf("submission error = %v, want cancellation", err)
				}
				if !errors.Is(readErr, domain.ErrNotFound) || len(rows) != 0 || len(executions) != 0 {
					t.Fatalf("unrecorded submission: detail=%+v err=%v audit=%+v/%+v", detail, readErr, rows, executions)
				}
				return
			}
			if err != nil {
				t.Fatalf("decision must finish despite client cancellation: %v", err)
			}
			if phase == "rejected, cancelled at decision" {
				if readErr != nil || order.Status != domain.OrderStatusRejected || order.Leaves != "0" || !reflect.DeepEqual(order, detail.Order) {
					t.Fatalf("rejected submission: order=%+v detail=%+v err=%v", order, detail, readErr)
				}
				assertDecisionPhaseEvents(t, detail.Events, []domain.OrderEventType{
					domain.OrderEventSubmitted, domain.OrderEventPreTradeRejected,
				})
				if !reflect.DeepEqual(detail.Events[1].Payload.Rejects, []domain.OrderReject{*eng.submitReject}) || len(rows) != 1 || rows[0].OrderID != input.ExternalID.String() || rows[0].Verdict != domain.VerdictReject || rows[0].RejectCode != eng.submitReject.Code || len(executions) != 0 {
					t.Fatalf("rejection history=%+v audit=%+v/%+v", detail.Events, rows, executions)
				}
				return
			}
			wantStatus := domain.OrderStatusCommitted
			wantEvents := []domain.OrderEventType{
				domain.OrderEventSubmitted, domain.OrderEventPreTradeAccepted, domain.OrderEventCommitted,
			}
			wantExecutions := 0
			if immediate {
				wantStatus = domain.OrderStatusFilled
				wantEvents = append(wantEvents, domain.OrderEventFill)
				wantExecutions = 1
			}
			if readErr != nil || order.Status != wantStatus || !reflect.DeepEqual(order, detail.Order) {
				t.Fatalf("persisted order = %+v, err=%v; returned %+v, want %s", detail, readErr, order, wantStatus)
			}
			assertDecisionPhaseEvents(t, detail.Events, wantEvents)
			if len(rows) != 1 || rows[0].OrderID != input.ExternalID.String() || rows[0].Verdict != domain.VerdictAccept || len(executions) != wantExecutions {
				t.Fatalf("decision audit=%+v execution audit=%+v", rows, executions)
			}
		})
	}
}

// runCancelledQueuedDecision cancels only after the SDK accepted the request.
func runCancelledQueuedDecision(
	t *testing.T, eng *fakeEngine, order domain.Order,
	cancel context.CancelFunc, run func(),
) {
	t.Helper()
	source, err := eng.OrderModel(order, engine.ReviewFlags{})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseLane := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseLane()
	blocker := asyncengine.Chain(source, func(context.Context) (struct{}, error) {
		close(entered)
		<-release
		return struct{}{}, nil
	}).Run(context.Background(), eng.AsyncEngine())
	<-entered
	enqueued := eng.queueObserver.observeNextEnqueue()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		run()
	}()
	select {
	case <-enqueued:
	case <-finished:
		t.Fatal("request returned before being enqueued")
	}
	cancel()
	releaseLane()
	if _, err := blocker.Await(context.Background()); err != nil {
		t.Fatalf("blocking chain: %v", err)
	}
	<-finished
	if err := eng.queueObserver.submitCancellation(); err != nil {
		t.Fatalf("engine queue refused the request before admission: %v", err)
	}
}

func assertDecisionPhaseEvents(t *testing.T, events []domain.OrderEvent, want []domain.OrderEventType) {
	t.Helper()
	var got []domain.OrderEventType
	for _, event := range events {
		got = append(got, event.Type)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("persisted events = %v, want %v", got, want)
	}
}

func TestChainRootCausePreservesNonChainDiagnostics(t *testing.T) {
	t.Parallel()
	settlement := fmt.Errorf("settle broker leg: %w", errors.New("EOF"))
	rollback := errors.New("native rollback failed")
	cause := chainRootCause(errors.Join(
		fmt.Errorf("async chain apply execution report: %w", settlement),
		asyncengine.ErrChainRetryUnsafe,
		rollback,
	))
	if !errors.Is(cause, settlement) || !errors.Is(cause, rollback) {
		t.Fatalf("chainRootCause: got %v, want %v and %v", cause, settlement, rollback)
	}
	diagnostic := cause.Error()
	if !strings.Contains(diagnostic, "settle broker leg: EOF") {
		t.Fatalf("cause = %q, want wrapped settlement diagnostic", diagnostic)
	}
	if !strings.Contains(diagnostic, rollback.Error()) {
		t.Fatalf("cause = %q, want rollback diagnostic", diagnostic)
	}
	if strings.Contains(diagnostic, asyncengine.ErrChainRetryUnsafe.Error()) {
		t.Fatalf("cause = %q, must omit retry-unsafe sentinel", diagnostic)
	}
}

// TestLocalNode_ApplyAdjustmentHonorsSuppliedExternalID covers the user-create
// adjustment path end-to-end: a supplied id is carried onto the record and
// persisted verbatim; a duplicate surfaces domain.ErrAlreadyExists.

func TestLocalNode_ReportAndImmediateFenceRebuild(t *testing.T) {
	for _, second := range []bool{false, true} {
		t.Run(fmt.Sprintf("parkSecond=%v", second), func(t *testing.T) { testReportLane(t, true, second, false) })
	}
}

func TestProceedsReportLane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { testReportLane(t, false, false, true) })
}

func testReportLane(t *testing.T, rebuild, parkSecond, proceeds bool) {
	ctx := context.Background()
	eng := newFakeEngine()
	resume, finish := make(chan struct{}), make(chan struct{})
	n := parkedSubmissionNode(t, eng, nil, resume)
	r := n.realm.(*parkedSubmissionRealm)
	var wg sync.WaitGroup
	release := sync.OnceFunc(func() { close(resume) })
	complete := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(func() { release(); complete(); wg.Wait() })
	var probe rebuildProbe
	if rebuild {
		if _, err := n.CreateGroup(ctx, NewMutationKey(), domain.AccountGroup{Code: "empty"}, testCaller, domain.MissingAssetReject); err != nil {
			t.Fatal(err)
		}
		prepareGroupDeleteRebuild(n, &probe, newFakeEngine())
	}
	var order domain.Order
	if proceeds {
		seedTestAccount(t, r, "acc-1")
		storetest.PutProceeds(t, r, "acc-1", domain.Balance{Available: "-2", Incoming: "1", Held: "0"})
		var err error
		order, err = r.CreateOrder(ctx, domain.Order{
			Account: "acc-1", Source: domain.SourceAPI, Principal: "operator",
			BaseAsset: "AAPL", QuoteAsset: "USD", Side: domain.OrderSideBuy,
			AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1",
			Leaves: "1", ReservedQuantity: "1", Price: "100", Status: domain.OrderStatusCommitted,
		})
		if err != nil {
			t.Fatal(err)
		}
		b := storetest.CheckProceeds(t, r, order.Account, storetest.ProceedsPair())
		if b.Available != "-2" || b.Incoming != "1" || order.ReservedQuantity != "1" || order.AmountValue != "1" {
			t.Fatalf("expected one reserved buy against a two-unit short: %+v %+v", order, b)
		}
		eng.execReportOutcomes = proceedsCoverOutcomes()
		eng.adjustmentAccepted = &domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "1", Absolute: "4.5"}}}
	} else {
		order = testOrder(t, r, "acc-1")
	}
	r.report, r.settled = order.ExternalID, make(chan struct{})
	if parkSecond {
		r.complete, r.finish = make(chan domain.OrderSettlement, 1), finish
	}
	start := func(f func() error) <-chan error {
		result := make(chan error, 1)
		wg.Go(func() { result <- f() })
		return result
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	laneHeld := func() {
		t.Helper()
		if n.laneGate.TryLock() {
			n.laneGate.Unlock()
			t.Fatal("laneGate released before persistence returned")
		}
	}
	firstID := eng.queueObserver.observeNextEnqueue()
	first := start(func() error {
		_, err := n.ApplyExecutionReport(ctx, NewMutationKey(), domain.ExecutionReportInput{
			Account: order.Account, Order: order.ExternalID, BaseAsset: "AAPL", QuoteAsset: "USD", Side: order.Side, FillQuantity: order.AmountValue, FillPrice: order.Price, LockPrice: order.Price, LeavesQuantity: "0", OrderStatus: domain.OrderStatusFilled}, testCaller)
		return err
	})
	select {
	case <-r.settled:
	case err := <-first:
		t.Fatalf("report returned before park %v", err)
	}
	var id param.AccountID
	select {
	case id = <-firstID:
	case err := <-first:
		t.Fatalf("report not queued %v", err)
	}
	laneHeld()
	enqueued := eng.queueObserver.observeNextEnqueue()
	dequeued := eng.queueObserver.observeNextDequeue()
	second := start(func() error {
		if proceeds {
			_, err := n.ApplyAdjustment(ctx, NewMutationKey(), order.Account, "", domain.AdjustmentRequest{Type: domain.AdjustmentTypeCorrection, Asset: "AAPL", ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "1"}}}, domain.MissingAccountReject, testCaller, domain.MissingAssetReject)
			return err
		}
		out, _, err := n.SubmitImmediate(ctx, NewMutationKey(), domain.Order{Account: order.Account, BaseAsset: "AAPL", QuoteAsset: "USD", Side: order.Side, AmountKind: domain.OrderAmountKindQuantity, AmountValue: "1", Price: "11"}, domain.MissingAccountReject, testCaller, nil)
		if err == nil && (out.Verdict != domain.VerdictAccept || out.Status != domain.OrderStatusFilled) {
			return fmt.Errorf("immediate verdict %s status %s", out.Verdict, out.Status)
		}
		return err
	})
	select {
	case next := <-enqueued:
		if next != id {
			t.Fatalf("different lanes %s and %s", id, next)
		}
	case err := <-second:
		t.Fatalf("immediate not queued %v", err)
	}
	if !rebuild {
		synctest.Wait()
		r.mu.Lock()
		entries := len(r.events)
		r.mu.Unlock()
		if entries != 0 || len(dequeued) != 0 {
			t.Fatalf("immediate ran before report persisted: entries=%d dequeues=%d", entries, len(dequeued))
		}
	}
	if parkSecond {
		release()
		check(<-first)
		select {
		case s := <-r.complete:
			if s.OrderStatus != domain.OrderStatusFilled || s.Trade == nil {
				t.Fatalf("parked before fill %+v", s)
			}
		case err := <-second:
			t.Fatalf("immediate missed park %v", err)
		}
		laneHeld()
	}
	var deleted <-chan error
	if rebuild {
		deleted = start(func() error { return n.DeleteGroup(ctx, NewMutationKey(), "empty", true, testCaller) })
		polltest.Until(func() bool {
			select {
			case err := <-deleted:
				t.Fatalf("early delete %v", err)
			default:
			}
			return n.restarting.Load()
		})
	}
	release()
	complete()
	if !parkSecond {
		check(<-first)
	}
	check(<-second)
	select {
	case next := <-dequeued:
		if next != id {
			t.Fatalf("wrong dequeue %s", next)
		}
	default:
		t.Fatal("missing immediate dequeue")
	}
	want := []string{"settlement returned", "submission entered", "submission returned"}
	if proceeds {
		if len(eng.execReportCalls) != 1 || eng.execReportCalls[0].FillQuantity != "1" {
			t.Fatalf("expected one-unit cover: %+v", eng.execReportCalls)
		}
		b := storetest.CheckProceeds(t, r, order.Account, []domain.ShortProceeds{{Currency: "EUR", Amount: "2"}, {Currency: "USD", Amount: "4.5"}})
		if b.Available != "-1" || b.Incoming != "0" {
			t.Fatalf("covered position %+v", b)
		}
		want = []string{"settlement returned", "adjustment entered"}
	}
	if rebuild {
		check(<-deleted)
		if probe.builds != 1 {
			t.Fatalf("rebuild count %d", probe.builds)
		}
		want = append(want, "group")
	}
	if !reflect.DeepEqual(r.events, want) {
		t.Fatalf("lane events %v want %v", r.events, want)
	}
}

func TestOpeningLeavesSameAssetBaseQuantity(t *testing.T) {
	result, err := orderAcceptedSettlement("acc-1", domain.Order{BaseAsset: "USD", QuoteAsset: "USD", Side: domain.OrderSideSell}, engine.OrderResult{Outcomes: []engine.BalanceOutcome{{Asset: "USD", BaseQuantity: "2", Outcome: domain.AdjustmentOutcomeAccepted{HeldDelta: "8", HeldResult: "12"}}}}, testCaller)
	if err != nil || result.Leaves != "2" || result.ReservedQuantity != "2" {
		t.Fatalf("settlement: %+v, %v", result, err)
	}
}
