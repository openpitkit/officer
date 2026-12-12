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

// Backup group of the SQLite store: the realm-portable ExportBackup and
// RestoreBackup. An archive is one realm's portable form. Export reads the bound
// realm and emits portable rows - dictionaries by code (plus title), machine
// records by external id, every cross-row link by code or external id, never a
// surrogate or engine id. Restore lands an archive into the bound realm: it
// inserts dictionaries first so foreign keys resolve, lets the connector ASSIGN
// fresh, collision-free surrogate and engine ids in the target while PRESERVING
// the archive's code and external id values, then inserts machine records whose
// cross-row links are resolved through those preserved identities. The whole
// restore runs in one transaction so a failure leaves the target realm
// untouched. Engine replacement is classified by the node after commit, not by
// the store.

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/store/sqlrestore"
	"go.openpit.dev/officer/internal/store/relational/modesetting"
)

// backupSource labels the producing installation in the manifest. It is operator
// context only and carries no identity.
const backupSource = "pit-officer"

// ExportBackup reads the bound realm and emits a portable archive holding only
// the rows scope includes. It gathers the full realm into a portable Data, then
// hands it to backup.NewArchive, which narrows it to the scope. Every row is
// serialized by portable identity; no surrogate key or engine id is emitted.
// A narrowed account selector is refused with domain.ErrInvalid when the scope
// includes trading and trading state exists, because trading is intentionally
// all-or-nothing.
func (r *realmStore) ExportBackup(
	ctx context.Context, scope backup.Scope,
) (backup.Archive, error) {
	scope = scope.Normalize()
	if scope.Included(backup.SectionTrading) && accountSelectorNarrowed(scope) {
		db, err := r.db()
		if err != nil {
			return backup.Archive{}, err
		}
		exists, err := databaseHasTradingConnections(ctx, db)
		if err != nil {
			return backup.Archive{}, err
		}
		if exists {
			return backup.Archive{}, fmt.Errorf(
				"store: backup export with an account selector would narrow "+
					"trading state; export all accounts or remove the account "+
					"selector: %w",
				domain.ErrInvalid,
			)
		}
	}
	return r.exportBackup(ctx, scope, nil)
}

func (r *realmStore) exportBackup(
	ctx context.Context,
	scope backup.Scope,
	afterSnapshot func() error,
) (archive backup.Archive, err error) {
	return r.captureBackup(ctx, scope, afterSnapshot, true)
}

// CaptureBackupRollback captures local rollback state without applying operator
// progress-transfer requirements to unrelated live account receipts.
func (r *realmStore) CaptureBackupRollback(ctx context.Context, scope backup.Scope) (backup.Archive, error) {
	return r.captureBackup(ctx, scope.Normalize(), nil, false)
}

func (r *realmStore) captureBackup(ctx context.Context, scope backup.Scope, afterSnapshot func() error, validateProgress bool) (archive backup.Archive, err error) {
	snapshot, cleanup, err := r.backupSnapshot(ctx)
	if err != nil {
		return backup.Archive{}, err
	}
	defer func() {
		if cleanupErr := cleanup(); cleanupErr != nil {
			if err != nil {
				err = errors.Join(err, cleanupErr)
				return
			}
			slog.Error(
				"cleanup sqlite backup snapshot",
				"error", cleanupErr,
			)
		}
	}()
	if afterSnapshot != nil {
		if err := afterSnapshot(); err != nil {
			return backup.Archive{}, err
		}
	}
	label, err := snapshot.exportRealmLabel(ctx)
	if err != nil {
		return backup.Archive{}, err
	}
	data, err := snapshot.exportData(ctx)
	if err != nil {
		return backup.Archive{}, err
	}
	credentialForm, err := snapshot.exportCredentialForm(ctx)
	if validateProgress {
		if err := backup.ValidatePnlResetScope(data, scope); err != nil {
			return backup.Archive{}, err
		}
	}
	if err != nil {
		return backup.Archive{}, err
	}
	archive = backup.NewArchive(
		time.Now(), backupSource, label, scope, data, credentialForm,
	)
	return archive, nil
}

