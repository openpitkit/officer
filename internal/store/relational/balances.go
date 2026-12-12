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
	"time"

	"go.openpit.dev/officer/framework/domain"
	fwstore "go.openpit.dev/officer/framework/store"
)

// BalanceFrom is the shared source block for balance reads. The JOINs surface
// the account and asset as their codes so the surrogate ids never leave the
// store, and reach the three tiers of the account's currency cascade (account,
// its group, the reserved default group) that denominate the row's realized
// P&L and average entry price. It is shared by the projection and the count so
// the two always filter over the same rows.
const BalanceFrom = `
FROM balance b
JOIN account a   ON a.id  = b.account_id
LEFT JOIN account_group g ON g.id = a.group_id
JOIN asset   ast ON ast.id = b.asset_id
LEFT JOIN asset ac ON ac.id = a.currency_asset_id
LEFT JOIN asset gc ON gc.id = g.currency_asset_id
LEFT JOIN account_group dg ON dg.code = ''
LEFT JOIN asset dc ON dc.id = dg.currency_asset_id`

// BalanceAccountCurrency resolves the account currency cascade in SQL, mirroring
// domain.ResolveCurrencyCascade: the first tier with a currency wins, and no
// tier set yields the empty string. Rows are compared on this expression rather
// than on the account tier alone, so an inherited currency denominates its rows
// exactly as a directly assigned one does.
const BalanceAccountCurrency = `COALESCE(NULLIF(ac.code, ''), ` +
	`NULLIF(gc.code, ''), NULLIF(dc.code, ''), '')`

// BalanceSelect is the shared projection for balance reads.
const BalanceSelect = `
SELECT a.code, ast.code,
       b.available, b.held, b.incoming, b.realized_pnl,
       b.realized_pnl_halt_reason, b.average_entry_price, b.updated_at,
       a.archived,
       ` + BalanceAccountCurrency + BalanceFrom

// ReadBalanceRows reads one page and its currencies in the caller's snapshot.
// An unfiltered read checks for orphaned proceeds too.
func ReadBalanceRows(ctx context.Context, tx Tx, suffix string, queryArgs []any, unfiltered bool) (_ []fwstore.BalanceListRow, resultErr error) {
	rows, err := tx.QueryContext(ctx, BalanceSelect+suffix, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("store: list balance rows: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()

	result := make([]fwstore.BalanceListRow, 0)
	for rows.Next() {
		var row fwstore.BalanceListRow
		if err := scanBalanceInto(rows.Scan, &row); err != nil {
			return nil, fmt.Errorf("store: scan balance: %w", err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate balance rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if unfiltered {
		suffix = ""
	}
	if err := ReadShortProceeds(ctx, tx, result, suffix, queryArgs); err != nil {
		return nil, err
	}
	return result, nil
}

// ReadShortProceeds repeats the exact parent page in the same snapshot.
// Unfiltered hydration must also see orphaned rows, even with no parents.
func ReadShortProceeds(ctx context.Context, tx Tx, page []fwstore.BalanceListRow, suffix string, args []any) (err error) {
	parents := make(map[[2]string]*domain.Balance, len(page))
	for i := range page {
		b := &page[i].Balance
		parents[[2]string{b.Account.String(), b.Asset}] = b
	}
	query := `SELECT a.code, ast.code, c.code, p.amount, p.cost_basis FROM balance_short_proceeds p`
	if suffix != "" {
		query += ` JOIN (SELECT b.account_id, b.asset_id` + BalanceFrom + suffix + `) page
		 ON page.account_id = p.account_id AND page.asset_id = p.asset_id`
	}
	query += `
	 LEFT JOIN account a ON a.id = p.account_id
	 LEFT JOIN asset ast ON ast.id = p.asset_id
	 LEFT JOIN asset c ON c.id = p.currency_asset_id
	 ORDER BY a.code, ast.code, c.code`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: read short proceeds: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var account, asset string
		var code, cost sql.NullString
		var entry domain.ShortProceeds
		if err := rows.Scan(&account, &asset, &code, &entry.Amount, &cost); err != nil {
			return fmt.Errorf("store: scan short proceeds: %w", err)
		}
		b := parents[[2]string{account, asset}]
		if b == nil {
			return fmt.Errorf("store: short proceeds without balance for %q/%q", account, asset)
		}
		if !code.Valid || code.String == "" {
			return fmt.Errorf("store: missing short proceeds currency for %q/%q", account, asset)
		}
		entry.Currency = code.String
		if cost.Valid && cost.String == "" {
			return fmt.Errorf("store: empty short proceeds cost for %q/%q/%q", account, asset, code.String)
		}
		entry.CostBasis = cost.String
		b.ShortProceeds = append(b.ShortProceeds, entry)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: iterate short proceeds: %w", err)
	}
	for _, row := range page {
		if err := domain.ValidateShortProceeds(row.Balance.ShortProceeds); err != nil {
			return fmt.Errorf("store: short proceeds for %q/%q: %w", row.Balance.Account, row.Balance.Asset, domain.Internal(err))
		}
	}
	return nil
}

// ScanBalanceRow reads the single-row balance projection.
func ScanBalanceRow(row *sql.Row) (domain.Balance, error) {
	var result fwstore.BalanceListRow
	if err := scanBalanceInto(row.Scan, &result); err != nil {
		return domain.Balance{}, err
	}
	return result.Balance, nil
}

// scanBalanceInto scans one balance projection into row. Amounts are exact text
// decimals; updated_at is fixed-width UTC text. The three currency tiers are
// resolved into the single effective account currency that denominates the
// row's realized P&L and average entry price.
func scanBalanceInto(scan func(...any) error, row *fwstore.BalanceListRow) error {
	var (
		accountCode, assetCode                          string
		available, held, incoming                       string
		realizedPnl                                     sql.NullString
		realizedPnlHaltReason, avgEntryPrice, updatedAt string
		accountCurrency                                 string
	)
	if err := scan(
		&accountCode, &assetCode,
		&available, &held, &incoming, &realizedPnl, &realizedPnlHaltReason,
		&avgEntryPrice, &updatedAt,
		&row.AccountArchived,
		&accountCurrency,
	); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return fmt.Errorf("store: parse balance updated_at %q: %w", updatedAt, err)
	}
	b := &row.Balance
	b.Account = domain.AccountID(accountCode)
	b.Asset = assetCode
	b.Available = available
	b.Held = held
	b.Incoming = incoming
	b.RealizedPnl = realizedPnl.String
	b.RealizedPnlHaltReason = domain.PnlHaltReason(realizedPnlHaltReason)
	b.AverageEntryPrice = avgEntryPrice
	b.AccountCurrency = accountCurrency
	b.UpdatedAt = t
	return nil
}
