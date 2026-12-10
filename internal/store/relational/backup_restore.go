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
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/web/httpapi/dto"
)

func restoreValidationError(err error) error {
	return domain.WithValidationPointer("", err)
}

// restoreAssetClasses inserts (or updates) the asset-class dictionary before the
// assets, so an asset's class_id foreign key resolves on import.
func (rt *restoreTx) restoreAssetClasses(
	ctx context.Context, classes []domain.AssetClass,
) error {
	for _, c := range classes {
		if err := restoreValidationError(domain.ValidateAssetClassID(c.Code)); err != nil {
			return fmt.Errorf("store: restore asset class %q: %w", c.Code, err)
		}
		if err := restoreValidationError(domain.ValidateTitle(c.Title)); err != nil {
			return fmt.Errorf("store: restore asset class %q: %w", c.Code, err)
		}
		if err := restoreValidationError(domain.ValidateNotes(c.Notes)); err != nil {
			return fmt.Errorf("store: restore asset class %q: %w", c.Code, err)
		}
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM asset_class WHERE code = ?`, c.Code)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionAccountsGroups, exists) {
			continue
		}
		if exists {
			if _, err := rt.tx.ExecContext(
				ctx, `UPDATE asset_class SET title = ?, notes = ? WHERE code = ?`,
				c.Title, c.Notes, c.Code,
			); err != nil {
				return fmt.Errorf("store: restore asset class %q: %w", c.Code, err)
			}
		} else if _, err := rt.tx.ExecContext(
			ctx, `INSERT INTO asset_class (code, title, notes) VALUES (?, ?, ?)`,
			c.Code, c.Title, c.Notes,
		); err != nil {
			return fmt.Errorf("store: restore asset class %q: %w", c.Code, err)
		}
		rt.summary.AddApplied(backup.SectionAccountsGroups, 1)
	}
	return nil
}

func (rt *restoreTx) restoreAssets(ctx context.Context, assets []backup.Asset) error {
	for _, a := range assets {
		if err := restoreValidationError(domain.ValidateAsset(a.Code)); err != nil {
			return fmt.Errorf("store: restore asset %q: %w", a.Code, err)
		}
		if err := restoreValidationError(domain.ValidateTitle(a.Title)); err != nil {
			return fmt.Errorf("store: restore asset %q: %w", a.Code, err)
		}
		if a.AssetClass != "" {
			if err := restoreValidationError(domain.ValidateAssetClassID(a.AssetClass)); err != nil {
				return fmt.Errorf("store: restore asset %q: %w", a.Code, err)
			}
		}
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM asset WHERE code = ?`, a.Code)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionAccountsGroups, exists) {
			continue
		}
		classID, err := OptionalClassID(ctx, rt.tx, a.AssetClass)
		if err != nil {
			return fmt.Errorf("store: restore asset %q: %w", a.Code, err)
		}
		if exists {
			if _, err := rt.tx.ExecContext(
				ctx,
				`UPDATE asset SET title = ?, class_id = ? WHERE code = ?`,
				a.Title, classID, a.Code,
			); err != nil {
				return fmt.Errorf("store: restore asset %q: %w", a.Code, err)
			}
		} else if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO asset (code, title, class_id) VALUES (?, ?, ?)`,
			a.Code, a.Title, classID,
		); err != nil {
			return fmt.Errorf("store: restore asset %q: %w", a.Code, err)
		}
		// Assets are dictionary support rows for every section; their counts roll
		// into the account/groups section so the summary stays section-shaped.
		rt.summary.AddApplied(backup.SectionAccountsGroups, 1)
	}
	return nil
}

func (rt *restoreTx) restorePrincipals(ctx context.Context, principals []domain.Principal) error {
	for _, p := range principals {
		if err := restoreValidationError(domain.ValidatePrincipalID(p.Code)); err != nil {
			return fmt.Errorf("store: restore principal %q: %w", p.Code, err)
		}
		if err := restoreValidationError(domain.ValidateTitle(p.Title)); err != nil {
			return fmt.Errorf("store: restore principal %q: %w", p.Code, err)
		}
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM principal WHERE code = ?`, p.Code)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionAccountsGroups, exists) {
			continue
		}
		if exists {
			if _, err := rt.tx.ExecContext(
				ctx, `UPDATE principal SET title = ? WHERE code = ?`, p.Title, p.Code,
			); err != nil {
				return fmt.Errorf("store: restore principal %q: %w", p.Code, err)
			}
		} else if _, err := rt.tx.ExecContext(
			ctx, `INSERT INTO principal (code, title) VALUES (?, ?)`, p.Code, p.Title,
		); err != nil {
			return fmt.Errorf("store: restore principal %q: %w", p.Code, err)
		}
		rt.summary.AddApplied(backup.SectionAccountsGroups, 1)
	}
	return nil
}

// restoreGroups inserts the account groups, preserving the code. A new group
// runs on its surrogate id (the engine group id). On overwrite of an existing
// Group the surrogate id is kept (the code is the portable handle).
func (rt *restoreTx) restoreGroups(
	ctx context.Context,
	groups []backup.AccountGroup,
	defaultCurrency string,
) error {
	// The archive never carries the reserved default group (code empty); its
	// currency travels separately through restoreDefaultGroupCurrency, so the
	// non-empty group-code contract applies to every row here.
	for _, g := range groups {
		if err := restoreValidationError(domain.ValidateGroupID(g.Code)); err != nil {
			return fmt.Errorf("store: restore group %q: %w", g.Code, err)
		}
		if err := restoreValidationError(domain.ValidateTitle(g.Title)); err != nil {
			return fmt.Errorf("store: restore group %q: %w", g.Code, err)
		}
		if err := restoreValidationError(domain.ValidateNotes(g.Notes)); err != nil {
			return fmt.Errorf("store: restore group %q: %w", g.Code, err)
		}
		if err := restoreValidationError(domain.ValidateBlockReason(g.BlockReason)); err != nil {
			return fmt.Errorf("store: restore group %q: %w", g.Code, err)
		}
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM account_group WHERE code = ?`, g.Code)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionAccountsGroups, exists) {
			continue
		}
		currencyID, err := NullableAssetID(ctx, rt.tx, g.Currency)
		if err != nil {
			return fmt.Errorf("store: restore group %q: %w", g.Code, err)
		}
		if exists {
			if _, err := rt.tx.ExecContext(
				ctx,
				`UPDATE account_group
				 SET title = ?, currency_asset_id = ?, notes = ?, blocked = ?,
				     block_reason = ?
				 WHERE code = ?`,
				g.Title, currencyID, g.Notes, g.Blocked, g.BlockReason,
				g.Code,
			); err != nil {
				return fmt.Errorf("store: restore group %q: %w", g.Code, err)
			}
		} else if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO account_group
			 (code, title, currency_asset_id, notes, blocked, block_reason)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			g.Code, g.Title, currencyID, g.Notes, g.Blocked,
			g.BlockReason,
		); err != nil {
			return fmt.Errorf("store: restore group %q: %w", g.Code, err)
		}
		if err := rt.affectTradingGroup(ctx, g.Code); err != nil {
			return err
		}
		rt.applyRuntime(backup.SectionAccountsGroups, 1)
	}
	if err := rt.restoreDefaultGroupCurrency(ctx, defaultCurrency); err != nil {
		return err
	}
	return nil
}

func (rt *restoreTx) restoreDefaultGroupCurrency(
	ctx context.Context,
	currency string,
) error {
	exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM account_group WHERE code = ''`)
	if err != nil {
		return err
	}
	if rt.skip(backup.SectionAccountsGroups, exists) {
		return nil
	}
	if !exists && currency == "" {
		return nil
	}
	currencyID, err := NullableAssetID(ctx, rt.tx, currency)
	if err != nil {
		return fmt.Errorf("store: restore default group currency: %w", err)
	}
	if exists {
		if _, err := rt.tx.ExecContext(
			ctx,
			`UPDATE account_group SET currency_asset_id = ? WHERE code = ''`,
			currencyID,
		); err != nil {
			return fmt.Errorf("store: restore default group currency: %w", err)
		}
	} else if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO account_group (code, currency_asset_id) VALUES ('', ?)`,
		currencyID,
	); err != nil {
		return fmt.Errorf("store: restore default group currency: %w", err)
	}
	rt.applyRuntime(backup.SectionAccountsGroups, 1)
	return nil
}

// restoreAccounts inserts the account, resolving the optional group link by
// Group code (the group is already inserted) and preserving the code. A new
// Account runs on its surrogate id (the engine account id).
func (rt *restoreTx) restoreAccounts(ctx context.Context, accounts []backup.Account, receipts []backup.AccountPnlResetReceipt) error {
	byAccount := make(map[domain.AccountID][]backup.AccountPnlResetReceipt)
	for _, receipt := range receipts {
		byAccount[receipt.Account] = append(byAccount[receipt.Account], receipt)
	}
	for _, a := range accounts {
		if err := restoreValidationError(
			domain.ValidateAccountID(domain.AccountID(a.Code)),
		); err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		if err := restoreValidationError(domain.ValidateTitle(a.Title)); err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		if err := restoreValidationError(domain.ValidateNotes(a.Notes)); err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		if err := restoreValidationError(domain.ValidateBlockReason(a.BlockReason)); err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		if a.GroupCode != "" {
			if err := restoreValidationError(domain.ValidateGroupID(a.GroupCode)); err != nil {
				return fmt.Errorf("store: restore account %q: %w", a.Code, err)
			}
		}
		if a.Pnl != "" {
			if _, err := domain.AddDecimals("", a.Pnl); err != nil {
				return fmt.Errorf("store: restore account %q pnl %q: %w", a.Code, a.Pnl, err)
			}
		}
		if err := restoreValidationError(domain.ValidatePnlHaltReason(a.PnlHaltReason)); err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		// Restore stores what the archive carried: an absent P&L stays absent
		// instead of becoming a zero the source never had.
		var storedPnl any
		if a.Pnl != "" && a.PnlHaltReason == "" {
			storedPnl = a.Pnl
		}
		groupID, err := OptionalGroupID(ctx, rt.tx, a.GroupCode)
		if err != nil {
			return err
		}
		currencyID, err := NullableAssetID(ctx, rt.tx, a.Currency)
		if err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		account := domain.Account{Code: domain.AccountID(a.Code), Title: a.Title}
		err = rt.tx.QueryRowContext(ctx,
			`SELECT id, archived FROM account WHERE code = ?`, a.Code,
		).Scan(&account.EngineAccountID, &account.Archived)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: inspect restored account %q: %w", a.Code, err)
		}
		if rt.skip(backup.SectionAccountsGroups, exists) {
			continue
		}
		if exists {
			if _, err := rt.tx.ExecContext(ctx, `UPDATE account
				 SET title = ?, group_id = ?, currency_asset_id = ?, pnl = ?, pnl_halt_reason = ?,
				     notes = ?, blocked = ?, block_reason = ?, block_policy = ?, block_code = ?,
				     block_details = ?, archived = ?
				 WHERE code = ?`,
				a.Title, groupID, currencyID, storedPnl, a.PnlHaltReason, a.Notes, a.Blocked,
				a.BlockReason, a.BlockPolicy, a.BlockCode, a.BlockDetails, a.Archived, a.Code,
			); err != nil {
				return fmt.Errorf("store: restore account %q: %w", a.Code, err)
			}
			// PrepareRestore admits one row per code. The update preserves
			// its original identity and writes its final status.
			if account.Archived != a.Archived {
				account.Archived = a.Archived
				rt.statusChanges = append(rt.statusChanges, account)
			}
		} else if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO account
			 (code, title, group_id, currency_asset_id, pnl, pnl_halt_reason, notes, blocked,
			  block_reason, block_policy, block_code, block_details, archived)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			a.Code, a.Title, groupID, currencyID, storedPnl, a.PnlHaltReason, a.Notes, a.Blocked,
			a.BlockReason, a.BlockPolicy, a.BlockCode, a.BlockDetails, a.Archived,
		); err != nil {
			return fmt.Errorf("store: restore account %q: %w", a.Code, err)
		}
		// Receipts describe this exact authoritative snapshot, not the account's
		// later receiver state. Preserve both only when insert_missing skipped it.
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM account_pnl_reset_receipt
			WHERE account_id = (SELECT id FROM account WHERE code = ?)`, a.Code); err != nil {
			return err
		}
		if err := rt.restorePnlResetReceipts(ctx, byAccount[domain.AccountID(a.Code)]); err != nil {
			return err
		}
		rt.isolationAccounts[domain.AccountID(a.Code)] = true
		rt.applyRuntime(backup.SectionAccountsGroups, 1)
	}
	return nil
}

