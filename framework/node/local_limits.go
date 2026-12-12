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

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/store"
)

// ListLimits always includes the realm-wide duplicate order limit.
// It returns the barriers that reference account, or all barriers when
// account is empty.
func (n *localNode) ListLimits(
	ctx context.Context, account domain.AccountID,
) (AccountLimits, error) {
	limits, err := n.listLimits(ctx, account)
	if err != nil {
		return AccountLimits{}, fmt.Errorf("list limits: %w", err)
	}
	return limits, nil
}

// ListPolicyRows returns the node's typed barriers flattened into one sorted,
// paged policy list.
func (n *localNode) ListPolicyRows(
	ctx context.Context, filter store.PolicyListFilter,
) (store.PolicyListPage, error) {
	page, err := n.realm.ListPolicyRows(ctx, filter)
	if err != nil {
		return store.PolicyListPage{}, fmt.Errorf("list policy rows: %w", err)
	}
	return page, nil
}

// listLimits reads the typed barrier tables narrowed to account (empty
// returns every barrier) and bundles them into the read-side AccountLimits.
func (n *localNode) listLimits(
	ctx context.Context, account domain.AccountID,
) (AccountLimits, error) {
	rate, err := n.realm.ListRateLimits(ctx, account)
	if err != nil {
		return AccountLimits{}, fmt.Errorf("list rate limits: %w", err)
	}
	orderSize, err := n.realm.ListOrderSizeLimits(ctx, account)
	if err != nil {
		return AccountLimits{}, fmt.Errorf("list order-size limits: %w", err)
	}
	position, err := n.realm.ListPositionLimits(ctx, account)
	if err != nil {
		return AccountLimits{}, fmt.Errorf("list position limits: %w", err)
	}
	spotFundsPnlBounds, err := n.realm.ListSpotFundsPnlBoundsLimits(ctx, account)
	if err != nil {
		return AccountLimits{}, fmt.Errorf("list spot funds pnl-bounds limits: %w", err)
	}
	var modes []domain.LimitSpotFundsLimitMode
	if account == "" {
		mode, _, err := n.storedSpotFundsLimitModeRow(ctx)
		if err != nil {
			return AccountLimits{}, fmt.Errorf("list spot funds limit mode: %w", err)
		}
		modes = append(modes, domain.LimitSpotFundsLimitMode{Scope: domain.ScopeGlobal, Mode: mode})
	}
	duplicates, err := n.duplicateOrderLimit(ctx)
	if err != nil {
		return AccountLimits{}, err
	}
	return AccountLimits{
		DuplicateOrders:          duplicates,
		RateLimits:               rate,
		OrderSizeLimits:          orderSize,
		PositionLimits:           position,
		SpotFundsPnlBoundsLimits: spotFundsPnlBounds,
		SpotFundsLimitModes:      modes,
	}, nil
}

// Validate the code before lookup, but resolve missing assets only after
// checking the write intent. A valid key can still name an absent barrier.
func limitWriteKey(limit domain.KeyedLimit) (domain.LimitKey, error) {
	key, err := limit.Key()
	if err != nil || key.Asset() == "" {
		return key, err
	}
	return key, domain.ValidateAsset(key.Asset())
}

func checkLimitWrite(write domain.LimitWrite, key domain.LimitKey, exists bool) error {
	if err := write.Validate(); err != nil {
		return err
	}
	var refusal error
	if write == domain.LimitWriteAdd && exists {
		refusal = domain.ErrLimitExists
	}
	if write == domain.LimitWriteChange && !exists {
		refusal = domain.ErrNotFound
	}
	if refusal != nil {
		address := fmt.Sprintf("%s at %s", key.Policy(), key.Scope())
		for _, axis := range axesFields(key) {
			if axis.Name == string(key.Scope()) {
				address += fmt.Sprintf(" %q", axis.Value)
			} else {
				address += fmt.Sprintf(" %s %q", axis.Name, axis.Value)
			}
		}
		return fmt.Errorf("%s: %w", address, refusal)
	}
	return nil
}

// Reject archived accounts before asset consent, but defer account creation
// until after consent.
func (n *localNode) rejectArchivedLimitAccount(ctx context.Context, key domain.LimitKey) error {
	if key.Account() == "" {
		return nil
	}
	return n.rejectArchivedAccount(ctx, key.Account())
}

// Read the stored form before another command can re-key or remove it.
// The caller still needs the replacement sink if this read fails.
func writtenBarrier[Limit domain.KeyedLimit](
	ctx context.Context, key domain.LimitKey, sink marketdata.Sink,
	read func(context.Context, domain.LimitKey) (Limit, bool, error),
) (Limit, marketdata.Sink, error) {
	limit, found, err := read(context.WithoutCancel(ctx), key)
	if err == nil && !found {
		err = fmt.Errorf("stored %s barrier missing after write", key.Policy())
	}
	return limit, sink, domain.Internal(err)
}

