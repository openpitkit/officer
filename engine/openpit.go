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

// Package engine adapts the native OpenPit engine to the framework engine seam.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"go.openpit.dev/openpit"
	"go.openpit.dev/openpit/accountadjustment"
	"go.openpit.dev/openpit/asyncengine"
	"go.openpit.dev/openpit/configure"
	bindmd "go.openpit.dev/openpit/marketdata"
	"go.openpit.dev/openpit/model"
	"go.openpit.dev/openpit/param"
	"go.openpit.dev/openpit/pkg/optional"
	"go.openpit.dev/openpit/pretrade"
	"go.openpit.dev/openpit/pretrade/policies"
	"go.openpit.dev/openpit/reject"

	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
)

// MarketDataFreshnessTTL is the quote lifetime the engine's market-data service
// is built with. It mirrors marketdata.FreshnessTTL so the engine and backend
// use one officer-wide freshness contract.
const MarketDataFreshnessTTL = marketdata.FreshnessTTL

// defaultQuoteTTL is the service-wide quote lifetime the engine's market-data
// service is built with. Risk-grade freshness (seconds-fresh): a quote older
// than this reads as absent. Making it configurable is planned. It is built from
// the single market-data freshness window shared with backend.
var defaultQuoteTTL = bindmd.WithinTTL(MarketDataFreshnessTTL)

// defaultMarketOrderSlippageBps is the worst-case slippage applied when sizing
// market-order reservations in the spot-funds policy (1500 bps = 15%, the
// binding's documented conservative default).
const defaultMarketOrderSlippageBps uint16 = 1500

// Registered policy names. The built-in risk policies register under these
// fixed names; the Configure surface targets a policy by name.
const (
	nameRateLimit      = policies.RateLimitPolicyName
	nameOrderSizeLimit = policies.OrderSizeLimitPolicyName
	nameSpotFunds      = policies.SpotFundsPolicyName
)

// openPitEngine is the concrete Engine adapter wrapping one OpenPit engine
// handle and its market-data service.
//
// The handle is built by NewOpenPitEngineBuildFunc and lives until Stop. Online
// limit changes are applied through the binding's Configure surface. rate_limit
// and order_size_limit retune their axes wholesale (barriers added and removed
// at runtime). Order size has one instance per mode with barriers; changing
// that set requires a rebuild. The spot-funds policy is registered at build
// time; its P&L-bounds axes are reconfigured at runtime. Non-nil empty lists
// clear rate-limit broker and P&L global slots; the explicit optional update
// shape clears the order-size broker slot. The residual changes the
// Configure surface cannot express are configuring a policy that was not
// registered at build time and removing its last barrier: the SDK requires at
// least one barrier both when a policy is built and after every update. Those
// return errors wrapping domain.ErrNotImplemented, telling the node to rebuild
// from the persisted store snapshot to avoid divergent store and engine state.
//
// Engines built for one local node share a market-data service generation.
// Replacing an engine stops only that handle. Service ownership and rotation
// follow the contract on sharedMarketDataService.
//
// The adapter tracks the instance names registered at build time. All handle
// fields and runtime Configure state are guarded by mu. Account-scoped engine
// calls run through asyncengine lanes and use the handle snapshot captured
// before submission instead of taking this mutex on the hot path.
type openPitEngine struct {
	async        *asyncengine.AsyncEngine
	configurator configure.Configurator

	// res resolves mutable dictionary aliases to stable stored integer engine ids.
	// Its shared state is safe for concurrent hot-path lookup and publication.
	res idResolver

	// sink publishes normalized quotes into marketDataService. It owns the
	// first-sight register cache and is safe for concurrent Push (the connector
	// manager drains multiple feeds into it).
	sink              *marketDataSink
	marketDataService *sharedMarketDataService

	// registered holds the instance names live on the handle. Order size has
	// one instance per mode with barriers; a changed set requires a rebuild.
	registered map[string]struct{}

	// orderSizeLimits tracks the last successful barriers per instance, keyed
	// by stable engine ids and compared using domain cap values. Guarded by mu.
	orderSizeLimits map[string]map[orderSizeLimitKey]orderSizeLimitValue

	// positionLimits tracks successful SDK calls by stable engine ids and mode,
	// including pairs whose dictionary aliases have since been renamed or removed.
	// Guarded by mu after construction.
	positionLimits map[accountAssetKey]positionLimitValue

	// seedAccountBlocks are the blocks the engine latched while this handle was
	// seeded: a seeded P&L that is halted, or that breaches its own barrier,
	// kill-switches the account before the handle ever goes live. The build seam
	// hands back only the Engine, so they ride on the handle until the node
	// drains them into the store. Immutable after construction.
	seedAccountBlocks []domain.AccountBlock

	mu      sync.RWMutex
	running bool
}

// sharedMarketDataService owns one native service generation shared by engine
// handles. Once published to the node, it has exactly two release points:
// rotation after a database reset and final node shutdown. Each calls Close,
// which releases the generation once through sync.Once. Before rotation, the
// caller must quiesce every quote publisher. The live engine remains valid
// because its policies own independent refcounted clones of the native handle.
//
// Generation state is meaningful only while the node's restart gate is held;
// that gate also serializes the builder's captured service pointer.
type sharedMarketDataService struct {
	service *bindmd.Service
	once    sync.Once
	closed  atomic.Bool
}

func (s *sharedMarketDataService) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		s.closed.Store(true)
		s.service.Close()
	})
}

func (s *sharedMarketDataService) isClosed() bool {
	return s != nil && s.closed.Load()
}

// newOpenPitEngine wraps an already-built async engine and its shared
// market-data service into the Engine adapter. registered is the set of
// instance names live on the handle and is taken over by the adapter. The
// async engine owns the underlying native engine lifecycle; the shared service
// remains owned by the node generation. res is the code-to-engine-id resolver
// built from the same Snapshot. positionLimits and orderSizeLimits carry the
// last applied barriers by stable engine ids; orderSizeLimits is keyed by
// instance name and has one entry per registered order-size instance.
// seedAccountBlocks are the blocks reported while applying persisted account
// P&L state, carried on the handle for the node to mirror.
func newOpenPitEngine(
	async *asyncengine.AsyncEngine,
	configurator configure.Configurator,
	service *sharedMarketDataService,
	registered map[string]struct{},
	seedAccountBlocks []domain.AccountBlock,
	res idResolver,
	positionLimits map[accountAssetKey]positionLimitValue,
	orderSizeLimits map[string]map[orderSizeLimitKey]orderSizeLimitValue,
) fwengine.Engine {
	if registered == nil {
		registered = make(map[string]struct{})
	}
	res.ensureInitialized()
	adapter := &openPitEngine{
		async:             async,
		configurator:      configurator,
		res:               res,
		sink:              newMarketDataSink(service.service, res),
		marketDataService: service,
		registered:        registered,
		positionLimits:    positionLimits,
		orderSizeLimits:   orderSizeLimits,
		seedAccountBlocks: seedAccountBlocks,
		running:           async != nil,
	}
	return adapter
}

// AddAccountResolverEntry publishes a newly persisted account alias and its
// stable engine id. The SDK accepts the numeric id dynamically, so this changes
// only Officer's dictionary resolver and does not replace the engine handle.
func (e *openPitEngine) AddAccountResolverEntry(account domain.Account) error {
	return e.res.addAccountResolverEntry(account)
}

// AddAssetResolverEntry publishes a newly persisted asset alias and its stable
// engine id before any engine call may use the human code.
func (e *openPitEngine) AddAssetResolverEntry(asset domain.Asset) error {
	return e.res.addAssetResolverEntry(asset)
}

// RenameAccountResolverEntry atomically replaces an account alias while
// preserving the persisted engine id.
func (e *openPitEngine) RenameAccountResolverEntry(
	oldCode domain.AccountID, account domain.Account,
) error {
	return e.res.renameAccountResolverEntry(oldCode, account)
}

// RenameAssetResolverEntry atomically replaces an asset alias while reusing
// the ready engine asset built for its unchanged persisted engine id.
func (e *openPitEngine) RenameAssetResolverEntry(
	oldCode string, asset domain.Asset,
) error {
	return e.res.renameAssetResolverEntry(oldCode, asset)
}

// RemoveAssetResolverEntry removes a persisted asset alias from Officer's
// resolver. It does not remove SDK state held under the asset's ready id or
// replace the engine handle.
func (e *openPitEngine) RemoveAssetResolverEntry(asset domain.Asset) error {
	return e.res.removeAssetResolverEntry(asset)
}

// AddGroupResolverEntry publishes a newly persisted group alias and its stable
// engine id without replacing the engine handle.
func (e *openPitEngine) AddGroupResolverEntry(group domain.AccountGroup) error {
	return e.res.addGroupResolverEntry(group)
}

// RenameGroupResolverEntry atomically replaces a group alias while preserving
// the persisted engine id.
func (e *openPitEngine) RenameGroupResolverEntry(
	oldCode string, group domain.AccountGroup,
) error {
	return e.res.renameGroupResolverEntry(oldCode, group)
}