func (rt *restoreTx) restoreBalances(ctx context.Context, balances []backup.Balance) error {
	for _, b := range balances {
		if err := restoreValidationError(
			domain.ValidatePnlHaltReason(b.RealizedPnlHaltReason),
		); err != nil {
			return fmt.Errorf("store: restore balance %q/%q: %w", b.Account, b.Asset, err)
		}
		for _, field := range []struct {
			name  string
			value string
		}{
			{name: "available", value: b.Available},
			{name: "held", value: b.Held},
			{name: "incoming", value: b.Incoming},
			{name: "realized_pnl", value: b.RealizedPnl},
			{name: "average_entry_price", value: b.AverageEntryPrice},
		} {
			if field.value == "" {
				continue
			}
			if err := restoreValidationError(domain.ValidateDecimal(field.value)); err != nil {
				return fmt.Errorf(
					"store: restore balance %q/%q %s: %w",
					b.Account, b.Asset, field.name, err,
				)
			}
		}
		accountID, err := ResolveAccountID(ctx, rt.tx, b.Account)
		if err != nil {
			return err
		}
		assetID, err := ResolveAssetID(ctx, rt.tx, b.Asset)
		if err != nil {
			return err
		}
		for _, item := range b.ShortProceeds {
			if _, err := ResolveAssetID(ctx, rt.tx, item.Currency); err != nil {
				return fmt.Errorf("store: restore balance %q/%q proceeds currency %q: %w",
					b.Account, b.Asset, item.Currency, err)
			}
		}
		exists, err := rowExists(
			ctx, rt.tx,
			`SELECT 1 FROM balance WHERE account_id = ? AND asset_id = ?`,
			accountID, assetID,
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionPositions, exists) {
			continue
		}
		if err := RequireAt("balance", b.UpdatedAt); err != nil {
			return fmt.Errorf(
				"store: restore %s balance %q/%q: %w",
				backup.SectionPositions, b.Account, b.Asset, err,
			)
		}
		available := SettleOrZero(b.Available)
		held := SettleOrZero(b.Held)
		incoming := SettleOrZero(b.Incoming)
		realizedPnl := NullablePnl(b.RealizedPnl, b.RealizedPnlHaltReason)
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO balance
			 (account_id, asset_id, available, held,
			  incoming, realized_pnl, realized_pnl_halt_reason, average_entry_price, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (account_id, asset_id) DO UPDATE SET available = excluded.available, held = excluded.held,
			 incoming = excluded.incoming, realized_pnl = excluded.realized_pnl,
			 realized_pnl_halt_reason = excluded.realized_pnl_halt_reason, average_entry_price = excluded.average_entry_price,
			 updated_at = excluded.updated_at`,
			accountID, assetID,
			available, held, incoming, realizedPnl, b.RealizedPnlHaltReason,
			b.AverageEntryPrice,
			TimeString(b.UpdatedAt),
		); err != nil {
			return fmt.Errorf("store: restore balance %q/%q: %w", b.Account, b.Asset, err)
		}
		if err := ReplaceShortProceeds(ctx, rt.tx, accountID, assetID, b.ShortProceeds); err != nil {
			return fmt.Errorf("store: restore balance %q/%q proceeds: %w", b.Account, b.Asset, restoreValidationError(err))
		}
		rt.writtenBalances[[2]string{b.Account.String(), b.Asset}] = true
		rt.applyRuntime(backup.SectionPositions, 1)
	}
	return nil
}

func (rt *restoreTx) restoreLimits(ctx context.Context, data backup.Data) error {
	for _, l := range data.RateLimits {
		if err := restoreValidationError(l.Validate()); err != nil {
			return fmt.Errorf(
				"store: restore rate_limit scope %q account %q asset %q: %w",
				l.Scope,
				l.Account,
				l.Asset,
				err,
			)
		}
		key, err := l.Key()
		if err != nil {
			return err
		}
		ids, err := ResolveLimitKeyIDs(ctx, rt.tx, key)
		if err != nil {
			return err
		}
		accountID, assetID := ids.Account, ids.Asset
		applied, err := rt.putLimit(ctx, key, ids,
			`INSERT INTO limit_rate (scope, account_id, asset_id, max_orders, "window", mode)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{l.Scope, accountID, assetID, int64(l.MaxOrders), l.Window.String(), l.Mode},
		)
		if err != nil {
			return err
		}
		rt.applyRuntime(backup.SectionRiskLimits, applied)
	}
	for _, l := range data.OrderSizeLimits {
		if err := restoreValidationError(l.Validate()); err != nil {
			return fmt.Errorf(
				"store: restore order_size_limit scope %q account %q asset %q: %w",
				l.Scope,
				l.Account,
				l.Asset,
				err,
			)
		}
		key, err := l.Key()
		if err != nil {
			return err
		}
		ids, err := ResolveLimitKeyIDs(ctx, rt.tx, key)
		if err != nil {
			return err
		}
		accountID, assetID := ids.Account, ids.Asset
		applied, err := rt.putLimit(ctx, key, ids,
			`INSERT INTO limit_order_size (scope, account_id, asset_id, max_quantity, max_notional, mode)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{l.Scope, accountID, assetID,
				NullableString(l.MaxQuantity), NullableString(l.MaxNotional), l.Mode},
		)
		if err != nil {
			return err
		}
		rt.applyRuntime(backup.SectionRiskLimits, applied)
	}
	for _, l := range data.PositionLimits {
		if err := restoreValidationError(l.Validate()); err != nil {
			return fmt.Errorf(
				"store: restore position_limit scope %q account %q asset %q: %w",
				l.Scope, l.Account, l.Asset, err,
			)
		}
		key, err := l.Key()
		if err != nil {
			return err
		}
		ids, err := ResolveLimitKeyIDs(ctx, rt.tx, key)
		if err != nil {
			return err
		}
		accountID, assetID := ids.Account, ids.Asset
		applied, err := rt.putLimit(ctx, key, ids,
			`INSERT INTO limit_position (scope, account_id, asset_id, max_position, max_short, mode)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{l.Scope, accountID, assetID,
				NullableString(l.MaxPosition), NullableString(l.MaxShort), l.Mode},
		)
		if err != nil {
			return err
		}
		rt.applyRuntime(backup.SectionRiskLimits, applied)
	}
	for _, l := range data.SpotFundsPnlBounds() {
		if err := restoreValidationError(l.Validate()); err != nil {
			return fmt.Errorf(
				"store: restore %s scope %q "+
					"account %q account group %q currency %q: %w",
				l.Axis.Policy(),
				l.Scope,
				l.Account,
				l.AccountGroup,
				l.Currency,
				err,
			)
		}
		key, err := l.Key()
		if err != nil {
			return err
		}
		ids, err := ResolveLimitKeyIDs(ctx, rt.tx, key)
		if err != nil {
			return err
		}
		currencyID, err := ResolveAssetID(ctx, rt.tx, l.Currency)
		if err != nil {
			return err
		}
		applied, err := rt.putLimit(
			ctx,
			key,
			ids,
			`INSERT INTO limit_spot_funds_pnl_bound
				 (axis, scope, account_id, account_group_id, currency_asset_id, lower_bound, upper_bound, mode)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{
				l.Axis, l.Scope, ids.Account, ids.Group, currencyID,
				NullableString(l.LowerBound), NullableString(l.UpperBound), l.Mode,
			},
		)
		if err != nil {
			return err
		}
		rt.applyRuntime(backup.SectionRiskLimits, applied)
	}
	return nil
}

// putLimit applies one keyed limit row under the restore mode.
// Insert-missing skips an existing key;
// overwrite and replace-all delete-then-insert it (delete-then-insert is required
// because SQLite treats NULL axes as distinct in the UNIQUE constraint). Returns
// the number of rows applied (0 when skipped).
func (rt *restoreTx) putLimit(
	ctx context.Context,
	key domain.LimitKey, ids limitKeyIDs,
	insertSQL string,
	insertArgs []any,
) (int, error) {
	predicate, err := LimitKeyWhere(key, ids)
	if err != nil {
		return 0, err
	}
	table, where, keyArgs := predicate.Table, predicate.Where, predicate.Args
	exists, err := rowExists(
		ctx, rt.tx,
		`SELECT 1 FROM `+table+` WHERE `+where,
		keyArgs...,
	)
	if err != nil {
		return 0, err
	}
	if rt.skip(backup.SectionRiskLimits, exists) {
		return 0, nil
	}
	if _, err := rt.tx.ExecContext(
		ctx,
		`DELETE FROM `+table+` WHERE `+where,
		keyArgs...,
	); err != nil {
		return 0, fmt.Errorf("store: restore delete %s: %w", table, err)
	}
	if _, err := rt.tx.ExecContext(ctx, insertSQL, insertArgs...); err != nil {
		return 0, fmt.Errorf("store: restore insert %s: %w", table, err)
	}
	return 1, nil
}

func (rt *restoreTx) restoreMarketData(ctx context.Context, data backup.Data) error {
	for _, archived := range data.MarketDataInstances {
		if archived.ExternalID.IsZero() {
			return fmt.Errorf(
				"store: restore %s market-data instance %q external id: %w",
				backup.SectionMarketData,
				archived.Label,
				domain.ErrInvalid,
			)
		}
		inst := restoredMarketDataInstance(archived, "")
		if err := restoreValidationError(domain.ValidateMarketDataInstance(inst)); err != nil {
			return fmt.Errorf(
				"store: restore market-data instance %q: %w",
				inst.ExternalID,
				err,
			)
		}
		exists, err := rowExists(
			ctx, rt.tx,
			`SELECT 1 FROM market_data_instance WHERE external_id = ?`,
			inst.ExternalID.Bytes(),
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionMarketData, exists) {
			continue
		}

		credentials, openErr := rt.openArchivedMarketDataCredentials(archived)
		if openErr != nil {
			if rt.connector.Logger != nil {
				rt.connector.Logger.Error(
					"open archived market-data credentials; restoring instance disabled",
					"instance_id", archived.ExternalID.String(),
					"error", openErr,
				)
			}
			credentials = []byte{}
			inst = restoredMarketDataInstance(archived, "")
			inst.Enabled = false
			rt.summary.MarketDataCredentialsUnavailable = append(
				rt.summary.MarketDataCredentialsUnavailable,
				archived.Label,
			)
		} else {
			inst = restoredMarketDataInstance(archived, string(credentials))
			if err := restoreValidationError(domain.ValidateMarketDataInstance(inst)); err != nil {
				return fmt.Errorf(
					"store: restore market-data instance %q: %w",
					inst.ExternalID,
					err,
				)
			}
			if rt.validateMarketDataInstance != nil {
				if err := restoreValidationError(rt.validateMarketDataInstance(inst)); err != nil {
					return fmt.Errorf(
						"store: restore market-data instance %q: %w",
						inst.ExternalID,
						err,
					)
				}
			}
		}
		storedCredentials, err := rt.connector.Seal(
			marketDataInstanceTable,
			marketDataCredentialsColumn,
			inst.ExternalID.String(),
			credentials,
		)
		if err != nil {
			return err
		}
		if exists {
			if _, err := rt.tx.ExecContext(
				ctx,
				`UPDATE market_data_instance
				 SET provider = ?, label = ?, credentials = ?, enabled = ?
				 WHERE external_id = ?`,
				inst.Provider, inst.Label, storedCredentials, inst.Enabled,
				inst.ExternalID.Bytes(),
			); err != nil {
				return fmt.Errorf(
					"store: restore market-data instance %q: %w",
					inst.ExternalID,
					err,
				)
			}
		} else if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO market_data_instance
			 (external_id, provider, label, credentials, enabled)
			 VALUES (?, ?, ?, ?, ?)`,
			inst.ExternalID.Bytes(), inst.Provider, inst.Label,
			storedCredentials, inst.Enabled,
		); err != nil {
			return fmt.Errorf(
				"store: restore market-data instance %q: %w",
				inst.ExternalID,
				err,
			)
		}
		rt.applyRuntime(backup.SectionMarketData, 1)
	}

	// Instruments resolve their instance by the preserved external id and their
	// asset by code; they upsert on (instance, external_symbol).
	for _, instr := range data.MarketDataInstruments {
		if err := restoreValidationError(domain.ValidateMarketDataInstrument(domain.MarketDataInstrument{
			Instance:       instr.Instance,
			ExternalSymbol: instr.ExternalSymbol,
			BaseAsset:      instr.BaseAsset,
			QuoteAsset:     instr.QuoteAsset,
			ManualPrice:    instr.ManualPrice,
			Enabled:        instr.Enabled,
		})); err != nil {
			return fmt.Errorf(
				"store: restore market-data instrument %q/%q: %w",
				instr.Instance,
				instr.ExternalSymbol,
				err,
			)
		}
		instanceID, err := ResolveInstanceID(ctx, rt.tx, instr.Instance)
		if err != nil {
			return err
		}
		baseID, err := ResolveAssetID(ctx, rt.tx, instr.BaseAsset)
		if err != nil {
			return err
		}
		quoteID, err := ResolveAssetID(ctx, rt.tx, instr.QuoteAsset)
		if err != nil {
			return err
		}
		exists, err := rowExists(
			ctx, rt.tx,
			`SELECT 1 FROM market_data_instrument WHERE instance_id = ? AND external_symbol = ?`,
			instanceID, instr.ExternalSymbol,
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionMarketData, exists) {
			continue
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO market_data_instrument
			 (instance_id, external_symbol, base_asset_id, quote_asset_id, enabled, manual_price)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT(instance_id, external_symbol) DO UPDATE SET
			   base_asset_id = excluded.base_asset_id,
			   quote_asset_id = excluded.quote_asset_id,
			   enabled = excluded.enabled,
			   manual_price = excluded.manual_price`,
			instanceID, instr.ExternalSymbol, baseID, quoteID,
			instr.Enabled, instr.ManualPrice,
		); err != nil {
			return fmt.Errorf(
				"store: restore market-data instrument %q/%q: %w",
				instr.Instance,
				instr.ExternalSymbol,
				err,
			)
		}
		rt.applyRuntime(backup.SectionMarketData, 1)
	}
	return nil
}

func restoredMarketDataInstance(
	archived backup.MarketDataInstance, credentials string,
) domain.MarketDataInstance {
	return domain.MarketDataInstance{
		ExternalID:  archived.ExternalID,
		Provider:    archived.Provider,
		Label:       archived.Label,
		Credentials: credentials,
		Enabled:     archived.Enabled,
	}
}

func (rt *restoreTx) openArchivedMarketDataCredentials(
	archived backup.MarketDataInstance,
) ([]byte, error) {
	if rt.credentialForm == backup.CredentialFormPlaintext {
		return append([]byte(nil), archived.Credentials...), nil
	}
	credentials, err := rt.connector.Open(
		rt.sourceRealm,
		marketDataInstanceTable,
		marketDataCredentialsColumn,
		archived.ExternalID.String(),
		archived.Credentials,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"store: open archived market-data credentials for row %q: %w",
			archived.ExternalID,
			err,
		)
	}
	return credentials, nil
}

func (rt *restoreTx) restoreTrading(ctx context.Context, data backup.Data) error {
	archivedPolicies := make(map[domain.ExternalID]bool, len(data.TestExecutionPolicies))
	for _, policy := range data.TestExecutionPolicies {
		if archivedPolicies[policy.Connection] {
			return fmt.Errorf("store: duplicate test policy for connection %s: %w", policy.Connection, domain.ErrInvalid)
		}
		archivedPolicies[policy.Connection] = true
	}
	for _, archived := range data.TradingConnections {
		if archived.ExternalID.IsZero() {
			return fmt.Errorf(
				"store: restore trading connection %q external id: %w",
				archived.Label, domain.ErrInvalid,
			)
		}
		classifier, err := rt.connector.ExecutionPolicyProviders()
		if err != nil {
			return err
		}
		class, err := domain.ProviderSupportsExecutionPolicy(classifier, archived.Provider)
		if err != nil {
			return err
		}
		if class != archivedPolicies[archived.ExternalID] {
			return fmt.Errorf("store: archived connection %s policy does not match provider capability %t: %w", archived.ExternalID, class, domain.ErrInvalid)
		}
		exists, err := rowExists(
			ctx, rt.tx,
			`SELECT 1 FROM trading_connection WHERE external_id = ?`,
			archived.ExternalID.Bytes(),
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionTrading, exists) {
			continue
		}

		credentials, openErr := rt.openArchivedTradingCredentials(archived)
		enabled := archived.Enabled
		if openErr != nil {
			if rt.connector.Logger != nil {
				rt.connector.Logger.Error(
					"open archived trading credentials; restoring connection disabled",
					"connection_id", archived.ExternalID.String(),
					"error", openErr,
				)
			}
			credentials = []byte("{}")
			enabled = false
			rt.summary.TradingCredentialsUnavailable = append(
				rt.summary.TradingCredentialsUnavailable, archived.Label,
			)
		} else if rt.disableTradingConnections && enabled {
			enabled = false
			rt.summary.TradingDisabledNonRelease = append(
				rt.summary.TradingDisabledNonRelease, archived.Label,
			)
		}
		connection := domain.TradingConnection{
			ExternalID:    archived.ExternalID,
			Provider:      archived.Provider,
			Label:         archived.Label,
			Mode:          archived.Mode,
			VenueIdentity: archived.VenueIdentity,
			FeeAccount:    archived.FeeAccount,
			Credentials:   string(credentials),
			Enabled:       enabled,
		}
		if err := restoreValidationError(
			domain.ValidateTradingConnection(connection),
		); err != nil {
			return fmt.Errorf(
				"store: restore trading connection %q: %w",
				connection.ExternalID, err,
			)
		}
		var feeAccountID any
		if connection.FeeAccount != "" {
			resolved, err := ResolveAccountID(ctx, rt.tx, connection.FeeAccount)
			if err != nil {
				if errors.Is(err, domain.ErrInvalid) {
					return fmt.Errorf(
						"store: restore trading connection %q fee account %q "+
							"is missing; include that account in the %q section: %w",
						connection.ExternalID, connection.FeeAccount,
						backup.SectionAccountsGroups, domain.ErrInvalid,
					)
				}
				return err
			}
			feeAccountID = resolved
		}
		storedCredentials, err := rt.connector.Seal(
			tradingConnectionTable,
			tradingCredentialsColumn,
			connection.ExternalID.String(),
			credentials,
		)
		if err != nil {
			return err
		}
		if exists {
			_, err = rt.tx.ExecContext(
				ctx,
				`UPDATE trading_connection
				 SET provider = ?, label = ?, mode = ?, venue_identity = ?,
				     fee_account_id = ?, credentials = ?, enabled = ?
				 WHERE external_id = ?`,
				connection.Provider, connection.Label, connection.Mode,
				connection.VenueIdentity, feeAccountID, storedCredentials,
				connection.Enabled, connection.ExternalID.Bytes(),
			)
		} else {
			_, err = rt.tx.ExecContext(
				ctx,
				`INSERT INTO trading_connection
				 (external_id, provider, label, mode, venue_identity,
				  fee_account_id, credentials, enabled)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				connection.ExternalID.Bytes(), connection.Provider,
				connection.Label, connection.Mode, connection.VenueIdentity,
				feeAccountID, storedCredentials, connection.Enabled,
			)
		}
		if err != nil {
			return fmt.Errorf(
				"store: restore trading connection %q: %w",
				connection.ExternalID, err,
			)
		}
		if err := rt.affectTradingConnection(ctx, connection.ExternalID); err != nil {
			return err
		}
		rt.applyRuntime(backup.SectionTrading, 1)
	}

	if err := rt.restoreTestExecutionPolicies(ctx, data); err != nil {
		return err
	}
	if err := rt.restoreTradingInstruments(ctx, data.TradingInstruments); err != nil {
		return err
	}
	if err := rt.restoreTradingAccess(ctx, data.TradingAccess); err != nil {
		return err
	}
	if err := rt.validateTradingAccessFeeAccounts(ctx); err != nil {
		return err
	}
	return rt.restoreVenueOrders(ctx, data.VenueOrders)
}

