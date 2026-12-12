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

package node

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/store"
)

type engineRebuildPhase uint8

const (
	engineRebuildPrepared engineRebuildPhase = iota
	engineRebuildCommitted
)

type engineRebuildError struct {
	err   error
	phase engineRebuildPhase
}

func (e *engineRebuildError) Error() string {
	phase := "prepared"
	if e.phase == engineRebuildCommitted {
		phase = "committed"
	}
	return fmt.Sprintf("%s engine rebuild failure: %v", phase, e.err)
}

func (e *engineRebuildError) Unwrap() error {
	return e.err
}

// localNode is the in-process Node: one engine and one realm-scoped store
// running together behind the control plane, bound to the realm it was built
// with.
//
// The node keeps two store references. db is the connection-lifecycle handle
// (migrate, ping, path, reset, schema, close, and ForRealm); realm is the
// realm-scoped data-access handle every table operation routes through. The
// single-realm connector resolves ForRealm to one fixed realm, so realm is
// re-obtained only when ResetDatabase recreates the backing database.
//
// mutate serializes store-only control-plane writes. Account and group engine
// effects route through the engine's async lanes instead; multi-account or
// rebuild-style operations use the exclusive restart gate below.
//
// Administrative snapshot changes and policy changes the SDK cannot reconfigure
// dynamically rebuild the engine from persisted state. While that rebuild
// window is open, new mutating requests are rejected rather than queued behind
// the rebuild.
type localNode struct {
	checkBalanceSeed        backup.BalanceSeedCheck
	engineMu                sync.RWMutex
	engine                  engine.Engine
	build                   engine.BuildFunc
	db                      store.Store
	realm                   store.RealmStore
	realmID                 domain.RealmID
	fatal                   func(error)
	pnlResetOwner           PnlResetSchedulerOwner
	accountMode             *AccountModeGuard
	tradingAccessObserver   func(context.Context, domain.Account, domain.Caller) error
	liveConnectionsObserver func(context.Context, domain.Account, domain.Caller) error
	orderReviewObserver     OrderReviewObserver
	accountBlocks           *accountBlockWorker
	orderAuthorizer         OrderAuthorizer
	orderAttestor           atomic.Pointer[OrderAttestorFactory]

	mutate        sync.Mutex
	reportMu      sync.Mutex
	adjustmentIDs sync.Map // Ids of running adjustments; see claimAdjustmentID.
	laneGate      sync.RWMutex
	restarting    atomic.Bool
	restartDone   chan struct{} // Protected by engineMu, allocated on first wait.
}

func stopFinalEngine(eng engine.Engine) {
	eng.Stop()
	eng.CloseMarketDataService()
}

const (
	autoCreatedAssetClassCode  = "auto-created"
	autoCreatedAssetClassTitle = "Auto-created assets"
	autoCreatedAssetClassNotes = "Assets automatically created while handling " +
		"operations that referenced unknown assets."
)

// NewLocalNode builds the in-process Node of realm: it binds realm via
// store.ForRealm, loads the seed snapshot from it (accounts, the full typed
// barrier set, groups, and balances), builds the one engine from it via build,
// bundles the engine and store, and appends one startup audit row.
//
// build is retained for administrative rebuilds after persisted snapshot
// changes such as backup restore, database reset, or unsupported dynamic policy
// changes.
//
// fatal is the required process-level fail-stop hook for unrecoverable
// post-engine failures. The node still returns every such failure as an
// explicit error, but some paths rely on the fail-stop rather than on the
// caller: a reset that fails between closing the market-data service and
// installing the rebuilt engine leaves the node's current sink backed by a
// closed service, and only an exiting hook keeps that sink from being used.
//
// It returns the node and the engine handle. The node owns the engine and
// store: Close stops the engine and closes the store. The returned handle is
// the permanent handle, but live version/health should still be read through
// the node (Health, EngineVersion) for a uniform access path, because restore
// can swap the current engine. It returns an error if any dependency is nil,
// the fatal hook included, if realm is empty or invalid or cannot be bound, if
// the seed cannot be loaded, or if the engine cannot be built.
func NewLocalNode(
	ctx context.Context,
	realm domain.RealmID,
	st store.Store,
	build engine.BuildFunc,
	fatal func(error),
	options ...LocalOption,
) (Node, engine.Engine, error) {
	if st == nil {
		return nil, nil, fmt.Errorf("nil store")
	}
	if build == nil {
		return nil, nil, fmt.Errorf("nil engine build func")
	}
	if fatal == nil {
		return nil, nil, fmt.Errorf("nil fatal shutdown hook")
	}
	if err := domain.ValidateRealmID(realm); err != nil {
		return nil, nil, fmt.Errorf("bind realm: %w", err)
	}

	n := &localNode{
		db:      st,
		build:   build,
		realmID: realm,
		fatal:   fatal,
	}
	for _, option := range options {
		if option == nil {
			return nil, nil, errors.New("nil local node option")
		}
		if err := option(n); err != nil {
			return nil, nil, err
		}
	}
	realmStore, err := st.ForRealm(ctx, realm)
	if err != nil {
		return nil, nil, fmt.Errorf("bind realm: %w", err)
	}
	n.realm = realmStore
	if err := n.ensureOperatorPrincipal(ctx, realmStore); err != nil {
		return nil, nil, err
	}

	snap, counts, err := n.loadSnapshot(ctx)
	if err != nil {
		return nil, nil, err
	}

	eng, err := build(snap)
	if err != nil {
		return nil, nil, fmt.Errorf("build engine: %w", err)
	}
	if eng == nil {
		return nil, nil, fmt.Errorf("build returned nil engine")
	}
	n.engine = eng

	// A system-initiated action carries no actor principal (the audit row's Actor
	// is empty for system origin; SourceSystem marks the channel). Stamping a
	// literal "system" actor would reference a non-existent principal dictionary
	// code and be rejected by the store.
	if err := realmStore.AppendAudit(ctx, store.AuditEntry{
		Action: domain.AuditActionHydrate,
		Detail: counts,
		Source: domain.SourceSystem,
	}); err != nil {
		stopFinalEngine(eng)
		return nil, nil, fmt.Errorf("audit build: %w", err)
	}

	// Seeding the snapshot's persisted P&L can kill-switch an account before the
	// node serves anything (an accumulated loss restored past its barrier blocks
	// on sight). Mirror those blocks before the node is handed out.
	if err := n.mirrorSeedAccountBlocks(ctx, eng); err != nil {
		stopFinalEngine(eng)
		return nil, nil, fmt.Errorf("mirror seed account blocks: %w", err)
	}

	return n, eng, nil
}