// RemoveGroupResolverEntry removes a persisted group alias from Officer's
// resolver. It does not remove SDK account state or replace the engine handle.
func (e *openPitEngine) RemoveGroupResolverEntry(group domain.AccountGroup) error {
	return e.res.removeGroupResolverEntry(group)
}

// SeedAccountBlocks returns the account blocks the engine latched while this
// handle was seeded. The node mirrors them into its store before it admits
// account work, so an account the engine already kill-switched never reads as
// tradable. It is constant for the handle's lifetime and safe to call again.
func (e *openPitEngine) SeedAccountBlocks() []domain.AccountBlock {
	return e.seedAccountBlocks
}

// RestoredAccountBlockCause maps a persisted Officer block back to the SDK
// value used by the async online-restore path.
func (e *openPitEngine) RestoredAccountBlockCause(
	block domain.AccountBlock,
) (reject.AccountBlock, error) {
	return accountBlockCauseFrom(block)
}

// NewOpenPitEngineBuildFunc returns the OpenPit builder for one local node. Its
// engine handles share one market-data service generation. A closed wrapper is
// treated as absent and replaced by the next build; later builds share that
// replacement. Service lifetime follows the sharedMarketDataService
// contract. Each engine uses AccountSync; Officer routes account and group work
// through asyncengine lanes. The builder always registers the built-in
// order-validation policy, and registers each risk policy that has at least one
// barrier in the snapshot. Blocked accounts are then applied with their
// persisted reasons.
//
// Each handle lives until Stop. Administrative operations and SDK-unsupported
// transitions may build a replacement under the node's rebuild gate. On any
// seeding failure the engine is released; if this build created the service
// because the builder had none yet, it is released too.
//
// Seeding a P&L that is halted, or that breaches its own barrier, makes the
// engine kill-switch the account while the handle is still being built - an
// ordinary restart that reseeds an accumulated loss past the barrier does this.
// Those blocks are harvested from the one authoritative per-account seed path
// and carried on the returned Engine (see openPitEngine.SeedAccountBlocks) so
// the node can mirror them durably; discarding them would leave the store
// showing a tradable account the engine rejects.
//
// The native runtime is the one the OpenPit SDK loaded at process start: the
// library OPENPIT_RUNTIME_LIBRARY_PATH names, or the SDK's embedded runtime when
// that variable is unset.
func NewOpenPitEngineBuildFunc() fwengine.BuildFunc {
	var service *sharedMarketDataService
	return func(snap fwengine.Snapshot) (fwengine.Engine, error) {
		eng, nextService, err := buildOpenPitEngine(snap, service)
		if err != nil {
			return nil, err
		}
		service = nextService
		return eng, nil
	}
}

func buildOpenPitEngine(
	snap fwengine.Snapshot,
	service *sharedMarketDataService,
) (fwengine.Engine, *sharedMarketDataService, error) {
	// Build the code-to-engine-id resolver from the snapshot's stored engine ids
	// before any binding call so seeding and the hot path both use the stored
	// integer ids, never a hashed string.
	res, err := newIDResolver(snap.Accounts, snap.Groups, snap.Assets)
	if err != nil {
		return nil, service, err
	}

	if service.isClosed() {
		service = nil
	}
	var sdkService *bindmd.Service
	if service != nil {
		sdkService = service.service
	}
	eng, sdkService, registered, buildBlocks, created, err := buildEngine(
		snap, res, sdkService,
	)
	if err != nil {
		return nil, service, err
	}
	if created {
		service = &sharedMarketDataService{service: sdkService}
	}

	// On any seeding failure, release the engine and, only when this build created
	// the service, release the service too: the adapter is not yet constructed, so
	// its Stop would not run.
	var async *asyncengine.AsyncEngine
	releaseOnErr := func(err error) (fwengine.Engine, *sharedMarketDataService, error) {
		if async != nil {
			if stopErr := async.StopGraceful(context.Background()); stopErr != nil {
				err = errors.Join(err, fmt.Errorf("engine: stop async dispatcher: %w", stopErr))
			}
		} else {
			eng.Stop()
		}
		if created {
			service.Close()
		}
		return nil, service, err
	}

	positionLimits := make(map[accountAssetKey]positionLimitValue)
	instances, err := splitOrderSizeLimits(snap.OrderSizeLimits)
	if err != nil {
		return releaseOnErr(domain.Internal(err))
	}
	orderSizeLimits := make(map[string]map[orderSizeLimitKey]orderSizeLimitValue, len(instances))
	for _, instance := range instances {
		values, err := orderSizeLimitValues(instance.limits, res)
		if err != nil {
			return releaseOnErr(domain.Internal(err))
		}
		orderSizeLimits[instance.name] = values
	}
	if err := configurePositionLimits(
		eng.Configure(), res, snap.PositionLimits, positionLimits,
	); err != nil {
		return releaseOnErr(domain.Internal(err))
	}
	// Group membership and group currency are exclusive operations. They are
	// hydrated on the bare handle before the dispatcher exists, so no other call
	// can be in flight beside them.
	if err := hydrateGroups(eng, snap.Accounts, res); err != nil {
		return releaseOnErr(err)
	}
	if err := hydrateCurrencies(eng, snap.Accounts, snap.Groups, res); err != nil {
		return releaseOnErr(err)
	}
	// Registered accounts need a lane regardless of the host CPU count.
	async, err = asyncengine.NewBuilder(eng).
		WithStopUnderlying(eng.Stop).
		Dynamic().
		MaxQueues(0).
		Build()
	if err != nil {
		return releaseOnErr(fmt.Errorf("engine: build async account dispatcher: %w", err))
	}
	accountPnlBlocks, err := seedSpotFundsAccountPnls(async, snap.Accounts, res)
	if err != nil {
		return releaseOnErr(err)
	}
	if err := blockGroups(eng, snap.Groups); err != nil {
		return releaseOnErr(err)
	}
	if err := seedBalances(eng, snap.Balances, res); err != nil {
		return releaseOnErr(err)
	}
	return newOpenPitEngine(
		async,
		eng.Configure(),
		service,
		registered,
		append(buildBlocks, accountPnlBlocks...),
		res,
		positionLimits,
		orderSizeLimits,
	), service, nil
}

func barrierCount(policy string, limits fwengine.LimitSet) int {
	switch policy {
	case domain.PolicyRateLimit:
		return len(limits.RateLimits)
	case domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		return len(limits.SpotFundsPnlBoundsLimits)
	default:
		return 0
	}
}

// Version returns the engine SDK/runtime version string.
func (e *openPitEngine) Version() string { return openpit.GetVersion() }

// BuildProfile returns the engine build profile string.
func (e *openPitEngine) BuildProfile() string { return openpit.GetBuildProfile() }

// Running reports whether the engine handle is live (built and not stopped).
func (e *openPitEngine) Running() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.running
}

// AsyncEngine returns the account dispatcher owned by this adapter.
func (e *openPitEngine) AsyncEngine() *asyncengine.AsyncEngine {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.async
}

// AccountID resolves an Officer account alias to its stable SDK chain key.
func (e *openPitEngine) AccountID(
	account domain.AccountID,
) (param.AccountID, error) {
	return e.res.account(account)
}

// ResolveAsset resolves a published Officer asset alias to its SDK value.
func (e *openPitEngine) ResolveAsset(code string) (param.Asset, error) {
	return e.res.asset(code)
}

// ResolveGroup resolves a published Officer group alias to its SDK value.
func (e *openPitEngine) ResolveGroup(
	code string,
) (param.AccountGroupID, error) {
	return e.res.group(code)
}

// ExecutionReportModel maps an Officer report to the SDK chain input.
func (e *openPitEngine) ExecutionReportModel(
	in domain.ExecutionReportInput,
	detail domain.OrderDetail,
) (model.ExecutionReport, error) {
	lock, price, err := executionReportLock(in.Lock, detail.Order)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	amount, err := reservedAmountBefore(detail, price, len(in.Lock) != 0)
	if err != nil {
		return model.ExecutionReport{}, err
	}
	report, err := executionReportWithLock(in, lock, amount, e.res)
	if err != nil || !amount.IsQuantity() {
		return report, err
	}
	// A rounded quantity can release a neighbour's hold on a later report.
	// Volume has a separate upper bound from replaying the budget.
	fill, ok := report.Fill().Get()
	if !ok {
		return model.ExecutionReport{}, domain.Internal(fmt.Errorf(
			"order %s execution report has no fill context", detail.Order.ExternalID))
	}
	if trade, ok := fill.LastTrade().Get(); ok {
		remaining := amount.MustQuantity().Decimal().Sub(trade.Quantity().Decimal())
		if remaining.IsPositive() {
			// The SDK counts trailing zeros against the 96-bit coefficient.
			text := remaining.String()
			err := domain.ValidateDecimalText(text)
			if err == nil {
				_, err = param.NewQuantityFromString(text)
			}
			if err != nil {
				// The SDK's format error repeats the rejected value.
				if errors.Is(err, param.ErrInvalidFormat) {
					err = param.ErrInvalidFormat
				}
				return model.ExecutionReport{}, domain.Internal(fmt.Errorf(
					"order %s post-fill reservation %s: %w", detail.Order.ExternalID, text, err))
			}
		}
	}
	return report, nil
}

