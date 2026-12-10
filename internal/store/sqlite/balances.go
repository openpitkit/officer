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

// Spot-funds balance group of the SQLite store. Balances are keyed by the
// natural composite primary key (account_id, asset_id); there is no surrogate
// external id and no external id outward. Account and asset are always
// addressed and surfaced by code. The realized_pnl column stores the latest
// engine-reported absolute. Both UpsertBalance and settlement persistence write
// caller-supplied snapshots directly without recalculating PnL.

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.openpit.dev/officer/framework/domain"
	fwstore "go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/relational"
)

const balanceSelect = relational.BalanceSelect
const balanceAccountCurrency = relational.BalanceAccountCurrency

const upsertBalanceSQL = `
INSERT INTO balance
 (account_id, asset_id, available, held,
  incoming, realized_pnl, realized_pnl_halt_reason, average_entry_price, updated_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(account_id, asset_id) DO UPDATE SET
  available = excluded.available,
  held = excluded.held,
  incoming = excluded.incoming,
  realized_pnl = excluded.realized_pnl,
  realized_pnl_halt_reason = excluded.realized_pnl_halt_reason,
  average_entry_price = excluded.average_entry_price,
  updated_at = excluded.updated_at`

// UpsertBalance writes a full snapshot with ON CONFLICT DO UPDATE,
// replacing the entire proceeds set. AccountCurrency is read-only.
func (r *realmStore) UpsertBalance(ctx context.Context, balance domain.Balance) (err error) {
	db, err := r.db()
	if err != nil {
		return err
	}
	tx, err := beginTx(ctx, db, nil)
	if err != nil {
		return fmt.Errorf("store: begin balance upsert: %w", err)
	}
	defer rollbackTransaction(ctx, &err, tx)
	accountID, err := relational.ResolveAccountID(ctx, tx, balance.Account)
	if err != nil {
		return err
	}
	assetID, err := relational.ResolveAssetID(ctx, tx, balance.Asset)
	if err != nil {
		return err
	}
	updatedAt := balance.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	_, err = tx.ExecContext(
		ctx,
		upsertBalanceSQL,
		accountID, assetID,
		relational.SettleOrZero(balance.Available),
		relational.SettleOrZero(balance.Held),
		relational.SettleOrZero(balance.Incoming),
		relational.NullablePnl(balance.RealizedPnl, balance.RealizedPnlHaltReason),
		balance.RealizedPnlHaltReason,
		balance.AverageEntryPrice,
		relational.TimeString(updatedAt),
	)
	if err != nil {
		return fmt.Errorf("store: upsert balance: %w", err)
	}
	if err := relational.ReplaceShortProceeds(ctx, tx, accountID, assetID, balance.ShortProceeds); err != nil {
		return err
	}
	return tx.Commit()
}