// fatalPostEnginePersistence routes a post-engine persistence failure into the
// fatal-shutdown hook. Its diagnostic identifies the affected account by its
// operator-facing code, never the DB/engine surrogate: the audit row itself
// stores code and title only, so resolving or emitting an engine id adds no
// recovery value. The engine mutation already committed, so a failed store
// write leaves engine and store divergent; this cascade is intentionally
// straight-to-fatal (it does not block the account first) because there is no
// safe in-process state to fall back to
// once the durable record is lost.
func (n *localNode) fatalPostEnginePersistence(
	operation string, account domain.AccountID, err error,
) error {
	if err == nil {
		return nil
	}
	if account == "" {
		account = "unknown"
	}
	n.fatal(fmt.Errorf(
		"operation=%q account=%s: post-engine persistence failure: %w",
		operation, account, err,
	))
	return internalPostCommitNodeMutationError(err)
}

// fatalPostCommitAudit routes an audit failure after a durable store mutation
// into the fatal-shutdown hook. Its diagnostic identifies the affected account
// by its operator-facing code, never the DB/engine surrogate: the audit row
// itself stores code and title only, so resolving or emitting an engine id adds
// no recovery value. The caller has already reported success to its
// transactional persistence seam, so continuing would let a retry duplicate
// history that the first request committed without its required audit row.
func (n *localNode) fatalPostCommitAudit(
	operation string, account domain.AccountID, err error,
) error {
	if err == nil {
		return nil
	}
	if account == "" {
		account = "unknown"
	}
	n.fatal(fmt.Errorf(
		"operation=%q account=%s: post-commit audit failure: %w",
		operation, account, err,
	))
	return internalPostCommitNodeMutationError(err)
}

// fatalPostEngineAuditByCode routes a post-engine audit-write failure into the
// fatal-shutdown hook, identifying the subject by its operator-facing code
// (subjectKind is "account", "asset", "group", or "policy") rather than the
// engine surrogate. The admin block, group, asset, and limit paths use it so
// the diagnostic never resolves or emits the DB/engine account id; the audit
// row itself already stores code and title only. Like
// fatalPostEnginePersistence, this is the straight-to-fatal cascade: the engine
// mutation committed and its audit trail is now lost.
func (n *localNode) fatalPostEngineAuditByCode(
	operation, subjectKind, code string, err error,
) error {
	if err == nil {
		return nil
	}
	if code == "" {
		code = "unknown"
	}
	n.fatal(fmt.Errorf(
		"operation=%q %s=%s: post-engine persistence failure: %w",
		operation, subjectKind, code, err,
	))
	return internalPostCommitNodeMutationError(err)
}

func (n *localNode) fatalReconciliation(operation string, err error) error {
	if err == nil {
		return nil
	}
	n.fatal(fmt.Errorf(
		"operation=%q: engine/store reconciliation failure: %w",
		operation, err,
	))
	return internalPostCommitNodeMutationError(err)
}

type engineReconciliationResult struct {
	err        error
	reconciled bool
}

// internalPostCommitNodeMutationFailure marks a post-commit failure that skips
// further fatal escalation in the node and suppresses the engine rebuild.
// Its err is the domain.Internal result set by
// internalPostCommitNodeMutationError.
type internalPostCommitNodeMutationFailure struct {
	err error
}

func (e internalPostCommitNodeMutationFailure) Error() string {
	return e.err.Error()
}

func (e internalPostCommitNodeMutationFailure) Unwrap() error {
	return e.err
}

// internalPostCommitNodeMutationError hides domain sentinels after a committed
// store mutation when they describe internal store/engine desync. Engine
// rejections of caller-submitted values keep their original classification.
func internalPostCommitNodeMutationError(err error) error {
	if err == nil {
		return nil
	}
	switch err.(type) {
	case internalPostCommitNodeMutationFailure:
		return err
	default:
		return internalPostCommitNodeMutationFailure{err: domain.Internal(err)}
	}
}

func (n *localNode) reconcileEngineAfterFailure(
	ctx context.Context, operation string, cause error,
) engineReconciliationResult {
	rebuildErr := n.rebuildEngineFromStore(ctx)
	if rebuildErr == nil {
		return engineReconciliationResult{err: cause, reconciled: true}
	}
	return engineReconciliationResult{err: n.fatalReconciliation(
		operation,
		errors.Join(
			cause,
			fmt.Errorf("rebuild engine from current store: %w", rebuildErr),
		),
	)}
}

