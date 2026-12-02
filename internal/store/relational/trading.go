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
	"go.openpit.dev/officer/framework/domain"
	fwstore "go.openpit.dev/officer/framework/store"
)

func ResolveTradingConnectionID(
	ctx context.Context, q sqlQueryer, id domain.ExternalID,
) (int64, error) {
	var connectionID int64
	err := q.QueryRowContext(
		ctx,
		`SELECT id FROM trading_connection WHERE external_id = ?`,
		id.Bytes(),
	).Scan(&connectionID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf(
			"trading connection %q: %w", id.String(), domain.ErrNotFound,
		)
	}
	if err != nil {
		return 0, fmt.Errorf(
			"store: resolve trading connection %q: %w", id.String(), err,
		)
	}
	return connectionID, nil
}

// ListTradingAccessForConnection lists a connection's grants through q, so a
// restore reads them inside its transaction.
func ListTradingAccessForConnection(
	ctx context.Context, q sqlQueryer, connection domain.ExternalID,
) (result []fwstore.TradingAccessListRow, resultErr error) {
	rows, err := q.QueryContext(ctx,
		`SELECT COALESCE(a.code, ''), COALESCE(g.code, ''),
		        COALESCE(member_of.code, ''), ta.venue_account
		 FROM trading_access ta
		 JOIN trading_connection c ON c.id = ta.connection_id
		 LEFT JOIN account a ON a.id = ta.account_id
		 LEFT JOIN account_group member_of ON member_of.id = a.group_id
		 LEFT JOIN account_group g ON g.id = ta.account_group_id
		 WHERE c.external_id = ?
		 ORDER BY ta.account_id IS NOT NULL, COALESCE(g.code, a.code),
		          ta.venue_account`, connection.Bytes(),
	)
	if err != nil {
		return nil, fmt.Errorf("store: list trading access for connection: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	grants := make([]fwstore.TradingAccessListRow, 0)
	for rows.Next() {
		grant := fwstore.TradingAccessListRow{
			Access: domain.TradingAccess{Connection: connection},
		}
		if err := rows.Scan(
			&grant.Access.Account, &grant.Access.AccountGroup, &grant.Group,
			&grant.Access.VenueAccount,
		); err != nil {
			return nil, fmt.Errorf("store: scan trading access for connection: %w", err)
		}
		grants = append(grants, grant)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate trading access for connection: %w", err)
	}
	return grants, nil
}
