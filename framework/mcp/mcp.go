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

// Package mcp provides the framework MCP registry and guard used by Pit Officer
// applications.
package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/segmentio/encoding/json"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/mcp/catalog"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
	httpx "go.openpit.dev/officer/framework/web/httpapi"
)

const serverName = "pit-officer"

// Source is the Pit Officer-facing seam the MCP surface reads from.
//
// The built-in tools report an error a Source method returns through the
// shared REST mapping, httpapi.DescribeErr: the same code and client-visible
// message as REST, with internal causes only in the server log. A Source
// therefore keeps secrets out of the text that mapping publishes. A host tool
// that returns a Source error itself publishes its text as is, so it maps the
// error through httpapi.DescribeErr first.
type Source interface {
	// Status returns the node's engine and store health.
	Status(ctx context.Context) (Status, error)
	// AccountFeatures reports the account surfaces the control plane offers
	// clients.
	AccountFeatures() backend.AccountFeatures
	// GetAccountState returns the account row and its account-scoped barriers.
	// Their scope must have the account axis and match the account.
	// It also returns the realm-wide duplicate order limit.
	GetAccountState(ctx context.Context, id domain.AccountID) (
		domain.Account, node.AccountLimits, error)
	// CreateAccount creates an account under its public code with its title and
	// currency and returns the stored row. A tighten-only caller (an agent) is
	// refused with domain.ErrLoosening.
	CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error)
	// UpdateAccount replaces the public code and title of the account oldID
	// names and returns the stored row. A tighten-only caller (an agent) is
	// refused a code change with domain.ErrLoosening for a blocked account, an
	// account in a blocked group or in a group carrying a group-scoped Spot
	// Funds P&L bound, and an account carrying a rate-limit, order-size, position
	// or Spot Funds P&L barrier of its own.
	UpdateAccount(
		ctx context.Context, oldID domain.AccountID, account domain.Account,
	) (domain.Account, error)
	// DeleteAccount removes an account. Without force an account with dependent
	// rows is refused; force deletes them with it, the account's venue-fee
	// adjustments included, so fees it received may be booked again to the
	// connection's current fee account on the next restart. A trading
	// connection's fee account is refused even with force. A tighten-only
	// caller (an agent) is refused with domain.ErrLoosening, with or without
	// force, for a blocked account, an account in a blocked group or in a group
	// carrying a group-scoped Spot Funds P&L bound, an account carrying a
	// rate-limit, order-size, position or Spot Funds P&L barrier of its own,
	// and any account while a rate-limit barrier is configured.
	DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error
	// SetAccountStatus changes administrative status. A tighten-only caller
	// cannot reactivate an account. Any rate limit also prevents that caller
	// from archiving an active account.
	SetAccountStatus(ctx context.Context, id domain.AccountID, status domain.AccountStatus) (domain.Account, error)
	// BlockAccount blocks an existing account. MCP cannot remove a block.
	BlockAccount(ctx context.Context, id domain.AccountID, reason string) (domain.Account, error)
	// SetAccountCurrency sets the account's own realized P&L currency, or
	// clears it when currency is empty. A change of the account's effective
	// currency while the account is not economically empty, or while a
	// currency-valued limit applies to it, is refused with a
	// domain.CurrencyChangeBlockedError. The change resets the account's realized
	// P&L, so an agent's is refused with domain.ErrLoosening while that P&L is
	// non-zero or halted.
	SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error)
	// ApplyAdjustment applies one adjustment to an account's balances of one
	// asset through the engine and returns the recorded adjustment: one the
	// engine rejects is recorded with its reason and is not an error. A
	// non-zero externalID is the record's handle, a zero one leaves it to the
	// store, and missing decides whether an account that does not exist yet
	// is registered or refused. missingAsset applies to the adjustment asset.
	// An adjustment the engine reports as changing
	// nothing is not recorded and returns domain.ErrNoChange. A tighten-only
	// caller (an agent) may only lower the balance, held or incoming of the
	// account's own currency, and is refused with domain.ErrLoosening an
	// adjustment of any other asset or of an account without a currency of its
	// own, one that raises a balance field it names - a delta above zero, or an
	// absolute above the field's current value - that names an average entry
	// price or a realized P&L other than the current one, or that carries a
	// realized P&L while the position's P&L calculation is halted, and the
	// registration of an account or an asset that does not exist yet.
	// A tighten-only caller sending a structurally valid shortProceeds object
	// gets domain.ErrLoosening, including a zero delta with costBasis.
	// A null field counts as absent.
	ApplyAdjustment(
		ctx context.Context,
		account domain.AccountID,
		externalID domain.ExternalID,
		req domain.AdjustmentRequest,
		missing domain.MissingAccountPolicy,
		missingAsset domain.MissingAssetPolicy,
	) (domain.AccountAdjustmentRecord, error)
	// CreateAsset creates an asset under its public code with its title and
	// asset class and returns the stored row.
	CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error)
	// UpdateAsset replaces the public code, title and asset class of the asset
	// oldCode names and returns the stored row. A tighten-only caller (an
	// agent) is refused a code change with domain.ErrLoosening while a
	// rate-limit, order-size or position barrier references the asset or a Spot
	// Funds P&L bound is denominated in it.
	UpdateAsset(
		ctx context.Context, oldCode string, asset domain.Asset,
	) (domain.Asset, error)
	// DeleteAsset removes an asset. Without force an asset with dependent rows
	// is refused; force deletes them with it, the market-data and trading
	// instruments that reference the asset included. An asset an account or
	// group holds as its currency is refused even with force. A tighten-only
	// caller (an agent) is refused with domain.ErrLoosening: with force whatever
	// the asset carries, since force would delete the asset's balances, orders,
	// trades and adjustments with it, and without force while a rate-limit,
	// order-size or position barrier references the asset or a Spot Funds P&L
	// bound is denominated in it.
	DeleteAsset(ctx context.Context, code string, force bool) error
	// CreateGroup creates an account group under its public code with its
	// title, currency and notes and returns the stored row.
	CreateGroup(
		ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy,
	) (domain.AccountGroup, error)
	// UpdateGroup replaces the public code and title of the account group
	// oldCode names and returns the stored row.
	UpdateGroup(
		ctx context.Context, oldCode string, group domain.AccountGroup,
	) (domain.AccountGroup, error)
	// DeleteGroup removes an account group and detaches its member accounts.
	// Without force a group with dependent rows is refused; force deletes them
	// with it. A tighten-only caller (an agent) is refused with
	// domain.ErrLoosening, with or without force, for a blocked group, for a
	// group carrying a group-scoped Spot Funds P&L bound, and for any group
	// while a rate-limit barrier is configured. A delete that would change the
	// effective currency of a member carrying protected state is refused with a
	// domain.CurrencyChangeBlockedError even with force.
	DeleteGroup(ctx context.Context, code string, force bool) error
	// ListGroups returns every account group with its block state. An account
	// row carries only its own latched block, so the tool surface joins the
	// group tier in to report the effective one.
	ListGroups(ctx context.Context) ([]domain.AccountGroup, error)
	// ListAccountRows returns one page of account rows matching the core list
	// filter, with the total before paging.
	ListAccountRows(
		ctx context.Context, filter store.AccountListFilter,
	) (store.AccountListPage, error)
	// ListGroupRows returns one page of account group rows matching the core
	// list filter, as store.Store.ListGroupRows defines it: on the first page
	// the synthetic default group is pinned first, outside the paging window,
	// and Total counts only the real groups matching the filter.
	ListGroupRows(
		ctx context.Context, filter store.GroupListFilter,
	) (store.GroupListPage, error)
	// ListOrderRows returns one page of order rows matching the core list
	// filter, with the total before paging. Each row carries the backend's
	// display price, signed flag and venue link.
	ListOrderRows(
		ctx context.Context, filter store.OrderListFilter,
	) (backend.OrderListPage, error)
	// ListTradeRows returns one page of trade rows matching the core list
	// filter, with the total before paging.
	ListTradeRows(
		ctx context.Context, filter store.TradeListFilter,
	) (store.TradeListPage, error)
	// ListBalanceRows returns one page of balances with read-time position
	// unrealized P&L, narrowed by the control plane's account restriction.
	ListBalanceRows(ctx context.Context, filter store.BalanceListFilter) (store.BalanceListPage, error)
	// ListLimits always includes the realm-wide duplicate order limit.
	// It returns the typed barriers filtered by account code.
	ListLimits(ctx context.Context, account domain.AccountID) (
		node.AccountLimits, error)
	// PutRateLimit validates and writes the barrier with the given intent.
	// Add requires a new key; Change requires an existing key; Replace allows
	// either. A duplicate Add returns domain.ErrLimitExists; a missing Change
	// returns domain.ErrNotFound. Both leave state unchanged.
	// It returns the barrier as stored, read back before another writer can
	// change or remove it. A read-back failure is returned as an error.
	// missing decides whether an account the barrier names that does not exist yet
	// is registered or refused. A caller passes none for a barrier that names no
	// account, as REST does: where a composition fixes one account, the core
	// applies a policy passed with such a barrier to that account. A
	// tighten-only caller (an agent) is refused with domain.ErrLoosening the
	// registration of an account that does not exist yet, and a barrier that
	// admits more orders than the one it replaces, or counts them over another
	// window on a broker or asset scope or a shorter one on an account or
	// account_asset scope.
	PutRateLimit(
		ctx context.Context,
		limit domain.LimitRate,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitRate, error)
	// PutOrderSizeLimit validates and writes the barrier with the given intent;
	// write, missing and the returned barrier follow PutRateLimit.
	// A tighten-only caller (an agent) is
	// refused with domain.ErrLoosening a barrier that drops or raises a cap of
	// the one it replaces or of the asset-tier barrier an account-tier one
	// overrides, and the policy's first barrier while a rate-limit barrier is
	// configured.
	PutOrderSizeLimit(
		ctx context.Context,
		limit domain.LimitOrderSize,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitOrderSize, error)
	// PutPositionLimit validates and writes the whole barrier, both ceilings,
	// with the given intent; write, missing and the returned barrier follow
	// PutRateLimit. A tighten-only caller (an agent) is refused with
	// domain.ErrLoosening a ceiling above or without the one it replaces, and
	// any MaxShort where the replaced barrier has none.
	PutPositionLimit(
		ctx context.Context,
		limit domain.LimitPosition,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitPosition, error)
	// PutSpotFundsPnlBoundsLimit validates the Spot Funds P&L-bounds barrier
	// and writes it with the given intent; write, missing and the returned
	// barrier follow PutRateLimit.
	// A tighten-only caller (an agent) is refused with domain.ErrLoosening a bound
	// in another currency than the bound it replaces or takes over from - a new
	// account_group bound the global one, a new account bound the one that applies
	// to the account now - or one that drops or loosens a bound of it.
	PutSpotFundsPnlBoundsLimit(
		ctx context.Context,
		limit domain.LimitSpotFundsPnlBounds,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy,
	) (domain.LimitSpotFundsPnlBounds, error)
	// SpotFundsLimitMode returns the global Spot Funds limit mode and the
	// visible accounts a P&L bound blocks for want of a currency.
	SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error)
	// PutSpotFundsLimitMode sets the Spot Funds limit-mode meta-policy
	// (domain.PolicySpotFundsLimitMode, global only) live. In order of
	// strictness it supports enforce, the equally ranked review_with_hold
	// and review_without_hold, then track_only. The core refuses a
	// tighten-only switch to a lower rank with domain.ErrLoosening.
	// It returns the mode as stored, read back before another writer can change
	// or remove it. A read-back failure is returned as an error.
	PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error)
	// ListAudit returns the most recent n audit rows.
	ListAudit(ctx context.Context, n int) ([]domain.AuditRow, error)
	// ListAuditFiltered returns the most recent n audit rows matching the filter.
	ListAuditFiltered(
		ctx context.Context, filter domain.AuditFilter, n int,
	) ([]domain.AuditRow, error)
	// CheckOrder runs a non-mutating pre-trade dry-run.
	CheckOrder(ctx context.Context, probe domain.OrderProbe) (domain.CheckResult, error)
	// GetOrder returns one order addressed by its external id.
	GetOrder(ctx context.Context, externalID string) (domain.OrderDetail, error)
	// SetMarketDataInstrumentEnabled toggles one configured market-data
	// instrument. A tighten-only caller (an agent) is refused an enable with
	// domain.ErrLoosening; a disable passes.
	SetMarketDataInstrumentEnabled(
		ctx context.Context, instanceID, externalSymbol string, enabled bool,
	) error
	// GetTrading returns provider capabilities and connection status snapshots.
	GetTrading(ctx context.Context) (backend.TradingStatus, error)
	// GetTestExecutionPolicy reads the policy of a visible Execution connection.
	GetTestExecutionPolicy(ctx context.Context, id string) (domain.TestExecutionPolicyState, error)
	// ReplaceTestExecutionPolicy replaces only a visible Execution connection's
	// policy, including for a tighten-only caller.
	ReplaceTestExecutionPolicy(ctx context.Context, id string, policy domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error)
	// CredentialStorage reports whether stored credentials are sealed and,
	// when they are not, whether trading connections or market-data sources
	// hold keys in plain text.
	CredentialStorage(ctx context.Context) (backend.CredentialStorage, error)
	// CreateTradingConnection stores a connection, assigning an id when empty.
	// A tighten-only caller (an agent) is refused with domain.ErrLoosening
	// before the venue is called.
	CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error)
	// UpdateTradingConnectionSettings updates label and write-only credentials;
	// empty values keep the corresponding stored values. A tighten-only caller
	// (an agent) is refused a credential change with domain.ErrLoosening before
	// the venue is called; a label-only update passes.
	UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error
	// SetTradingConnectionEnabled enables or disables a stored connection. A
	// tighten-only caller (an agent) is refused an enable with
	// domain.ErrLoosening; a disable passes.
	SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error
	// CheckTradingConnection queries the venue's account identity and status.
	CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error)
	// UpsertTradingInstrument stores a venue symbol's Officer asset mapping. A
	// tighten-only caller (an agent) is refused with domain.ErrLoosening.
	UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, missingAsset domain.MissingAssetPolicy) error
	// DeleteTradingInstrument removes the connection's venue symbol mapping. A
	// tighten-only caller (an agent) is refused with domain.ErrLoosening.
	DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error
	// VerifyTradingSymbol reports venue symbol existence and tradability.
	VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error)
	// SearchTradingSymbols queries venue symbols and reports search support.
	SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error)
	// PutTradingAccess grants an Officer account or an account group access to
	// a venue connection. A tighten-only caller (an agent) is refused with
	// domain.ErrLoosening.
	PutTradingAccess(ctx context.Context, access domain.TradingAccess) error
	// RemoveTradingAccess revokes the access of exactly one subject, account or
	// accountGroup with the other empty, to a connection. On a provider with
	// unlinked fees, a tighten-only caller (an agent) is refused with
	// domain.ErrLoosening the revoke of the last account that can send through
	// a connection without a fee account.
	RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error
	// SetTradingFeeAccount assigns the unlinked-fee account; empty clears it. A
	// tighten-only caller (an agent) is refused either with domain.ErrLoosening.
	SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error
	// ListTradingDestinations returns account destinations; empty mode lists all.
	ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error)
	// SendPaperOrder checks, holds and sends an order to a paper connection.
	SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error)
	// SendLiveOrder checks, holds and sends an order to a live connection.
	SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error)
	// CommandEnabled reports whether the operator has the named MCP command enabled.
	CommandEnabled(ctx context.Context, command string) (bool, error)
	// SubmitOrder runs the pre-trade pipeline and issues a signed approval.
	// missing is the caller's explicit choice for an order naming an account that
	// does not exist yet; a tighten-only caller (an agent) is refused its
	// registration with domain.ErrLoosening.
	SubmitOrder(
		ctx context.Context,
		o domain.Order,
		mode string,
		missing domain.MissingAccountPolicy,
	) (SubmitOrderResult, error)
	// SubmitDropCopyOrder submits through the distinct unsigned operation. missing
	// accepts only domain.MissingAccountCreate: a drop-copy reports an execution
	// that already happened, so it cannot refuse an unknown account. A
	// tighten-only caller (an agent) is refused, with domain.ErrLoosening, a
	// drop-copy naming an account that does not exist yet, as it would register
	// the account.
	SubmitDropCopyOrder(
		ctx context.Context, o domain.Order, missing domain.MissingAccountPolicy,
	) (SubmitDropCopyOrderResult, error)
	// ConfirmExecution authorizes the shortcut from Officer's recorded signed
	// hold-mode accept approval and records confirmation history for an order that
	// has no execution-report activity. It also returns the resulting attestation,
	// so an MCP caller receives the same proof an HTTP caller does.
	ConfirmExecution(
		ctx context.Context, orderExternalID string,
	) (domain.Order, Attestation, error)
	// CancelOrder authorizes the shortcut from Officer's recorded signed
	// hold-mode accept approval and synthesizes a cancellation report for an order
	// that has no execution-report activity. Officer records caller leaves
	// verbatim when supplied and returns the same attestation as HTTP. For
	// quantity orders, the SDK receives the stored base reserve. For volume
	// orders, it receives the quote budget left after recorded trades, capped by
	// the stored base reserve at the lock price.
	CancelOrder(
		ctx context.Context,
		orderExternalID, leavesQuantity, reason string,
	) (domain.Order, Attestation, error)
	// ApplyExecutionReport applies one execution report to the order it names
	// and returns the engine result with its attestation. A report on a
	// drop-copy order stays unsigned and returns the zero Attestation, since
	// drop-copy never enforced a pre-trade verdict. A report on an ordinary
	// order is signed and attested fail-closed, its envelope unsigned under
	// eSign-off, so an MCP caller receives the same proof an HTTP caller does.
	ApplyExecutionReport(
		ctx context.Context, in domain.ExecutionReportInput,
	) (engine.ExecutionReportResult, Attestation, error)
}

