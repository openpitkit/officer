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
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/reject"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

// --- trading ----------------------------------------------------------------

func recordOrderSubmissionWithAttestation(
	ctx context.Context,
	journal store.TradingJournal,
	o domain.Order,
	submitted domain.OrderEvent,
	apply func(domain.Order) (domain.OrderSettlement, error),
	attest store.EventAttestor,
) (domain.Order, error) {
	if attest == nil {
		return journal.RecordOrderSubmission(ctx, o, submitted, apply)
	}
	return journal.RecordOrderSubmissionWithAttestation(
		ctx, o, submitted, apply, attest,
	)
}

func recordOrderSettlementWithAttestation(
	ctx context.Context,
	journal store.TradingJournal,
	st domain.OrderSettlement,
	attest store.EventAttestor,
) (domain.ExternalID, error) {
	if attest == nil {
		return journal.RecordOrderSettlement(ctx, st)
	}
	return journal.RecordOrderSettlementWithAttestation(ctx, st, attest)
}

var errOrderSubmissionChainAborted = errors.New(
	"order submission chain aborted",
)

type orderSubmissionCompletion struct {
	order domain.Order
	err   error
}

// orderSubmissionBridge keeps RecordOrderSubmission's transaction open while
// the SDK chain runs. The store callback publishes the assigned draft and then
// waits for the settlement produced by the chain hook.
type orderSubmissionBridge struct {
	settlement           chan domain.OrderSettlement
	abort                chan struct{}
	done                 chan orderSubmissionCompletion
	completed            bool
	persistenceCompleted bool
	// accountBlocked is the order account's block state when the chain began,
	// read before the submission transaction opens; preTradeLatchedBlocks reads
	// it. A drop-copy submission does not read it.
	accountBlocked  bool
	accountIdentity domain.EngineAccountID
}

// readOrderAccount returns the order's account.
// A missing account returns domain.ErrNotFound.
func readOrderAccount(
	ctx context.Context, realm store.RealmStore, code domain.AccountID,
) (domain.Account, error) {
	account, ok, err := realm.GetAccount(ctx, code)
	if err != nil {
		return domain.Account{}, fmt.Errorf("read account block state: %w", err)
	}
	if !ok {
		return domain.Account{}, fmt.Errorf("read account block state: account %q: %w", code, domain.ErrNotFound)
	}
	return account, account.RequireActive()
}

func beginOrderSubmission(
	ctx context.Context,
	realm store.RealmStore,
	draft domain.Order,
	submitted domain.OrderEvent,
	attest store.EventAttestor,
	authorize OrderAuthorizer,
	mode string,
	caller domain.Caller,
) (*orderSubmissionBridge, domain.Order, error) {
	started := make(chan domain.Order, 1)
	bridge := &orderSubmissionBridge{
		settlement: make(chan domain.OrderSettlement, 1),
		abort:      make(chan struct{}),
		done:       make(chan orderSubmissionCompletion, 1),
	}
	// Read before opening the submission transaction below: the store holds
	// one connection, so this read cannot wait until that transaction is open.
	account, err := readOrderAccount(ctx, realm, draft.Account)
	if err != nil {
		return nil, domain.Order{}, err
	}
	bridge.accountBlocked, bridge.accountIdentity = account.Blocked, account.EngineAccountID
	var concrete domain.Order
	if authorize != nil && attest != nil {
		sign := attest
		attest = func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
			if err := authorize(ctx, domain.AttestationRequestSubmit, mode, bridge.accountIdentity, concrete, caller); err != nil {
				return domain.EventAttestation{}, false, err
			}
			return sign(ctx, event)
		}
	}
	go func() {
		order, err := recordOrderSubmissionWithAttestation(
			ctx,
			realm,
			draft,
			submitted,
			func(persisted domain.Order) (domain.OrderSettlement, error) {
				concrete = persisted
				if authorize != nil {
					if err := authorize(ctx, domain.AttestationRequestSubmit, mode, bridge.accountIdentity, persisted, caller); err != nil {
						return domain.OrderSettlement{}, err
					}
				}
				started <- persisted
				select {
				case settlement := <-bridge.settlement:
					return settlement, nil
				case <-bridge.abort:
					return domain.OrderSettlement{},
						errOrderSubmissionChainAborted
				}
			},
			attest,
		)
		bridge.done <- orderSubmissionCompletion{order: order, err: err}
	}()

	select {
	case order := <-started:
		return bridge, order, nil
	case completion := <-bridge.done:
		if completion.err == nil {
			completion.err = errors.New(
				"store: order submission apply callback was not called",
			)
		}
		return nil, domain.Order{}, completion.err
	}
}

func (b *orderSubmissionBridge) complete(
	settlement domain.OrderSettlement,
) (domain.Order, error) {
	if b == nil {
		return domain.Order{}, errors.New(
			"store: order submission transaction is unavailable",
		)
	}
	if b.completed {
		return domain.Order{}, errors.New(
			"store: order submission transaction already completed",
		)
	}
	b.completed = true
	b.settlement <- settlement
	completion := <-b.done
	if completion.err == nil {
		b.persistenceCompleted = true
	}
	return completion.order, completion.err
}

func (b *orderSubmissionBridge) abortAndWait() {
	if b == nil || b.completed {
		return
	}
	b.completed = true
	close(b.abort)
	<-b.done
}

func validatePersistedOrderChainInput(
	draft domain.Order, persisted domain.Order,
) error {
	var field string
	switch {
	case persisted.Account != draft.Account:
		field = "account"
	case persisted.BaseAsset != draft.BaseAsset:
		field = "base asset"
	case persisted.QuoteAsset != draft.QuoteAsset:
		field = "quote asset"
	case persisted.Side != draft.Side:
		field = "side"
	case persisted.AmountKind != draft.AmountKind:
		field = "amount kind"
	case persisted.AmountValue != draft.AmountValue:
		field = "amount value"
	case persisted.Price != draft.Price:
		field = "price"
	case persisted.ReservedQuantity != draft.ReservedQuantity:
		field = "reserved quantity"
	case !bytes.Equal(persisted.Lock, draft.Lock):
		field = "lock"
	case persisted.DropCopy != draft.DropCopy:
		field = "drop-copy mode"
	default:
		return nil
	}
	return domain.Internal(fmt.Errorf(
		"store: persisted order %s does not match chain input for order %s",
		field, persisted.ExternalID,
	))
}

type submitOrderChainState struct {
	ctx        context.Context
	bridge     *orderSubmissionBridge
	order      domain.Order
	result     engine.OrderResult
	settlement domain.OrderSettlement
	attest     store.EventAttestor
	err        error
}

type submitImmediateChainState struct {
	ctx                 context.Context
	bridge              *orderSubmissionBridge
	order               domain.Order
	result              engine.ImmediateResult
	reservationFields   []domain.AuditDetailField
	preparation         engine.ImmediatePreparation
	attest              store.EventAttestor
	err                 error
	preTradeFinalized   bool
	reportSettled       bool
	heldSettlement      domain.OrderSettlement
	heldReviewCompleted bool
}

func (s *submitImmediateChainState) acceptImmediate(preparation engine.ImmediatePreparation) (asyncengine.Decision, error) {
	s.reservationFields, _, s.err = reportReservation(preparation.ExecutionReport, &s.order, true)
	if s.err != nil {
		return asyncengine.DecisionRollback, s.err
	}
	s.preparation = preparation
	return asyncengine.DecisionCommit, nil
}

// SubmitOrder runs pre-trade and caller persistence in one account chain and
// one store transaction. On accept it records pre_trade_accepted and committed,
// persists the lock, engine opening leaves, balance outcomes, and committed
// status; on reject it records pre_trade_rejected and rejected status. On
// review it commits the reservation when held, leaving the funds held while
// awaiting review; otherwise it rolls the reservation back. It records
// pre_trade_review with awaiting_review status, audits the decision, and
// returns the recorded review marks. missing decides whether
// an order for an account Officer does not know yet registers that account or
// is rejected.
func (n *localNode) SubmitOrder(
	ctx context.Context, _ MutationKey, o domain.Order, missing domain.MissingAccountPolicy,
	caller domain.Caller, destination *domain.TradingDestination,
) (OrderOutcome, error) {
	var factory OrderAttestor
	if !o.DropCopy {
		var err error
		factory, err = n.prepareAttestation(ctx, OrderOperation{
			RequestType: domain.AttestationRequestSubmit, Mode: domain.SubmitModeHold, Caller: caller, Order: o.ExternalID,
		})
		if err != nil {
			return OrderOutcome{}, err
		}
	}
	var recorded *domain.OrderEvent
	attest := factory.captureEvent(domain.AttestationRequestSubmit, &recorded)
	order, decision, err := n.submitOrder(ctx, o, missing, caller, destination, attest.hold())
	if err != nil {
		return OrderOutcome{}, err
	}
	return OrderOutcome{Order: order, AttestedEvent: recorded, Verdict: decision.Verdict,
		Rejects: decision.Rejects, Reviews: decision.Reviews}, nil
}

