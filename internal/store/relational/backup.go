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

// restoreTx carries the in-flight restore transaction, the mode and the running
// per-section summary so the per-table insert helpers stay small.
type restoreTx struct {
	writtenBalances                   map[[2]string]bool
	statusChanges                     []domain.Account
	restoredOrders                    map[domain.ExternalID]bool
	connector                         Connector
	tx                                Tx
	dictionaries                      dictionaryID
	mode                              backup.RestoreMode
	sourceRealm                       string
	credentialForm                    string
	validateMarketDataInstance        func(domain.MarketDataInstance) error
	tradingProviderRequiresFeeAccount func(provider string) (bool, error)
	disableTradingConnections         bool
	summary                           *backup.RestoreSummary
	isolationAccounts                 map[domain.AccountID]bool
}

// applyRuntime records n runtime rows written to section. The node classifies
// the resulting runtime delta after the transaction commits.
func (rt *restoreTx) applyRuntime(section backup.Section, n int) {
	rt.summary.AddApplied(section, n)
}

// run inserts every included section in dictionary-first order. Assets and
// principal always travel (FilterData carries them unconditionally) so the
// machine-record foreign keys resolve regardless of which sections the scope
// selected.
func (rt *restoreTx) run(ctx context.Context, scope backup.Scope, data backup.Data) error {
	// Replace-all makes each included section equal the archive: before any
	// insert, delete the in-scope rows the archive does not carry. Children are
	// removed first (or by FK cascade) so no delete orphans a row or violates a
	// constraint; the inserts that follow re-create the archive's rows. Accounts
	// and groups preserve engine ids when updated in place; replacing an order
	// deletes its previous row before inserting its new one.
	if rt.mode == backup.RestoreModeReplaceAll {
		if err := rt.prune(ctx, scope, data); err != nil {
			return err
		}
	}
	if err := rt.restoreAssetClasses(ctx, data.AssetClasses); err != nil {
		return err
	}
	if err := rt.restoreAssets(ctx, data.Assets); err != nil {
		return err
	}
	if err := rt.restorePrincipals(ctx, data.Principals); err != nil {
		return err
	}
	if scope.Included(backup.SectionAccountsGroups) {
		if err := rt.restoreGroups(ctx, data.Groups, data.DefaultGroupCurrency); err != nil {
			return err
		}
		if err := rt.restoreAccounts(ctx, data.Accounts, data.AccountPnlResetReceipts); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionPositions) {
		if err := rt.restoreBalances(ctx, data.Balances); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionRiskLimits) {
		if err := rt.restoreLimits(ctx, data); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionMarketData) {
		if err := rt.restoreMarketData(ctx, data); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionGeneralSettings) {
		if err := rt.restoreGeneralSettings(ctx, data); err != nil {
			return err
		}
		if err := rt.restoreSchedulerJobs(ctx, data.ScheduledJobs); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionActivityHistory) {
		if err := rt.restoreAlerts(ctx, data.Alerts); err != nil {
			return err
		}
		if err := rt.restoreActivity(ctx, data); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionTrading) {
		if err := rt.restoreTrading(ctx, data); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionActivityHistory) {
		if err := rt.restoreOrderReviews(ctx, data.OrderReviews); err != nil {
			return err
		}
	}
	if scope.Included(backup.SectionAuditLog) {
		if err := rt.restoreAudit(ctx, data.Audit); err != nil {
			return err
		}
		if err := rt.restoreSchedulerExecutions(ctx, data.ScheduledExecutions); err != nil {
			return err
		}
		if rt.mode == backup.RestoreModeReplaceAll && scope.Accounts.All {
			if err := rt.pruneSchedulerExecutions(ctx, data.ScheduledExecutions); err != nil {
				return err
			}
		}
	}
	if err := CheckOrderReviewInvariant(ctx, rt.dictionaries, rt.tx, ""); err != nil {
		return fmt.Errorf("store: restore %s: %w", backup.SectionActivityHistory, err)
	}
	return CheckArchivedAccounts(ctx, rt.tx, "", rt.tradingProviderRequiresFeeAccount)
}
