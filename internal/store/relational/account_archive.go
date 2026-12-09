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
	"strings"

	"go.openpit.dev/officer/framework/domain"
)

// CheckArchivedAccounts checks the resulting database, including obligations
// outside the sections selected for a partial restore.
func CheckArchivedAccounts(ctx context.Context, tx Tx, target domain.AccountID, requiresFees func(string) (bool, error)) (resultErr error) {
	scope := ""
	var filter []any
	operation := "restore archived"
	if target != "" {
		scope = " AND a.code = ?"
		filter = []any{target.String()}
		operation = "archive"
	}
	statuses := domain.OrderStatusesActive()
	args := make([]any, len(statuses))
	for i, status := range statuses {
		args[i] = string(status)
	}
	for _, check := range []struct {
		reason string
		query  string
		args   []any
	}{
		{"unfinished order", `SELECT a.code FROM account a JOIN order_record o ON o.account_id = a.id
			JOIN order_status s ON s.id = o.status_id WHERE a.archived = 1 AND s.code IN (` +
			strings.TrimRight(strings.Repeat("?,", len(statuses)), ",") + `)`, args},
		{"outstanding reservation", `SELECT a.code FROM account a JOIN balance b ON b.account_id = a.id
			WHERE a.archived = 1 AND (b.held <> '0' OR b.incoming <> '0')`, nil},
		{"trading connection fee account", `SELECT a.code FROM account a
			JOIN trading_connection c ON c.fee_account_id = a.id WHERE a.archived = 1`, nil},
	} {
		var code string
		err := tx.QueryRowContext(ctx, check.query+scope+" LIMIT 1", append(check.args, filter...)...).Scan(&code)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("store: check archived accounts for %s: %w", check.reason, err)
		}
		return fmt.Errorf("cannot %s account %q: %s: %w", operation, code, check.reason, domain.ErrConflict)
	}
	// With no explicit target the only direct grant on a connection
	// receiving unlinked fees is itself the fee account.
	rows, err := tx.QueryContext(ctx, `SELECT a.code, c.provider FROM account a
        JOIN trading_access g ON g.account_id = a.id
        JOIN trading_connection c ON c.id = g.connection_id
        WHERE a.archived = 1 AND c.fee_account_id IS NULL`+scope, filter...)
	if err != nil {
		return fmt.Errorf("store: check implicit fee accounts: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for rows.Next() {
		var code, provider string
		if err := rows.Scan(&code, &provider); err != nil {
			return fmt.Errorf("store: read implicit fee account: %w", err)
		}
		if requiresFees == nil {
			return fmt.Errorf("store: cannot verify unlinked fees for %q", provider)
		}
		required, err := requiresFees(provider)
		if err != nil {
			return fmt.Errorf("store: check unlinked fees for %q: %w", provider, err)
		}
		if required {
			return fmt.Errorf("cannot %s account %q: implicit trading connection fee account: %w", operation, code, domain.ErrConflict)
		}
	}
	return rows.Err()
}