// PutRateLimit writes with the given intent, reconfigures the rate policy from
// the persisted barriers, reverts on engine-apply failure, and audits the action.
// It returns a replacement market-data sink only when the engine was rebuilt.
// missing decides whether an unknown account is registered or refused.
func (n *localNode) PutRateLimit(
	ctx context.Context, _ MutationKey, limit domain.LimitRate, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.LimitRate, marketdata.Sink, error) {
	if err := n.beginLivePolicyConfiguration(); err != nil {
		return domain.LimitRate{}, nil, err
	}
	defer n.endLivePolicyConfiguration()

	key, err := limitWriteKey(limit)
	if err != nil {
		return domain.LimitRate{}, nil, err
	}
	prev, hadPrev, err := n.readRateBarrier(ctx, key)
	if err != nil {
		return domain.LimitRate{}, nil, err
	}
	if err := checkLimitWrite(write, key, hadPrev); err != nil {
		return domain.LimitRate{}, nil, err
	}
	// Every matching rate barrier applies, so a tighten-only caller may add one
	// under a new key, the policy's first included: with no rate barrier
	// configured, the engine rebuild that installs it resets no rate window.
	// A barrier under an existing key replaces that one, so it must be no
	// looser.
	if caller.TightenOnly() && hadPrev {
		if err := limit.NoLooserThan(prev); err != nil {
			return domain.LimitRate{}, nil, fmt.Errorf("put rate limit: %w", err)
		}
	}
	if err := n.rejectArchivedLimitAccount(ctx, key); err != nil {
		return domain.LimitRate{}, nil, err
	}
	assets, err := n.requestedAssets(ctx, missingAsset, limit.Asset)
	if err != nil {
		return domain.LimitRate{}, nil, err
	}
	if err := n.ensureLimitAccount(
		ctx, limit.Scope, limit.Account, missing, "put rate limit", caller,
	); err != nil {
		return domain.LimitRate{}, nil, err
	}
	if err := n.registerRequestedAssets(ctx, assets, "rate limit", caller); err != nil {
		return domain.LimitRate{}, nil, err
	}
	audit, err := n.captureAuditTarget(ctx, store.AuditEntry{
		Action: domain.AuditActionSetLimit, Account: key.Account(),
		Detail: setRateLimitDetail(key, limit),
	})
	if err != nil {
		return domain.LimitRate{}, nil, err
	}

	snapshot, _, err := n.loadSnapshot(ctx)
	if err != nil {
		return domain.LimitRate{}, nil, fmt.Errorf("load rate policy lifecycle snapshot: %w", err)
	}
	var sink marketdata.Sink
	if !hadPrev && len(snapshot.RateLimits) == 0 {
		snapshot.RateLimits = []domain.LimitRate{limit}
		durableCtx := context.WithoutCancel(ctx)
		sink, err = n.replaceEngineForPolicyLifecycle(
			ctx, domain.PolicyRateLimit, snapshot, func() error {
				return n.realm.PutRateLimit(durableCtx, limit)
			},
		)
		if err != nil {
			return domain.LimitRate{}, sink, fmt.Errorf("install first rate limit: %w", err)
		}
	} else {
		if err := n.realm.PutRateLimit(ctx, limit); err != nil {
			return domain.LimitRate{}, nil, fmt.Errorf("put rate limit: %w", err)
		}
		sink, err = n.applyPolicyChangeLocked(ctx, domain.PolicyRateLimit, func() error {
			return n.revertRateBarrier(context.WithoutCancel(ctx), key, prev, hadPrev)
		})
		if err != nil {
			return domain.LimitRate{}, sink, fmt.Errorf("configure policy after limit: %w", err)
		}
	}
	if err := n.audit(ctx, caller, audit); err != nil {
		return domain.LimitRate{}, sink, n.fatalPostEngineAuditByCode(
			"audit rate limit", "policy", domain.PolicyRateLimit,
			fmt.Errorf("audit set limit: %w", err),
		)
	}
	return writtenBarrier(ctx, key, sink, n.readRateBarrier)
}

// PutOrderSizeLimit writes the order-size barrier with the given intent and
// reconfigures the order-size policy, mirroring PutRateLimit, including its
// handling of missing.
func (n *localNode) PutOrderSizeLimit(
	ctx context.Context, _ MutationKey, limit domain.LimitOrderSize, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.LimitOrderSize, marketdata.Sink, error) {
	if err := n.beginLivePolicyConfiguration(); err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	defer n.endLivePolicyConfiguration()

	key, err := limitWriteKey(limit)
	if err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	prev, hadPrev, err := n.readOrderSizeBarrier(ctx, key)
	if err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	if err := checkLimitWrite(write, key, hadPrev); err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	if err := n.guardTightenOnlyOrderSize(
		ctx, limit, prev, hadPrev, caller,
	); err != nil {
		return domain.LimitOrderSize{}, nil, fmt.Errorf("put order-size limit: %w", err)
	}
	if err := n.rejectArchivedLimitAccount(ctx, key); err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	assets, err := n.requestedAssets(ctx, missingAsset, limit.Asset)
	if err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	if err := n.ensureLimitAccount(
		ctx, limit.Scope, limit.Account, missing, "put order-size limit", caller,
	); err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	if err := n.registerRequestedAssets(ctx, assets, "order-size limit", caller); err != nil {
		return domain.LimitOrderSize{}, nil, err
	}
	audit, err := n.captureAuditTarget(ctx, store.AuditEntry{
		Action: domain.AuditActionSetLimit, Account: key.Account(),
		Detail: setOrderSizeLimitDetail(key, limit),
	})
	if err != nil {
		return domain.LimitOrderSize{}, nil, err
	}

	snapshot, _, err := n.loadSnapshot(ctx)
	if err != nil {
		return domain.LimitOrderSize{}, nil, fmt.Errorf("load order-size policy lifecycle snapshot: %w", err)
	}
	var sink marketdata.Sink
	if orderSizeModeCount(snapshot.OrderSizeLimits, limit.Mode) == 0 {
		snapshot.OrderSizeLimits = append(snapshot.OrderSizeLimits, limit)
		durableCtx := context.WithoutCancel(ctx)
		sink, err = n.replaceEngineForPolicyLifecycle(
			ctx, domain.PolicyOrderSizeLimit, snapshot, func() error {
				return n.realm.PutOrderSizeLimit(durableCtx, limit)
			},
		)
		if err != nil {
			return domain.LimitOrderSize{}, sink, fmt.Errorf("install first order-size limit of mode %q: %w", limit.Mode, err)
		}
	} else {
		if err := n.realm.PutOrderSizeLimit(ctx, limit); err != nil {
			return domain.LimitOrderSize{}, nil, fmt.Errorf("put order-size limit: %w", err)
		}
		sink, err = n.applyPolicyChangeLocked(
			ctx, domain.PolicyOrderSizeLimit, func() error {
				return n.revertOrderSizeBarrier(
					context.WithoutCancel(ctx), key, prev, hadPrev,
				)
			},
		)
		if err != nil {
			return domain.LimitOrderSize{}, sink, fmt.Errorf("configure policy after limit: %w", err)
		}
	}
	if err := n.audit(ctx, caller, audit); err != nil {
		return domain.LimitOrderSize{}, sink, n.fatalPostEngineAuditByCode(
			"audit order-size limit", "policy", domain.PolicyOrderSizeLimit,
			fmt.Errorf("audit set limit: %w", err),
		)
	}
	return writtenBarrier(ctx, key, sink, n.readOrderSizeBarrier)
}