func (rt *restoreTx) restoreTestExecutionPolicies(ctx context.Context, data backup.Data) error {

	for _, archived := range data.TestExecutionPolicies {
		state, err := DecodeStoredTestExecutionPolicy(archived.Revision, string(archived.Rules))
		if err != nil {
			return fmt.Errorf("store: restore test policy for connection %s: %w", archived.Connection, err)
		}
		canonical := dto.ToTestExecutionPolicyStateDTO(archived.Connection, state)
		rules, err := json.Marshal(canonical.Rules)
		if err != nil {
			return fmt.Errorf("store: encode restored test policy for connection %s: %w", archived.Connection, err)
		}
		id, class, err := ExecutionPolicyConnection(ctx, rt.tx, archived.Connection, rt.connector.ExecutionPolicyProviders)
		if err != nil {
			return err
		}
		if !class {
			return fmt.Errorf("store: restore test policy for venue connection %s: %w", archived.Connection, domain.ErrExecutionPolicyUnsupported)
		}
		exists, err := rowExists(ctx, rt.tx,
			`SELECT 1 FROM trading_test_policy WHERE connection_id = ?`, id)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionTrading, exists) {
			continue
		}
		if _, err := rt.tx.ExecContext(ctx,
			`INSERT INTO trading_test_policy (connection_id, revision, rules) VALUES (?, ?, ?)
			 ON CONFLICT (connection_id) DO UPDATE SET revision = excluded.revision, rules = excluded.rules`,
			id, archived.Revision, string(rules),
		); err != nil {
			return fmt.Errorf("store: restore test policy for connection %s: %w", archived.Connection, err)
		}
		rt.applyRuntime(backup.SectionTrading, 1)
	}

	// Check the resulting rows even in insert-missing mode, and when only a
	// child row in the archive addresses an existing connection.
	affected := make(map[domain.ExternalID]bool)
	for _, connection := range data.TradingConnections {
		affected[connection.ExternalID] = true
	}
	for _, policy := range data.TestExecutionPolicies {
		affected[policy.Connection] = true
	}
	for _, instrument := range data.TradingInstruments {
		affected[instrument.Connection] = true
	}
	for _, access := range data.TradingAccess {
		affected[access.Connection] = true
	}
	for _, order := range data.VenueOrders {
		affected[order.Connection] = true
	}
	for connection := range affected {
		id, class, err := ExecutionPolicyConnection(ctx, rt.tx, connection, rt.connector.ExecutionPolicyProviders)
		if errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("store: restore policy validation references missing trading connection %q; include that connection in the %q section: %w",
				connection, backup.SectionTrading, domain.ErrInvalid)
		}
		if err != nil {
			return err
		}
		if class {
			if _, err := ReadTestExecutionPolicy(ctx, rt.tx, id, connection); err != nil {
				return err
			}
		} else {
			exists, err := rowExists(ctx, rt.tx,
				`SELECT 1 FROM trading_test_policy WHERE connection_id = ?`, id)
			if err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("store: venue connection %s has a test policy: %w", connection, domain.ErrExecutionPolicyUnsupported)
			}
		}
	}
	return nil
}