// loadSnapshot reads the full engine seed from the bound realm: accounts (with
// their blocked state and group membership), the complete typed barrier set,
// groups, balances, and the global Spot Funds limit mode, read from
// domain.SettingKeySpotFundsLimitMode, where an absent key means Enforce. It
// returns the assembled snapshot and the counts summary for the hydrate audit
// detail. It runs once at NewLocalNode and again on every administrative
// engine rebuild.
func (n *localNode) loadSnapshot(
	ctx context.Context,
) (engine.Snapshot, domain.AuditDetail, error) {
	return n.loadSnapshotForActivation(ctx, "")
}

func (n *localNode) loadSnapshotForActivation(ctx context.Context, activate domain.AccountID) (engine.Snapshot, domain.AuditDetail, error) {
	snap, err := n.loadFullSnapshot(ctx)
	if err != nil {
		return engine.Snapshot{}, domain.AuditDetail{}, err
	}
	snap = activeSnapshot(snap, snap.Accounts, activate)
	barriers := len(snap.RateLimits) + len(snap.OrderSizeLimits) + len(snap.PositionLimits) + len(snap.SpotFundsPnlBoundsLimits)
	counts := domain.NewAuditDetail(domain.AuditDetailHydrate, domain.AuditDetailParams{
		"assets":   strconv.Itoa(len(snap.Assets)),
		"accounts": strconv.Itoa(len(snap.Accounts)),
		"barriers": strconv.Itoa(barriers),
		"groups":   strconv.Itoa(len(snap.Groups)),
		"balances": strconv.Itoa(len(snap.Balances)),
	})
	return snap, counts, nil
}

func (n *localNode) loadFullSnapshot(ctx context.Context) (engine.Snapshot, error) {
	assets, err := n.realm.ListAssets(ctx)
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load assets for build: %w", err)
	}
	accounts, err := n.realm.ListAccounts(ctx)
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load accounts for build: %w", err)
	}
	rateLimits, err := n.realm.ListRateLimits(ctx, "")
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load rate limits for build: %w", err)
	}
	orderSizeLimits, err := n.realm.ListOrderSizeLimits(ctx, "")
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load order-size limits for build: %w", err)
	}
	positionLimits, err := n.realm.ListPositionLimits(ctx, "")
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load position limits for build: %w", err)
	}
	spotFundsPnlBoundsLimits, err := n.realm.ListSpotFundsPnlBoundsLimits(ctx, "")
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf(
			"load spot funds pnl-bounds limits for build: %w", err,
		)
	}
	groups, err := n.realm.ListGroups(ctx)
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load groups for build: %w", err)
	}
	if defaultGroup, ok, err := n.realm.GetGroup(ctx, ""); err != nil {
		return engine.Snapshot{}, fmt.Errorf("load default group for build: %w", err)
	} else if ok {
		groups = append(groups, defaultGroup)
	}
	balances, err := n.realm.ListBalances(ctx, "", "")
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load balances for build: %w", err)
	}
	spotFundsLimitMode, err := n.storedSpotFundsLimitMode(ctx)
	if err != nil {
		return engine.Snapshot{}, fmt.Errorf("load spot funds limit mode for build: %w", err)
	}

	return engine.Snapshot{
		Assets:                   assets,
		Accounts:                 accounts,
		RateLimits:               rateLimits,
		OrderSizeLimits:          orderSizeLimits,
		PositionLimits:           positionLimits,
		SpotFundsPnlBoundsLimits: spotFundsPnlBoundsLimits,
		Groups:                   groups,
		Balances:                 balances,
		SpotFundsLimitMode:       spotFundsLimitMode,
	}, nil
}

func activeSnapshot(snap engine.Snapshot, accounts []domain.Account, activate domain.AccountID) engine.Snapshot {
	archived := make(map[domain.AccountID]bool)
	for i, account := range accounts {
		if account.Code == activate {
			accounts[i].Archived = false
		} else if account.Archived {
			archived[account.Code] = true
		}
	}
	if len(archived) != 0 {
		snap = filterSnapshotAccounts(snap, func(code domain.AccountID) bool { return archived[code] })
	}
	return snap
}

// Health returns the aggregate health of the node's engine and store. The store
// leg runs a Ping so StoreHealth.Reachable reflects the live connection; a
// failed Ping is reported as unreachable rather than returned as an error, so
// the dashboard can show a degraded-but-running node.
func (n *localNode) Health(ctx context.Context) (Health, error) {
	n.engineMu.RLock()
	engineHealth := engine.Health{
		Version:      n.engine.Version(),
		BuildProfile: n.engine.BuildProfile(),
		Running:      n.engine.Running(),
	}
	n.engineMu.RUnlock()

	schemaVersion, schemaErr := n.db.SchemaVersion(ctx)
	reachable := n.db.Ping(ctx) == nil
	storeHealth := store.StoreHealth{
		Path:          n.db.Path(),
		SchemaVersion: schemaVersion,
		Reachable:     reachable,
	}
	// A schema read failure means the store is not usable: surface it as
	// unreachable instead of failing the whole health probe.
	if schemaErr != nil {
		storeHealth.Reachable = false
	}

	return Health{Engine: engineHealth, Store: storeHealth}, nil
}

