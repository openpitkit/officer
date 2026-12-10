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

// ruleid: balance-prune
const escaped = "DELETE FROM \"balance\" WHERE account_id = ?"

// ruleid: balance-prune
const escapedSpace = "DELETE FROM\nbalance WHERE account_id = ?"

// ruleid: balance-prune
const escapedQualified = "DELETE\tFROM main\r.\nbalance WHERE account_id = ?"

// ruleid: balance-prune
const unsafePrune = "DELETE FROM balance WHERE asset_id = ?"

// ruleid: balance-prune
const qualified = "DELETE FROM main.balance WHERE account_id = ?"

func copyPrune() error {
	// ruleid: balance-prune
	_, err := tx.ExecContext(ctx, `DELETE FROM balance WHERE account_id = ? AND asset_id = ?
 AND NOT EXISTS (SELECT 1 FROM balance_short_proceeds p
 WHERE p.account_id = balance.account_id AND p.asset_id = balance.asset_id)`,
		accountID, assetID,
	)
	return err
}

func pruneEmptySettlementBalanceTx() error {
	// ok: balance-prune
	_, err := tx.ExecContext(ctx, `DELETE FROM balance WHERE account_id = ? AND asset_id = ?
 AND NOT EXISTS (SELECT 1 FROM balance_short_proceeds p
 WHERE p.account_id = balance.account_id AND p.asset_id = balance.asset_id)`,
		accountID, assetID,
	)
	// ruleid: balance-prune
	_, err = tx.ExecContext(ctx, `DELETE FROM balance WHERE account_id = ? AND asset_id = ?
 AND NOT EXISTS (SELECT 1 FROM balance_short_proceeds p
 WHERE p.account_id = balance.account_id AND p.asset_id = balance.asset_id) OR 1 = 1`,
		accountID, assetID,
	)
	// ruleid: balance-prune
	_, err = tx.ExecContext(ctx, `DELETE FROM balance WHERE account_id = ? AND asset_id = ?
 AND NOT EXISTS (SELECT 1 FROM balance_short_proceeds p
 WHERE p.account_id = balance.account_id AND p.asset_id = balance.asset_id)`+" OR 1 = 1",
		accountID, assetID,
	)
	return err
}