func (n *localNode) submitOrder(
	ctx context.Context,
	o domain.Order,
	missing domain.MissingAccountPolicy,
	caller domain.Caller,
	destination *domain.TradingDestination,
	attestFor func(domain.Order, engine.OrderResult) store.EventAttestor,
) (resultOrder domain.Order, resultDecision engine.OrderResult, resultErr error) {
	ctx, finish := PostCommitNotifications(ctx)
	defer n.finishSubmitReviewNotifications(ctx, finish, &resultOrder, &resultDecision.Reviews, caller, &resultErr)
	if err := n.authorizeOrder(ctx, domain.AttestationRequestSubmit, domain.SubmitModeHold, o, caller); err != nil {
		return domain.Order{}, engine.OrderResult{}, err
	}
	if err := o.ValidateDecimalTexts(); err != nil {
		return domain.Order{}, engine.OrderResult{}, err
	}
	// Resolve the account and register both order assets before the chain source
	// is converted to its stable SDK identifiers.
	if err := n.ensureAccountAndAssetsRegisteredExclusive(
		ctx, o.Account, missing, "submit order", caller,
		o.BaseAsset, o.QuoteAsset,
	); err != nil {
		return domain.Order{}, engine.OrderResult{}, err
	}
	eng, done, err := n.beginLane()
	if err != nil {
		return domain.Order{}, engine.OrderResult{}, err
	}
	defer done()

	if err := n.rejectArchivedAccount(ctx, o.Account); err != nil {
		return domain.Order{}, engine.OrderResult{}, err
	}
	draft := submittedOrderDraft(o, caller)
	source, err := eng.OrderModel(draft, engine.ReviewFlags{})
	if err != nil {
		return domain.Order{}, engine.OrderResult{},
			fmt.Errorf("submit order: %w", err)
	}
	state := &submitOrderChainState{ctx: ctx}
	var attestSubmitted store.EventAttestor
	if attestFor != nil {
		attestSubmitted = func(
			ctx context.Context, event domain.OrderEvent,
		) (domain.EventAttestation, bool, error) {
			if state.attest == nil {
				return domain.EventAttestation{}, false, nil
			}
			return state.attest(ctx, event)
		}
	}
	submitted := submittedOrderEvent(caller)

	begin := func(context.Context) (*submitOrderChainState, error) {
		if ctxErr := state.ctx.Err(); ctxErr != nil {
			state.err = fmt.Errorf(
				"engine: submit order cancelled: %w", ctxErr,
			)
			return nil, state.err
		}
		state.ctx = context.WithoutCancel(state.ctx)
		duplicates, checkErr := n.duplicateOrderRejects(state.ctx, draft)
		if checkErr != nil {
			state.err = checkErr
			return nil, checkErr
		}
		bridge, persisted, beginErr := beginOrderSubmission(
			state.ctx, n.realm, draft, submitted, attestSubmitted, n.orderAuthorizer,
			domain.SubmitModeHold, caller,
		)
		if beginErr != nil {
			state.err = beginErr
			return nil, beginErr
		}
		if validateErr := validatePersistedOrderChainInput(
			draft, persisted,
		); validateErr != nil {
			bridge.abortAndWait()
			state.err = fmt.Errorf("submit order: %w", validateErr)
			return nil, state.err
		}
		state.bridge = bridge
		state.order = persisted
		if len(duplicates) != 0 {
			state.result = engine.OrderResult{Verdict: domain.VerdictReject, Rejects: duplicates}
			if attestFor != nil {
				state.attest = attestFor(state.order, state.result)
			}
			state.order, state.err = n.recordDuplicateOrder(state.ctx, bridge, persisted, duplicates, caller)
			return nil, state.err
		}
		return state, nil
	}
	builder := asyncengine.Chain(source, begin)
	recordRejection := func(state *submitOrderChainState, result engine.OrderResult) error {
		state.result = result
		if len(state.result.Rejects) == 0 {
			state.err = fmt.Errorf("submit order: engine rejection has no reject reason")
			return state.err
		}
		state.result.Blocks = preTradeLatchedBlocks(
			state.order, state.bridge.accountBlocked, state.result.Rejects,
		)
		if attestFor != nil {
			state.attest = attestFor(state.order, state.result)
		}
		settlement := orderRejectedSettlement(
			o.Account, state.order, state.result.Rejects, state.result.Blocks,
			caller,
		)
		persisted, persistErr := state.bridge.complete(settlement)
		if persistErr != nil {
			state.err = n.fatalPostEnginePersistence(
				"record order submission", o.Account, persistErr,
			)
			return state.err
		}
		state.order = persisted
		state.err = n.auditSubmittedOrder(
			state.ctx, o.Account, state.order, state.result, caller,
			state.bridge.accountIdentity, submissionAuditAction(state.order),
		)
		return state.err
	}
	onRejected := func(
		chainCtx context.Context,
		state *submitOrderChainState,
		rejects []reject.Reject,
	) error {
		result, resultErr := eng.RejectedOrder(state.order, rejects)
		if resultErr != nil {
			state.err = fmt.Errorf("submit order: %w", resultErr)
			return state.err
		}
		return recordRejection(state, result)
	}
	if draft.DropCopy {
		builder.ApplyDropCopy(asyncengine.DropCopyHooks[*submitOrderChainState]{
			OnRejected: onRejected,
			OnApplied: func(
				_ context.Context,
				state *submitOrderChainState,
				operation asyncengine.DropCopyResult,
			) (asyncengine.Decision, error) {
				result, resultErr := eng.AppliedDropCopyOrder(
					state.order, operation,
				)
				if resultErr != nil {
					state.err = fmt.Errorf("submit order: %w", resultErr)
					return asyncengine.DecisionRollback, state.err
				}
				return n.materializeReservedOrder(
					o.Account, caller, attestFor, state, result,
				)
			},
		})
	} else {
		builder.ExecutePreTrade(asyncengine.PreTradeHooks[*submitOrderChainState]{
			OnRejected: onRejected,
			OnReserved: func(
				_ context.Context,
				state *submitOrderChainState,
				reservation asyncengine.OperationResult,
			) (asyncengine.Decision, error) {
				result, resultErr := eng.ReservedOrder(
					state.order, reservation,
				)
				if errors.Is(resultErr, engine.ErrZeroVolumeQuantity) {
					return asyncengine.DecisionRollback, recordRejection(state, engine.OrderResult{
						Verdict: domain.VerdictReject, Rejects: zeroQuantityRejection(),
					})
				}
				if resultErr != nil {
					state.err = fmt.Errorf("submit order: %w", resultErr)
					return asyncengine.DecisionRollback, state.err
				}
				switch result.Verdict {
				case domain.VerdictAccept:
				case domain.VerdictReview:
					state.result = result
					if result.Held {
						state.settlement, state.err = heldOrderReviewSettlement(
							state.order, result, domain.SubmitModeHold, destination, caller,
						)
						if state.err != nil {
							return asyncengine.DecisionRollback, state.err
						}
						if attestFor != nil {
							state.attest = attestFor(state.order, result)
						}
						return asyncengine.DecisionCommit, nil
					}
					if attestFor != nil {
						state.attest = attestFor(state.order, state.result)
					}
					state.order, state.err = n.completeOrderReview(
						state.ctx, state.bridge, state.order, result.Reviews,
						domain.SubmitModeHold, destination, caller, "record order submission",
					)
					return asyncengine.DecisionRollback, state.err
				case domain.VerdictReject:
					state.err = fmt.Errorf("submit order: unexpected reservation verdict %q", result.Verdict)
					return asyncengine.DecisionRollback, state.err
				default:
					state.err = fmt.Errorf("submit order: unknown reservation verdict %q", result.Verdict)
					return asyncengine.DecisionRollback, state.err
				}
				return n.materializeReservedOrder(
					o.Account, caller, attestFor, state, result,
				)
			},
		})
	}
	runner := builder.Then(func(
		_ context.Context, state *submitOrderChainState,
	) error {
		persisted, persistErr := state.bridge.complete(state.settlement)
		if persistErr != nil {
			state.err = n.fatalPostEnginePersistence(
				"record order submission", o.Account, persistErr,
			)
			return state.err
		}
		state.order = persisted
		return nil
	}).Then(func(
		_ context.Context, state *submitOrderChainState,
	) error {
		state.err = n.auditSubmittedOrder(
			state.ctx, o.Account, state.order, state.result, caller,
			state.bridge.accountIdentity, submissionAuditAction(state.order),
		)
		return state.err
	}).Finally(func(
		_ context.Context,
		state *submitOrderChainState,
		outcome asyncengine.ChainOutcome,
	) error {
		state.err = n.accountChainTerminalError(
			"submit order", o.Account, state.err,
			state.bridge.persistenceCompleted, state.bridge.persistenceCompleted, outcome,
		)
		state.bridge.abortAndWait()
		return nil
	})
	_, chainErr := runner.Run(ctx, eng.AsyncEngine()).Await(context.Background())
	if errors.Is(state.err, errDuplicateOrderRejected) && errors.Is(chainErr, errDuplicateOrderRejected) {
		return state.order, state.result, nil
	}
	if runErr := accountChainRunError(
		"submit order", state.err, chainErr,
	); runErr != nil {
		return domain.Order{}, engine.OrderResult{}, runErr
	}
	return state.order, state.result, nil
}

