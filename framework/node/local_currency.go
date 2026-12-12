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
	"maps"
	"slices"
	"strconv"

	"go.openpit.dev/openpit/accounts"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/param"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/store"
)

// currencyEdit is one request to change the currency of an account, of a group
// or of the default group.
type currencyEdit struct {
	operation string
	// kind and target name the edited entity in a persistence failure.
	kind, target string
	currency     string
	caller       domain.Caller
	missingAsset domain.MissingAssetPolicy
	// plan reads the target and admits the edit, or returns domain.ErrNoChange.
	plan    func() (currencyPlan, error)
	persist func(store.CurrencyChange) error
}

// currencyPlan is one admitted currency edit.
type currencyPlan struct {
	// assign gives the target its new currency in the engine.
	assign func(accounts.Accounts, param.Asset) error
	// resets are the accounts whose realized P&L starts over, because the edit
	// changes the currency it is counted in.
	resets []domain.Account
	entry  store.AuditEntry
}

// SetAccountCurrency sets or clears the account-level currency.
func (n *localNode) SetAccountCurrency(
	ctx context.Context, _ MutationKey, account domain.AccountID, currency string, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.Account, error) {
	if err := n.beginLiveIdentityPublication(); err != nil {
		return domain.Account{}, err
	}
	defer n.endLiveIdentityPublication()
	if err := n.editCurrencyLocked(ctx, currencyEdit{
		operation: "set account currency", kind: "account", target: account.String(),
		currency: currency, caller: caller, missingAsset: missingAsset,
		plan: func() (currencyPlan, error) {
			return n.planAccountCurrency(ctx, account, currency, caller)
		},
		persist: func(change store.CurrencyChange) error {
			return n.realm.SetAccountCurrency(context.WithoutCancel(ctx), account, change)
		},
	}); err != nil {
		return domain.Account{}, err
	}
	return n.writtenAccount(ctx, account)
}

// SetGroupCurrency sets or clears a persisted account-group currency.
func (n *localNode) SetGroupCurrency(
	ctx context.Context, _ MutationKey, code string, currency string, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.AccountGroup, error) {
	if err := n.beginLiveIdentityPublication(); err != nil {
		return domain.AccountGroup{}, err
	}
	defer n.endLiveIdentityPublication()
	if err := n.editCurrencyLocked(ctx, currencyEdit{
		operation: "set group currency", kind: "group", target: code,
		currency: currency, caller: caller, missingAsset: missingAsset,
		plan: func() (currencyPlan, error) {
			return n.planGroupCurrency(ctx, code, currency, caller, false)
		},
		persist: func(change store.CurrencyChange) error {
			return n.realm.SetGroupCurrency(context.WithoutCancel(ctx), code, change)
		},
	}); err != nil {
		return domain.AccountGroup{}, err
	}
	return n.writtenGroup(ctx, code)
}

// SetDefaultGroupCurrency sets or clears the reserved default group currency.
func (n *localNode) SetDefaultGroupCurrency(
	ctx context.Context, _ MutationKey, currency string, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) error {
	if err := n.beginLiveIdentityPublication(); err != nil {
		return err
	}
	defer n.endLiveIdentityPublication()
	return n.editCurrencyLocked(ctx, currencyEdit{
		operation: "set default group currency", kind: "group", target: "default",
		currency: currency, caller: caller, missingAsset: missingAsset,
		plan: func() (currencyPlan, error) {
			return n.planGroupCurrency(ctx, "", currency, caller, true)
		},
		persist: func(change store.CurrencyChange) error {
			return n.realm.SetGroupCurrency(context.WithoutCancel(ctx), "", change)
		},
	})
}