func (rt *restoreTx) restoreTradingInstruments(
	ctx context.Context, instruments []backup.TradingInstrument,
) error {
	for _, archived := range instruments {
		instrument := domain.TradingInstrument{
			Connection:     archived.Connection,
			ExternalSymbol: archived.ExternalSymbol,
			BaseAsset:      archived.BaseAsset,
			QuoteAsset:     archived.QuoteAsset,
			Enabled:        archived.Enabled,
		}
		if err := restoreValidationError(
			domain.ValidateTradingInstrument(instrument),
		); err != nil {
			return fmt.Errorf(
				"store: restore trading instrument %q/%q: %w",
				instrument.Connection, instrument.ExternalSymbol, err,
			)
		}
		connectionID, err := rt.restoreTradingConnectionID(
			ctx, instrument.Connection, "trading instrument",
		)
		if err != nil {
			return err
		}
		baseID, err := ResolveAssetID(ctx, rt.tx, instrument.BaseAsset)
		if err != nil {
			return fmt.Errorf(
				"store: restore trading instrument %q/%q base asset %q; "+
					"include that asset in the archive: %w",
				instrument.Connection, instrument.ExternalSymbol,
				instrument.BaseAsset, err,
			)
		}
		quoteID, err := ResolveAssetID(ctx, rt.tx, instrument.QuoteAsset)
		if err != nil {
			return fmt.Errorf(
				"store: restore trading instrument %q/%q quote asset %q; "+
					"include that asset in the archive: %w",
				instrument.Connection, instrument.ExternalSymbol,
				instrument.QuoteAsset, err,
			)
		}
		exists, err := rowExists(
			ctx, rt.tx,
			`SELECT 1 FROM trading_instrument
			 WHERE connection_id = ? AND external_symbol = ?`,
			connectionID, instrument.ExternalSymbol,
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionTrading, exists) {
			continue
		}
		if err := RequireTradingInstrumentChange(ctx, rt.tx, connectionID, instrument.ExternalSymbol, &instrument); err != nil {
			return err
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO trading_instrument
			 (connection_id, external_symbol, base_asset_id, quote_asset_id, enabled)
			 VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(connection_id, external_symbol) DO UPDATE SET
			   base_asset_id = excluded.base_asset_id,
			   quote_asset_id = excluded.quote_asset_id,
			   enabled = excluded.enabled`,
			connectionID, instrument.ExternalSymbol, baseID, quoteID,
			instrument.Enabled,
		); err != nil {
			return fmt.Errorf(
				"store: restore trading instrument %q/%q: %w",
				instrument.Connection, instrument.ExternalSymbol, err,
			)
		}
		rt.applyRuntime(backup.SectionTrading, 1)
	}
	return nil
}

func (rt *restoreTx) restoreTradingAccess(
	ctx context.Context, accesses []backup.TradingAccess,
) error {
	for _, archived := range accesses {
		access := domain.TradingAccess{
			Account:      archived.Account,
			AccountGroup: archived.AccountGroup,
			Connection:   archived.Connection,
			VenueAccount: archived.VenueAccount,
		}
		if err := restoreValidationError(domain.ValidateTradingAccess(access)); err != nil {
			return fmt.Errorf(
				"store: restore trading access %q/%q: %w",
				access.SubjectLabel(), access.Connection, err,
			)
		}
		accountID, groupID, err := ResolveSubjectIDs(
			ctx, rt.tx, access.Account, access.AccountGroup,
		)
		if err != nil {
			if !errors.Is(err, domain.ErrInvalid) {
				return err
			}
			if access.AccountGroup != "" {
				return fmt.Errorf(
					"store: restore trading access %q/%q account group is "+
						"missing; include that group in the %q section: %w",
					access.AccountGroup, access.Connection,
					backup.SectionAccountsGroups, domain.ErrInvalid,
				)
			}
			return fmt.Errorf(
				"store: restore trading access %q/%q account is missing; "+
					"include that account in the %q section: %w",
				access.Account, access.Connection,
				backup.SectionAccountsGroups, domain.ErrInvalid,
			)
		}
		connectionID, err := rt.restoreTradingConnectionID(
			ctx, access.Connection, "trading access",
		)
		if err != nil {
			return err
		}
		exists, err := rowExists(
			ctx, rt.tx,
			`SELECT 1 FROM trading_access
			 WHERE connection_id = ? AND account_id IS NOT DISTINCT FROM ? AND account_group_id IS NOT DISTINCT FROM ?`,
			connectionID, accountID, groupID,
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionTrading, exists) {
			continue
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO trading_access
			 (account_id, account_group_id, connection_id, venue_account)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT (
			   connection_id, COALESCE(account_id, 0), COALESCE(account_group_id, 0)
			 ) DO UPDATE SET venue_account = excluded.venue_account`,
			accountID, groupID, connectionID, access.VenueAccount,
		); err != nil {
			return fmt.Errorf(
				"store: restore trading access %q/%q: %w",
				access.SubjectLabel(), access.Connection, err,
			)
		}
		if access.AccountGroup != "" {
			accounts, err := TradingGroupAccounts(ctx, rt.tx, groupID)
			if err != nil {
				return err
			}
			for _, account := range accounts {
				rt.isolationAccounts[account] = true
			}
		} else {
			rt.isolationAccounts[access.Account] = true
		}
		rt.applyRuntime(backup.SectionTrading, 1)
	}
	return nil
}

