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
	"fmt"

	"go.openpit.dev/officer/framework/domain"
)

// ReplaceShortProceeds replaces a parent's entire currency set inside tx.
func ReplaceShortProceeds(ctx context.Context, tx Tx, accountID, assetID int64, entries []domain.ShortProceeds) error {
	if err := domain.ValidateShortProceeds(entries); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM balance_short_proceeds WHERE account_id = ? AND asset_id = ?`,
		accountID, assetID); err != nil {
		return fmt.Errorf("store: clear short proceeds: %w", err)
	}
	for _, entry := range entries {
		if err := SetShortProceeds(ctx, tx, accountID, assetID, entry); err != nil {
			return err
		}
	}
	return nil
}

// SetShortProceeds writes one validated, positive currency absolute.
func SetShortProceeds(ctx context.Context, tx Tx, accountID, assetID int64, entry domain.ShortProceeds) error {
	id, err := ResolveAssetID(ctx, tx, entry.Currency)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO balance_short_proceeds (account_id, asset_id, currency_asset_id, amount, cost_basis)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(account_id, asset_id, currency_asset_id) DO UPDATE SET amount = excluded.amount, cost_basis = excluded.cost_basis`,
		accountID, assetID, id, entry.Amount, NullableString(entry.CostBasis)); err != nil {
		return fmt.Errorf("store: write short proceeds %q: %w", entry.Currency, err)
	}
	return nil
}
