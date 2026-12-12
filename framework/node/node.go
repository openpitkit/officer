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

// Package node defines the seam between the Pit Officer control plane and an
// execution target. A node bundles one engine and its backing store and is
// bound to exactly one realm at construction; the control plane serves a realm
// through its one node.
//
// Identity at this seam follows the store: accounts and groups are addressed by
// their public code, machine records (orders, order events) by their opaque
// external id.
package node

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/store"
)

// MutationKey is an opaque, nonempty string supplied by the caller for one
// logical mutation. Retain it when retransmitting that operation. Use a fresh
// key for a distinct operation, even if its arguments happen to be identical.
type MutationKey string

// NewMutationKey creates a fresh key for a caller starting a mutation.
func NewMutationKey() MutationKey {
	return MutationKey(rand.Text())
}

// Health reports the observable condition of a node: the status of its engine
// and of its store, aggregated for the dashboard and health checks.
type Health struct {
	// Engine is the health of the node's engine.
	Engine engine.Health
	// Store is the health of the node's store.
	Store store.StoreHealth
}

// AccountLimits bundles the typed barrier sets returned by the account-
// addressed limit reads. Each slice holds the barriers of one policy; an empty
// slice means the policy carries no matching barrier. It is the read-side
// counterpart of the typed Put* mutators on the Node surface.
type AccountLimits struct {
	// DuplicateOrders is the realm-wide submission guard.
	DuplicateOrders domain.DuplicateOrderLimit
	// RateLimits are the matching rate-limit barriers.
	RateLimits []domain.LimitRate
	// OrderSizeLimits are the matching order-size barriers.
	OrderSizeLimits []domain.LimitOrderSize
	// PositionLimits are the matching per-account, per-asset position ceilings.
	PositionLimits []domain.LimitPosition
	// SpotFundsPnlBoundsLimits are the matching SpotFunds self-computed
	// P&L-bounds barriers.
	SpotFundsPnlBoundsLimits []domain.LimitSpotFundsPnlBounds
	// SpotFundsLimitModes is the stored row of the Officer-level Spot Funds
	// limit-mode meta-policy, none while no mode is stored. The row is
	// global, so a list narrowed to an account never carries it.
	SpotFundsLimitModes []domain.LimitSpotFundsLimitMode
}

// LimitTarget is the delete request's shape; barrier identity is derived only
// through Key. The node reads Policy to refuse permanent-policy deletion, and
// the backend resolves Account before calling the node.
type LimitTarget struct {
	// Policy is the policy the barrier belongs to (e.g. domain.PolicyRateLimit).
	Policy string
	// Mode identifies a barrier of every policy for which domain.LimitPolicyHasMode is true.
	Mode domain.RuleMode
	// Scope is the axis combination the barrier applies to.
	Scope domain.LimitScope
	// Account is the account axis; empty unless Scope carries it.
	Account domain.AccountID
	// AccountGroup is the account-group axis; empty unless Scope carries it.
	AccountGroup string
	// Asset is the asset axis; empty unless Scope carries it.
	Asset string
}

// Key is the only way a target becomes a barrier identity.
func (t LimitTarget) Key() (domain.LimitKey, error) {
	return domain.NewLimitKey(
		t.Policy, t.Mode, t.Scope, t.Account, t.AccountGroup, t.Asset,
	)
}

// AccountStatusChange carries the requested state. Like restore, the host
// supplies the fee lookup locally, only for potential fee recipients.
type AccountStatusChange struct {
	Archived                          bool
	TradingProviderRequiresFeeAccount func(string) (bool, error) `json:"-"`
}