// EngineVersion returns the version of the node's current engine, read under
// the engine lock so a restore-swapped engine is observed.
func (n *localNode) EngineVersion() string {
	n.engineMu.RLock()
	defer n.engineMu.RUnlock()
	return n.engine.Version()
}

// Realm returns the realm the node was built with.
func (n *localNode) Realm() domain.RealmID { return n.realmID }

// ListAccounts returns every persisted account owned by this node.
func (n *localNode) ListAccounts(ctx context.Context) ([]domain.Account, error) {
	accounts, err := n.realm.ListAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	return accounts, nil
}

// ListAccountRows returns persisted accounts matching filter.
func (n *localNode) ListAccountRows(
	ctx context.Context, filter store.AccountListFilter,
) (store.AccountListPage, error) {
	accounts, err := n.realm.ListAccountRows(ctx, filter)
	if err != nil {
		return store.AccountListPage{}, fmt.Errorf("list account rows: %w", err)
	}
	return accounts, nil
}

// ExportBackup returns a portable archive of this node's persisted state.
func (n *localNode) ExportBackup(
	ctx context.Context, _ MutationKey,
	scope backup.Scope,
	caller domain.Caller,
) (backup.Archive, error) {
	if err := n.beginMutation(); err != nil {
		return backup.Archive{}, err
	}
	defer n.endMutation()

	archive, err := n.realm.ExportBackup(ctx, scope)
	if err != nil {
		return backup.Archive{}, fmt.Errorf("export backup: %w", err)
	}
	if err := n.audit(ctx, caller, store.AuditEntry{
		Action: domain.AuditActionExportBackup,
		Detail: domain.NewAuditDetail(domain.AuditDetailExportBackup, domain.AuditDetailParams{
			"realm":    archive.Manifest.Realm.Code,
			"sections": strconv.Itoa(len(archive.Manifest.Sections)),
		}),
	}); err != nil {
		return backup.Archive{}, fmt.Errorf("audit export backup: %w", err)
	}
	return archive, nil
}

func effectiveRestoreScope(
	requested backup.Scope,
	available []backup.Section,
) backup.Scope {
	scope := requested.Normalize()
	availableSet := make(map[backup.Section]struct{}, len(available))
	for _, section := range available {
		availableSet[section] = struct{}{}
	}
	if scope.All {
		scope.All = false
		scope.Sections = append([]backup.Section(nil), available...)
		return scope
	}
	sections := scope.Sections[:0]
	for _, section := range scope.Sections {
		if _, ok := availableSet[section]; ok {
			sections = append(sections, section)
		}
	}
	scope.Sections = sections
	return scope
}