// Attestation is the surface-agnostic proof an MCP caller receives for a
// workflow confirmation, a cancellation or an execution report. It mirrors the
// fields the HTTP surface exposes; it is the zero value (SignedAttestation
// empty) when attestation was skipped or failed best-effort.
type Attestation struct {
	// SignedAttestation is the base64url-encoded attestation envelope; empty
	// when none.
	SignedAttestation string
	// KeyID is the signing key id; empty under eSign-off or when none.
	KeyID string
	// Signed reports whether the envelope carries a signature.
	Signed bool
}

// SubmitOrderResult is the surface-agnostic result of issuing a signed
// approval.
type SubmitOrderResult struct {
	// SignedApproval is the base64url-encoded approval envelope.
	SignedApproval string
	// KeyID is the signing key id; empty under eSign-off.
	KeyID string
	// OrderExternalID is the order's opaque public handle.
	OrderExternalID string
	// Verdict is the signed pre-trade decision: accept, reject or review.
	Verdict domain.Verdict
	// Reasons carries engine reject reasons when Verdict is "reject".
	Reasons []domain.OrderReject
	// Reviews carries the ordered engine marks for a review verdict.
	Reviews []domain.ReviewMark
	// AlertFailure reports an alert failure after the order was committed.
	AlertFailure *backend.AlertFailure
}