// Node is the execution target of one realm: an engine plus that realm's
// store.
//
// Every mutating method takes a MutationKey immediately after its context.
// On a transport retry with the same key and arguments, a remote node must
// return the original result without applying the mutation again. Reusing the
// key with different arguments or a different method is a conflict. The
// in-process implementation accepts the key and executes the command directly.
//
// The command methods below are the node's operations; the local node runs
// them in-process against its engine and the bound realm store. Every mutation
// follows one protocol (see localNode): the store is the source of truth and is
// written first, the engine is applied from persisted state, the store is
// reverted on engine failure, and an audit row is appended last. Administrative
// resets/restores and transitions the SDK cannot express online rebuild the
// engine and reject new mutating requests while the rebuild is in progress.
// When a mutation returns an account, group or limit, the row is the one
// stored by that command, captured before releasing its write lock.
type Node interface {
	// Health returns the current aggregate health of the node's engine and
	// store.
	Health(ctx context.Context) (Health, error)

	// EngineVersion returns the version string of the node's current engine.
	EngineVersion() string

	// Realm returns the realm the node is bound to. The control plane binds its
	// realm-scoped services to the same realm.
	Realm() domain.RealmID

	// ListAccounts returns every persisted account owned by this node.
	ListAccounts(ctx context.Context) ([]domain.Account, error)

	// ListAccountRows returns persisted accounts matching filter, with
	// list-only aggregate counts and total count before paging.
	ListAccountRows(
		ctx context.Context, filter store.AccountListFilter,
	) (store.AccountListPage, error)

	// ExportBackup returns a portable archive for the node's persisted state and
	// audits the action.
	ExportBackup(
		ctx context.Context, mutationKey MutationKey,
		scope backup.Scope,
		caller domain.Caller,
	) (backup.Archive, error)

	// RestoreBackup imports a portable archive and rehydrates the live engine
	// from the restored state. The returned sink belongs to the new engine when
	// market-data runtime needs to reconnect after restore.
	RestoreBackup(
		ctx context.Context, mutationKey MutationKey,
		archive backup.Archive,
		opts backup.RestoreOptions,
		caller domain.Caller,
	) (backup.RestoreSummary, marketdata.Sink, error)

	// ResetDatabase recreates the store from scratch, closes the current engine's
	// market-data service, rebuilds the live engine with a fresh service, and
	// audits the reset in the new database. The returned sink belongs to that new
	// service. Callers must stop every quote publisher for the duration.
	ResetDatabase(
		ctx context.Context, mutationKey MutationKey,
		caller domain.Caller,
	) (marketdata.Sink, error)

	// CurrentMarketDataSink returns the current engine's quote sink and resolver.
	// Ordinary rebuilds replace the engine-specific adapter but preserve its
	// service; a database reset replaces both. The market-data runtime must resolve
	// the current adapter rather than caching an older one.
	CurrentMarketDataSink() marketdata.Sink

	// ListAssets returns every persisted asset.
	ListAssets(ctx context.Context) ([]domain.Asset, error)

	// ListAssetRows returns persisted assets matching filter, with total count
	// before paging.
	ListAssetRows(
		ctx context.Context, filter store.AssetListFilter,
	) (store.AssetListPage, error)

	// CreateAsset persists a new asset and audits the action.
	CreateAsset(
		ctx context.Context, mutationKey MutationKey,
		asset domain.Asset, caller domain.Caller,
	) (domain.Asset, error)

	// UpdateAsset replaces the asset's public code and mutable fields and audits
	// the action. A code rename rebuilds the live engine from the renamed store
	// snapshot and can report ErrEngineRestarting while another rebuild is in
	// progress.
	UpdateAsset(
		ctx context.Context, mutationKey MutationKey, oldCode string, asset domain.Asset, caller domain.Caller,
	) (domain.Asset, error)

	// DeleteAsset removes the asset, cascading dependents when force is set, and
	// audits the action.
	DeleteAsset(
		ctx context.Context, mutationKey MutationKey,
		code string, force bool, caller domain.Caller,
	) error

	// ListAssetClasses returns every persisted asset class.
	ListAssetClasses(ctx context.Context) ([]domain.AssetClass, error)

	// ListAssetClassRows returns persisted asset classes matching filter, with the
	// aggregate asset count and total count before paging.
	ListAssetClassRows(
		ctx context.Context, filter store.AssetClassListFilter,
	) (store.AssetClassListPage, error)

	// CreateAssetClass persists a new asset class and audits the action.
	CreateAssetClass(
		ctx context.Context, mutationKey MutationKey, class domain.AssetClass, caller domain.Caller,
	) (domain.AssetClass, error)

	// UpdateAssetClass replaces the class's public code, title and notes,
	// cascading the asset link on a code rename, and audits the action.
	UpdateAssetClass(
		ctx context.Context, mutationKey MutationKey,
		oldCode string, class domain.AssetClass, caller domain.Caller,
	) (domain.AssetClass, error)

	// DeleteAssetClass removes the class, clearing the asset link when force is
	// set, and audits the action.
	DeleteAssetClass(
		ctx context.Context, mutationKey MutationKey,
		code string, force bool, caller domain.Caller,
	) error

	// CreateAccount persists a new account and audits the action. The account
	// carries its public code and optional title; caller carries the attribution
	// stamped on the audit.
	// It returns the stored account with its engine account id populated.
	CreateAccount(
		ctx context.Context, mutationKey MutationKey,
		account domain.Account, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.Account, error)

	// SetAccountArchived takes an account out of service or returns it to
	// service. A replacement market data sink accompanies an engine swap.
	SetAccountArchived(ctx context.Context, mutationKey MutationKey, code domain.AccountID, change AccountStatusChange, caller domain.Caller) (domain.Account, marketdata.Sink, error)

	// SetAccountBlocked persists and audits the block or unblock and applies
	// it to the engine for active accounts. Archived accounts use only the store.
	// missing decides whether an unknown account is registered first or
	// reported as domain.ErrAccountMissing.
	SetAccountBlocked(
		ctx context.Context, mutationKey MutationKey, account domain.AccountID, blocked bool, reason string,
		missing domain.MissingAccountPolicy, caller domain.Caller,
	) (domain.Account, error)

	// SetAccountGroup sets or clears the account's group membership in the store
	// and engine (unregistering from the old group and registering into the new),
	// then audits the action. An empty groupCode clears membership. missing
	// follows SetAccountBlocked.
	SetAccountGroup(
		ctx context.Context, mutationKey MutationKey, account domain.AccountID, groupCode string,
		missing domain.MissingAccountPolicy, caller domain.Caller,
	) (domain.Account, error)

	// SetAccountCurrency sets or clears the account-level realized P&L currency.
	// A change of the effective currency resets the account's realized P&L.
	SetAccountCurrency(
		ctx context.Context, mutationKey MutationKey, account domain.AccountID, currency string,
		caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.Account, error)

	// SetAccountNotes replaces the account's free-form notes in the store and
	// audits the action. Notes never reach the engine.
	SetAccountNotes(
		ctx context.Context, mutationKey MutationKey, account domain.AccountID, notes string,
		caller domain.Caller,
	) (domain.Account, error)

	// UpdateAccount replaces the account's public code and display title in the
	// store, publishes the alias change to the live resolver, and audits the action.
	UpdateAccount(
		ctx context.Context, mutationKey MutationKey,
		oldCode domain.AccountID,
		account domain.Account,
		caller domain.Caller,
	) (domain.Account, error)

	// DeleteAccount removes the account and audits the action. Destructive
	// cascades require force.
	DeleteAccount(
		ctx context.Context, mutationKey MutationKey, code domain.AccountID, force bool, caller domain.Caller,
	) error

	// GetAccountState returns the account row and the barriers whose scope has
	// the account axis and matches the account.
	// It also returns the realm-wide duplicate order limit.
	GetAccountState(
		ctx context.Context, code domain.AccountID,
	) (domain.Account, AccountLimits, error)

	// ListLimits always includes the realm-wide duplicate order limit.
	// It returns the barriers that reference the account, or all
	// barriers when account is empty.
	ListLimits(ctx context.Context, account domain.AccountID) (AccountLimits, error)

	// ListPolicyRows returns the node's typed barriers flattened into one sorted,
	// paged policy list, with the total matching count before paging.
	ListPolicyRows(
		ctx context.Context, filter store.PolicyListFilter,
	) (store.PolicyListPage, error)

	// Each limit write returns the stored barrier under the policy gate.
	// PutRateLimit writes the whole rate-limit barrier with the given intent,
	// rejecting Add on an existing key with domain.ErrLimitExists and Change on
	// a missing key with domain.ErrNotFound. Invalid intents return
	// domain.ErrInvalid.
	// It reconfigures the live rate-limit policy from the persisted full barrier
	// set, audits the action, and returns a replacement market-data sink only
	// when the engine was rebuilt. When the barrier's scope carries an account
	// axis, missing decides whether an account that does not exist yet is
	// registered first or reported as domain.ErrAccountMissing; a created account
	// is published at once, so the barrier is live from this call.
	PutRateLimit(
		ctx context.Context, mutationKey MutationKey, limit domain.LimitRate, write domain.LimitWrite,
		missing domain.MissingAccountPolicy, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitRate, marketdata.Sink, error)

	// PutOrderSizeLimit writes the order-size barrier with the given intent and
	// reconfigures the live policy, including PutRateLimit's handling of missing.
	// Intent errors follow PutRateLimit.
	PutOrderSizeLimit(
		ctx context.Context, mutationKey MutationKey, limit domain.LimitOrderSize, write domain.LimitWrite,
		missing domain.MissingAccountPolicy, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitOrderSize, marketdata.Sink, error)

	// PutPositionLimit writes the whole position barrier, both ceilings, with
	// the given intent and reconfigures the live SpotFunds policy from every
	// persisted barrier, then audits the action.
	// Intent errors follow PutRateLimit. A tighten-only caller is refused with
	// domain.ErrLoosening a barrier looser than the stored one, or than none
	// (domain.LimitPosition.NoLooserThan).
	// missing follows PutRateLimit. A replacement market-data sink is returned
	// only when the engine was rebuilt.
	PutPositionLimit(
		ctx context.Context, mutationKey MutationKey, limit domain.LimitPosition, write domain.LimitWrite,
		missing domain.MissingAccountPolicy, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitPosition, marketdata.Sink, error)

	// PutSpotFundsPnlBoundsLimit writes the whole SpotFunds self-computed
	// P&L-bounds barrier with the given intent, then reconfigures the live policy.
	// Intent errors follow PutRateLimit.
	// missing follows PutRateLimit; only the account scope carries an account axis.
	PutSpotFundsPnlBoundsLimit(
		ctx context.Context, mutationKey MutationKey,
		limit domain.LimitSpotFundsPnlBounds,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy,
		caller domain.Caller,
	) (domain.LimitSpotFundsPnlBounds, marketdata.Sink, error)

	// SpotFundsLimitMode reads the effective global mode and accounts without
	// currency affected by P&L bounds from the store, without changing the engine
	// or filtering account visibility.
	SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error)

	// SetSpotFundsLimitMode persists the global mode of the Spot Funds
	// limit-mode meta-policy (domain.PolicySpotFundsLimitMode), applies it to
	// the live engine, and audits it as a set_limit. A tighten-only caller
	// cannot switch to a less strict mode. Enforce is stricter than either
	// review mode, and both review modes are stricter than TrackOnly.
	SetSpotFundsLimitMode(
		ctx context.Context, mutationKey MutationKey, mode domain.SpotFundsLimitMode, caller domain.Caller,
	) (domain.LimitSpotFundsLimitMode, error)

	// DeleteLimit removes the addressed barrier from the store, reconfigures the
	// named policy from the persisted full barrier set, audits the action, and
	// returns a replacement market-data sink only when the engine was rebuilt.
	// An archived account's barrier is removed and audited only in the store.
	// A tighten-only caller is refused: it may not remove any barrier.
	// The permanent Spot Funds limit-mode policy cannot be deleted.
	DeleteLimit(
		ctx context.Context, mutationKey MutationKey, target LimitTarget, caller domain.Caller,
	) (marketdata.Sink, error)

	// CreateGroup persists a new account group (store-only; membership lives on
	// accounts) and audits the action. It returns the stored group with its
	// engine group id populated.
	CreateGroup(
		ctx context.Context, mutationKey MutationKey, group domain.AccountGroup, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.AccountGroup, error)

	// ListGroups returns every persisted group.
	ListGroups(ctx context.Context) ([]domain.AccountGroup, error)

	// ListGroupRows returns persisted groups matching filter, with list-only
	// aggregate counts and total count before paging.
	ListGroupRows(
		ctx context.Context, filter store.GroupListFilter,
	) (store.GroupListPage, error)

	// GetGroup returns the group and its member accounts. The bool is false when
	// no such group exists.
	GetGroup(
		ctx context.Context, code string,
	) (domain.AccountGroup, []domain.Account, bool, error)

	// SetGroupNotes replaces a group's notes in the store and audits the action.
	SetGroupNotes(
		ctx context.Context, mutationKey MutationKey,
		code, notes string, caller domain.Caller,
	) (domain.AccountGroup, error)

	// SetGroupCurrency sets or clears a group-level realized P&L currency. It
	// resets the realized P&L of the members whose effective currency changes.
	SetGroupCurrency(
		ctx context.Context, mutationKey MutationKey,
		code, currency string, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) (domain.AccountGroup, error)

	// SetDefaultGroupCurrency sets or clears the reserved default group currency.
	// It resets the realized P&L of the accounts whose effective currency changes.
	SetDefaultGroupCurrency(
		ctx context.Context, mutationKey MutationKey,
		currency string, caller domain.Caller, missingAsset domain.MissingAssetPolicy,
	) error

	// UpdateGroup replaces the group's public code and display title in the store,
	// publishes the alias change to the live resolver, and audits the action.
	UpdateGroup(
		ctx context.Context, mutationKey MutationKey,
		oldCode string,
		group domain.AccountGroup,
		caller domain.Caller,
	) (domain.AccountGroup, error)

	// SetGroupBlocked blocks or unblocks the group in the store and engine and
	// audits the action.
	SetGroupBlocked(
		ctx context.Context, mutationKey MutationKey,
		code string, blocked bool, reason string, caller domain.Caller,
	) (domain.AccountGroup, error)

	// DeleteGroup removes the group, detaches its member accounts, rebuilds the
	// live engine from the surviving rows, and audits the action. Destructive
	// group-owned cascades require force.
	DeleteGroup(
		ctx context.Context, mutationKey MutationKey, code string, force bool, caller domain.Caller,
	) error

	// ApplyAdjustment submits one spot-funds adjustment to the engine. If a
	// required balance is missing, even an accepted request returns
	// domain.ErrNoChange without recording or auditing the adjustment.
	// This still retains name registrations, their audits and any account
	// blocks reported by the engine.
	// Otherwise the store applies the accepted result in the transaction that
	// records and audits the adjustment. Unreported proceeds stay unchanged.
	// A zero absolute removes that currency. A rejection is recorded and
	// leaves balances unchanged. externalID is the caller-supplied id for the
	// adjustment record. The store preserves a non-zero id, rejects duplicates
	// with domain.ErrAlreadyExists and mints an id when zero is supplied.
	// missing decides whether an account that does not exist yet is
	// registered first or reported as domain.ErrAccountMissing. missingAsset
	// controls registration of the adjustment asset.
	// ShortProceeds requires a registered currency distinct from the asset.
	// Tighten-only callers cannot set it, even to its current amount.
	ApplyAdjustment(
		ctx context.Context, mutationKey MutationKey, account domain.AccountID, externalID domain.ExternalID,
		req domain.AdjustmentRequest, missing domain.MissingAccountPolicy,
		caller domain.Caller,
		missingAsset domain.MissingAssetPolicy,
	) (domain.AccountAdjustmentRecord, error)

	// SetBalanceRealizedPnl writes the operator-supplied realized P&L snapshot
	// for one per-(account, asset) balance row through the adjustment history
	// path. missing follows ApplyAdjustment.
	SetBalanceRealizedPnl(
		ctx context.Context, mutationKey MutationKey,
		account domain.AccountID, asset string, realizedPnl string,
		missing domain.MissingAccountPolicy, caller domain.Caller,
		missingAsset domain.MissingAssetPolicy,
	) (domain.Balance, error)

	// ListBalances returns the balance rows filtered by the non-empty account and
	// asset.
	ListBalances(
		ctx context.Context, account domain.AccountID, asset string,
	) ([]domain.Balance, error)

	// ListBalanceRows returns balance rows matching filter, with total count
	// before paging.
	ListBalanceRows(
		ctx context.Context, filter store.BalanceListFilter,
	) (store.BalanceListPage, error)

	// GetBalance returns the balance for (account, asset). The bool is false when
	// no row exists.
	GetBalance(
		ctx context.Context, account domain.AccountID, asset string,
	) (domain.Balance, bool, error)

	// ListAdjustments returns the most recent n adjustments for an account,
	// newest first; an empty source returns all sources.
	ListAdjustments(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.AccountAdjustmentRecord, error)

	// ListAdjustmentRows returns adjustments matching filter, with total count
	// before paging.
	ListAdjustmentRows(
		ctx context.Context, filter store.AdjustmentListFilter,
	) (store.AdjustmentListPage, error)

	// SubmitOrder records the order, runs the engine pre-trade, persists the
	// lifecycle events and final status, and audits the action. missing decides
	// whether the order's account, when it does not exist yet, is registered
	// first or reported as domain.ErrAccountMissing. A non-nil destination is
	// retained for a trading order waiting for review. The configured attestor
	// records the decision envelope in the same transaction as the event.
	SubmitOrder(
		ctx context.Context, mutationKey MutationKey, o domain.Order,
		missing domain.MissingAccountPolicy, caller domain.Caller,
		destination *domain.TradingDestination,
	) (OrderOutcome, error)

	// SubmitImmediate records the order, runs the engine pre-trade and, on accept,
	// commits and settles the fill in the same engine call at the order's own
	// price. It records filled on accept, rejected on reject, or pre_trade_review
	// with awaiting_review status and the engine reservation rolled back on review.
	// It returns the recorded order and the engine result, including Reviews for
	// review. An order without a price is refused with a validation error before
	// anything is written. missing follows SubmitOrder. It audits every pre-trade
	// decision, and on accept also the settled execution report and any engine
	// block the fill raised. The backend separately audits approval_issued.
	SubmitImmediate(
		ctx context.Context, mutationKey MutationKey, o domain.Order,
		missing domain.MissingAccountPolicy, caller domain.Caller,
		destination *domain.TradingDestination,
	) (OrderOutcome, engine.ImmediateResult, error)

	// ConfirmOrderReview re-runs pre-trade with the confirmed flag for a waiting
	// hold order. Accept commits the reservation and records accepted/committed
	// events; reject records its reasons and keeps the order waiting. Both audit
	// confirm_order_review. A repeated review verdict is an error with no write.
	// The node's configured attestor stamps the decision in the write transaction.
	// It returns the stored order and the engine decision.
	ConfirmOrderReview(
		ctx context.Context, mutationKey MutationKey, order domain.ExternalID, caller domain.Caller,
	) (OrderOutcome, engine.OrderResult, error)

	// ConfirmImmediateReview re-runs pre-trade for a waiting immediate order.
	// Accept commits and settles its fill with the same events and execution
	// report audit as immediate submit; reject records reasons and keeps it
	// waiting. Both audit confirm_order_review. Review is an error with no write.
	// The node's configured attestor stamps the decision in the write transaction.
	// It returns the stored order and the engine decision including settlement.
	ConfirmImmediateReview(
		ctx context.Context, mutationKey MutationKey, order domain.ExternalID, caller domain.Caller,
	) (OrderOutcome, engine.ImmediateResult, error)

	// ForceOrderReview commits a held waiting order without a pre-trade call
	// or engine operation. It preserves the hold and clears the review row.
	// A non-waiting or non-held review, a changed held flag, or a mode other
	// than hold returns domain.ErrConflict. Changed chain input returns an
	// internal error. A missing review row, empty lock or empty or zero
	// reserved quantity is an explicit error.
	// An account blocked by its own flag or its group returns domain.ErrConflict.
	// The result includes the accepted event when signing is configured.
	ForceOrderReview(
		ctx context.Context, mutationKey MutationKey, order domain.ExternalID, caller domain.Caller,
	) (OrderOutcome, engine.OrderResult, error)

	// ForceImmediateReview fills a held waiting order through one execution
	// report using its stored lock and quantity, without a pre-trade call.
	// It clears the review row. A non-waiting or non-held review, a changed
	// held flag, or a mode other than immediate returns domain.ErrConflict.
	// An account blocked by its own flag or its group returns domain.ErrConflict.
	// Changed chain input returns an internal error.
	// A missing review row, empty lock or empty or zero reserved quantity is
	// an explicit error. Once the report reaches the engine, every failure
	// is fatal and requires reconciliation.
	// The result includes the accepted event when signing is configured.
	ForceImmediateReview(
		ctx context.Context, mutationKey MutationKey, order domain.ExternalID, caller domain.Caller,
	) (OrderOutcome, engine.ImmediateResult, error)

	// CancelOrderReview closes a waiting order. Without a hold there is no
	// engine operation. A held review uses an engine cancel execution report
	// with the stored reserved quantity as remainder and the first-run lock
	// to release the hold. Both paths clear the review row, record cancelled
	// with zero leaves and audit cancel_order_review. Its outcome includes
	// the cancellation event when signing is configured.
	// It returns the stored cancelled order.
	CancelOrderReview(
		ctx context.Context, mutationKey MutationKey, order domain.ExternalID, caller domain.Caller,
	) (OrderOutcome, error)

	// ConfirmOrder adds one idempotent history event for an untouched workflow
	// order. It never changes engine state, balances, locks, leaves, or status.
	// Once any execution report has been recorded it returns
	// domain.ErrExecutionReportRequired.
	ConfirmOrder(
		ctx context.Context, mutationKey MutationKey, order domain.ExternalID, caller domain.Caller,
	) (OrderOutcome, error)

	// CancelOrder synthesizes a cancellation report for an untouched workflow
	// order using its stored lock. Caller leaves is optional and recorded when
	// supplied. Once any execution report has been recorded it returns
	// domain.ErrExecutionReportRequired.
	CancelOrder(
		ctx context.Context, mutationKey MutationKey,
		order domain.ExternalID,
		leavesQuantity, reason string,
		caller domain.Caller,
	) (OrderOutcome, engine.ExecutionReportResult, error)

	// ApplyExecutionReport serializes reports on the account pipeline, records the
	// resulting order state, and audits the action. Its outcome includes the
	// exact stamped report event when signing is configured.
	ApplyExecutionReport(
		ctx context.Context, mutationKey MutationKey, in domain.ExecutionReportInput, caller domain.Caller,
	) (ExecutionReportOutcome, error)

	// PersistEventAttestation stamps the signed attestation envelope onto the
	// order-history event addressed by its opaque external id. It is write-once:
	// the envelope is set only when the event carries none yet, so a retry never
	// clobbers the issued envelope. Signing is additive and runs after the event
	// is already durable, so this never mutates money or status.
	PersistEventAttestation(
		ctx context.Context, mutationKey MutationKey, eventID domain.ExternalID, att domain.EventAttestation,
	) error

	// GetOrder returns the order with its events (each carrying its 1:1 signed
	// attestation when issued) and trades, addressed by the order's opaque
	// external id.
	GetOrder(ctx context.Context, order domain.ExternalID) (domain.OrderDetail, error)

	// ListOrders returns the most recent n orders for an account, newest first;
	// an empty source returns all sources.
	ListOrders(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.Order, error)

	// ListOrderRows returns orders matching filter, with total count before
	// paging.
	ListOrderRows(
		ctx context.Context, filter store.OrderListFilter,
	) (store.OrderListPage, error)

	// ListAllOrders returns every order matching filters, newest first.
	ListAllOrders(
		ctx context.Context, account domain.AccountID, source domain.Source,
	) ([]domain.Order, error)

	// CountOrders returns the total number of orders recorded in the realm
	// within restriction, the mandatory account restriction of the order list.
	// The zero restriction counts every order.
	CountOrders(ctx context.Context, restriction domain.AccountRestriction) (int, error)

	// CountActiveOrders returns orders in the working lifecycle set within
	// restriction.
	CountActiveOrders(
		ctx context.Context, restriction domain.AccountRestriction,
	) (int, error)

	// CountOrdersSince returns the number of orders recorded in the realm whose
	// timestamp is at or after since, within restriction.
	CountOrdersSince(
		ctx context.Context, since time.Time, restriction domain.AccountRestriction,
	) (int, error)

	// ListOrderEvents returns all events for the identified order, oldest first,
	// addressed by the order's opaque external id.
	ListOrderEvents(ctx context.Context, order domain.ExternalID) ([]domain.OrderEvent, error)

	// ListTrades returns the most recent n trades for an account, newest first;
	// an empty source returns all sources.
	ListTrades(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.Trade, error)

	// ListAllTrades returns every trade matching filters, newest first.
	ListAllTrades(
		ctx context.Context, account domain.AccountID, source domain.Source,
	) ([]domain.Trade, error)

	// ListTradeRows returns trades matching filter, with total count before
	// paging.
	ListTradeRows(
		ctx context.Context, filter store.TradeListFilter,
	) (store.TradeListPage, error)

	// ListAudit returns the most recent n audit rows, newest first.
	ListAudit(ctx context.Context, n int) ([]domain.AuditRow, error)

	// ListAuditFiltered returns the most recent n audit rows matching the filter,
	// newest first. A zero-value filter matches all rows.
	ListAuditFiltered(
		ctx context.Context, filter domain.AuditFilter, n int,
	) ([]domain.AuditRow, error)

	// ListAuditRows returns audit rows matching filter, with total count before
	// paging.
	ListAuditRows(
		ctx context.Context, filter store.AuditListFilter,
	) (store.AuditListPage, error)

	// AppendAudit persists one audit row for a control-plane action that has no
	// node mutation of its own to carry the row; a node mutation appends its own
	// row. It stamps the entry's Actor and Source from caller.
	AppendAudit(
		ctx context.Context, mutationKey MutationKey,
		entry store.AuditEntry, caller domain.Caller,
	) error

	// ListMcpAccess returns the stored per-command MCP enable/disable overrides
	// keyed by command name. MCP access is a control-plane-wide setting with no
	// engine side-effect, so it is a store passthrough.
	ListMcpAccess(ctx context.Context) (map[string]bool, error)

	// SetMcpAccess upserts the enabled state for one MCP command. The command is
	// validated against the catalogue by the backend before it reaches here.
	SetMcpAccess(
		ctx context.Context, mutationKey MutationKey,
		command string, enabled bool, caller domain.Caller,
	) error

	// Setting returns the stored value of one realm-wide setting; ok is false
	// when no such setting exists. It is a store passthrough with no engine
	// side-effect. An empty key is rejected with an error wrapping
	// domain.ErrInvalid.
	Setting(ctx context.Context, key string) (value string, ok bool, err error)

	// SetSetting upserts one realm-wide setting and audits the write. Like MCP
	// access it has no engine side-effect. The key is a code constant owned by
	// one consumer, never client input. An empty key, or a key reserved for its
	// owner's dedicated write path (domain.SettingKeyNoESign belongs to the
	// signing configuration; domain.SettingKeySpotFundsLimitMode belongs to
	// SetSpotFundsLimitMode and DeleteLimit), is rejected with an error wrapping
	// domain.ErrInvalid and nothing is written or audited.
	SetSetting(ctx context.Context, mutationKey MutationKey, key, value string, caller domain.Caller) error

	// ListMarketDataInstances returns all configured market-data source instances.
	ListMarketDataInstances(ctx context.Context) ([]domain.MarketDataInstance, error)

	// GetMarketDataInstance returns the configured instance identified by its
	// external id. The bool is false when no such instance exists.
	GetMarketDataInstance(
		ctx context.Context, id domain.ExternalID,
	) (domain.MarketDataInstance, bool, error)

	// CreateMarketDataInstance persists one market-data source instance and
	// audits the action. It returns the stored instance with its external id
	// populated. It has no engine side-effect.
	CreateMarketDataInstance(
		ctx context.Context, mutationKey MutationKey, instance domain.MarketDataInstance, caller domain.Caller,
	) (domain.MarketDataInstance, error)

	// SetMarketDataInstanceEnabled toggles one market-data source instance and
	// audits the action. It changes persisted config only; runtime refresh is a
	// separate concern.
	SetMarketDataInstanceEnabled(
		ctx context.Context, mutationKey MutationKey, id domain.ExternalID, enabled bool, caller domain.Caller,
	) error

	// UpdateMarketDataInstanceSettings replaces editable source settings and
	// audits the action. It changes persisted config only; runtime refresh is a
	// separate concern.
	UpdateMarketDataInstanceSettings(
		ctx context.Context, mutationKey MutationKey,
		id domain.ExternalID, label, credentials string, caller domain.Caller,
	) error

	// DeleteMarketDataInstance removes one market-data source instance and
	// audits the action.
	DeleteMarketDataInstance(
		ctx context.Context, mutationKey MutationKey, id domain.ExternalID, caller domain.Caller,
	) error

	// ListMarketDataInstruments returns every configured instrument of an
	// instance, addressed by the instance's external id.
	ListMarketDataInstruments(
		ctx context.Context, instance domain.ExternalID,
	) ([]domain.MarketDataInstrument, error)

	// UpsertMarketDataInstrument inserts or replaces one instrument mapping and
	// audits the action. missingAsset covers both base and quote.
	UpsertMarketDataInstrument(
		ctx context.Context, mutationKey MutationKey,
		instrument domain.MarketDataInstrument, caller domain.Caller,
		missingAsset domain.MissingAssetPolicy,
	) error

	// SetMarketDataInstrumentEnabled toggles one instrument mapping and audits
	// the action.
	SetMarketDataInstrumentEnabled(
		ctx context.Context, mutationKey MutationKey,
		instance domain.ExternalID, externalSymbol string, enabled bool, caller domain.Caller,
	) error

	// DeleteMarketDataInstrument removes one instrument mapping and audits the
	// action.
	DeleteMarketDataInstrument(
		ctx context.Context, mutationKey MutationKey,
		instance domain.ExternalID, externalSymbol string, caller domain.Caller,
	) error

	// CredentialsSealed reports whether credentials written now are sealed
	// under a master key.
	CredentialsSealed() bool

	// CreateTradingConnection persists one connection and returns its external id.
	// It audits the action after the store write succeeds.
	CreateTradingConnection(
		ctx context.Context, mutationKey MutationKey,
		connection domain.TradingConnection, caller domain.Caller,
	) (domain.TradingConnection, error)
	GetTestExecutionPolicy(context.Context, domain.ExternalID) (domain.TestExecutionPolicyState, error)
	ReplaceTestExecutionPolicy(
		context.Context, MutationKey,
		domain.ExternalID, domain.TestExecutionPolicy, domain.Caller,
	) (domain.TestExecutionPolicyState, error)

	// UpdateTradingConnectionSettings replaces label and credentials only.
	// It audits the action after the store write succeeds.
	UpdateTradingConnectionSettings(
		ctx context.Context, mutationKey MutationKey,
		id domain.ExternalID, label, credentials string, caller domain.Caller,
	) error

	// SetTradingConnectionEnabled toggles whether a connection permits new sends.
	// It audits the action after the store write succeeds.
	SetTradingConnectionEnabled(
		ctx context.Context, mutationKey MutationKey, id domain.ExternalID, enabled bool, caller domain.Caller,
	) error

	// UpsertTradingInstrument inserts or replaces one instrument mapping,
	// registering a missing base or quote only with consent. It audits the action after the store write succeeds.
	UpsertTradingInstrument(
		ctx context.Context, mutationKey MutationKey,
		instrument domain.TradingInstrument, caller domain.Caller,
		missingAsset domain.MissingAssetPolicy,
	) error

	// DeleteTradingConnection removes a connection, enabled or not, with no venue
	// orders and no order reviews.
	DeleteTradingConnection(
		ctx context.Context, mutationKey MutationKey,
		id domain.ExternalID, caller domain.Caller,
	) error

	// DeleteTradingInstrument removes one instrument mapping.
	// It audits the action after the store write succeeds.
	DeleteTradingInstrument(
		ctx context.Context, mutationKey MutationKey,
		connection domain.ExternalID, externalSymbol string, caller domain.Caller,
	) error

	// PutTradingAccess inserts or replaces the grant of a connection to one
	// subject, an account or an account group, and its optional bound venue
	// account. It audits the action after the store write succeeds, naming the
	// subject in the entry's Account or Group.
	// When requireFeeAccount is true and the connection has no fee account, a
	// group grant is refused with domain.ErrFeeAccountRequired, and so is an
	// account grant while the connection holds any grant but that account's
	// own; re-putting the same account remains allowed.
	PutTradingAccess(
		ctx context.Context, mutationKey MutationKey, access domain.TradingAccess, requireFeeAccount bool,
		caller domain.Caller,
	) error

	// SetTradingConnectionFeeAccount assigns unlinked fees to the given account.
	// Clearing is refused while the connection has a group grant or more than
	// one distinct Officer account can send through it.
	SetTradingConnectionFeeAccount(
		ctx context.Context, mutationKey MutationKey, connection domain.ExternalID, account domain.AccountID,
		caller domain.Caller,
	) error

	// RecordVenueFeeSkipped audits a fee that could not be applied.
	RecordVenueFeeSkipped(
		ctx context.Context, mutationKey MutationKey, connection domain.ExternalID, feeID, reason string,
		caller domain.Caller,
	) error

	// RemoveTradingAccess removes the grant of a connection to exactly one
	// subject, account or accountGroup with the other empty.
	// It audits the action after the store write succeeds.
	// When requireFeeAccount is true, the connection has no fee account and
	// caller is tighten-only, a revoke after which the connection's grants
	// would reach no account while before it they reached exactly one is
	// refused with domain.ErrLoosening, as the connection's venue fees would
	// then be skipped instead of debited.
	RemoveTradingAccess(
		ctx context.Context, mutationKey MutationKey, connection domain.ExternalID,
		account domain.AccountID, accountGroup string, requireFeeAccount bool,
		caller domain.Caller,
	) error

	// GetTradingConnection returns one connection. The bool is false when absent.
	GetTradingConnection(
		ctx context.Context, id domain.ExternalID,
	) (domain.TradingConnection, bool, error)

	// ListTradingConnections returns every connection ordered by external id.
	ListTradingConnections(
		ctx context.Context,
	) ([]domain.TradingConnection, error)

	// ListTradingInstruments returns a connection's mappings ordered by symbol.
	ListTradingInstruments(
		ctx context.Context, connection domain.ExternalID,
	) ([]domain.TradingInstrument, error)

	// ListTradingAccess returns an account's effective grants, one per
	// connection ordered by connection: its own grant, else its current
	// group's.
	ListTradingAccess(
		ctx context.Context, account domain.AccountID,
	) ([]domain.TradingAccess, error)

	// ListTradingAccessForConnection returns a connection's grants with each
	// granted account's current group: group grants first, then account
	// grants, each ordered by code.
	ListTradingAccessForConnection(
		ctx context.Context, connection domain.ExternalID,
	) ([]store.TradingAccessListRow, error)

	// GetVenueOrder returns the venue link for an order. The bool is false when
	// absent.
	GetVenueOrder(
		ctx context.Context, order domain.ExternalID,
	) (domain.VenueOrder, bool, error)

	// EarliestVenueOrderTime returns the connection's first venue-order time.
	// The bool is false when the connection has no links.
	EarliestVenueOrderTime(
		ctx context.Context, connection domain.ExternalID,
	) (time.Time, bool, error)

	// CheckOrder runs a non-mutating pre-trade dry-run for probe against the
	// engine, returning whether the order would pass plus the would-be lock or
	// block. It mutates nothing and writes no audit row.
	CheckOrder(
		ctx context.Context, probe domain.OrderProbe,
	) (domain.CheckResult, error)

	// Close shuts the node down: it stops the engine and closes the store.
	// After Close the node is no longer usable. Close is idempotent.
	Close() error
}

// AuditRefusal records a refused action through n.AppendAudit and returns
// refusal unchanged. It adds "refusal" = refusal.Error() to params and appends
// the row under a context that ignores the caller's cancellation. An append
// failure is returned as "audit refused <what> (<refusal>): <err>", wrapping
// the append error.
func AuditRefusal(
	ctx context.Context, n Node, caller domain.Caller, entry store.AuditEntry,
	code domain.AuditDetailCode, params domain.AuditDetailParams,
	refusal error, what string,
) error {
	params["refusal"] = refusal.Error()
	entry.Detail = domain.NewAuditDetail(code, params)
	if err := n.AppendAudit(context.WithoutCancel(ctx), NewMutationKey(), entry, caller); err != nil {
		return fmt.Errorf("audit refused %s (%v): %w", what, refusal, err)
	}
	return refusal
}