// AccountAdjustmentModels maps Officer adjustment requests to one SDK batch.
func (e *openPitEngine) AccountAdjustmentModels(
	reqs []domain.AdjustmentRequest,
) ([]model.AccountAdjustment, error) {
	return accountAdjustmentModels(reqs, e.res)
}

func accountAdjustmentModels(reqs []domain.AdjustmentRequest, res idResolver) ([]model.AccountAdjustment, error) {
	adjustments := make([]model.AccountAdjustment, 0, len(reqs))
	for _, req := range reqs {
		adjustment, err := accountAdjustmentFromRequest(req, res)
		if err != nil {
			return nil, err
		}
		adjustments = append(adjustments, adjustment)
	}
	return adjustments, nil
}

// SpotFundsAccountPnlAssignment maps a persisted numeric or halted P&L state
// to the SDK value consumed by the account-chain step.
func (e *openPitEngine) SpotFundsAccountPnlAssignment(
	pnl string,
	haltReason domain.PnlHaltReason,
) (asyncengine.SpotFundsAccountPnlAssignment, error) {
	if pnl != "" && haltReason != "" {
		return asyncengine.SpotFundsAccountPnlAssignment{}, fmt.Errorf(
			"engine: account pnl state has both value %q and halt reason %q: %w",
			pnl, haltReason, domain.ErrInvalid,
		)
	}
	state, err := pnlStateFrom(pnl, haltReason)
	if err != nil {
		return asyncengine.SpotFundsAccountPnlAssignment{}, fmt.Errorf(
			"engine: account pnl state: %w", err,
		)
	}
	return asyncengine.SpotFundsAccountPnlAssignment{
		PolicyName: policies.SpotFundsPolicyName,
		State:      state,
	}, nil
}

// AppliedSpotFundsAccountPnl materializes blocks returned after the SDK has
// finalized the account-chain P&L step.
func (e *openPitEngine) AppliedSpotFundsAccountPnl(
	account domain.AccountID,
	_ string,
	_ domain.PnlHaltReason,
	result configure.PolicyConfigurationResult,
) ([]domain.AccountBlock, error) {
	return policyConfigurationBlocksFrom(
		result.AccountBlocks,
		account,
		domain.PolicySpotFundsPnlBoundsKillSwitch,
		e.res,
	)
}

// OrderModel resolves an Officer order to the SDK model used as a chain source.
func (e *openPitEngine) OrderModel(
	o domain.Order, flags fwengine.ReviewFlags,
) (model.Order, error) {
	if flags.AlreadyHeld && !flags.Confirmed {
		return model.Order{}, fmt.Errorf("engine: AlreadyHeld requires Confirmed")
	}
	mappingError := func(err error) error {
		if flags.Confirmed {
			return domain.Internal(fmt.Errorf("order %s: %w", o.ExternalID, err))
		}
		return err
	}
	if flags.AlreadyHeld {
		lock, err := unmarshalLock(o.Lock)
		if err == nil && o.AmountKind == domain.OrderAmountKindVolume {
			_, err = reservationPrice(lock)
		}
		if err != nil {
			return model.Order{}, mappingError(fmt.Errorf("held lock: %w", err))
		}
	}
	accountID, err := e.res.account(o.Account)
	if err != nil {
		return model.Order{}, mappingError(err)
	}
	order, err := orderModelFromAccount(o, accountID, e.res)
	if err != nil {
		return model.Order{}, mappingError(err)
	}
	if flags.Confirmed {
		review := order.EnsureReviewView()
		review.SetConfirmed(true)
		if flags.AlreadyHeld {
			review.SetAlreadyHeld(true)
		}
	}
	return order, nil
}

// CheckOrderModel resolves an Officer dry-run probe to an SDK order model.
func (e *openPitEngine) CheckOrderModel(
	probe domain.OrderProbe,
) (model.Order, error) {
	return e.OrderModel(domain.Order{
		Account:     probe.Account,
		BaseAsset:   probe.BaseAsset,
		QuoteAsset:  probe.QuoteAsset,
		Side:        probe.Side,
		AmountKind:  probe.AmountKind,
		AmountValue: probe.AmountValue,
		Price:       probe.Price,
	}, fwengine.ReviewFlags{})
}