// RestoreBackup imports an archive and publishes the committed runtime delta.
// A change to active short-sale proceeds, or an open position losing its
// average price or P&L halt and keeping neither, rebuilds the engine.
// Tighten-only callers cannot do this if any rate limit existed before restore.
// Rebuilding resets all windows, replaces live averages with stored values,
// loses halted averages, can latch a cleared P&L breach again and can resume
// halted P&L on a closed position in another account.
func (n *localNode) RestoreBackup(
	ctx context.Context, _ MutationKey,
	archive backup.Archive,
	opts backup.RestoreOptions,
	caller domain.Caller,
) (restoredSummary backup.RestoreSummary, restoredSink marketdata.Sink, resultErr error) {
	defer n.accountBlocksChanged()
	ctx, finish := PostCommitNotifications(ctx)
	defer func() {
		if err := finish(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	normalizedScope := effectiveRestoreScope(
		opts.Scope, archive.Manifest.Sections,
	)
	if caller.TightenOnly() && (len(archive.Data.ScheduledJobs) != 0 || len(archive.Data.AccountPnlResetReceipts) != 0 ||
		(n.pnlResetOwner != nil && (normalizedScope.Included(backup.SectionGeneralSettings) || normalizedScope.Included(backup.SectionAuditLog)))) {
		return backup.RestoreSummary{}, n.currentMarketDataSink(), fmt.Errorf("restore scheduled reset configuration or evidence: %w", domain.ErrLoosening)
	}
	resume, err := n.suspendPnlResetScheduler()
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(), err
	}
	defer func() { resultErr = errors.Join(resultErr, resume()) }()
	// Settings scopes exclude account lanes before asset classification because
	// they can change the live Spot Funds limit mode. Other scopes take a lane
	// and either keep it or upgrade through a restart reservation. Neither path
	// lets dictionary changes invalidate classification before the restore commits.
	settingsScope := !backup.TouchesRuntime(normalizedScope) &&
		normalizedScope.Included(backup.SectionGeneralSettings)
	var endGate func()
	if settingsScope {
		err = n.beginLivePolicyConfiguration()
		endGate = n.endLivePolicyConfiguration
	} else {
		_, endGate, err = n.beginLane()
	}
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(), err
	}
	addsAssets, err := restoreAddsAssets(ctx, archive.Data.Assets, n.realm)
	if err != nil {
		endGate()
		return backup.RestoreSummary{}, n.currentMarketDataSink(),
			fmt.Errorf("check restore asset additions: %w", err)
	}
	runtimeScope := backup.TouchesRuntime(normalizedScope) || addsAssets
	if runtimeScope {
		// Reserve restart ownership before committing. A concurrent rebuild must
		// reject instead of reserving restarting while this restore commits and
		// then forcing a fatal post-commit collision. The
		// reservation does not itself require an engine replacement: expressible
		// deltas still publish into the current engine below.
		if settingsScope {
			if !n.restarting.CompareAndSwap(false, true) {
				endGate()
				return backup.RestoreSummary{}, n.currentMarketDataSink(), fmt.Errorf(
					"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
					domain.ErrEngineRestarting,
				)
			}
		} else if err := n.beginEngineRestartFromLane(endGate); err != nil {
			// beginEngineRestartFromLane consumes endGate on both outcomes.
			return backup.RestoreSummary{}, n.currentMarketDataSink(), err
		}
		defer n.endEngineRestart()
	} else if settingsScope {
		defer endGate()
	} else {
		if err := n.beginMutation(); err != nil {
			endGate()
			return backup.RestoreSummary{}, n.currentMarketDataSink(), err
		}
		defer endGate()
		defer n.endMutation()
	}

	beforeAccess, err := n.captureTradingAccessState(ctx, "", "")
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(), err
	}
	beforeMode, err := n.storedSpotFundsLimitMode(ctx)
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(),
			fmt.Errorf("read spot funds limit mode before restore: %w", err)
	}

	var beforeRuntime restoreRuntimeSnapshot
	var rollback backup.Archive
	if runtimeScope {
		beforeRuntime, err = n.captureRestoreRuntimeSnapshot(ctx)
	} else {
		rollbackScope := normalizedScope
		rollbackScope.Accounts = backup.EntitySelector{}
		rollbackScope.Positions = backup.EntitySelector{}
		if capture, ok := n.realm.(store.BackupRollbackStore); ok {
			rollback, err = capture.CaptureBackupRollback(ctx, rollbackScope)
		} else if n.pnlResetOwner != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(), fmt.Errorf("reset scheduler requires scoped rollback capture")
		} else {
			rollback, err = n.realm.ExportBackup(ctx, rollbackScope)
		}
		if err == nil {
			rollback.Data = backup.FilterData(rollback.Data, normalizedScope)
		}
	}
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(),
			fmt.Errorf("capture restore rollback state: %w", err)
	}

	effectiveOpts := opts
	effectiveOpts.Scope = normalizedScope
	effectiveOpts.OnlineCaller = &caller
	effectiveOpts.CheckBalanceSeed = n.checkBalanceSeed
	if n.accountMode != nil {
		effectiveOpts.CurrentDefault = n.accountMode.Current()
	}
	if n.pnlResetOwner != nil {
		if err := n.pnlResetOwner.ValidateRestore(ctx, archive, effectiveOpts); err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(), err
		}
	}
	summary, err := n.realm.RestoreBackup(ctx, archive, effectiveOpts)
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(),
			fmt.Errorf("restore backup: %w", err)
	}
	durableCtx := context.WithoutCancel(ctx)
	// A runtime restore is already the committed desired truth. Portable
	// rollback would assign fresh stable engine ids and can overwrite quotes
	// arriving from the market-data manager outside this gate. Do not roll it
	// back behind a serving engine; fail-stop and let restart hydrate the
	// committed store. Non-runtime scopes have no engine identity and are safe
	// to roll back with their exact scoped archive.
	failAfterCommit := func(operation string, cause error) error {
		if runtimeScope {
			return n.fatalReconciliation(operation, cause)
		}
		return n.rollbackStore(
			durableCtx, rollback, normalizedScope,
			opts.TradingProviderRequiresFeeAccount, cause,
		)
	}

	afterMode, err := n.storedSpotFundsLimitMode(durableCtx)
	if err != nil {
		return backup.RestoreSummary{}, n.currentMarketDataSink(),
			failAfterCommit(
				"read spot funds limit mode after committed backup restore",
				fmt.Errorf("read restored spot funds limit mode: %w", err),
			)
	}

	var afterRuntime restoreRuntimeSnapshot
	plan := restoreRuntimePlan{}
	if runtimeScope {
		afterRuntime, err = n.captureRestoreRuntimeSnapshot(durableCtx)
		if err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(),
				failAfterCommit(
					"capture committed restore runtime state",
					fmt.Errorf("capture restored runtime snapshot: %w", err),
				)
		}
		plan, err = classifyRestoreRuntimeDelta(beforeRuntime, afterRuntime)
		if err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(),
				failAfterCommit(
					"classify committed restore runtime delta",
					fmt.Errorf("classify restored runtime delta: %w", err),
				)
		}
		if plan.marketDataNeedsClear && !plan.rebuild {
			if _, ok := n.currentMarketDataSink().(marketdata.QuoteClearer); !ok {
				plan.rebuild = true
				plan.reason = "live market-data sink cannot clear restored quotes"
			}
		}
	}

	if plan.rebuild {
		pairs, err := changedRestoreMarketDataPairs(beforeRuntime, afterRuntime)
		if err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(),
				failAfterCommit(
					"clear market data for committed backup restore",
					fmt.Errorf("collect restored market-data pairs: %w", err),
				)
		}
		if err := clearMarketDataPairs(n.currentMarketDataSink(), pairs); err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(),
				failAfterCommit(
					"clear market data for committed backup restore",
					fmt.Errorf("clear restored market data: %w", err),
				)
		}
		if err := n.rebuildEngineFromStore(durableCtx); err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(),
				failAfterCommit(
					"rebuild engine for committed backup restore",
					fmt.Errorf(
						"rebuild engine for backup restore (%s): %w",
						plan.reason, err,
					),
				)
		}
		summary.RestartRequired = true
	} else {
		summary.RestartRequired = false
		if plan.runtimeChanged {
			if err := n.applyRestoreRuntimeDelta(
				durableCtx, beforeRuntime, afterRuntime, plan,
			); err != nil {
				return backup.RestoreSummary{}, n.currentMarketDataSink(),
					failAfterCommit(
						"publish committed backup restore online",
						fmt.Errorf("publish restored runtime state online: %w", err),
					)
			}
		}
	}

	if beforeMode != afterMode && !plan.rebuild {
		if err := n.currentEngine().SetSpotFundsLimitMode(
			durableCtx, afterMode,
		); err != nil {
			return backup.RestoreSummary{}, n.currentMarketDataSink(),
				failAfterCommit(
					"apply restored spot funds limit mode",
					fmt.Errorf("apply restored spot funds limit mode %q: %w", afterMode, err),
				)
		}
	}

	if err := n.audit(durableCtx, caller, store.AuditEntry{
		Action: domain.AuditActionRestoreBackup,
		Detail: domain.NewAuditDetail(domain.AuditDetailRestoreBackup, domain.AuditDetailParams{
			"realm":       archive.Manifest.Realm.Code,
			"restoreMode": string(opts.Mode),
		}),
	}); err != nil {
		if !runtimeScope && beforeMode != afterMode {
			if rollbackErr := n.currentEngine().SetSpotFundsLimitMode(
				durableCtx, beforeMode,
			); rollbackErr != nil {
				return backup.RestoreSummary{}, n.currentMarketDataSink(),
					n.fatalReconciliation(
						"rollback spot funds limit mode after restore audit failure",
						errors.Join(err, rollbackErr),
					)
			}
		}
		cause := fmt.Errorf("audit restore backup: %w", err)
		if runtimeScope {
			notificationErr := n.publishTradingAccessTransitions(ctx, beforeAccess, "", "", caller)
			return summary, n.currentMarketDataSink(), errors.Join(
				failAfterCommit("audit committed backup restore", cause), notificationErr,
			)
		}
		return backup.RestoreSummary{}, n.currentMarketDataSink(),
			failAfterCommit("audit committed backup restore", cause)
	}

	if err := n.publishTradingAccessTransitions(ctx, beforeAccess, "", "", caller); err != nil {
		return summary, n.currentMarketDataSink(), err
	}
	return summary, n.currentMarketDataSink(), nil
}