func (r *realmStore) backupSnapshot(
	ctx context.Context,
) (*realmStore, func() error, error) {
	classifier, err := r.store.executionPolicyProviders()
	if err != nil {
		return nil, nil, err
	}
	db, err := r.db()
	if err != nil {
		return nil, nil, err
	}
	// SQLite creates the snapshot and its side files itself, with its own mode, so
	// they live in a fresh owner-only (0700) directory: a mode set on the file
	// would leave it readable while VACUUM INTO writes it, and the umask can only
	// narrow the directory, never widen it.
	dir, err := os.MkdirTemp("", "pit-officer-backup-*")
	if err != nil {
		return nil, nil, fmt.Errorf("store: create backup snapshot directory: %w", err)
	}
	path := filepath.Join(dir, "snapshot.db")
	removeSnapshot := func() error {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("store: remove backup snapshot %q: %w", dir, err)
		}
		return nil
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return nil, nil, errors.Join(
			fmt.Errorf("store: capture backup snapshot: %w", err),
			removeSnapshot(),
		)
	}

	raw, err := New(path, r.store.realm)
	if err != nil {
		return nil, nil, errors.Join(
			fmt.Errorf("store: open backup snapshot: %w", err),
			removeSnapshot(),
		)
	}
	if err := raw.BindExecutionPolicyProviders(classifier); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("store: bind backup snapshot classifier: %w", err), raw.Close(), removeSnapshot())
	}
	snapshotStore, ok := raw.(*sqliteStore)
	if !ok {
		return nil, nil, errors.Join(
			errors.New("store: open backup snapshot returned unexpected type"),
			raw.Close(),
			removeSnapshot(),
		)
	}
	snapshotStore.setSealer(r.store.sealer.Load())
	cleanup := func() error {
		return errors.Join(snapshotStore.Close(), removeSnapshot())
	}
	return &realmStore{store: snapshotStore}, cleanup, nil
}

// exportRealmLabel reads the single realm identity row's portable label (code and
// title). The realm's external id is deliberately not carried: it is the realm
// row's machine identity in this schema and is re-established by the target
// connector on restore.
func (r *realmStore) exportRealmLabel(ctx context.Context) (backup.RealmLabel, error) {
	var label backup.RealmLabel
	db, err := r.db()
	if err != nil {
		return backup.RealmLabel{}, err
	}
	err = db.QueryRowContext(
		ctx, `SELECT code, title FROM realm LIMIT 1`,
	).Scan(&label.Code, &label.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return backup.RealmLabel{Code: r.store.realm.String()}, nil
	}
	if err != nil {
		return backup.RealmLabel{}, fmt.Errorf("store: export realm label: %w", err)
	}
	return label, nil
}

