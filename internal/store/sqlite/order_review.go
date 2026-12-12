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

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/store/relational"
)

func resolveOrderReview(ctx context.Context, dictionaries *enumDictionaries, tx *sql.Tx,
	order domain.ExternalID, review domain.OrderReview,
) (relational.ResolvedOrderReview, error) {
	return relational.ResolveOrderReview(ctx, dictionaries.id, tx, order, review)
}

func getOrderReview(ctx context.Context, q sqlQueryer, order domain.ExternalID) (*domain.OrderReview, error) {
	var review domain.OrderReview
	var connection []byte
	var account, route sql.NullString
	err := q.QueryRowContext(ctx,
		`SELECT m.code, r.held, c.external_id, r.venue_account, r.route
		 FROM order_review r
		 JOIN order_record o ON o.id = r.order_id
		 JOIN attestation_mode m ON m.id = r.mode_id
		 LEFT JOIN trading_connection c ON c.id = r.connection_id
		 WHERE o.external_id = ?`, order.Bytes(),
	).Scan(&review.Mode, &review.Held, &connection, &account, &route)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: read review for order %q: %w", order, err)
	}
	if connection != nil {
		id, err := domain.ExternalIDFromBytes(connection)
		if err != nil {
			return nil, fmt.Errorf("store: decode review connection for order %q: %w", order, domain.Internal(err))
		}
		review.Destination = &domain.TradingDestination{Connection: id, VenueAccount: account.String, Route: route.String}
	}
	return &review, nil
}

// A zero order checks the whole realm at the end of restore.
func checkOrderReviewInvariant(ctx context.Context, dictionaries *enumDictionaries,
	q sqlQueryer, order domain.ExternalID,
) error {
	return relational.CheckOrderReviewInvariant(ctx, dictionaries.id, q, order)
}