// ConfigurePolicy applies the change to the live handle via the Configure
// surface. limits is the complete barrier set for policy.
//
// rate_limit replaces the full axes in one Configure call. Barriers, including
// a broker barrier, are added and removed while the policy remains non-empty.
//
// position_limit applies the complete stored set as a per-pair diff against the
// applied set inside an exclusive section. An empty set is valid and clears
// every applied pair. An invalid or unresolvable set changes nothing; an SDK
// error part-way leaves the pairs applied before it live and tracked.
//
// Order size resolves and validates every instance before any SDK call, then
// replaces the axes in one call per changed instance. An invalid or
// unresolvable set changes nothing. An SDK failure on a later changed instance
// leaves the earlier ones applied and tracked, as can happen during online
// restore. A change to the set of modes with barriers returns
// domain.ErrNotImplemented so the node rebuilds the engine.
// Configuring an unregistered policy returns a not-implemented stub. Removing
// the last barrier returns the same stub except for
// spot_funds_pnl_bounds_kill_switch and position_limit, whose separate SDK
// surfaces can clear empty sets online. Rate limit and P&L bounds change live
// state only on success.
//
// An SDK *configure.Error of kind Validation is wrapped together with
// domain.ErrInvalid. All other errors pass through unchanged.
func (e *openPitEngine) ConfigurePolicy(
	ctx context.Context, policy string, limits fwengine.LimitSet,
) (result fwengine.PolicyConfigurationResult, err error) {
	defer func() { err = classifyConfigureError(err) }()

	if err := ctx.Err(); err != nil {
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf("engine: configure cancelled: %w", err)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.running {
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf("engine: configure on stopped engine")
	}
	if policy == domain.PolicyOrderSizeLimit {
		return fwengine.PolicyConfigurationResult{}, e.configureOrderSizeLocked(limits.OrderSizeLimits)
	}

	if _, ok := e.registered[policyName(policy)]; !ok {
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf(
			"engine: cannot configure unregistered policy %q: runtime policy "+
				"registration is not supported by the SDK yet: %w",
			policy, domain.ErrNotImplemented)
	}
	pnlAxis, _ := domain.SpotFundsPnlAxisOf(policy)
	if !domain.IsSpotFundsSettingPolicy(policy) && barrierCount(policy, limits) == 0 {
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf(
			"engine: cannot remove the last barrier of policy %q: empty policy "+
				"settings are rejected by the SDK: %w",
			policy, domain.ErrNotImplemented)
	}
	switch policy {
	case domain.PolicyRateLimit:
		if err := e.configureRateLimitLocked(limits.RateLimits); err != nil {
			return fwengine.PolicyConfigurationResult{}, err
		}
		return fwengine.PolicyConfigurationResult{}, nil
	case domain.PolicyPositionLimit:
		err := fwengine.RunExclusive(
			context.WithoutCancel(ctx), e.async,
			func(driver asyncengine.Driver) error {
				return configurePositionLimits(
					driver.Configure(), e.res, limits.PositionLimits, e.positionLimits,
				)
			},
		)
		return fwengine.PolicyConfigurationResult{}, err
	case domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		return e.configureSpotFundsPnlBoundsLocked(
			ctx, pnlAxis, limits.SpotFundsPnlBoundsLimits,
		)
	default:
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf("engine: configure unknown policy %q", policy)
	}
}

func classifyConfigureError(err error) error {
	var sdkErr *configure.Error
	if errors.As(err, &sdkErr) && sdkErr.Kind == configure.ErrorKindValidation {
		return fmt.Errorf("%w: %w", err, domain.ErrInvalid)
	}
	return err
}

// configureRateLimitLocked replaces the rate-limit axes on the live handle from
// the complete barrier set. All axes are passed as non-nil (possibly empty)
// slices so each is replaced wholesale; barriers are added and removed at
// runtime and a surviving key keeps its live counter. Callers must hold e.mu.
func (e *openPitEngine) configureRateLimitLocked(limits []domain.LimitRate) error {
	broker, assets, accounts, accountAssets, err := rateLimitAxes(limits, e.res)
	if err != nil {
		return domain.Internal(err)
	}
	if err := e.configurator.RateLimit(
		nameRateLimit, broker, assets, accounts, accountAssets,
	); err != nil {
		return fmt.Errorf("engine: configure rate_limit: %w", err)
	}
	return nil
}

// configureOrderSizeLocked updates changed instances from the complete barrier
// set, validating every instance before any SDK call. A changed set of instance
// names requires a rebuild. Empty axes are passed as empty non-nil slices so
// they are cleared rather than left unchanged. The Configure broker axis uses
// the explicit optional update shape, so a nil broker clears it rather than
// leaving it unchanged. Callers must hold e.mu.
func (e *openPitEngine) configureOrderSizeLocked(limits []domain.LimitOrderSize) error {
	instances, err := splitOrderSizeLimits(limits)
	if err != nil {
		return err
	}
	if len(instances) != len(e.orderSizeLimits) {
		return fmt.Errorf("engine: order_size_limit mode set changed; rebuild required: %w",
			domain.ErrNotImplemented)
	}
	for _, instance := range instances {
		if _, exists := e.orderSizeLimits[instance.name]; !exists {
			return fmt.Errorf("engine: order_size_limit mode set changed; rebuild required: %w",
				domain.ErrNotImplemented)
		}
	}
	type orderSizeUpdate struct {
		name          string
		broker        *policies.OrderSizeBrokerBarrier
		assets        []policies.OrderSizeAssetBarrier
		accountAssets []policies.OrderSizeAccountAssetBarrier
		values        map[orderSizeLimitKey]orderSizeLimitValue
	}
	var updates []orderSizeUpdate
	for _, instance := range instances {
		broker, assets, accountAssets, err := orderSizeAxes(instance.limits, e.res)
		if err != nil {
			return domain.Internal(err)
		}
		values, err := orderSizeLimitValues(instance.limits, e.res)
		if err != nil {
			return err
		}
		if maps.Equal(values, e.orderSizeLimits[instance.name]) {
			continue
		}
		updates = append(updates, orderSizeUpdate{
			name: instance.name, broker: broker, assets: assets,
			accountAssets: accountAssets, values: values,
		})
	}
	for _, update := range updates {
		if err := e.configurator.OrderSizeLimitUpdate(
			update.name, optional.Some(update.broker), update.assets, update.accountAssets,
		); err != nil {
			return fmt.Errorf("engine: configure order_size_limit instance %q: %w", update.name, err)
		}
		e.orderSizeLimits[update.name] = update.values
	}
	return nil
}

// configurePositionLimits validates and resolves the whole set before SDK calls,
// then sets and clears the two ceilings of every (account, asset, mode) entry
// independently, clearing applied entries absent from the set.
// It updates applied after each successful SDK call, matching partial failures.
func configurePositionLimits(
	configurator configure.Configurator,
	res idResolver,
	limits []domain.LimitPosition,
	applied map[accountAssetKey]positionLimitValue,
) error {
	desired, err := positionLimitValues(limits, res)
	if err != nil {
		return domain.Internal(err)
	}
	for key, value := range desired {
		if err := configurePositionLimit(configurator, key, value, applied); err != nil {
			return fmt.Errorf("engine: configure position_limit: %w", err)
		}
	}
	for key, value := range applied {
		if _, exists := desired[key]; exists {
			continue
		}
		if err := configurePositionLimit(
			configurator, key, positionLimitValue{asset: value.asset}, applied,
		); err != nil {
			return fmt.Errorf("engine: clear position_limit: %w", err)
		}
		delete(applied, key)
	}
	return nil
}

func configurePositionLimit(
	configurator configure.Configurator,
	key accountAssetKey,
	value positionLimitValue,
	applied map[accountAssetKey]positionLimitValue,
) error {
	current := applied[key]
	current.asset = value.asset
	if current.maxPosition.text != value.maxPosition.text {
		if err := configurator.SpotFundsPositionLimit(
			nameSpotFunds, key.account, value.asset, key.mode, value.maxPosition.quantity,
		); err != nil {
			return fmt.Errorf("max_position: %w", err)
		}
		current.maxPosition = value.maxPosition
		applied[key] = current
	}
	if current.maxShort.text != value.maxShort.text {
		if err := configurator.SpotFundsShortLimit(
			nameSpotFunds, key.account, value.asset, key.mode, value.maxShort.quantity,
		); err != nil {
			return fmt.Errorf("max_short: %w", err)
		}
		current.maxShort = value.maxShort
		applied[key] = current
	}
	return nil
}

// configureSpotFundsPnlBoundsLocked replaces the SpotFunds self-computed
// account-currency P&L bounds of axis on the live handle from the complete
// barrier set; bounds of other axes in limits are left to their own policy.
// Empty axes are passed as empty non-nil slices so they are cleared rather
// than left unchanged. Runtime bounds updates never touch the live account P&L
// accumulator; account P&L is set through the dedicated account operation.
// The retune is an exclusive operation, so it runs in one exclusive section
// through the dispatcher's driver. Callers must hold e.mu.
func (e *openPitEngine) configureSpotFundsPnlBoundsLocked(
	ctx context.Context,
	axis domain.SpotFundsPnlAxis,
	limits []domain.LimitSpotFundsPnlBounds,
) (fwengine.PolicyConfigurationResult, error) {
	var result fwengine.PolicyConfigurationResult
	// Past ConfigurePolicy's cancellation check the retune proceeds, so a
	// request cancelled while the lanes stop does not make the caller revert
	// and rebuild an engine the retune never touched.
	err := fwengine.RunExclusive(
		context.WithoutCancel(ctx), e.async,
		func(driver asyncengine.Driver) error {
			var err error
			result, err = configureSpotFundsPnlBounds(
				driver.Configure(), e.res, axis, limits,
			)
			return err
		},
	)
	if err != nil {
		return fwengine.PolicyConfigurationResult{}, err
	}
	return result, nil
}

// configureSpotFundsPnlBounds replaces the bounds of axis on the SDK SpotFunds
// policy: realized through the P&L-bounds kill switch, unrealized and total
// through the account axis of the same name. Every axis blocks with the one
// PnlKillSwitchTriggered code; the SDK block details name the bound.
func configureSpotFundsPnlBounds(
	configurator configure.Configurator,
	res idResolver,
	axis domain.SpotFundsPnlAxis,
	limits []domain.LimitSpotFundsPnlBounds,
) (fwengine.PolicyConfigurationResult, error) {
	global, groups, accounts, err := spotFundsPnlBoundsAxes(axis, limits, res)
	if err != nil {
		return fwengine.PolicyConfigurationResult{}, domain.Internal(err)
	}
	var outcomes configure.AccountBlockOutcomes
	switch axis {
	case domain.SpotFundsPnlAxisRealized:
		outcomes, err = configurator.SpotFundsPnlBoundsKillSwitch(
			policies.SpotFundsPolicyName, global, groups, accounts,
		)
	case domain.SpotFundsPnlAxisUnrealized:
		outcomes, err = configurator.SpotFundsPnlBoundsAxis(
			policies.SpotFundsPolicyName,
			policies.SpotFundsPnlBoundsAxisAccountUnrealized,
			global, groups, accounts,
		)
	case domain.SpotFundsPnlAxisTotal:
		outcomes, err = configurator.SpotFundsPnlBoundsAxis(
			policies.SpotFundsPolicyName,
			policies.SpotFundsPnlBoundsAxisAccountTotal,
			global, groups, accounts,
		)
	default:
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf(
			"engine: unknown spot funds pnl axis %q", axis,
		)
	}
	if err != nil {
		return fwengine.PolicyConfigurationResult{}, fmt.Errorf(
			"engine: configure %s: %w", axis.Policy(), err,
		)
	}
	blocks, err := policyConfigurationBlockOutcomesFrom(
		outcomes.AccountBlocks, res, axis.Policy(),
	)
	if err != nil {
		return fwengine.PolicyConfigurationResult{}, err
	}
	return fwengine.PolicyConfigurationResult{AccountBlocks: blocks}, nil
}

// SetSpotFundsLimitMode sets the global Spot Funds limit mode on the live
// engine. Empty and unknown modes are errors. It runs in an exclusive section
// under the engine lock, like the P&L-bounds retune.
func (e *openPitEngine) SetSpotFundsLimitMode(ctx context.Context, mode domain.SpotFundsLimitMode) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("engine: configure cancelled: %w", err)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.running {
		return fmt.Errorf("engine: configure on stopped engine")
	}

	// Past the cancellation check the change proceeds, so a request cancelled
	// while the lanes stop does not leave the caller unsure whether the mode
	// changed.
	return fwengine.RunExclusive(
		context.WithoutCancel(ctx), e.async,
		func(driver asyncengine.Driver) error {
			return configureSpotFundsLimitMode(driver.Configure(), mode)
		},
	)
}

// configureSpotFundsLimitMode sets the global limit mode of the Spot Funds
// policy through configurator, refusing empty and unknown modes.
// The build and the live change both set the mode through it.
func configureSpotFundsLimitMode(
	configurator configure.Configurator, mode domain.SpotFundsLimitMode,
) error {
	sdkMode, err := spotFundsLimitMode(mode)
	if err != nil {
		return err
	}
	if err := configurator.SpotFundsGlobalLimitMode(nameSpotFunds, sdkMode); err != nil {
		return fmt.Errorf("engine: configure spot funds limit mode: %w", err)
	}
	return nil
}