// SubmitDropCopyOrderResult identifies the unsigned drop-copy order recorded by
// a successful submission.
type SubmitDropCopyOrderResult struct {
	// OrderExternalID is the order's opaque public handle.
	OrderExternalID string
	// Status is the persisted order status returned by the submission.
	Status domain.OrderStatus
}

// VersionSource reports the MCP server version, the serverInfo.version of the
// initialize response. Officer serves its build version from backend.Version:
// the release version on a release build ("0.2.1" for tag "v0.2.1") and
// backend.NonReleaseVersion, "dev", on a non-release build. It is not the
// engine version, which the health tool reports.
type VersionSource interface {
	// Version returns the MCP server version string.
	Version() string
}

// Status is the health of the node the service serves.
type Status struct {
	// Node is the node's engine and store health.
	Node NodeHealth
	// Healthy reports whether the node's engine is running and its store is
	// reachable.
	Healthy bool
}

// NodeHealth is one node's engine and store health.
type NodeHealth struct {
	// Engine is the node's engine health.
	Engine EngineHealth
	// Store is the node's store health.
	Store StoreHealth
}

// EngineHealth is a node's engine health.
type EngineHealth struct {
	// Version is the engine SDK/runtime version.
	Version string
	// BuildProfile is the engine build profile.
	BuildProfile string
	// Running reports whether the engine handle is live.
	Running bool
}