func (n *localNode) materializeReservedOrder(
	account domain.AccountID,
	caller domain.Caller,
	attestFor func(domain.Order, engine.OrderResult) store.EventAttestor,
	state *submitOrderChainState,
	result engine.OrderResult,
) (asyncengine.Decision, error) {
	state.result = result
	if attestFor != nil {
		state.attest = attestFor(state.order, state.result)
	}
	settlement, err := orderAcceptedSettlement(
		account, state.order, state.result, caller,
	)
	if err != nil {
		state.err = fmt.Errorf("submit order: materialize settlement: %w", err)
		return asyncengine.DecisionRollback, state.err
	}
	state.settlement = settlement
	return asyncengine.DecisionCommit, nil
}

func (n *localNode) auditSubmittedOrder(
	ctx context.Context,
	account domain.AccountID,
	order domain.Order,
	result engine.OrderResult,
	caller domain.Caller,
	identity domain.EngineAccountID,
	action domain.AuditAction,
) error {
	if err := n.mirrorEngineBlocksAudit(
		ctx, order.ExternalID, result.Blocks, identity,
	); err != nil {
		return n.fatalPostEnginePersistence(
			"audit pre-trade engine blocks", account, err,
		)
	}
	return n.auditOrderDecision(
		ctx, account, order, result.Verdict, result.Rejects, result.Reviews, caller, identity, action,
	)
}

func (n *localNode) auditOrderDecision(
	ctx context.Context,
	account domain.AccountID,
	order domain.Order,
	verdict domain.Verdict,
	rejects []domain.OrderReject,
	reviews []domain.ReviewMark,
	caller domain.Caller,
	identity domain.EngineAccountID,
	action domain.AuditAction,
) error {
	rejectCode := ""
	var detailCode domain.AuditDetailCode
	switch verdict {
	case domain.VerdictAccept:
		detailCode = domain.AuditDetailSubmitOrderCommitted
		if action == domain.AuditActionConfirmOrderReview {
			detailCode = domain.AuditDetailConfirmOrderReviewAccepted
		}
	case domain.VerdictReject:
		if len(rejects) == 0 {
			return n.fatalPostEnginePersistence(
				"audit submit order",
				account,
				fmt.Errorf("audit submit order: engine rejection has no reject reason"),
			)
		}
		rejectCode = rejects[0].Code
		detailCode = domain.AuditDetailSubmitOrderRejected
		if action == domain.AuditActionConfirmOrderReview {
			detailCode = domain.AuditDetailConfirmOrderReviewRejected
		}
	case domain.VerdictReview:
		if len(reviews) == 0 {
			return n.fatalPostEnginePersistence(
				"audit submit order", account,
				fmt.Errorf("audit submit order: engine review has no review mark"),
			)
		}
		rejectCode = reviews[0].Code
		detailCode = domain.AuditDetailSubmitOrderReview
	default:
		return n.fatalPostEnginePersistence(
			"audit submit order", account,
			fmt.Errorf("audit submit order: unknown verdict %q", verdict),
		)
	}
	if err := n.audit(ctx, caller, store.AuditEntry{
		Action: action, Account: account,
		AccountIdentity: identity,
		OrderID:         order.ExternalID.String(), Verdict: verdict, RejectCode: rejectCode,
		Detail: submitOrderDetail(order, detailCode),
	}); err != nil {
		return n.fatalPostEnginePersistence(
			"audit submit order",
			account,
			fmt.Errorf("audit submit order: %w", err),
		)
	}
	return nil
}

func submissionAuditAction(order domain.Order) domain.AuditAction {
	if order.DropCopy {
		return domain.AuditActionSubmitDropCopy
	}
	return domain.AuditActionSubmitOrder
}

func orderAcceptedSettlement(
	account domain.AccountID, order domain.Order, result engine.OrderResult, caller domain.Caller,
) (domain.OrderSettlement, error) {
	openingLeaves, err := openingLeavesFromOutcomes(order, result.Outcomes)
	if err != nil {
		return domain.OrderSettlement{}, err
	}
	return domain.OrderSettlement{
		Account:          account,
		Order:            order.ExternalID,
		OrderStatus:      domain.OrderStatusCommitted,
		Leaves:           openingLeaves,
		ReservedQuantity: openingLeaves,
		Balances:         balanceSettlementsFrom(result.Outcomes),
		Blocks:           result.Blocks,
		Events: []domain.OrderEvent{
			fillSettlementEvent(order.ExternalID, domain.OrderEventPreTradeAccepted, caller, domain.OrderEventPayload{}),
			fillSettlementEvent(order.ExternalID, domain.OrderEventCommitted, caller, domain.OrderEventPayload{}),
		},
		Lock:    result.Lock,
		SetLock: true,
	}, nil
}

// openingLeavesFromOutcomes returns the accepted engine's applied base-asset
// delta. An engine answer without one records zero.
func openingLeavesFromOutcomes(
	order domain.Order, outcomes []engine.BalanceOutcome,
) (string, error) {
	openingLeaves := ""
	for _, outcome := range outcomes {
		if outcome.Asset != order.BaseAsset {
			continue
		}
		var candidate string
		switch order.Side {
		case domain.OrderSideBuy:
			candidate = outcome.Outcome.IncomingDelta
		case domain.OrderSideSell:
			candidate = outcome.Outcome.HeldDelta
		default:
			return "", fmt.Errorf(
				"engine accepted order with unsupported side %q",
				order.Side,
			)
		}
		if order.BaseAsset == order.QuoteAsset {
			if outcome.BaseQuantity == "" {
				return "", fmt.Errorf("engine: missing same-asset reservation base quantity")
			}
			candidate = outcome.BaseQuantity
		}
		if candidate == "" {
			continue
		}
		if openingLeaves != "" {
			return "", fmt.Errorf(
				"engine accepted order with several base-asset deltas for asset %q",
				order.BaseAsset,
			)
		}
		openingLeaves = candidate
	}
	if openingLeaves == "" {
		return "0", nil
	}
	return openingLeaves, nil
}