// validateTradingAccessFeeAccounts keeps the node's fee-account grant rule on
// restore: it replays the final grants of each connection without a fee
// Account through domain.ValidateTradingAccessWithoutFeeAccount, each against
// the grants before it, and asks the provider lookup only when the rule
// refuses one. It reads the final table state, so a target connection or grant
// the restore kept counts like an archived one in every mode.
func (rt *restoreTx) validateTradingAccessFeeAccounts(ctx context.Context) (resultErr error) {
	rows, err := rt.tx.QueryContext(
		ctx,
		`SELECT c.external_id, c.label, c.provider
		 FROM trading_connection c
		 WHERE c.fee_account_id IS NULL
		   AND EXISTS (
		     SELECT 1 FROM trading_access a WHERE a.connection_id = c.id
		   )
		 ORDER BY c.label`,
	)
	if err != nil {
		return fmt.Errorf("store: restore trading connections without a fee account: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	type feeLessConnection struct {
		id              domain.ExternalID
		label, provider string
	}
	connections := make([]feeLessConnection, 0)
	for rows.Next() {
		var (
			connection feeLessConnection
			rawID      []byte
		)
		if err := rows.Scan(&rawID, &connection.label, &connection.provider); err != nil {
			return fmt.Errorf("store: scan restored trading connection: %w", err)
		}
		if connection.id, err = domain.ExternalIDFromBytes(rawID); err != nil {
			return fmt.Errorf("store: decode restored trading connection external id: %v", err)
		}
		connections = append(connections, connection)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: iterate restored trading connections: %w", err)
	}

	for _, connection := range connections {
		listed, err := ListTradingAccessForConnection(ctx, rt.tx, connection.id)
		if err != nil {
			return err
		}
		grants := make([]domain.TradingAccess, 0, len(listed))
		for _, row := range listed {
			refused := domain.ValidateTradingAccessWithoutFeeAccount(row.Access, grants)
			if refused == nil {
				grants = append(grants, row.Access)
				continue
			}
			subject := row.Access.SubjectLabel()
			if rt.tradingProviderRequiresFeeAccount == nil {
				return fmt.Errorf(
					"store: restore trading connection %q without a fee account "+
						"holds grant %q, and the restore cannot check whether "+
						"provider %q needs one",
					connection.label, subject, connection.provider,
				)
			}
			required, err := rt.tradingProviderRequiresFeeAccount(connection.provider)
			if err != nil {
				return fmt.Errorf(
					"store: restore trading connection %q provider %q: %w",
					connection.label, connection.provider, err,
				)
			}
			if required {
				return fmt.Errorf(
					"store: restore trading connection %q: grant %q needs the "+
						"connection's fee account; the archived connection must "+
						"carry it, or an insert_missing restore must keep an "+
						"existing connection that has one: %w",
					connection.label, subject, refused,
				)
			}
			break
		}
	}
	return nil
}

func (rt *restoreTx) restoreOrderReviews(ctx context.Context, reviews []backup.OrderReview) error {
	for _, archived := range reviews {
		if archived.Mode != domain.SubmitModeHold && archived.Mode != domain.SubmitModeImmediate {
			return fmt.Errorf("store: restore %s order review %q: unknown review mode %q: %w", backup.SectionActivityHistory, archived.Order, archived.Mode, domain.ErrInvalid)
		}
		orderID, err := LookupOrderID(ctx, rt.tx, archived.Order)
		if err != nil {
			return fmt.Errorf("store: restore %s order review %q: %w", backup.SectionActivityHistory, archived.Order, err)
		}
		review := domain.OrderReview{Mode: archived.Mode, Held: *archived.Held}
		if !archived.Connection.IsZero() {
			review.Destination = &domain.TradingDestination{
				Connection: archived.Connection, VenueAccount: archived.VenueAccount, Route: archived.Route,
			}
		} else if archived.VenueAccount != "" || archived.Route != "" {
			return fmt.Errorf("store: restore %s order review %q has destination without connection: %w", backup.SectionActivityHistory, archived.Order, domain.ErrInvalid)
		}
		resolved, err := ResolveOrderReview(ctx, rt.dictionaries, rt.tx, archived.Order, review)
		if err != nil {
			return fmt.Errorf("store: restore %s order review %q: %w", backup.SectionActivityHistory, archived.Order, err)
		}
		if rt.mode == backup.RestoreModeInsertMissing && !rt.restoredOrders[archived.Order] {
			rt.summary.AddSkipped(backup.SectionActivityHistory, 1)
			continue
		}
		if err := InsertOrderReview(ctx, rt.tx, orderID, archived.Order, resolved); err != nil {
			return fmt.Errorf("store: restore %s order review %q: %w", backup.SectionActivityHistory, archived.Order, err)
		}
		rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	}
	return nil
}

func (rt *restoreTx) restoreVenueOrders(
	ctx context.Context, venueOrders []backup.VenueOrder,
) error {
	for _, archived := range venueOrders {
		venueOrder := domain.VenueOrder{
			Order:         archived.Order,
			Connection:    archived.Connection,
			VenueAccount:  archived.VenueAccount,
			Route:         archived.Route,
			ClientOrderID: archived.ClientOrderID,
			SendAttempted: archived.SendAttempted,
			VenueOrderID:  archived.VenueOrderID,
			CreatedAt:     archived.CreatedAt,
		}
		if err := restoreValidationError(domain.ValidateVenueOrder(venueOrder)); err != nil {
			return fmt.Errorf(
				"store: restore venue-order link for order %q: %w",
				venueOrder.Order, err,
			)
		}
		orderID, err := rt.restoreVenueOrderOrderID(ctx, venueOrder.Order)
		if err != nil {
			return err
		}
		connectionID, err := rt.restoreTradingConnectionID(
			ctx, venueOrder.Connection, "venue-order link",
		)
		if err != nil {
			return err
		}
		exists, err := rowExists(
			ctx, rt.tx, `SELECT 1 FROM venue_order WHERE order_id = ?`, orderID,
		)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionTrading, exists) {
			continue
		}
		var venueOrderID any
		if venueOrder.VenueOrderID != "" {
			venueOrderID = venueOrder.VenueOrderID
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO venue_order
			 (order_id, connection_id, venue_account, route, client_order_id,
			  send_attempted, venue_order_id, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(order_id) DO UPDATE SET
			   connection_id = excluded.connection_id,
			   venue_account = excluded.venue_account,
			   route = excluded.route,
			   client_order_id = excluded.client_order_id,
			   send_attempted = excluded.send_attempted,
			   venue_order_id = excluded.venue_order_id,
			   created_at = excluded.created_at`,
			orderID, connectionID, venueOrder.VenueAccount, venueOrder.Route,
			venueOrder.ClientOrderID, venueOrder.SendAttempted, venueOrderID,
			TimeString(venueOrder.CreatedAt),
		); err != nil {
			return fmt.Errorf(
				"store: restore venue-order link for order %q and connection %q: %w",
				venueOrder.Order, venueOrder.Connection, err,
			)
		}
		rt.applyRuntime(backup.SectionTrading, 1)
	}
	return nil
}

func (rt *restoreTx) openArchivedTradingCredentials(
	archived backup.TradingConnection,
) ([]byte, error) {
	if rt.credentialForm == backup.CredentialFormPlaintext {
		return append([]byte(nil), archived.Credentials...), nil
	}
	credentials, err := rt.connector.Open(
		rt.sourceRealm,
		tradingConnectionTable,
		tradingCredentialsColumn,
		archived.ExternalID.String(),
		archived.Credentials,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"store: open archived trading credentials for row %q: %w",
			archived.ExternalID,
			err,
		)
	}
	return credentials, nil
}

func (rt *restoreTx) restoreTradingConnectionID(
	ctx context.Context, id domain.ExternalID, owner string,
) (int64, error) {
	connectionID, err := ResolveTradingConnectionID(ctx, rt.tx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return 0, fmt.Errorf(
			"store: restore %s references missing trading connection %q; "+
				"include that connection in the %q section: %w",
			owner, id, backup.SectionTrading, domain.ErrInvalid,
		)
	}
	return connectionID, err
}

func (rt *restoreTx) restoreVenueOrderOrderID(
	ctx context.Context, id domain.ExternalID,
) (int64, error) {
	orderID, err := LookupOrderID(ctx, rt.tx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return 0, fmt.Errorf(
			"store: restore venue-order link references missing order %q; "+
				"include that order in the %q section: %w",
			id, backup.SectionActivityHistory, domain.ErrInvalid,
		)
	}
	return orderID, err
}

// restoreGeneralSettings restores the MCP access overrides, the realm settings
// and the signing keys. Signing keys are dictionary support rows referenced by
// order approvals through key_id, so they must land before activity history.
func (rt *restoreTx) restoreGeneralSettings(ctx context.Context, data backup.Data) error {
	if err := restoreValidationError(validateRestoredSigningKeys(data.SigningKeys)); err != nil {
		return err
	}
	for _, entry := range data.Settings {
		if entry.Key == domain.SettingKeyNoESign {
			if _, err := domain.ParseNoESign(entry.Value); err != nil {
				return fmt.Errorf("store: restore setting %q: %w", entry.Key, err)
			}
		}
		if entry.Key == domain.SettingKeyDuplicateOrders {
			if _, err := domain.StoredDuplicateOrderLimit(entry.Value, true); err != nil {
				return fmt.Errorf("store: restore setting %q: %w", entry.Key, domain.ErrInvalid)
			}
		}
		if entry.Key == domain.SettingKeySpotFundsLimitMode {
			if err := restoreValidationError(domain.ValidateSpotFundsLimitMode(
				domain.SpotFundsLimitMode(entry.Value),
			)); err != nil {
				return fmt.Errorf("store: restore setting %q: %w", entry.Key, err)
			}
		}
	}
	for command, enabled := range data.McpAccess {
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM mcp_access WHERE command = ?`, command)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionGeneralSettings, exists) {
			continue
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO mcp_access (command, enabled) VALUES (?, ?)
			 ON CONFLICT(command) DO UPDATE SET enabled = excluded.enabled`,
			command, enabled,
		); err != nil {
			return fmt.Errorf("store: restore mcp access %q: %w", command, err)
		}
		rt.summary.AddApplied(backup.SectionGeneralSettings, 1)
	}
	for _, entry := range data.Settings {
		exists, err := rowExists(ctx, rt.tx, `SELECT 1 FROM setting WHERE key = ?`, entry.Key)
		if err != nil {
			return err
		}
		if rt.skip(backup.SectionGeneralSettings, exists) {
			continue
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO setting (key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			entry.Key, entry.Value,
		); err != nil {
			return fmt.Errorf("store: restore setting %q: %w", entry.Key, err)
		}
		rt.summary.AddApplied(backup.SectionGeneralSettings, 1)
	}
	for _, key := range data.SigningKeys {
		var targetPublicKey []byte
		err := rt.tx.QueryRowContext(
			ctx, `SELECT public_key FROM signing_key WHERE key_id = ?`, key.KeyID,
		).Scan(&targetPublicKey)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: read signing key %q before restore: %w", key.KeyID, err)
		}
		if exists && !bytes.Equal(targetPublicKey, key.PublicKey) {
			return fmt.Errorf(
				"store: restore signing key %q: public key conflicts with target identity: %w",
				key.KeyID,
				domain.ErrInvalid,
			)
		}
		if rt.skip(backup.SectionGeneralSettings, exists) {
			continue
		}
		if exists {
			if _, err := rt.tx.ExecContext(
				ctx,
				`UPDATE signing_key
				 SET alg = ?, public_key = ?, created_at = ?
				 WHERE key_id = ?`,
				key.Alg, key.PublicKey,
				TimeString(key.CreatedAt), key.KeyID,
			); err != nil {
				return fmt.Errorf("store: restore signing key %q: %w", key.KeyID, err)
			}
		} else {
			privateKey, err := rt.connector.Seal(
				signingKeyTable, signingPrivateKeyColumn, key.KeyID, []byte{},
			)
			if err != nil {
				return err
			}
			if _, err := rt.tx.ExecContext(
				ctx,
				`INSERT INTO signing_key
				 (key_id, alg, private_key, public_key, created_at, active)
				 VALUES (?, ?, ?, ?, ?, ?)`,
				key.KeyID, key.Alg, privateKey, key.PublicKey,
				TimeString(key.CreatedAt), false,
			); err != nil {
				return fmt.Errorf("store: restore signing key %q: %w", key.KeyID, err)
			}
		}
		rt.summary.AddApplied(backup.SectionGeneralSettings, 1)
	}
	return nil
}

func validateRestoredSigningKeys(keys []backup.SigningKey) error {
	for _, key := range keys {
		if err := validateRestoredSigningKey(key); err != nil {
			return fmt.Errorf(
				"store: restore %s signing key %q: %w",
				backup.SectionGeneralSettings,
				key.KeyID,
				err,
			)
		}
	}
	return nil
}

func validateRestoredSigningKey(key backup.SigningKey) error {
	if key.CreatedAt.IsZero() {
		return fmt.Errorf("created at is required: %w", domain.ErrInvalid)
	}
	if key.Alg != fwsigning.AlgEd25519 {
		return fmt.Errorf("algorithm %q: %w", key.Alg, domain.ErrInvalid)
	}
	if len(key.PublicKey) != ed25519.PublicKeySize {
		return fmt.Errorf(
			"public key length %d, want %d: %w",
			len(key.PublicKey),
			ed25519.PublicKeySize,
			domain.ErrInvalid,
		)
	}
	return nil
}

// restoreActivity restores adjustments, orders (with approvals), order events,
// execution reports and trades while resolving portable links. Orders land
// before events, reports land after their events, and report-event links land
// after both parent rows exist.
func (rt *restoreTx) restoreActivity(ctx context.Context, data backup.Data) error {
	for _, adj := range data.Adjustments {
		if err := rt.restoreAdjustment(ctx, adj); err != nil {
			return err
		}
	}
	for _, rec := range data.Orders {
		if err := rt.restoreOrder(ctx, rec); err != nil {
			return err
		}
	}
	for _, ev := range data.OrderEvents {
		if err := rt.restoreOrderEvent(ctx, ev); err != nil {
			return err
		}
	}
	for _, report := range data.ExecutionReports {
		if err := rt.restoreExecutionReport(ctx, report); err != nil {
			return err
		}
	}
	for _, link := range data.ExecutionReportEvents {
		if err := rt.restoreExecutionReportEvent(ctx, link); err != nil {
			return err
		}
	}
	for _, t := range data.Trades {
		if err := rt.restoreTrade(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

func restoreOptionalDecimal(field, value string) error {
	if value != "" {
		if err := domain.ValidateDecimal(value); err != nil {
			return fmt.Errorf("%s: %w", field, restoreValidationError(err))
		}
	}
	return nil
}

func validateRestoredAdjustment(rec domain.AccountAdjustmentRecord) error {
	if err := rec.Request.ValidateDecimals(domain.ValidateDecimal); err != nil {
		return restoreValidationError(err)
	}
	if a := rec.Accepted; a != nil {
		for _, field := range []struct{ name, value string }{
			{"balance delta", a.BalanceDelta}, {"balance result", a.BalanceResult},
			{"held delta", a.HeldDelta}, {"held result", a.HeldResult},
			{"incoming delta", a.IncomingDelta}, {"incoming result", a.IncomingResult},
			{"realized P&L delta", a.RealizedPnlDelta}, {"realized P&L result", a.RealizedPnlResult},
			{"average entry price", a.AverageEntryPrice},
		} {
			if err := restoreOptionalDecimal(field.name, field.value); err != nil {
				return err
			}
		}
	}
	return restoreValidationError(validateAdjustmentProceeds(rec))
}

func validateRestoredFill(quantity, price, lock, leaves string, commission *domain.Commission) error {
	if err := restoreOptionalDecimal("fill quantity", quantity); err != nil {
		return err
	}
	if err := restoreOptionalDecimal("fill price", price); err != nil {
		return err
	}
	if err := restoreOptionalDecimal("lock price", lock); err != nil {
		return err
	}
	if leaves != "" {
		if err := domain.ValidateLeavesQuantity(leaves); err != nil {
			return restoreValidationError(err)
		}
	}
	return restoreValidationError(ValidateCommission(commission))
}

func (rt *restoreTx) restoreAdjustment(
	ctx context.Context, rec domain.AccountAdjustmentRecord,
) error {
	accountID, err := ResolveAccountID(ctx, rt.tx, rec.Account)
	if err != nil {
		return err
	}
	assetID, err := ResolveAssetID(ctx, rt.tx, rec.Asset)
	if err != nil {
		return err
	}
	principalID, err := ResolveOptionalPrincipalID(ctx, rt.tx, rec.Principal)
	if err != nil {
		return err
	}
	// An archive adjustment without a known type is refused on every restore
	// path, including one that would skip the row as already present.
	typeID, err := AdjustmentTypeID(rt.dictionaries, rec.Request.Type)
	if err != nil {
		return fmt.Errorf(
			"store: restore %s adjustment %q type: %w",
			backup.SectionActivityHistory,
			rec.ExternalID,
			restoreValidationError(err),
		)
	}
	if err := validateRestoredAdjustment(rec); err != nil {
		return fmt.Errorf("store: restore %s adjustment %q: %w", backup.SectionActivityHistory, rec.ExternalID, err)
	}
	exists, err := rowExists(
		ctx, rt.tx, `SELECT 1 FROM adjustment WHERE external_id = ?`, rec.ExternalID.Bytes(),
	)
	if err != nil {
		return err
	}
	if rt.skipMachine(backup.SectionActivityHistory, exists) {
		return nil
	}
	reqJSON, err := json.Marshal(rec.Request)
	if err != nil {
		return fmt.Errorf("store: restore adjustment request: %w", err)
	}
	outcomeJSON, err := MarshalAdjustmentOutcome(rec)
	if err != nil {
		return err
	}
	if err := requireProvenance("adjustment", rec.Source, rec.At); err != nil {
		return fmt.Errorf(
			"store: restore %s adjustment %q: %w",
			backup.SectionActivityHistory,
			rec.ExternalID,
			err,
		)
	}
	sourceID, err := rt.dictionaries.id(sourceKindTable, "source", string(rec.Source))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s adjustment %q source: %w",
			backup.SectionActivityHistory,
			rec.ExternalID,
			err,
		)
	}
	statusID, err := rt.dictionaries.id(
		adjustmentStatusTable, "adjustment status", string(AdjustmentStatus(rec)),
	)
	if err != nil {
		return fmt.Errorf(
			"store: restore %s adjustment %q status: %w",
			backup.SectionActivityHistory,
			rec.ExternalID,
			err,
		)
	}
	if exists {
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM adjustment WHERE external_id = ?`, rec.ExternalID.Bytes()); err != nil {
			return fmt.Errorf("store: replace adjustment %q: %w", rec.ExternalID, err)
		}
	}
	if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO adjustment
		 (external_id, account_id, asset_id, principal_id, at, source_id, status_id, type_id, request, outcome)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ExternalID.Bytes(), accountID, assetID, principalID,
		TimeString(rec.At), sourceID, statusID, typeID,
		string(reqJSON), string(outcomeJSON),
	); err != nil {
		return fmt.Errorf("store: restore adjustment %q: %w", rec.ExternalID, err)
	}
	rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	return nil
}