// StoreHealth is a node's store health.
type StoreHealth struct {
	// Path is the on-disk database location.
	Path string
	// SchemaVersion is the applied schema version.
	SchemaVersion int
	// Reachable reports whether the store responded to its last probe.
	Reachable bool
}

// ToolDescriptor declares one MCP tool to the framework registry.
type ToolDescriptor struct {
	Name             string
	Title            string
	Description      string
	AgentDescription string
	Mutating         bool
	Protective       bool
	Implemented      bool
	DefaultEnabled   bool
	// Register adds the tool to the server. It is nil for design-only
	// placeholders that appear in the catalogue but have no handler yet.
	Register func(server *sdkmcp.Server, deps RegisterDeps)
}

// RegisterDeps carries the dependencies a descriptor's Register closure needs.
type RegisterDeps struct {
	Source     Source
	Authorizer httpx.Authorizer
	Caller     domain.Caller
}

// ToolFilter narrows the session caller's view of registered tools. It runs
// on each listing and each call, including calls made without a prior listing.
// A host that cannot establish access must return false.
type ToolFilter func(context.Context, domain.Caller, string) bool

// ToolRegistry stores descriptors in registration order, keyed by stable name.
type ToolRegistry struct {
	descriptors []ToolDescriptor
	index       map[string]int
	filter      ToolFilter
}

// SetToolFilter configures a host filter before serving. With nil the full
// catalogue is visible. Authorization and operator toggles still gate calls.
func (r *ToolRegistry) SetToolFilter(filter ToolFilter) {
	r.filter = filter
}

// NewToolRegistry constructs an empty registry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{index: map[string]int{}}
}

// Register adds d keyed by Name. Re-registering an existing Name replaces the
// descriptor in place and preserves order.
func (r *ToolRegistry) Register(d ToolDescriptor) {
	if r.index == nil {
		r.index = map[string]int{}
	}
	if idx, ok := r.index[d.Name]; ok {
		r.descriptors[idx] = d
		return
	}
	r.index[d.Name] = len(r.descriptors)
	r.descriptors = append(r.descriptors, d)
}

// Unregister removes name from the registry and catalogue.
func (r *ToolRegistry) Unregister(name string) {
	if r == nil || r.index == nil {
		return
	}
	idx, ok := r.index[name]
	if !ok {
		return
	}
	copy(r.descriptors[idx:], r.descriptors[idx+1:])
	r.descriptors = r.descriptors[:len(r.descriptors)-1]
	delete(r.index, name)
	for i := idx; i < len(r.descriptors); i++ {
		r.index[r.descriptors[i].Name] = i
	}
}

// Descriptors returns descriptors in registration order.
func (r *ToolRegistry) Descriptors() []ToolDescriptor {
	if r == nil {
		return nil
	}
	return append([]ToolDescriptor(nil), r.descriptors...)
}

// Catalog projects registered descriptors to the SDK-free catalogue facade.
func (r *ToolRegistry) Catalog() catalog.Catalog {
	if r == nil {
		return catalog.New(nil)
	}
	commands := make([]catalog.CatalogCommand, 0, len(r.descriptors))
	for _, d := range r.descriptors {
		commands = append(commands, catalog.CatalogCommand{
			Name:             d.Name,
			Title:            d.Title,
			AgentDescription: d.AgentDescription,
			Mutating:         d.Mutating,
			Protective:       d.Protective,
			Implemented:      d.Implemented,
			DefaultEnabled:   d.DefaultEnabled,
		})
	}
	return catalog.New(commands)
}

// Build creates the Pit Officer MCP server from registered descriptors.
func Build(
	reg *ToolRegistry,
	src Source,
	version VersionSource,
	authorizer httpx.Authorizer,
	caller domain.Caller,
) (*sdkmcp.Server, error) {
	if src == nil {
		return nil, fmt.Errorf("mcp: nil source")
	}
	if authorizer == nil {
		return nil, fmt.Errorf("mcp: nil authorizer")
	}
	return buildServer(reg, src, version, authorizer, caller), nil
}

func buildServer(
	reg *ToolRegistry,
	src Source,
	version VersionSource,
	authorizer httpx.Authorizer,
	caller domain.Caller,
) *sdkmcp.Server {
	serverVersion := ""
	if version != nil {
		serverVersion = version.Version()
	}
	caller.Source = domain.SourceMCP
	server := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    serverName,
		Version: serverVersion,
	}, nil)
	if reg != nil && reg.filter != nil {
		server.AddReceivingMiddleware(filterTools(reg.filter, caller))
	}
	deps := RegisterDeps{Source: src, Authorizer: authorizer, Caller: caller}
	for _, d := range reg.Descriptors() {
		if d.Register == nil {
			continue
		}
		d.Register(server, deps)
	}
	return server
}