func (n *localNode) ResetDatabase(
	ctx context.Context, _ MutationKey,
	caller domain.Caller,
) (resetSink marketdata.Sink, resultErr error) {
	defer n.accountBlocksChanged()
	if caller.TightenOnly() {
		return n.currentMarketDataSink(), fmt.Errorf("reset database: %w", domain.ErrLoosening)
	}
	resume, err := n.suspendPnlResetScheduler()
	if err != nil {
		return n.currentMarketDataSink(), err
	}
	defer func() { resultErr = errors.Join(resultErr, resume()) }()
	if err := n.beginEngineRestart(); err != nil {
		return n.currentMarketDataSink(), err
	}
	defer n.endEngineRestart()

	if err := n.db.Reset(ctx); err != nil {
		if errors.Is(err, store.ErrResetCommitted) {
			return n.currentMarketDataSink(), n.fatalReconciliation(
				"complete committed database reset", err,
			)
		}
		return n.currentMarketDataSink(), fmt.Errorf("reset database: %w", err)
	}
	durableCtx := context.WithoutCancel(ctx)
	// Reset is the durable commit point: the previous store no longer exists.
	// Every later failure is fatal because the old engine cannot be reconciled
	// by rolling the database back.
	committedFailure := func(operation string, err error) (marketdata.Sink, error) {
		return n.currentMarketDataSink(), n.fatalReconciliation(operation, err)
	}
	// The backend keeps the connector manager stopped for the whole reset, so no
	// publisher can push while the service is rotated. The old engine remains
	// current until rebuildEngineFromStore swaps it, but its policies hold
	// refcounted native-handle clones that remain valid when Service.Close runs
	// concurrently. Rotating after Reset preserves its durable commit point: all
	// later reconciliation failures remain fatal.
	n.currentEngine().CloseMarketDataService()
	realm, err := n.db.ForRealm(durableCtx, n.realmID)
	if err != nil {
		return committedFailure(
			"rebind realm after database reset",
			fmt.Errorf("rebind realm after reset: %w", err),
		)
	}
	n.realm = realm
	if err := n.ensureOperatorPrincipal(durableCtx, realm); err != nil {
		return committedFailure("ensure operator after database reset", err)
	}
	if err := n.rebuildEngineFromStore(durableCtx); err != nil {
		return committedFailure(
			"rebuild engine after database reset",
			fmt.Errorf("rebuild engine after reset: %w", err),
		)
	}
	if err := n.audit(durableCtx, caller, store.AuditEntry{
		Action: domain.AuditActionResetDatabase,
		Detail: domain.NewAuditDetail(domain.AuditDetailResetDatabase, nil),
	}); err != nil {
		return committedFailure(
			"audit database reset",
			fmt.Errorf("audit reset database: %w", err),
		)
	}
	return n.currentMarketDataSink(), nil
}

func (n *localNode) ensureOperatorPrincipal(
	ctx context.Context, realm store.RealmStore,
) error {
	// The default composition attributes every operator action to this
	// single principal.
	err := realm.CreatePrincipal(ctx, domain.Principal{Code: domain.PrincipalOperator})
	if err != nil && !errors.Is(err, domain.ErrAlreadyExists) {
		return fmt.Errorf("ensure operator principal: %w", err)
	}
	return nil
}