// PutPositionLimit writes with the given intent and reconfigures the policy,
// including the missing-account handling of PutRateLimit.
func (n *localNode) PutPositionLimit(
	ctx context.Context, _ MutationKey, limit domain.LimitPosition, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.LimitPosition, marketdata.Sink, error) {
	if err := n.beginLivePolicyConfiguration(); err != nil {
		return domain.LimitPosition{}, nil, err
	}
	defer n.endLivePolicyConfiguration()
	key, err := limitWriteKey(limit)
	if err != nil {
		return domain.LimitPosition{}, nil, err
	}
	prev, hadPrev, err := n.readPositionBarrier(ctx, key)
	if err != nil {
		return domain.LimitPosition{}, nil, err
	}
	if err := checkLimitWrite(write, key, hadPrev); err != nil {
		return domain.LimitPosition{}, nil, err
	}
	if caller.TightenOnly() {
		// A new barrier is compared with the empty one: any short ceiling
		// replaces the availability check of a sale beyond the holding, so
		// adding it loosens too.
		if err := limit.NoLooserThan(prev); err != nil {
			return domain.LimitPosition{}, nil, fmt.Errorf("put position limit: %w", err)
		}
	}
	if err := n.rejectArchivedLimitAccount(ctx, key); err != nil {
		return domain.LimitPosition{}, nil, err
	}
	assets, err := n.requestedAssets(ctx, missingAsset, limit.Asset)
	if err != nil {
		return domain.LimitPosition{}, nil, err
	}
	if err := n.ensureLimitAccount(ctx, limit.Scope, limit.Account, missing, "put position limit", caller); err != nil {
		return domain.LimitPosition{}, nil, err
	}
	if err := n.registerRequestedAssets(ctx, assets, "position limit", caller); err != nil {
		return domain.LimitPosition{}, nil, err
	}
	audit, err := n.captureAuditTarget(ctx, store.AuditEntry{
		Action: domain.AuditActionSetLimit, Account: key.Account(),
		Detail: setPositionLimitDetail(key, limit),
	})
	if err != nil {
		return domain.LimitPosition{}, nil, err
	}
	if err := n.realm.PutPositionLimit(ctx, limit); err != nil {
		return domain.LimitPosition{}, nil, fmt.Errorf("put position limit: %w", err)
	}
	sink, err := n.applyPolicyChangeLocked(ctx, domain.PolicyPositionLimit, func() error {
		return n.revertPositionBarrier(context.WithoutCancel(ctx), key, prev, hadPrev)
	})
	if err != nil {
		return domain.LimitPosition{}, sink, fmt.Errorf("configure policy after limit: %w", err)
	}
	if err := n.audit(ctx, caller, audit); err != nil {
		return domain.LimitPosition{}, sink, n.fatalPostEngineAuditByCode(
			"audit position limit", "policy", domain.PolicyPositionLimit,
			fmt.Errorf("audit set limit: %w", err),
		)
	}
	return writtenBarrier(ctx, key, sink, n.readPositionBarrier)
}

// PutSpotFundsPnlBoundsLimit writes the whole SpotFunds self-computed P&L-bounds
// barrier with the given intent and reconfigures the policy. missing is handled
// as in PutRateLimit; only the account scope carries an account axis here.
// Unlike other asset-code inputs, an unknown currency fails and must be created
// first: it is a matcher, so a typo at global or account-group scope would
// leave a kill-switch silently skipped by the engine, and only the asset
// dictionary can catch it.
func (n *localNode) PutSpotFundsPnlBoundsLimit(
	ctx context.Context, _ MutationKey, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, caller domain.Caller,
) (domain.LimitSpotFundsPnlBounds, marketdata.Sink, error) {
	if err := n.beginLivePolicyConfiguration(); err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, err
	}
	defer n.endLivePolicyConfiguration()

	key, err := limit.Key()
	if err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, err
	}
	var groupCode, currency string
	checkAccountAndCurrency := func() error {
		if limit.Scope != domain.ScopeAccount {
			return nil
		}
		if missing != domain.MissingAccountCreate {
			if err := n.ensureLimitAccount(
				ctx, limit.Scope, limit.Account, missing,
				"put spot-funds P&L bounds limit", caller,
			); err != nil {
				return err
			}
		}
		var err error
		groupCode, currency, err = n.spotFundsPnlAccountCurrency(ctx, limit.Account)
		if err != nil {
			return err
		}
		if currency == "" || currency != limit.Currency {
			return domain.NewPnlBoundCurrencyMismatchError(
				limit.Account, currency, limit.Currency,
			)
		}
		return nil
	}
	// Preserve Replace's currency refusal before the barrier read.
	if write == domain.LimitWriteReplace {
		if err := checkAccountAndCurrency(); err != nil {
			return domain.LimitSpotFundsPnlBounds{}, nil, err
		}
	}
	prev, hadPrev, err := n.readSpotFundsPnlBoundsBarrier(ctx, key)
	if err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, err
	}
	if err := checkLimitWrite(write, key, hadPrev); err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, err
	}
	if write != domain.LimitWriteReplace {
		if err := checkAccountAndCurrency(); err != nil {
			return domain.LimitSpotFundsPnlBounds{}, nil, err
		}
	}
	if err := n.guardTightenOnlySpotFundsPnlBounds(
		ctx, limit, prev, hadPrev, groupCode, currency, caller,
	); err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, fmt.Errorf("put spot funds pnl-bounds limit: %w", err)
	}
	if limit.Scope != domain.ScopeAccount || missing == domain.MissingAccountCreate {
		if err := n.ensureLimitAccount(
			ctx, limit.Scope, limit.Account, missing,
			"put spot-funds P&L bounds limit", caller,
		); err != nil {
			return domain.LimitSpotFundsPnlBounds{}, nil, err
		}
	}

	audit, err := n.captureAuditTarget(ctx, store.AuditEntry{
		Action: domain.AuditActionSetLimit, Account: key.Account(), Group: key.AccountGroup(),
		Detail: setSpotFundsPnlBoundsLimitDetail(key, limit),
	})
	if err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, err
	}
	if err := n.realm.PutSpotFundsPnlBoundsLimit(ctx, limit); err != nil {
		return domain.LimitSpotFundsPnlBounds{}, nil, fmt.Errorf("put spot funds pnl-bounds limit: %w", err)
	}

	sink, applyErr := n.applyPolicyChangeLocked(
		ctx, key.Policy(), func() error {
			return n.revertSpotFundsPnlBoundsBarrier(
				context.WithoutCancel(ctx), key, prev, hadPrev,
			)
		},
	)
	if applyErr != nil {
		return domain.LimitSpotFundsPnlBounds{}, sink, fmt.Errorf("configure policy after limit: %w", applyErr)
	}

	if err := n.audit(ctx, caller, audit); err != nil {
		return domain.LimitSpotFundsPnlBounds{}, sink, n.fatalPostEngineAuditByCode(
			"audit spot funds pnl-bounds limit", "policy",
			key.Policy(),
			fmt.Errorf("audit set limit: %w", err),
		)
	}
	return writtenBarrier(ctx, key, sink, n.readSpotFundsPnlBoundsBarrier)
}