func filterTools(filter ToolFilter, caller domain.Caller) sdkmcp.Middleware {
	return func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
		return func(ctx context.Context, method string, req sdkmcp.Request) (sdkmcp.Result, error) {
			switch r := req.(type) {
			case *sdkmcp.CallToolRequest:
				if r.Params != nil && !filter(ctx, caller, r.Params.Name) {
					return toolDisabled(r.Params.Name), nil
				}
			case *sdkmcp.ListToolsRequest:
				result, err := next(ctx, method, req)
				if err != nil {
					return nil, err
				}
				page, ok := result.(*sdkmcp.ListToolsResult)
				if !ok || page == nil {
					return nil, fmt.Errorf("mcp: unexpected tool list result %T", result)
				}
				visible := *page
				visible.Tools = make([]*sdkmcp.Tool, 0, len(page.Tools))
				for _, tool := range page.Tools {
					if filter(ctx, caller, tool.Name) {
						visible.Tools = append(visible.Tools, tool)
					}
				}
				return &visible, nil
			}
			return next(ctx, method, req)
		}
	}
}

// ToolBody is the typed body wrapped by Guard. Its string is the one-line
// summary of a successful call; Guard appends the serialized output to it.
type ToolBody[In, Out any] func(
	context.Context,
	*sdkmcp.ServerSession,
	In,
) (string, Out, error)

// AddTool registers a guarded handler with schemas inferred from In and Out
// when the tool does not already provide them. Arguments are decoded by Guard;
// domain validation stays in the tool body so its refusals match the REST API.
func AddTool[In, Out any](server *sdkmcp.Server, tool *sdkmcp.Tool, handler sdkmcp.ToolHandler) {
	if tool.InputSchema == nil {
		schema, err := jsonschema.For[In](nil)
		if err != nil {
			panic(fmt.Errorf("adding tool %q input schema: %w", tool.Name, err))
		}
		tool.InputSchema = schema
	}
	if tool.OutputSchema == nil && reflect.TypeFor[Out]() != reflect.TypeFor[any]() {
		schema, err := jsonschema.For[Out](nil)
		if err != nil {
			panic(fmt.Errorf("adding tool %q output schema: %w", tool.Name, err))
		}
		tool.OutputSchema = schema
	}
	server.AddTool(tool, handler)
}

// ToolError reports err, an error from the Source, as "<code>: <message>" with
// the code and message REST answers for it. REST returns the candidates of an
// ambiguous destination and the dependents blocking a delete as members; the
// text lists them instead, each candidate as "<connection> (<label>)" and each
// dependent as "<kind> (<count>)".
func ToolError(err error) error {
	public := httpx.DescribeErr(err)
	message := public.Message
	var ambiguous *backend.DestinationAmbiguousError
	if public.Code == "destination_ambiguous" && errors.As(err, &ambiguous) {
		for _, c := range ambiguous.Candidates {
			message += fmt.Sprintf("; %s (%s)", c.Connection.String(), c.Label)
		}
	}
	var dependents domain.HasDependentsError
	if public.Code == "has_dependents" && errors.As(err, &dependents) {
		for _, d := range dependents.Dependents {
			message += fmt.Sprintf("; %s (%d)", d.Kind, d.Count)
		}
	}
	return fmt.Errorf("%s: %s", public.Code, message)
}

// PublicToolError carries a client-visible message and a public body that
// the tool explicitly accepts in its output schema. Other errors are text-only.
type PublicToolError struct {
	Body    any
	Message string
}

func (e *PublicToolError) Error() string { return e.Message }

// Guard decodes a typed MCP input, rejecting undeclared fields, then stamps
// the caller and enforces authorization and the operator command-enable gate.
// Missing or null members retain JSON decoding semantics; the tool body owns
// domain validation and produces the same refusal as the REST surface.
func Guard[In, Out any](
	d ToolDescriptor,
	deps RegisterDeps,
	inner ToolBody[In, Out],
) sdkmcp.ToolHandler {
	return func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		if req == nil || req.Params == nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "missing tool parameters"}
		}
		var args In
		if req.Params.Arguments != nil {
			decoder := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
			decoder.DisallowUnknownFields()
			decoder.DontMatchCaseInsensitiveStructFields()
			if err := decoder.Decode(&args); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unmarshaling: %v", err)}
			}
		}
		ctx = auth.ContextWithCaller(ctx, deps.Caller)
		if deps.Authorizer == nil {
			return toolErr("permission denied"), nil
		}
		if err := deps.Authorizer.Authorize(ctx, deps.Caller, d.Name); err != nil {
			return toolErr("permission denied"), nil
		}
		if ok, disabled := commandGate(ctx, deps.Source, d); !ok {
			return disabled, nil
		}
		text, out, err := inner(ctx, req.Session, args)
		if err != nil {
			var public *PublicToolError
			if errors.As(err, &public) {
				return &sdkmcp.CallToolResult{
					IsError:           true,
					StructuredContent: public.Body,
					Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: public.Message}},
				}, nil
			}
			return toolErr(err.Error()), nil
		}
		return toolOK(text, out), nil
	}
}

func commandGate(
	ctx context.Context,
	src Source,
	d ToolDescriptor,
) (bool, *sdkmcp.CallToolResult) {
	enabled, err := src.CommandEnabled(ctx, d.Name)
	if err != nil {
		if d.Mutating {
			return false, toolErr("command access check failed; command not executed")
		}
		// Read-only tools fail open when the command-access store cannot be read:
		// Guard has already authorized the caller, so the command toggle is an
		// operator safety gate only for commands that can mutate state.
		return true, nil
	}
	if !enabled {
		return false, toolDisabled(d.Name)
	}
	return true, nil
}

func toolErr(msg string) *sdkmcp.CallToolResult {
	return &sdkmcp.CallToolResult{
		IsError: true,
		Content: []sdkmcp.Content{
			&sdkmcp.TextContent{Text: msg},
		},
	}
}

// toolOK answers a successful call. Its text block carries the body's summary
// line followed by the structured content serialized as JSON, as the MCP spec
// asks of a tool returning structured content: a client that hands its model
// only the text - LM Studio, Cursor - still passes on every field, such as the
// reject reasons of an order. A structured content that cannot be serialized
// fails the call as a tool error naming the encoding failure.
func toolOK[Out any](text string, out Out) *sdkmcp.CallToolResult {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	// Reasons and messages are read by a model, not embedded in HTML: keep
	// their comparison signs and ampersands literal.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(out); err != nil {
		return toolErr(fmt.Sprintf("encoding the tool result: %v", err))
	}
	data := strings.TrimSuffix(encoded.String(), "\n")
	if text != "" {
		data = text + "\n" + data
	}
	return &sdkmcp.CallToolResult{
		Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: data}},
		StructuredContent: out,
	}
}