// seedAccountBlockSource is the optional capability an engine adapter exposes to
// report the account blocks the engine latched while the handle was seeded from
// persisted state: a restored P&L that is halted, or that already breaches its
// barrier, kill-switches the account as it is seeded. engine.BuildFunc hands the
// node only the Engine, so the blocks ride on the fresh handle and the node
// drains them here. An adapter that cannot block while seeding just omits it.
type seedAccountBlockSource interface {
	SeedAccountBlocks() []domain.AccountBlock
}

// mirrorSeedAccountBlocks persists and audits the blocks eng latched while being
// seeded. The engine already rejects every order for these accounts, so the
// store must record the block before any lane runs, or the account reads as
// tradable while every order dies with no audit row naming the cause. Callers
// hold the restart or live-policy gate, so no lane can observe the gap.
func (n *localNode) mirrorSeedAccountBlocks(
	ctx context.Context, eng engine.Engine,
) error {
	source, ok := eng.(seedAccountBlockSource)
	if !ok {
		return nil
	}
	return n.mirrorPolicyConfigurationBlocks(
		ctx, domain.PolicySpotFundsPnlBoundsKillSwitch, source.SeedAccountBlocks(),
	)
}

func (n *localNode) rebuildEngineFromStore(ctx context.Context) error {
	preparedFailure := func(err error) error {
		return &engineRebuildError{err: err, phase: engineRebuildPrepared}
	}
	snap, _, err := n.loadSnapshot(ctx)
	if err != nil {
		return preparedFailure(fmt.Errorf("load restored snapshot: %w", err))
	}
	next, err := n.build(snap)
	if err != nil {
		return preparedFailure(fmt.Errorf("build restored engine: %w", err))
	}
	if next == nil {
		return preparedFailure(fmt.Errorf("build restored engine returned nil"))
	}
	prev := n.swapEngine(next)
	if prev != nil && prev != next {
		prev.Stop()
	}
	// The rebuilt handle is already live. Any failure from this point must be
	// handled as committed: rolling the store back would put it behind the
	// replacement engine that is now serving.
	if err := n.mirrorSeedAccountBlocks(ctx, next); err != nil {
		return &engineRebuildError{
			err:   fmt.Errorf("mirror rebuilt engine seed blocks: %w", err),
			phase: engineRebuildCommitted,
		}
	}
	return nil
}

func (n *localNode) currentMarketDataSink() marketdata.Sink {
	n.engineMu.RLock()
	defer n.engineMu.RUnlock()
	return n.engine.MarketDataSink()
}

func (n *localNode) swapEngine(next engine.Engine) engine.Engine {
	n.engineMu.Lock()
	defer n.engineMu.Unlock()
	prev := n.engine
	n.engine = next
	return prev
}

func (n *localNode) currentEngine() engine.Engine {
	n.engineMu.RLock()
	defer n.engineMu.RUnlock()
	return n.engine
}

