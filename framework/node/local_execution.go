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
	"time"

	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pretrade"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

type executionReportChainState struct {
	ctx                  context.Context
	adapter              engine.AccountChainAdapter
	accountID            param.AccountID
	in                   domain.ExecutionReportInput
	request              *domain.ExecutionReportRequest
	order                domain.Order
	reservationFields    []domain.AuditDetailField
	report               model.ExecutionReport
	consumesReservation  bool
	result               engine.ExecutionReportResult
	err                  error
	engineApplied        bool
	persistenceCompleted bool
	forcedTerminalBypass bool
}

func (n *localNode) accountChainTerminalError(
	operation string,
	account domain.AccountID,
	stateErr error,
	engineApplied bool,
	persistenceCompleted bool,
	outcome asyncengine.ChainOutcome,
) error {
	if !engineApplied || outcome.Err == nil || errors.Is(stateErr, domain.ErrNoChange) {
		return stateErr
	}
	switch stateErr.(type) {
	case internalPostCommitNodeMutationFailure:
		return stateErr
	}
	cause := chainRootCause(outcome.Err)
	if persistenceCompleted {
		return n.fatalPostCommitAudit(operation, account, cause)
	}
	return n.fatalPostEnginePersistence(operation, account, cause)
}

func accountChainRunError(operation string, stateErr, chainErr error) error {
	if stateErr != nil {
		if errors.Is(chainErr, asyncengine.ErrChainRetryUnsafe) &&
			!errors.Is(stateErr, asyncengine.ErrChainRetryUnsafe) {
			return errors.Join(stateErr, asyncengine.ErrChainRetryUnsafe)
		}
		return stateErr
	}
	if chainErr != nil {
		return fmt.Errorf("%s: %w", operation, chainErr)
	}
	return nil
}

// Only venue reports can overfill. Immediate fills are derived.
func reportReservation(report model.ExecutionReport, order *domain.Order, immediate bool) ([]domain.AuditDetailField, bool, error) {
	fill, ok := report.Fill().Get()
	if !ok {
		return nil, false, errors.New("execution report has no fill context")
	}
	before, ok := fill.ReservedAmountBefore().Get()
	if !ok {
		return nil, false, errors.New("execution report has no reserved amount")
	}
	var kind domain.OrderAmountKind
	var value string
	var consumes, over bool
	trade, hasTrade := fill.LastTrade().Get()
	if before.IsQuantity() {
		quantity := before.MustQuantity()
		kind, value = domain.OrderAmountKindQuantity, quantity.String()
		if !immediate && hasTrade {
			consumes, over = !trade.Quantity().IsZero(), trade.Quantity().Compare(quantity) > 0
		}
	} else if before.IsVolume() {
		volume := before.MustVolume()
		kind, value = domain.OrderAmountKindVolume, volume.String()
		if !immediate && hasTrade {
			var err error
			_, consumes, over, err = engine.SpendVolume(volume, trade)
			if err != nil {
				return nil, false, err
			}
		}
	} else {
		return nil, false, errors.New("invalid execution report amount kind")
	}
	if immediate && kind != order.AmountKind {
		return nil, false, fmt.Errorf("execution report reserved amount kind %s, want %s", kind, order.AmountKind)
	}
	return reportReservationFields(kind, value, order, over), consumes, nil
}

