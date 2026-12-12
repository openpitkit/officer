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
	"slices"

	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/param"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/store"
)

// CreateAccount persists a new account, publishes its stable engine id into the
// live resolver, applies the initial runtime state through synchronized lanes,
// and audits the action. The live identity gate keeps the engine, dispatcher,
// and market-data sink in place while no admitted lane can observe a partial
// identity publication. A tighten-only caller is refused with
// domain.ErrLoosening before anything is read or written.
func (n *localNode) CreateAccount(
	ctx context.Context, _ MutationKey, account domain.Account, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) (result domain.Account, resultErr error) {
	defer n.accountBlocksChanged()
	ctx, finish := PostCommitNotifications(ctx)
	defer func() {
		if err := finish(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	if err := guardTightenOnlyAccountCreation(
		"create account", account.Code, caller,
	); err != nil {
		return domain.Account{}, err
	}
	if err := n.beginLiveIdentityPublication(); err != nil {
		return domain.Account{}, err
	}
	defer n.endLiveIdentityPublication()

	if err := domain.ValidateAccountID(account.Code); err != nil {
		return domain.Account{}, err
	}
	assets, err := n.requestedAssets(ctx, missingAsset, account.Currency)
	if err != nil {
		return domain.Account{}, err
	}
	if err := n.registerRequestedAssets(ctx, assets, "create account currency", caller); err != nil {
		return domain.Account{}, err
	}
	eng := n.currentEngine()
	resolver := eng

	created, err := n.realm.CreateAccount(ctx, account)
	if err != nil {
		return domain.Account{}, fmt.Errorf("create account: %w", err)
	}
	// The account is durable; finish applying its runtime state.
	ctx = context.WithoutCancel(ctx)

	if err := resolver.AddAccountResolverEntry(created); err != nil {
		rollbackErr := n.realm.DeleteAccount(ctx, created.Code, true)
		resultErr := errors.Join(
			fmt.Errorf("publish account resolver entry: %w", err),
			optionalOperationError("rollback created account", rollbackErr),
		)
		if rollbackErr != nil {
			resultErr = n.reconcileEngineAfterFailure(
				ctx,
				"reconcile engine after account rollback failure",
				resultErr,
			).err
		}
		return domain.Account{}, internalPostCommitNodeMutationError(resultErr)
	}

	var initialCurrency *string
	if created.Currency != "" {
		initialCurrency = &created.Currency
	}
	var initialBlock *accountRuntimeBlock
	if created.Blocked {
		initialBlock = &accountRuntimeBlock{
			blocked: true,
			cause: domain.AccountBlock{
				Account: created.Code,
				Policy:  created.BlockPolicy,
				Code:    created.BlockCode,
				Reason:  created.BlockReason,
				Details: created.BlockDetails,
			},
		}
	}
	_, engineApplied, applyErr := n.runAccountRuntimeChain(
		ctx,
		eng,
		created,
		"apply initial account runtime state",
		initialCurrency,
		nil,
		initialBlock,
	)
	if applyErr == nil && created.GroupCode != "" {
		groupApplied, groupErr := n.applyGroupMove(
			ctx, eng, created, "", created.GroupCode, nil,
		)
		engineApplied = engineApplied || groupApplied
		applyErr = groupErr
	}
	if applyErr != nil {
		if !engineApplied {
			return domain.Account{}, applyErr
		}
		// Account retirement is not available in the SDK yet. Once the resolver
		// alias was published, a failed initial runtime mutation is reconciled by
		// deleting the store row and rebuilding from the surviving snapshot.
		rollbackErr := n.realm.DeleteAccount(ctx, created.Code, true)
		cause := errors.Join(
			fmt.Errorf("apply created account runtime state: %w", applyErr),
			optionalOperationError("rollback created account", rollbackErr),
		)
		return domain.Account{}, internalPostCommitNodeMutationError(
			n.reconcileEngineAfterFailure(
				ctx, "reconcile engine after account create failure", cause,
			).err,
		)
	}

	if err := n.publishTradingAccessTransitions(ctx, nil, created.Code, "", caller); err != nil {
		return created, err
	}
	if err := n.audit(ctx, caller, store.AuditEntry{
		Action:          domain.AuditActionCreateAccount,
		AccountIdentity: created.EngineAccountID,
		Account:         created.Code,
		AccountTitle:    created.Title,
		Detail: domain.NewAuditDetail(
			domain.AuditDetailCreateAccount,
			domain.AuditDetailParams{"account": created.Code.String()},
		),
	}); err != nil {
		return domain.Account{}, n.fatalPostEngineAuditByCode(
			"audit create account", "account", created.Code.String(),
			fmt.Errorf("audit create account: %w", err),
		)
	}
	return created, nil
}

func optionalOperationError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

type administrativeChainState struct {
	ctx                  context.Context
	err                  error
	engineApplied        bool
	persistenceCompleted bool
	failureOperation     string
}

func (n *localNode) administrativeChainTerminalError(
	operation string,
	subjectKind string,
	subjectCode string,
	state *administrativeChainState,
	outcome asyncengine.ChainOutcome,
) error {
	if !state.engineApplied || outcome.Err == nil ||
		errors.Is(state.err, domain.ErrNoChange) {
		return state.err
	}
	switch state.err.(type) {
	case internalPostCommitNodeMutationFailure:
		return state.err
	}
	failureOperation := state.failureOperation
	if failureOperation == "" {
		failureOperation = operation
		if state.persistenceCompleted {
			failureOperation = "audit " + operation
		}
	}
	return n.fatalPostEngineAuditByCode(
		failureOperation,
		subjectKind,
		subjectCode,
		chainRootCause(outcome.Err),
	)
}

func isInternalPostCommitNodeMutation(err error) bool {
	var value internalPostCommitNodeMutationFailure
	return errors.As(err, &value)
}

func (n *localNode) reconcileAdministrativeChainFailure(
	ctx context.Context,
	operation string,
	err error,
) error {
	if !administrativeChainNeedsReconciliation(err) {
		return err
	}
	return internalPostCommitNodeMutationError(
		n.reconcileEngineAfterFailure(
			context.WithoutCancel(ctx),
			"reconcile engine after "+operation+" failure",
			err,
		).err,
	)
}

func administrativeChainNeedsReconciliation(err error) bool {
	return err != nil &&
		!isInternalPostCommitNodeMutation(err) &&
		errors.Is(err, asyncengine.ErrChainRetryUnsafe)
}

func validateAccountAdministrativeSource(
	account domain.Account,
	source param.AccountID,
) error {
	if err := domain.ValidateEngineAccountID(account.EngineAccountID); err != nil {
		return domain.Internal(err)
	}
	if account.EngineAccountID.Uint64() != uint64(source.Handle()) {
		return fmt.Errorf(
			"account %q engine identity does not match the live resolver",
			account.Code,
		)
	}
	return nil
}

func validateGroupAdministrativeSource(
	group domain.AccountGroup,
	source param.AccountGroupID,
) error {
	if group.Code == "" && group.EngineGroupID == 0 {
		if source == param.DefaultAccountGroup {
			return nil
		}
		return fmt.Errorf(
			"default group does not match the live resolver",
		)
	}
	if err := domain.ValidateEngineGroupID(group.EngineGroupID); err != nil {
		return domain.Internal(err)
	}
	if uint32(group.EngineGroupID) != uint32(source.Handle()) {
		return fmt.Errorf(
			"group %q engine identity does not match the live resolver",
			group.Code,
		)
	}
	return nil
}

func administrativeGroupSource(
	resolver engine.DictionaryResolver,
	group domain.AccountGroup,
) (param.AccountGroupID, error) {
	if group.Code == "" {
		if group.EngineGroupID != 0 {
			return param.AccountGroupID{}, fmt.Errorf(
				"default group has an invalid engine identity",
			)
		}
		return param.DefaultAccountGroup, nil
	}
	if err := domain.ValidateEngineGroupID(group.EngineGroupID); err != nil {
		return param.AccountGroupID{}, fmt.Errorf(
			"group %q engine id: %w", group.Code, domain.Internal(err),
		)
	}
	source, err := resolver.ResolveGroup(group.Code)
	if err != nil {
		return param.AccountGroupID{}, fmt.Errorf(
			"resolve group %q from the live dictionary: %w",
			group.Code,
			domain.Internal(err),
		)
	}
	if err := validateGroupAdministrativeSource(group, source); err != nil {
		return param.AccountGroupID{}, err
	}
	return source, nil
}

type accountBlockChainState struct {
	administrativeChainState
	previous domain.Account
	blocked  bool
	reason   string
}

// SetAccountBlocked blocks or unblocks an active account through its SDK lane.
// An archived account's block and audit are stored without touching the engine.
// First-time blocks and unblocks keep persistence and audit in one chain;
// operator re-blocks use the lane's reason-replacement operation. missing
// decides whether a kill-switch aimed at an account Officer does not know yet
// registers it first or is rejected.
func (n *localNode) SetAccountBlocked(
	ctx context.Context, _ MutationKey, account domain.AccountID, blocked bool, reason string,
	missing domain.MissingAccountPolicy, caller domain.Caller,
) (domain.Account, error) {
	if blocked {
		if err := domain.ValidateBlockReason(reason); err != nil {
			return domain.Account{}, err
		}
	}
	// Only missing accounts need registration. Blocking an archived account
	// does not publish an identity.
	if err := domain.ValidateAccountID(account); err != nil {
		return domain.Account{}, err
	}
	if err := domain.ValidateMissingAccountPolicy(missing); err != nil {
		return domain.Account{}, err
	}
	if _, exists, err := n.realm.GetAccount(ctx, account); err != nil {
		return domain.Account{}, err
	} else if !exists {
		if err := n.ensureAccountAndAssetsRegisteredExclusive(ctx, account, missing, blockOperation(blocked), caller); err != nil {
			return domain.Account{}, err
		}
	}
	eng, endLane, err := n.beginLane()
	if err != nil {
		return domain.Account{}, err
	}
	laneHeld := true
	defer func() {
		if laneHeld {
			endLane()
		}
	}()

	previous, err := n.readAccount(ctx, account)
	if err != nil {
		return domain.Account{}, err
	}
	if previous.Archived {
		if err := n.beginMutation(); err != nil {
			return domain.Account{}, err
		}
		defer n.endMutation()
		previous, err = n.readAccount(ctx, account)
		if err != nil {
			return domain.Account{}, err
		}
	}
	if blocked && previous.Blocked && caller.TightenOnly() {
		return previous, nil
	}
	if blocked && previous.Blocked && previous.BlockCode != "" {
		return domain.Account{}, fmt.Errorf("account %q is already blocked by typed cause %q; unblock it before applying an operator reason: %w", account, previous.BlockCode, domain.ErrConflict)
	}
	if previous.Archived {
		if err := ctx.Err(); err != nil {
			return domain.Account{}, err
		}
		ctx = context.WithoutCancel(ctx)
		if err := n.realm.SetAccountBlocked(ctx, account, blocked, reason); err != nil {
			return domain.Account{}, fmt.Errorf("set account blocked: %w", err)
		}
		if err := n.auditAccountBlock(ctx, caller, previous, blocked, reason); err != nil {
			return domain.Account{}, n.fatalPostCommitAudit("audit account block", account, err)
		}
		return n.writtenAccount(ctx, account)
	}
	source, err := eng.AccountID(account)
	if err != nil {
		return domain.Account{}, err
	}
	if err := validateAccountAdministrativeSource(previous, source); err != nil {
		return domain.Account{}, fmt.Errorf("read account for block: %w", err)
	}
	// Replacing a reason and changing notes both persist outside the
	// account chain. Keep the row read together with the block write.
	var stored domain.Account
	var readErr error
	write := func(ctx context.Context) error {
		n.mutate.Lock()
		defer n.mutate.Unlock()
		if err := n.realm.SetAccountBlocked(ctx, account, blocked, reason); err != nil {
			return err
		}
		stored, readErr = n.writtenAccount(ctx, account)
		return nil
	}
	if blocked && previous.Blocked {
		pending := eng.AsyncEngine().Accounts().ReplaceBlockReason(
			ctx, source, reason,
		)
		if _, replaceErr := pending.Await(context.Background()); replaceErr != nil {
			return domain.Account{}, fmt.Errorf("replace account block reason: %w", replaceErr)
		}
		mutationCtx := context.WithoutCancel(ctx)
		if storeErr := write(mutationCtx); storeErr != nil {
			return domain.Account{}, n.fatalPostEnginePersistence(
				"set account blocked",
				account,
				errors.Join(
					fmt.Errorf("set account blocked: %w", storeErr),
					asyncengine.ErrChainRetryUnsafe,
				),
			)
		}
		if auditErr := n.auditAccountBlock(mutationCtx, caller, previous, true, reason); auditErr != nil {
			return domain.Account{}, n.fatalPostCommitAudit(
				"audit account block",
				account,
				errors.Join(
					fmt.Errorf("audit account block: %w", auditErr),
					asyncengine.ErrChainRetryUnsafe,
				),
			)
		}
		return stored, readErr
	}
	state := &accountBlockChainState{
		administrativeChainState: administrativeChainState{ctx: ctx},
		blocked:                  blocked,
		reason:                   reason,
	}
	begin := func(context.Context) (*accountBlockChainState, error) {
		if ctxErr := state.ctx.Err(); ctxErr != nil {
			state.err = fmt.Errorf("engine: account block cancelled: %w", ctxErr)
			return nil, state.err
		}
		previous, ok, readErr := n.realm.GetAccount(state.ctx, account)
		if readErr != nil {
			state.err = fmt.Errorf("read account for block: %w", readErr)
			return nil, state.err
		}
		if !ok {
			state.err = fmt.Errorf(
				"account %q: %w", account, domain.ErrNotFound,
			)
			return nil, state.err
		}
		if validateErr := validateAccountAdministrativeSource(
			previous, source,
		); validateErr != nil {
			state.err = fmt.Errorf("read account for block: %w", validateErr)
			return nil, state.err
		}
		if blocked && previous.Blocked && caller.TightenOnly() {
			state.previous = previous
			state.err = domain.ErrNoChange
			return nil, state.err
		}
		if blocked && previous.Blocked && previous.BlockCode != "" {
			state.err = fmt.Errorf("account %q is already blocked by typed cause %q; unblock it before applying an operator reason: %w", account, previous.BlockCode, domain.ErrConflict)
			return nil, state.err
		}
		state.previous = previous
		state.failureOperation = "apply account block"
		return state, nil
	}
	persist := func(state *accountBlockChainState) error {
		state.engineApplied = true
		mutationCtx := context.WithoutCancel(state.ctx)
		state.failureOperation = "set account blocked"
		if err := write(mutationCtx); err != nil {
			state.err = fmt.Errorf("set account blocked: %w", err)
			return state.err
		}
		state.persistenceCompleted = true
		state.failureOperation = "audit account block"
		if err := n.auditAccountBlock(mutationCtx, caller, state.previous, state.blocked, state.reason); err != nil {
			state.err = fmt.Errorf("audit account block: %w", err)
			return state.err
		}
		return nil
	}
	builder := asyncengine.Chain(source, begin)
	if blocked {
		builder.BlockAccount(asyncengine.BlockHooks[*accountBlockChainState]{
			Reason: func(
				_ context.Context, state *accountBlockChainState,
			) (string, error) {
				return state.reason, nil
			},
			OnBlocked: func(
				_ context.Context, state *accountBlockChainState,
			) error {
				return persist(state)
			},
		})
	} else {
		builder.UnblockAccount(asyncengine.UnblockHooks[*accountBlockChainState]{
			OnUnblocked: func(
				_ context.Context, state *accountBlockChainState,
			) error {
				return persist(state)
			},
		})
	}
	runner := builder.Finally(func(
		_ context.Context,
		state *accountBlockChainState,
		outcome asyncengine.ChainOutcome,
	) error {
		state.err = n.administrativeChainTerminalError(
			"account block",
			"account",
			account.String(),
			&state.administrativeChainState,
			outcome,
		)
		return nil
	})
	_, chainErr := runner.Run(
		ctx, eng.AsyncEngine(),
	).Await(context.Background())
	if errors.Is(state.err, domain.ErrNoChange) {
		return state.previous, nil
	}
	runErr := accountChainRunError("account block", state.err, chainErr)
	if administrativeChainNeedsReconciliation(runErr) {
		// Reserve restart ownership before releasing the admitted account lane.
		// beginEngineRestartFromLane consumes endLane on both outcomes.
		if restartErr := n.beginEngineRestartFromLane(endLane); restartErr != nil {
			laneHeld = false
			return domain.Account{}, internalPostCommitNodeMutationError(
				errors.Join(runErr, restartErr),
			)
		}
		laneHeld = false
		defer n.endEngineRestart()
	}
	if runErr != nil {
		return domain.Account{}, n.reconcileAdministrativeChainFailure(ctx, "account block", runErr)
	}
	return stored, readErr
}

func (n *localNode) auditAccountBlock(ctx context.Context, caller domain.Caller, previous domain.Account, blocked bool, reason string) error {
	defer n.accountBlocksChanged()
	action := domain.AuditActionBlock
	detail := blockDetail(previous.Code, reason)
	if !blocked {
		action = domain.AuditActionUnblock
		detail = unblockDetail(previous.Code, reason)
	}
	return n.audit(ctx, caller, store.AuditEntry{Action: action, Account: previous.Code, AccountTitle: previous.Title, AccountIdentity: previous.EngineAccountID, Detail: detail})
}

// blockOperation names the triggering operation recorded on an account created
// by a kill-switch request.
func blockOperation(blocked bool) string {
	if blocked {
		return "block account"
	}
	return "unblock account"
}

// mirrorEngineBlocksAudit writes one system-sourced audit row per engine-recorded
// account block, naming the triggering order and the engine's reason. The block
// UPDATE itself is folded into RecordOrderSettlement's tx (atomic with the fill);
// this audit row is observational and runs post-commit as a best-effort write, so
// a crash between commit and audit leaves the account blocked but the audit cause
// briefly missing - an accepted weak-consistency window, since the audit is not
// part of the financial invariant.
func (n *localNode) mirrorEngineBlocksAudit(
	ctx context.Context, order domain.ExternalID,
	blocks []domain.AccountBlock,
	identity domain.EngineAccountID,
) error {
	if len(blocks) == 0 {
		return nil
	}
	defer n.accountBlocksChanged()
	for _, block := range blocks {
		// A kill-switch block is engine-initiated: it carries no actor principal
		// (the store rejects a non-existent principal code, and the audit row's
		// Actor is empty for system origin). SourceSystem marks the engine channel,
		// and the detail names the engine cause.
		if err := n.realm.AppendAudit(ctx, store.AuditEntry{
			Source:          domain.SourceSystem,
			Action:          domain.AuditActionBlock,
			Account:         block.Account,
			Detail:          engineBlockDetail(order, block),
			AccountIdentity: identity,
		}); err != nil {
			return fmt.Errorf("audit engine block: %w", err)
		}
	}
	return nil
}

// mirrorPolicyConfigurationBlocks persists and audits blocks the engine already
// applied while accepting a policy update. The caller holds the live-policy or
// restart gate, so no account lane can observe the SDK block before the store
// reflects it.
func (n *localNode) mirrorPolicyConfigurationBlocks(
	ctx context.Context, policy string, blocks []domain.AccountBlock,
) error {
	if len(blocks) == 0 {
		return nil
	}
	defer n.accountBlocksChanged()
	// The engine has already accepted the update and applied these blocks. A
	// client disconnect must not cancel the durable mirror and leave the account
	// appearing tradable to Officer while the engine rejects it.
	ctx = context.WithoutCancel(ctx)
	seen := make(map[domain.AccountID]struct{}, len(blocks))
	for _, block := range blocks {
		if block.Account == "" {
			return n.fatalPostEngineAuditByCode(
				"record policy configuration block", "account", "unknown",
				fmt.Errorf("policy configuration block has no account"),
			)
		}
		if _, duplicate := seen[block.Account]; duplicate {
			continue
		}
		seen[block.Account] = struct{}{}
		account, ok, err := n.realm.GetAccount(ctx, block.Account)
		if err != nil {
			return n.fatalPostEngineAuditByCode(
				"read policy configuration block state", "account", block.Account.String(),
				fmt.Errorf("read policy configuration block state: %w", err),
			)
		}
		if !ok {
			return n.fatalPostEngineAuditByCode(
				"record policy configuration block", "account", block.Account.String(),
				fmt.Errorf("account not found: %w", domain.ErrNotFound),
			)
		}
		if account.Blocked {
			continue
		}

		// The cause is engine-composed, so normalize every free-text field rather
		// than refusing and losing a real kill-switch record.
		block.Policy = domain.NormalizeReason(block.Policy)
		block.Reason = domain.NormalizeReason(block.Reason)
		block.Details = domain.NormalizeReason(block.Details)
		if err := n.realm.SetAccountBlock(ctx, block); err != nil {
			return n.fatalPostEngineAuditByCode(
				"record policy configuration block", "account", block.Account.String(),
				fmt.Errorf("record policy configuration block: %w", err),
			)
		}
		if err := n.realm.AppendAudit(ctx, store.AuditEntry{
			Source:          domain.SourceSystem,
			Action:          domain.AuditActionBlock,
			Account:         block.Account,
			Detail:          policyConfigurationBlockDetail(policy, block),
			AccountIdentity: account.EngineAccountID,
		}); err != nil {
			return n.fatalPostEngineAuditByCode(
				"audit policy configuration block", "account", block.Account.String(),
				fmt.Errorf("audit policy configuration block: %w", err),
			)
		}
	}
	return nil
}

// audit stamps the caller's identity on a control-plane audit row. The record
// must outlive the request that caused it.
func (n *localNode) audit(ctx context.Context, caller domain.Caller, entry store.AuditEntry) error {
	entry.Actor = caller.Principal
	entry.Source = caller.Source
	if err := domain.ValidateAuditDecision(
		entry.Action, entry.OrderID, entry.Verdict, entry.RejectCode,
	); err != nil {
		return domain.Internal(err)
	}
	return n.realm.AppendAudit(context.WithoutCancel(ctx), entry)
}

func (n *localNode) auditBatch(
	ctx context.Context, caller domain.Caller, entries []store.AuditEntry,
) error {
	for i := range entries {
		entries[i].Actor = caller.Principal
		entries[i].Source = caller.Source
		if err := domain.ValidateAuditDecision(
			entries[i].Action,
			entries[i].OrderID,
			entries[i].Verdict,
			entries[i].RejectCode,
		); err != nil {
			return domain.Internal(err)
		}
	}
	return n.realm.AppendAuditBatch(context.WithoutCancel(ctx), entries)
}

// AppendAudit implements Node.AppendAudit.
func (n *localNode) AppendAudit(
	ctx context.Context, _ MutationKey, entry store.AuditEntry, caller domain.Caller,
) error {
	return n.audit(ctx, caller, entry)
}

// GetAccountState returns the account row and the barriers whose scope has the
// account axis and matches the account.
// It also returns the realm-wide duplicate order limit.
func (n *localNode) GetAccountState(
	ctx context.Context, code domain.AccountID,
) (domain.Account, AccountLimits, error) {
	account, ok, err := n.realm.GetAccount(ctx, code)
	if err != nil {
		return domain.Account{}, AccountLimits{}, fmt.Errorf("get account: %w", err)
	}
	if !ok {
		return domain.Account{}, AccountLimits{}, fmt.Errorf(
			"account %q: %w", code, domain.ErrNotFound)
	}
	limits, err := n.listLimits(ctx, code)
	if err != nil {
		return domain.Account{}, AccountLimits{}, fmt.Errorf("list account limits: %w", err)
	}
	return account, limits, nil
}

// --- account group & notes --------------------------------------------------

// SetAccountGroup sets or clears an account's group. Group membership is an
// exclusive operation, so the old group is unregistered and the new one
// registered in one exclusive section: no engine call observes the account in
// the default group between them. The store link and audit rows are persisted
// in the same section, after the engine change.
//
// A brand-new target group is persisted and published into the live resolver
// under the identity gate. missing decides whether an account Officer does not
// know yet is registered before the move or rejected.
func (n *localNode) SetAccountGroup(
	ctx context.Context, _ MutationKey, account domain.AccountID, groupCode string,
	missing domain.MissingAccountPolicy, caller domain.Caller,
) (stored domain.Account, resultErr error) {
	ctx, finish := PostCommitNotifications(ctx)
	defer func() {
		if err := finish(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	if err := n.beginLiveIdentityPublication(); err != nil {
		return domain.Account{}, err
	}
	defer n.endLiveIdentityPublication()

	// The identity gate is already held, so the account is resolved through the
	// non-acquiring helper; ensureAccountAndAssetsRegisteredExclusive would
	// deadlock re-entering the same gate.
	if err := n.ensureAccount(
		ctx, account, missing, "set account group", caller,
	); err != nil {
		return domain.Account{}, err
	}
	eng := n.currentEngine()
	resolver := eng
	if groupCode != "" {
		_, created, err := n.ensureGroupRegisteredLocked(ctx, groupCode, resolver)
		if err != nil {
			return domain.Account{}, fmt.Errorf("ensure group for set: %w", err)
		}
		if created {
			ctx = context.WithoutCancel(ctx)
		}
	}

	previous, ok, err := n.realm.GetAccount(ctx, account)
	if err != nil {
		return domain.Account{}, fmt.Errorf("read account for set group: %w", err)
	}
	if !ok {
		return domain.Account{}, fmt.Errorf("account %q: %w", account, domain.ErrNotFound)
	}
	if err := previous.RequireActive(); err != nil {
		return domain.Account{}, err
	}
	if previous.GroupCode == groupCode {
		return previous, nil
	}
	beforeAccess, err := n.captureTradingAccessState(ctx, account, "")
	if err != nil {
		return domain.Account{}, err
	}
	routingAccount, err := eng.AccountID(account)
	if err != nil {
		return domain.Account{}, err
	}
	if err := validateAccountAdministrativeSource(previous, routingAccount); err != nil {
		return domain.Account{}, fmt.Errorf("read account for set group: %w", err)
	}

	groupSources := make(map[string]param.AccountGroupID, 2)
	for _, code := range accountGroupAuditCodes(previous.GroupCode, groupCode) {
		group, found, readErr := n.realm.GetGroup(ctx, code)
		if readErr != nil {
			return domain.Account{}, fmt.Errorf("read group for set account group: %w", readErr)
		}
		if !found {
			return domain.Account{}, fmt.Errorf("group %q: %w", code, domain.ErrNotFound)
		}
		groupSource, sourceErr := administrativeGroupSource(resolver, group)
		if sourceErr != nil {
			return domain.Account{}, sourceErr
		}
		groupSources[code] = groupSource
	}
	var from, to *param.AccountGroupID
	if previous.GroupCode != "" {
		source := groupSources[previous.GroupCode]
		from = &source
	}
	if groupCode != "" {
		source := groupSources[groupCode]
		to = &source
	}

	engineEntered := false
	restored := false
	committed := false
	// persistFailure names the store step that failed after the engine moved
	// the account; the fatal hook runs only once the section has ended.
	persistFailure := ""
	runErr := engine.RunExclusive(
		ctx, eng.AsyncEngine(),
		func(driver asyncengine.Driver) error {
			current, err := n.validateAccountGroupMove(
				ctx, account, previous.GroupCode, groupCode,
				routingAccount, groupSources, caller,
			)
			if err != nil {
				return err
			}
			engineEntered = true
			restored, err = moveAccountGroup(
				driver.Accounts(), []param.AccountID{routingAccount}, from, to,
			)
			if err != nil {
				return fmt.Errorf("set account group: %w", err)
			}
			// The store follows the engine inside the section, so no lane task
			// runs between the two.
			mutationCtx := context.WithoutCancel(ctx)
			persistFailure = "set account group"
			if err := n.realm.SetAccountGroup(
				mutationCtx, account, groupCode,
			); err != nil {
				if errors.Is(err, domain.ErrTradingProviderUnavailable) {
					if _, reverseErr := moveAccountGroup(
						driver.Accounts(), []param.AccountID{routingAccount}, to, from,
					); reverseErr != nil {
						return errors.Join(err, fmt.Errorf("reverse account group: %w", reverseErr))
					}
					persistFailure = ""
					restored = true
				}
				return fmt.Errorf("set account group: %w", err)
			}
			detail := setAccountGroupDetail(account, current.GroupCode, groupCode)
			committed = true
			groupCodes := accountGroupAuditCodes(current.GroupCode, groupCode)
			entries := make([]store.AuditEntry, 0, len(groupCodes))
			for _, code := range groupCodes {
				entries = append(entries, store.AuditEntry{
					Action:          domain.AuditActionSetGroup,
					Account:         account,
					AccountTitle:    current.Title,
					AccountIdentity: current.EngineAccountID,
					Group:           code,
					Detail:          detail,
				})
			}
			persistFailure = "audit set account group"
			if err := n.auditBatch(mutationCtx, caller, entries); err != nil {
				return fmt.Errorf("audit set account group: %w", err)
			}
			return nil
		},
	)
	if committed {
		runErr = errors.Join(runErr, n.publishTradingAccessTransitions(ctx, beforeAccess, account, "", caller))
	}
	switch {
	case runErr == nil:
		return n.writtenAccount(ctx, account)
	case !engineEntered:
		return domain.Account{}, runErr
	case persistFailure != "":
		return domain.Account{}, errors.Join(
			n.fatalPostEngineAuditByCode(
				persistFailure, "account", account.String(), runErr,
			),
			asyncengine.ErrChainRetryUnsafe,
		)
	case restored:
		// The failed registration was reverted: the engine is as it was.
		return domain.Account{}, runErr
	default:
		return domain.Account{}, internalPostCommitNodeMutationError(
			n.reconcileEngineAfterFailure(
				context.WithoutCancel(ctx),
				"reconcile engine after account group failure",
				runErr,
			).err,
		)
	}
}

// validateAccountGroupMove re-reads the account and both groups of a move
// inside its exclusive section and refuses the move when any of them changed
// since SetAccountGroup read them, or when the move would change a guarded
// effective currency. It returns the account as stored.
func (n *localNode) validateAccountGroupMove(
	ctx context.Context,
	account domain.AccountID,
	previousGroup string,
	groupCode string,
	routingAccount param.AccountID,
	groupSources map[string]param.AccountGroupID,
	caller domain.Caller,
) (domain.Account, error) {
	if err := ctx.Err(); err != nil {
		return domain.Account{}, fmt.Errorf(
			"engine: set account group cancelled: %w", err,
		)
	}
	current, found, err := n.realm.GetAccount(ctx, account)
	if err != nil {
		return domain.Account{}, fmt.Errorf("read account for set group: %w", err)
	}
	if !found {
		return domain.Account{}, fmt.Errorf(
			"account %q: %w", account, domain.ErrNotFound,
		)
	}
	if current.GroupCode != previousGroup {
		return domain.Account{}, fmt.Errorf(
			"account %q group changed from %q to %q",
			account, previousGroup, current.GroupCode,
		)
	}
	if err := validateAccountAdministrativeSource(
		current, routingAccount,
	); err != nil {
		return domain.Account{}, fmt.Errorf("read account for set group: %w", err)
	}
	groups := make(map[string]domain.AccountGroup, len(groupSources))
	for _, code := range accountGroupAuditCodes(previousGroup, groupCode) {
		group, found, err := n.realm.GetGroup(ctx, code)
		if err != nil {
			return domain.Account{}, fmt.Errorf(
				"read group for set account group: %w", err,
			)
		}
		if !found {
			return domain.Account{}, fmt.Errorf(
				"group %q: %w", code, domain.ErrNotFound,
			)
		}
		if err := validateGroupAdministrativeSource(
			group, groupSources[code],
		); err != nil {
			return domain.Account{}, fmt.Errorf(
				"read group for set account group: %w", err,
			)
		}
		groups[code] = group
	}
	if current.Currency != "" {
		return current, nil
	}
	nextGroupCurrency := ""
	if groupCode != "" {
		nextGroupCurrency = groups[groupCode].Currency
	}
	nextEffective, _ := domain.ResolveCurrencyCascade(
		"", nextGroupCurrency, current.DefaultCurrency,
	)
	guardErr := n.guardEffectiveCurrencyChange(
		ctx,
		[]domain.AccountID{account},
		current.EffectiveCurrency,
		nextEffective,
	)
	if guardErr == nil {
		return current, nil
	}
	if !errors.Is(guardErr, domain.ErrConflict) {
		return domain.Account{}, guardErr
	}
	return domain.Account{}, n.auditCurrencyChangeRefusal(
		ctx, caller, store.AuditEntry{
			Action:  domain.AuditActionSetGroup,
			Account: account, AccountTitle: current.Title,
			AccountIdentity: current.EngineAccountID,
			Group:           groupCode,
		},
		domain.AuditDetailSetAccountGroupCurrencyRefused,
		currencyDetailParams(
			domain.AuditDetailParams{"account": account.String()},
			current.EffectiveCurrency, nextEffective,
		),
		domain.NewCurrencyChangeBlockedError(
			domain.ScopeAccount, account.String(), guardErr,
		),
	)
}

// accountGroupAuditCodes lists the group codes a membership change is filed
// under: both the origin and the destination when the account moves between two
// groups, and only the non-empty side when it joins from or leaves to no group.
// The empty code is the reserved default group and collects no membership rows.
func accountGroupAuditCodes(prevGroupCode, groupCode string) []string {
	codes := make([]string, 0, 2)
	if prevGroupCode != "" {
		codes = append(codes, prevGroupCode)
	}
	if groupCode != "" && groupCode != prevGroupCode {
		codes = append(codes, groupCode)
	}
	return codes
}

// SetAccountNotes replaces the account's notes in the store and audits the
// action. Notes never reach the engine, so there is no engine side-effect and
// no account-lane hop is needed: it writes only the notes store row, which no
// engine lane touches.
func (n *localNode) SetAccountNotes(
	ctx context.Context, _ MutationKey, account domain.AccountID, notes string, caller domain.Caller,
) (domain.Account, error) {
	if err := n.beginMutation(); err != nil {
		return domain.Account{}, err
	}
	defer n.endMutation()
	target, found, err := n.realm.GetAccount(ctx, account)
	if err != nil {
		return domain.Account{}, fmt.Errorf("read account for notes: %w", err)
	}
	if !found {
		return domain.Account{}, domain.ErrNotFound
	}

	if err := ctx.Err(); err != nil {
		return domain.Account{}, err
	}
	ctx = context.WithoutCancel(ctx)
	if err := n.realm.SetAccountNotes(ctx, account, notes); err != nil {
		return domain.Account{}, fmt.Errorf("set account notes: %w", err)
	}
	if err := n.audit(ctx, caller, store.AuditEntry{
		Action:          domain.AuditActionSetNotes,
		AccountIdentity: target.EngineAccountID,
		Account:         account,
		Detail: domain.NewAuditDetail(
			domain.AuditDetailSetAccountNotes,
			domain.AuditDetailParams{"account": account.String()},
		),
	}); err != nil {
		return domain.Account{}, fmt.Errorf("audit set account notes: %w", err)
	}
	return n.writtenAccount(ctx, account)
}

// UpdateAccount replaces an account's public code and title and atomically
// renames its live resolver alias without replacing the engine. The stable
// EngineAccountID keeps every SDK-owned account state attached to the same
// account while the operator-facing code changes. A tighten-only caller's code
// change is refused before anything changes while the account is protected
// (see guardTightenOnlyAccountRelease); a title change alone passes.
func (n *localNode) UpdateAccount(
	ctx context.Context, _ MutationKey,
	oldCode domain.AccountID,
	account domain.Account,
	caller domain.Caller,
) (domain.Account, error) {
	defer n.accountBlocksChanged()
	if err := n.beginLiveIdentityPublication(); err != nil {
		return domain.Account{}, err
	}
	defer n.endLiveIdentityPublication()

	prev, ok, err := n.realm.GetAccount(ctx, oldCode)
	if err != nil {
		return domain.Account{}, fmt.Errorf("read account for update: %w", err)
	}
	if !ok {
		return domain.Account{},
			fmt.Errorf("account %q: %w", oldCode, domain.ErrNotFound)
	}
	if err := prev.RequireActive(); err != nil {
		return domain.Account{}, err
	}
	if account.Code != prev.Code {
		if err := n.guardTightenOnlyAccountRelease(ctx, prev, caller); err != nil {
			return domain.Account{},
				fmt.Errorf("rename account %q: %w", prev.Code, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return domain.Account{}, err
	}
	ctx = context.WithoutCancel(ctx)
	updated, err := n.realm.UpdateAccount(ctx, oldCode, account)
	if err != nil {
		return domain.Account{}, fmt.Errorf("update account: %w", err)
	}
	resolver := n.currentEngine()
	err = resolver.RenameAccountResolverEntry(prev.Code, updated)
	if err != nil {
		mutationCtx := context.WithoutCancel(ctx)
		_, rollbackErr := n.realm.UpdateAccount(mutationCtx, updated.Code, prev)
		if rollbackErr != nil {
			cause := errors.Join(
				fmt.Errorf("publish account resolver rename: %w", err),
				fmt.Errorf("rollback account rename: %w", rollbackErr),
			)
			return domain.Account{}, internalPostCommitNodeMutationError(
				n.reconcileEngineAfterFailure(
					mutationCtx, "reconcile engine after account rename failure", cause,
				).err,
			)
		}
		return domain.Account{}, fmt.Errorf("publish account resolver rename: %w", err)
	}
	// A renamed account is filed under both codes, and each record says which
	// filing it is; a title-only update has no transition to state.
	entries := []store.AuditEntry{{
		Action:          domain.AuditActionUpdateAccount,
		AccountIdentity: updated.EngineAccountID,
		Account:         updated.Code,
		AccountTitle:    updated.Title,
		Detail: domain.NewAuditDetail(
			domain.AuditDetailUpdateAccount,
			domain.AuditDetailParams{"account": updated.Code.String()},
		),
	}}
	if prev.Code != updated.Code {
		rename := domain.AuditDetailParams{
			"from": prev.Code.String(), "to": updated.Code.String(),
		}
		entries[0].Detail = domain.NewAuditDetail(
			domain.AuditDetailRenameAccountNewRecord, rename,
		)
		entries = append([]store.AuditEntry{{
			Action:          domain.AuditActionUpdateAccount,
			AccountIdentity: prev.EngineAccountID,
			Account:         prev.Code,
			AccountTitle:    prev.Title,
			Detail: domain.NewAuditDetail(
				domain.AuditDetailRenameAccountOldRecord, rename,
			),
		}}, entries...)
	}
	if err := n.auditBatch(ctx, caller, entries); err != nil {
		return domain.Account{}, n.fatalPostEngineAuditByCode(
			"audit update account", "account", updated.Code.String(),
			fmt.Errorf("audit update account: %w", err),
		)
	}
	return updated, nil
}

// A failed read of the committed row is not a caller error.
func (n *localNode) writtenAccount(ctx context.Context, code domain.AccountID) (domain.Account, error) {
	account, err := n.readAccount(context.WithoutCancel(ctx), code)
	return account, domain.Internal(err)
}

func (n *localNode) readAccount(ctx context.Context, code domain.AccountID) (domain.Account, error) {
	account, ok, err := n.realm.GetAccount(ctx, code)
	if err != nil {
		return domain.Account{}, fmt.Errorf("read account %q: %w", code, err)
	}
	if !ok {
		return domain.Account{}, fmt.Errorf("account %q: %w", code, domain.ErrNotFound)
	}
	return account, nil
}

// Unknown aliases belong to the engine's validation contract.
func (n *localNode) rejectArchivedAccount(ctx context.Context, code domain.AccountID) error {
	account, found, err := n.realm.GetAccount(ctx, code)
	if err != nil || !found {
		return err
	}
	return account.RequireActive()
}

func (n *localNode) requireActiveAccount(ctx context.Context, code domain.AccountID) error {
	account, err := n.readAccount(ctx, code)
	if err != nil {
		return err
	}
	return account.RequireActive()
}

// SetAccountArchived changes membership of the live engine without changing
// the account's balances, barriers, execution history or kill switch.
func (n *localNode) SetAccountArchived(
	ctx context.Context, _ MutationKey, code domain.AccountID, change AccountStatusChange, caller domain.Caller,
) (domain.Account, marketdata.Sink, error) {
	defer n.accountBlocksChanged()
	archived := change.Archived
	check := func() (domain.Account, error) {
		if caller.TightenOnly() && !archived {
			return domain.Account{}, fmt.Errorf("reactivating an account permits trading: %w", domain.ErrLoosening)
		}
		account, err := n.readAccount(ctx, code)
		if err != nil || account.Archived == archived {
			return account, err
		}
		if archived {
			if err := n.checkArchiveMode(ctx, code); err != nil {
				return account, err
			}
		}
		return account, n.guardTightenOnlyRebuild(ctx, caller)
	}
	_, release := n.beginLaneRead()
	account, err := check()
	release()
	if err != nil || account.Archived == archived {
		return account, nil, err
	}
	if err := n.beginEngineRestart(); err != nil {
		return domain.Account{}, nil, err
	}
	defer n.endEngineRestart()
	account, err = check()
	if err != nil || account.Archived == archived {
		return account, nil, err
	}
	snapshot, _, err := n.loadSnapshotForActivation(ctx, code)
	if err != nil {
		return domain.Account{}, nil, err
	}
	if archived {
		snapshot = snapshotWithoutAccount(snapshot, code)
	}
	durable := context.WithoutCancel(ctx)
	sink, err := n.replaceEngineForPolicyLifecycle(ctx, "account", snapshot, func() error {
		return n.realm.SetAccountArchived(durable, code, archived, change.TradingProviderRequiresFeeAccount)
	})
	if err != nil {
		return domain.Account{}, sink, err
	}
	if err := n.audit(durable, caller, store.AccountStatusAudit(account, archived)); err != nil {
		return domain.Account{}, sink, n.fatalPostEngineAuditByCode("audit account status", "account", code.String(), err)
	}
	stored, err := n.writtenAccount(durable, code)
	return stored, sink, err
}

// DeleteAccount removes an account from the store, rebuilds the engine from the
// surviving rows, and audits the action. Account retirement is not available
// through the SDK runtime API yet, so this remains an intentional rebuild path.
// A tighten-only caller's delete, with or without force, is refused before
// anything changes while the account is protected (see
// guardTightenOnlyAccountRelease), and while any rate-limit barrier is
// configured, since the engine rebuild would reset every rate-limit window.
func (n *localNode) DeleteAccount(
	ctx context.Context, _ MutationKey, code domain.AccountID, force bool, caller domain.Caller,
) error {
	defer n.accountBlocksChanged()
	if err := n.beginEngineRestart(); err != nil {
		return err
	}
	defer n.endEngineRestart()

	account, ok, err := n.realm.GetAccount(ctx, code)
	if err != nil {
		return fmt.Errorf("read account for delete: %w", err)
	}
	if !ok {
		return fmt.Errorf("account %q: %w", code, domain.ErrNotFound)
	}
	if err := n.guardTightenOnlyAccountRelease(ctx, account, caller); err != nil {
		return fmt.Errorf("delete account %q: %w", account.Code, err)
	}
	if err := n.guardTightenOnlyRebuild(ctx, caller); err != nil {
		return fmt.Errorf("delete account %q: %w", account.Code, err)
	}

	snapshot, _, err := n.loadSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("load snapshot for account delete: %w", err)
	}
	snapshot = snapshotWithoutAccount(snapshot, account.Code)
	previousEngine := n.currentEngine()
	next, err := n.build(snapshot)
	if err != nil {
		return fmt.Errorf("build engine for account delete: %w", err)
	}
	if next == nil {
		return fmt.Errorf("build engine for account delete returned nil")
	}
	if next == previousEngine {
		return fmt.Errorf("build engine for account delete returned current engine")
	}
	durableCtx := context.WithoutCancel(ctx)
	if err := n.realm.DeleteAccount(durableCtx, account.Code, force); err != nil {
		next.Stop()
		return fmt.Errorf("delete account: %w", err)
	}
	prev := n.swapEngine(next)
	if prev != nil && prev != next {
		prev.Stop()
	}
	if err := n.mirrorSeedAccountBlocks(durableCtx, next); err != nil {
		return n.fatalPostEngineAuditByCode(
			"mirror account delete seed blocks", "account", account.Code.String(),
			fmt.Errorf("mirror account delete seed blocks: %w", err),
		)
	}
	if err := n.audit(durableCtx, caller, store.AuditEntry{
		Action:          domain.AuditActionDeleteAccount,
		AccountIdentity: account.EngineAccountID,
		Account:         account.Code,
		AccountTitle:    account.Title,
		Detail: domain.NewAuditDetail(
			domain.AuditDetailDeleteAccount,
			domain.AuditDetailParams{"account": account.Code.String()},
		),
	}); err != nil {
		return n.fatalPostEngineAuditByCode(
			"audit delete account", "account", account.Code.String(),
			fmt.Errorf("audit delete account: %w", err),
		)
	}
	return nil
}

// guardTightenOnlyAccountRelease refuses a tighten-only caller's release of
// account - its delete or a change of its code - while the account is
// protected: it is blocked, by an operator or by the engine; it is in a group
// that protects its members (see groupProtection); or it carries a rate-limit,
// order-size or Spot Funds P&L barrier of its own. A release frees the code,
// and an account recreated under it - created by name, or auto-created by an
// order, an adjustment or a limit naming the code - has no block, no group and
// no barrier. It returns nil for a caller that is not tighten-only.
func (n *localNode) guardTightenOnlyAccountRelease(
	ctx context.Context, account domain.Account, caller domain.Caller,
) error {
	if !caller.TightenOnly() {
		return nil
	}
	if account.Archived {
		return fmt.Errorf("the account is archived: %w", domain.ErrLoosening)
	}
	if account.Blocked {
		return fmt.Errorf("the account is blocked: %w", domain.ErrLoosening)
	}
	if account.GroupCode != "" {
		group, ok, err := n.realm.GetGroup(ctx, account.GroupCode)
		if err != nil {
			return fmt.Errorf("read group %q: %w", account.GroupCode, err)
		}
		if !ok {
			return fmt.Errorf(
				"the account's group %q is not stored", account.GroupCode,
			)
		}
		if err := n.groupProtection(ctx, group); err != nil {
			return err
		}
	}
	limits, err := n.listLimits(ctx, account.Code)
	if err != nil {
		return err
	}
	if len(limits.RateLimits) > 0 || len(limits.OrderSizeLimits) > 0 || len(limits.PositionLimits) > 0 ||
		len(limits.SpotFundsPnlBoundsLimits) > 0 {
		return fmt.Errorf(
			"the account carries a barrier of its own: %w", domain.ErrLoosening,
		)
	}
	return nil
}

func snapshotWithoutAccount(
	snapshot engine.Snapshot, account domain.AccountID,
) engine.Snapshot {
	return filterSnapshotAccounts(snapshot, func(code domain.AccountID) bool { return code == account })
}

func filterSnapshotAccounts(snapshot engine.Snapshot, exclude func(domain.AccountID) bool) engine.Snapshot {
	snapshot.Accounts = slices.DeleteFunc(snapshot.Accounts, func(row domain.Account) bool {
		return exclude(row.Code)
	})
	snapshot.Balances = slices.DeleteFunc(snapshot.Balances, func(row domain.Balance) bool {
		return exclude(row.Account)
	})
	snapshot.RateLimits = slices.DeleteFunc(
		snapshot.RateLimits,
		func(row domain.LimitRate) bool { return exclude(row.Account) },
	)
	snapshot.OrderSizeLimits = slices.DeleteFunc(
		snapshot.OrderSizeLimits,
		func(row domain.LimitOrderSize) bool { return exclude(row.Account) },
	)
	snapshot.PositionLimits = slices.DeleteFunc(
		snapshot.PositionLimits,
		func(row domain.LimitPosition) bool { return exclude(row.Account) },
	)
	snapshot.SpotFundsPnlBoundsLimits = slices.DeleteFunc(
		snapshot.SpotFundsPnlBoundsLimits,
		func(row domain.LimitSpotFundsPnlBounds) bool { return exclude(row.Account) },
	)
	return snapshot
}