// preTradeLatchedBlocks returns the account block the engine latched for a
// rejected pre-trade request, mirrored like a block a fill reports. The engine
// latches the first account-scope reject a policy run returns for a request
// whose account it found clear. For a blocked account it answers from its
// blocked set before any policy runs and latches nothing: with the account's
// own cause, which Officer already holds - its account row matches the
// engine's slot inside the account lane, where accountBlocked was read - or
// with an engine-named cause for an operator, group or engine-wide block. A
// latched cause carries account_blocked, an engine cause the engine's policy
// name; no policy run returns either. A drop-copy reject latches nothing.
//
// The block keeps the reject's code, while the engine's own latch carries
// account_blocked until the SDK latch keeps the reject's code as well: until
// then, later orders of the account are rejected with account_blocked before a
// restart and with the stored code after one, which re-applies this cause.
func preTradeLatchedBlocks(
	order domain.Order, accountBlocked bool, rejects []domain.OrderReject,
) []domain.AccountBlock {
	if order.DropCopy || accountBlocked {
		return nil
	}
	for _, r := range rejects {
		if r.Scope != "account" {
			continue
		}
		if r.Code == domain.RejectCodeAccountBlocked ||
			r.Policy == domain.EngineRejectPolicy {
			return nil
		}
		return []domain.AccountBlock{{
			Account: order.Account,
			Policy:  r.Policy,
			Code:    r.Code,
			Reason:  r.Reason,
			Details: r.Details,
		}}
	}
	return nil
}

func zeroQuantityRejection() []domain.OrderReject {
	return []domain.OrderReject{{
		Code: domain.RejectCodeInvalidFieldValue, Scope: "order",
		Reason: "The order volume rounds to zero quantity at the locked price.",
	}}
}

func orderRejectedSettlement(
	account domain.AccountID, order domain.Order, rejects []domain.OrderReject,
	blocks []domain.AccountBlock, caller domain.Caller,
) domain.OrderSettlement {
	return domain.OrderSettlement{
		Account:     account,
		Order:       order.ExternalID,
		OrderStatus: domain.OrderStatusRejected,
		// A pre-trade reject is the engine's answer that nothing was reserved,
		// recorded exactly as the accepted path records the engine's delta.
		// Leaving it empty would misrepresent that engine-authored zero as
		// unknown.
		Leaves:           "0",
		ReservedQuantity: "0",
		Blocks:           blocks,
		Events: []domain.OrderEvent{
			fillSettlementEvent(order.ExternalID, domain.OrderEventPreTradeRejected, caller, orderRejectedPayload(rejects)),
		},
	}
}

func orderRejectedPayload(rejects []domain.OrderReject) domain.OrderEventPayload {
	payload := domain.OrderEventPayload{Rejects: append([]domain.OrderReject(nil), rejects...)}
	if len(rejects) > 0 {
		r := rejects[0]
		payload.RejectCode = r.Code
		payload.RejectScope = r.Scope
		payload.RejectPolicy = r.Policy
		payload.RejectReason = r.Reason
		payload.RejectDetails = r.Details
	}
	return payload
}

func (n *localNode) completeOrderReview(
	ctx context.Context, bridge *orderSubmissionBridge, order domain.Order,
	reviews []domain.ReviewMark, mode string,
	destination *domain.TradingDestination, caller domain.Caller,
	operation string,
) (domain.Order, error) {
	if len(reviews) == 0 {
		return domain.Order{}, fmt.Errorf("%s: engine review has no review mark", operation)
	}
	persisted, err := bridge.complete(orderReviewSettlement(
		order.Account, order, mode, destination, caller,
	))
	if err != nil {
		return domain.Order{}, fmt.Errorf("%s: %w", operation, err)
	}
	return persisted, n.auditOrderDecision(
		ctx, order.Account, persisted, domain.VerdictReview, nil, reviews,
		caller, bridge.accountIdentity, submissionAuditAction(persisted),
	)
}

func orderReviewSettlement(
	account domain.AccountID, order domain.Order, mode string,
	destination *domain.TradingDestination, caller domain.Caller,
) domain.OrderSettlement {
	return domain.OrderSettlement{
		Account:          account,
		Order:            order.ExternalID,
		OrderStatus:      domain.OrderStatusAwaitingReview,
		Leaves:           "0",
		ReservedQuantity: "0",
		SetLock:          true,
		Review:           &domain.OrderReview{Mode: mode, Destination: destination},
		Events: []domain.OrderEvent{
			fillSettlementEvent(order.ExternalID, domain.OrderEventPreTradeReview, caller, domain.OrderEventPayload{}),
		},
	}
}

func heldOrderReviewSettlement(
	order domain.Order, result engine.OrderResult, mode string,
	destination *domain.TradingDestination, caller domain.Caller,
) (domain.OrderSettlement, error) {
	settlement, err := orderAcceptedSettlement(order.Account, order, result, caller)
	if err != nil {
		return domain.OrderSettlement{}, err
	}
	if err := validateHeldQuantity(settlement.Leaves); err != nil {
		return domain.OrderSettlement{}, err
	}
	settlement.OrderStatus = domain.OrderStatusAwaitingReview
	settlement.Review = &domain.OrderReview{Mode: mode, Destination: destination, Held: true}
	settlement.Events = []domain.OrderEvent{
		fillSettlementEvent(order.ExternalID, domain.OrderEventPreTradeReview, caller, domain.OrderEventPayload{}),
	}
	return settlement, nil
}

var errImmediateHeldReviewCompleted = errors.New("immediate held review completed")

// SubmitImmediate records the order, runs the engine pre-trade and, on accept,
// commits and settles the fill in the same engine call at the request trade
// price so the held amount nets to zero, then persists the filled lifecycle. On
// reject the order is recorded rejected; on review it commits the reservation
// when held and waits with the funds held, otherwise it rolls back and waits
// without a hold.
// missing is handled as in SubmitOrder. The backend audits the issued approval.
func (n *localNode) SubmitImmediate(
	ctx context.Context, _ MutationKey, o domain.Order, missing domain.MissingAccountPolicy,
	caller domain.Caller, destination *domain.TradingDestination,
) (OrderOutcome, engine.ImmediateResult, error) {
	var factory OrderAttestor
	if !o.DropCopy {
		var err error
		factory, err = n.prepareAttestation(ctx, OrderOperation{
			RequestType: domain.AttestationRequestSubmit, Mode: domain.SubmitModeImmediate, Caller: caller, Order: o.ExternalID,
		})
		if err != nil {
			return OrderOutcome{}, engine.ImmediateResult{}, err
		}
	}
	var recorded *domain.OrderEvent
	attest := factory.captureEvent(domain.AttestationRequestSubmit, &recorded)
	order, decision, err := n.submitImmediate(ctx, o, missing, caller, destination, attest.immediate())
	if err != nil {
		return OrderOutcome{}, engine.ImmediateResult{}, err
	}
	return OrderOutcome{Order: order, AttestedEvent: recorded, Verdict: decision.Verdict,
		Rejects: decision.Rejects, Reviews: decision.Reviews}, decision, nil
}

