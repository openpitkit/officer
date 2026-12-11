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

// Package relational applies a portable archive to the canonical relational
// schema. The caller owns the transaction and binds it to the destination realm.
package relational

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/restorebalances"
)

type sqlQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Tx executes statements against a single realm on one transaction.
// Statements use positional question marks for bound values.
type Tx interface {
	sqlQueryer
	sqlExecer
}

type sqlExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type sqlReadWriter = Tx

// Connector supplies the dictionaries, credential protection and provider
// capabilities of the destination installation. Logger is optional.
type Connector struct {
	// AppendAudit is required and writes to the transaction after history import.
	AppendAudit              func(context.Context, Tx, store.AuditEntry) error
	EnumID                   func(table, label, code string) (int64, error)
	Seal                     func(table, column, row string, plaintext []byte) ([]byte, error)
	Open                     func(realm, table, column, row string, stored []byte) ([]byte, error)
	ExecutionPolicyProviders func() (domain.ExecutionPolicyProviderLookup, error)
	Logger                   *slog.Logger
}

type dictionaryID func(string, string, string) (int64, error)

func (lookup dictionaryID) id(table, label, code string) (int64, error) {
	return lookup(table, label, code)
}

// Apply validates the live target and applies every selected section. On any
// error the caller must roll back. Publish the summary only after commit.
func Apply(ctx context.Context, tx Tx, plan backup.RestorePlan, opts backup.RestoreOptions, connector Connector) (backup.RestoreSummary, error) {
	var missing []string
	if tx == nil {
		missing = append(missing, "tx")
	}
	if connector.AppendAudit == nil {
		missing = append(missing, "AppendAudit")
	}
	if connector.EnumID == nil {
		missing = append(missing, "EnumID")
	}
	if connector.Seal == nil {
		missing = append(missing, "Seal")
	}
	if connector.Open == nil {
		missing = append(missing, "Open")
	}
	if connector.ExecutionPolicyProviders == nil {
		missing = append(missing, "ExecutionPolicyProviders")
	}
	if len(missing) != 0 {
		return backup.RestoreSummary{}, fmt.Errorf("store: incomplete restore connector: missing %s", strings.Join(missing, ", "))
	}
	var venueOrders, tradingConnections bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM venue_order), EXISTS(SELECT 1 FROM trading_connection)`).Scan(&venueOrders, &tradingConnections); err != nil {
		return backup.RestoreSummary{}, fmt.Errorf("store: inspect restore target: %w", err)
	}
	if err := plan.CheckTarget(venueOrders, tradingConnections); err != nil {
		return backup.RestoreSummary{}, err
	}
	if err := RefuseRunningSchedulerJobs(ctx, tx); err != nil {
		return backup.RestoreSummary{}, err
	}
	summary := backup.NewSummary()
	rt := restoreTx{
		writtenBalances: make(map[[2]string]bool),
		connector:       connector, tx: tx, dictionaries: connector.EnumID,
		mode: plan.Mode, sourceRealm: plan.SourceRealm, credentialForm: plan.CredentialForm,
		validateMarketDataInstance: opts.ValidateMarketDataInstance, tradingProviderRequiresFeeAccount: opts.TradingProviderRequiresFeeAccount,
		disableTradingConnections: opts.DisableTradingConnections,
		summary:                   &summary, isolationAccounts: make(map[domain.AccountID]bool), restoredOrders: make(map[domain.ExternalID]bool),
	}
	tightenOnly := opts.OnlineCaller != nil && opts.OnlineCaller.TightenOnly()
	var hadRates bool
	var positionsBefore []domain.LimitPosition
	if tightenOnly {
		var err error
		hadRates, err = rt.hasRateLimits(ctx)
		if err != nil {
			return backup.RestoreSummary{}, fmt.Errorf("read rate limits before restore: %w", err)
		}
		if positionsBefore, err = ListPositionLimits(ctx, tx, ""); err != nil {
			return backup.RestoreSummary{}, fmt.Errorf("read position limits before restore: %w", err)
		}
	}
	var before []restorebalances.Entry
	if opts.OnlineCaller != nil {
		var err error
		before, err = rt.activeBalances(ctx)
		if err != nil {
			return backup.RestoreSummary{}, err
		}
	}
	if err := rt.run(ctx, plan.Scope, plan.Data); err != nil {
		return backup.RestoreSummary{}, err
	}
	if tightenOnly {
		after, err := ListPositionLimits(ctx, tx, "")
		if err != nil {
			return backup.RestoreSummary{}, fmt.Errorf("read restored position limits: %w", err)
		}
		if err := positionLimitsNoLooserThan(after, positionsBefore); err != nil {
			return backup.RestoreSummary{}, err
		}
	}
	accounts := make([]domain.AccountID, 0, len(rt.isolationAccounts))
	for account := range rt.isolationAccounts {
		accounts = append(accounts, account)
	}
	if err := ValidateTradingAccessModes(ctx, tx, accounts); err != nil {
		return backup.RestoreSummary{}, err
	}
	if len(rt.statusChanges) > 0 {
		if err := rt.auditStatusChanges(ctx, opts.OnlineCaller, hadRates); err != nil {
			return backup.RestoreSummary{}, err
		}
	}
	if opts.OnlineCaller != nil {
		after, err := rt.activeBalances(ctx)
		if err != nil {
			return backup.RestoreSummary{}, err
		}
		reason, err := restorebalances.RebuildReason(before, after)
		if err != nil {
			return backup.RestoreSummary{}, domain.Internal(err)
		}
		if reason != "" {
			if opts.OnlineCaller.TightenOnly() && hadRates {
				return backup.RestoreSummary{}, fmt.Errorf("%s with rate limits: %w", reason, domain.ErrLoosening)
			}
			// A rebuild seeds even untouched active balances.
			for _, b := range after {
				rt.writtenBalances[[2]string{b.Account.String(), b.Asset}] = true
			}
		}
	}
	if err := rt.checkBalances(ctx, opts.CheckBalanceSeed); err != nil {
		return backup.RestoreSummary{}, err
	}
	return summary, nil
}

// positionLimitsNoLooserThan compares every barrier of the restored set with
// the one it replaces; a barrier absent on one side is the empty one.
func positionLimitsNoLooserThan(limits, refs []domain.LimitPosition) error {
	restored, err := domain.LimitMap(limits)
	if err != nil {
		return err
	}
	compare := func(key domain.LimitKey, ref domain.LimitPosition) error {
		if err := restored[key].NoLooserThan(ref); err != nil {
			return fmt.Errorf(
				"restore position limit %s:%s mode %s: %w",
				key.Account(), key.Asset(), key.Mode(), err,
			)
		}
		delete(restored, key)
		return nil
	}
	for _, ref := range refs {
		key, err := domain.StoredLimitKey(ref)
		if err != nil {
			return err
		}
		if err := compare(key, ref); err != nil {
			return err
		}
	}
	for key := range restored {
		if err := compare(key, domain.LimitPosition{}); err != nil {
			return err
		}
	}
	return nil
}

func (rt *restoreTx) activeBalances(ctx context.Context) ([]restorebalances.Entry, error) {
	rows, err := ReadBalanceRows(ctx, rt.tx, " WHERE a.archived = 0", nil, false)
	if err != nil {
		return nil, domain.Internal(err)
	}
	entries := make([]restorebalances.Entry, len(rows))
	for i, row := range rows {
		b := row.Balance
		entries[i] = restorebalances.Entry{
			Account: b.Account, Asset: b.Asset, Proceeds: b.ShortProceeds,
			Available: b.Available, Held: b.Held, AverageEntryPrice: b.AverageEntryPrice,
			PnlHalted: b.RealizedPnlHaltReason != "",
		}
	}
	return entries, nil
}

func (rt *restoreTx) checkBalances(ctx context.Context, check backup.BalanceSeedCheck) error {
	if len(rt.writtenBalances) == 0 && len(rt.statusChanges) == 0 {
		return nil
	}
	if check == nil {
		return fmt.Errorf("store: restore requires a balance seed check")
	}
	reactivated := make(map[domain.AccountID]bool)
	for _, account := range rt.statusChanges {
		if !account.Archived {
			reactivated[account.Code] = true
		}
	}
	if len(rt.writtenBalances) == 0 && len(reactivated) == 0 {
		return nil
	}
	rows, err := ReadBalanceRows(ctx, rt.tx, " ORDER BY a.code, ast.code", nil, true)
	if err != nil {
		return domain.Internal(err)
	}
	balances, err := rt.balancesToSeed(rows, reactivated)
	if err != nil || len(balances) == 0 {
		return err
	}

	var accounts []domain.Account
	var assets []domain.Asset
	seen := make(map[string]bool)
	addAsset := func(code string) error {
		if seen[code] {
			return nil
		}
		id, err := ResolveAssetID(ctx, rt.tx, code)
		if err != nil {
			return domain.Internal(err)
		}
		assets = append(assets, domain.Asset{Code: code, EngineAssetID: domain.EngineAssetID(id)})
		seen[code] = true
		return nil
	}
	for _, b := range balances {
		if len(accounts) == 0 || accounts[len(accounts)-1].Code != b.Account {
			id, err := ResolveAccountID(ctx, rt.tx, b.Account)
			if err != nil {
				return domain.Internal(err)
			}
			accounts = append(accounts, domain.Account{Code: b.Account, EngineAccountID: domain.EngineAccountID(id)})
		}
		if err := addAsset(b.Asset); err != nil {
			return err
		}
		for _, item := range b.ShortProceeds {
			if err := addAsset(item.Currency); err != nil {
				return err
			}
		}
	}
	return check(balances, accounts, assets)
}

// Consume the written keys so a missing parent cannot silently pass.
func (rt *restoreTx) balancesToSeed(rows []store.BalanceListRow, reactivated map[domain.AccountID]bool) ([]domain.Balance, error) {
	var balances []domain.Balance
	for _, row := range rows {
		b := row.Balance
		key := [2]string{b.Account.String(), b.Asset}
		if rt.writtenBalances[key] || reactivated[b.Account] {
			balances = append(balances, b)
			delete(rt.writtenBalances, key)
		}
	}
	for key := range rt.writtenBalances {
		return nil, fmt.Errorf("store: written balance %q/%q missing after restore", key[0], key[1])
	}
	return balances, nil
}

func (rt *restoreTx) hasRateLimits(ctx context.Context) (bool, error) {
	return rowExists(ctx, rt.tx, `SELECT 1 FROM limit_rate LIMIT 1`)
}

func (rt *restoreTx) auditStatusChanges(ctx context.Context, online *domain.Caller, hadRates bool) error {
	caller := domain.Caller{Source: domain.SourceSystem}
	if online != nil {
		caller = *online
	}
	if caller.TightenOnly() {
		rates, err := rt.hasRateLimits(ctx)
		if err != nil {
			return fmt.Errorf("read restored rate limits: %w", err)
		}
		if hadRates || rates {
			return fmt.Errorf("restore account status with rate limits: %w", domain.ErrLoosening)
		}
	}
	for _, account := range rt.statusChanges {
		if caller.TightenOnly() && !account.Archived {
			return fmt.Errorf("restore reactivates account %q: %w", account.Code, domain.ErrLoosening)
		}
		entry := store.AccountStatusAudit(account, account.Archived)
		entry.Source = caller.Source
		entry.Actor = caller.Principal
		if err := rt.connector.AppendAudit(ctx, rt.tx, entry); err != nil {
			return fmt.Errorf("audit restored account %q: %w", entry.Account, err)
		}
	}
	return nil
}