func (n *localNode) runExecutionReportChain(
	ctx context.Context,
	eng engine.Engine,
	source param.AccountID,
	state *executionReportChainState,
	begin func(context.Context) (*executionReportChainState, error),
	persist func(*executionReportChainState) error,
	operation string,
	account domain.AccountID,
) error {
	builder := asyncengine.Chain(source, begin)
	builder.ApplyExecutionReport(
		asyncengine.ExecutionReportHooks[*executionReportChainState]{
			Report: func(
				_ context.Context,
				state *executionReportChainState,
			) (model.ExecutionReport, error) {
				state.reservationFields, state.consumesReservation, state.err = reportReservation(state.report, &state.order, false)
				return state.report, state.err
			},
			OnSettled: func(
				_ context.Context,
				state *executionReportChainState,
				postTrade pretrade.PostTradeResult,
			) error {
				state.engineApplied = true
				result, err := state.adapter.SettledExecutionReport(
					state.in, state.accountID, postTrade,
				)
				if err != nil {
					state.err = fmt.Errorf("%s: %w", operation, err)
					return state.err
				}
				state.result = result
				return nil
			},
		},
	)
	runner := builder.Then(func(
		_ context.Context, state *executionReportChainState,
	) error {
		state.err = persist(state)
		return state.err
	}).Finally(func(
		_ context.Context,
		state *executionReportChainState,
		outcome asyncengine.ChainOutcome,
	) error {
		state.err = n.accountChainTerminalError(
			operation,
			account,
			state.err,
			state.engineApplied,
			state.persistenceCompleted,
			outcome,
		)
		return nil
	})
	_, chainErr := runner.Run(
		ctx, eng.AsyncEngine(),
	).Await(context.Background())
	return accountChainRunError(operation, state.err, chainErr)
}

// Host authorization also needs the submission mode from the signed history.
func (n *localNode) routeOrder(
	ctx context.Context, id domain.ExternalID, operation domain.AttestationRequestType, caller domain.Caller,
) (domain.Order, error) {
	if n.orderAuthorizer == nil {
		return n.realm.GetOrderState(ctx, id)
	}
	order, mode, err := n.realm.GetOrderWithSubmitMode(ctx, id)
	if err != nil {
		return domain.Order{}, err
	}
	if err := n.authorizeOrder(ctx, operation, mode, order, caller); err != nil {
		return domain.Order{}, err
	}
	return order, nil
}

// settlementOrder reads the order for a venue report. Only a volume order
// needs its recorded trades: the engine replays them to find the budget left.
func (n *localNode) settlementOrder(ctx context.Context, id domain.ExternalID) (domain.OrderDetail, error) {
	order, err := n.realm.GetOrderState(ctx, id)
	if err != nil {
		return domain.OrderDetail{}, err
	}
	if order.AmountKind != domain.OrderAmountKindVolume {
		return domain.OrderDetail{Order: order}, nil
	}
	return n.realm.GetOrder(ctx, id)
}

// ApplyExecutionReport serializes every report on its account pipeline.
// Reports carrying a fill or commission, and reports targeting a terminal
// status, settle through the engine; all other non-terminal reports only record
// workflow state.
// Engine settlement writes report events, an optional trade, per-asset
// balances, engine-block UPDATEs, and reflected status/leaves atomically.
func (n *localNode) ApplyExecutionReport(
	ctx context.Context, _ MutationKey, in domain.ExecutionReportInput, caller domain.Caller,
) (ExecutionReportOutcome, error) {
	requiresEngine, err := domain.ExecutionReportRequiresEngine(in)
	if err != nil {
		return ExecutionReportOutcome{}, err
	}
	var recorded *domain.OrderEvent
	attest, err := n.storedAttestor(ctx, OrderOperation{
		RequestType: domain.AttestationRequestExecutionReport, Caller: caller,
		Order: in.Order, ReportStatus: in.OrderStatus, Force: in.Force,
	}, &recorded)
	if err != nil {
		if errors.Is(err, domain.ErrTerminalOrder) {
			if duplicateErr := n.requireExecutionReportIDAvailable(ctx, in.ExternalID); duplicateErr != nil {
				err = duplicateErr
			}
		}
		return ExecutionReportOutcome{}, err
	}
	result, err := n.applyExecutionReport(ctx, in, caller, requiresEngine, attest)
	if err != nil {
		return ExecutionReportOutcome{}, err
	}
	return ExecutionReportOutcome{ExecutionReportResult: result, AttestedEvent: recorded}, err
}

// requireReportTransition treats workflow states as peers until the first fill.
// Terminal and force rules apply independently.
func requireReportTransition(from domain.OrderStatus, in domain.ExecutionReportInput) error {
	if err := domain.RequireOrderModifiable(from, in.Force); err != nil {
		return err
	}
	if in.Force && domain.OrderStatusTerminal(from) {
		return nil
	}
	switch in.OrderStatus {
	case domain.OrderStatusSubmitted, domain.OrderStatusAccepted, domain.OrderStatusCommitted:
		switch from {
		case domain.OrderStatusSubmitted, domain.OrderStatusAccepted, domain.OrderStatusCommitted:
			return nil
		}
	case domain.OrderStatusPartiallyFilled, domain.OrderStatusFilled, domain.OrderStatusRejected,
		domain.OrderStatusRolledBack, domain.OrderStatusCancelled:
		return nil
	}
	return fmt.Errorf("cannot change order status from %q to %q: %w", from, in.OrderStatus, domain.ErrConflict)
}