func (n *localNode) beginLane() (engine.Engine, func(), error) {
	n.laneGate.RLock()
	if n.restarting.Load() {
		n.laneGate.RUnlock()
		return nil, nil, fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	return n.currentEngine(), n.laneGate.RUnlock, nil
}

func (n *localNode) beginLaneRead() (engine.Engine, func()) {
	n.laneGate.RLock()
	return n.currentEngine(), n.laneGate.RUnlock
}

// CurrentMarketDataSink returns the current engine's quote sink so the
// market-data runtime can re-adopt it after an engine rebuild.
func (n *localNode) CurrentMarketDataSink() marketdata.Sink {
	return n.currentMarketDataSink()
}

func (n *localNode) beginMutation() error {
	if n.restarting.Load() {
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	n.mutate.Lock()
	if n.restarting.Load() {
		n.mutate.Unlock()
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	return nil
}

func (n *localNode) endMutation() {
	n.mutate.Unlock()
}

// beginLivePolicyConfiguration excludes account lanes while a policy update is
// applied and its engine-reported account blocks are mirrored into the store.
// Unlike beginEngineRestart it keeps the live engine in place and therefore
// does not set restarting.
func (n *localNode) beginLivePolicyConfiguration() error {
	n.laneGate.Lock()
	if n.restarting.Load() {
		n.laneGate.Unlock()
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	n.mutate.Lock()
	if n.restarting.Load() {
		n.mutate.Unlock()
		n.laneGate.Unlock()
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	return nil
}

func (n *localNode) endLivePolicyConfiguration() {
	n.mutate.Unlock()
	n.laneGate.Unlock()
}

// beginLiveIdentityPublication quiesces every account lane while Officer
// publishes account or group dictionary changes into the live adapter and
// engine. This is not a synthetic group lane or an engine restart: it keeps the
// current engine and market-data sink in place and does not set restarting.
func (n *localNode) beginLiveIdentityPublication() error {
	n.laneGate.Lock()
	if n.restarting.Load() {
		n.laneGate.Unlock()
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	n.mutate.Lock()
	if n.restarting.Load() {
		n.mutate.Unlock()
		n.laneGate.Unlock()
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	return nil
}

func (n *localNode) endLiveIdentityPublication() {
	n.mutate.Unlock()
	n.laneGate.Unlock()
}

func (n *localNode) beginEngineRestartFromLane(endLane func()) error {
	if !n.restarting.CompareAndSwap(false, true) {
		endLane()
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting,
		)
	}
	// Reserve the restart before releasing the admitted lane. New lane and
	// store-only mutations now reject instead of entering the uncertain state.
	endLane()
	n.laneGate.Lock()
	n.mutate.Lock()
	return nil
}

func (n *localNode) beginEngineRestart() error {
	if !n.restarting.CompareAndSwap(false, true) {
		return fmt.Errorf(
			"engine restart in progress; mutating requests are rejected until rebuild completes: %w",
			domain.ErrEngineRestarting)
	}
	n.laneGate.Lock()
	n.mutate.Lock()
	return nil
}

func (n *localNode) waitEngineRestart(ctx context.Context) error {
	n.engineMu.Lock()
	if !n.restarting.Load() {
		n.engineMu.Unlock()
		return nil
	}
	if n.restartDone == nil {
		n.restartDone = make(chan struct{})
	}
	done := n.restartDone
	n.engineMu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (n *localNode) endEngineRestart() {
	// Clear the restart flag before releasing the mutation lock so a mutating
	// request that wins the lock next sees restarting=false and proceeds, rather
	// than racing the flag and rejecting spuriously.
	n.engineMu.Lock()
	n.restarting.Store(false)
	if n.restartDone != nil {
		close(n.restartDone)
		n.restartDone = nil
	}
	n.engineMu.Unlock()
	n.mutate.Unlock()
	n.laneGate.Unlock()
}

// guardTightenOnlyRebuild refuses a tighten-only caller's mutation that
// rebuilds the engine while any rate-limit barrier is configured. Every engine
// build starts a fresh rate-limit policy with empty counters, so the rebuild
// would reset every live rate window and let the caller exceed a rate limit.
// It returns nil for a caller that is not tighten-only.
func (n *localNode) guardTightenOnlyRebuild(
	ctx context.Context, caller domain.Caller,
) error {
	if !caller.TightenOnly() {
		return nil
	}
	limits, err := n.realm.ListRateLimits(ctx, "")
	if err != nil {
		return fmt.Errorf("read rate limits for engine rebuild: %w", err)
	}
	if len(limits) == 0 {
		return nil
	}
	return fmt.Errorf(
		"the engine rebuild would reset every rate-limit window: %w",
		domain.ErrLoosening,
	)
}

func (n *localNode) rollbackStore(
	ctx context.Context,
	rollback backup.Archive,
	scope backup.Scope,
	tradingProviderRequiresFeeAccount func(provider string) (bool, error),
	err error,
) error {
	currentSigningKeys, listErr := n.realm.ListSigningKeys(ctx)
	if listErr != nil {
		return n.fatalReconciliation(
			"rollback store",
			errors.Join(
				err,
				fmt.Errorf(
					"rollback not attempted: list current signing keys: %w",
					listErr,
				),
			),
		)
	}
	currentSigningKeyIDs := make(map[string]struct{}, len(currentSigningKeys))
	for _, key := range currentSigningKeys {
		currentSigningKeyIDs[key.KeyID] = struct{}{}
	}
	missingSigningKeyIDs := make([]string, 0)
	for _, key := range rollback.Data.SigningKeys {
		if _, ok := currentSigningKeyIDs[key.KeyID]; !ok {
			missingSigningKeyIDs = append(missingSigningKeyIDs, key.KeyID)
		}
	}
	if len(missingSigningKeyIDs) != 0 {
		return n.fatalReconciliation(
			"rollback store",
			errors.Join(
				err,
				fmt.Errorf(
					"rollback not attempted because it would replace signing key material "+
						"the archive cannot carry; missing signing key ids: %q",
					missingSigningKeyIDs,
				),
			),
		)
	}

	// The rollback restores the prior state through the same trading checks,
	// so it needs the caller's provider capability lookup too.
	_, restoreErr := n.realm.RestoreBackup(ctx, rollback, backup.RestoreOptions{
		CheckBalanceSeed:                  n.checkBalanceSeed,
		Scope:                             scope,
		Mode:                              backup.RestoreModeReplaceAll,
		TradingProviderRequiresFeeAccount: tradingProviderRequiresFeeAccount,
	})
	if restoreErr != nil {
		return n.fatalReconciliation(
			"rollback store",
			errors.Join(err, fmt.Errorf("rollback restore backup: %w", restoreErr)),
		)
	}
	// The prior scoped store state is restored, but the forward commit makes
	// this a post-commit failure rather than a caller fault.
	return internalPostCommitNodeMutationError(err)
}

// WithBalanceSeedCheck installs check for the node's forward and compensating
// restores, overriding any caller-supplied opts.CheckBalanceSeed.
// NewLocalNode rejects a nil check.
//
// Restores that write balances or change account status require the check.
// The check runs synchronously inside the restore transaction, which holds
// SQLite's single connection. The check must use only its arguments and
// must never call the store or a running engine.
// SDK refusal is a validation error. A missing or failed check is internal.
//
// A direct online restore that changes active short-sale proceeds, or clears
// the average price or P&L halt of an open position and leaves neither, also
// requires the check for every remaining active balance, even untouched
// ones. Status changes require the check even for an empty set.
func WithBalanceSeedCheck(check backup.BalanceSeedCheck) LocalOption {
	return func(n *localNode) error {
		if check == nil {
			return errors.New("nil balance seed check")
		}
		n.checkBalanceSeed = check
		return nil
	}
}
