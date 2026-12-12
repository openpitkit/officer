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

package backend

import (
	"context"
	"fmt"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/store"
)

// NewOrderAttestor constructs the node's journal signing factory. Authority is
// established by the node hosting this signer before an event reaches it.
func NewOrderAttestor(signer fwsigning.Service) node.OrderAttestorFactory {
	return func(ctx context.Context, n node.Node, op node.OrderOperation) (node.OrderAttestor, error) {
		s := Service{node: n, signer: fwsigning.ServiceOrUnavailable(signer)}
		signer, err := s.signerOrErr()
		if err != nil {
			return nil, err
		}
		mode := op.Mode
		var approvalRef string
		if op.RequestType == domain.AttestationRequestExecutionReport {
			if op.ReportOrder == nil || op.ReportOrder.ExternalID != op.Order {
				return nil, fmt.Errorf("attestation missing the report order: %w", domain.ErrInvalid)
			}
			if op.ReportOrder.DropCopy {
				return nil, nil
			}
			if err := validateSubmitMode(mode); err != nil {
				return nil, err
			}
		} else if op.RequestType != domain.AttestationRequestSubmit {
			if op.Recorded == nil || op.Recorded.Order.ExternalID != op.Order {
				return nil, fmt.Errorf("attestation missing the recorded order: %w", domain.ErrInvalid)
			}
			detail := *op.Recorded
			mode, err = recordedSubmitMode(detail)
			if err != nil {
				return nil, err
			}

			var bound domain.ApprovalPayload
			switch op.RequestType {
			case domain.AttestationRequestConfirm:
				bound, _, err = s.verifyShortcutSubmitVerdict(ctx, detail, "confirmed")
			case domain.AttestationRequestCancel:
				bound, _, err = s.verifyShortcutSubmitVerdict(ctx, detail, "cancelled")
			case domain.AttestationRequestReviewConfirm, domain.AttestationRequestReviewForce, domain.AttestationRequestReviewCancel:
				if op.Caller.TightenOnly() {
					return nil, fmt.Errorf("MCP caller cannot decide an order review: %w", domain.ErrForbidden)
				}
				bound, err = s.verifyWaitingReview(ctx, detail, string(op.RequestType))
			default:
				return nil, fmt.Errorf("unknown attested operation %q: %w", op.RequestType, domain.ErrInvalid)
			}
			if err != nil {
				return nil, err
			}
			approvalRef = bound.ApprovalID
		}
		prepared, err := signer.Prepare(ctx)
		if err != nil {
			return nil, err
		}
		unsigned := prepared.Alg == fwsigning.AlgNone && prepared.KeyID == ""
		signed := prepared.Alg == fwsigning.AlgEd25519 && prepared.KeyID != ""
		if prepared.Sign == nil || (!unsigned && !signed) {
			return nil, fmt.Errorf("attestation: invalid signing identity")
		}
		approvalID, err := newNonce()
		if err != nil {
			return nil, err
		}
		return func(order domain.Order, decision node.OrderDecision) store.EventAttestor {
			return eventAttestor(prepared, op.RequestType,
				func(event domain.OrderEvent) (domain.ApprovalPayload, bool, error) {
					o := orderForEvent(order, order.Account, event, op.Caller)
					switch op.RequestType {
					case domain.AttestationRequestSubmit, domain.AttestationRequestReviewConfirm, domain.AttestationRequestReviewForce:
						if op.RequestType != domain.AttestationRequestSubmit {
							o.Leaves = ""
						}
						return s.buildDecisionEventPayload(o, event, decisionPayloadInputs{
							mode: mode, approvalID: approvalID, approvalRef: approvalRef,
							verdict: decision.Verdict, rejects: decision.Rejects, reviews: decision.Reviews,
							settlementLockPrice: decision.SettlementLockPrice, persistence: decision.Persistence,
						})
					case domain.AttestationRequestConfirm:
						if event.Type != domain.OrderEventConfirmed {
							return domain.ApprovalPayload{}, false, nil
						}
						p, err := s.buildLifecyclePayload(o, mode, op.RequestType, "confirmed", "", approvalRef)
						return p, err == nil, err
					case domain.AttestationRequestReviewCancel:
						if event.Type != domain.OrderEventCancelled {
							return domain.ApprovalPayload{}, false, nil
						}
						o.Status, o.Leaves = domain.OrderStatusCancelled, "0"
						p, err := s.buildLifecyclePayload(o, mode, op.RequestType, "cancelled", "", approvalRef)
						return p, err == nil, err
					case domain.AttestationRequestCancel:
						return s.cancelEventPayload(o, event, op, approvalRef)
					case domain.AttestationRequestExecutionReport:
						return s.reportEventPayload(o, event, op, mode)
					default:
						return domain.ApprovalPayload{}, false, fmt.Errorf("unknown attested operation %q: %w", op.RequestType, domain.ErrInvalid)
					}
				})
		}, nil
	}
}