func (rt *restoreTx) restoreOrder(ctx context.Context, rec backup.OrderRecord) error {
	o := rec.Order
	if err := restoreValidationError(domain.ValidateDecimal(o.AmountValue)); err != nil {
		return fmt.Errorf("store: restore %s order %q amount: %w", backup.SectionActivityHistory, o.ExternalID, err)
	}
	if err := restoreOptionalDecimal("price", o.Price); err != nil {
		return fmt.Errorf("store: restore %s order %q: %w", backup.SectionActivityHistory, o.ExternalID, err)
	}
	if _, err := domain.ParseOpenQuantity(o.ReservedQuantity); err != nil {
		return fmt.Errorf("store: restore %s order %q reservation: %w: %w",
			backup.SectionActivityHistory, o.ExternalID, err, domain.ErrInvalid)
	}
	if o.Leaves != "" {
		if err := restoreValidationError(domain.ValidateLeavesQuantity(o.Leaves)); err != nil {
			return fmt.Errorf(
				"store: restore %s order %q leaves: %w",
				backup.SectionActivityHistory,
				o.ExternalID,
				err,
			)
		}
	}
	accountID, err := ResolveAccountID(ctx, rt.tx, o.Account)
	if err != nil {
		return err
	}
	baseID, err := ResolveAssetID(ctx, rt.tx, o.BaseAsset)
	if err != nil {
		return err
	}
	quoteID, err := ResolveAssetID(ctx, rt.tx, o.QuoteAsset)
	if err != nil {
		return err
	}
	principalID, err := ResolveOptionalPrincipalID(ctx, rt.tx, o.Principal)
	if err != nil {
		return err
	}
	exists, err := rowExists(
		ctx, rt.tx, `SELECT 1 FROM order_record WHERE external_id = ?`, o.ExternalID.Bytes(),
	)
	if err != nil {
		return err
	}
	if rt.skipMachine(backup.SectionActivityHistory, exists) {
		return nil
	}
	if err := requireProvenance("order", o.Source, o.At); err != nil {
		return fmt.Errorf(
			"store: restore %s order %q: %w",
			backup.SectionActivityHistory,
			o.ExternalID,
			err,
		)
	}
	sourceID, err := rt.dictionaries.id(sourceKindTable, "source", string(o.Source))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s order %q source: %w",
			backup.SectionActivityHistory,
			o.ExternalID,
			err,
		)
	}
	sideID, err := rt.dictionaries.id(orderSideTable, "order side", string(o.Side))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s order %q side: %w",
			backup.SectionActivityHistory,
			o.ExternalID,
			err,
		)
	}
	amountKindID, err := rt.dictionaries.id(
		orderAmountKindTable, "order amount kind", string(o.AmountKind),
	)
	if err != nil {
		return fmt.Errorf(
			"store: restore %s order %q amount kind: %w",
			backup.SectionActivityHistory,
			o.ExternalID,
			err,
		)
	}
	statusID, err := rt.dictionaries.id(orderStatusTable, "order status", string(o.Status))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s order %q status: %w",
			backup.SectionActivityHistory,
			o.ExternalID,
			err,
		)
	}
	if exists && rt.mode == backup.RestoreModeReplaceAll {
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM order_record WHERE external_id = ?`, o.ExternalID.Bytes()); err != nil {
			return fmt.Errorf("store: replace order_record %q: %w", o.ExternalID, err)
		}
	}
	if exists && rt.mode == backup.RestoreModeOverwrite {
		if _, err := rt.tx.ExecContext(
			ctx,
			`UPDATE order_record
			 SET account_id = ?, base_asset_id = ?, quote_asset_id = ?, principal_id = ?,
			     at = ?, source_id = ?, side_id = ?, amount_kind_id = ?, amount_value = ?,
			     leaves_quantity = ?, reserved_quantity = ?, price = ?,
			     status_id = ?, drop_copy = ?, lock = ?
			 WHERE external_id = ?`,
			accountID, baseID, quoteID, principalID, TimeString(o.At), sourceID,
			sideID, amountKindID, o.AmountValue,
			o.Leaves, o.ReservedQuantity, o.Price,
			statusID, o.DropCopy, NullableBlob(o.Lock), o.ExternalID.Bytes(),
		); err != nil {
			return fmt.Errorf("store: restore order %q: %w", o.ExternalID, err)
		}
	} else if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO order_record
		 (external_id, account_id, base_asset_id, quote_asset_id, principal_id,
		  at, source_id, side_id, amount_kind_id, amount_value,
		  leaves_quantity, reserved_quantity, price, status_id, drop_copy, lock)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.ExternalID.Bytes(), accountID, baseID, quoteID, principalID,
		TimeString(o.At), sourceID, sideID, amountKindID,
		o.AmountValue, o.Leaves, o.ReservedQuantity, o.Price,
		statusID, o.DropCopy, NullableBlob(o.Lock),
	); err != nil {
		return fmt.Errorf("store: restore order %q: %w", o.ExternalID, err)
	}
	orderID, err := LookupOrderID(ctx, rt.tx, o.ExternalID)
	if err != nil {
		return err
	}
	if _, err := rt.tx.ExecContext(ctx, `DELETE FROM order_review WHERE order_id = ?`, orderID); err != nil {
		return fmt.Errorf("store: restore %s clear order review %q: %w", backup.SectionActivityHistory, o.ExternalID, err)
	}
	rt.restoredOrders[o.ExternalID] = true
	rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	return nil
}

func (rt *restoreTx) restoreOrderEvent(ctx context.Context, ev domain.OrderEvent) error {
	payload := ev.Payload
	if err := validateRestoredFill(payload.FillQuantity, payload.FillPrice, payload.FillLockPrice, payload.LeavesQuantity, payload.Commission); err != nil {
		return fmt.Errorf("store: restore %s order event %q: %w", backup.SectionActivityHistory, ev.ExternalID, err)
	}
	if report := payload.ExecutionReport; report != nil {
		if err := validateRestoredFill(report.FillQuantity, report.FillPrice, report.LockPrice, report.LeavesQuantity, report.Commission); err != nil {
			return fmt.Errorf("store: restore %s order event %q execution report: %w", backup.SectionActivityHistory, ev.ExternalID, err)
		}
	}
	orderID, err := LookupOrderID(ctx, rt.tx, ev.Order)
	if err != nil {
		return err
	}
	principalID, err := ResolveOptionalPrincipalID(ctx, rt.tx, ev.Principal)
	if err != nil {
		return err
	}
	exists, err := rowExists(
		ctx, rt.tx, `SELECT 1 FROM order_event WHERE external_id = ?`, ev.ExternalID.Bytes(),
	)
	if err != nil {
		return err
	}
	if rt.skipMachine(backup.SectionActivityHistory, exists) {
		return nil
	}
	payloadJSON, err := json.Marshal(ev.Payload)
	if err != nil {
		return fmt.Errorf("store: restore event payload: %w", err)
	}
	typeID, err := rt.dictionaries.id(orderEventTypeTable, "order event type", string(ev.Type))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s order event %q type: %w",
			backup.SectionActivityHistory,
			ev.ExternalID,
			err,
		)
	}
	if err := requireProvenance("order event", ev.Source, ev.At); err != nil {
		return fmt.Errorf(
			"store: restore %s order event %q: %w",
			backup.SectionActivityHistory,
			ev.ExternalID,
			err,
		)
	}
	sourceID, err := rt.dictionaries.id(sourceKindTable, "source", string(ev.Source))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s order event %q source: %w",
			backup.SectionActivityHistory,
			ev.ExternalID,
			err,
		)
	}
	if exists && rt.mode == backup.RestoreModeReplaceAll {
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM order_event WHERE external_id = ?`, ev.ExternalID.Bytes()); err != nil {
			return fmt.Errorf("store: replace order_event %q: %w", ev.ExternalID, err)
		}
	}
	if exists && rt.mode == backup.RestoreModeOverwrite {
		if _, err := rt.tx.ExecContext(
			ctx,
			`UPDATE order_event
			 SET order_id = ?, principal_id = ?, at = ?, type_id = ?, source_id = ?, payload = ?
			 WHERE external_id = ?`,
			orderID, principalID, TimeString(ev.At), typeID, sourceID,
			string(payloadJSON), ev.ExternalID.Bytes(),
		); err != nil {
			return fmt.Errorf("store: restore order event %q: %w", ev.ExternalID, err)
		}
	} else if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO order_event
		 (external_id, order_id, principal_id, at, type_id, source_id, payload)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ev.ExternalID.Bytes(), orderID, principalID, TimeString(ev.At),
		typeID, sourceID, string(payloadJSON),
	); err != nil {
		return fmt.Errorf("store: restore order event %q: %w", ev.ExternalID, err)
	}
	if err := rt.restoreEventAttestation(ctx, ev); err != nil {
		return err
	}
	rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	return nil
}

