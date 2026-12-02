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
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
)

func (rt *restoreTx) restorePnlResetReceipts(ctx context.Context, receipts []backup.AccountPnlResetReceipt) error {
	for _, receipt := range receipts {
		if receipt.RunID == "" {
			return fmt.Errorf("store: reset receipt requires runId: %w", domain.ErrInvalid)
		}
		accountID, err := ResolveAccountID(ctx, rt.tx, receipt.Account)
		if err != nil {
			return fmt.Errorf("store: reset receipt requires accounts_groups account %q: %v: %w", receipt.Account, err, domain.ErrInvalid)
		}
		if _, err := rt.tx.ExecContext(ctx, `INSERT INTO account_pnl_reset_receipt(run_id, account_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, receipt.RunID, accountID); err != nil {
			return err
		}
	}
	return nil
}
