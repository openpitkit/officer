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

	"go.openpit.dev/officer/framework/domain"
)

// A recorded local rejection ends the account chain before the engine runs.
var errDuplicateOrderRejected = errors.New("duplicate order rejected")

func (n *localNode) duplicateOrderLimit(ctx context.Context) (domain.DuplicateOrderLimit, error) {
	raw, exists, err := n.realm.GetSetting(ctx, domain.SettingKeyDuplicateOrders)
	if err != nil {
		return domain.DuplicateOrderLimit{}, fmt.Errorf("read duplicate order limit: %w", err)
	}
	return domain.StoredDuplicateOrderLimit(raw, exists)
}

func (n *localNode) checkDuplicateOrder(ctx context.Context, probe domain.OrderProbe) ([]domain.OrderReject, error) {
	limit, err := n.duplicateOrderLimit(ctx)
	if err != nil || !limit.Enabled {
		return nil, err
	}
	now := time.Now().UTC()
	since := now.Add(-time.Duration(limit.WindowMS) * time.Millisecond)
	count, err := n.realm.CountOrderAttempts(ctx, probe, since, now, limit.Threshold-1)
	if err != nil {
		return nil, fmt.Errorf("check duplicate orders: %w", err)
	}
	if count < limit.Threshold-1 {
		return nil, nil
	}
	return []domain.OrderReject{{
		Code: domain.RejectCodeDuplicateOrder, Scope: "order", Policy: "duplicate_orders",
		Reason: "Too many identical orders in the configured time window.",
		Details: fmt.Sprintf("threshold=%d windowMs=%d windowStart=%s decisionAt=%s",
			limit.Threshold, limit.WindowMS, since.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)),
	}}, nil
}

func (n *localNode) duplicateOrderRejects(ctx context.Context, draft domain.Order) ([]domain.OrderReject, error) {
	// Drop copy records an execution that already happened at the venue.
	if draft.DropCopy {
		return nil, nil
	}
	return n.checkDuplicateOrder(ctx, domain.OrderProbe{
		Account: draft.Account, BaseAsset: draft.BaseAsset, QuoteAsset: draft.QuoteAsset,
		Side: draft.Side, AmountKind: draft.AmountKind, AmountValue: draft.AmountValue, Price: draft.Price,
	})
}

func (n *localNode) recordDuplicateOrder(ctx context.Context, bridge *orderSubmissionBridge, order domain.Order, rejects []domain.OrderReject, caller domain.Caller) (domain.Order, error) {
	recorded, err := bridge.complete(orderRejectedSettlement(order.Account, order, rejects, nil, caller))
	if err != nil {
		return domain.Order{}, fmt.Errorf("record duplicate order rejection: %w", err)
	}
	if err := n.auditOrderDecision(ctx, order.Account, recorded, domain.VerdictReject, rejects, nil, caller,
		bridge.accountIdentity, submissionAuditAction(recorded)); err != nil {
		return recorded, err
	}
	return recorded, errDuplicateOrderRejected
}