func (rt *restoreTx) restoreExecutionReport(
	ctx context.Context,
	report backup.ExecutionReportRecord,
) error {
	orderID, err := LookupOrderID(ctx, rt.tx, report.Order)
	if err != nil {
		return err
	}
	exists, err := rowExists(
		ctx,
		rt.tx,
		`SELECT 1 FROM execution_report WHERE external_id = ?`,
		report.ExternalID.Bytes(),
	)
	if err != nil {
		return err
	}
	if rt.skipMachine(backup.SectionActivityHistory, exists) {
		return nil
	}
	if err := RequireAt("execution report", report.At); err != nil {
		return fmt.Errorf(
			"store: restore %s execution report %q: %w",
			backup.SectionActivityHistory,
			report.ExternalID,
			err,
		)
	}
	if exists && rt.mode == backup.RestoreModeReplaceAll {
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM execution_report WHERE external_id = ?`, report.ExternalID.Bytes()); err != nil {
			return fmt.Errorf("store: replace execution_report %q: %w", report.ExternalID, err)
		}
	}
	if exists && rt.mode == backup.RestoreModeOverwrite {
		if _, err := rt.tx.ExecContext(
			ctx,
			`UPDATE execution_report SET order_id = ?, at = ? WHERE external_id = ?`,
			orderID,
			TimeString(report.At),
			report.ExternalID.Bytes(),
		); err != nil {
			return fmt.Errorf(
				"store: restore execution report %q: %w", report.ExternalID, err,
			)
		}
		// A portable report id may collide with a target report attached to a
		// different order. Keep target-only links only when they still satisfy the
		// report/event same-order invariant after the overwrite.
		if _, err := rt.tx.ExecContext(
			ctx,
			`DELETE FROM execution_report_event
			 WHERE report_id = (
			   SELECT id FROM execution_report WHERE external_id = ?
			 )
			 AND event_id IN (
			   SELECT id FROM order_event WHERE order_id <> ?
			 )`,
			report.ExternalID.Bytes(),
			orderID,
		); err != nil {
			return fmt.Errorf(
				"store: reconcile execution report %q links: %w",
				report.ExternalID,
				err,
			)
		}
	} else if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO execution_report (external_id, order_id, at) VALUES (?, ?, ?)`,
		report.ExternalID.Bytes(),
		orderID,
		TimeString(report.At),
	); err != nil {
		return fmt.Errorf(
			"store: restore execution report %q: %w", report.ExternalID, err,
		)
	}
	rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	return nil
}

