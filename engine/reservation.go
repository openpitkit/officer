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
	"fmt"

	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/reject"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
)

func reservationPrice(lock pretrade.Lock) (param.Price, error) {
	prices, err := lock.PricesOf(model.DefaultPolicyGroupID)
	if err != nil {
		return param.Price{}, fmt.Errorf("read Spot Funds lock price: %w", err)
	}
	if len(prices) != 1 {
		return param.Price{}, fmt.Errorf("expected one Spot Funds lock price, got %d", len(prices))
	}
	return prices[0], nil
}

func reservedAmountBefore(detail domain.OrderDetail, price param.Price, requestLock bool) (param.TradeAmount, error) {
	o := detail.Order
	storedError := func(err error) error {
		return domain.Internal(fmt.Errorf("order %s: %w", o.ExternalID, err))
	}
	opening, err := tradeAmountFrom(o.AmountKind, o.AmountValue)
	if err != nil {
		return param.TradeAmount{}, storedError(fmt.Errorf("stored amount: %w", err))
	}
	stored, err := tradeAmountFrom(domain.OrderAmountKindQuantity, o.ReservedQuantity)
	if err != nil {
		return param.TradeAmount{}, storedError(fmt.Errorf("stored reserved quantity: %w", err))
	}
	if opening.IsQuantity() {
		return stored, nil
	}
	// Replay in settlement order. Summing spends can overflow or round at
	// different points. Validate the entire history even after exhaustion.
	budget := opening.MustVolume()
	for i, recorded := range detail.Trades {
		trade, err := executionTrade(recorded.Price, recorded.Quantity)
		if err != nil {
			return param.TradeAmount{}, storedError(fmt.Errorf("trade %s (index %d): %w", recorded.ExternalID, i, err))
		}
		budget, _, _, err = fwengine.SpendVolume(budget, trade)
		if err != nil {
			return param.TradeAmount{}, storedError(fmt.Errorf("trade %s budget: %w", recorded.ExternalID, err))
		}
	}
	// Zero cannot distinguish outstanding dust from a completed release.
	if stored.MustQuantity().IsZero() {
		return param.NewVolumeTradeAmount(param.NewVolumeZero()), nil
	}
	lockError := func(err error) error {
		if requestLock {
			return fmt.Errorf("execution report request lock: %w: %w", err, domain.ErrInvalid)
		}
		return storedError(err)
	}
	projected, err := budget.CalculateQuantity(price)
	if err != nil {
		return param.TradeAmount{}, lockError(fmt.Errorf("project reserved budget: %w", err))
	}
	if projected.Compare(stored.MustQuantity()) > 0 {
		budget, err = stored.MustQuantity().CalculateVolume(price)
		if err != nil {
			return param.TradeAmount{}, lockError(fmt.Errorf("cap reserved budget: %w", err))
		}
	}
	return param.NewVolumeTradeAmount(budget), nil
}

// RejectedImmediate materializes the rejected branch of an immediate chain.
func (e *openPitEngine) RejectedImmediate(
	_ domain.Order, rejects []reject.Reject,
) (fwengine.ImmediateResult, error) {
	mapped, err := orderRejectsFrom(rejects, e.res)
	if err != nil {
		return fwengine.ImmediateResult{}, err
	}
	return fwengine.ImmediateResult{Verdict: domain.VerdictReject, Rejects: mapped}, nil
}

// PrepareImmediateReservation derives the report while the reservation can
// still be rolled back.
func (e *openPitEngine) PrepareImmediateReservation(
	o domain.Order, result asyncengine.OperationResult,
) (fwengine.ImmediatePreparation, error) {
	reviews, held, err := e.reservationReviews(result)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	if len(reviews) != 0 {
		if held {
			materialized, err := e.materializeOrderResult(o, result, nil, "reservation")
			if err != nil {
				return fwengine.ImmediatePreparation{}, err
			}
			return fwengine.ImmediatePreparation{
				Verdict: domain.VerdictReview, Reviews: reviews, Held: true,
				Lock: materialized.Lock, SettlementLockPrice: materialized.SettlementLockPrice,
				Outcomes: materialized.Outcomes,
			}, nil
		}
		return fwengine.ImmediatePreparation{Verdict: domain.VerdictReview, Reviews: reviews}, nil
	}
	return e.prepareImmediate(
		o, result, nil, "reservation", "reservation committed",
	)
}