// AppliedAccountAdjustmentBatch maps the canonical SDK batch result back to
// the request order without performing another engine operation.
func (e *openPitEngine) AppliedAccountAdjustmentBatch(
	account domain.AccountID,
	reqs []domain.AdjustmentRequest,
	batch accountadjustment.BatchResult,
) ([]fwengine.AdjustmentResult, *domain.AdjustmentOutcomeRejected, error) {
	if rej, ok := batch.BatchError.Get(); ok {
		rejected, err := outcomeRejectedFrom(rej, e.res)
		if err != nil {
			return nil, nil, err
		}
		return nil, &rejected, nil
	}
	// The engine reports the kill-switch it latched while committing the batch -
	// a force-set that lands out of the account's P&L bounds blocks the account
	// there and then. The block is batch-level, so it is stamped on every result
	// of this batch; the caller mirrors blocks keyed by account, which collapses
	// the repeats. Waiting for a later fill to rediscover the block is forbidden.
	blocks, err := policyConfigurationBlocksFrom(
		batch.AccountBlocks, account, domain.PolicySpotFundsPnlBoundsKillSwitch,
		e.res,
	)
	if err != nil {
		return nil, nil, err
	}
	results, err := adjustmentOutcomes(reqs, batch.Outcomes, blocks, e.res)
	return results, nil, err
}

// RejectedOrder materializes the rejected branch of an SDK order chain.
func (e *openPitEngine) RejectedOrder(
	_ domain.Order, rejects []reject.Reject,
) (fwengine.OrderResult, error) {
	mapped, err := orderRejectsFrom(rejects, e.res)
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	return fwengine.OrderResult{Verdict: domain.VerdictReject, Rejects: mapped}, nil
}

// ReservedOrder captures every persistence value while reservation is live.
func (e *openPitEngine) ReservedOrder(
	o domain.Order, result asyncengine.OperationResult,
) (fwengine.OrderResult, error) {
	reviews, held, err := e.reservationReviews(result)
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	if len(reviews) != 0 {
		if held {
			materialized, err := e.materializeOrderResult(o, result, nil, "reservation")
			if err != nil {
				return fwengine.OrderResult{}, err
			}
			materialized.Verdict = domain.VerdictReview
			materialized.Reviews = reviews
			materialized.Held = true
			return materialized, nil
		}
		return fwengine.OrderResult{Verdict: domain.VerdictReview, Reviews: reviews}, nil
	}
	return e.materializeOrderResult(o, result, nil, "reservation")
}

func (e *openPitEngine) reservationReviews(result asyncengine.OperationResult) ([]domain.ReviewMark, bool, error) {
	marks, err := result.Reviews()
	if err != nil {
		return nil, false, fmt.Errorf("engine: read reservation reviews: %w", err)
	}
	reviews, err := reviewMarksFrom(marks, e.res)
	if err != nil {
		return nil, false, err
	}
	held, err := domain.ReviewMarksHeld(reviews)
	if err != nil {
		return nil, false, err
	}
	return reviews, held, nil
}

// ReservedHeldOrder validates the already-held re-run and retains the stored
// first-run lock for execution reports without any new balance effects.
func (e *openPitEngine) ReservedHeldOrder(
	o domain.Order, result asyncengine.OperationResult, held fwengine.HeldReservation,
) (fwengine.OrderResult, error) {
	if err := e.ValidateHeldRerun(result); err != nil {
		return fwengine.OrderResult{}, err
	}
	return e.ForcedHeldOrder(o, held)
}

func (e *openPitEngine) ForcedHeldOrder(
	o domain.Order, held fwengine.HeldReservation,
) (fwengine.OrderResult, error) {
	_, settlement, err := heldSettlementPrice(o, held)
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	return fwengine.OrderResult{
		Verdict: domain.VerdictAccept, Lock: held.Lock, SettlementLockPrice: settlement,
	}, nil
}

func heldSettlementPrice(
	o domain.Order, held fwengine.HeldReservation,
) (pretrade.Lock, string, error) {
	if len(held.Lock) == 0 {
		return pretrade.Lock{}, "", fmt.Errorf("engine: held reservation lock is empty")
	}
	quantity, err := domain.ParseOpenQuantity(held.Quantity)
	if err != nil {
		return pretrade.Lock{}, "", fmt.Errorf("engine: held reservation quantity is invalid: %w", domain.Internal(err))
	}
	if quantity.IsZero() {
		return pretrade.Lock{}, "", fmt.Errorf("engine: held reservation quantity is zero")
	}
	lock, err := unmarshalLock(held.Lock)
	if err != nil {
		return pretrade.Lock{}, "", err
	}
	price, err := orderSettlementPrice(lock, o)
	if err != nil {
		return pretrade.Lock{}, "", err
	}
	return lock, price, nil
}

// ValidateHeldRerun rejects new effects on a confirmed first-run hold.
func (e *openPitEngine) ValidateHeldRerun(result asyncengine.OperationResult) error {
	marks, err := result.Reviews()
	if err != nil {
		return fmt.Errorf("engine: read confirmed already-held reviews: %w", err)
	}
	if len(marks) != 0 {
		return fmt.Errorf("engine: confirmed already-held rerun returned review marks: %+v", marks)
	}
	lock, err := result.Lock()
	if err != nil {
		return fmt.Errorf("engine: read already-held rerun lock: %w", err)
	}
	empty, err := lock.IsEmpty()
	if err != nil {
		return fmt.Errorf("engine: inspect already-held rerun lock: %w", err)
	}
	if !empty {
		return fmt.Errorf("engine: already-held rerun returned a non-empty lock: %+v", lock)
	}
	adjustments, err := result.AccountAdjustments()
	if err != nil {
		return fmt.Errorf("engine: read already-held rerun account adjustments: %w", err)
	}
	if len(adjustments) != 0 {
		return fmt.Errorf("engine: already-held rerun returned account adjustments: %+v", adjustments)
	}
	return nil
}

// AppliedDropCopyOrder captures the operation values and requested block while
// the drop-copy operation can still be rolled back.
func (e *openPitEngine) AppliedDropCopyOrder(
	o domain.Order, result asyncengine.DropCopyResult,
) (fwengine.OrderResult, error) {
	block, err := result.AccountBlock()
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	return e.materializeOrderResult(o, result, block, "drop-copy")
}

func (e *openPitEngine) materializeOrderResult(
	o domain.Order,
	result asyncengine.OperationResult,
	block *reject.AccountBlock,
	operationName string,
) (fwengine.OrderResult, error) {
	lock, err := result.Lock()
	if err != nil {
		return fwengine.OrderResult{}, fmt.Errorf(
			"engine: read %s lock: %w", operationName, err,
		)
	}
	lockBytes, settlement, err := capturePreTradeOutput(lock, o)
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	outcomes, err := e.reservationOutcomes(o, result)
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	var engineBlocks []reject.AccountBlock
	if block != nil {
		engineBlocks = append(engineBlocks, *block)
	}
	blocks, err := executionBlocksFrom(engineBlocks, o.Account, e.res)
	if err != nil {
		return fwengine.OrderResult{}, err
	}
	return fwengine.OrderResult{
		Verdict:             domain.VerdictAccept,
		Lock:                lockBytes,
		Blocks:              blocks,
		Outcomes:            outcomes,
		SettlementLockPrice: settlement,
	}, nil
}

// CheckedOrder converts the capability-limited dry-run result to Officer's
// domain verdict.
func (e *openPitEngine) CheckedOrder(
	probe domain.OrderProbe, result asyncengine.OrderCheckResult,
) (domain.CheckResult, error) {
	marks, err := result.Reviews()
	if err != nil {
		return domain.CheckResult{}, fmt.Errorf("engine: read dry-run reviews: %w", err)
	}
	reviews, err := reviewMarksFrom(marks, e.res)
	if err != nil {
		return domain.CheckResult{}, err
	}
	if !result.Passed() {
		block, err := result.AccountBlock()
		if err != nil {
			return domain.CheckResult{}, fmt.Errorf(
				"engine: read dry-run account block: %w", err,
			)
		}
		rejects, err := orderRejectsFrom(result.Rejects(), e.res)
		if err != nil {
			return domain.CheckResult{}, err
		}
		wouldBlock, err := accountBlockFrom(block, probe.Account, e.res)
		if err != nil {
			return domain.CheckResult{}, err
		}
		return domain.CheckResult{
			Verdict:    domain.VerdictReject,
			Passed:     false,
			Rejects:    rejects,
			Reviews:    reviews,
			WouldBlock: wouldBlock,
		}, nil
	}
	held, err := domain.ReviewMarksHeld(reviews)
	if err != nil {
		return domain.CheckResult{}, err
	}
	var lockPrice string
	if len(reviews) == 0 || held {
		lock, err := result.Lock()
		if err != nil {
			return domain.CheckResult{}, fmt.Errorf("engine: read dry-run lock: %w", err)
		}
		price, err := reservationPrice(lock)
		if err != nil {
			return domain.CheckResult{}, fmt.Errorf("engine: dry-run for account %s: %w", probe.Account, err)
		}
		if err := validateLockedQuantity(probe.AmountKind, probe.AmountValue, price); err != nil {
			if errors.Is(err, fwengine.ErrZeroVolumeQuantity) {
				return domain.CheckResult{Verdict: domain.VerdictReject, Rejects: fwengine.ZeroQuantityRejection()}, nil
			}
			return domain.CheckResult{}, err
		}
		lockPrice = price.String()
	}
	verdict := domain.VerdictAccept
	if len(reviews) > 0 {
		verdict = domain.VerdictReview
	}
	return domain.CheckResult{
		Verdict:        verdict,
		Held:           held,
		Passed:         true,
		Reviews:        reviews,
		WouldLockPrice: lockPrice,
	}, nil
}