// editCurrencyLocked applies one currency edit in one exclusive engine section: the
// engine takes the P&L resets and the currency, and the store commits both with
// their audit in one transaction before any lane task runs.
func (n *localNode) editCurrencyLocked(ctx context.Context, edit currencyEdit) error {
	if err := edit.missingAsset.ValidateFor(edit.currency); err != nil {
		return err
	}

	// A refused edit must leave no asset behind, so the edit is planned before
	// its asset is registered. The section plans it again from settled state.
	if _, err := edit.plan(); errors.Is(err, domain.ErrNoChange) {
		return nil
	} else if err != nil {
		return err
	}
	missing, err := n.requestedAssets(ctx, edit.missingAsset, edit.currency)
	if err != nil {
		return err
	}
	if err := n.registerRequestedAssets(ctx, missing, edit.operation, edit.caller); err != nil {
		return err
	}
	eng := n.currentEngine()
	engineEntered := false
	// persisting reports that the engine took the whole edit. The fatal hook of a
	// failed commit runs once the section has ended; storing a block calls its own.
	persisting := false
	runErr := engine.RunExclusive(
		ctx, eng.AsyncEngine(),
		func(driver asyncengine.Driver) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			plan, err := edit.plan()
			if err != nil {
				return err
			}
			var asset param.Asset
			if edit.currency != "" {
				asset, err = n.administrativeCurrencyAsset(ctx, eng, edit.currency)
				if err != nil {
					return err
				}
			}
			change := store.CurrencyChange{Currency: edit.currency}
			for _, account := range plan.resets {
				change.PnlResets = append(change.PnlResets, account.Code)
				change.Audit = append(change.Audit, accountPnlResetEntry(account, edit.caller))
			}
			change.Audit = append(change.Audit, plan.entry)

			engineEntered = true
			blocks, err := resetAccountsPnlExclusive(eng, driver, plan.resets)
			if err != nil {
				return fmt.Errorf("%s: %w", edit.operation, err)
			}
			if err := plan.assign(driver.Accounts(), asset); err != nil {
				return fmt.Errorf("%s: %w", edit.operation, err)
			}
			persisting = true
			// A block is stored before the reset, so a failure between the two
			// cannot leave an account the engine rejects tradable in the store.
			if err := n.mirrorPolicyConfigurationBlocks(
				ctx, domain.PolicySpotFundsPnlBoundsKillSwitch, blocks,
			); err != nil {
				return err
			}
			if err := edit.persist(change); err != nil {
				return fmt.Errorf("%s: %w", edit.operation, err)
			}
			return nil
		},
	)
	switch {
	case runErr == nil:
		return nil
	case !engineEntered:
		if errors.Is(runErr, domain.ErrNoChange) {
			return nil
		}
		return runErr
	case isInternalPostCommitNodeMutation(runErr):
		return errors.Join(runErr, asyncengine.ErrChainRetryUnsafe)
	case persisting:
		return errors.Join(
			n.fatalPostEngineAuditByCode(edit.operation, edit.kind, edit.target, runErr),
			asyncengine.ErrChainRetryUnsafe,
		)
	default:
		return internalPostCommitNodeMutationError(
			n.reconcileEngineAfterFailure(
				context.WithoutCancel(ctx),
				"reconcile engine after currency edit failure",
				errors.Join(runErr, asyncengine.ErrChainRetryUnsafe),
			).err,
		)
	}
}

// planAccountCurrency admits a change of the account's own currency. A first
// currency may keep the available cash the account already holds in it.
func (n *localNode) planAccountCurrency(
	ctx context.Context, account domain.AccountID, currency string, caller domain.Caller,
) (currencyPlan, error) {
	current, found, err := n.realm.GetAccount(ctx, account)
	if err != nil {
		return currencyPlan{}, fmt.Errorf("read account for currency: %w", err)
	}
	// Clearing names an unknown account to the resolver, which refuses it.
	if !found && currency != "" {
		return currencyPlan{}, fmt.Errorf("account %q: %w", account, domain.ErrNotFound)
	}
	if err := current.RequireActive(); err != nil {
		return currencyPlan{}, err
	}
	source, err := n.currentEngine().AccountID(account)
	if err != nil {
		return currencyPlan{}, err
	}
	if err := validateAccountAdministrativeSource(current, source); err != nil {
		return currencyPlan{}, fmt.Errorf("read account for currency: %w", err)
	}
	if current.Currency == currency {
		return currencyPlan{}, domain.ErrNoChange
	}
	effective, _ := domain.ResolveCurrencyCascade(
		currency, current.GroupCurrency, current.DefaultCurrency,
	)
	var changed []domain.Account
	if effective != current.EffectiveCurrency {
		changed = []domain.Account{current}
	}
	firstCurrency := ""
	if current.EffectiveCurrency == "" {
		firstCurrency = effective
	}
	entry := store.AuditEntry{
		Actor: caller.Principal, Source: caller.Source,
		Action:  domain.AuditActionSetAccountCurrency,
		Account: account, AccountTitle: current.Title,
		AccountIdentity: current.EngineAccountID,
	}
	params := currencyDetailParams(
		domain.AuditDetailParams{"account": account.String()}, current.Currency, currency,
	)
	resets, err := n.admitCurrencyEdit(ctx, changed, firstCurrency, caller)
	if errors.Is(err, domain.ErrConflict) {
		return currencyPlan{}, n.auditCurrencyChangeRefusal(
			ctx, caller, entry, domain.AuditDetailSetAccountCurrencyRefused, params,
			domain.NewCurrencyChangeBlockedError(domain.ScopeAccount, account.String(), err),
		)
	}
	if err != nil {
		return currencyPlan{}, err
	}
	entry.Detail = domain.NewAuditDetail(domain.AuditDetailSetAccountCurrency, params)
	return currencyPlan{
		assign: func(driver accounts.Accounts, asset param.Asset) error {
			if currency == "" {
				driver.ClearCurrency(source)
				return nil
			}
			return driver.SetCurrency(source, asset)
		},
		resets: resets, entry: entry,
	}, nil
}

