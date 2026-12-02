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
}

// OrderDecision carries the result used to serialize the recorded events.
type OrderDecision struct {
	Verdict             domain.Verdict
	Rejects             []domain.OrderReject
	Reviews             []domain.ReviewMark
	SettlementLockPrice string
	Persistence         *engine.ExecutionReportPersistence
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
		n.orderAttestor = factory
		return nil
	}
}

func (n *localNode) prepareAttestation(ctx context.Context, op OrderOperation) (OrderAttestor, error) {
	if n.orderAttestor == nil {
		return nil, nil
	}
	return n.orderAttestor(ctx, n, op)
}

func (n *localNode) storedAttestor(ctx context.Context, op OrderOperation) (store.EventAttestor, error) {
	attest, err := n.prepareAttestation(ctx, op)
	if err != nil || attest == nil {
		return nil, err
	}
	detail, err := n.realm.GetOrder(ctx, op.Order)
	if err != nil {
		return nil, err
	}
	return attest(detail.Order, OrderDecision{}), nil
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