// SettledExecutionReport maps the canonical SDK post-trade result without
// performing another engine operation.
func (e *openPitEngine) SettledExecutionReport(
	in domain.ExecutionReportInput,
	accountID param.AccountID,
	result pretrade.PostTradeResult,
) (fwengine.ExecutionReportResult, error) {
	blocks, err := executionBlocksFrom(result.AccountBlocks, in.Account, e.res)
	if err != nil {
		return fwengine.ExecutionReportResult{}, err
	}
	outcomes, err := balanceOutcomesFromList(result.AccountAdjustments, in.BaseAsset, in.QuoteAsset, e.res)
	if err != nil {
		return fwengine.ExecutionReportResult{}, err
	}
	accountPnl, accountPnlHaltReason, err := spotFundsAccountPnlFromList(
		accountID,
		result.AccountPnls,
	)
	if err != nil {
		return fwengine.ExecutionReportResult{}, err
	}
	persistence := executionReportPersistenceFrom(
		in,
		blocks,
		outcomes,
		accountPnl,
		accountPnlHaltReason,
	)
	return fwengine.ExecutionReportResult{
		Persistence: &persistence,
		Blocks:      blocks,
		Outcomes:    outcomes,
	}, nil
}

// CheckOrder runs the pre-trade pipeline for probe as a non-mutating dry-run.
// It builds the same model.Order as SubmitOrder and runs ExecutePreTradeDryRun,
// which evaluates every policy but commits nothing: no reservation is taken and
// no account state changes. On pass it reads the would-be settlement price
// directly from the live lock; on reject it returns the engine
// rejects plus the account block the engine would record. The dry-run report
// owns native memory and never escapes the adapter.
// MarketDataSink returns the quote sink backed by the node's shared market-data
// service. Rebuilds create a current sink and resolver over that service.
func (e *openPitEngine) MarketDataSink() marketdata.Sink {
	return e.sink
}

// AccountingMark reads the same service and resolution as Spot Funds.
func (e *openPitEngine) AccountingMark(
	ctx context.Context, account domain.AccountID, base, quote string,
) (param.Price, bool, error) {
	// Resolve returns false on a closed handle too. Check the generation
	// before resolving and after a miss so closure cannot masquerade as missing FX.
	// The node's lifecycle read gate excludes generation rotation here.
	if e.marketDataService.isClosed() {
		return param.Price{}, false, bindmd.ErrServiceClosed
	}
	baseAsset, err := e.res.asset(base)
	if err != nil {
		return param.Price{}, false, err
	}
	quoteAsset, err := e.res.asset(quote)
	if err != nil {
		return param.Price{}, false, err
	}
	service := e.marketDataService.service
	id, found := service.Resolve(param.NewInstrument(baseAsset, quoteAsset))
	if !found {
		if e.marketDataService.isClosed() {
			return param.Price{}, false, bindmd.ErrServiceClosed
		}
		return param.Price{}, false, nil
	}
	async := e.AsyncEngine()
	if async == nil {
		return param.Price{}, false, fmt.Errorf("read accounting mark: engine stopped")
	}
	// The zero id is never assigned: it reads the quote every account shares.
	var accountID param.AccountID
	group := optional.None[param.AccountGroupID]()
	if account != "" {
		accountID, err = e.res.account(account)
		if err != nil {
			return param.Price{}, false, err
		}
		group, err = async.Accounts().GroupOf(ctx, accountID).Await(ctx)
		if err != nil {
			return param.Price{}, false, fmt.Errorf("resolve accounting quote group: %w", err)
		}
	}
	resolved, err := service.Get(id, accountID, accountingQuoteAccount{group},
		bindmd.QuoteResolutionAccountThenGroupThenDefault)
	if errors.Is(err, bindmd.ErrQuoteUnavailable) || errors.Is(err, bindmd.ErrUnknownInstrument) {
		return param.Price{}, false, nil
	}
	if err != nil && !errors.Is(err, bindmd.ErrQuoteExpired) {
		return param.Price{}, false, err
	}
	mark, found := resolved.Mark().Get()
	return mark, found, nil
}

type accountingQuoteAccount struct {
	group optional.Option[param.AccountGroupID]
}

func (a accountingQuoteAccount) AccountGroup() optional.Option[param.AccountGroupID] {
	return a.group
}

// Stop halts the engine and releases its engine-specific native resources. It
// does not release the shared market-data service; that follows the
// sharedMarketDataService lifetime contract. Stop is idempotent.
func (e *openPitEngine) Stop() {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	e.running = false
	e.mu.Unlock()

	async := e.async
	if async != nil {
		if err := async.StopGraceful(context.Background()); err != nil {
			// A graceful-stop failure must not leave the native handle owned by
			// the dispatcher while the market-data service is closed below.
			if hardErr := async.StopHard(context.Background()); hardErr != nil {
				slog.Error(
					"hard engine stop failed after graceful stop",
					"graceful_error", err,
					"hard_error", hardErr,
				)
				return
			}
		}
	}

	e.mu.Lock()
	e.async = nil
	e.configurator = configure.Configurator{}
	e.mu.Unlock()
}

// CloseMarketDataService releases the current generation according to the
// sharedMarketDataService lifetime contract.
func (e *openPitEngine) CloseMarketDataService() {
	e.marketDataService.Close()
}

// policyName maps a domain policy id to the name the policy registers under.
func policyName(policy string) string {
	switch policy {
	case domain.PolicyRateLimit:
		return nameRateLimit
	case domain.PolicyPositionLimit, domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		return nameSpotFunds
	default:
		return policy
	}
}

// buildEngine constructs an OpenPit engine plus its market-data service,
// registering the order-validation policy plus each risk policy that has at
// least one barrier in the snapshot. It returns the engine, the service, the
// set of registered instance names, and a reserved empty block result retained
// by the private build seam. Account P&L is seeded later through AsyncEngine.
// The SDK rejects empty rate-limit and order-size-limit settings. Order size
// registers one instance per mode with barriers; a change of that set requires
// a rebuild.
// Rate limit registers when it has a barrier. res resolves
// account/group codes to engine ids for account-scoped barriers.
//
// When service is nil, the market-data service is built before the engine (the
// engine builder requires it to exist first), even when nothing is configured:
// an empty service is a harmless registry the connector manager fills at
// runtime. A service created by this call is closed on a later build failure; a
// supplied service stays live. On success the node builder retains the service
// across engine rebuilds.
//
// The spot-funds policy is always registered and wired to the market-data
// service via WithMarketOrders(service, defaultMarketOrderSlippageBps):
// quantity-sized market buys reserve at the higher of the slipped mark and
// the ask of the same quote; other market orders use the mark. Instruments
// without a live quote reject with MarkPriceUnavailable instead of
// UnsupportedOrderType.
// Persisted account blocks are applied immediately after Build, before a P&L
// barrier can evaluate the implicit zero accumulator and latch a different
// first cause. Persisted account P&L state is applied later through
// AsyncEngine lanes.
// Runtime P&L-bounds changes only replace barrier axes; they never reset or
// seed the live accumulator. Operator-configurable slippage and runtime
// enable/disable remain future work.
func buildEngine(
	snap fwengine.Snapshot, res idResolver, service *bindmd.Service,
) (
	*openpit.Engine,
	*bindmd.Service,
	map[string]struct{},
	[]domain.AccountBlock,
	bool,
	error,
) {
	// The market-data service is intentionally FullSync for every non-NoSync
	// engine builder, and it must be built before the AccountSync engine.
	eb := openpit.NewEngineBuilder().AccountSync()
	created := service == nil
	if created {
		var err error
		service, err = eb.MarketData(defaultQuoteTTL).Build()
		if err != nil {
			return nil, nil, nil, nil, false, fmt.Errorf(
				"engine: build market-data service: %w", err,
			)
		}
	}
	closeCreatedService := func() {
		if created {
			service.Close()
		}
	}

	// OrderValidation first, then SpotFunds, then the conditional risk policies.
	// SpotFunds must be registered for balance seeding and spot holdings to take
	// effect. WithMarketOrders wires the already-built service so market orders
	// reserve quantity-sized buys at the higher of the slipped mark and the same
	// quote's ask; other market orders use the mark. Runtime slippage
	// configuration remains future work.
	builder := eb.
		Builtin(policies.BuildOrderValidation()).
		Builtin(policies.BuildSpotFunds().
			WithMarketOrders(service, defaultMarketOrderSlippageBps).
			PolicyGroupID(model.DefaultPolicyGroupID))

	// SpotFunds is always registered by the build path above.
	registered := map[string]struct{}{nameSpotFunds: {}}
	if len(snap.RateLimits) > 0 {
		ready, err := rateLimitReady(snap.RateLimits, res)
		if err != nil {
			builder.Close()
			closeCreatedService()
			return nil, nil, nil, nil, false, domain.Internal(err)
		}
		builder = builder.Builtin(ready)
		registered[nameRateLimit] = struct{}{}
	}
	instances, err := splitOrderSizeLimits(snap.OrderSizeLimits)
	if err != nil {
		builder.Close()
		closeCreatedService()
		return nil, nil, nil, nil, false, domain.Internal(err)
	}
	for _, instance := range instances {
		ready, err := orderSizeReady(instance.limits, res)
		if err != nil {
			builder.Close()
			closeCreatedService()
			return nil, nil, nil, nil, false, domain.Internal(err)
		}
		if instance.mode == domain.RuleModeReject {
			builder = builder.Builtin(ready)
		} else {
			builder = builder.Builtin(ready,
				openpit.InstanceName(instance.name), openpit.InstanceMode(instance.sdkMode))
		}
		registered[instance.name] = struct{}{}
	}
	eng, err := builder.Build()
	if err != nil {
		closeCreatedService()
		return nil, nil, nil, nil, false, fmt.Errorf(
			"engine: build openpit engine: %w", err,
		)
	}
	releaseOnErr := func(
		err error,
	) (
		*openpit.Engine,
		*bindmd.Service,
		map[string]struct{},
		[]domain.AccountBlock,
		bool,
		error,
	) {
		eng.Stop()
		closeCreatedService()
		return nil, nil, nil, nil, false, err
	}
	if err := applyBlocks(eng, snap.Accounts); err != nil {
		return releaseOnErr(err)
	}
	// The mode is set on every build, Enforce included, so a rebuild always
	// matches the stored setting rather than whatever the SDK starts with.
	if err := configureSpotFundsLimitMode(
		eng.Configure(), snap.SpotFundsLimitMode,
	); err != nil {
		return releaseOnErr(err)
	}
	// Every axis is configured while no account holds anything yet. A rebuilt
	// engine has no marks, so an unrealized or total axis judged over a seeded
	// position would halt and block every account that holds one; seeding the
	// account P&L afterwards judges the total axis on the realized P&L alone.
	// That is a known limit until the SDK can seed the account P&L and the
	// positions without judging them and then judge each account once.
	buildBlocks, err := configureStoredSpotFundsPnlAxes(
		eng.Configure(), res, snap.SpotFundsPnlBoundsLimits,
	)
	if err != nil {
		return releaseOnErr(err)
	}
	return eng, service, registered, buildBlocks, created, nil
}