func (n *localNode) applyExecutionReport(
	ctx context.Context,
	in domain.ExecutionReportInput,
	caller domain.Caller,
	requiresEngine bool,
	attest store.EventAttestor,
) (engine.ExecutionReportResult, error) {
	request := domain.ExecutionReportRequestFromInput(in)
	status := in.OrderStatus
	// The report is a fact from the venue; caller cancellation must not cancel it.
	ctx = context.WithoutCancel(ctx)
	// Report ids are realm-wide while account chains only serialize one account.
	// Keep the availability check and persistence ordered across all chains.
	n.reportMu.Lock()
	defer n.reportMu.Unlock()
	if !requiresEngine {
		return n.recordWorkflowExecutionReport(ctx, in, caller, attest, request)
	}

	route, err := n.routeOrder(ctx, in.Order, domain.AttestationRequestExecutionReport, caller)
	if err != nil {
		return engine.ExecutionReportResult{}, fmt.Errorf("get execution report order: %w", err)
	}
	if err := n.requireExecutionReportIDAvailable(ctx, in.ExternalID); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	if err := requireReportTransition(route.Status, in); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	if err := domain.ValidateAsset(route.BaseAsset); err != nil {
		return engine.ExecutionReportResult{}, domain.Internal(fmt.Errorf("order %s base asset: %w", in.Order, err))
	}
	account := route.Account

	// Register the order account and assets and rebuild before resolving the
	// stable account-chain key.
	assets := []string{route.BaseAsset, route.QuoteAsset}
	if in.Commission != nil {
		assets = append(assets, in.Commission.Currency)
	}
	// The account comes from the stored order, not from the request, so there is
	// no missing-account choice to make: it is registered unconditionally.
	if err := n.ensureAccountAndAssetsRegisteredExclusive(
		ctx, account, domain.MissingAccountCreate, "execution report", caller,
		assets...,
	); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	eng, done, err := n.beginLane()
	if err != nil {
		return engine.ExecutionReportResult{}, err
	}
	defer done()
	if err := n.requireExecutionReportIDAvailable(ctx, in.ExternalID); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	if err := n.rejectArchivedAccount(ctx, account); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	source, err := eng.AccountID(account)
	if err != nil {
		return engine.ExecutionReportResult{}, err
	}
	state := &executionReportChainState{
		ctx:       ctx,
		adapter:   eng,
		accountID: source,
	}
	begin := func(context.Context) (*executionReportChainState, error) {
		if caller.Source != domain.SourceSystem {
			if err := n.requireNoVenueOrder(ctx, in.Order); err != nil {
				state.err = err
				return nil, err
			}
		}
		detail, err := n.settlementOrder(ctx, in.Order)
		if err != nil {
			state.err = fmt.Errorf("get execution report order: %w", err)
			return nil, state.err
		}
		order := detail.Order
		if order.Account != account {
			state.err = fmt.Errorf("order %q account changed from %q to %q", in.Order, account, order.Account)
			return nil, state.err
		}
		if err := requireReportTransition(order.Status, in); err != nil {
			state.err = err
			return nil, err
		}
		state.forcedTerminalBypass = in.Force &&
			domain.OrderStatusTerminal(order.Status)
		state.order = order
		state.in = in
		state.in.Account = order.Account
		state.in.BaseAsset = order.BaseAsset
		state.in.QuoteAsset = order.QuoteAsset
		state.in.Side = order.Side
		if err := validateReportOrder(order, state.in.FillQuantity, false); err != nil {
			state.err = err
			return nil, err
		}
		state.report, err = eng.ExecutionReportModel(
			state.in, detail,
		)
		if err != nil {
			state.err = fmt.Errorf("apply execution report: %w", err)
			return nil, state.err
		}
		if len(state.in.Lock) == 0 {
			state.in.Lock = order.Lock
		}
		return state, nil
	}
	persist := func(state *executionReportChainState) error {
		if state.result.Persistence == nil {
			return fmt.Errorf("apply execution report returned no persistence write set")
		}
		persistence := stampExecutionReportPersistence(
			*state.result.Persistence, caller, request,
		)
		if persistence.Trade != nil {
			persistence.Trade.VenueTradeID = state.in.VenueTradeID
		}
		reservedQuantity, err := reservationAfterOutcomes(state.order, persistence, state.consumesReservation)
		if err != nil {
			return n.fatalPostEnginePersistence("record execution reservation", account, err)
		}
		settlement := domain.OrderSettlement{
			ReservedQuantity:     reservedQuantity,
			Account:              state.in.Account,
			Order:                state.in.Order,
			ReportID:             &state.in.ExternalID,
			OrderStatus:          persistence.OrderStatus,
			AccountPnl:           persistence.AccountPnl,
			AccountPnlHaltReason: persistence.AccountPnlHaltReason,
			Leaves:               persistence.Leaves,
			Balances:             persistence.Balances,
			Events:               persistence.Events,
			Trade:                persistence.Trade,
			Blocks:               persistence.Blocks,
		}
		reportID, err := recordOrderSettlementWithAttestation(
			ctx, n.realm, settlement, attest,
		)
		if err != nil {
			return n.fatalPostEnginePersistence(
				"record execution report",
				account,
				fmt.Errorf("record execution report: %w", err),
			)
		}
		state.result.ReportID = reportID
		state.persistenceCompleted = true

		if err := n.mirrorEngineBlocksAudit(
			ctx, state.in.Order, state.result.Blocks, domain.EngineAccountID(source.Handle()),
		); err != nil {
			return n.fatalPostEnginePersistence(
				"audit execution report engine blocks", account, err,
			)
		}

		extra := state.reservationFields
		if state.forcedTerminalBypass {
			extra = append(extra, forcedExecutionField)
		}
		if err := n.audit(ctx, caller, store.AuditEntry{
			AccountIdentity: domain.EngineAccountID(source.Handle()),
			Action:          domain.AuditActionExecutionReport,
			Account:         state.in.Account,
			Detail: executionReportDetail(
				state.in,
				status,
				len(state.result.Blocks),
				extra...,
			),
		}); err != nil {
			return n.fatalPostEnginePersistence(
				"audit execution report",
				account,
				fmt.Errorf("audit execution report: %w", err),
			)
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
		"apply execution report",
		account,
	); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	return state.result, nil
}

func validateReportOrder(o domain.Order, fillQuantity string, requireZero bool) error {
	if err := domain.ValidateAsset(o.BaseAsset); err != nil {
		return domain.Internal(fmt.Errorf("order %s base asset: %w", o.ExternalID, err))
	}
	if o.Side != domain.OrderSideBuy && o.Side != domain.OrderSideSell {
		return domain.Internal(fmt.Errorf("order %s side %q is invalid", o.ExternalID, o.Side))
	}
	if o.AmountKind != domain.OrderAmountKindQuantity && o.AmountKind != domain.OrderAmountKindVolume {
		return domain.Internal(fmt.Errorf("order %s amount kind %q is invalid", o.ExternalID, o.AmountKind))
	}
	if _, err := domain.ParseOpenQuantity(o.AmountValue); err != nil {
		return domain.Internal(fmt.Errorf("order %s amount value: %w", o.ExternalID, err))
	}
	reserved, err := domain.ParseOpenQuantity(o.ReservedQuantity)
	if err != nil {
		return domain.Internal(fmt.Errorf("order %s reservation: %w", o.ExternalID, err))
	}
	if requireZero && !reserved.IsZero() {
		return domain.Internal(fmt.Errorf("order %s requires zero initial reservation", o.ExternalID))
	}
	if fillQuantity == "" {
		return nil
	}
	if _, err := domain.ParseOpenQuantity(fillQuantity); err != nil {
		return fmt.Errorf("execution report fill quantity: %w: %w", err, domain.ErrInvalid)
	}
	return nil
}

func validateImmediateOrder(o domain.Order, held bool) error {
	if err := validateReportOrder(o, "", !held); err != nil {
		return err
	}
	if _, err := domain.ParseEngineDecimal(o.Price); err != nil {
		return domain.Internal(fmt.Errorf("order %s immediate price: %w", o.ExternalID, err))
	}
	return nil
}

// reservationAfterOutcomes caps the reservation at the reported base leg.
// An applied base fill leaves at most the unfilled reservation, unless a
// block and an omitted leg make settlement unknown. One quantity cannot
// track independently settled legs or attribute a shared hold. An operator
// correction or another order's overfill can strand funds or release too much.
// Selling an asset for itself at a negative price holds both legs together,
// so a partial fill can strand the rest of that hold.
func reservationAfterOutcomes(
	order domain.Order, persistence engine.ExecutionReportPersistence, consumes bool,
) (string, error) {
	var value, result string
	for _, balance := range persistence.Balances {
		if balance.Asset != order.BaseAsset {
			continue
		}
		outcome := balance.Outcome
		switch order.Side {
		case domain.OrderSideBuy:
			value, result = outcome.IncomingDelta, outcome.IncomingResult
		case domain.OrderSideSell:
			value, result = outcome.HeldDelta, outcome.HeldResult
		default:
			return "", fmt.Errorf("order %s has unsupported side %q", order.ExternalID, order.Side)
		}
		break
	}
	// Match the SDK slot's rounding even when only one leg settled.
	remaining, err := domain.ApplyReservationDelta(order.ReservedQuantity, value)
	if err != nil {
		return "", fmt.Errorf("order %s %w", order.ExternalID, err)
	}
	if result != "" {
		absolute, err := domain.ParseEngineDecimal(result)
		if err != nil {
			return "", fmt.Errorf("order %s reservation result: %w", order.ExternalID, err)
		}
		if remaining.GreaterThan(absolute) {
			remaining = absolute
		}
	}
	if remaining.IsNegative() {
		return "0", nil
	}
	if len(persistence.Blocks) != 0 {
		return remaining.String(), nil
	}
	if domain.OrderStatusTerminal(persistence.OrderStatus) {
		return "0", nil
	}
	// A zero spend consumes no volume reservation. For a positive spend
	// an omitted leg cannot confirm any remaining coverage.
	if consumes && value == "" && result == "" {
		return "0", nil
	}
	return remaining.String(), nil
}

type workflowExecutionReportChainState struct {
	ctx                  context.Context
	in                   domain.ExecutionReportInput
	settlement           domain.OrderSettlement
	err                  error
	forcedTerminalBypass bool
	persistenceCompleted bool
}

func (n *localNode) recordWorkflowExecutionReport(
	ctx context.Context,
	in domain.ExecutionReportInput,
	caller domain.Caller,
	attest store.EventAttestor,
	request *domain.ExecutionReportRequest,
) (engine.ExecutionReportResult, error) {
	route, err := n.routeOrder(ctx, in.Order, domain.AttestationRequestExecutionReport, caller)
	if err != nil {
		return engine.ExecutionReportResult{}, fmt.Errorf("get execution report order: %w", err)
	}
	if err := n.requireExecutionReportIDAvailable(ctx, in.ExternalID); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	account := route.Account
	if err := n.ensureAccountAndAssetsRegisteredExclusive(
		ctx, account, domain.MissingAccountCreate,
		"workflow execution report", caller,
	); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	eng, done, err := n.beginLane()
	if err != nil {
		return engine.ExecutionReportResult{}, err
	}
	defer done()
	if err := n.requireExecutionReportIDAvailable(ctx, in.ExternalID); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	if err := n.rejectArchivedAccount(ctx, account); err != nil {
		return engine.ExecutionReportResult{}, err
	}
	source, err := eng.AccountID(account)
	if err != nil {
		return engine.ExecutionReportResult{}, err
	}
	state := &workflowExecutionReportChainState{ctx: ctx, in: in}
	begin := func(context.Context) (*workflowExecutionReportChainState, error) {
		if caller.Source != domain.SourceSystem {
			if err := n.requireNoVenueOrder(ctx, in.Order); err != nil {
				state.err = err
				return nil, err
			}
		}
		order, err := n.realm.GetOrderState(ctx, in.Order)
		if err != nil {
			state.err = fmt.Errorf("get execution report order: %w", err)
			return nil, state.err
		}
		if order.Account != account {
			state.err = fmt.Errorf("order %q account changed from %q to %q", in.Order, account, order.Account)
			return nil, state.err
		}
		if err := requireReportTransition(order.Status, in); err != nil {
			state.err = err
			return nil, err
		}
		state.forcedTerminalBypass = in.Force &&
			domain.OrderStatusTerminal(order.Status)
		status := in.OrderStatus
		eventType, ok := domain.ExecutionReportStatusChangeEvent(status)
		if !ok {
			state.err = fmt.Errorf(
				"execution report status %q is not workflow-only: %w",
				status,
				domain.ErrInvalid,
			)
			return nil, state.err
		}
		state.in.Account = order.Account
		state.in.BaseAsset = order.BaseAsset
		state.in.QuoteAsset = order.QuoteAsset
		state.settlement = domain.OrderSettlement{
			Account:     state.in.Account,
			Order:       state.in.Order,
			ReportID:    &state.in.ExternalID,
			OrderStatus: status,
			Leaves:      state.in.LeavesQuantity,
			AllowedFrom: []domain.OrderStatus{order.Status},
			Events: []domain.OrderEvent{{
				Order:     state.in.Order,
				Type:      eventType,
				Source:    caller.Source,
				Principal: caller.Principal,
				Payload: domain.OrderEventPayload{
					LeavesQuantity:  request.LeavesQuantity,
					OrderStatus:     string(request.OrderStatus),
					ExecutionReport: request,
				},
			}},
		}
		return state, nil
	}
	builder := asyncengine.Chain(source, begin)
	runner := builder.Then(func(
		_ context.Context, state *workflowExecutionReportChainState,
	) error {
		reportID, err := recordOrderSettlementWithAttestation(
			ctx, n.realm, state.settlement, attest,
		)
		if err != nil {
			state.err = fmt.Errorf("record workflow execution report: %w", err)
			return state.err
		}
		state.persistenceCompleted = true
		state.in.ExternalID = reportID
		return nil
	}).Then(func(
		_ context.Context, state *workflowExecutionReportChainState,
	) error {
		var extra []domain.AuditDetailField
		if state.forcedTerminalBypass {
			extra = append(extra, forcedExecutionField)
		}
		if err := n.audit(ctx, caller, store.AuditEntry{
			AccountIdentity: domain.EngineAccountID(source.Handle()),
			Action:          domain.AuditActionExecutionReport,
			Account:         state.in.Account,
			Detail: executionReportDetail(
				state.in, state.in.OrderStatus, 0, extra...,
			),
		}); err != nil {
			state.err = n.fatalPostCommitAudit(
				"audit workflow execution report",
				account,
				fmt.Errorf("audit workflow execution report: %w", err),
			)
			return state.err
		}
		return nil
	}).Finally(func(
		_ context.Context,
		state *workflowExecutionReportChainState,
		outcome asyncengine.ChainOutcome,
	) error {
		state.err = n.accountChainTerminalError(
			"workflow execution report", account, state.err,
			state.persistenceCompleted, state.persistenceCompleted, outcome,
		)
		return nil
	})
	_, chainErr := runner.Run(
		ctx, eng.AsyncEngine(),
	).Await(context.Background())
	if state.err != nil {
		return engine.ExecutionReportResult{}, state.err
	}
	if chainErr != nil {
		return engine.ExecutionReportResult{}, chainErr
	}
	return engine.ExecutionReportResult{ReportID: state.in.ExternalID}, nil
}

func (n *localNode) requireExecutionReportIDAvailable(
	ctx context.Context, id domain.ExternalID,
) error {
	if id.IsZero() {
		return nil
	}
	exists, err := n.realm.ExecutionReportExists(ctx, id)
	if err != nil {
		return fmt.Errorf("check execution report id %q: %w", id, err)
	}
	if exists {
		return fmt.Errorf("execution report %q: %w", id, domain.ErrAlreadyExists)
	}
	return nil
}

// PersistEventAttestation stamps the signed attestation envelope onto the
// order-history event named by its external id. It is write-once:
// store.PutEventAttestation sets the envelope only when none is present, so a
// retry never clobbers it. The event is already durable, so this mutation only
// adds the envelope; it never touches money or status.
func (n *localNode) PersistEventAttestation(
	ctx context.Context, _ MutationKey, eventID domain.ExternalID, att domain.EventAttestation,
) error {
	if err := n.beginMutation(); err != nil {
		return err
	}
	defer n.endMutation()

	if err := n.realm.PutEventAttestation(ctx, eventID, att); err != nil {
		return fmt.Errorf("persist event attestation: %w", err)
	}
	return nil
}

// ReadOrderState reads just the persisted order fields used for routing and
// access checks. Only the local host owns the journal. Remote nodes and
// wrappers must serve the read through their own GetOrder protocol so their
// access checks apply. Neither path retries a failed read.
func ReadOrderState(ctx context.Context, n Node, id domain.ExternalID) (domain.Order, error) {
	if local, ok := n.(*localNode); ok {
		return local.realm.GetOrderState(ctx, id)
	}
	detail, err := n.GetOrder(ctx, id)
	if err != nil {
		return domain.Order{}, err
	}
	detail.Order.CommissionSubtotals = nil
	return detail.Order, nil
}

// GetOrder returns the order with its events, attestations and trades.
func (n *localNode) GetOrder(
	ctx context.Context, order domain.ExternalID,
) (domain.OrderDetail, error) {
	detail, err := n.realm.GetOrder(ctx, order)
	if err != nil {
		return domain.OrderDetail{}, fmt.Errorf("get order: %w", err)
	}
	return detail, nil
}

// ListOrders returns the most recent n orders for an account.
func (n *localNode) ListOrders(
	ctx context.Context, account domain.AccountID, source domain.Source, count int,
) ([]domain.Order, error) {
	orders, err := n.realm.ListOrders(ctx, account, source, count)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	return orders, nil
}

// ListOrderRows returns orders matching filter.
func (n *localNode) ListOrderRows(
	ctx context.Context, filter store.OrderListFilter,
) (store.OrderListPage, error) {
	orders, err := n.realm.ListOrderRows(ctx, filter)
	if err != nil {
		return store.OrderListPage{}, fmt.Errorf("list order rows: %w", err)
	}
	return orders, nil
}

// ListAllOrders returns every matching order, newest first.
func (n *localNode) ListAllOrders(
	ctx context.Context, account domain.AccountID, source domain.Source,
) ([]domain.Order, error) {
	orders, err := n.realm.ListAllOrders(ctx, account, source)
	if err != nil {
		return nil, fmt.Errorf("list all orders: %w", err)
	}
	return orders, nil
}

// CountOrders returns the total number of orders recorded in the realm within
// restriction.
func (n *localNode) CountOrders(
	ctx context.Context, restriction domain.AccountRestriction,
) (int, error) {
	count, err := n.realm.CountOrders(ctx, restriction)
	if err != nil {
		return 0, fmt.Errorf("count orders: %w", err)
	}
	return count, nil
}

// CountActiveOrders returns orders in the working lifecycle set within
// restriction.
func (n *localNode) CountActiveOrders(
	ctx context.Context, restriction domain.AccountRestriction,
) (int, error) {
	count, err := n.realm.CountActiveOrders(ctx, restriction)
	if err != nil {
		return 0, fmt.Errorf("count active orders: %w", err)
	}
	return count, nil
}

// CountOrdersSince returns the number of orders in the realm at or after since
// within restriction.
func (n *localNode) CountOrdersSince(
	ctx context.Context, since time.Time, restriction domain.AccountRestriction,
) (int, error) {
	count, err := n.realm.CountOrdersSince(ctx, since, restriction)
	if err != nil {
		return 0, fmt.Errorf("count orders since: %w", err)
	}
	return count, nil
}

// ListOrderEvents returns all events for the identified order, oldest first.
func (n *localNode) ListOrderEvents(
	ctx context.Context, order domain.ExternalID,
) ([]domain.OrderEvent, error) {
	events, err := n.realm.ListOrderEvents(ctx, order)
	if err != nil {
		return nil, fmt.Errorf("list order events: %w", err)
	}
	return events, nil
}

// ListTrades returns the most recent n trades for an account.
func (n *localNode) ListTrades(
	ctx context.Context, account domain.AccountID, source domain.Source, count int,
) ([]domain.Trade, error) {
	trades, err := n.realm.ListTrades(ctx, account, source, count)
	if err != nil {
		return nil, fmt.Errorf("list trades: %w", err)
	}
	return trades, nil
}

// ListAllTrades returns every matching trade, newest first.
func (n *localNode) ListAllTrades(
	ctx context.Context, account domain.AccountID, source domain.Source,
) ([]domain.Trade, error) {
	trades, err := n.realm.ListAllTrades(ctx, account, source)
	if err != nil {
		return nil, fmt.Errorf("list all trades: %w", err)
	}
	return trades, nil
}

// ListTradeRows returns trades matching filter.
func (n *localNode) ListTradeRows(
	ctx context.Context, filter store.TradeListFilter,
) (store.TradeListPage, error) {
	page, err := n.realm.ListTradeRows(ctx, filter)
	if err != nil {
		return store.TradeListPage{}, fmt.Errorf("list trade rows: %w", err)
	}
	return page, nil
}

// CheckOrder delegates the non-mutating pre-trade dry-run to the engine. The
// check mutates no state and writes no audit row, but it still runs through the
// account lane so dry-runs cannot observe account state out of order with fills.
func (n *localNode) CheckOrder(
	ctx context.Context, probe domain.OrderProbe,
) (domain.CheckResult, error) {
	eng, done, err := n.beginLaneRead()
	if err != nil {
		return domain.CheckResult{}, err
	}
	defer done()
	if err := n.rejectArchivedAccount(ctx, probe.Account); err != nil {
		return domain.CheckResult{}, err
	}
	source, err := eng.CheckOrderModel(probe)
	if err != nil {
		return domain.CheckResult{}, err
	}
	type checkOrderState struct {
		ctx    context.Context
		result domain.CheckResult
		err    error
	}
	state := &checkOrderState{ctx: ctx}
	chain := asyncengine.Chain(
		source,
		func(context.Context) (*checkOrderState, error) {
			if ctxErr := state.ctx.Err(); ctxErr != nil {
				state.err = fmt.Errorf(
					"engine: check order cancelled: %w", ctxErr,
				)
				return nil, state.err
			}
			rejects, err := n.checkDuplicateOrder(state.ctx, probe)
			if err != nil {
				state.err = err
				return nil, err
			}
			if len(rejects) != 0 {
				state.result = domain.CheckResult{Verdict: domain.VerdictReject, Rejects: rejects}
				state.err = errDuplicateOrderRejected
				return nil, state.err
			}
			return state, nil
		},
	).CheckOrder(func(
		_ context.Context,
		state *checkOrderState,
		checked asyncengine.OrderCheckResult,
	) error {
		state.result, state.err = eng.CheckedOrder(probe, checked)
		return state.err
	})
	_, chainErr := chain.Run(ctx, eng.AsyncEngine()).Await(context.Background())
	if errors.Is(state.err, errDuplicateOrderRejected) && errors.Is(chainErr, errDuplicateOrderRejected) {
		return state.result, nil
	}
	if state.err != nil {
		return domain.CheckResult{}, state.err
	}
	if chainErr != nil {
		return domain.CheckResult{}, chainErr
	}
	return state.result, nil
}

// Close joins the workers before taking any lock their callbacks may need.
func (n *localNode) Close() error {
	n.stopAccountBlockObserver()
	var schedulerErr error
	if n.pnlResetOwner != nil {
		schedulerErr = n.pnlResetOwner.Close()
	}
	// Account chains can still need mutate to persist an applied block.
	n.laneGate.Lock()
	n.mutate.Lock()
	defer n.endExclusiveMutation()
	if n.closed {
		return schedulerErr
	}
	n.closed = true
	n.engineMu.Lock()
	stopFinalEngine(n.engine)
	n.engineMu.Unlock()
	if err := n.db.Close(); err != nil {
		return errors.Join(schedulerErr, fmt.Errorf("close store: %w", err))
	}
	return schedulerErr
}