// GetBalance returns the balance for (account, asset). The bool is false when
// no row exists. An unknown account or asset code is not an error from this
// method - there simply is no row to return.
func (r *realmStore) GetBalance(
	ctx context.Context, account domain.AccountID, asset string,
) (value domain.Balance, found bool, resultErr error) {
	tx, err := r.beginReadTx(ctx, "balance")
	if err != nil {
		return domain.Balance{}, false, err
	}
	defer rollbackTransaction(ctx, &resultErr, tx)
	const where = " WHERE a.code = ? AND ast.code = ?"
	args := []any{account.String(), asset}
	b, err := relational.ScanBalanceRow(tx.QueryRowContext(ctx, balanceSelect+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Balance{}, false, nil
	}
	if err != nil {
		return domain.Balance{}, false, fmt.Errorf("store: get balance: %w", err)
	}
	page := []fwstore.BalanceListRow{{Balance: b}}
	if err := relational.ReadShortProceeds(ctx, tx, page, where, args); err != nil {
		return domain.Balance{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Balance{}, false, fmt.Errorf("store: finish balance read: %w", err)
	}
	return page[0].Balance, true, nil
}

// ListBalances returns balance rows matching the non-empty filter fields. A
// non-empty account narrows to that account; a non-empty asset narrows to that
// asset; both empty returns every balance. Rows are ordered by account code
// then asset code for stable output.
func (r *realmStore) ListBalances(
	ctx context.Context, account domain.AccountID, asset string,
) ([]domain.Balance, error) {
	page, err := r.ListBalanceRows(ctx, fwstore.BalanceListFilter{
		Account: fwstore.ExactTextMatcher(account.String()),
		Asset:   fwstore.ExactTextMatcher(asset),
	})
	if err != nil {
		return nil, err
	}
	result := make([]domain.Balance, 0, len(page.Rows))
	for _, row := range page.Rows {
		result = append(result, row.Balance)
	}
	return result, nil
}

// ListAccountsBlockingCurrencyChange returns candidates and the independent
// conditions that prevent an effective account-currency change. Numeric-zero
// amounts do not count, while halt reasons, active orders and applicable P&L
// bounds do.
func (r *realmStore) ListAccountsBlockingCurrencyChange(
	ctx context.Context, accounts []domain.AccountID,
) (value []fwstore.CurrencyChangeBlocker, resultErr error) {
	db, err := r.db()
	if err != nil {
		return nil, err
	}
	activeStatusIDs, err := r.activeOrderStatusIDs(ctx)
	if err != nil {
		return nil, err
	}
	activeStatusPlaceholders := strings.TrimRight(
		strings.Repeat("?,", len(activeStatusIDs)),
		",",
	)
	args := make([]any, 0, len(accounts)+len(activeStatusIDs)+3)
	accountWhere := ""
	if len(accounts) > 0 {
		placeholders := make([]string, 0, len(accounts))
		for _, account := range accounts {
			placeholders = append(placeholders, "?")
			args = append(args, account.String())
		}
		accountWhere = " WHERE code IN (" + strings.Join(placeholders, ", ") + ")"
	}
	args = append(args, activeStatusIDs...)
	args = append(args, domain.ScopeAccount, domain.ScopeAccountGroup, domain.ScopeGlobal)
	query := `WITH candidates AS (
    SELECT * FROM account` + accountWhere + `
), balance_fields(kind) AS (
    VALUES ('available'), ('held'), ('incoming'), ('average_entry_price'),
           ('realized_pnl'), ('balance_pnl_halt')
), balance_values AS (
    SELECT a.code AS account, f.kind, ast.code AS asset,
           CASE f.kind
               WHEN 'available' THEN b.available
               WHEN 'held' THEN b.held
               WHEN 'incoming' THEN b.incoming
               WHEN 'average_entry_price' THEN b.average_entry_price
               WHEN 'realized_pnl' THEN b.realized_pnl
               WHEN 'balance_pnl_halt' THEN b.realized_pnl_halt_reason
           END AS value
    FROM candidates a
    JOIN balance b ON b.account_id = a.id
    JOIN asset ast ON ast.id = b.asset_id
    CROSS JOIN balance_fields f
), reasons AS (
    SELECT account, kind, asset, value, '' AS order_id, '' AS status,
           '' AS scope, '' AS group_code, '' AS axis, '' AS mode, '' AS currency,
           '' AS lower_bound, '' AS upper_bound
    FROM balance_values
    WHERE value IS NOT NULL AND value <> '' AND (
        kind = 'balance_pnl_halt' OR value COLLATE DECIMAL <> '0'
    )
    UNION ALL
    SELECT a.code, 'short_proceeds', ast.code, p.amount,
           '', '', '', '', '', '', c.code, '', ''
    FROM candidates a
    JOIN balance_short_proceeds p ON p.account_id = a.id
    JOIN asset ast ON ast.id = p.asset_id
    JOIN asset c ON c.id = p.currency_asset_id
    UNION ALL
    SELECT code, 'account_pnl', '', pnl, '', '', '', '', '', '', '', '', ''
    FROM candidates
    WHERE pnl IS NOT NULL AND pnl <> '' AND pnl COLLATE DECIMAL <> '0'
    UNION ALL
    SELECT code, 'account_pnl_halt', '', pnl_halt_reason,
           '', '', '', '', '', '', '', '', ''
    FROM candidates WHERE pnl_halt_reason <> ''
    UNION ALL
    SELECT a.code, 'active_order', '', '', o.external_id, s.code,
           '', '', '', '', '', '', ''
    FROM candidates a
    JOIN order_record o ON o.account_id = a.id
    JOIN order_status s ON s.id = o.status_id
    WHERE o.status_id IN (` + activeStatusPlaceholders + `)
    UNION ALL
    SELECT a.code, 'pnl_limit', '', '', '', '', l.scope,
           COALESCE(g.code, ''), l.axis, l.mode, c.code,
           COALESCE(l.lower_bound, ''), COALESCE(l.upper_bound, '')
    FROM candidates a
    JOIN limit_spot_funds_pnl_bound l ON (
        (l.scope = ? AND l.account_id = a.id) OR
        (l.scope = ? AND l.account_group_id = a.group_id) OR l.scope = ?
    )
    JOIN asset c ON c.id = l.currency_asset_id
    LEFT JOIN account_group g ON g.id = l.account_group_id
    WHERE l.lower_bound <> '' OR l.upper_bound <> ''
)
SELECT * FROM reasons
ORDER BY account, kind, asset, order_id, scope, group_code, axis, mode, currency`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list currency change blockers: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	result := make([]fwstore.CurrencyChangeBlocker, 0)
	for rows.Next() {
		var reason domain.CurrencyChangeReason
		if err := rows.Scan(
			&reason.Account, &reason.Kind, &reason.Asset, &reason.Value,
			&reason.Order, &reason.Status, &reason.Scope, &reason.Group,
			&reason.Axis, &reason.Mode, &reason.Currency, &reason.LowerBound, &reason.UpperBound,
		); err != nil {
			return nil, fmt.Errorf("store: scan currency change blocker: %w", err)
		}
		if len(result) == 0 || result[len(result)-1].Account != reason.Account {
			result = append(result, fwstore.CurrencyChangeBlocker{Account: reason.Account})
		}
		blocker := &result[len(result)-1]
		blocker.Reasons = append(blocker.Reasons, reason)
		if reason.Kind == "pnl_limit" {
			blocker.CurrencyValuedLimit = true
		} else {
			blocker.Other = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate currency change blockers: %w", err)
	}
	return result, nil
}

// ListBalanceRows returns balances matching filter, with total count before
// paging.
func (r *realmStore) ListBalanceRows(
	ctx context.Context, filter fwstore.BalanceListFilter,
) (value fwstore.BalanceListPage, resultErr error) {
	orderBy, sortErr := balanceListOrderBy(filter.Sort)
	if sortErr != nil {
		return fwstore.BalanceListPage{}, sortErr
	}
	if err := filter.Validate(); err != nil {
		return fwstore.BalanceListPage{}, err
	}
	where, args := balanceListWhere(filter)
	tx, err := r.beginReadTx(ctx, "balance")
	if err != nil {
		return fwstore.BalanceListPage{}, err
	}
	defer rollbackTransaction(ctx, &resultErr, tx)
	countQuery := `SELECT COUNT(*)` + relational.BalanceFrom + where
	var total int
	if err := tx.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return fwstore.BalanceListPage{}, fmt.Errorf("store: count balance rows: %w", err)
	}

	queryArgs := append([]any{}, args...)
	suffix := where + orderBy
	if filter.Page.Limit > 0 {
		suffix += ` LIMIT ? OFFSET ?`
		queryArgs = append(queryArgs, filter.Page.Limit, max(filter.Page.Offset, 0))
	}
	result, err := relational.ReadBalanceRows(ctx, tx, suffix, queryArgs, where == "" && filter.Page.Limit <= 0)
	if err != nil {
		return fwstore.BalanceListPage{}, err
	}
	if err := tx.Commit(); err != nil {
		return fwstore.BalanceListPage{}, fmt.Errorf("store: finish balance read: %w", err)
	}
	return fwstore.BalanceListPage{Rows: result, Total: total}, nil
}

func balanceListWhere(filter fwstore.BalanceListFilter) (string, []any) {
	clauses := make([]string, 0)
	args := make([]any, 0)
	appendAccountRestriction(&clauses, &args, "a.code", "", filter.Restriction)
	appendMatcher(&clauses, &args, "a.code", filter.Account)
	if filter.GroupCode != nil {
		if *filter.GroupCode == "" {
			clauses = append(clauses, "a.group_id IS NULL")
		} else {
			clauses = append(clauses, "g.code = ?")
			args = append(args, *filter.GroupCode)
		}
	}
	appendMatcher(&clauses, &args, "ast.code", filter.Asset)
	appendDecimalRangeFilter(&clauses, &args, "b.available", filter.Available)
	appendDecimalRangeFilter(&clauses, &args, "b.held", filter.Held)
	appendDecimalRangeFilter(&clauses, &args, "b.incoming", filter.Incoming)
	appendDenominatedDecimalRangeFilter(
		&clauses, &args, "b.average_entry_price", balanceAccountCurrency,
		filter.AverageEntryPrice,
	)
	appendPnlRangeFilter(
		&clauses, &args, "b.realized_pnl", "b.realized_pnl_halt_reason",
		balanceAccountCurrency, filter.RealizedPnl,
		filter.IncludeUnsetRealizedPnl, filter.IncludeHaltedRealizedPnl,
	)
	if filter.Sort.Column == "realizedPnl" && filter.RealizedPnl.Empty() &&
		!filter.IncludeUnsetRealizedPnl && !filter.IncludeHaltedRealizedPnl {
		clauses = append(clauses, balanceAccountCurrency+" = ?")
		args = append(args, filter.RealizedPnl.Currency)
	}
	appendTimeRangeFilter(&clauses, &args, "b.updated_at", filter.UpdatedAt)
	if len(clauses) == 0 {
		return "", args
	}
	return "\nWHERE " + strings.Join(clauses, " AND "), args
}

func balanceListOrderBy(sort fwstore.SortSpec) (string, error) {
	columns := map[string]string{
		"account":     "a.code",
		"asset":       "ast.code",
		"available":   "b.available",
		"held":        "b.held",
		"incoming":    "b.incoming",
		"realizedPnl": "b.realized_pnl COLLATE DECIMAL",
		"updatedAt":   "b.updated_at",
	}
	column, err := sortColumnFor(sort, fwstore.BalanceSortKeys(), columns, "a.code")
	if err != nil {
		return "", err
	}
	direction := "ASC"
	tieDirection := "ASC"
	if sort.Descending {
		direction = "DESC"
		tieDirection = "DESC"
	}
	prefix := ""
	if sort.Column == "realizedPnl" {
		prefix = "CASE WHEN b.realized_pnl IS NULL OR " +
			"b.realized_pnl = '' THEN 1 ELSE 0 END ASC, "
	}
	return "\nORDER BY " + prefix + column + " " + direction +
		", a.code " + tieDirection + ", ast.code " + tieDirection, nil
}

// DeleteBalance removes the balance for (account, asset). Returns
// domain.ErrNotFound when the row is absent.
func (r *realmStore) DeleteBalance(
	ctx context.Context, account domain.AccountID, asset string,
) error {
	db, err := r.db()
	if err != nil {
		return err
	}
	res, err := db.ExecContext(
		ctx,
		`DELETE FROM balance
		 WHERE account_id = (SELECT id FROM account WHERE code = ?)
		   AND asset_id   = (SELECT id FROM asset   WHERE code = ?)`,
		account.String(), asset,
	)
	if err != nil {
		return fmt.Errorf("store: delete balance: %w", err)
	}
	return notFoundIfNoRows(res, "balance", account.String()+"/"+asset)
}