func (s *Service) cancelEventPayload(order domain.Order, event domain.OrderEvent,
	op node.OrderOperation, approvalRef string) (domain.ApprovalPayload, bool, error) {
	if event.Type != domain.OrderEventCancelled ||
		event.Payload.ExecutionReport == nil {
		return domain.ApprovalPayload{}, false, nil
	}
	status := domain.OrderStatus(event.Payload.OrderStatus)
	if status == "" {
		return domain.ApprovalPayload{}, false, fmt.Errorf(
			"backend: cancel execution report event missing order status",
		)
	}
	persistence := engine.ExecutionReportPersistence{
		OrderStatus: status,
		Commission:  event.Payload.Commission,
		Leaves:      event.Payload.LeavesQuantity,
	}
	if event.Payload.RejectCode != "" || event.Payload.RejectReason != "" {
		persistence.Blocks = []domain.AccountBlock{{
			Account: order.Account,
			Policy:  event.Payload.RejectPolicy,
			Code:    event.Payload.RejectCode,
			Reason:  event.Payload.RejectReason,
			Details: event.Payload.RejectDetails,
		}}
	}
	cancelledOrder := order
	cancelledOrder.Status = status
	cancelledOrder.Source = op.Caller.Source
	cancelledOrder.Principal = op.Caller.Principal
	p, err := s.buildExecutionReportPayload(cancelledOrder, SubmitModeHold, persistence)
	if err != nil {
		return domain.ApprovalPayload{}, false, err
	}
	p.ApprovalRef = approvalRef
	p.PolicySummary = "order cancelled by shortcut"
	p.ExecutionReport = event.Payload.ExecutionReport
	p.Result.Outcome = "cancelled"
	p.RejectReason = op.Reason
	return p, true, nil

}

func (s *Service) reportEventPayload(stored domain.Order, event domain.OrderEvent,
	op node.OrderOperation, mode string) (domain.ApprovalPayload, bool, error) {
	if event.Type != domain.OrderEventFill &&
		event.Type != domain.OrderEventCommission {
		eventType, ok := domain.ExecutionReportStatusChangeEvent(
			domain.OrderStatus(event.Payload.OrderStatus))
		if !ok || event.Type != eventType {
			eventType, ok = domain.ExecutionReportStatusChangeEvent(
				op.ReportStatus)
		}
		if !ok || event.Type != eventType {
			return domain.ApprovalPayload{}, false, nil
		}
	}
	if event.Payload.OrderStatus == "" &&
		event.Type != domain.OrderEventFill &&
		event.Type != domain.OrderEventCommission {
		return domain.ApprovalPayload{}, false, nil
	}
	persistence := engine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatus(event.Payload.OrderStatus),
		Commission:  event.Payload.Commission,
		Leaves:      event.Payload.LeavesQuantity,
	}
	if persistence.OrderStatus == "" {
		return domain.ApprovalPayload{}, false,
			fmt.Errorf("backend: execution report event missing order status")
	}
	if event.Payload.FillQuantity != "" || event.Payload.FillPrice != "" {
		persistence.Trade = &domain.Trade{
			Order:      event.Order,
			Account:    stored.Account,
			Source:     op.Caller.Source,
			Principal:  op.Caller.Principal,
			BaseAsset:  stored.BaseAsset,
			QuoteAsset: stored.QuoteAsset,
			Side:       stored.Side,
			Quantity:   event.Payload.FillQuantity,
			Price:      event.Payload.FillPrice,
			LockPrice:  event.Payload.FillLockPrice,
			Commission: event.Payload.Commission,
		}
	}
	if event.Payload.RejectCode != "" || event.Payload.RejectReason != "" {
		persistence.Blocks = []domain.AccountBlock{{
			Account: stored.Account,
			Policy:  event.Payload.RejectPolicy,
			Code:    event.Payload.RejectCode,
			Reason:  event.Payload.RejectReason,
			Details: event.Payload.RejectDetails,
		}}
	}
	order := stored
	order.Status = persistence.OrderStatus
	order.Source = op.Caller.Source
	order.Principal = op.Caller.Principal
	p, err := s.buildExecutionReportEventPayload(
		order, mode, event, persistence,
	)
	return p, err == nil, err

}