// PrepareImmediateDropCopy derives the report and captures a requested block
// while the drop-copy operation can still be rolled back.
func (e *openPitEngine) PrepareImmediateDropCopy(
	o domain.Order, result asyncengine.DropCopyResult,
) (fwengine.ImmediatePreparation, error) {
	block, err := result.AccountBlock()
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	return e.prepareImmediate(
		o, result, block, "drop-copy", "drop-copy committed",
	)
}

func (e *openPitEngine) reservationOutcomes(
	o domain.Order, result asyncengine.OperationResult,
) ([]fwengine.BalanceOutcome, error) {
	adjustments, err := result.AccountAdjustments()
	if err != nil {
		return nil, err
	}
	for i, adjustment := range adjustments {
		if adjustment.Entry.ShortProceeds.IsSet() {
			return nil, fmt.Errorf("engine: pre-trade short proceeds at index %d", i)
		}
	}
	// A volume drop-copy at a zero price reserves nothing.
	if o.BaseAsset == o.QuoteAsset && len(adjustments) != 0 {
		if len(adjustments) > 2 {
			return nil, fmt.Errorf("engine: expected one or two same-asset reservation legs")
		}
		var merged []fwengine.BalanceOutcome
		var quantity string
		for _, adjustment := range adjustments {
			leg, err := balanceOutcomesFromList([]accountadjustment.Outcome{adjustment}, o.BaseAsset, o.QuoteAsset, e.res)
			if err != nil {
				return nil, err
			}
			if len(leg) != 1 || leg[0].Asset != o.BaseAsset {
				return nil, fmt.Errorf("engine: unexpected same-asset reservation leg")
			}
			outcome := leg[0].Outcome
			if (outcome.HeldDelta == "") == (outcome.IncomingDelta == "") {
				return nil, fmt.Errorf("engine: ambiguous same-asset reservation leg")
			}
			switch o.Side {
			case domain.OrderSideBuy:
				if outcome.IncomingDelta != "" {
					if quantity != "" {
						return nil, fmt.Errorf("engine: repeated reservation base leg")
					}
					quantity = outcome.IncomingDelta
				}
			case domain.OrderSideSell:
				// The base hold precedes any negative-price settlement hold.
				if quantity == "" {
					quantity = outcome.HeldDelta
					if quantity == "" {
						return nil, fmt.Errorf("engine: missing reservation base hold")
					}
				}
			default:
				return nil, fmt.Errorf("engine: unsupported reservation side %q", o.Side)
			}
			merged, err = mergeBalanceOutcomes(merged, leg)
			if err != nil {
				return nil, err
			}
		}
		if quantity == "" {
			return nil, fmt.Errorf("engine: missing reservation base quantity")
		}
		merged[0].BaseQuantity = quantity
		return merged, nil
	}
	return balanceOutcomesFromList(adjustments, o.BaseAsset, o.QuoteAsset, e.res)
}

func (e *openPitEngine) prepareImmediate(
	o domain.Order,
	result asyncengine.OperationResult,
	block *reject.AccountBlock,
	operationName string,
	reconciliationState string,
) (fwengine.ImmediatePreparation, error) {
	lock, err := result.Lock()
	if err != nil {
		return fwengine.ImmediatePreparation{}, fmt.Errorf(
			"engine: read %s lock: %w", operationName, err,
		)
	}
	lockBytes, settlement, err := capturePreTradeOutput(lock, o)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	tradePrice, err := immediateTradePrice(o)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	outcomes, err := e.reservationOutcomes(o, result)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	fillQuantity, err := immediateFillQuantity(o, outcomes)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	before, err := tradeAmountFrom(o.AmountKind, o.AmountValue)
	if err != nil {
		return fwengine.ImmediatePreparation{}, domain.Internal(fmt.Errorf("order %s amount: %w", o.ExternalID, err))
	}
	prepared, err := e.prepareImmediateReport(o, lock, lockBytes, settlement, tradePrice, fillQuantity, before, reconciliationState)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	var blocks []domain.AccountBlock
	if block != nil {
		blocks, err = executionBlocksFrom(
			[]reject.AccountBlock{*block}, o.Account, e.res,
		)
		if err != nil {
			return fwengine.ImmediatePreparation{}, err
		}
	}
	prepared.Outcomes = outcomes
	prepared.Blocks = blocks
	return prepared, nil
}