// configureStoredSpotFundsPnlAxes configures each axis that has a stored bound
// and returns the account blocks the configuration reports.
func configureStoredSpotFundsPnlAxes(
	configurator configure.Configurator,
	res idResolver,
	limits []domain.LimitSpotFundsPnlBounds,
) ([]domain.AccountBlock, error) {
	for i, limit := range limits {
		if limit.Axis.Policy() == "" {
			return nil, fmt.Errorf(
				"engine: stored Spot Funds P&L bound %d (scope %q, account %q, group %q) has unknown axis %q",
				i, limit.Scope, limit.Account, limit.AccountGroup, limit.Axis,
			)
		}
	}
	var blocks []domain.AccountBlock
	for _, axis := range domain.SpotFundsPnlAxes {
		if !slices.ContainsFunc(
			limits,
			func(limit domain.LimitSpotFundsPnlBounds) bool { return limit.Axis == axis },
		) {
			continue
		}
		configuration, err := configureSpotFundsPnlBounds(configurator, res, axis, limits)
		if err != nil {
			return nil, domain.Internal(err)
		}
		blocks = append(blocks, configuration.AccountBlocks...)
	}
	return blocks, nil
}

// applyBlocks blocks every blocked account in accounts on the engine with its
// persisted cause, addressing each by its stored engine account id.
func applyBlocks(eng *openpit.Engine, accounts []domain.Account) error {
	handle := eng.Accounts()
	for _, account := range accounts {
		if !account.Blocked {
			continue
		}
		accountID, err := engineAccountID(account.EngineAccountID, account.Code)
		if err != nil {
			return fmt.Errorf("engine: block account %q: %w", account.Code, err)
		}
		if account.BlockCode == "" {
			handle.Block(accountID, account.BlockReason)
			continue
		}
		cause, err := accountBlockCauseFrom(domain.AccountBlock{
			Account: account.Code,
			Policy:  account.BlockPolicy,
			Code:    account.BlockCode,
			Reason:  account.BlockReason,
			Details: account.BlockDetails,
		})
		if err != nil {
			return fmt.Errorf(
				"engine: block account %q with persisted code %q: %w",
				account.Code, account.BlockCode, err,
			)
		}
		if err := handle.BlockWithCause(accountID, cause); err != nil {
			return fmt.Errorf(
				"engine: block account %q with persisted code %q: %w",
				account.Code, account.BlockCode, err,
			)
		}
	}
	return nil
}

// hydrateGroups registers each account that carries a non-empty GroupCode into
// its group on the engine, one RegisterGroup call per group, addressing accounts
// and groups by their stored engine ids. RegisterGroup is all-or-nothing; a
// register error signals corruption of our own persisted membership and aborts
// startup. The group's engine id is resolved through res, which carries every
// snapshot group's stored engine group id.
func hydrateGroups(eng *openpit.Engine, accounts []domain.Account, res idResolver) error {
	byGroup := make(map[string][]param.AccountID)
	order := make([]string, 0)
	for _, account := range accounts {
		if account.GroupCode == "" {
			continue
		}
		id, err := engineAccountID(account.EngineAccountID, account.Code)
		if err != nil {
			return fmt.Errorf("engine: hydrate group account %q: %w", account.Code, err)
		}
		if _, seen := byGroup[account.GroupCode]; !seen {
			order = append(order, account.GroupCode)
		}
		byGroup[account.GroupCode] = append(byGroup[account.GroupCode], id)
	}

	handle := eng.Accounts()
	for _, groupCode := range order {
		group, err := res.group(groupCode)
		if err != nil {
			return domain.Internal(err)
		}
		if err := handle.RegisterGroup(byGroup[groupCode], group); err != nil {
			return fmt.Errorf("engine: register group %q: %w", groupCode, err)
		}
	}
	return nil
}

// blockGroups blocks every blocked group in groups on the engine with its
// persisted reason, addressing each by its stored engine group id.
func blockGroups(eng *openpit.Engine, groups []domain.AccountGroup) error {
	handle := eng.Accounts()
	for _, group := range groups {
		if group.Code == "" {
			if group.Blocked {
				return fmt.Errorf("engine: block default group: %w", domain.ErrReservedGroup)
			}
			continue
		}
		if !group.Blocked {
			continue
		}
		id, err := engineGroupID(group.EngineGroupID, group.Code)
		if err != nil {
			return err
		}
		if err := handle.BlockGroup(id, group.BlockReason); err != nil {
			return groupBlockError("block group", group.Code, err)
		}
	}
	return nil
}

func groupBlockError(op, _ string, err error) error {
	var blockErr *reject.AccountBlockError
	if errors.As(err, &blockErr) &&
		blockErr.Kind == reject.AccountBlockErrorKindReservedGroup {
		return fmt.Errorf(
			"engine: %s: %w: %w", op, err, domain.ErrReservedGroup,
		)
	}
	return fmt.Errorf("engine: %s: %w", op, err)
}

func hydrateCurrencies(
	eng *openpit.Engine,
	accounts []domain.Account,
	groups []domain.AccountGroup,
	res idResolver,
) error {
	return applyCurrencies(eng.Accounts(), accounts, groups, res)
}

type currencyAccounts interface {
	SetGroupCurrency(param.AccountGroupID, param.Asset) error
	SetCurrency(param.AccountID, param.Asset) error
}

func applyCurrencies(
	handle currencyAccounts,
	accounts []domain.Account,
	groups []domain.AccountGroup,
	res idResolver,
) error {
	for _, group := range groups {
		if group.Currency == "" {
			continue
		}
		groupID, err := res.group(group.Code)
		if err != nil {
			return domain.Internal(err)
		}
		asset, err := res.asset(group.Currency)
		if err != nil {
			return fmt.Errorf("engine: group %q currency %q: %w", group.Code, group.Currency, domain.Internal(err))
		}
		if err := handle.SetGroupCurrency(groupID, asset); err != nil {
			return fmt.Errorf("engine: set group %q currency: %w", group.Code, err)
		}
	}
	for _, account := range accounts {
		if account.Currency == "" {
			continue
		}
		accountID, err := res.account(account.Code)
		if err != nil {
			return domain.Internal(err)
		}
		asset, err := res.asset(account.Currency)
		if err != nil {
			return fmt.Errorf(
				"engine: account %q currency %q: %w",
				account.Code,
				account.Currency,
				domain.Internal(err),
			)
		}
		if err := handle.SetCurrency(accountID, asset); err != nil {
			return fmt.Errorf("engine: set account %q currency: %w", account.Code, err)
		}
	}
	return nil
}

// seedBalances restores stored balances. A rejection or error indicates
// corrupt stored values and aborts startup.
func seedBalances(eng *openpit.Engine, balances []domain.Balance, res idResolver) error {
	for _, balance := range balances {
		if err := seedBalance(eng, balance, res); err != nil {
			return fmt.Errorf("engine: seed balance %s/%s: %w", balance.Account, balance.Asset, domain.Internal(err))
		}
	}
	return nil
}