func (n *localNode) submitImmediate(
	ctx context.Context,
	o domain.Order,
	missing domain.MissingAccountPolicy,
	caller domain.Caller,
	destination *domain.TradingDestination,
	attestFor func(domain.Order, engine.ImmediateResult) store.EventAttestor,
) (resultOrder domain.Order, resultDecision engine.ImmediateResult, resultErr error) {
	ctx, finish := PostCommitNotifications(ctx)
	defer n.finishSubmitReviewNotifications(ctx, finish, &resultOrder, &resultDecision.Reviews, caller, &resultErr)
	// An immediate fill is booked at the order's own price, so an order without
	// one is refused before anything is written or reserved.
	if o.Price == "" {
		return domain.Order{}, engine.ImmediateResult{},
			domain.NewValidationError("/price", "required",
				"submit immediate: price is required because an immediate "+
					"order settles at its own price and a market order has none")
	}
	if err := n.authorizeOrder(ctx, domain.AttestationRequestSubmit, domain.SubmitModeImmediate, o, caller); err != nil {
		return domain.Order{}, engine.ImmediateResult{}, err
	}
	if err := o.ValidateDecimalTexts(); err != nil {
		return domain.Order{}, engine.ImmediateResult{}, err
	}
	// Resolve the account and register both order assets before converting the
	// chain source (see SubmitOrder).
	if err := n.ensureAccountAndAssetsRegisteredExclusive(
		ctx, o.Account, missing, "submit immediate", caller,
		o.BaseAsset, o.QuoteAsset,
	); err != nil {
		return domain.Order{}, engine.ImmediateResult{}, err
	}
	eng, done, err := n.beginLane()
	if err != nil {
		return domain.Order{}, engine.ImmediateResult{}, err
	}
	defer done()

	if err := n.rejectArchivedAccount(ctx, o.Account); err != nil {
		return domain.Order{}, engine.ImmediateResult{}, err
	}
	draft := submittedOrderDraft(o, caller)
	source, err := eng.OrderModel(draft, engine.ReviewFlags{})
	if err != nil {
		return domain.Order{}, engine.ImmediateResult{},
			fmt.Errorf("submit immediate: %w", err)
	}
	state := &submitImmediateChainState{ctx: ctx}
	var attestSubmitted store.EventAttestor
	if attestFor != nil {
		attestSubmitted = func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
			if state.attest == nil {
				return domain.EventAttestation{}, false, nil
			}
			return state.attest(ctx, event)
		}
	}
	submitted := submittedOrderEvent(caller)

	begin := func(context.Context) (*submitImmediateChainState, error) {
		if ctxErr := state.ctx.Err(); ctxErr != nil {
			state.err = fmt.Errorf(
				"engine: submit immediate cancelled: %w", ctxErr,
			)
			return nil, state.err
		}
		state.ctx = context.WithoutCancel(state.ctx)
		duplicates, checkErr := n.duplicateOrderRejects(state.ctx, draft)
		if checkErr != nil {
			state.err = checkErr
			return nil, checkErr
		}
		bridge, persisted, beginErr := beginOrderSubmission(
			state.ctx, n.realm, draft, submitted, attestSubmitted, n.orderAuthorizer,
			domain.SubmitModeImmediate, caller,
		)
		if beginErr != nil {
			state.err = beginErr
			return nil, beginErr
		}
		if validateErr := validatePersistedOrderChainInput(
			draft, persisted,
		); validateErr != nil {
			bridge.abortAndWait()
			state.err = fmt.Errorf("submit immediate: %w", validateErr)
			return nil, state.err
		}
		if validateErr := validateImmediateOrder(persisted, false); validateErr != nil {
			bridge.abortAndWait()
			state.err = fmt.Errorf("submit immediate: %w", validateErr)
			return nil, state.err
		}
		state.bridge = bridge
		state.order = persisted
		if len(duplicates) != 0 {
			state.result = engine.ImmediateResult{Verdict: domain.VerdictReject, Rejects: duplicates}
			if attestFor != nil {
				state.attest = attestFor(state.order, state.result)
			}
			state.order, state.err = n.recordDuplicateOrder(state.ctx, bridge, persisted, duplicates, caller)
			return nil, state.err
		}
		return state, nil
	}
	builder := asyncengine.Chain(source, begin)
	recordRejection := func(state *submitImmediateChainState, result engine.ImmediateResult) error {
		state.result = result
		if len(state.result.Rejects) == 0 {
			state.err = fmt.Errorf(
				"submit immediate: engine rejection has no reject reason",
			)
			return state.err
		}
		state.result.Blocks = preTradeLatchedBlocks(
			state.order, state.bridge.accountBlocked, state.result.Rejects,
		)
		if attestFor != nil {
			state.attest = attestFor(state.order, state.result)
		}
		settlement := orderRejectedSettlement(
			o.Account, state.order, state.result.Rejects, state.result.Blocks,
			caller,
		)
		persisted, persistErr := state.bridge.complete(settlement)
		if persistErr != nil {
			state.err = n.fatalPostEnginePersistence(
				"record immediate submission", o.Account, persistErr,
			)
			return state.err
		}
		state.order = persisted
		if err := n.mirrorEngineBlocksAudit(
			state.ctx, state.order.ExternalID, state.result.Blocks, state.bridge.accountIdentity,
		); err != nil {
			state.err = n.fatalPostEnginePersistence(
				"audit immediate engine blocks", o.Account, err,
			)
			return state.err
		}
		state.err = n.auditOrderDecision(
			state.ctx, o.Account, state.order, state.result.Verdict,
			state.result.Rejects, state.result.Reviews, caller,
			state.bridge.accountIdentity, submissionAuditAction(state.order),
		)
		return state.err
	}
	onRejected := func(
		_ context.Context,
		state *submitImmediateChainState,
		rejects []reject.Reject,
	) error {
		result, resultErr := eng.RejectedImmediate(state.order, rejects)
		if resultErr != nil {
			state.err = fmt.Errorf("submit immediate: %w", resultErr)
			return state.err
		}
		return recordRejection(state, result)
	}
	if draft.DropCopy {
		builder.ApplyDropCopy(
			asyncengine.DropCopyHooks[*submitImmediateChainState]{
				OnRejected: onRejected,
				OnApplied: func(
					_ context.Context,
					state *submitImmediateChainState,
					operation asyncengine.DropCopyResult,
				) (asyncengine.Decision, error) {
					preparation, prepareErr := eng.PrepareImmediateDropCopy(
						state.order, operation,
					)
					if prepareErr != nil {
						state.err = fmt.Errorf(
							"submit immediate: %w", prepareErr,
						)
						return asyncengine.DecisionRollback, state.err
					}
					return state.acceptImmediate(preparation)
				},
			},
		)
	} else {
		builder.ExecutePreTrade(
			asyncengine.PreTradeHooks[*submitImmediateChainState]{
				OnRejected: onRejected,
				OnReserved: func(
					_ context.Context,
					state *submitImmediateChainState,
					reservation asyncengine.OperationResult,
				) (asyncengine.Decision, error) {
					preparation, prepareErr := eng.PrepareImmediateReservation(
						state.order, reservation,
					)
					if errors.Is(prepareErr, engine.ErrZeroVolumeQuantity) {
						return asyncengine.DecisionRollback, recordRejection(state, engine.ImmediateResult{
							Verdict: domain.VerdictReject, Rejects: zeroQuantityRejection(),
						})
					}
					if prepareErr != nil {
						state.err = fmt.Errorf(
							"submit immediate: %w", prepareErr,
						)
						return asyncengine.DecisionRollback, state.err
					}
					switch preparation.Verdict {
					case domain.VerdictAccept:
						return state.acceptImmediate(preparation)
					case domain.VerdictReview:
						state.result = engine.ImmediateResult{
							Verdict: preparation.Verdict, Reviews: preparation.Reviews,
						}
						if preparation.Held {
							state.result.Lock = preparation.Lock
							state.result.SettlementLockPrice = preparation.SettlementLockPrice
							state.preparation = preparation
							state.heldSettlement, state.err = heldOrderReviewSettlement(
								state.order, engine.OrderResult{
									Outcomes: preparation.Outcomes, Lock: preparation.Lock,
									Blocks: preparation.Blocks,
								}, domain.SubmitModeImmediate, destination, caller,
							)
							if state.err != nil {
								return asyncengine.DecisionRollback, state.err
							}
							return asyncengine.DecisionCommit, nil
						}
						if attestFor != nil {
							state.attest = attestFor(state.order, state.result)
						}
						state.order, state.err = n.completeOrderReview(
							state.ctx, state.bridge, state.order, state.result.Reviews,
							domain.SubmitModeImmediate, destination, caller, "record immediate submission",
						)
						return asyncengine.DecisionRollback, state.err
					case domain.VerdictReject:
						state.err = fmt.Errorf("submit immediate: unexpected reservation verdict %q", preparation.Verdict)
						return asyncengine.DecisionRollback, state.err
					default:
						state.err = fmt.Errorf("submit immediate: unknown reservation verdict %q", preparation.Verdict)
						return asyncengine.DecisionRollback, state.err
					}
				},
			},
		)
	}
	builder.Then(func(
		_ context.Context, state *submitImmediateChainState,
	) error {
		state.preTradeFinalized = true
		if state.preparation.Held {
			if attestFor != nil {
				state.attest = attestFor(state.order, state.result)
			}
			state.order, state.err = state.bridge.complete(state.heldSettlement)
			if state.err != nil {
				state.err = n.fatalPostEnginePersistence("record immediate submission", o.Account, state.err)
				return state.err
			}
			state.err = n.auditSubmittedOrder(state.ctx, o.Account, state.order, engine.OrderResult{
				Verdict: state.result.Verdict, Reviews: state.result.Reviews, Blocks: state.preparation.Blocks,
			}, caller, state.bridge.accountIdentity, submissionAuditAction(state.order))
			if state.err != nil {
				return state.err
			}
			state.heldReviewCompleted = true
			return errImmediateHeldReviewCompleted
		}
		return nil
	})
	builder.ApplyExecutionReport(
		asyncengine.ExecutionReportHooks[*submitImmediateChainState]{
			Report: func(
				_ context.Context, state *submitImmediateChainState,
			) (model.ExecutionReport, error) {
				return state.preparation.ExecutionReport, nil
			},
			OnSettled: func(
				_ context.Context,
				state *submitImmediateChainState,
				postTrade pretrade.PostTradeResult,
			) error {
				result, settleErr := eng.SettleImmediate(
					state.order, state.preparation, postTrade,
				)
				if settleErr != nil {
					state.err = settleErr
					return settleErr
				}
				state.result = result
				state.reportSettled = true
				if attestFor != nil {
					state.attest = attestFor(state.order, state.result)
				}
				return nil
			},
		},
	)
	runner := builder.Then(func(
		_ context.Context, state *submitImmediateChainState,
	) error {
		settlement, settlementErr := immediateAcceptedSettlement(
			o.Account, state.order, state.result, caller,
		)
		if settlementErr != nil {
			state.err = n.fatalPostEnginePersistence(
				"record immediate submission", o.Account, settlementErr,
			)
			return state.err
		}
		persisted, persistErr := state.bridge.complete(settlement)
		if persistErr != nil {
			state.err = n.fatalPostEnginePersistence(
				"record immediate submission", o.Account, persistErr,
			)
			return state.err
		}
		state.order = persisted
		return nil
	}).Then(func(
		_ context.Context, state *submitImmediateChainState,
	) error {
		state.err = n.auditImmediateSubmission(
			state.ctx, o.Account, state.order, state.result, state.reservationFields, caller,
			state.bridge.accountIdentity, submissionAuditAction(state.order),
		)
		return state.err
	}).Finally(func(
		_ context.Context,
		state *submitImmediateChainState,
		outcome asyncengine.ChainOutcome,
	) error {
		if !state.heldReviewCompleted && !state.preparation.Held && state.preTradeFinalized &&
			!state.reportSettled && outcome.Err != nil {
			outcome.Err = immediateReconciliationError(
				state.order,
				state.preparation.ReconciliationState,
				"the execution report failed and the fill is unsettled",
				chainRootCause(outcome.Err),
			)
		}
		if !state.heldReviewCompleted {
			state.err = n.accountChainTerminalError(
				"submit immediate", o.Account, state.err,
				state.preTradeFinalized || state.bridge.persistenceCompleted, state.bridge.persistenceCompleted, outcome,
			)
		}
		state.bridge.abortAndWait()
		return nil
	})
	_, chainErr := runner.Run(ctx, eng.AsyncEngine()).Await(context.Background())
	if errors.Is(state.err, errDuplicateOrderRejected) && errors.Is(chainErr, errDuplicateOrderRejected) {
		return state.order, state.result, nil
	}
	if state.heldReviewCompleted && errors.Is(chainErr, errImmediateHeldReviewCompleted) {
		return state.order, state.result, nil
	}
	if runErr := accountChainRunError(
		"submit immediate", state.err, chainErr,
	); runErr != nil {
		return domain.Order{}, engine.ImmediateResult{}, runErr
	}
	return state.order, state.result, nil
}