// PrepareHeldImmediate builds the report from the committed first-run hold.
func (e *openPitEngine) PrepareHeldImmediate(
	o domain.Order, held fwengine.HeldReservation,
) (fwengine.ImmediatePreparation, error) {
	lock, settlement, err := heldSettlementPrice(o, held)
	if err != nil {
		return fwengine.ImmediatePreparation{}, domain.Internal(fmt.Errorf("order %s: %w", o.ExternalID, err))
	}
	tradePrice, err := immediateTradePrice(o)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	o.ReservedQuantity = held.Quantity
	var price param.Price
	if o.AmountKind == domain.OrderAmountKindVolume {
		price, err = reservationPrice(lock)
		if err != nil {
			return fwengine.ImmediatePreparation{}, domain.Internal(fmt.Errorf("order %s: %w", o.ExternalID, err))
		}
	}
	before, err := reservedAmountBefore(domain.OrderDetail{Order: o}, price, false)
	if err != nil {
		return fwengine.ImmediatePreparation{}, err
	}
	return e.prepareImmediateReport(o, lock, held.Lock, settlement, tradePrice, held.Quantity, before, "held reservation committed")
}

func (e *openPitEngine) prepareImmediateReport(
	o domain.Order, lock pretrade.Lock, lockBytes []byte, settlement, tradePrice, fillQuantity string,
	before param.TradeAmount,
	reconciliationState string,
) (fwengine.ImmediatePreparation, error) {
	reportInput := domain.ExecutionReportInput{
		BaseAsset:      o.BaseAsset,
		QuoteAsset:     o.QuoteAsset,
		FillQuantity:   fillQuantity,
		FillPrice:      tradePrice,
		LeavesQuantity: "0",
		LockPrice:      settlement,
		Lock:           lockBytes,
		Account:        o.Account,
		Side:           o.Side,
		Order:          o.ExternalID,
		OrderStatus:    domain.OrderStatusFilled,
	}
	report, err := executionReportWithLock(reportInput, lock, before, e.res)
	if err != nil {
		return fwengine.ImmediatePreparation{}, domain.Internal(err)
	}
	return fwengine.ImmediatePreparation{
		Verdict:             domain.VerdictAccept,
		ExecutionReport:     report,
		ReportInput:         reportInput,
		ReconciliationState: reconciliationState,
	}, nil
}

