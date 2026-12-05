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

package relational

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
)

func CommissionAmount(c *domain.Commission) string {
	if c == nil {
		return ""
	}
	return c.Amount
}

func CommissionCurrency(c *domain.Commission) string {
	if c == nil {
		return ""
	}
	return c.Currency
}

// ValidateCommission enforces the write-time Commission invariant shared by
// insertTrade and restoreTrade: a commission is either fully absent (both amount
// and currency empty) or fully present, and a present amount must be a valid
// decimal. A one-sided commission (exactly one of amount/currency set) would be
// silently dropped from the CommissionSubtotals rollup, understating the order
// commission, so it is rejected as invalid input rather than persisted.
func ValidateCommission(c *domain.Commission) error {
	amount := CommissionAmount(c)
	currency := CommissionCurrency(c)
	if (amount == "") != (currency == "") {
		return fmt.Errorf(
			"store: commission requires both amount and currency: %w",
			domain.ErrInvalid,
		)
	}
	if amount == "" {
		return nil
	}
	if _, err := decimal.NewFromString(amount); err != nil {
		return fmt.Errorf(
			"store: commission amount %q is not a valid decimal: %w",
			amount, domain.ErrInvalid,
		)
	}
	return nil
}

// LookupOrderID resolves an order's external id to its surrogate id, mapping a
// missing order onto domain.ErrNotFound. It is the orders-group analogue of the
// dictionary resolvers in store.go; it joins the order's children and the
// settlement writes to the order without exposing the surrogate id.
func LookupOrderID(
	ctx context.Context, q sqlQueryer, id domain.ExternalID,
) (int64, error) {
	var orderID int64
	err := q.QueryRowContext(
		ctx, `SELECT id FROM order_record WHERE external_id = ?`, id.Bytes(),
	).Scan(&orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("order %q: %w", id.String(), domain.ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("store: resolve order %q: %w", id.String(), err)
	}
	return orderID, nil
}

// LookupOrderEventID resolves an event's external id to its surrogate id,
// mapping a missing event onto domain.ErrNotFound. It is the analogue of
// LookupOrderID for the event stream; it keys the 1:1 attestation onto the event
// without exposing the surrogate id.
func LookupOrderEventID(
	ctx context.Context, q sqlQueryer, id domain.ExternalID,
) (int64, error) {
	var eventID int64
	err := q.QueryRowContext(
		ctx, `SELECT id FROM order_event WHERE external_id = ?`, id.Bytes(),
	).Scan(&eventID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("order event %q: %w", id.String(), domain.ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("store: resolve order event %q: %w", id.String(), err)
	}
	return eventID, nil
}

// NullableBlob maps a nil byte slice to a NULL column value and a non-nil slice
// (including an empty one) to itself, so the lock column distinguishes "no lock"
// (NULL) from a present-but-empty serialized lock.
func NullableBlob(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}

// SettleOrZero maps an empty amount string to "0" so a balance column is never
// written empty.
func SettleOrZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

// NullablePnl stores an engine-reported P&L value only while it is
// authoritative. Empty and halted states are represented as SQL NULL, never as
// a zero Officer invented.
func NullablePnl(pnl string, haltReason domain.PnlHaltReason) any {
	if pnl == "" || haltReason != "" {
		return nil
	}
	return pnl
}