func (n *localNode) auditImmediateSubmission(
	ctx context.Context,
	account domain.AccountID,
	order domain.Order,
	result engine.ImmediateResult,
	fields []domain.AuditDetailField,
	caller domain.Caller,
	identity domain.EngineAccountID,
	action domain.AuditAction,
) error {
	if err := n.mirrorEngineBlocksAudit(
		ctx, order.ExternalID, result.Blocks, identity,
	); err != nil {
		return n.fatalPostEnginePersistence(
			"audit immediate engine blocks", account, err,
		)
	}
	if result.ExecutionReport == nil {
		return n.fatalPostEnginePersistence(
			"audit immediate execution report",
			account,
			fmt.Errorf("immediate execution report missing"),
		)
	}
	reported := executionReportInputFromRequest(*result.ExecutionReport)
	if err := n.audit(ctx, caller, store.AuditEntry{
		Action:          domain.AuditActionExecutionReport,
		Account:         account,
		AccountIdentity: identity,
		Detail: executionReportDetail(
			reported,
			domain.OrderStatusFilled,
			len(result.Blocks), fields...,
		),
	}); err != nil {
		return n.fatalPostEnginePersistence(
			"audit immediate execution report",
			account,
			fmt.Errorf("audit immediate execution report: %w", err),
		)
	}
	if action == domain.AuditActionForceOrderReview {
		if err := n.audit(ctx, caller, reviewActionAudit(order, identity, action,
			domain.AuditDetailForceOrderReview)); err != nil {
			return n.fatalPostEnginePersistence("audit force immediate review", account, err)
		}
		return nil
	}
	return n.auditOrderDecision(
		ctx, account, order, result.Verdict, result.Rejects, result.Reviews, caller, identity, action,
	)
}

// immediateReconciliationError reports state the engine already applied and the
// caller must reconcile by hand. The cause is rendered, not wrapped: causes
// carrying domain.ErrInvalid would answer 400 "fix your input and retry", which
// contradicts the message and hides an internal failure.
func immediateReconciliationError(
	o domain.Order, state string, action string, err error,
) error {
	orderID := o.ExternalID.String()
	if o.ExternalID.IsZero() {
		orderID = "<unassigned>"
	}
	return fmt.Errorf(
		"engine: %s for order %s (account %s), but %s; engine state needs "+
			"manual reconciliation - do not retry blindly: %v",
		state, orderID, o.Account, action, err,
	)
}

func chainRootCause(err error) error {
	if err == nil {
		return nil
	}
	if err == asyncengine.ErrChainRetryUnsafe {
		return nil
	}
	type joined interface {
		Unwrap() []error
	}
	if unwrapped, ok := err.(joined); ok {
		causes := make([]error, 0, len(unwrapped.Unwrap()))
		for _, child := range unwrapped.Unwrap() {
			if cause := chainRootCause(child); cause != nil {
				causes = append(causes, cause)
			}
		}
		return errors.Join(causes...)
	}
	if unwrapped := errors.Unwrap(err); unwrapped != nil &&
		strings.HasPrefix(err.Error(), "async chain ") {
		return chainRootCause(unwrapped)
	}
	return err
}

// ConfirmOrder records a history-only confirmation for an untouched workflow
// order. It never calls the engine or changes the order, lock, or balances.
func (n *localNode) ConfirmOrder(
	ctx context.Context, _ MutationKey, order domain.ExternalID, caller domain.Caller,
) (OrderOutcome, error) {
	var recorded *domain.OrderEvent
	attest, err := n.storedAttestor(ctx, OrderOperation{
		RequestType: domain.AttestationRequestConfirm, Caller: caller, Order: order,
	}, &recorded)
	if err != nil {
		return OrderOutcome{}, err
	}
	stored, err := n.confirmOrder(ctx, order, caller, attest, &recorded)
	if err != nil {
		return OrderOutcome{}, err
	}
	return OrderOutcome{Order: stored, AttestedEvent: recorded}, err
}