func seedBalance(eng *openpit.Engine, balance domain.Balance, res idResolver) error {
	account, err := res.account(balance.Account)
	if err != nil {
		return err
	}
	if err := domain.ValidateShortProceeds(balance.ShortProceeds); err != nil {
		return err
	}
	reqs := balanceSeedRequests(balance)
	adjustments, err := accountAdjustmentModels(reqs, res)
	if err != nil {
		return err
	}
	batch, err := eng.ApplyAccountAdjustment(account, adjustments)
	if err != nil {
		return err
	}
	if rej, ok := batch.BatchError.Get(); ok {
		return seedRejectReason(rej, reqs, res)
	}
	return verifySeedOutcomes(balance, reqs, batch.Outcomes, res)
}

func verifySeedOutcomes(
	balance domain.Balance,
	reqs []domain.AdjustmentRequest,
	outcomes []accountadjustment.Outcome,
	res idResolver,
) error {
	results, err := adjustmentOutcomes(reqs, outcomes, nil, res)
	if err != nil {
		return err
	}
	expected := make(map[string]domain.ShortProceeds, len(balance.ShortProceeds))
	for _, item := range balance.ShortProceeds {
		expected[item.Currency] = item
	}
	equal := func(left, right string) (bool, error) {
		if left == "" || right == "" {
			return left == right, nil
		}
		a, err := domain.ParseEngineDecimal(left)
		if err != nil {
			return false, err
		}
		b, err := domain.ParseEngineDecimal(right)
		if err != nil {
			return false, err
		}
		return a.Equal(b), nil
	}
	var average string
	for i, result := range results {
		if reqs[i].Asset != balance.Asset {
			return fmt.Errorf("seed returned asset %q, want %q", reqs[i].Asset, balance.Asset)
		}
		accepted := result.Accepted
		if accepted == nil {
			continue
		}
		if reqs[i].ReportsAverage() {
			average = accepted.AverageEntryPrice
		}
		for _, proceeds := range accepted.ShortProceeds {
			want, exists := expected[proceeds.Currency]
			same, err := equal(want.Amount, proceeds.Absolute)
			if err != nil {
				return err
			}
			if !exists || !same {
				return fmt.Errorf("unexpected short proceeds in %q: %s", proceeds.Currency, proceeds.Absolute)
			}
			if proceeds.Currency != balance.AccountCurrency {
				same, err = equal(want.CostBasis, proceeds.CostBasis)
				if err != nil {
					return err
				}
				if !same {
					return fmt.Errorf("unexpected short proceeds cost in %q: %q, want %q", proceeds.Currency, proceeds.CostBasis, want.CostBasis)
				}
			}
			delete(expected, proceeds.Currency)
		}
	}
	for currency := range expected {
		return fmt.Errorf("missing seeded short proceeds in %q", currency)
	}
	if balance.AverageEntryPrice != "" {
		owned, err := domain.AddDecimals(balance.Available, balance.Held)
		if err != nil {
			return err
		}
		if owned != "0" {
			same, err := equal(balance.AverageEntryPrice, average)
			if err != nil {
				return err
			}
			if !same {
				return fmt.Errorf("unexpected seeded average %q, want %q", average, balance.AverageEntryPrice)
			}
		}
	}
	return nil
}

type spotFundsAccountPnlSeed struct {
	code    domain.AccountID
	account param.AccountID
	state   model.PnlState
}

func spotFundsAccountPnlSeeds(
	accounts []domain.Account,
	res idResolver,
) ([]spotFundsAccountPnlSeed, error) {
	seeds := make([]spotFundsAccountPnlSeed, 0)
	for _, account := range accounts {
		if account.Pnl == "" && account.PnlHaltReason == "" {
			continue
		}
		accountID, err := res.account(account.Code)
		if err != nil {
			return nil, fmt.Errorf(
				"engine: seed account pnl account %q: %w", account.Code, domain.Internal(err))
		}
		state, err := pnlStateFrom(account.Pnl, account.PnlHaltReason)
		if err != nil {
			return nil, fmt.Errorf("engine: seed account pnl %q: %w", account.Code, domain.Internal(err))
		}
		seeds = append(seeds, spotFundsAccountPnlSeed{
			code:    account.Code,
			account: accountID,
			state:   state,
		})
	}
	return seeds, nil
}

// seedSpotFundsAccountPnls applies one authoritative persisted P&L state per
// account.
func seedSpotFundsAccountPnls(
	async *asyncengine.AsyncEngine,
	accounts []domain.Account,
	res idResolver,
) ([]domain.AccountBlock, error) {
	if async == nil {
		return nil, fmt.Errorf("engine: seed account pnl without async dispatcher")
	}
	seeds, err := spotFundsAccountPnlSeeds(accounts, res)
	if err != nil {
		return nil, err
	}
	var blocks []domain.AccountBlock
	for _, seed := range seeds {
		configuration, err := fwengine.SetSpotFundsAccountPnl(
			context.Background(),
			async,
			seed.account,
			asyncengine.SpotFundsAccountPnlAssignment{
				PolicyName: policies.SpotFundsPolicyName,
				State:      seed.state,
			},
		)
		if err != nil {
			return nil, fmt.Errorf(
				"engine: seed spot funds account pnl: %w", err,
			)
		}
		seedBlocks, err := policyConfigurationBlocksFrom(
			configuration.AccountBlocks,
			seed.code,
			domain.PolicySpotFundsPnlBoundsKillSwitch,
			res,
		)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, seedBlocks...)
	}
	return blocks, nil
}

func balanceSeedRequests(balance domain.Balance) []domain.AdjustmentRequest {
	absField := func(v string) *domain.AdjustmentAmount {
		if v == "" {
			return nil
		}
		return &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: v}
	}
	req := domain.AdjustmentRequest{
		Asset:                 balance.Asset,
		AverageEntryPrice:     balance.AverageEntryPrice,
		RealizedPnl:           balance.RealizedPnl,
		RealizedPnlHaltReason: balance.RealizedPnlHaltReason,
		Balance:               absField(balance.Available),
		Held:                  absField(balance.Held),
		Incoming:              absField(balance.Incoming),
	}
	reqs := []domain.AdjustmentRequest{req}
	for i, item := range balance.ShortProceeds {
		if i > 0 {
			reqs = append(reqs, domain.AdjustmentRequest{Asset: balance.Asset})
		}
		reqs[i].ShortProceeds = &domain.ShortProceedsAdjustment{
			Currency:  item.Currency,
			CostBasis: item.CostBasis,
			Amount:    domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: item.Amount},
		}
	}
	return domain.RestoreHaltedAverages(reqs)
}

// CheckBalanceSeed synchronously seeds an isolated OpenPit instance inside
// the restore transaction. It uses only these values, never the store or a
// running engine. SQLite holds its single connection. Balance writes and
// status changes require this check. Only an SDK refusal is a validation
// error. Missing capability and execution failures are internal.
// A direct online restore that changes active short-sale proceeds, or clears
// the average price or P&L halt of an open position and leaves neither, also
// requires the check for every remaining active balance, even untouched
// ones. Status changes require the check even for an empty set.
func CheckBalanceSeed(balances []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
	res, err := newIDResolver(accounts, nil, assets)
	if err != nil {
		return domain.Internal(err)
	}
	// Adjustments and short proceeds do not consult the funds limit mode.
	snap := fwengine.Snapshot{SpotFundsLimitMode: domain.SpotFundsLimitModeEnforce}
	eng, service, _, _, _, err := buildEngine(snap, res, nil)
	if err != nil {
		return domain.Internal(err)
	}
	defer service.Close()
	defer eng.Stop()
	for _, b := range balances {
		if err := seedBalance(eng, b, res); err != nil {
			return fmt.Errorf("engine: seed balance %q/%q: %w", b.Account, b.Asset, classifySeedError(err))
		}
	}
	return nil
}

func classifySeedError(err error) error {
	var refusal *seedRefusal
	if errors.As(err, &refusal) {
		return fmt.Errorf("%w: %w", refusal, domain.ErrInvalid)
	}
	return domain.Internal(err)
}

type seedRefusal struct {
	rejected domain.AdjustmentOutcomeRejected
	currency string
}

func seedOperation(index int, currency string) string {
	operation := fmt.Sprintf("adjustment %d", index)
	if currency != "" {
		operation += fmt.Sprintf(" (%s)", currency)
	}
	return operation
}

func (e *seedRefusal) Error() string {
	r := e.rejected
	return fmt.Sprintf("%s rejected: %s %s %s", seedOperation(r.FailedAdjustmentIndex, e.currency), r.Code, r.Reason, r.Details)
}

func seedRejectReason(batch reject.AccountAdjustmentBatchError, reqs []domain.AdjustmentRequest, res idResolver) error {
	i := batch.FailedAdjustmentIndex
	if i < 0 || i >= len(reqs) {
		return fmt.Errorf("invalid rejected adjustment index %d", i)
	}
	var currency string
	if proceeds := reqs[i].ShortProceeds; proceeds != nil {
		currency = proceeds.Currency
	}
	rejected, err := outcomeRejectedFrom(batch, res)
	if err != nil {
		return fmt.Errorf("%s rejected: %w", seedOperation(i, currency), err)
	}
	return &seedRefusal{rejected: rejected, currency: currency}
}