// planGroupCurrency admits a change of the currency the members of a group, or
// of the default group, inherit.
func (n *localNode) planGroupCurrency(
	ctx context.Context, code string, currency string, caller domain.Caller, defaultGroup bool,
) (currencyPlan, error) {
	current, found, err := n.realm.GetGroup(ctx, code)
	if err != nil {
		return currencyPlan{}, fmt.Errorf("read group for currency: %w", err)
	}
	if !found && !defaultGroup {
		return currencyPlan{}, fmt.Errorf("group %q: %w", code, domain.ErrNotFound)
	}
	if current.Currency == currency {
		return currencyPlan{}, domain.ErrNoChange
	}
	entry := store.AuditEntry{
		Actor: caller.Principal, Source: caller.Source,
		Action: domain.AuditActionSetGroupCurrency,
		Group:  code, GroupIdentity: current.EngineGroupID,
	}
	detail, refused := domain.AuditDetailSetGroupCurrency, domain.AuditDetailSetGroupCurrencyRefused
	params, target := domain.AuditDetailParams{"group": code}, code
	list := func() ([]domain.Account, error) { return n.realm.ListGroupAccounts(ctx, code) }
	if defaultGroup {
		detail, refused = domain.AuditDetailSetDefaultGroupCurrency, domain.AuditDetailSetDefaultGroupCurrencyRefused
		params, target = nil, "-"
		list = func() ([]domain.Account, error) { return n.realm.ListAccounts(ctx) }
	}
	params = currencyDetailParams(params, current.Currency, currency)
	changed, err := list()
	if err != nil {
		return currencyPlan{}, fmt.Errorf("list accounts for currency: %w", err)
	}
	changed = slices.DeleteFunc(changed, func(account domain.Account) bool {
		inherited, fallback := currency, account.DefaultCurrency
		if defaultGroup {
			inherited, fallback = account.GroupCurrency, currency
		}
		effective, _ := domain.ResolveCurrencyCascade(account.Currency, inherited, fallback)
		return effective == account.EffectiveCurrency
	})
	resets, err := n.admitCurrencyEdit(ctx, changed, "", caller)
	if errors.Is(err, domain.ErrConflict) {
		return currencyPlan{}, n.auditCurrencyChangeRefusal(
			ctx, caller, entry, refused, params,
			domain.NewCurrencyChangeBlockedError(domain.ScopeAccountGroup, target, err),
		)
	}
	if err != nil {
		return currencyPlan{}, err
	}
	source, err := administrativeGroupSource(n.currentEngine(), current)
	if err != nil {
		return currencyPlan{}, err
	}
	entry.Detail = domain.NewAuditDetail(detail, params)
	return currencyPlan{
		assign: func(driver accounts.Accounts, asset param.Asset) error {
			if currency == "" {
				return driver.ClearGroupCurrency(source)
			}
			return driver.SetGroupCurrency(source, asset)
		},
		resets: resets, entry: entry,
	}, nil
}