// guardTightenOnlyOrderSize refuses a tighten-only caller's order-size barrier
// that is looser than the barrier it replaces, prev when hadPrev, or else than
// the asset-tier cap it would override: an account_underlying_asset cap
// overrides the underlying_asset cap on the same asset, and an
// account_settlement_asset cap the settlement_asset cap. Broker caps apply on
// top of every other cap and an asset-tier cap overrides none, so those scopes
// compare with the same key only. The reference asset-tier cap has the same mode.
// The first barrier of its mode is installed by an engine rebuild, so it is
// refused while a rate-limit barrier is configured (see guardTightenOnlyRebuild).
// It returns nil for a caller that is not
// tighten-only.
func (n *localNode) guardTightenOnlyOrderSize(
	ctx context.Context,
	limit, prev domain.LimitOrderSize,
	hadPrev bool,
	caller domain.Caller,
) error {
	if !caller.TightenOnly() {
		return nil
	}
	if hadPrev {
		return limit.NoLooserThan(prev)
	}
	limits, err := n.policyLimitSet(ctx, domain.PolicyOrderSizeLimit)
	if err != nil {
		return fmt.Errorf("read order-size barriers: %w", err)
	}
	if orderSizeModeCount(limits.OrderSizeLimits, limit.Mode) == 0 {
		return n.guardTightenOnlyRebuild(ctx, caller)
	}
	var overridden domain.LimitScope
	switch limit.Scope {
	case domain.ScopeAccountUnderlyingAsset:
		overridden = domain.ScopeUnderlyingAsset
	case domain.ScopeAccountSettlementAsset:
		overridden = domain.ScopeSettlementAsset
	case domain.ScopeBroker, domain.ScopeUnderlyingAsset, domain.ScopeSettlementAsset:
		return nil
	default:
		return fmt.Errorf(
			"scope %q not allowed for policy %q",
			limit.Scope, domain.PolicyOrderSizeLimit,
		)
	}
	key, err := domain.NewLimitKey(
		domain.PolicyOrderSizeLimit, limit.Mode, overridden, "", "", limit.Asset,
	)
	if err != nil {
		return err
	}
	ref, ok, err := n.readOrderSizeBarrier(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return limit.NoLooserThan(ref)
}

// guardTightenOnlySpotFundsPnlBounds refuses a tighten-only caller's Spot
// Funds P&L bound that is looser than the bound of its mode it takes over from:
// the bound it replaces, prev when hadPrev; else, for an account_group bound,
// the global bound, whose currency it must share and which it must not loosen -
// on purpose a stricter contract than the per-member cascade; else, for an
// account bound, the bound the cascade resolves for the account now (see
// resolvedSpotFundsPnlBounds). A new global bound only adds a tier. It returns
// nil for a caller that is not tighten-only.
func (n *localNode) guardTightenOnlySpotFundsPnlBounds(
	ctx context.Context,
	limit, prev domain.LimitSpotFundsPnlBounds,
	hadPrev bool,
	groupCode, currency string,
	caller domain.Caller,
) error {
	if !caller.TightenOnly() {
		return nil
	}
	if hadPrev {
		return limit.NoLooserThan(prev)
	}
	var (
		ref domain.LimitSpotFundsPnlBounds
		ok  bool
		err error
	)
	switch limit.Scope {
	case domain.ScopeGlobal:
		return nil
	case domain.ScopeAccountGroup:
		key, keyErr := domain.NewLimitKey(limit.Axis.Policy(), limit.Mode, domain.ScopeGlobal, "", "", "")
		if keyErr != nil {
			return keyErr
		}
		ref, ok, err = n.readSpotFundsPnlBoundsBarrier(ctx, key)
	case domain.ScopeAccount:
		ref, ok, err = n.resolvedSpotFundsPnlBounds(ctx, limit.Axis, limit.Mode, groupCode, currency)
	default:
		return fmt.Errorf(
			"scope %q not allowed for policy %q",
			limit.Scope, limit.Axis.Policy(),
		)
	}
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return limit.NoLooserThan(ref)
}

// spotFundsPnlAccountCurrency returns the account's group and effective
// currency, resolved from the account, its group, then the default group.
// An unknown account, which this request would create, takes the default
// group's currency and belongs to no named group.
func (n *localNode) spotFundsPnlAccountCurrency(
	ctx context.Context, account domain.AccountID,
) (groupCode, currency string, err error) {
	stored, ok, err := n.realm.GetAccount(ctx, account)
	if err != nil {
		return "", "",
			fmt.Errorf("read account for spot funds pnl bounds: %w", err)
	}
	if err := stored.RequireActive(); err != nil {
		return "", "", err
	}
	groupCode, currency = stored.GroupCode, stored.EffectiveCurrency
	if !ok {
		groupCode, currency = "", ""
		defaultGroup, hasDefault, err := n.realm.GetGroup(ctx, "")
		if err != nil {
			return "", "",
				fmt.Errorf("read default group currency: %w", err)
		}
		if hasDefault {
			currency = defaultGroup.Currency
		}
	}
	return groupCode, currency, nil
}

// resolvedSpotFundsPnlBounds returns the Spot Funds P&L bound of axis and mode
// the engine's cascade applies while the account has no bound of its own: its
// group's bound when that bound matches the resolved, non-empty account
// currency, else the global bound on the same currency test. The bool is
// false when no bound applies.
func (n *localNode) resolvedSpotFundsPnlBounds(
	ctx context.Context, axis domain.SpotFundsPnlAxis, mode domain.RuleMode, groupCode, currency string,
) (domain.LimitSpotFundsPnlBounds, bool, error) {
	applies := func(bound domain.LimitSpotFundsPnlBounds) bool {
		return bound.Currency == currency
	}
	if groupCode != "" {
		key, err := domain.NewLimitKey(axis.Policy(), mode, domain.ScopeAccountGroup, "", groupCode, "")
		if err != nil {
			return domain.LimitSpotFundsPnlBounds{}, false, err
		}
		bound, ok, err := n.readSpotFundsPnlBoundsBarrier(ctx, key)
		if err != nil {
			return domain.LimitSpotFundsPnlBounds{}, false, err
		}
		if ok && applies(bound) {
			return bound, true, nil
		}
	}
	key, err := domain.NewLimitKey(axis.Policy(), mode, domain.ScopeGlobal, "", "", "")
	if err != nil {
		return domain.LimitSpotFundsPnlBounds{}, false, err
	}
	bound, ok, err := n.readSpotFundsPnlBoundsBarrier(ctx, key)
	if err != nil {
		return domain.LimitSpotFundsPnlBounds{}, false, err
	}
	if ok && applies(bound) {
		return bound, true, nil
	}
	return domain.LimitSpotFundsPnlBounds{}, false, nil
}

// DeleteLimit removes the barrier addressed by target from its typed table,
// reconfigures the named policy from the persisted full barrier set, reverts the
// store on engine-apply failure, and audits the action. It returns a replacement
// market-data sink only when the policy change had to rebuild the engine. A
// tighten-only caller is refused outright: it may not remove any barrier.
// The permanent Spot Funds limit-mode policy cannot be deleted.
// An archived account's barrier is removed and audited only in the store.
func (n *localNode) DeleteLimit(
	ctx context.Context, _ MutationKey, target LimitTarget, caller domain.Caller,
) (marketdata.Sink, error) {
	if target.Policy == domain.PolicySpotFundsLimitMode {
		return nil, fmt.Errorf("funds limit mode is permanent; change its mode instead: %w", domain.ErrInvalid)
	}
	if caller.TightenOnly() {
		return nil, fmt.Errorf(
			"delete limit: a tighten-only caller may not remove a barrier: %w", domain.ErrLoosening,
		)
	}
	key, err := target.Key()
	if err != nil {
		return nil, err
	}
	if err := n.beginLivePolicyConfiguration(); err != nil {
		return nil, err
	}
	defer n.endLivePolicyConfiguration()

	var archived bool
	if key.Account() != "" {
		account, err := n.readAccount(ctx, key.Account())
		if err != nil {
			return nil, err
		}
		archived = account.Archived
	}
	audit, err := n.captureAuditTarget(ctx, store.AuditEntry{
		Action: domain.AuditActionDeleteLimit, Account: key.Account(), Group: key.AccountGroup(),
		Detail: deleteLimitDetail(key),
	})
	if err != nil {
		return nil, err
	}
	var sink marketdata.Sink
	if archived {
		if err := n.realm.DeleteLimit(ctx, key); err != nil {
			return nil, err
		}
	} else {
		var prepared bool
		sink, prepared, err = n.deleteLastPolicyBarrierPrepared(ctx, key)
		if err != nil {
			return sink, fmt.Errorf("delete last policy barrier: %w", err)
		}
		if !prepared {
			revert, err := n.deleteBarrier(ctx, key)
			if err != nil {
				return nil, err
			}
			sink, err = n.applyPolicyChangeLocked(ctx, key.Policy(), revert)
			if err != nil {
				return sink, fmt.Errorf("configure policy after delete limit: %w", err)
			}
		}
	}
	if err := n.audit(ctx, caller, audit); err != nil {
		return sink, n.fatalPostEngineAuditByCode(
			"audit delete limit", "policy", key.Policy(),
			fmt.Errorf("audit delete limit: %w", err),
		)
	}
	return sink, nil
}

// deleteBarrier reads the barrier currently stored at key (so a failed engine
// apply can be reverted), deletes it from its typed table, and returns a
// best-effort revert closure that re-puts the previous barrier when one existed.
func (n *localNode) deleteBarrier(
	ctx context.Context, key domain.LimitKey,
) (func() error, error) {
	switch key.Policy() {
	case domain.PolicyRateLimit:
		prev, hadPrev, err := n.readRateBarrier(ctx, key)
		if err != nil {
			return nil, err
		}
		if err := n.realm.DeleteLimit(ctx, key); err != nil {
			return nil, fmt.Errorf("delete rate limit: %w", err)
		}
		return func() error {
			return n.revertRateBarrier(context.WithoutCancel(ctx), key, prev, hadPrev)
		}, nil
	case domain.PolicyOrderSizeLimit:
		prev, hadPrev, err := n.readOrderSizeBarrier(ctx, key)
		if err != nil {
			return nil, err
		}
		if err := n.realm.DeleteLimit(ctx, key); err != nil {
			return nil, fmt.Errorf("delete order-size limit: %w", err)
		}
		return func() error {
			return n.revertOrderSizeBarrier(
				context.WithoutCancel(ctx), key, prev, hadPrev,
			)
		}, nil
	case domain.PolicyPositionLimit:
		prev, hadPrev, err := n.readPositionBarrier(ctx, key)
		if err != nil {
			return nil, err
		}
		if err := n.realm.DeleteLimit(ctx, key); err != nil {
			return nil, fmt.Errorf("delete position limit: %w", err)
		}
		return func() error {
			return n.revertPositionBarrier(context.WithoutCancel(ctx), key, prev, hadPrev)
		}, nil
	case domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		prev, hadPrev, err := n.readSpotFundsPnlBoundsBarrier(ctx, key)
		if err != nil {
			return nil, err
		}
		if err := n.realm.DeleteLimit(ctx, key); err != nil {
			return nil, fmt.Errorf("delete spot funds pnl-bounds limit: %w", err)
		}
		return func() error {
			return n.revertSpotFundsPnlBoundsBarrier(
				context.WithoutCancel(ctx), key, prev, hadPrev,
			)
		}, nil
	default:
		return nil, fmt.Errorf("unknown policy %q", key.Policy())
	}
}

// replaceEngineForPolicyLifecycle builds the policy's next lifecycle shape and
// commits the durable barrier change as part of the engine transition.
func (n *localNode) replaceEngineForPolicyLifecycle(
	ctx context.Context,
	policy string,
	snapshot engine.Snapshot,
	commit func() error,
) (marketdata.Sink, error) {
	previousEngine := n.currentEngine()
	next, err := n.build(snapshot)
	if err != nil {
		return nil, fmt.Errorf("build engine for %s lifecycle: %w", policy, err)
	}
	if next == nil {
		return nil, fmt.Errorf("build engine for %s lifecycle returned nil", policy)
	}
	if next == previousEngine {
		return nil, fmt.Errorf("build engine for %s lifecycle returned current engine", policy)
	}
	if err := commit(); err != nil {
		next.Stop()
		return nil, fmt.Errorf("commit %s lifecycle engine replacement: %w", policy, err)
	}
	prev := n.swapEngine(next)
	if prev != nil && prev != next {
		prev.Stop()
	}
	if err := n.mirrorSeedAccountBlocks(context.WithoutCancel(ctx), next); err != nil {
		return n.currentMarketDataSink(), n.fatalReconciliation(
			"mirror policy lifecycle seed blocks",
			fmt.Errorf("mirror %s lifecycle seed blocks: %w", policy, err),
		)
	}
	return n.currentMarketDataSink(), nil
}

func (n *localNode) deleteLastPolicyBarrierPrepared(
	ctx context.Context,
	key domain.LimitKey,
) (marketdata.Sink, bool, error) {
	durableCtx := context.WithoutCancel(ctx)
	switch key.Policy() {
	case domain.PolicyRateLimit:
		_, hadPrev, err := n.readRateBarrier(ctx, key)
		if err != nil {
			return nil, false, err
		}
		limits, err := n.policyLimitSet(ctx, domain.PolicyRateLimit)
		if err != nil {
			return nil, false, fmt.Errorf("list rate limits for lifecycle delete: %w", err)
		}
		if !hadPrev || len(limits.RateLimits) != 1 {
			return nil, false, nil
		}
		snapshot, _, err := n.loadSnapshot(ctx)
		if err != nil {
			return nil, false, fmt.Errorf("load rate policy lifecycle snapshot: %w", err)
		}
		snapshot.RateLimits = nil
		sink, err := n.replaceEngineForPolicyLifecycle(
			ctx, key.Policy(), snapshot, func() error {
				return n.realm.DeleteLimit(durableCtx, key)
			},
		)
		return sink, true, err
	case domain.PolicyOrderSizeLimit:
		_, hadPrev, err := n.readOrderSizeBarrier(ctx, key)
		if err != nil {
			return nil, false, err
		}
		limits, err := n.policyLimitSet(ctx, domain.PolicyOrderSizeLimit)
		if err != nil {
			return nil, false, fmt.Errorf(
				"list order-size limits for lifecycle delete: %w", err,
			)
		}
		if !hadPrev || orderSizeModeCount(limits.OrderSizeLimits, key.Mode()) != 1 {
			return nil, false, nil
		}
		snapshot, _, err := n.loadSnapshot(ctx)
		if err != nil {
			return nil, false, fmt.Errorf(
				"load order-size policy lifecycle snapshot: %w", err,
			)
		}
		snapshot.OrderSizeLimits = slices.DeleteFunc(snapshot.OrderSizeLimits, func(limit domain.LimitOrderSize) bool {
			return limit.Mode == key.Mode()
		})
		sink, err := n.replaceEngineForPolicyLifecycle(
			ctx, key.Policy(), snapshot, func() error {
				return n.realm.DeleteLimit(durableCtx, key)
			},
		)
		return sink, true, err
	default:
		return nil, false, nil
	}
}

// applyPolicyChangeLocked applies a just-persisted barrier change for policy to
// the engine via the runtime Configure surface. revert restores the barrier the
// caller just wrote and is invoked here, before any recovery reads the store.
//
// The engine's not-implemented stubs are pre-flight guards: they reject before
// any engine mutation, so nothing has to be reconciled. Rate and order-size
// callers keep the barrier and rebuild from the persisted snapshot, making the
// store the desired truth; SpotFunds P&L-bounds callers revert instead, because
// they never rebuild for a change the surface cannot express.
//
// Any other failure may have landed part-way. A SpotFunds P&L-bounds configure
// is expressed by the SDK runtime surface, so the node reverts the just-written
// barrier and rebuilds from the reverted store to make the live handle match
// durable state. The rebuild replaces the handle, so its sink is returned
// alongside the error for the caller to re-adopt.
func (n *localNode) applyPolicyChangeLocked(
	ctx context.Context, policy string, revert func() error,
) (marketdata.Sink, error) {
	ctx = context.WithoutCancel(ctx)
	result, err := n.reconfigurePolicy(ctx, policy)
	if err == nil {
		if err := n.mirrorPolicyConfigurationBlocks(
			ctx, policy, result.AccountBlocks,
		); err != nil {
			return nil, err
		}
		return nil, nil
	}
	_, spotFunds := domain.SpotFundsPnlAxisOf(policy)
	revertPolicy := func() error {
		if revertErr := revert(); revertErr != nil {
			return n.fatalPostEngineAuditByCode(
				"revert policy configuration", "policy", policy,
				fmt.Errorf("revert policy configuration: %w", revertErr),
			)
		}
		return nil
	}

	// Position settings apply per pair, so even ErrNotImplemented may follow a partial apply.
	if errors.Is(err, domain.ErrNotImplemented) && policy != domain.PolicyPositionLimit {
		if spotFunds {
			if revertErr := revertPolicy(); revertErr != nil {
				return nil, revertErr
			}
			return nil, err
		}
		if rebuildErr := n.rebuildEngineFromStore(ctx); rebuildErr != nil {
			return nil, n.fatalReconciliation(
				"reconcile unexpected policy lifecycle gap",
				errors.Join(
					err,
					fmt.Errorf("rebuild %s policy after online lifecycle gap: %w", policy, rebuildErr),
				),
			)
		}
		return n.currentMarketDataSink(), nil
	}

	if revertErr := revertPolicy(); revertErr != nil {
		return nil, revertErr
	}
	if !domain.IsSpotFundsSettingPolicy(policy) {
		return nil, err
	}
	if rebuildErr := n.rebuildEngineFromStore(ctx); rebuildErr != nil {
		policyKind := "spot funds pnl-bounds"
		if policy == domain.PolicyPositionLimit {
			policyKind = "position limit"
		}
		reconcileErr := errors.Join(err, fmt.Errorf(
			"rebuild engine after failed %s configure: %w",
			policyKind, rebuildErr,
		))
		return nil, n.fatalPostEngineAuditByCode(
			"rebuild after failed "+policyKind+" configuration",
			"policy",
			policy,
			reconcileErr,
		)
	}
	return n.currentMarketDataSink(), err
}

// reconfigurePolicy re-reads the full typed barrier set for policy from the
// store and applies it to the engine via the runtime Configure surface. It
// returns the engine error verbatim so the caller can decide whether to revert
// or rebuild.
func (n *localNode) reconfigurePolicy(
	ctx context.Context, policy string,
) (engine.PolicyConfigurationResult, error) {
	limits, err := n.policyLimitSet(ctx, policy)
	if err != nil {
		return engine.PolicyConfigurationResult{}, err
	}
	return n.currentEngine().ConfigurePolicy(ctx, policy, limits)
}

// policyLimitSet selects exactly the accounts eligible for hydration.
// Barriers on an archived account remain stored for reactivation.
func (n *localNode) policyLimitSet(ctx context.Context, policy string) (engine.LimitSet, error) {
	snapshot, err := n.storedPolicyLimits(ctx, policy)
	if err != nil {
		return engine.LimitSet{}, err
	}
	accounts, err := n.ListAccounts(ctx)
	if err != nil {
		return engine.LimitSet{}, err
	}
	snapshot = activeSnapshot(snapshot, accounts, "")
	return engine.LimitSet{
		RateLimits:               snapshot.RateLimits,
		OrderSizeLimits:          snapshot.OrderSizeLimits,
		PositionLimits:           snapshot.PositionLimits,
		SpotFundsPnlBoundsLimits: snapshot.SpotFundsPnlBoundsLimits,
	}, nil
}

// storedPolicyLimits reads the full barrier set for one policy from its typed table
// and packs it into the engine.Snapshot the runtime Configure surface consumes.
// Only the slice matching policy is populated; ConfigurePolicy ignores the rest.
func (n *localNode) storedPolicyLimits(ctx context.Context, policy string) (engine.Snapshot, error) {
	switch policy {
	case domain.PolicyRateLimit:
		limits, err := n.realm.ListRateLimits(ctx, "")
		if err != nil {
			return engine.Snapshot{}, fmt.Errorf("read rate limits: %w", err)
		}
		return engine.Snapshot{RateLimits: limits}, nil
	case domain.PolicyOrderSizeLimit:
		limits, err := n.realm.ListOrderSizeLimits(ctx, "")
		if err != nil {
			return engine.Snapshot{}, fmt.Errorf("read order-size limits: %w", err)
		}
		return engine.Snapshot{OrderSizeLimits: limits}, nil
	case domain.PolicyPositionLimit:
		limits, err := n.realm.ListPositionLimits(ctx, "")
		if err != nil {
			return engine.Snapshot{}, fmt.Errorf("read position limits: %w", err)
		}
		return engine.Snapshot{PositionLimits: limits}, nil
	case domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		// Every axis is listed: the engine configures the axis of policy alone.
		limits, err := n.realm.ListSpotFundsPnlBoundsLimits(ctx, "")
		if err != nil {
			return engine.Snapshot{}, fmt.Errorf(
				"read spot funds pnl-bounds limits: %w", err,
			)
		}
		return engine.Snapshot{SpotFundsPnlBoundsLimits: limits}, nil
	default:
		return engine.Snapshot{}, fmt.Errorf("unknown policy %q", policy)
	}
}

// readRateBarrier returns the rate-limit barrier currently stored at key so a
// failed engine apply can be reverted. The bool is false when none exists.
func (n *localNode) readRateBarrier(
	ctx context.Context, key domain.LimitKey,
) (domain.LimitRate, bool, error) {
	limits, err := n.realm.ListRateLimits(ctx, "")
	if err != nil {
		return domain.LimitRate{}, false, fmt.Errorf("read rate barrier: %w", err)
	}
	return domain.FindLimit(limits, key)
}

// ensureLimitAccount applies the request's missing-account choice to a barrier
// whose scope carries the account axis. Scopes without that axis (broker,
// global, asset, account_group) name no account and need no decision.
//
// The Put* callers hold beginLivePolicyConfiguration, which locks the same
// (laneGate, mutate) pair as beginLiveIdentityPublication and therefore already
// provides the account-lane exclusion ensureAutoCreatedAccount requires.
// ensureAccount is used directly for that reason: the self-acquiring
// ensureAccountAndAssetsRegisteredExclusive would deadlock on the held gate.
//
// Creating the account here publishes its resolver entry immediately, so the
// barrier resolves to a real engine id and is enforced from the same call. The
// explicit create is an independent identity mutation: a later barrier store or
// engine failure reverts the barrier, but deliberately keeps the account (and
// any auto-created asset) registered for an idempotent retry.
func (n *localNode) ensureLimitAccount(
	ctx context.Context,
	scope domain.LimitScope,
	account domain.AccountID,
	missing domain.MissingAccountPolicy,
	operation string,
	caller domain.Caller,
) error {
	switch scope {
	case domain.ScopeAccount,
		domain.ScopeAccountAsset,
		domain.ScopeAccountUnderlyingAsset,
		domain.ScopeAccountSettlementAsset:
		return n.ensureAccount(ctx, account, missing, operation, caller)
	default:
		return nil
	}
}

// revertRateBarrier restores the rate-limit barrier at key to its previous
// state: re-put when it existed before, delete when it did not.
func (n *localNode) revertRateBarrier(
	ctx context.Context, key domain.LimitKey, prev domain.LimitRate, hadPrev bool,
) error {
	if hadPrev {
		if err := n.realm.PutRateLimit(ctx, prev); err != nil {
			return fmt.Errorf("restore rate-limit barrier: %w", err)
		}
		return nil
	}
	if err := n.realm.DeleteLimit(ctx, key); err != nil {
		return fmt.Errorf("remove rate-limit barrier: %w", err)
	}
	return nil
}

// readPositionBarrier reads the position barrier for the account and asset.
func (n *localNode) readPositionBarrier(
	ctx context.Context, key domain.LimitKey,
) (domain.LimitPosition, bool, error) {
	limits, err := n.realm.ListPositionLimits(ctx, key.Account())
	if err != nil {
		return domain.LimitPosition{}, false, fmt.Errorf("read position barrier: %w", err)
	}
	return domain.FindLimit(limits, key)
}

// revertPositionBarrier restores the previous barrier, or deletes the pair
// when none existed before.
func (n *localNode) revertPositionBarrier(
	ctx context.Context, key domain.LimitKey, prev domain.LimitPosition, hadPrev bool,
) error {
	if hadPrev {
		if err := n.realm.PutPositionLimit(ctx, prev); err != nil {
			return fmt.Errorf("restore position barrier: %w", err)
		}
		return nil
	}
	if err := n.realm.DeleteLimit(ctx, key); err != nil {
		return fmt.Errorf("remove position barrier: %w", err)
	}
	return nil
}

// readOrderSizeBarrier mirrors readRateBarrier for the order-size table.
func (n *localNode) readOrderSizeBarrier(
	ctx context.Context, key domain.LimitKey,
) (domain.LimitOrderSize, bool, error) {
	limits, err := n.realm.ListOrderSizeLimits(ctx, "")
	if err != nil {
		return domain.LimitOrderSize{}, false, fmt.Errorf("read order-size barrier: %w", err)
	}
	return domain.FindLimit(limits, key)
}

// revertOrderSizeBarrier mirrors revertRateBarrier for the order-size table.
func (n *localNode) revertOrderSizeBarrier(
	ctx context.Context, key domain.LimitKey, prev domain.LimitOrderSize, hadPrev bool,
) error {
	if hadPrev {
		if err := n.realm.PutOrderSizeLimit(ctx, prev); err != nil {
			return fmt.Errorf("restore order-size barrier: %w", err)
		}
		return nil
	}
	if err := n.realm.DeleteLimit(ctx, key); err != nil {
		return fmt.Errorf("remove order-size barrier: %w", err)
	}
	return nil
}

func orderSizeModeCount(limits []domain.LimitOrderSize, mode domain.RuleMode) int {
	count := 0
	for _, limit := range limits {
		if limit.Mode == mode {
			count++
		}
	}
	return count
}

// readSpotFundsPnlBoundsBarrier mirrors readRateBarrier for the SpotFunds
// P&L-bounds table, on the axis of key.Policy().
func (n *localNode) readSpotFundsPnlBoundsBarrier(
	ctx context.Context, key domain.LimitKey,
) (domain.LimitSpotFundsPnlBounds, bool, error) {
	if _, ok := domain.SpotFundsPnlAxisOf(key.Policy()); !ok {
		return domain.LimitSpotFundsPnlBounds{}, false, fmt.Errorf(
			"policy %q is not a spot funds pnl-bounds policy",
			key.Policy(),
		)
	}
	limits, err := n.realm.ListSpotFundsPnlBoundsLimits(ctx, "")
	if err != nil {
		return domain.LimitSpotFundsPnlBounds{}, false,
			fmt.Errorf("read spot funds pnl-bounds barrier: %w", err)
	}
	return domain.FindLimit(limits, key)
}

// revertSpotFundsPnlBoundsBarrier mirrors revertRateBarrier for the SpotFunds
// P&L-bounds table.
func (n *localNode) revertSpotFundsPnlBoundsBarrier(
	ctx context.Context,
	key domain.LimitKey,
	prev domain.LimitSpotFundsPnlBounds,
	hadPrev bool,
) error {
	if hadPrev {
		if err := n.realm.PutSpotFundsPnlBoundsLimit(ctx, prev); err != nil {
			return fmt.Errorf("restore spot funds pnl-bounds barrier: %w", err)
		}
		return nil
	}
	if err := n.realm.DeleteLimit(ctx, key); err != nil {
		return fmt.Errorf("remove spot funds pnl-bounds barrier: %w", err)
	}
	return nil
}

// ListAudit returns the most recent n audit rows, newest first.
func (n *localNode) ListAudit(
	ctx context.Context, count int,
) ([]domain.AuditRow, error) {
	rows, err := n.realm.ListAudit(ctx, count)
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	return rows, nil
}

// ListAuditFiltered returns the most recent count audit rows matching the
// filter, newest first.
func (n *localNode) ListAuditFiltered(
	ctx context.Context, filter domain.AuditFilter, count int,
) ([]domain.AuditRow, error) {
	rows, err := n.realm.ListAuditFiltered(ctx, filter, count)
	if err != nil {
		return nil, fmt.Errorf("list audit filtered: %w", err)
	}
	return rows, nil
}

// ListAuditRows returns audit rows matching filter.
func (n *localNode) ListAuditRows(
	ctx context.Context, filter store.AuditListFilter,
) (store.AuditListPage, error) {
	page, err := n.realm.ListAuditRows(ctx, filter)
	if err != nil {
		return store.AuditListPage{}, fmt.Errorf("list audit rows: %w", err)
	}
	return page, nil
}