// toolDisabled refuses a call to a command the operator has switched off: a
// tool error carrying the panel notice.
func toolDisabled(command string) *sdkmcp.CallToolResult {
	return toolErr(fmt.Sprintf(
		"Command %q is disabled in the Pit Officer panel by the operator.",
		command,
	))
}

// Handler builds the streamable-HTTP MCP handler.
func Handler(
	reg *ToolRegistry,
	src Source,
	version VersionSource,
	authorizer httpx.Authorizer,
	callerResolver auth.CallerResolver,
) (*httpx.ServeHandler, error) {
	if reg == nil {
		return nil, fmt.Errorf("mcp: nil registry")
	}
	if src == nil {
		return nil, fmt.Errorf("mcp: nil source")
	}
	if authorizer == nil {
		return nil, fmt.Errorf("mcp: nil authorizer")
	}
	if callerResolver == nil {
		return nil, fmt.Errorf("mcp: nil caller resolver")
	}
	streams, closeStreams := context.WithCancel(context.Background())
	handler := &sessionBindingHandler{
		streams:  streams,
		features: src.AccountFeatures,
		sessions: make(map[string]boundSession),
	}
	handler.sdk = sdkmcp.NewStreamableHTTPHandler(
		func(r *http.Request) *sdkmcp.Server {
			caller, err := auth.CallerFromContext(r.Context())
			if err != nil {
				// serveHTTP stamps the resolved caller before the SDK sees the
				// request, so this is a wiring defect; the session opens with
				// every tool refused rather than under a guessed identity.
				return buildServer(reg, src, version, nil, domain.Caller{})
			}
			return buildServer(reg, src, version, authorizer, caller)
		},
		nil,
	)
	resolve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, err := callerResolver(r)
		if err != nil {
			httpx.WriteErr(w, err)
			return
		}
		caller.Source = domain.SourceMCP
		ctx := auth.ContextWithCaller(r.Context(), caller)
		handler.serveHTTP(w, r.WithContext(ctx), caller)
	})
	return &httpx.ServeHandler{Handler: resolve, OnShutdown: closeStreams}, nil
}

// sessionBindingHandler binds every session to what it was opened under: its
// caller, and the account features its tool schemas follow.
type sessionBindingHandler struct {
	streams  context.Context
	sdk      http.Handler
	features func() backend.AccountFeatures
	mu       sync.Mutex
	sessions map[string]boundSession
}

// boundSession is what a session was opened under.
type boundSession struct {
	caller   domain.Caller
	features backend.AccountFeatures
}

func (h *sessionBindingHandler) serveHTTP(
	w http.ResponseWriter,
	r *http.Request,
	caller domain.Caller,
) {
	sessionID := r.Header.Get("Mcp-Session-Id")
	if sessionID != "" {
		h.mu.Lock()
		bound, exists := h.sessions[sessionID]
		h.mu.Unlock()
		if !exists {
			httpx.WriteErr(w, fmt.Errorf("mcp: session %q: %w", sessionID, domain.ErrNotFound))
			return
		}
		if bound.caller != caller {
			httpx.WriteErr(w, domain.ErrForbidden)
			return
		}
		if bound.features != h.features() {
			// The running process enforces other account features than the
			// session's tool schemas follow - a first-run setup switched the
			// account mode at once - so the session ends, and the client
			// opens a new one, as for any session the server no longer knows.
			h.end(r, sessionID)
			httpx.WriteErr(w, fmt.Errorf(
				"mcp: session %q was opened under other account features: %w",
				sessionID, domain.ErrNotFound,
			))
			return
		}
	}

	recorder := &sessionResponseWriter{ResponseWriter: w}
	if sessionID == "" {
		// Read before the SDK builds the session's tools from them.
		features := h.features()
		recorder.beforeWrite = func() {
			openedSessionID := recorder.Header().Get("Mcp-Session-Id")
			if openedSessionID == "" {
				return
			}
			h.mu.Lock()
			h.sessions[openedSessionID] = boundSession{caller: caller, features: features}
			h.mu.Unlock()
		}
	}
	if r.Method == http.MethodGet {
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(h.streams, cancel)
		defer stop()
		defer cancel()
		r = r.WithContext(ctx)
	}
	h.sdk.ServeHTTP(recorder, r)

	if r.Method == http.MethodDelete && recorder.status == http.StatusNoContent {
		h.mu.Lock()
		delete(h.sessions, sessionID)
		h.mu.Unlock()
	}
}

// end forgets the binding of sessionID and closes its SDK session, as a DELETE
// from its client does; r is the client's request that found it stale.
func (h *sessionBindingHandler) end(r *http.Request, sessionID string) {
	h.mu.Lock()
	delete(h.sessions, sessionID)
	h.mu.Unlock()
	closing := r.Clone(r.Context())
	closing.Method = http.MethodDelete
	closing.Body = http.NoBody
	closing.ContentLength = 0
	h.sdk.ServeHTTP(discardResponse{header: make(http.Header)}, closing)
}

// discardResponse takes the answer to a request the handler sends the SDK
// itself, which nobody reads.
type discardResponse struct {
	header http.Header
}

func (d discardResponse) Header() http.Header { return d.header }

func (discardResponse) Write(p []byte) (int, error) { return len(p), nil }

func (discardResponse) WriteHeader(int) {}

type sessionResponseWriter struct {
	http.ResponseWriter
	beforeWrite func()
	wroteHeader bool
	status      int
}