// admitCurrencyEdit guards the accounts whose effective currency an edit changes
// and returns those whose realized P&L it resets. The account's own P&L and its
// halt never block the edit, because the edit starts them over; a tighten-only
// caller may not reset them, so the edit that would is refused for it.
// firstCurrency, when set, is a first assignment, which keeps available cash in
// that currency.
func (n *localNode) admitCurrencyEdit(
	ctx context.Context, changed []domain.Account, firstCurrency string, caller domain.Caller,
) ([]domain.Account, error) {
	candidates := make([]domain.AccountID, 0, len(changed))
	var resets []domain.Account
	for _, account := range changed {
		candidates = append(candidates, account.Code)
		if account.PnlHaltReason != "" ||
			(account.Pnl != "" && store.CompareDecimalStrings(account.Pnl, "0") != 0) {
			resets = append(resets, account)
		}
	}
	if err := n.guardCurrencyCandidates(ctx, candidates, func(reason domain.CurrencyChangeReason) bool {
		switch reason.Kind {
		case "account_pnl", "account_pnl_halt":
			return true
		case "available":
			return firstCurrency != "" && reason.Asset == firstCurrency
		default:
			return false
		}
	}); err != nil {
		return nil, err
	}
	if len(resets) != 0 && caller.TightenOnly() {
		return nil, fmt.Errorf(
			"the currency change resets the realized P&L of %d account(s): %w",
			len(resets), domain.ErrLoosening,
		)
	}
	return resets, nil
}

// resetAccountsPnlExclusive zeroes the realized P&L of accounts in the engine
// and clears its halt, inside an exclusive section. The engine holds no archived
// account, so only the store resets one. It returns the blocks the engine
// applied.
func resetAccountsPnlExclusive(
	eng engine.Engine, driver asyncengine.Driver, accounts []domain.Account,
) ([]domain.AccountBlock, error) {
	var blocks []domain.AccountBlock
	for _, account := range accounts {
		if account.Archived {
			continue
		}
		source, err := eng.AccountID(account.Code)
		if err != nil {
			return nil, err
		}
		if err := validateAccountAdministrativeSource(account, source); err != nil {
			return nil, err
		}
		assignment, err := eng.SpotFundsAccountPnlAssignment("0", "")
		if err != nil {
			return nil, err
		}
		result, err := driver.Configure().SetSpotFundsAccountPnl(
			assignment.PolicyName, source, assignment.State,
		)
		if err != nil {
			return nil, fmt.Errorf("reset account %q P&L: %w", account.Code, err)
		}
		applied, err := eng.AppliedSpotFundsAccountPnl(account.Code, "0", "", result)
		if err != nil {
			return nil, fmt.Errorf("reset account %q P&L: %w", account.Code, err)
		}
		blocks = append(blocks, applied...)
	}
	return blocks, nil
}

func (n *localNode) administrativeCurrencyAsset(
	ctx context.Context,
	resolver engine.DictionaryResolver,
	currency string,
) (param.Asset, error) {
	return n.administrativeAsset(ctx, resolver, currency, "currency asset")
}

func (n *localNode) administrativeAsset(
	ctx context.Context,
	resolver engine.DictionaryResolver,
	code string,
	kind string,
) (param.Asset, error) {
	asset, ok, err := n.realm.GetAsset(ctx, code)
	if err != nil {
		return param.Asset{}, fmt.Errorf("read %s: %w", kind, err)
	}
	if !ok {
		return param.Asset{}, fmt.Errorf(
			"%s %q: %w", kind, code, domain.ErrNotFound,
		)
	}
	if err := domain.ValidateEngineAssetID(asset.EngineAssetID); err != nil {
		return param.Asset{}, fmt.Errorf(
			"%s %q engine id: %w", kind, code, domain.Internal(err),
		)
	}
	ready, err := resolver.ResolveAsset(code)
	if err != nil {
		return param.Asset{}, fmt.Errorf(
			"resolve %s %q from the live dictionary: %w",
			kind,
			code,
			domain.Internal(err),
		)
	}
	if ready.Safe() != strconv.FormatUint(asset.EngineAssetID.Uint64(), 10) {
		return param.Asset{}, fmt.Errorf(
			"%s %q engine identity does not match the live resolver",
			kind,
			code,
		)
	}
	return ready, nil
}

func (n *localNode) guardEffectiveCurrencyChange(
	ctx context.Context,
	accounts []domain.AccountID,
	before string,
	after string,
) error {
	if before == after {
		return nil
	}
	return n.guardCurrencyCandidates(ctx, accounts, nil)
}

