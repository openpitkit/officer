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
	"go.openpit.dev/officer/framework/store"
)

// OrderAuthorizer checks the operation against the account's stable identity,
// the concrete order terms and the authenticated caller. A newly submitted
// order may have no external ID until the store assigns one. The callback
// runs in the account lane and may run repeatedly within the transaction. It
// must use request-scoped authorization state and must not query that store.
type OrderAuthorizer func(ctx context.Context, operation domain.AttestationRequestType,
	mode string, account domain.EngineAccountID, order domain.Order, caller domain.Caller) error

// LocalOption configures components at node construction.
type LocalOption func(*localNode) error

// WithOrderAuthorizer installs the order authority for this node's realm.
func WithOrderAuthorizer(authorize OrderAuthorizer) LocalOption {
	return func(n *localNode) error {
		if authorize == nil {
			return errors.New("nil order authorizer")
		}
		n.orderAuthorizer = authorize
		return nil
	}
}

// authorizeOrder resolves a dictionary identity before an operation can
// change either the dictionary or the engine. A missing account has no ID.
func (n *localNode) authorizeOrder(ctx context.Context, operation domain.AttestationRequestType,
	mode string, order domain.Order, caller domain.Caller) error {
	if n.orderAuthorizer == nil {
		return nil
	}
	account, _, err := n.realm.GetAccount(ctx, order.Account)
	if err != nil {
		return err
	}
	return n.orderAuthorizer(ctx, operation, mode, account.EngineAccountID, order, caller)
}

func (n *localNode) guardOrderEvent(ctx context.Context, operation domain.AttestationRequestType,
	detail domain.OrderDetail, caller domain.Caller, attest store.EventAttestor) (store.EventAttestor, error) {
	if n.orderAuthorizer == nil {
		return attest, nil
	}
	mode := ""
	for _, event := range detail.Events {
		if event.Attestation != nil && event.Attestation.RequestType == domain.AttestationRequestSubmit {
			mode = event.Attestation.Mode
			break
		}
	}
	account, err := readOrderAccount(ctx, n.realm, detail.Order.Account)
	if err != nil {
		return nil, err
	}
	verify := func(ctx context.Context) error {
		return n.orderAuthorizer(ctx, operation, mode, account.EngineAccountID, detail.Order, caller)
	}
	if err := verify(ctx); err != nil {
		return nil, err
	}
	if attest == nil {
		return nil, nil
	}
	return func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
		if err := verify(ctx); err != nil {
			return domain.EventAttestation{}, false, err
		}
		return attest(ctx, event)
	}, nil
}