func (w *sessionResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
	if w.beforeWrite != nil {
		w.beforeWrite()
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *sessionResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *sessionResponseWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *sessionResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// SourceFor adapts a control plane to the MCP Source seam. Health maps onto the
// deployment Status shape, the approval, drop-copy, and attestation results map
// onto their MCP carriers, and every other call passes through unchanged.
func SourceFor(cp backend.ControlPlane) Source {
	return controlPlaneSource{cp: cp}
}

type controlPlaneSource struct {
	cp backend.ControlPlane
}

func (s controlPlaneSource) GetTestExecutionPolicy(ctx context.Context, id string) (domain.TestExecutionPolicyState, error) {
	return s.cp.GetTestExecutionPolicy(ctx, id)
}

func (s controlPlaneSource) ReplaceTestExecutionPolicy(ctx context.Context, id string, policy domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error) {
	return s.cp.ReplaceTestExecutionPolicy(ctx, id, policy)
}

func (s controlPlaneSource) Status(ctx context.Context) (Status, error) {
	status, err := s.cp.Status(ctx)
	if err != nil {
		return Status{}, err
	}

	n := status.Node
	return Status{
		Node: NodeHealth{
			Engine: EngineHealth{
				Version:      n.Engine.Version,
				BuildProfile: n.Engine.BuildProfile,
				Running:      n.Engine.Running,
			},
			Store: StoreHealth{
				Path:          n.Store.Path,
				SchemaVersion: n.Store.SchemaVersion,
				Reachable:     n.Store.Reachable,
			},
		},
		Healthy: status.Healthy,
	}, nil
}

func (s controlPlaneSource) AccountFeatures() backend.AccountFeatures {
	return s.cp.AccountFeatures()
}

func (s controlPlaneSource) GetAccountState(
	ctx context.Context, id domain.AccountID,
) (domain.Account, node.AccountLimits, error) {
	return s.cp.GetAccountState(ctx, id)
}

func (s controlPlaneSource) CreateAccount(
	ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy,
) (domain.Account, error) {
	return s.cp.CreateAccount(ctx, account, missingAsset)
}

func (s controlPlaneSource) UpdateAccount(
	ctx context.Context, oldID domain.AccountID, account domain.Account,
) (domain.Account, error) {
	return s.cp.UpdateAccount(ctx, oldID, account)
}

func (s controlPlaneSource) SetAccountStatus(ctx context.Context, id domain.AccountID, status domain.AccountStatus) (domain.Account, error) {
	return s.cp.SetAccountStatus(ctx, id, status)
}

func (s controlPlaneSource) DeleteAccount(
	ctx context.Context, id domain.AccountID, force bool,
) error {
	return s.cp.DeleteAccount(ctx, id, force)
}

func (s controlPlaneSource) BlockAccount(ctx context.Context, id domain.AccountID, reason string) (domain.Account, error) {
	return s.cp.BlockAccount(ctx, id, reason, domain.MissingAccountReject)
}

func (s controlPlaneSource) SetAccountCurrency(
	ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy,
) (domain.Account, error) {
	return s.cp.SetAccountCurrency(ctx, id, currency, missingAsset)
}

func (s controlPlaneSource) ApplyAdjustment(
	ctx context.Context,
	account domain.AccountID,
	externalID domain.ExternalID,
	req domain.AdjustmentRequest,
	missing domain.MissingAccountPolicy,
	missingAsset domain.MissingAssetPolicy,
) (domain.AccountAdjustmentRecord, error) {
	return s.cp.ApplyAdjustment(ctx, account, externalID, req, missing, missingAsset)
}

func (s controlPlaneSource) CreateAsset(
	ctx context.Context, asset domain.Asset,
) (domain.Asset, error) {
	return s.cp.CreateAsset(ctx, asset)
}

func (s controlPlaneSource) UpdateAsset(
	ctx context.Context, oldCode string, asset domain.Asset,
) (domain.Asset, error) {
	return s.cp.UpdateAsset(ctx, oldCode, asset)
}

func (s controlPlaneSource) DeleteAsset(
	ctx context.Context, code string, force bool,
) error {
	return s.cp.DeleteAsset(ctx, code, force)
}

func (s controlPlaneSource) CreateGroup(
	ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy,
) (domain.AccountGroup, error) {
	return s.cp.CreateGroup(ctx, group, missingAsset)
}

func (s controlPlaneSource) UpdateGroup(
	ctx context.Context, oldCode string, group domain.AccountGroup,
) (domain.AccountGroup, error) {
	return s.cp.UpdateGroup(ctx, oldCode, group)
}

func (s controlPlaneSource) DeleteGroup(
	ctx context.Context, code string, force bool,
) error {
	return s.cp.DeleteGroup(ctx, code, force)
}

func (s controlPlaneSource) ListGroups(
	ctx context.Context,
) ([]domain.AccountGroup, error) {
	return s.cp.ListGroups(ctx)
}

func (s controlPlaneSource) ListAccountRows(
	ctx context.Context, filter store.AccountListFilter,
) (store.AccountListPage, error) {
	return s.cp.ListAccountRows(ctx, filter)
}

func (s controlPlaneSource) ListGroupRows(
	ctx context.Context, filter store.GroupListFilter,
) (store.GroupListPage, error) {
	return s.cp.ListGroupRows(ctx, filter)
}

func (s controlPlaneSource) ListOrderRows(
	ctx context.Context, filter store.OrderListFilter,
) (backend.OrderListPage, error) {
	return s.cp.ListOrderRows(ctx, filter)
}

func (s controlPlaneSource) ListTradeRows(
	ctx context.Context, filter store.TradeListFilter,
) (store.TradeListPage, error) {
	return s.cp.ListTradeRows(ctx, filter)
}

func (s controlPlaneSource) ListBalanceRows(ctx context.Context, filter store.BalanceListFilter) (store.BalanceListPage, error) {
	return s.cp.ListBalanceRows(ctx, filter)
}

func (s controlPlaneSource) ListLimits(
	ctx context.Context, account domain.AccountID,
) (node.AccountLimits, error) {
	return s.cp.ListLimits(ctx, account)
}

func (s controlPlaneSource) PutRateLimit(
	ctx context.Context, limit domain.LimitRate, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
) (domain.LimitRate, error) {
	return s.cp.PutRateLimit(ctx, limit, write, missing, missingAsset)
}

func (s controlPlaneSource) PutOrderSizeLimit(
	ctx context.Context, limit domain.LimitOrderSize, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
) (domain.LimitOrderSize, error) {
	return s.cp.PutOrderSizeLimit(ctx, limit, write, missing, missingAsset)
}

func (s controlPlaneSource) PutPositionLimit(
	ctx context.Context, limit domain.LimitPosition, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
) (domain.LimitPosition, error) {
	return s.cp.PutPositionLimit(ctx, limit, write, missing, missingAsset)
}

func (s controlPlaneSource) PutSpotFundsPnlBoundsLimit(
	ctx context.Context,
	limit domain.LimitSpotFundsPnlBounds,
	write domain.LimitWrite,
	missing domain.MissingAccountPolicy,
) (domain.LimitSpotFundsPnlBounds, error) {
	return s.cp.PutSpotFundsPnlBoundsLimit(ctx, limit, write, missing)
}

func (s controlPlaneSource) SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error) {
	return s.cp.SpotFundsLimitMode(ctx)
}

func (s controlPlaneSource) PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error) {
	return s.cp.PutSpotFundsLimitMode(ctx, limit)
}

func (s controlPlaneSource) ListAudit(ctx context.Context, n int) ([]domain.AuditRow, error) {
	return s.cp.ListAudit(ctx, n)
}