// SettleImmediate combines the already-applied report result with the
// pre-trade preparation without re-entering the async engine.
func (e *openPitEngine) SettleImmediate(
	o domain.Order,
	prepared fwengine.ImmediatePreparation,
	postTrade pretrade.PostTradeResult,
) (fwengine.ImmediateResult, error) {
	switch prepared.Verdict {
	case domain.VerdictAccept:
	case domain.VerdictReject, domain.VerdictReview:
		return fwengine.ImmediateResult{}, fmt.Errorf("engine: cannot settle immediate verdict %q", prepared.Verdict)
	default:
		return fwengine.ImmediateResult{}, fmt.Errorf("engine: unknown immediate verdict %q", prepared.Verdict)
	}
	postTradeOutcomes, err := balanceOutcomesFromList(
		postTrade.AccountAdjustments, o.BaseAsset, o.QuoteAsset, e.res,
	)
	if err != nil {
		return fwengine.ImmediateResult{}, immediateReconciliationError(
			o, prepared.ReconciliationState,
			"the settled outcome is unmappable", err,
		)
	}
	finalOutcomes, err := mergeBalanceOutcomes(
		prepared.Outcomes, postTradeOutcomes,
	)
	if err != nil {
		return fwengine.ImmediateResult{}, immediateReconciliationError(
			o, prepared.ReconciliationState,
			"the ordered outcomes cannot be combined", err,
		)
	}
	accountID, err := e.res.account(o.Account)
	if err != nil {
		return fwengine.ImmediateResult{}, immediateReconciliationError(
			o, prepared.ReconciliationState,
			"the account P&L outcome is unmappable", err,
		)
	}
	accountPnl, accountPnlHaltReason, err := spotFundsAccountPnlFromList(
		accountID, postTrade.AccountPnls,
	)
	if err != nil {
		return fwengine.ImmediateResult{}, immediateReconciliationError(
			o, prepared.ReconciliationState,
			"the account P&L outcome is unmappable", err,
		)
	}
	postTradeBlocks, err := executionBlocksFrom(
		postTrade.AccountBlocks, o.Account, e.res,
	)
	if err != nil {
		return fwengine.ImmediateResult{}, immediateReconciliationError(
			o, prepared.ReconciliationState,
			"the account block is unmappable", err,
		)
	}
	blocks := append(
		[]domain.AccountBlock(nil), prepared.Blocks...,
	)
	blocks = append(blocks, postTradeBlocks...)
	persistence := executionReportPersistenceFrom(
		prepared.ReportInput,
		blocks,
		finalOutcomes,
		accountPnl,
		accountPnlHaltReason,
	)
	return fwengine.ImmediateResult{
		Verdict:              domain.VerdictAccept,
		Persistence:          &persistence,
		ExecutionReport:      domain.ExecutionReportRequestFromInput(prepared.ReportInput),
		Lock:                 append([]byte(nil), prepared.ReportInput.Lock...),
		Blocks:               blocks,
		Outcomes:             finalOutcomes,
		AccountPnl:           accountPnl,
		AccountPnlHaltReason: accountPnlHaltReason,
		SettlementLockPrice:  prepared.ReportInput.LockPrice,
		FillQuantity:         prepared.ReportInput.FillQuantity,
		TradePrice:           prepared.ReportInput.FillPrice,
	}, nil
}

// immediateReconciliationError reports state the engine already applied and the
// caller must reconcile by hand. The cause is rendered, not wrapped: causes
// carrying domain.ErrInvalid would answer 422 "fix your input and retry", which
// contradicts the message and hides an internal failure.
func immediateReconciliationError(
	o domain.Order, state string, action string, err error,
) error {
	return fmt.Errorf(
		"engine: %s for order %s (account %s), but %s; engine state needs "+
			"manual reconciliation - do not retry blindly: %v",
		state, orderExternalIDForError(o.ExternalID), o.Account, action, err,
	)
}

func immediateTradePrice(o domain.Order) (string, error) {
	if o.Price == "" {
		return "", fmt.Errorf(
			"engine: immediate order has no price to settle at",
		)
	}
	return o.Price, nil
}

func orderExternalIDForError(id domain.ExternalID) string {
	if id.IsZero() {
		return "<unassigned>"
	}
	return id.String()
}

func validateLockedQuantity(kind domain.OrderAmountKind, value string, price param.Price) error {
	// The engine omits a zero base leg. Use its conversion at the actual
	// lock price to distinguish rounding from an incomplete engine result.
	if kind == domain.OrderAmountKindVolume {
		amount, err := tradeAmountFrom(kind, value)
		if err != nil {
			return fmt.Errorf("engine: reserved volume: %w", err)
		}
		quantity, err := amount.MustVolume().CalculateQuantity(price)
		if err != nil {
			return fmt.Errorf("engine: reserved volume quantity: %w", err)
		}
		if quantity.IsZero() {
			return fwengine.ErrZeroVolumeQuantity
		}
	}
	return nil
}

// capturePreTradeOutput reads a live lock once and serializes it for storage.
func capturePreTradeOutput(
	lock pretrade.Lock, o domain.Order,
) ([]byte, string, error) {
	price, err := reservationPrice(lock)
	if err != nil {
		return nil, "", fmt.Errorf("engine: order %s: %w", orderExternalIDForError(o.ExternalID), err)
	}
	if !o.DropCopy {
		if err := validateLockedQuantity(o.AmountKind, o.AmountValue, price); err != nil {
			return nil, "", err
		}
	}
	lockBytes, err := marshalLock(lock)
	if err != nil {
		return nil, "", err
	}
	return lockBytes, price.String(), nil
}