// exportData gathers every portable row of the realm. The order of the fields
// mirrors the dictionary-first restore order; FilterData later trims to scope.
func (r *realmStore) exportData(ctx context.Context) (backup.Data, error) {
	var (
		data backup.Data
		err  error
	)
	if data.Alerts, err = r.exportAlerts(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.AssetClasses, err = r.ListAssetClasses(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Assets, err = r.exportAssets(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Principals, err = r.ListPrincipals(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Groups, err = r.exportGroups(ctx); err != nil {
		return backup.Data{}, err
	}
	if group, ok, err := r.GetGroup(ctx, ""); err != nil {
		return backup.Data{}, err
	} else if ok {
		data.DefaultGroupCurrency = group.Currency
	}
	if data.Accounts, err = r.exportAccounts(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Balances, err = r.exportBalances(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.RateLimits, err = r.ListRateLimits(ctx, ""); err != nil {
		return backup.Data{}, err
	}
	if data.OrderSizeLimits, err = r.ListOrderSizeLimits(ctx, ""); err != nil {
		return backup.Data{}, err
	}
	if data.PositionLimits, err = r.ListPositionLimits(ctx, ""); err != nil {
		return backup.Data{}, err
	}
	spotFundsPnlBounds, err := r.ListSpotFundsPnlBoundsLimits(ctx, "")
	if err != nil {
		return backup.Data{}, err
	}
	if err := data.SetSpotFundsPnlBounds(spotFundsPnlBounds); err != nil {
		return backup.Data{}, domain.Internal(err)
	}
	if data.Adjustments, err = r.exportAdjustments(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Orders, err = r.exportOrders(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.OrderEvents, err = r.exportOrderEvents(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.OrderReviews, err = r.exportOrderReviews(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.ExecutionReports, err = r.exportExecutionReports(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.ExecutionReportEvents, err = r.exportExecutionReportEvents(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Trades, err = r.ListAllTrades(ctx, "", ""); err != nil {
		return backup.Data{}, err
	}
	if data.TradingConnections, err = r.exportTradingConnections(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.TradingInstruments, err = r.exportTradingInstruments(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.TradingAccess, err = r.exportTradingAccess(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.TestExecutionPolicies, err = r.exportTestExecutionPolicies(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.VenueOrders, err = r.exportVenueOrders(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Audit, err = r.exportAudit(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.MarketDataInstances, err = r.exportMarketDataInstances(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.MarketDataInstruments, err = r.exportInstruments(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.SigningKeys, err = r.exportSigningKeys(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.Settings, err = r.exportSettings(ctx); err != nil {
		return backup.Data{}, err
	}
	scheduled := &SchedulerStore{realm: r}
	if data.ScheduledJobs, err = scheduled.List(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.ScheduledExecutions, err = scheduled.History(ctx, ""); err != nil {
		return backup.Data{}, err
	}
	if data.AccountPnlResetReceipts, err = r.exportPnlResetReceipts(ctx); err != nil {
		return backup.Data{}, err
	}
	if data.McpAccess, err = r.ListMcpAccess(ctx); err != nil {
		return backup.Data{}, err
	}
	return data, nil
}

// --- Restore ----------------------------------------------------------------

// RestoreBackup imports archive into the bound realm under opts in a single
// transaction. Dictionaries land first (assigning fresh surrogate and engine ids
// while preserving code/external id), then the account-addressed facts whose
// cross-row links resolve through the freshly inserted dictionaries. The restore
// honors opts.Mode and the scope selectors and reports per-section counts. A
// failure rolls the whole transaction back, leaving the target realm untouched.
// RestartRequired remains false here because only the node can decide whether
// the committed delta crossed a live engine lifecycle boundary.
// It returns domain.ErrInvalid before writing when an account-narrowed restore
// would apply trading rows, or for any account-narrowed restore while the target
// holds a venue-order link. It also refuses a narrowed replace-all that would
// prune all-or-nothing trading state, a replace-all whose normalized scope needs
// trading but the archive omits that section while the target holds a trading
// connection, or a replace-all whose normalized scope includes accounts_groups
// but not trading while the target holds a trading connection. Positions,
// risk_limits and audit_log pull accounts_groups into the normalized scope.
func (r *realmStore) RestoreBackup(
	ctx context.Context, archive backup.Archive, opts backup.RestoreOptions,
) (summary backup.RestoreSummary, err error) {
	plan, err := backup.PrepareRestore(archive, opts)
	if err != nil {
		return backup.RestoreSummary{}, err
	}
	if err := r.validateArchivedAlerts(plan.Data.Alerts); err != nil {
		return backup.RestoreSummary{}, err
	}
	db, err := r.db()
	if err != nil {
		return backup.RestoreSummary{}, err
	}
	dictionaries, err := r.dictionaries()
	if err != nil {
		return backup.RestoreSummary{}, err
	}
	if plan.Scope.Included(backup.SectionActivityHistory) {
		r.store.alertResolutionMu.Lock()
		defer r.store.alertResolutionMu.Unlock()
	}
	tx, err := beginTx(ctx, db, nil)
	if err != nil {
		return backup.RestoreSummary{}, fmt.Errorf("store: begin restore: %w", err)
	}
	defer rollbackTransaction(ctx, &err, tx)
	summary, err = sqlrestore.Apply(ctx, tx, plan, opts, r.restoreConnector(dictionaries))
	if err != nil {
		return backup.RestoreSummary{}, err
	}
	if err := checkRestoredAccountMode(ctx, tx, opts.CurrentDefault); err != nil {
		return backup.RestoreSummary{}, err
	}
	if err := tx.Commit(); err != nil {
		return backup.RestoreSummary{}, fmt.Errorf("store: commit restore: %w", err)
	}

	return summary, nil
}

func checkRestoredAccountMode(ctx context.Context, tx sqlrestore.Tx, current domain.AccountID) error {
	value, found, err := getSetting(ctx, tx, modesetting.Key)
	if err != nil {
		return fmt.Errorf("store: read restored account mode: %w", err)
	}
	var saved domain.AccountID
	if found {
		saved, err = modesetting.Default(value)
		if err != nil {
			return fmt.Errorf("store: restore account mode: %w", err)
		}
	}
	var code domain.AccountID
	err = tx.QueryRowContext(ctx, `SELECT code FROM account WHERE archived=1 AND code IN (?,?) LIMIT 1`, current, saved).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: check restored default: %w", err)
	}
	return modesetting.ArchivedDefault(code)
}

func (r *realmStore) restoreConnector(dictionaries *enumDictionaries) sqlrestore.Connector {
	return sqlrestore.Connector{
		AppendAudit: func(ctx context.Context, tx sqlrestore.Tx, entry store.AuditEntry) error {
			return appendAudit(ctx, tx, dictionaries, entry)
		},
		EnumID:                   dictionaries.id,
		Seal:                     r.store.sealValue,
		Open:                     r.store.openArchivedValue,
		ExecutionPolicyProviders: r.store.executionPolicyProviders,
		Logger:                   slog.Default(),
	}
}

func accountSelectorNarrowed(scope backup.Scope) bool {
	return !scope.Accounts.All &&
		(len(scope.Accounts.Accounts) > 0 || len(scope.Accounts.Groups) > 0)
}

func databaseHasTradingConnections(ctx context.Context, q sqlQueryer) (bool, error) {
	var exists bool
	if err := q.QueryRowContext(
		ctx, `SELECT EXISTS(SELECT 1 FROM trading_connection)`,
	).Scan(&exists); err != nil {
		return false, fmt.Errorf("store: inspect trading connections: %w", err)
	}
	return exists, nil
}