func (rt *restoreTx) restoreExecutionReportEvent(
	ctx context.Context,
	link backup.ExecutionReportEventLink,
) error {
	var reportRowID, reportOrderID int64
	err := rt.tx.QueryRowContext(
		ctx,
		`SELECT id, order_id FROM execution_report WHERE external_id = ?`,
		link.Report.Bytes(),
	).Scan(&reportRowID, &reportOrderID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("execution report %q: %w", link.Report, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("store: resolve execution report %q: %w", link.Report, err)
	}
	eventRowID, err := LookupOrderEventID(ctx, rt.tx, link.Event)
	if err != nil {
		return err
	}
	var eventOrderID int64
	if err := rt.tx.QueryRowContext(
		ctx,
		`SELECT order_id FROM order_event WHERE id = ?`,
		eventRowID,
	).Scan(&eventOrderID); err != nil {
		return fmt.Errorf("store: resolve order for event %q: %w", link.Event, err)
	}
	if reportOrderID != eventOrderID {
		return fmt.Errorf(
			"execution report %q and event %q belong to different orders: %w",
			link.Report,
			link.Event,
			domain.ErrInvalid,
		)
	}
	exists, err := rowExists(
		ctx,
		rt.tx,
		`SELECT 1 FROM execution_report_event WHERE event_id = ?`,
		eventRowID,
	)
	if err != nil {
		return err
	}
	if rt.skipMachine(backup.SectionActivityHistory, exists) {
		return nil
	}
	if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO execution_report_event (report_id, event_id) VALUES (?, ?)
		 ON CONFLICT (event_id) DO UPDATE SET report_id = excluded.report_id`,
		reportRowID,
		eventRowID,
	); err != nil {
		return fmt.Errorf(
			"store: restore execution report %q event %q: %w",
			link.Report,
			link.Event,
			err,
		)
	}
	rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	return nil
}

// restoreEventAttestation writes the event's 1:1 attestation when present. The
// event's surrogate id is resolved after the event insert (replacement may
// have re-keyed it), then the attestation is upserted onto it, mirroring the
// former order-approval restore.
func (rt *restoreTx) restoreEventAttestation(
	ctx context.Context, ev domain.OrderEvent,
) error {
	if ev.Attestation == nil {
		return nil
	}
	eventID, err := LookupOrderEventID(ctx, rt.tx, ev.ExternalID)
	if err != nil {
		return err
	}
	att := ev.Attestation
	var signingKeyID sql.NullInt64
	if att.KeyID != "" {
		id, err := ResolveSigningKeyID(ctx, rt.tx, att.KeyID)
		if err != nil {
			return err
		}
		signingKeyID = sql.NullInt64{Int64: id, Valid: true}
	}
	algID, err := rt.dictionaries.id(attestationAlgTable, "attestation algorithm", att.Alg)
	if err != nil {
		return fmt.Errorf(
			"store: restore %s event attestation %q algorithm: %w",
			backup.SectionActivityHistory,
			ev.ExternalID,
			err,
		)
	}
	requestTypeID, err := rt.dictionaries.id(
		attestationRequestTypeTable, "attestation request type", string(att.RequestType),
	)
	if err != nil {
		return fmt.Errorf(
			"store: restore %s event attestation %q request type: %w",
			backup.SectionActivityHistory,
			ev.ExternalID,
			err,
		)
	}
	modeID, err := rt.dictionaries.id(attestationModeTable, "attestation mode", att.Mode)
	if err != nil {
		return fmt.Errorf(
			"store: restore %s event attestation %q mode: %w",
			backup.SectionActivityHistory,
			ev.ExternalID,
			err,
		)
	}
	if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO event_attestation
		 (event_id, signed_envelope, signing_key_id, alg_id, request_type_id, mode_id, issued_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(event_id) DO UPDATE SET
		   signed_envelope = excluded.signed_envelope,
		   signing_key_id = excluded.signing_key_id,
		   alg_id = excluded.alg_id,
		   request_type_id = excluded.request_type_id,
		   mode_id = excluded.mode_id,
		   issued_at = excluded.issued_at`,
		eventID, att.SignedEnvelope, signingKeyID, algID, requestTypeID, modeID, att.IssuedAt,
	); err != nil {
		return fmt.Errorf("store: restore event attestation %q: %w", ev.ExternalID, err)
	}
	return nil
}

func (rt *restoreTx) restoreTrade(ctx context.Context, t domain.Trade) error {
	if err := restoreValidationError(domain.ValidateDecimal(t.Quantity)); err != nil {
		return fmt.Errorf("store: restore trade %q quantity: %w", t.ExternalID, err)
	}
	if err := restoreValidationError(domain.ValidateDecimal(t.Price)); err != nil {
		return fmt.Errorf("store: restore trade %q price: %w", t.ExternalID, err)
	}
	if err := restoreOptionalDecimal("lock price", t.LockPrice); err != nil {
		return fmt.Errorf("store: restore trade %q: %w", t.ExternalID, err)
	}
	if err := restoreValidationError(ValidateCommission(t.Commission)); err != nil {
		return fmt.Errorf("store: restore trade %q: %w", t.ExternalID, err)
	}
	orderID, err := LookupOrderID(ctx, rt.tx, t.Order)
	if err != nil {
		return err
	}
	accountID, err := ResolveAccountID(ctx, rt.tx, t.Account)
	if err != nil {
		return err
	}
	baseID, err := ResolveAssetID(ctx, rt.tx, t.BaseAsset)
	if err != nil {
		return err
	}
	quoteID, err := ResolveAssetID(ctx, rt.tx, t.QuoteAsset)
	if err != nil {
		return err
	}
	principalID, err := ResolveOptionalPrincipalID(ctx, rt.tx, t.Principal)
	if err != nil {
		return err
	}
	exists, err := rowExists(
		ctx, rt.tx, `SELECT 1 FROM trade WHERE external_id = ?`, t.ExternalID.Bytes(),
	)
	if err != nil {
		return err
	}
	if rt.skipMachine(backup.SectionActivityHistory, exists) {
		return nil
	}
	if err := requireProvenance("trade", t.Source, t.At); err != nil {
		return fmt.Errorf(
			"store: restore %s trade %q: %w",
			backup.SectionActivityHistory,
			t.ExternalID,
			err,
		)
	}
	sourceID, err := rt.dictionaries.id(sourceKindTable, "source", string(t.Source))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s trade %q source: %w",
			backup.SectionActivityHistory,
			t.ExternalID,
			err,
		)
	}
	sideID, err := rt.dictionaries.id(orderSideTable, "order side", string(t.Side))
	if err != nil {
		return fmt.Errorf(
			"store: restore %s trade %q side: %w",
			backup.SectionActivityHistory,
			t.ExternalID,
			err,
		)
	}
	if exists {
		if _, err := rt.tx.ExecContext(ctx, `DELETE FROM trade WHERE external_id = ?`, t.ExternalID.Bytes()); err != nil {
			return fmt.Errorf("store: replace trade %q: %w", t.ExternalID, err)
		}
	}
	if _, err := rt.tx.ExecContext(
		ctx,
		`INSERT INTO trade
		 (external_id, order_id, account_id, base_asset_id, quote_asset_id,
		  principal_id, at, source_id, side_id, quantity, price, lock_price,
		  commission_amount, commission_currency, venue_trade_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ExternalID.Bytes(), orderID, accountID, baseID, quoteID, principalID,
		TimeString(t.At), sourceID, sideID, t.Quantity, t.Price, t.LockPrice,
		CommissionAmount(t.Commission), CommissionCurrency(t.Commission), NullableString(t.VenueTradeID),
	); err != nil {
		return fmt.Errorf("store: restore trade %q: %w", t.ExternalID, err)
	}
	rt.summary.AddApplied(backup.SectionActivityHistory, 1)
	return nil
}

func (rt *restoreTx) restoreAudit(ctx context.Context, rows []domain.AuditRow) error {
	identitiesUnavailable := false
	for _, row := range rows {
		if err := restoreValidationError(ValidateAuditDecision(
			row.Action, row.OrderID, row.Verdict, row.RejectCode,
		)); err != nil {
			return fmt.Errorf(
				"store: restore %s audit %q decision metadata: %w",
				backup.SectionAuditLog,
				row.ExternalID,
				err,
			)
		}
		exists, err := rowExists(
			ctx, rt.tx, `SELECT 1 FROM audit WHERE external_id = ?`, row.ExternalID.Bytes(),
		)
		if err != nil {
			return err
		}
		if rt.skipMachine(backup.SectionAuditLog, exists) {
			continue
		}
		if err := requireProvenance("audit", row.Source, row.At); err != nil {
			return fmt.Errorf(
				"store: restore %s audit %q: %w",
				backup.SectionAuditLog,
				row.ExternalID,
				err,
			)
		}
		actionID, err := rt.dictionaries.id(auditActionTable, "audit action", string(row.Action))
		if err != nil {
			return fmt.Errorf(
				"store: restore %s audit %q action: %w",
				backup.SectionAuditLog,
				row.ExternalID,
				err,
			)
		}
		sourceID, err := rt.dictionaries.id(sourceKindTable, "source", string(row.Source))
		if err != nil {
			return fmt.Errorf(
				"store: restore %s audit %q source: %w",
				backup.SectionAuditLog,
				row.ExternalID,
				err,
			)
		}
		detailParams, detailFields, err := EncodeAuditDetail(row.Detail)
		if err != nil {
			return fmt.Errorf("store: restore audit %q: %w", row.ExternalID, err)
		}
		if exists {
			if _, err := rt.tx.ExecContext(ctx, `DELETE FROM audit WHERE external_id = ?`, row.ExternalID.Bytes()); err != nil {
				return fmt.Errorf("store: replace audit %q: %w", row.ExternalID, err)
			}
		}
		if _, err := rt.tx.ExecContext(
			ctx,
			`INSERT INTO audit
			 (external_id, account_code, account_title, asset_code,
			  group_code, actor_code, actor_title, at, action_id, source_id, detail,
			  detail_code, detail_params, detail_fields, order_id, verdict, reject_code)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.ExternalID.Bytes(), row.Account.String(),
			row.AccountTitle, row.Asset, row.Group, row.Actor, row.ActorTitle,
			TimeString(row.At), actionID, sourceID, row.Detail.Text,
			string(row.Detail.Code), detailParams, detailFields,
			row.OrderID, row.Verdict, row.RejectCode,
		); err != nil {
			return fmt.Errorf("store: restore audit %q: %w", row.ExternalID, err)
		}
		rt.summary.AddApplied(backup.SectionAuditLog, 1)
		if row.Account != "" || row.Group != "" {
			identitiesUnavailable = true
		}
	}
	if identitiesUnavailable {
		if rt.connector.Logger != nil {
			rt.connector.Logger.Warn("restored audit target identities are unavailable; identity-restricted reads will fail")
		}
	}
	return nil
}