func (n *localNode) confirmOrder(
	ctx context.Context,
	order domain.ExternalID,
	caller domain.Caller,
	attest store.EventAttestor,
	recorded **domain.OrderEvent,
) (domain.Order, error) {
	route, err := n.routeOrder(ctx, order, domain.AttestationRequestConfirm, caller)
	if err != nil {
		return domain.Order{}, fmt.Errorf("get order: %w", err)
	}
	eng, done, err := n.beginLane()
	if err != nil {
		return domain.Order{}, err
	}
	defer done()

	type confirmationChainState struct {
		ctx       context.Context
		account   domain.Account
		confirmed domain.Order
		err       error
	}
	account, found, err := n.realm.GetAccount(ctx, route.Account)
	if err != nil {
		return domain.Order{}, fmt.Errorf("read account for confirmation: %w", err)
	}
	if !found {
		return domain.Order{}, fmt.Errorf(
			"account %q: %w", route.Account, domain.ErrNotFound,
		)
	}
	source, err := eng.AccountID(route.Account)
	if err != nil {
		return domain.Order{}, err
	}
	if err := validateAccountAdministrativeSource(account, source); err != nil {
		return domain.Order{}, err
	}
	state := &confirmationChainState{ctx: ctx, account: account}
	begin := func(context.Context) (*confirmationChainState, error) {
		if ctxErr := state.ctx.Err(); ctxErr != nil {
			state.err = ctxErr
			return nil, state.err
		}
		current, found, readErr := n.realm.GetAccount(
			state.ctx, state.account.Code,
		)
		if readErr != nil {
			state.err = fmt.Errorf("read account for confirmation: %w", readErr)
			return nil, state.err
		}
		if !found {
			state.err = fmt.Errorf(
				"account %q: %w", state.account.Code, domain.ErrNotFound,
			)
			return nil, state.err
		}
		if validateErr := validateAccountAdministrativeSource(
			current, source,
		); validateErr != nil {
			state.err = fmt.Errorf(
				"read account for confirmation: %w", validateErr,
			)
			return nil, state.err
		}
		return state, nil
	}
	builder := asyncengine.Chain(source, begin)
	runner := builder.Then(func(
		_ context.Context, state *confirmationChainState,
	) error {
		if err := n.requireNoVenueOrder(state.ctx, order); err != nil {
			state.err = err
			return err
		}
		detail, err := n.realm.GetOrder(state.ctx, order)
		if err != nil {
			state.err = fmt.Errorf("get order: %w", err)
			return state.err
		}
		if detail.Order.Account != state.account.Code {
			state.err = fmt.Errorf(
				"order %q account changed from %q to %q",
				order,
				state.account.Code,
				detail.Order.Account,
			)
			return state.err
		}
		if err := domain.RequireOrderModifiable(
			detail.Order.Status, false,
		); err != nil {
			state.err = err
			return err
		}
		events := detail.Events
		if err := requireNoExecutionReportActivity(order, events); err != nil {
			state.err = err
			return err
		}
		for _, event := range events {
			if event.Type == domain.OrderEventConfirmed {
				if event.Attestation != nil {
					*recorded = &event
				}
				state.confirmed = detail.Order
				return nil
			}
		}
		if _, err := recordOrderSettlementWithAttestation(
			state.ctx,
			n.realm,
			domain.OrderSettlement{
				Account:     detail.Order.Account,
				Order:       order,
				OrderStatus: detail.Order.Status,
				AllowedFrom: []domain.OrderStatus{detail.Order.Status},
				Events: []domain.OrderEvent{{
					Order:     order,
					Type:      domain.OrderEventConfirmed,
					Source:    caller.Source,
					Principal: caller.Principal,
				}},
			},
			attest,
		); err != nil {
			state.err = fmt.Errorf("record order confirmation: %w", err)
			return state.err
		}
		state.confirmed = detail.Order
		return nil
	}).Finally(func(
		_ context.Context,
		state *confirmationChainState,
		outcome asyncengine.ChainOutcome,
	) error {
		_, state.err = runtimeChainTerminalError(state.err, false, outcome)
		return nil
	})
	_, chainErr := runner.Run(
		ctx, eng.AsyncEngine(),
	).Await(context.Background())
	if runErr := accountChainRunError(
		"confirm order", state.err, chainErr,
	); runErr != nil {
		return domain.Order{}, runErr
	}
	return state.confirmed, nil
}

// CancelOrder forwards a terminal execution report for an untouched workflow
// order with its stored lock. Caller leaves update history when supplied. For
// quantity orders, the SDK receives the stored base reserve. For volume
// orders, it receives the quote budget left after recorded trades, capped by
// the stored base reserve at the lock price.
func (n *localNode) CancelOrder(
	ctx context.Context, _ MutationKey,
	order domain.ExternalID,
	leavesQuantity, reason string,
	caller domain.Caller,
) (OrderOutcome, engine.ExecutionReportResult, error) {
	var recorded *domain.OrderEvent
	attest, err := n.storedAttestor(ctx, OrderOperation{
		RequestType: domain.AttestationRequestCancel, Caller: caller, Order: order, Reason: reason,
	}, &recorded)
	if err != nil {
		return OrderOutcome{}, engine.ExecutionReportResult{}, err
	}
	stored, result, err := n.cancelOrder(ctx, order, leavesQuantity, caller, attest)
	if err != nil {
		return OrderOutcome{}, engine.ExecutionReportResult{}, err
	}
	return OrderOutcome{Order: stored, AttestedEvent: recorded}, result, err
}

func (n *localNode) cancelOrder(
	ctx context.Context,
	order domain.ExternalID,
	leavesQuantity string,
	caller domain.Caller,
	attest store.EventAttestor,
) (domain.Order, engine.ExecutionReportResult, error) {
	ctx = context.WithoutCancel(ctx)
	route, err := n.routeOrder(ctx, order, domain.AttestationRequestCancel, caller)
	if err != nil {
		return domain.Order{}, engine.ExecutionReportResult{}, fmt.Errorf(
			"get order: %w", err,
		)
	}
	eng, done, err := n.beginLane()
	if err != nil {
		return domain.Order{}, engine.ExecutionReportResult{}, err
	}
	defer done()
	source, err := eng.AccountID(route.Account)
	if err != nil {
		return domain.Order{}, engine.ExecutionReportResult{}, err
	}
	operation := cancelReportOperation{
		name: "cancellation",
		prepare: func() (domain.Order, error) {
			current, err := n.realm.GetOrderState(ctx, order)
			if err != nil {
				return domain.Order{}, fmt.Errorf("get order: %w", err)
			}
			if current.Account != route.Account {
				return domain.Order{}, fmt.Errorf("order %q account changed from %q to %q", order, route.Account, current.Account)
			}
			if err := domain.RequireOrderModifiable(current.Status, false); err != nil {
				return domain.Order{}, err
			}
			return current, nil
		},
		audit: func(state *executionReportChainState) store.AuditEntry {
			return store.AuditEntry{
				Action:          domain.AuditActionExecutionReport,
				Account:         state.in.Account,
				AccountIdentity: domain.EngineAccountID(source.Handle()),
				Detail: executionReportDetail(
					state.in, domain.OrderStatusCancelled, len(state.result.Blocks), state.reservationFields...,
				),
			}
		},
	}
	return n.cancelOrderReport(ctx, eng, source, route.Account,
		order, leavesQuantity, caller, attest, operation)
}

type cancelReportOperation struct {
	name        string
	prepare     func() (domain.Order, error)
	allowedFrom []domain.OrderStatus
	clearReview bool
	audit       func(*executionReportChainState) store.AuditEntry
}

func (n *localNode) cancelOrderReport(
	ctx context.Context, eng engine.Engine, source param.AccountID,
	account domain.AccountID, order domain.ExternalID, leavesQuantity string,
	caller domain.Caller, attest store.EventAttestor, operation cancelReportOperation,
) (domain.Order, engine.ExecutionReportResult, error) {
	state := &executionReportChainState{
		ctx:       ctx,
		adapter:   eng,
		accountID: source,
	}
	begin := func(context.Context) (*executionReportChainState, error) {
		if err := n.requireNoVenueOrder(ctx, order); err != nil {
			state.err = err
			return nil, err
		}
		stored, err := operation.prepare()
		if err != nil {
			state.err = err
			return nil, err
		}
		events, err := n.realm.ListOrderEvents(ctx, order)
		if err != nil {
			state.err = fmt.Errorf("list order events: %w", err)
			return nil, state.err
		}
		if err := requireNoExecutionReportActivity(order, events); err != nil {
			state.err = err
			return nil, err
		}
		state.order = stored
		state.in = domain.ExecutionReportInput{
			Order:          order,
			Account:        stored.Account,
			BaseAsset:      stored.BaseAsset,
			QuoteAsset:     stored.QuoteAsset,
			Side:           stored.Side,
			LeavesQuantity: leavesQuantity,
			OrderStatus:    domain.OrderStatusCancelled,
		}
		if _, err := domain.ExecutionReportRequiresEngine(state.in); err != nil {
			state.err = fmt.Errorf(
				"build %s execution report: %w", operation.name, err,
			)
			return nil, state.err
		}
		if err := validateReportOrder(stored, "", false); err != nil {
			state.err = err
			return nil, err
		}
		state.report, err = eng.ExecutionReportModel(
			state.in, domain.OrderDetail{Order: stored},
		)
		if err != nil {
			state.err = fmt.Errorf(
				"apply %s execution report: %w", operation.name, domain.Internal(err),
			)
			return nil, state.err
		}
		state.in.Lock = append([]byte(nil), stored.Lock...)
		state.request = domain.ExecutionReportRequestFromInput(state.in)
		return state, nil
	}
	persist := func(state *executionReportChainState) error {
		if state.result.Persistence == nil {
			return fmt.Errorf(
				"apply %s execution report returned no persistence write set", operation.name,
			)
		}
		persistence := stampExecutionReportPersistence(
			*state.result.Persistence, caller, state.request,
		)
		reservedQuantity, err := reservationAfterOutcomes(state.order, persistence, state.consumesReservation)
		if err != nil {
			return n.fatalPostEnginePersistence("record "+operation.name+" reservation", account, err)
		}
		settlement := domain.OrderSettlement{
			ReservedQuantity: reservedQuantity,
			Account:          state.in.Account,
			Order:            order,
			OrderStatus:      persistence.OrderStatus,
			Leaves:           persistence.Leaves,
			Balances:         persistence.Balances,
			Events:           persistence.Events,
			Trade:            persistence.Trade,
			Blocks:           persistence.Blocks,
			AllowedFrom:      operation.allowedFrom,
			ClearReview:      operation.clearReview,
		}
		if _, err := recordOrderSettlementWithAttestation(
			ctx, n.realm, settlement, attest,
		); err != nil {
			return n.fatalPostEnginePersistence(
				"record "+operation.name+" execution report",
				account,
				fmt.Errorf("record %s execution report: %w", operation.name, err),
			)
		}
		state.persistenceCompleted = true
		if err := n.mirrorEngineBlocksAudit(
			ctx, order, state.result.Blocks, domain.EngineAccountID(source.Handle()),
		); err != nil {
			return n.fatalPostEnginePersistence(
				"audit "+operation.name+" execution report engine blocks",
				account,
				err,
			)
		}
		if err := n.audit(ctx, caller, operation.audit(state)); err != nil {
			return n.fatalPostEnginePersistence(
				"audit "+operation.name+" execution report",
				account,
				fmt.Errorf("audit %s execution report: %w", operation.name, err),
			)
		}
		state.order.Status = persistence.OrderStatus
		state.order.ReservedQuantity = reservedQuantity
		if persistence.Leaves != "" {
			state.order.Leaves = persistence.Leaves
		}
		return nil
	}
	if err := n.runExecutionReportChain(
		ctx,
		eng,
		source,
		state,
		begin,
		persist,
		"apply "+operation.name+" execution report",
		account,
	); err != nil {
		return domain.Order{}, engine.ExecutionReportResult{}, err
	}
	return state.order, state.result, nil
}

