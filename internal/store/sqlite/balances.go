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

// balanceFrom is the shared source block for balance reads. The JOINs surface
// the account and asset as their codes so the surrogate ids never leave the
// store, and reach the three tiers of the account's currency cascade (account,
// its group, the reserved default group) that denominate the row's realized
// P&L and average entry price. It is shared by the projection and the count so
// the two always filter over the same rows.
const balanceFrom = `
FROM balance b
JOIN account a   ON a.id  = b.account_id
LEFT JOIN account_group g ON g.id = a.group_id
JOIN asset   ast ON ast.id = b.asset_id
LEFT JOIN asset ac ON ac.id = a.currency_asset_id
LEFT JOIN asset gc ON gc.id = g.currency_asset_id
LEFT JOIN account_group dg ON dg.code = ''
LEFT JOIN asset dc ON dc.id = dg.currency_asset_id`

// balanceAccountCurrency resolves the account currency cascade in SQL, mirroring
// domain.ResolveCurrencyCascade: the first tier with a currency wins, and no
// tier set yields the empty string. Rows are compared on this expression rather
// than on the account tier alone, so an inherited currency denominates its rows
// exactly as a directly assigned one does.
const balanceAccountCurrency = `COALESCE(NULLIF(ac.code, ''), ` +
	`NULLIF(gc.code, ''), NULLIF(dc.code, ''), '')`

// balanceSelect is the shared projection for balance reads.
const balanceSelect = `
SELECT a.code, ast.code,
       b.available, b.held, b.incoming, b.realized_pnl,
       b.realized_pnl_halt_reason, b.average_entry_price, b.updated_at,
       ` + balanceAccountCurrency + balanceFrom

// UpsertBalance inserts or replaces the balance snapshot for the
// (account, asset) named by balance. The caller supplies all amount fields
// including realized_pnl as an absolute value (snapshot semantics). The
// settlement path (settleBalanceTx) persists the engine absolute in its own tx;
// it uses INSERT OR REPLACE directly, keeping the two paths consistent.
// AccountCurrency is a read-only projection and is ignored on writes.
func (r *realmStore) UpsertBalance(ctx context.Context, balance domain.Balance) error {
	db, err := r.db()
	if err != nil {
		return err
	}
	accountID, err := relational.ResolveAccountID(ctx, db, balance.Account)
	if err != nil {
		return err
	}
	assetID, err := relational.ResolveAssetID(ctx, db, balance.Asset)
	if err != nil {
		return err
	}
	updatedAt := balance.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	_, err = db.ExecContext(
		ctx,
		`INSERT OR REPLACE INTO balance
		 (account_id, asset_id, available, held,
		  incoming, realized_pnl, realized_pnl_halt_reason, average_entry_price, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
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
	return nil
}

// GetBalance returns the balance for (account, asset). The bool is false when
// no row exists. An unknown account or asset code is not an error from this
// method - there simply is no row to return.
func (r *realmStore) GetBalance(
	ctx context.Context, account domain.AccountID, asset string,
) (domain.Balance, bool, error) {
	db, err := r.db()
	if err != nil {
		return domain.Balance{}, false, err
	}
	row := db.QueryRowContext(
		ctx,
		balanceSelect+` WHERE a.code = ? AND ast.code = ?`,
		account.String(), asset,
	)
	b, err := scanBalanceRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Balance{}, false, nil
	}
	if err != nil {
		return domain.Balance{}, false, fmt.Errorf("store: get balance: %w", err)
	}
	return b, true, nil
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
ORDER BY account, kind, asset, order_id, scope, group_code, axis, mode`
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
	countQuery := `SELECT COUNT(*)` + balanceFrom + where
	var total int
	if err := tx.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return fwstore.BalanceListPage{}, fmt.Errorf("store: count balance rows: %w", err)
	}

	queryArgs := append([]any{}, args...)
	query := balanceSelect + where + orderBy
	if filter.Page.Limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		queryArgs = append(queryArgs, filter.Page.Limit, max(filter.Page.Offset, 0))
	}
	rows, err := tx.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return fwstore.BalanceListPage{}, fmt.Errorf("store: list balance rows: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()

	result := make([]fwstore.BalanceListRow, 0)
	for rows.Next() {
		b, err := scanBalance(rows)
		if err != nil {
			return fwstore.BalanceListPage{}, err
		}
		result = append(result, fwstore.BalanceListRow{Balance: b})
	}
	if err := rows.Err(); err != nil {
		return fwstore.BalanceListPage{}, fmt.Errorf("store: iterate balance rows: %w", err)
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

// --- Balance scan helpers ----------------------------------------------------

func scanBalance(rows *sql.Rows) (domain.Balance, error) {
	var b domain.Balance
	if err := scanBalanceInto(rows.Scan, &b); err != nil {
		return domain.Balance{}, fmt.Errorf("store: scan balance: %w", err)
	}
	return b, nil
}

func scanBalanceRow(row *sql.Row) (domain.Balance, error) {
	var b domain.Balance
	if err := scanBalanceInto(row.Scan, &b); err != nil {
		return domain.Balance{}, err
	}
	return b, nil
}

// scanBalanceInto scans one balance projection into b. Amounts are exact text
// decimals; updated_at is fixed-width UTC text. The three currency tiers are
// resolved into the single effective account currency that denominates the
// row's realized P&L and average entry price.
func scanBalanceInto(scan func(...any) error, b *domain.Balance) error {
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
		&accountCurrency,
	); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return fmt.Errorf("store: parse balance updated_at %q: %w", updatedAt, err)
	}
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