func (s controlPlaneSource) ListAuditFiltered(
	ctx context.Context, filter domain.AuditFilter, n int,
) ([]domain.AuditRow, error) {
	return s.cp.ListAuditFiltered(ctx, filter, n)
}

func (s controlPlaneSource) CheckOrder(
	ctx context.Context, probe domain.OrderProbe,
) (domain.CheckResult, error) {
	return s.cp.CheckOrder(ctx, probe)
}

func (s controlPlaneSource) GetOrder(
	ctx context.Context, externalID string,
) (domain.OrderDetail, error) {
	return s.cp.GetOrder(ctx, externalID)
}

func (s controlPlaneSource) SetMarketDataInstrumentEnabled(
	ctx context.Context, instanceID, externalSymbol string, enabled bool,
) error {
	return s.cp.SetMarketDataInstrumentEnabled(ctx, instanceID, externalSymbol, enabled)
}

func (s controlPlaneSource) CommandEnabled(ctx context.Context, command string) (bool, error) {
	return s.cp.CommandEnabled(ctx, command)
}

func (s controlPlaneSource) SubmitOrder(
	ctx context.Context,
	o domain.Order,
	mode string,
	missing domain.MissingAccountPolicy,
) (SubmitOrderResult, error) {
	approval, err := s.cp.SubmitOrder(ctx, o, mode, missing)
	if err != nil {
		return SubmitOrderResult{}, err
	}
	return SubmitOrderResult{
		SignedApproval:  approval.SignedApproval,
		KeyID:           approval.KeyID,
		OrderExternalID: approval.OrderExternalID,
		Verdict:         approval.Verdict,
		Reasons:         approval.Reasons,
		Reviews:         approval.Reviews,
		AlertFailure:    approval.AlertFailure,
	}, nil
}

func (s controlPlaneSource) SubmitDropCopyOrder(
	ctx context.Context, o domain.Order, missing domain.MissingAccountPolicy,
) (SubmitDropCopyOrderResult, error) {
	order, err := s.cp.SubmitDropCopyOrder(ctx, o, missing)
	if err != nil {
		return SubmitDropCopyOrderResult{}, err
	}
	return SubmitDropCopyOrderResult{
		OrderExternalID: order.ExternalID.String(),
		Status:          order.Status,
	}, nil
}

func (s controlPlaneSource) ConfirmExecution(
	ctx context.Context, orderExternalID string,
) (domain.Order, Attestation, error) {
	order, att, err := s.cp.ConfirmExecution(ctx, orderExternalID)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	return order, attestationFromBackend(att), nil
}

func (s controlPlaneSource) CancelOrder(
	ctx context.Context, orderExternalID, leavesQuantity, reason string,
) (domain.Order, Attestation, error) {
	order, att, err := s.cp.CancelOrder(
		ctx, orderExternalID, leavesQuantity, reason,
	)
	if err != nil {
		return domain.Order{}, Attestation{}, err
	}
	return order, attestationFromBackend(att), nil
}

func (s controlPlaneSource) ApplyExecutionReport(
	ctx context.Context, in domain.ExecutionReportInput,
) (engine.ExecutionReportResult, Attestation, error) {
	result, att, err := s.cp.ApplyExecutionReport(ctx, in)
	if err != nil {
		return engine.ExecutionReportResult{}, Attestation{}, err
	}
	return result, attestationFromBackend(att), nil
}

// attestationFromBackend maps the backend attestation onto the surface-agnostic
// MCP carrier, mirroring the signed attestation and key id the HTTP surface
// exposes.
func attestationFromBackend(att backend.Attestation) Attestation {
	return Attestation{
		SignedAttestation: att.SignedAttestation,
		KeyID:             att.KeyID,
		Signed:            att.Signed,
	}
}

func (s controlPlaneSource) GetTrading(ctx context.Context) (backend.TradingStatus, error) {
	return s.cp.GetTrading(ctx)
}

func (s controlPlaneSource) CredentialStorage(ctx context.Context) (backend.CredentialStorage, error) {
	return s.cp.CredentialStorage(ctx)
}

func (s controlPlaneSource) CreateTradingConnection(ctx context.Context, connection domain.TradingConnection) (domain.TradingConnection, error) {
	// MCP never confirms; its tighten-only caller gets ErrLoosening first.
	return s.cp.CreateTradingConnection(ctx, connection, false)
}

func (s controlPlaneSource) UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error {
	return s.cp.UpdateTradingConnectionSettings(ctx, id, label, credentials)
}

func (s controlPlaneSource) SetTradingConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	// MCP never confirms; its tighten-only caller gets ErrLoosening first.
	return s.cp.SetTradingConnectionEnabled(ctx, id, enabled, false)
}

func (s controlPlaneSource) CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error) {
	return s.cp.CheckTradingConnection(ctx, id)
}

func (s controlPlaneSource) UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, missingAsset domain.MissingAssetPolicy) error {
	return s.cp.UpsertTradingInstrument(ctx, instrument, missingAsset)
}

func (s controlPlaneSource) DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error {
	return s.cp.DeleteTradingInstrument(ctx, connection, externalSymbol)
}

func (s controlPlaneSource) VerifyTradingSymbol(ctx context.Context, id, external string) (backend.TradingSymbolVerification, error) {
	return s.cp.VerifyTradingSymbol(ctx, id, external)
}

func (s controlPlaneSource) SearchTradingSymbols(ctx context.Context, id, query string) (backend.TradingSymbolSearch, error) {
	return s.cp.SearchTradingSymbols(ctx, id, query)
}

func (s controlPlaneSource) PutTradingAccess(ctx context.Context, access domain.TradingAccess) error {
	return s.cp.PutTradingAccess(ctx, access)
}

func (s controlPlaneSource) RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error {
	return s.cp.RemoveTradingAccess(ctx, connection, account, accountGroup)
}

func (s controlPlaneSource) SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error {
	return s.cp.SetTradingFeeAccount(ctx, connection, account)
}

func (s controlPlaneSource) ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]backend.TradingDestinationStatus, error) {
	return s.cp.ListTradingDestinations(ctx, account, mode)
}

func (s controlPlaneSource) SendPaperOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return s.cp.SendPaperOrder(ctx, o, dest)
}

func (s controlPlaneSource) SendLiveOrder(ctx context.Context, o domain.Order, dest backend.SendDestination) (backend.VenueSendResult, error) {
	return s.cp.SendLiveOrder(ctx, o, dest)
}