type currencyChangeCandidatesBlockedError struct {
	offenders           []domain.AccountID
	currencyValuedLimit bool
	reasons             []domain.CurrencyChangeReason
}

func (e currencyChangeCandidatesBlockedError) CurrencyChangeReasons() []domain.CurrencyChangeReason {
	return e.reasons
}

func (e currencyChangeCandidatesBlockedError) Error() string {
	if e.currencyValuedLimit {
		return fmt.Sprintf("%d account(s): %s: %s", len(e.offenders),
			domain.ErrCurrencyValuedLimit, domain.ErrConflict)
	}
	return fmt.Sprintf(
		"%d account(s) carry state that prevents a currency change: %s",
		len(e.offenders), domain.ErrConflict,
	)
}

func (e currencyChangeCandidatesBlockedError) Unwrap() error {
	return domain.ErrConflict
}

func (e currencyChangeCandidatesBlockedError) Is(target error) bool {
	return target == domain.ErrCurrencyValuedLimit && e.currencyValuedLimit
}

// guardCurrencyCandidates refuses a change of the accounts' effective currency
// while any of them carries blocking state. admitted, when set, names the
// reasons this change may ignore.
func (n *localNode) guardCurrencyCandidates(
	ctx context.Context,
	accounts []domain.AccountID,
	admitted func(domain.CurrencyChangeReason) bool,
) error {
	if len(accounts) == 0 {
		return nil
	}
	offenders, err := n.realm.ListAccountsBlockingCurrencyChange(ctx, accounts)
	if err != nil {
		return fmt.Errorf("list currency change blockers: %w", err)
	}
	if len(offenders) == 0 {
		return nil
	}
	blockedAccounts := make([]domain.AccountID, 0, len(offenders))
	var reasons []domain.CurrencyChangeReason
	currencyValuedLimit := true
	for _, offender := range offenders {
		// A blocker the store gave no reason for cannot be admitted.
		if admitted != nil && len(offender.Reasons) != 0 {
			offender.Reasons = slices.DeleteFunc(offender.Reasons, admitted)
			if len(offender.Reasons) == 0 && !offender.CurrencyValuedLimit {
				continue
			}
			offender.Other = slices.ContainsFunc(offender.Reasons, func(reason domain.CurrencyChangeReason) bool {
				return reason.Kind != "pnl_limit"
			})
		}
		blockedAccounts = append(blockedAccounts, offender.Account)
		reasons = append(reasons, offender.Reasons...)
		if !offender.CurrencyValuedLimit || offender.Other {
			currencyValuedLimit = false
		}
	}
	if len(blockedAccounts) == 0 {
		return nil
	}
	return currencyChangeCandidatesBlockedError{
		offenders: blockedAccounts, currencyValuedLimit: currencyValuedLimit,
		reasons: reasons,
	}
}

func (n *localNode) guardGroupDeleteCurrencyChange(
	ctx context.Context, accounts []domain.Account,
) error {
	candidates := make([]domain.AccountID, 0, len(accounts))
	for _, account := range accounts {
		if account.Currency != "" {
			continue
		}
		nextEffective, _ := domain.ResolveCurrencyCascade(
			"", "", account.DefaultCurrency,
		)
		if account.EffectiveCurrency != nextEffective {
			candidates = append(candidates, account.Code)
		}
	}
	return n.guardCurrencyCandidates(ctx, candidates, nil)
}

// auditCurrencyChangeRefusal records the attempted denomination change before
// returning its business refusal. code is the refused variant of the change's
// detail; params carry its values, and the refusal is added to them. An audit
// failure is an operational error.
func (n *localNode) auditCurrencyChangeRefusal(
	ctx context.Context, caller domain.Caller, entry store.AuditEntry,
	code domain.AuditDetailCode, params domain.AuditDetailParams, refusal error,
) error {
	return AuditRefusal(ctx, n, caller, entry, code, params, refusal, "currency change")
}

// currencyDetailParams names both sides of a denomination change next to the
// target values it applies to.
func currencyDetailParams(target domain.AuditDetailParams, before, after string) domain.AuditDetailParams {
	params := domain.AuditDetailParams{
		"from": currencyValue(before),
		"to":   currencyValue(after),
	}
	maps.Copy(params, target)
	return params
}

func currencyValue(currency string) string {
	if currency == "" {
		return domain.AuditDetailUnset
	}
	return currency
}
