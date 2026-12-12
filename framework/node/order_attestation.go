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

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

// OrderOperation describes a command about to produce journal events.
type OrderOperation struct {
	RequestType  domain.AttestationRequestType
	Mode         string
	Caller       domain.Caller
	Order        domain.ExternalID
	Reason       string
	ReportStatus domain.OrderStatus
	Force        bool
	// Reports carry the current order row and the original submit Mode.
	// Shortcuts and review decisions need the full Recorded history.
	ReportOrder *domain.Order
	Recorded    *domain.OrderDetail
}

// OrderDecision carries the result used to serialize the recorded events.
type OrderDecision struct {
	Verdict             domain.Verdict
	Rejects             []domain.OrderReject
	Reviews             []domain.ReviewMark
	SettlementLockPrice string
	Persistence         *engine.ExecutionReportPersistence
}

// ExecutionReportOutcome binds the engine result to the event issued for this
// specific report, including when several reports address the same order.
type ExecutionReportOutcome struct {
	engine.ExecutionReportResult
	AttestedEvent *domain.OrderEvent
}

// OrderOutcome is the persisted order and the decision event stamped in the
// same transaction. An unsigned operation has no attested event. Neither
// record carries a display name, which can change after the command.
type OrderOutcome struct {
	domain.Order
	AttestedEvent *domain.OrderEvent
	Verdict       domain.Verdict
	Rejects       []domain.OrderReject
	Reviews       []domain.ReviewMark
}

func newOrderOutcome(order domain.Order, recorded *domain.OrderEvent) OrderOutcome {
	order.PrincipalTitle = ""
	if recorded != nil {
		recorded.PrincipalTitle = ""
	}
	return OrderOutcome{Order: order, AttestedEvent: recorded}
}

// captureEvent selects the event representing the command's result. Immediate
// submit also signs the resulting fill; its receipt still carries pre-trade.
func (a OrderAttestor) captureEvent(request domain.AttestationRequestType, result **domain.OrderEvent) OrderAttestor {
	if a == nil {
		return nil
	}
	return func(o domain.Order, d OrderDecision) store.EventAttestor {
		attest := a(o, d)
		if attest == nil {
			return nil
		}
		return func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
			att, ok, err := attest(ctx, event)
			if err == nil && ok && att.RequestType == request {
				selected := true
				switch request {
				case domain.AttestationRequestSubmit, domain.AttestationRequestReviewConfirm, domain.AttestationRequestReviewForce:
					selected = event.Type == domain.OrderEventPreTradeAccepted || event.Type == domain.OrderEventPreTradeRejected || event.Type == domain.OrderEventPreTradeReview
				case domain.AttestationRequestExecutionReport:
					selected = *result == nil || event.Type == domain.OrderEventFill
				}
				if selected {
					event.Attestation = &att
					*result = &event
				}
			}
			return att, ok, err
		}
	}
}

// OrderAttestorFactory prepares a signing operation before the journal
// transaction. The returned function receives the stored order and engine
// result. Its event callback runs in the transaction recording that event.
type OrderAttestorFactory func(context.Context, Node, OrderOperation) (OrderAttestor, error)

// OrderAttestor binds a decision to its persisted order.
type OrderAttestor func(domain.Order, OrderDecision) store.EventAttestor

// WithOrderAttestor installs the signing factory for this realm's journal.
func WithOrderAttestor(factory OrderAttestorFactory) LocalOption {
	return func(n *localNode) error {
		if factory == nil {
			return errors.New("nil order attestor factory")
		}
		n.orderAttestor.Store(&factory)
		return nil
	}
}

// ConfigureLocalOrderAttestor binds a local node to its signer when composing
// the services for its realm. A factory provided at node construction takes
// precedence. Remote nodes own their signing configuration on their host.
func ConfigureLocalOrderAttestor(n Node, factory OrderAttestorFactory) {
	if local, ok := n.(*localNode); ok && factory != nil {
		local.orderAttestor.CompareAndSwap(nil, &factory)
	}
}

func (n *localNode) prepareAttestation(ctx context.Context, op OrderOperation) (OrderAttestor, error) {
	factory := n.orderAttestor.Load()
	if factory == nil {
		return nil, nil
	}
	return (*factory)(ctx, n, op)
}

func (n *localNode) recordedOperation(ctx context.Context, op OrderOperation, recorded **domain.OrderEvent) (domain.Order, OrderAttestor, error) {
	if n.orderAttestor.Load() == nil {
		return domain.Order{}, nil, nil
	}
	var order domain.Order
	if op.RequestType == domain.AttestationRequestExecutionReport {
		state, mode, err := n.realm.GetOrderWithSubmitMode(ctx, op.Order)
		if err != nil {
			return domain.Order{}, nil, err
		}
		if err := domain.RequireOrderModifiable(state.Status, op.Force); err != nil {
			return domain.Order{}, nil, err
		}
		order, op.Mode, op.ReportOrder = state, mode, &state
	} else {
		detail, err := n.realm.GetOrder(ctx, op.Order)
		if err != nil {
			return domain.Order{}, nil, err
		}
		order, op.Mode, op.Recorded = detail.Order, recordedOrderMode(detail), &detail
	}
	factory, err := n.prepareAttestation(ctx, op)
	if err != nil || factory == nil {
		return order, nil, err
	}
	if n.orderAuthorizer != nil {
		account, err := readOrderAccount(ctx, n.realm, order.Account)
		if err != nil {
			return domain.Order{}, nil, err
		}
		sign := factory
		factory = func(order domain.Order, decision OrderDecision) store.EventAttestor {
			attest := sign(order, decision)
			if attest == nil {
				return nil
			}
			return func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
				if err := n.orderAuthorizer(ctx, op.RequestType, op.Mode, account.EngineAccountID, order, op.Caller); err != nil {
					return domain.EventAttestation{}, false, err
				}
				return attest(ctx, event)
			}
		}
	}
	return order, factory.captureEvent(op.RequestType, recorded), nil
}

func (n *localNode) storedAttestor(ctx context.Context, op OrderOperation, recorded **domain.OrderEvent) (store.EventAttestor, error) {
	order, factory, err := n.recordedOperation(ctx, op, recorded)
	if err != nil || factory == nil {
		return nil, err
	}
	return factory(order, OrderDecision{}), nil
}

func (a OrderAttestor) hold() func(domain.Order, engine.OrderResult) store.EventAttestor {
	if a == nil {
		return nil
	}
	return func(o domain.Order, v engine.OrderResult) store.EventAttestor {
		return a(o, OrderDecision{Verdict: v.Verdict, Rejects: v.Rejects, Reviews: v.Reviews,
			SettlementLockPrice: v.SettlementLockPrice})
	}
}

func (a OrderAttestor) immediate() func(domain.Order, engine.ImmediateResult) store.EventAttestor {
	if a == nil {
		return nil
	}
	return func(o domain.Order, v engine.ImmediateResult) store.EventAttestor {
		return a(o, OrderDecision{Verdict: v.Verdict, Rejects: v.Rejects, Reviews: v.Reviews,
			SettlementLockPrice: v.SettlementLockPrice, Persistence: v.Persistence})
	}
}