func requireNoExecutionReportActivity(
	order domain.ExternalID, events []domain.OrderEvent,
) error {
	for _, event := range events {
		if event.Payload.ExecutionReport != nil {
			return fmt.Errorf("order %s: %w", order, domain.ErrExecutionReportRequired)
		}
	}
	return nil
}

func submittedOrderDraft(o domain.Order, caller domain.Caller) domain.Order {
	o.Source = caller.Source
	o.Principal = caller.Principal
	o.Status = domain.OrderStatusSubmitted
	o.ReservedQuantity = "0"
	return o
}

func submittedOrderEvent(caller domain.Caller) domain.OrderEvent {
	return fillSettlementEvent(
		domain.ExternalID(""),
		domain.OrderEventSubmitted,
		caller,
		domain.OrderEventPayload{},
	)
}

func immediateAcceptedSettlement(
	account domain.AccountID,
	order domain.Order,
	result engine.ImmediateResult,
	caller domain.Caller,
) (domain.OrderSettlement, error) {
	if result.Persistence == nil || result.ExecutionReport == nil {
		return domain.OrderSettlement{}, fmt.Errorf(
			"immediate execution report persistence is incomplete",
		)
	}
	persistence := stampExecutionReportPersistence(
		*result.Persistence, caller, result.ExecutionReport,
	)
	events := make([]domain.OrderEvent, 0, len(persistence.Events)+2)
	events = append(events,
		fillSettlementEvent(
			order.ExternalID,
			domain.OrderEventPreTradeAccepted,
			caller,
			domain.OrderEventPayload{},
		),
		fillSettlementEvent(
			order.ExternalID,
			domain.OrderEventCommitted,
			caller,
			domain.OrderEventPayload{},
		),
	)
	events = append(events, persistence.Events...)
	reservedQuantity, err := reservationAfterOutcomes(order, persistence, false)
	if err != nil {
		return domain.OrderSettlement{}, err
	}
	return domain.OrderSettlement{
		ReservedQuantity:     reservedQuantity,
		Account:              account,
		Order:                order.ExternalID,
		ReportID:             &result.ExecutionReport.ExternalID,
		OrderStatus:          persistence.OrderStatus,
		Leaves:               persistence.Leaves,
		AccountPnl:           persistence.AccountPnl,
		AccountPnlHaltReason: persistence.AccountPnlHaltReason,
		AllowedFrom:          domain.OrderStatusesEligibleForFill(),
		Balances:             persistence.Balances,
		Events:               events,
		Trade:                persistence.Trade,
		Blocks:               persistence.Blocks,
		Lock:                 result.Lock,
		SetLock:              true,
	}, nil
}

func executionReportInputFromRequest(
	request domain.ExecutionReportRequest,
) domain.ExecutionReportInput {
	return domain.ExecutionReportInput{
		ExternalID:     request.ExternalID,
		BaseAsset:      request.BaseAsset,
		QuoteAsset:     request.QuoteAsset,
		FillQuantity:   request.FillQuantity,
		FillPrice:      request.FillPrice,
		LeavesQuantity: request.LeavesQuantity,
		LockPrice:      request.LockPrice,
		Commission:     request.Commission,
		Order:          request.Order,
		Account:        request.Account,
		Side:           request.Side,
		OrderStatus:    request.OrderStatus,
		Force:          request.Force,
	}
}

func (n *localNode) publishMissingAsset(
	ctx context.Context, code string, operation string, caller domain.Caller, reason domain.AuditDetailCode,
) error {
	if _, ok, err := n.realm.GetAsset(ctx, code); err != nil {
		return fmt.Errorf("read asset for %s: %w", operation, err)
	} else if ok {
		return nil
	}
	if err := domain.ValidateAsset(code); err != nil {
		return err
	}
	resolver := n.currentEngine()
	if err := n.realm.CreateAssetClass(ctx, domain.AssetClass{
		Code:  autoCreatedAssetClassCode,
		Title: autoCreatedAssetClassTitle,
		Notes: autoCreatedAssetClassNotes,
	}); err != nil && !errors.Is(err, domain.ErrAlreadyExists) {
		return fmt.Errorf("create auto-created asset class: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	asset, err := n.realm.CreateAsset(ctx, domain.Asset{
		Code:       code,
		AssetClass: autoCreatedAssetClassCode,
	})
	if err != nil {
		if errors.Is(err, domain.ErrAlreadyExists) {
			return nil
		}
		return fmt.Errorf("create auto-created asset %s: %w", code, err)
	}
	if err := resolver.AddAssetResolverEntry(asset); err != nil {
		return n.rollbackAutoCreatedAssetPublication(
			ctx,
			asset,
			fmt.Errorf("publish auto-created asset for %s: %w", operation, err),
		)
	}
	if err := n.audit(ctx, caller, store.AuditEntry{
		Action: domain.AuditActionCreateAsset,
		Asset:  code,
		Detail: domain.NewAuditDetail(reason, domain.AuditDetailParams{
			"asset":     code,
			"operation": operation,
		}),
	}); err != nil {
		return n.fatalPostEngineAuditByCode(
			"audit auto-created asset", "asset", asset.Code,
			fmt.Errorf("audit auto-created asset: %w", err),
		)
	}
	return nil
}

func (n *localNode) rollbackAutoCreatedAssetPublication(
	ctx context.Context,
	asset domain.Asset,
	cause error,
) error {
	durableCtx := context.WithoutCancel(ctx)
	if err := n.realm.DeleteAsset(durableCtx, asset.Code, false); err == nil {
		// The auto-create store write already committed before publication failed,
		// so this is a post-commit failure even though the rollback restored a
		// consistent state: ErrAlreadyExists from the resolver describes an internal
		// store/engine desync, not something the caller did wrong.
		return internalPostCommitNodeMutationError(cause)
	} else {
		reconcileErr := n.rebuildEngineFromStore(durableCtx)
		combined := errors.Join(
			cause,
			fmt.Errorf("rollback auto-created asset %q: %w", asset.Code, err),
			reconcileErr,
		)
		return n.fatalPostEngineAuditByCode(
			"rollback auto-created asset publication",
			"asset",
			asset.Code,
			combined,
		)
	}
}
