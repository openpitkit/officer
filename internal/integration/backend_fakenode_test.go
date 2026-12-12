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

package integration_test

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fwengine "go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/node"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/store"
	appmarketdata "go.openpit.dev/officer/internal/marketdata"
)

// fakeNode records the commands routed to it and returns canned data. It never
// touches an engine or a store, so the backend validation/routing tests run in
// isolation.
type fakeNode struct {
	attestor     node.OrderAttestorFactory
	version      string
	accounts     []domain.Account
	assets       []domain.Asset
	assetClasses []domain.AssetClass
	limits       node.AccountLimits
	audit        []domain.AuditRow

	putRateLimitCalls               []domain.LimitRate
	putOrderSizeLimitCalls          []domain.LimitOrderSize
	putPositionLimitCalls           []domain.LimitPosition
	putRateLimitHook                func()
	putOrderSizeLimitHook           func()
	putSpotFundsPnlBoundsLimitCalls []domain.LimitSpotFundsPnlBounds
	deleteLimitCalls                []node.LimitTarget
	createAssetCalls                []domain.Asset
	createAssetClassCalls           []domain.AssetClass
	createCalls                     []domain.Account
	blockCalls                      []blockCall
	adjustmentExternalIDs           []domain.ExternalID
	adjustmentErr                   error

	// missingAccountCalls records the missing-account choice each mutating
	// command received, so a routing test can assert the parameter is threaded.
	missingAccountCalls []domain.MissingAccountPolicy

	// accountCalls records, in call order, each node call that addresses an
	// account, a group or an order: the method name followed by the quoted
	// subject values it received, so an account-scope test can assert exactly
	// which values reached the node.
	accountCalls []string

	// tradingConnections and tradingAccess are the venue connections and the
	// account grants the trading reads return.
	tradingConnections []domain.TradingConnection
	tradingAccess      []domain.TradingAccess

	checkResult domain.CheckResult
	checkProbes []domain.OrderProbe

	mcpAccess                  map[string]bool
	setMcpAccessCall           []setMcpAccessCall
	settings                   map[string]string
	setSettingCalls            []setSettingCall
	spotFundsLimitMode         domain.SpotFundsLimitModeState
	setSpotFundsLimitModeCalls []setSpotFundsLimitModeCall
	mdInstances                []domain.MarketDataInstance
	mdInstruments              map[string][]domain.MarketDataInstrument

	backupArchive                  backup.Archive
	backupScope                    backup.Scope
	backupCaller                   domain.Caller
	backupErr                      error
	restoreOpts                    backup.RestoreOptions
	restoreSummary                 backup.RestoreSummary
	restoreSink                    marketdata.Sink
	restoreErr                     error
	resetCaller                    domain.Caller
	resetSink                      marketdata.Sink
	resetErr                       error
	currentSink                    marketdata.Sink
	orders                         map[domain.ExternalID]domain.Order
	orderReviews                   map[domain.ExternalID]domain.OrderReview
	allOrders                      []domain.Order
	orderEvents                    map[domain.ExternalID][]domain.OrderEvent
	attestations                   map[domain.ExternalID]domain.EventAttestation
	nextOrderSeq                   byte
	nextEventSeq                   int
	submitResult                   *fwengine.OrderResult
	immediateResult                *fwengine.ImmediateResult
	execReports                    []domain.ExecutionReportInput
	execReportCallers              []domain.Caller
	submitErr                      error
	confirmErr                     error
	cancelErr                      error
	getOrderErr                    error
	persistAttestationErr          error
	skipAttestNewEvents            bool
	cancelNoop                     bool
	omitCancelEventStatus          bool
	omitExecutionReportEventStatus bool
	execReportNoop                 bool
	confirmCalls                   []string
	cancelCalls                    []string
	persistAttestationCalls        []domain.ExternalID
	auditCalls                     []store.AuditEntry
	auditErr                       error

	getAccountErr error

	// Canned list pages and the last filter each list method saw.
	orderRowsPage     store.OrderListPage
	balanceRowsPage   store.BalanceListPage
	policyRowsPage    store.PolicyListPage
	lastOrderFilter   store.OrderListFilter
	lastBalanceFilter store.BalanceListFilter
	lastPolicyFilter  store.PolicyListFilter

	lastAccountFilter    store.AccountListFilter
	lastTradeFilter      store.TradeListFilter
	lastAdjustmentFilter store.AdjustmentListFilter
	lastAuditFilter      store.AuditListFilter
	// auditFilters records every filter ListAuditFiltered saw, in call order,
	// so a test can tell the filtered audit read from the unfiltered one.
	auditFilters []domain.AuditFilter

	// lastGroupFilter is the last filter ListGroupRows saw; groupMembers maps
	// each group GetGroup finds to its member accounts.
	lastGroupFilter store.GroupListFilter
	groupMembers    map[string][]domain.Account
	// allTrades are the trades ListAllTrades returns, narrowed to the account
	// it is given as ListAllOrders narrows allOrders.
	allTrades []domain.Trade
	// countRestrictions records the account restriction every order count
	// received, in call order.
	countRestrictions []domain.AccountRestriction

	// getOrderCount counts GetOrder invocations; the order-resolving flows must
	// fetch the stored order at most once per operation.
	getOrderCount atomic.Int64
}

type fakeOrderTxnSnapshot struct {
	orders                  map[domain.ExternalID]domain.Order
	orderReviews            map[domain.ExternalID]domain.OrderReview
	orderEvents             map[domain.ExternalID][]domain.OrderEvent
	attestations            map[domain.ExternalID]domain.EventAttestation
	execReports             []domain.ExecutionReportInput
	confirmCalls            []string
	cancelCalls             []string
	persistAttestationCalls []domain.ExternalID
	nextOrderSeq            byte
	nextEventSeq            int
}

// recordCall appends one accountCalls entry: method and the quoted subjects.
func (n *fakeNode) recordCall(method string, subjects ...any) {
	call := method
	for _, subject := range subjects {
		call += fmt.Sprintf(" %q", subject)
	}
	n.accountCalls = append(n.accountCalls, call)
}

// newOrderExternalID returns a deterministic distinct external id for a fake
// order. Machine records are addressed by an opaque external id, not an integer,
// so the fake mints a fresh string id per submit from a monotonic seed.
func (n *fakeNode) newOrderExternalID() domain.ExternalID {
	n.nextOrderSeq++
	return domain.ExternalID(fmt.Sprintf("order-%d", n.nextOrderSeq))
}

// newEventExternalID mints a fresh non-zero external id for an order-history
// event, mirroring the store's per-event id contract: the attestation flow binds
// its envelope to the event's external id, so every fake event needs a unique
// non-zero handle.
func (n *fakeNode) newEventExternalID() domain.ExternalID {
	n.nextEventSeq++
	return domain.ExternalID(fmt.Sprintf("event-%d", n.nextEventSeq))
}

// appendEvent records one order-history event with a fresh external id, links it
// to its order, appends it to the event stream, and returns it. Every event the
// fake produces must carry a non-zero external id so the backend's attestation
// path can bind its envelope to that event.
func (n *fakeNode) appendEvent(
	orderID domain.ExternalID,
	typ domain.OrderEventType,
	payload domain.OrderEventPayload,
) domain.OrderEvent {
	if n.orderEvents == nil {
		n.orderEvents = make(map[domain.ExternalID][]domain.OrderEvent)
	}
	event := domain.OrderEvent{
		ExternalID: n.newEventExternalID(),
		Order:      orderID,
		Type:       typ,
		Payload:    payload,
	}
	n.orderEvents[orderID] = append(n.orderEvents[orderID], event)
	return event
}

func (n *fakeNode) snapshotOrderTxn() fakeOrderTxnSnapshot {
	reviews := make(map[domain.ExternalID]domain.OrderReview, len(n.orderReviews))
	for id, review := range n.orderReviews {
		reviews[id] = review
	}
	return fakeOrderTxnSnapshot{
		orders:                  cloneOrderMap(n.orders),
		orderReviews:            reviews,
		orderEvents:             cloneOrderEventMap(n.orderEvents),
		attestations:            cloneAttestationMap(n.attestations),
		execReports:             slices.Clone(n.execReports),
		confirmCalls:            slices.Clone(n.confirmCalls),
		cancelCalls:             slices.Clone(n.cancelCalls),
		persistAttestationCalls: slices.Clone(n.persistAttestationCalls),
		nextOrderSeq:            n.nextOrderSeq,
		nextEventSeq:            n.nextEventSeq,
	}
}

func (n *fakeNode) restoreOrderTxn(snapshot fakeOrderTxnSnapshot) {
	n.orders = snapshot.orders
	n.orderReviews = snapshot.orderReviews
	n.orderEvents = snapshot.orderEvents
	n.attestations = snapshot.attestations
	n.execReports = snapshot.execReports
	n.confirmCalls = snapshot.confirmCalls
	n.cancelCalls = snapshot.cancelCalls
	n.persistAttestationCalls = snapshot.persistAttestationCalls
	n.nextOrderSeq = snapshot.nextOrderSeq
	n.nextEventSeq = snapshot.nextEventSeq
}

func cloneOrderMap(
	in map[domain.ExternalID]domain.Order,
) map[domain.ExternalID]domain.Order {
	if in == nil {
		return nil
	}
	out := make(map[domain.ExternalID]domain.Order, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneOrderEventMap(
	in map[domain.ExternalID][]domain.OrderEvent,
) map[domain.ExternalID][]domain.OrderEvent {
	if in == nil {
		return nil
	}
	out := make(map[domain.ExternalID][]domain.OrderEvent, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

func cloneAttestationMap(
	in map[domain.ExternalID]domain.EventAttestation,
) map[domain.ExternalID]domain.EventAttestation {
	if in == nil {
		return nil
	}
	out := make(map[domain.ExternalID]domain.EventAttestation, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (n *fakeNode) attestEvent(
	ctx context.Context, event domain.OrderEvent, attest store.EventAttestor,
) error {
	if attest == nil {
		return nil
	}
	att, ok, err := attest(ctx, event)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf(
			"fake node: event %s has no attestation payload: %w",
			event.Type, domain.ErrInvalid,
		)
	}
	n.persistAttestationCalls = append(n.persistAttestationCalls, event.ExternalID)
	if n.persistAttestationErr != nil {
		return n.persistAttestationErr
	}
	if n.attestations == nil {
		n.attestations = make(map[domain.ExternalID]domain.EventAttestation)
	}
	n.attestations[event.ExternalID] = att
	return nil
}

func (n *fakeNode) attestNewEvents(
	ctx context.Context,
	orderID domain.ExternalID,
	start int,
	attest store.EventAttestor,
) error {
	if n.skipAttestNewEvents {
		return nil
	}
	events := n.orderEvents[orderID]
	for _, event := range events[start:] {
		if err := n.attestEvent(ctx, event, attest); err != nil {
			return err
		}
	}
	return nil
}

// eventExists reports whether any order carries an event with the given external
// id, so PersistEventAttestation can honour the node's "only when the event
// exists" write contract.
func (n *fakeNode) eventExists(eventID domain.ExternalID) bool {
	for _, events := range n.orderEvents {
		for i := range events {
			if events[i].ExternalID == eventID {
				return true
			}
		}
	}
	return false
}

type setMcpAccessCall struct {
	command string
	enabled bool
}

type setSettingCall struct {
	key    string
	value  string
	caller domain.Caller
}

type setSpotFundsLimitModeCall struct {
	mode   domain.SpotFundsLimitMode
	caller domain.Caller
}

type blockCall struct {
	account domain.AccountID
	blocked bool
	reason  string
}

func (n *fakeNode) Health(context.Context) (node.Health, error) {
	return node.Health{}, nil
}
func (n *fakeNode) EngineVersion() string { return n.version }
func (n *fakeNode) Realm() domain.RealmID { return domain.DefaultRealm }

func (n *fakeNode) ListAccounts(context.Context) ([]domain.Account, error) {
	return n.accounts, nil
}

func (n *fakeNode) ListAccountRows(
	_ context.Context, filter store.AccountListFilter,
) (store.AccountListPage, error) {
	n.lastAccountFilter = filter
	out := make([]store.AccountListRow, 0, len(n.accounts))
	for _, account := range n.accounts {
		restricted := filter.Restriction.Account
		if restricted != "" && account.Code != restricted {
			continue
		}
		out = append(out, store.AccountListRow{Account: account})
	}
	return store.AccountListPage{Rows: out, Total: len(out)}, nil
}

func (n *fakeNode) ExportBackup(
	_ context.Context, _ node.MutationKey,
	scope backup.Scope,
	caller domain.Caller,
) (backup.Archive, error) {
	n.backupScope = scope
	n.backupCaller = caller
	return n.backupArchive, n.backupErr
}

func (n *fakeNode) RestoreBackup(
	_ context.Context, _ node.MutationKey,
	archive backup.Archive,
	opts backup.RestoreOptions,
	_ domain.Caller,
) (backup.RestoreSummary, marketdata.Sink, error) {
	n.restoreOpts = opts
	summary := n.restoreSummary
	if summary.Applied == nil {
		summary = backup.NewSummary()
	}
	if n.restoreErr == nil {
		restoreMarketData := opts.Scope.All
		for _, section := range opts.Scope.Sections {
			if section == backup.SectionMarketData {
				restoreMarketData = true
				break
			}
		}
		if restoreMarketData {
			for _, restored := range archive.Data.MarketDataInstruments {
				key := restored.Instance.String()
				for index := range n.mdInstruments[key] {
					current := n.mdInstruments[key][index]
					if current.ExternalSymbol != restored.ExternalSymbol {
						continue
					}
					n.mdInstruments[key][index] = domain.MarketDataInstrument{
						Instance:       restored.Instance,
						ExternalSymbol: restored.ExternalSymbol,
						BaseAsset:      restored.BaseAsset,
						QuoteAsset:     restored.QuoteAsset,
						BaseAssetID:    current.BaseAssetID,
						QuoteAssetID:   current.QuoteAssetID,
						ManualPrice:    restored.ManualPrice,
						Enabled:        restored.Enabled,
					}
					break
				}
			}
		}
	}
	return summary, n.restoreSink, n.restoreErr
}

func (n *fakeNode) ResetDatabase(
	_ context.Context, _ node.MutationKey,
	caller domain.Caller,
) (marketdata.Sink, error) {
	n.resetCaller = caller
	return n.resetSink, n.resetErr
}

func (n *fakeNode) CurrentMarketDataSink() marketdata.Sink {
	return n.currentSink
}

func (n *fakeNode) ListAssets(context.Context) ([]domain.Asset, error) {
	return n.assets, nil
}

func (n *fakeNode) ListAssetRows(
	_ context.Context, _ store.AssetListFilter,
) (store.AssetListPage, error) {
	return store.AssetListPage{Rows: n.assets, Total: len(n.assets)}, nil
}

func (n *fakeNode) CreateAsset(
	_ context.Context, _ node.MutationKey, asset domain.Asset, _ domain.Caller,
) (domain.Asset, error) {
	n.createAssetCalls = append(n.createAssetCalls, asset)
	n.assets = append(n.assets, asset)
	return asset, nil
}

func (n *fakeNode) UpdateAsset(
	_ context.Context, _ node.MutationKey, oldCode string, asset domain.Asset, _ domain.Caller,
) (domain.Asset, error) {
	for i, a := range n.assets {
		if a.Code == oldCode {
			n.assets[i] = asset
			return asset, nil
		}
	}
	return domain.Asset{}, domain.ErrNotFound
}

func (n *fakeNode) ListAssetClasses(_ context.Context) ([]domain.AssetClass, error) {
	return n.assetClasses, nil
}

func (n *fakeNode) ListAssetClassRows(
	_ context.Context, _ store.AssetClassListFilter,
) (store.AssetClassListPage, error) {
	out := make([]store.AssetClassListRow, 0, len(n.assetClasses))
	for _, class := range n.assetClasses {
		out = append(out, store.AssetClassListRow{Class: class})
	}
	return store.AssetClassListPage{Rows: out, Total: len(out)}, nil
}

func (n *fakeNode) CreateAssetClass(
	_ context.Context, _ node.MutationKey, class domain.AssetClass, _ domain.Caller,
) (domain.AssetClass, error) {
	n.createAssetClassCalls = append(n.createAssetClassCalls, class)
	n.assetClasses = append(n.assetClasses, class)
	return class, nil
}

func (n *fakeNode) UpdateAssetClass(
	_ context.Context, _ node.MutationKey, oldCode string, class domain.AssetClass, _ domain.Caller,
) (domain.AssetClass, error) {
	for i, c := range n.assetClasses {
		if c.Code == oldCode {
			n.assetClasses[i] = class
			return class, nil
		}
	}
	return domain.AssetClass{}, domain.ErrNotFound
}

func (n *fakeNode) DeleteAssetClass(
	_ context.Context, _ node.MutationKey, code string, _ bool, _ domain.Caller,
) error {
	for i, c := range n.assetClasses {
		if c.Code == code {
			n.assetClasses = append(n.assetClasses[:i], n.assetClasses[i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) DeleteAsset(
	_ context.Context, _ node.MutationKey, code string, _ bool, _ domain.Caller,
) error {
	for i, a := range n.assets {
		if a.Code == code {
			n.assets = append(n.assets[:i], n.assets[i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) CreateAccount(
	_ context.Context, _ node.MutationKey, account domain.Account, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.Account, error) {
	n.recordCall("CreateAccount", account.Code)
	n.createCalls = append(n.createCalls, account)
	account.EngineAccountID = 1
	n.accounts = append(n.accounts, account)
	return account, nil
}

func (n *fakeNode) SetAccountArchived(
	_ context.Context, _ node.MutationKey, id domain.AccountID, change node.AccountStatusChange, _ domain.Caller,
) (domain.Account, marketdata.Sink, error) {
	n.recordCall("SetAccountArchived", id, change.Archived)
	return domain.Account{Code: id, Archived: change.Archived}, nil, nil
}

func (n *fakeNode) SetAccountBlocked(
	_ context.Context, _ node.MutationKey, account domain.AccountID, blocked bool, reason string,
	missing domain.MissingAccountPolicy, _ domain.Caller,
) (domain.Account, error) {
	n.recordCall("SetAccountBlocked", account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	n.blockCalls = append(n.blockCalls, blockCall{account, blocked, reason})
	return domain.Account{Code: account}, nil
}

func (n *fakeNode) GetAccountState(
	_ context.Context, code domain.AccountID,
) (domain.Account, node.AccountLimits, error) {
	n.recordCall("GetAccountState", code)
	if n.getAccountErr != nil {
		return domain.Account{}, node.AccountLimits{}, n.getAccountErr
	}
	return domain.Account{Code: code}, n.limits, nil
}

func (n *fakeNode) ListLimits(
	_ context.Context, account domain.AccountID,
) (node.AccountLimits, error) {
	n.recordCall("ListLimits", account)
	return n.limits, nil
}

func (n *fakeNode) ListPolicyRows(
	_ context.Context, filter store.PolicyListFilter,
) (store.PolicyListPage, error) {
	n.lastPolicyFilter = filter
	return n.policyRowsPage, nil
}

func (n *fakeNode) PutRateLimit(
	_ context.Context, _ node.MutationKey, limit domain.LimitRate, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.LimitRate, marketdata.Sink, error) {
	n.recordCall("PutRateLimit", limit.Account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	if n.putRateLimitHook != nil {
		n.putRateLimitHook()
	}
	n.putRateLimitCalls = append(n.putRateLimitCalls, limit)
	var err error
	n.limits.RateLimits, err = putFakeLimit(n.limits.RateLimits, limit, write)
	return limit, n.restoreSink, err
}

func (n *fakeNode) PutPositionLimit(
	_ context.Context, _ node.MutationKey, limit domain.LimitPosition, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.LimitPosition, marketdata.Sink, error) {
	n.recordCall("PutPositionLimit", limit.Account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	n.putPositionLimitCalls = append(n.putPositionLimitCalls, limit)
	var err error
	n.limits.PositionLimits, err = putFakeLimit(n.limits.PositionLimits, limit, write)
	return limit, n.restoreSink, err
}

func (n *fakeNode) PutOrderSizeLimit(
	_ context.Context, _ node.MutationKey, limit domain.LimitOrderSize, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.LimitOrderSize, marketdata.Sink, error) {
	n.recordCall("PutOrderSizeLimit", limit.Account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	if n.putOrderSizeLimitHook != nil {
		n.putOrderSizeLimitHook()
	}
	n.putOrderSizeLimitCalls = append(n.putOrderSizeLimitCalls, limit)
	var err error
	n.limits.OrderSizeLimits, err = putFakeLimit(n.limits.OrderSizeLimits, limit, write)
	return limit, n.restoreSink, err
}

func (n *fakeNode) PutSpotFundsPnlBoundsLimit(
	_ context.Context, _ node.MutationKey, limit domain.LimitSpotFundsPnlBounds, write domain.LimitWrite,
	missing domain.MissingAccountPolicy, _ domain.Caller,
) (domain.LimitSpotFundsPnlBounds, marketdata.Sink, error) {
	n.recordCall(
		"PutSpotFundsPnlBoundsLimit", limit.Account, limit.AccountGroup, missing,
	)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	n.putSpotFundsPnlBoundsLimitCalls = append(
		n.putSpotFundsPnlBoundsLimitCalls,
		limit,
	)
	var err error
	n.limits.SpotFundsPnlBoundsLimits, err = putFakeLimit(n.limits.SpotFundsPnlBoundsLimits, limit, write)
	return limit, n.restoreSink, err
}

func putFakeLimit[Limit domain.KeyedLimit](rows []Limit, limit Limit, write domain.LimitWrite) ([]Limit, error) {
	key, err := limit.Key()
	if err != nil {
		return rows, err
	}
	index := -1
	for i, row := range rows {
		storedKey, err := row.Key()
		if err != nil {
			return rows, err
		}
		if storedKey == key {
			index = i
			break
		}
	}
	if err := write.Validate(); err != nil {
		return rows, err
	}
	if write == domain.LimitWriteAdd && index >= 0 {
		return rows, domain.ErrLimitExists
	}
	if write == domain.LimitWriteChange && index < 0 {
		return rows, domain.ErrNotFound
	}
	if index < 0 {
		return append(rows, limit), nil
	}
	rows[index] = limit
	return rows, nil
}

func (n *fakeNode) DeleteLimit(
	_ context.Context, _ node.MutationKey, target node.LimitTarget, _ domain.Caller,
) (marketdata.Sink, error) {
	n.recordCall("DeleteLimit", target.Account, target.AccountGroup)
	n.deleteLimitCalls = append(n.deleteLimitCalls, target)
	return n.restoreSink, nil
}

func (n *fakeNode) SetAccountGroup(
	_ context.Context, _ node.MutationKey, account domain.AccountID, group string,
	missing domain.MissingAccountPolicy, _ domain.Caller,
) (domain.Account, error) {
	n.recordCall("SetAccountGroup", account, group, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	return domain.Account{Code: account}, nil
}

func (n *fakeNode) SetAccountCurrency(
	_ context.Context, _ node.MutationKey, account domain.AccountID, _ string, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.Account, error) {
	n.recordCall("SetAccountCurrency", account)
	return domain.Account{Code: account}, nil
}

func (n *fakeNode) SetAccountNotes(
	_ context.Context, _ node.MutationKey, account domain.AccountID, _ string, _ domain.Caller,
) (domain.Account, error) {
	n.recordCall("SetAccountNotes", account)
	return domain.Account{Code: account}, nil
}

func (n *fakeNode) UpdateAccount(
	_ context.Context, _ node.MutationKey,
	oldID domain.AccountID,
	account domain.Account,
	_ domain.Caller,
) (domain.Account, error) {
	n.recordCall("UpdateAccount", oldID)
	return account, nil
}

func (n *fakeNode) DeleteAccount(
	_ context.Context, _ node.MutationKey, account domain.AccountID, _ bool, _ domain.Caller,
) error {
	n.recordCall("DeleteAccount", account)
	return nil
}

func (n *fakeNode) CreateGroup(
	_ context.Context, _ node.MutationKey, group domain.AccountGroup, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.AccountGroup, error) {
	n.recordCall("CreateGroup", group.Code)
	group.EngineGroupID = 1
	return group, nil
}

func (n *fakeNode) ListGroups(context.Context) ([]domain.AccountGroup, error) {
	return nil, nil
}

func (n *fakeNode) ListGroupRows(
	_ context.Context, filter store.GroupListFilter,
) (store.GroupListPage, error) {
	n.lastGroupFilter = filter
	return store.GroupListPage{}, nil
}

func (n *fakeNode) GetGroup(
	_ context.Context, code string,
) (domain.AccountGroup, []domain.Account, bool, error) {
	n.recordCall("GetGroup", code)
	members, ok := n.groupMembers[code]
	if !ok {
		return domain.AccountGroup{}, nil, false, nil
	}
	return domain.AccountGroup{Code: code}, members, true, nil
}

func (n *fakeNode) SetGroupNotes(
	_ context.Context, _ node.MutationKey, code string, _ string, _ domain.Caller,
) (domain.AccountGroup, error) {
	n.recordCall("SetGroupNotes", code)
	return domain.AccountGroup{Code: code}, nil
}

func (n *fakeNode) SetGroupCurrency(
	_ context.Context, _ node.MutationKey, code string, _ string, _ domain.Caller, missingAsset domain.MissingAssetPolicy,
) (domain.AccountGroup, error) {
	n.recordCall("SetGroupCurrency", code)
	return domain.AccountGroup{Code: code}, nil
}

func (n *fakeNode) SetDefaultGroupCurrency(
	context.Context, node.MutationKey, string, domain.Caller, domain.MissingAssetPolicy,
) error {
	n.recordCall("SetDefaultGroupCurrency")
	return nil
}

func (n *fakeNode) UpdateGroup(
	_ context.Context, _ node.MutationKey,
	oldCode string,
	group domain.AccountGroup,
	_ domain.Caller,
) (domain.AccountGroup, error) {
	n.recordCall("UpdateGroup", oldCode)
	return group, nil
}

func (n *fakeNode) SetGroupBlocked(
	_ context.Context, _ node.MutationKey, code string, _ bool, _ string, _ domain.Caller,
) (domain.AccountGroup, error) {
	n.recordCall("SetGroupBlocked", code)
	return domain.AccountGroup{Code: code}, nil
}

func (n *fakeNode) DeleteGroup(
	_ context.Context, _ node.MutationKey, code string, _ bool, _ domain.Caller,
) error {
	n.recordCall("DeleteGroup", code)
	return nil
}

func (n *fakeNode) ApplyAdjustment(
	_ context.Context, _ node.MutationKey, account domain.AccountID, externalID domain.ExternalID,
	req domain.AdjustmentRequest, missing domain.MissingAccountPolicy,
	caller domain.Caller,
	_ domain.MissingAssetPolicy,
) (domain.AccountAdjustmentRecord, error) {
	n.recordCall("ApplyAdjustment", account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	n.adjustmentExternalIDs = append(n.adjustmentExternalIDs, externalID)
	if n.adjustmentErr != nil {
		return domain.AccountAdjustmentRecord{}, n.adjustmentErr
	}
	id := externalID
	if id.IsZero() {
		id = n.newOrderExternalID()
	}
	return domain.AccountAdjustmentRecord{
		ExternalID: id,
		Account:    account,
		Source:     caller.Source,
		Principal:  caller.Principal,
		Request:    req,
		Asset:      req.Asset,
		Accepted:   &domain.AdjustmentOutcomeAccepted{},
	}, nil
}

func (n *fakeNode) SetBalanceRealizedPnl(
	_ context.Context, _ node.MutationKey, account domain.AccountID, asset string, realizedPnl string,
	missing domain.MissingAccountPolicy, _ domain.Caller,
	_ domain.MissingAssetPolicy,
) (domain.Balance, error) {
	n.recordCall("SetBalanceRealizedPnl", account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	return domain.Balance{
		Account:     account,
		Asset:       asset,
		RealizedPnl: realizedPnl,
	}, nil
}

func (n *fakeNode) ListBalances(
	context.Context, domain.AccountID, string,
) ([]domain.Balance, error) {
	return nil, nil
}

func (n *fakeNode) ListBalanceRows(
	_ context.Context, filter store.BalanceListFilter,
) (store.BalanceListPage, error) {
	n.lastBalanceFilter = filter
	return n.balanceRowsPage, nil
}

func (n *fakeNode) GetBalance(
	context.Context, domain.AccountID, string,
) (domain.Balance, bool, error) {
	return domain.Balance{}, false, nil
}

func (n *fakeNode) ListAdjustments(
	_ context.Context, account domain.AccountID, _ domain.Source, _ int,
) ([]domain.AccountAdjustmentRecord, error) {
	n.recordCall("ListAdjustments", account)
	return nil, nil
}

func (n *fakeNode) ListAdjustmentRows(
	_ context.Context, filter store.AdjustmentListFilter,
) (store.AdjustmentListPage, error) {
	n.lastAdjustmentFilter = filter
	return store.AdjustmentListPage{}, nil
}

// recordedOrderExternalID models the store's supplied-or-generated contract: a
// caller-supplied (non-zero) order external id is used verbatim, else a fresh id
// is minted. This keeps the fake faithful to the node submission contract, so a
// backend test can prove the id is threaded create-once and the returned id
// matches.
func (n *fakeNode) recordedOrderExternalID(o domain.Order) domain.ExternalID {
	if !o.ExternalID.IsZero() {
		return o.ExternalID
	}
	return n.newOrderExternalID()
}

// recordRejected stores the rejected order and its pre_trade_rejected event,
// mirroring the real node's final persisted state so the reject verdict is
// durable and its first reject is readable by GetOrder.
func (n *fakeNode) recordRejected(order domain.Order, rejects []domain.OrderReject) {
	order.Status = domain.OrderStatusRejected
	n.orders[order.ExternalID] = order
	payload := domain.OrderEventPayload{}
	if len(rejects) > 0 {
		r := rejects[0]
		payload.RejectCode = r.Code
		payload.RejectScope = r.Scope
		payload.RejectPolicy = r.Policy
		payload.RejectReason = r.Reason
		payload.RejectDetails = r.Details
	}
	n.appendEvent(order.ExternalID, domain.OrderEventPreTradeRejected, payload)
}

func (n *fakeNode) submitOrder(
	_ context.Context, o domain.Order,
	missing domain.MissingAccountPolicy, caller domain.Caller,
) (domain.Order, error) {
	n.recordCall("SubmitOrder", o.Account, missing)
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	if n.submitErr != nil {
		return domain.Order{}, n.submitErr
	}
	order := o
	order.ExternalID = n.recordedOrderExternalID(o)
	if _, exists := n.orders[order.ExternalID]; exists {
		return domain.Order{}, fmt.Errorf(
			"fake node: order %q already exists: %w",
			order.ExternalID,
			domain.ErrAlreadyExists,
		)
	}
	order.Source = caller.Source
	order.Principal = caller.Principal
	verdict := domain.VerdictAccept
	if n.submitResult != nil {
		verdict = n.submitResult.Verdict
	}
	switch verdict {
	case domain.VerdictReview:
		order.Status = domain.OrderStatusAwaitingReview
		if n.orderReviews == nil {
			n.orderReviews = make(map[domain.ExternalID]domain.OrderReview)
		}
		held, err := domain.ReviewMarksHeld(n.submitResult.Reviews)
		if err != nil {
			return domain.Order{}, err
		}
		n.orderReviews[order.ExternalID] = domain.OrderReview{Mode: domain.SubmitModeHold, Held: held}
		order.Leaves, order.ReservedQuantity, order.Lock = "0", "0", nil
		if held {
			order.Leaves, order.ReservedQuantity = order.AmountValue, order.AmountValue
			order.Lock = slices.Clone(n.submitResult.Lock)
		}
		n.orders[order.ExternalID] = order
		n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
		n.appendEvent(order.ExternalID, domain.OrderEventPreTradeReview, domain.OrderEventPayload{})
	case domain.VerdictReject:
		n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
		n.recordRejected(order, n.submitResult.Rejects)
		order = n.orders[order.ExternalID]
	case domain.VerdictAccept:
		n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
		order.Status = domain.OrderStatusCommitted
		if n.submitResult != nil {
			order.Lock = slices.Clone(n.submitResult.Lock)
		}
		n.orders[order.ExternalID] = order
		n.appendEvent(order.ExternalID, domain.OrderEventPreTradeAccepted, domain.OrderEventPayload{})
		n.appendEvent(order.ExternalID, domain.OrderEventCommitted, domain.OrderEventPayload{})
	default:
		return domain.Order{}, fmt.Errorf("fake node: unknown order verdict %q", verdict)
	}
	return order, nil
}

func (n *fakeNode) SubmitOrder(ctx context.Context, _ node.MutationKey, o domain.Order, missing domain.MissingAccountPolicy,
	caller domain.Caller, destination *domain.TradingDestination) (node.OrderOutcome, error) {
	var build func(domain.Order, fwengine.OrderResult) store.EventAttestor
	if n.attestor != nil && !o.DropCopy {
		attest, err := n.attestor(ctx, n, node.OrderOperation{RequestType: domain.AttestationRequestSubmit,
			Mode: domain.SubmitModeHold, Caller: caller, Order: o.ExternalID})
		if err != nil {
			return node.OrderOutcome{}, err
		}
		build = func(o domain.Order, result fwengine.OrderResult) store.EventAttestor {
			return attest(o, node.OrderDecision{Verdict: result.Verdict, Rejects: result.Rejects,
				Reviews: result.Reviews, SettlementLockPrice: result.SettlementLockPrice})
		}
	}
	order, result, err := n.submitOrderWithAttestor(ctx, o, missing, caller, destination, build)
	if err != nil {
		return node.OrderOutcome{}, err
	}
	out := node.OrderOutcome{Order: order, Verdict: result.Verdict, Rejects: result.Rejects, Reviews: result.Reviews}
	for _, event := range n.orderEvents[order.ExternalID] {
		att, ok := n.attestations[event.ExternalID]
		event.Attestation = &att
		if ok && att.RequestType == domain.AttestationRequestSubmit &&
			(event.Type == domain.OrderEventPreTradeAccepted || event.Type == domain.OrderEventPreTradeReview || event.Type == domain.OrderEventPreTradeRejected) {
			out.AttestedEvent = &event
		}
	}
	return out, nil
}

func (n *fakeNode) submitOrderWithAttestor(
	ctx context.Context,
	o domain.Order,
	missing domain.MissingAccountPolicy,
	caller domain.Caller,
	destination *domain.TradingDestination,
	attestFor func(domain.Order, fwengine.OrderResult) store.EventAttestor,
) (domain.Order, fwengine.OrderResult, error) {
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[o.ExternalID])
	order, err := n.submitOrder(ctx, o, missing, caller)
	if err != nil {
		return domain.Order{}, fwengine.OrderResult{}, err
	}
	if o.ExternalID.IsZero() {
		before = 0
	}
	if review, ok := n.orderReviews[order.ExternalID]; ok {
		review.Destination = destination
		n.orderReviews[order.ExternalID] = review
	}
	result := fwengine.OrderResult{
		Verdict:             domain.VerdictAccept,
		SettlementLockPrice: "100",
	}
	if n.submitResult != nil {
		result = *n.submitResult
	}
	var attest store.EventAttestor
	if attestFor != nil {
		attest = attestFor(order, result)
	}
	if err := n.attestNewEvents(ctx, order.ExternalID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return domain.Order{}, fwengine.OrderResult{}, err
	}
	return order, result, nil
}

func (n *fakeNode) submitImmediate(
	_ context.Context, o domain.Order,
	missing domain.MissingAccountPolicy, _ domain.Caller,
) (domain.Order, fwengine.ImmediateResult, error) {
	if o.Price == "" {
		return domain.Order{}, fwengine.ImmediateResult{},
			domain.NewValidationError("/price", "required",
				"fake node: immediate order has no price")
	}
	n.missingAccountCalls = append(n.missingAccountCalls, missing)
	if n.submitErr != nil {
		return domain.Order{}, fwengine.ImmediateResult{}, n.submitErr
	}
	order := o
	order.ExternalID = n.recordedOrderExternalID(o)
	if n.immediateResult != nil {
		switch n.immediateResult.Verdict {
		case domain.VerdictReview:
			order.Status = domain.OrderStatusAwaitingReview
			if n.orderReviews == nil {
				n.orderReviews = make(map[domain.ExternalID]domain.OrderReview)
			}
			held, err := domain.ReviewMarksHeld(n.immediateResult.Reviews)
			if err != nil {
				return domain.Order{}, fwengine.ImmediateResult{}, err
			}
			n.orderReviews[order.ExternalID] = domain.OrderReview{Mode: domain.SubmitModeImmediate, Held: held}
			order.Leaves, order.ReservedQuantity, order.Lock = "0", "0", nil
			if held {
				order.Leaves, order.ReservedQuantity = order.AmountValue, order.AmountValue
				order.Lock = slices.Clone(n.immediateResult.Lock)
			}
			n.orders[order.ExternalID] = order
			n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
			n.appendEvent(order.ExternalID, domain.OrderEventPreTradeReview, domain.OrderEventPayload{})
			return order, *n.immediateResult, nil
		case domain.VerdictReject:
			n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
			n.recordRejected(order, n.immediateResult.Rejects)
			return n.orders[order.ExternalID], *n.immediateResult, nil
		case domain.VerdictAccept:
			n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
		default:
			return domain.Order{}, fwengine.ImmediateResult{},
				fmt.Errorf("fake node: unknown immediate verdict %q", n.immediateResult.Verdict)
		}
		order.Status = domain.OrderStatusFilled
		order.Lock = n.immediateResult.Lock
		n.orders[order.ExternalID] = order
		n.appendEvent(order.ExternalID, domain.OrderEventPreTradeAccepted, domain.OrderEventPayload{})
		return order, completeFakeImmediateResult(order, *n.immediateResult), nil
	}
	n.appendEvent(order.ExternalID, domain.OrderEventSubmitted, domain.OrderEventPayload{})
	order.Status = domain.OrderStatusFilled
	n.orders[order.ExternalID] = order
	n.appendEvent(order.ExternalID, domain.OrderEventPreTradeAccepted, domain.OrderEventPayload{})
	return order, completeFakeImmediateResult(order, fwengine.ImmediateResult{
		Verdict:             domain.VerdictAccept,
		SettlementLockPrice: "100",
		TradePrice:          o.Price,
		FillQuantity:        o.AmountValue,
	}), nil
}

// completeFakeImmediateResult completes an accepted result only.
func completeFakeImmediateResult(
	order domain.Order, result fwengine.ImmediateResult,
) fwengine.ImmediateResult {
	if result.FillQuantity == "" {
		result.FillQuantity = order.AmountValue
	}
	if result.TradePrice == "" {
		result.TradePrice = order.Price
	}
	if result.ExecutionReport == nil {
		result.ExecutionReport = domain.ExecutionReportRequestFromInput(
			domain.ExecutionReportInput{
				ExternalID:     mdID("immediate-report-" + order.ExternalID.String()),
				BaseAsset:      order.BaseAsset,
				QuoteAsset:     order.QuoteAsset,
				FillQuantity:   result.FillQuantity,
				FillPrice:      result.TradePrice,
				LeavesQuantity: "0",
				LockPrice:      result.SettlementLockPrice,
				Order:          order.ExternalID,
				Account:        order.Account,
				Side:           order.Side,
				OrderStatus:    domain.OrderStatusFilled,
			},
		)
	}
	if result.Persistence == nil {
		result.Persistence = &fwengine.ExecutionReportPersistence{
			Trade: &domain.Trade{
				Order:      order.ExternalID,
				Account:    order.Account,
				BaseAsset:  order.BaseAsset,
				QuoteAsset: order.QuoteAsset,
				Side:       order.Side,
				Quantity:   result.FillQuantity,
				Price:      result.TradePrice,
				LockPrice:  result.SettlementLockPrice,
			},
			OrderStatus: domain.OrderStatusFilled,
			Leaves:      "0",
			Blocks:      result.Blocks,
		}
	}
	return result
}

func (n *fakeNode) SubmitImmediate(ctx context.Context, _ node.MutationKey, o domain.Order, missing domain.MissingAccountPolicy,
	caller domain.Caller, destination *domain.TradingDestination) (node.OrderOutcome, fwengine.ImmediateResult, error) {
	var build func(domain.Order, fwengine.ImmediateResult) store.EventAttestor
	if n.attestor != nil && !o.DropCopy {
		attest, err := n.attestor(ctx, n, node.OrderOperation{RequestType: domain.AttestationRequestSubmit,
			Mode: domain.SubmitModeImmediate, Caller: caller, Order: o.ExternalID})
		if err != nil {
			return node.OrderOutcome{}, fwengine.ImmediateResult{}, err
		}
		build = func(o domain.Order, result fwengine.ImmediateResult) store.EventAttestor {
			return attest(o, node.OrderDecision{Verdict: result.Verdict, Rejects: result.Rejects,
				Reviews: result.Reviews, SettlementLockPrice: result.SettlementLockPrice, Persistence: result.Persistence})
		}
	}
	order, result, err := n.submitImmediateWithAttestor(ctx, o, missing, caller, destination, build)
	if err != nil {
		return node.OrderOutcome{}, fwengine.ImmediateResult{}, err
	}
	out := node.OrderOutcome{Order: order, Verdict: result.Verdict, Rejects: result.Rejects, Reviews: result.Reviews}
	for _, event := range n.orderEvents[order.ExternalID] {
		att, ok := n.attestations[event.ExternalID]
		event.Attestation = &att
		if ok && att.RequestType == domain.AttestationRequestSubmit &&
			(event.Type == domain.OrderEventPreTradeAccepted || event.Type == domain.OrderEventPreTradeReview || event.Type == domain.OrderEventPreTradeRejected) {
			out.AttestedEvent = &event
		}
	}
	return out, result, nil
}

func (n *fakeNode) submitImmediateWithAttestor(
	ctx context.Context,
	o domain.Order,
	missing domain.MissingAccountPolicy,
	caller domain.Caller,
	destination *domain.TradingDestination,
	attestFor func(domain.Order, fwengine.ImmediateResult) store.EventAttestor,
) (domain.Order, fwengine.ImmediateResult, error) {
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[o.ExternalID])
	order, result, err := n.submitImmediate(ctx, o, missing, caller)
	if err != nil {
		return domain.Order{}, fwengine.ImmediateResult{}, err
	}
	if review, ok := n.orderReviews[order.ExternalID]; ok {
		review.Destination = destination
		n.orderReviews[order.ExternalID] = review
	}
	if result.Verdict == domain.VerdictAccept {
		n.appendEvent(order.ExternalID, domain.OrderEventCommitted, domain.OrderEventPayload{})
		n.appendEvent(order.ExternalID, domain.OrderEventFill, domain.OrderEventPayload{
			FillQuantity:    result.FillQuantity,
			FillPrice:       result.TradePrice,
			FillLockPrice:   result.SettlementLockPrice,
			LeavesQuantity:  "0",
			OrderStatus:     string(domain.OrderStatusFilled),
			ExecutionReport: result.ExecutionReport,
		})
	}
	if o.ExternalID.IsZero() {
		before = 0
	}
	var attest store.EventAttestor
	if attestFor != nil {
		attest = attestFor(order, result)
	}
	if err := n.attestNewEvents(ctx, order.ExternalID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return domain.Order{}, fwengine.ImmediateResult{}, err
	}
	return order, result, nil
}

func (n *fakeNode) reviewOrder(orderID domain.ExternalID) (domain.Order, domain.OrderReview, error) {
	order, ok := n.orders[orderID]
	if !ok {
		return domain.Order{}, domain.OrderReview{}, domain.ErrNotFound
	}
	if err := domain.RequireOrderAwaitingReview(order.Status); err != nil {
		return domain.Order{}, domain.OrderReview{}, err
	}
	review, ok := n.orderReviews[orderID]
	if !ok {
		return domain.Order{}, domain.OrderReview{}, fmt.Errorf("fake node: awaiting order has no review")
	}
	return order, review, nil
}

func (n *fakeNode) ForceOrderReview(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, caller domain.Caller,
) (node.OrderOutcome, fwengine.OrderResult, error) {
	var outcome node.OrderOutcome
	factory, err := n.reviewAttestor(ctx, id, caller, domain.AttestationRequestReviewForce, &outcome)
	if err != nil {
		return node.OrderOutcome{}, fwengine.OrderResult{}, err
	}
	var decision fwengine.OrderResult
	build := func(o domain.Order, r fwengine.OrderResult) store.EventAttestor {
		return factory(o, node.OrderDecision{Verdict: r.Verdict, Rejects: r.Rejects, Reviews: r.Reviews,
			SettlementLockPrice: r.SettlementLockPrice})
	}
	outcome.Order, decision, err = n.forceOrderReviewWithAttestor(ctx, id, caller, build)
	if err != nil {
		return node.OrderOutcome{}, fwengine.OrderResult{}, err
	}
	return outcome, decision, nil
}

func (n *fakeNode) forceOrderReviewWithAttestor(
	ctx context.Context, orderID domain.ExternalID, _ domain.Caller,
	attestFor func(domain.Order, fwengine.OrderResult) store.EventAttestor,
) (domain.Order, fwengine.OrderResult, error) {
	n.recordCall("ForceOrderReview", orderID)
	return n.decideOrderReview(ctx, orderID, attestFor, true)
}

func (n *fakeNode) ForceImmediateReview(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, caller domain.Caller,
) (node.OrderOutcome, fwengine.ImmediateResult, error) {
	var outcome node.OrderOutcome
	factory, err := n.reviewAttestor(ctx, id, caller, domain.AttestationRequestReviewForce, &outcome)
	if err != nil {
		return node.OrderOutcome{}, fwengine.ImmediateResult{}, err
	}
	var decision fwengine.ImmediateResult
	build := func(o domain.Order, r fwengine.ImmediateResult) store.EventAttestor {
		return factory(o, node.OrderDecision{Verdict: r.Verdict, Rejects: r.Rejects, Reviews: r.Reviews,
			SettlementLockPrice: r.SettlementLockPrice, Persistence: r.Persistence})
	}
	outcome.Order, decision, err = n.forceImmediateReviewWithAttestor(ctx, id, caller, build)
	if err != nil {
		return node.OrderOutcome{}, fwengine.ImmediateResult{}, err
	}
	return outcome, decision, nil
}

func (n *fakeNode) forceImmediateReviewWithAttestor(
	ctx context.Context, orderID domain.ExternalID, _ domain.Caller,
	attestFor func(domain.Order, fwengine.ImmediateResult) store.EventAttestor,
) (domain.Order, fwengine.ImmediateResult, error) {
	n.recordCall("ForceImmediateReview", orderID)
	return n.decideImmediateReview(ctx, orderID, attestFor, true)
}

func (n *fakeNode) reviewAttestor(ctx context.Context, id domain.ExternalID, caller domain.Caller,
	request domain.AttestationRequestType, result *node.OrderOutcome) (node.OrderAttestor, error) {
	detail, err := n.readOrder(id)
	if err != nil {
		return nil, err
	}
	factory, err := n.attestor(ctx, n, node.OrderOperation{RequestType: request, Order: id, Caller: caller, Recorded: &detail})
	if err != nil {
		return nil, err
	}
	return func(o domain.Order, d node.OrderDecision) store.EventAttestor {
		attest := factory(o, d)
		return func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
			att, ok, err := attest(ctx, event)
			if err == nil && ok && att.RequestType == request &&
				(event.Type == domain.OrderEventCancelled || event.Type == domain.OrderEventPreTradeAccepted || event.Type == domain.OrderEventPreTradeRejected) {
				event.Attestation = &att
				result.AttestedEvent = &event
			}
			return att, ok, err
		}
	}, nil
}

func (n *fakeNode) ConfirmOrderReview(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, caller domain.Caller,
) (node.OrderOutcome, fwengine.OrderResult, error) {
	var outcome node.OrderOutcome
	factory, err := n.reviewAttestor(ctx, id, caller, domain.AttestationRequestReviewConfirm, &outcome)
	if err != nil {
		return node.OrderOutcome{}, fwengine.OrderResult{}, err
	}
	var decision fwengine.OrderResult
	build := func(o domain.Order, r fwengine.OrderResult) store.EventAttestor {
		return factory(o, node.OrderDecision{Verdict: r.Verdict, Rejects: r.Rejects, Reviews: r.Reviews,
			SettlementLockPrice: r.SettlementLockPrice})
	}
	outcome.Order, decision, err = n.confirmOrderReviewWithAttestor(ctx, id, caller, build)
	if err != nil {
		return node.OrderOutcome{}, fwengine.OrderResult{}, err
	}
	return outcome, decision, nil
}

func (n *fakeNode) confirmOrderReviewWithAttestor(
	ctx context.Context, orderID domain.ExternalID, caller domain.Caller,
	attestFor func(domain.Order, fwengine.OrderResult) store.EventAttestor,
) (domain.Order, fwengine.OrderResult, error) {
	n.recordCall("ConfirmOrderReview", orderID)
	return n.decideOrderReview(ctx, orderID, attestFor, false)
}

func (n *fakeNode) decideOrderReview(
	ctx context.Context, orderID domain.ExternalID,
	attestFor func(domain.Order, fwengine.OrderResult) store.EventAttestor,
	force bool,
) (domain.Order, fwengine.OrderResult, error) {
	order, review, err := n.reviewOrder(orderID)
	if err != nil {
		return domain.Order{}, fwengine.OrderResult{}, err
	}
	if force && (review.Mode != domain.SubmitModeHold || !review.Held) {
		return domain.Order{}, fwengine.OrderResult{}, fmt.Errorf("fake node: force requires a held hold-mode review: %w", domain.ErrConflict)
	}
	if !force && review.Mode != domain.SubmitModeHold {
		return domain.Order{}, fwengine.OrderResult{}, fmt.Errorf("order review mode %q does not match %q: %w", review.Mode, domain.SubmitModeHold, domain.ErrConflict)
	}
	if n.confirmErr != nil {
		return domain.Order{}, fwengine.OrderResult{}, n.confirmErr
	}
	result := fwengine.OrderResult{Verdict: domain.VerdictAccept}
	if !force && n.submitResult != nil {
		result = *n.submitResult
	}
	if result.Verdict != domain.VerdictAccept && result.Verdict != domain.VerdictReject {
		return domain.Order{}, fwengine.OrderResult{}, fmt.Errorf("fake node: confirmed review returned %q", result.Verdict)
	}
	waiting := order
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[orderID])
	if result.Verdict == domain.VerdictAccept {
		order.Status = domain.OrderStatusCommitted
		// A held review reserved at submit time; deciding it makes no second
		// reservation, so the stored leaves, reserved quantity and lock stay.
		if review.Held {
			result.Lock = slices.Clone(order.Lock)
			result.SettlementLockPrice = string(order.Lock)
		} else {
			order.Lock = slices.Clone(result.Lock)
			order.Leaves, order.ReservedQuantity = order.AmountValue, order.AmountValue
		}
		delete(n.orderReviews, orderID)
		n.appendEvent(orderID, domain.OrderEventPreTradeAccepted, domain.OrderEventPayload{})
		n.appendEvent(orderID, domain.OrderEventCommitted, domain.OrderEventPayload{})
	} else {
		n.appendEvent(orderID, domain.OrderEventPreTradeRejected, domain.OrderEventPayload{Rejects: result.Rejects})
	}
	n.orders[orderID] = order
	var attest store.EventAttestor
	if attestFor != nil {
		attest = attestFor(waiting, result)
	}
	if err := n.attestNewEvents(ctx, orderID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return domain.Order{}, fwengine.OrderResult{}, err
	}
	return order, result, nil
}

func (n *fakeNode) ConfirmImmediateReview(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, caller domain.Caller,
) (node.OrderOutcome, fwengine.ImmediateResult, error) {
	var outcome node.OrderOutcome
	factory, err := n.reviewAttestor(ctx, id, caller, domain.AttestationRequestReviewConfirm, &outcome)
	if err != nil {
		return node.OrderOutcome{}, fwengine.ImmediateResult{}, err
	}
	var decision fwengine.ImmediateResult
	build := func(o domain.Order, r fwengine.ImmediateResult) store.EventAttestor {
		return factory(o, node.OrderDecision{Verdict: r.Verdict, Rejects: r.Rejects, Reviews: r.Reviews,
			SettlementLockPrice: r.SettlementLockPrice, Persistence: r.Persistence})
	}
	outcome.Order, decision, err = n.confirmImmediateReviewWithAttestor(ctx, id, caller, build)
	if err != nil {
		return node.OrderOutcome{}, fwengine.ImmediateResult{}, err
	}
	return outcome, decision, nil
}

func (n *fakeNode) confirmImmediateReviewWithAttestor(
	ctx context.Context, orderID domain.ExternalID, caller domain.Caller,
	attestFor func(domain.Order, fwengine.ImmediateResult) store.EventAttestor,
) (domain.Order, fwengine.ImmediateResult, error) {
	n.recordCall("ConfirmImmediateReview", orderID)
	return n.decideImmediateReview(ctx, orderID, attestFor, false)
}

func (n *fakeNode) decideImmediateReview(
	ctx context.Context, orderID domain.ExternalID,
	attestFor func(domain.Order, fwengine.ImmediateResult) store.EventAttestor,
	force bool,
) (domain.Order, fwengine.ImmediateResult, error) {
	order, review, err := n.reviewOrder(orderID)
	if err != nil {
		return domain.Order{}, fwengine.ImmediateResult{}, err
	}
	if force && (review.Mode != domain.SubmitModeImmediate || !review.Held) {
		return domain.Order{}, fwengine.ImmediateResult{}, fmt.Errorf("fake node: force requires a held immediate review: %w", domain.ErrConflict)
	}
	if !force && review.Mode != domain.SubmitModeImmediate {
		return domain.Order{}, fwengine.ImmediateResult{}, fmt.Errorf("order review mode %q does not match %q: %w", review.Mode, domain.SubmitModeImmediate, domain.ErrConflict)
	}
	if n.confirmErr != nil {
		return domain.Order{}, fwengine.ImmediateResult{}, n.confirmErr
	}
	result := fwengine.ImmediateResult{Verdict: domain.VerdictAccept, TradePrice: order.Price, FillQuantity: order.AmountValue}
	if !force && n.immediateResult != nil {
		result = *n.immediateResult
	}
	if result.Verdict != domain.VerdictAccept && result.Verdict != domain.VerdictReject {
		return domain.Order{}, fwengine.ImmediateResult{}, fmt.Errorf("fake node: confirmed review returned %q", result.Verdict)
	}
	waiting := order
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[orderID])
	if result.Verdict == domain.VerdictAccept {
		if review.Held {
			result.Lock = slices.Clone(order.Lock)
			result.SettlementLockPrice = string(order.Lock)
			result.FillQuantity = order.ReservedQuantity
		}
		order.Status, order.Leaves, order.ReservedQuantity = domain.OrderStatusFilled, "0", "0"
		order.Lock = slices.Clone(result.Lock)
		result = completeFakeImmediateResult(order, result)
		delete(n.orderReviews, orderID)
		n.appendEvent(orderID, domain.OrderEventPreTradeAccepted, domain.OrderEventPayload{})
		n.appendEvent(orderID, domain.OrderEventCommitted, domain.OrderEventPayload{})
		n.appendEvent(orderID, domain.OrderEventFill, domain.OrderEventPayload{ExecutionReport: result.ExecutionReport})
	} else {
		n.appendEvent(orderID, domain.OrderEventPreTradeRejected, domain.OrderEventPayload{Rejects: result.Rejects})
	}
	n.orders[orderID] = order
	var attest store.EventAttestor
	if attestFor != nil {
		attest = attestFor(waiting, result)
	}
	if err := n.attestNewEvents(ctx, orderID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return domain.Order{}, fwengine.ImmediateResult{}, err
	}
	return order, result, nil
}

func (n *fakeNode) CancelOrderReview(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, caller domain.Caller,
) (node.OrderOutcome, error) {
	var outcome node.OrderOutcome
	factory, err := n.reviewAttestor(ctx, id, caller, domain.AttestationRequestReviewCancel, &outcome)
	if err != nil {
		return node.OrderOutcome{}, err
	}
	build := factory(n.orders[id], node.OrderDecision{})
	outcome.Order, err = n.cancelOrderReviewWithAttestor(ctx, id, caller, build)
	if err != nil {
		return node.OrderOutcome{}, err
	}
	return outcome, nil
}

func (n *fakeNode) cancelOrderReviewWithAttestor(
	ctx context.Context, orderID domain.ExternalID, caller domain.Caller, attest store.EventAttestor,
) (domain.Order, error) {
	n.recordCall("CancelOrderReview", orderID)
	order, _, err := n.reviewOrder(orderID)
	if err != nil {
		return domain.Order{}, err
	}
	if n.cancelErr != nil {
		return domain.Order{}, n.cancelErr
	}
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[orderID])
	order.Status, order.Leaves = domain.OrderStatusCancelled, "0"
	n.orders[orderID] = order
	delete(n.orderReviews, orderID)
	n.appendEvent(orderID, domain.OrderEventCancelled, domain.OrderEventPayload{})
	if err := n.attestNewEvents(ctx, orderID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return domain.Order{}, err
	}
	return order, nil
}

func (n *fakeNode) confirmOrder(
	_ context.Context, orderID domain.ExternalID, _ domain.Caller,
) (domain.Order, error) {
	n.recordCall("ConfirmOrder", orderID)
	if n.confirmErr != nil {
		return domain.Order{}, n.confirmErr
	}
	order := n.orders[orderID]
	for _, event := range n.orderEvents[orderID] {
		if event.Payload.ExecutionReport != nil {
			return domain.Order{}, domain.ErrExecutionReportRequired
		}
		if event.Type == domain.OrderEventConfirmed {
			return order, nil
		}
	}
	n.confirmCalls = append(n.confirmCalls, orderID.String())
	n.appendEvent(orderID, domain.OrderEventConfirmed, domain.OrderEventPayload{})
	return order, nil
}

func (n *fakeNode) ConfirmOrder(
	ctx context.Context, _ node.MutationKey,
	orderID domain.ExternalID,
	caller domain.Caller,
) (node.OrderOutcome, error) {
	var recorded *domain.OrderEvent
	var attest store.EventAttestor
	if n.attestor != nil {
		op := node.OrderOperation{RequestType: domain.AttestationRequestConfirm, Order: orderID, Caller: caller}
		detail, err := n.readOrder(op.Order)
		if err != nil {
			return node.OrderOutcome{}, err
		}
		op.Recorded = &detail
		factory, err := n.attestor(ctx, n, op)
		if err != nil {
			return node.OrderOutcome{}, err
		}
		if factory != nil {
			inner := factory(n.orders[orderID], node.OrderDecision{})
			attest = func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
				att, ok, err := inner(ctx, event)
				if ok && err == nil && (recorded == nil || event.Type == domain.OrderEventFill) {
					event.Attestation = &att
					recorded = &event
				}
				return att, ok, err
			}
		}
	}
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[orderID])
	order, err := n.confirmOrder(ctx, orderID, caller)
	if err != nil {
		return node.OrderOutcome{}, err
	}
	if err := n.attestNewEvents(ctx, orderID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return node.OrderOutcome{}, err
	}
	if recorded == nil {
		for _, event := range n.orderEvents[orderID] {
			if event.Type == domain.OrderEventConfirmed {
				if att, ok := n.attestations[event.ExternalID]; ok {
					event.Attestation = &att
					recorded = &event
				}
				break
			}
		}
	}
	return node.OrderOutcome{Order: order, AttestedEvent: recorded}, nil
}

func (n *fakeNode) cancelOrder(
	_ context.Context,
	orderID domain.ExternalID,
	leavesQuantity string,
	_ domain.Caller,
) (domain.Order, fwengine.ExecutionReportResult, error) {
	n.recordCall("CancelOrder", orderID)
	order := n.orders[orderID]
	if n.cancelNoop {
		return order, fwengine.ExecutionReportResult{}, nil
	}
	if n.cancelErr != nil {
		return domain.Order{}, fwengine.ExecutionReportResult{}, n.cancelErr
	}
	for _, event := range n.orderEvents[orderID] {
		if event.Payload.ExecutionReport != nil {
			return domain.Order{}, fwengine.ExecutionReportResult{},
				domain.ErrExecutionReportRequired
		}
	}
	n.cancelCalls = append(n.cancelCalls, orderID.String())
	in := domain.ExecutionReportInput{
		Order:          orderID,
		Account:        order.Account,
		BaseAsset:      order.BaseAsset,
		QuoteAsset:     order.QuoteAsset,
		Side:           order.Side,
		LeavesQuantity: leavesQuantity,
		Lock:           slices.Clone(order.Lock),
		OrderStatus:    domain.OrderStatusCancelled,
	}
	if _, err := domain.ExecutionReportRequiresEngine(in); err != nil {
		return domain.Order{}, fwengine.ExecutionReportResult{}, err
	}
	n.execReports = append(n.execReports, in)
	request := domain.ExecutionReportRequestFromInput(in)
	order.Status = domain.OrderStatusCancelled
	order.Leaves = leavesQuantity
	n.orders[orderID] = order
	eventStatus := string(in.OrderStatus)
	if n.omitCancelEventStatus {
		eventStatus = ""
	}
	n.appendEvent(orderID, domain.OrderEventCancelled, domain.OrderEventPayload{
		LeavesQuantity:  in.LeavesQuantity,
		OrderStatus:     eventStatus,
		ExecutionReport: request,
	})
	persistence := fwengine.ExecutionReportPersistence{
		OrderStatus: domain.OrderStatusCancelled,
		Leaves:      leavesQuantity,
	}
	return order, fwengine.ExecutionReportResult{Persistence: &persistence}, nil
}

func (n *fakeNode) CancelOrder(
	ctx context.Context, _ node.MutationKey,
	orderID domain.ExternalID,
	leavesQuantity, reason string,
	caller domain.Caller,
) (node.OrderOutcome, fwengine.ExecutionReportResult, error) {
	var recorded *domain.OrderEvent
	var attest store.EventAttestor
	if n.attestor != nil {
		op := node.OrderOperation{RequestType: domain.AttestationRequestCancel, Order: orderID, Caller: caller, Reason: reason}
		detail, err := n.readOrder(op.Order)
		if err != nil {
			return node.OrderOutcome{}, fwengine.ExecutionReportResult{}, err
		}
		op.Recorded = &detail
		factory, err := n.attestor(ctx, n, op)
		if err != nil {
			return node.OrderOutcome{}, fwengine.ExecutionReportResult{}, err
		}
		if factory != nil {
			inner := factory(n.orders[orderID], node.OrderDecision{})
			attest = func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
				att, ok, err := inner(ctx, event)
				if ok && err == nil && (recorded == nil || event.Type == domain.OrderEventFill) {
					event.Attestation = &att
					recorded = &event
				}
				return att, ok, err
			}
		}
	}
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[orderID])
	order, result, err := n.cancelOrder(ctx, orderID, leavesQuantity, caller)
	if err != nil {
		return node.OrderOutcome{}, fwengine.ExecutionReportResult{}, err
	}
	if err := n.attestNewEvents(ctx, orderID, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return node.OrderOutcome{}, fwengine.ExecutionReportResult{}, err
	}
	return node.OrderOutcome{Order: order, AttestedEvent: recorded}, result, nil
}

func (n *fakeNode) applyExecutionReport(
	_ context.Context, in domain.ExecutionReportInput, caller domain.Caller,
) (fwengine.ExecutionReportResult, error) {
	n.recordCall("ApplyExecutionReport", in.Order)
	n.execReportCallers = append(n.execReportCallers, caller)
	if n.execReportNoop {
		n.execReports = append(n.execReports, in)
		return fwengine.ExecutionReportResult{
			Persistence: &fwengine.ExecutionReportPersistence{
				OrderStatus: in.OrderStatus,
				Leaves:      in.LeavesQuantity,
			},
		}, nil
	}
	if order, ok := n.orders[in.Order]; ok {
		if err := domain.RequireOrderModifiable(order.Status, in.Force); err != nil {
			return fwengine.ExecutionReportResult{}, err
		}
	}
	n.execReports = append(n.execReports, in)
	request := domain.ExecutionReportRequestFromInput(in)
	// Model the node's event emission so the backend's attestation path finds the
	// event it binds to: a fill event when the report carried a fill, a commission
	// event for a fee-only fill status, or the mapped lifecycle event.
	var events []domain.OrderEvent
	if in.FillQuantity != "" && in.FillPrice != "" {
		payload := domain.OrderEventPayload{
			FillQuantity:    in.FillQuantity,
			FillPrice:       in.FillPrice,
			FillLockPrice:   in.LockPrice,
			LeavesQuantity:  in.LeavesQuantity,
			OrderStatus:     string(in.OrderStatus),
			Commission:      in.Commission,
			ExecutionReport: request,
		}
		if n.omitExecutionReportEventStatus {
			payload.OrderStatus = ""
		}
		n.appendEvent(in.Order, domain.OrderEventFill, payload)
		events = append(events, domain.OrderEvent{
			Order:   in.Order,
			Type:    domain.OrderEventFill,
			Payload: payload,
		})
	} else if in.Commission != nil && (in.OrderStatus == domain.OrderStatusFilled ||
		in.OrderStatus == domain.OrderStatusPartiallyFilled) {
		payload := domain.OrderEventPayload{
			LeavesQuantity:  in.LeavesQuantity,
			OrderStatus:     string(in.OrderStatus),
			Commission:      in.Commission,
			ExecutionReport: request,
		}
		if n.omitExecutionReportEventStatus {
			payload.OrderStatus = ""
		}
		n.appendEvent(in.Order, domain.OrderEventCommission, payload)
		events = append(events, domain.OrderEvent{
			Order: in.Order, Type: domain.OrderEventCommission, Payload: payload,
		})
	}
	if typ, ok := domain.ExecutionReportStatusChangeEvent(in.OrderStatus); ok {
		payload := domain.OrderEventPayload{
			LeavesQuantity:  in.LeavesQuantity,
			OrderStatus:     string(in.OrderStatus),
			Commission:      in.Commission,
			ExecutionReport: request,
		}
		n.appendEvent(in.Order, typ, payload)
		events = append(events, domain.OrderEvent{
			Order: in.Order, Type: typ, Payload: payload,
		})
	}
	if order, ok := n.orders[in.Order]; ok {
		order.Status = in.OrderStatus
		if in.LeavesQuantity != "" {
			order.Leaves = in.LeavesQuantity
		}
		n.orders[in.Order] = order
	}
	return fwengine.ExecutionReportResult{
		Persistence: &fwengine.ExecutionReportPersistence{
			OrderStatus: in.OrderStatus,
			Commission:  in.Commission,
			Leaves:      in.LeavesQuantity,
			Events:      events,
		},
	}, nil
}

func (n *fakeNode) ApplyExecutionReport(
	ctx context.Context, _ node.MutationKey,
	in domain.ExecutionReportInput,
	caller domain.Caller,
) (node.ExecutionReportOutcome, error) {
	var recorded *domain.OrderEvent
	var attest store.EventAttestor
	if n.attestor != nil {
		op := node.OrderOperation{RequestType: domain.AttestationRequestExecutionReport, Order: in.Order, Caller: caller, ReportStatus: in.OrderStatus}
		detail, err := n.readOrder(op.Order)
		if err != nil {
			return node.ExecutionReportOutcome{}, err
		}
		op.ReportOrder = &detail.Order
		for _, event := range detail.Events {
			if a := event.Attestation; a != nil && a.RequestType == domain.AttestationRequestSubmit {
				op.Mode = a.Mode
				break
			}
		}
		factory, err := n.attestor(ctx, n, op)
		if err != nil {
			return node.ExecutionReportOutcome{}, err
		}
		if factory != nil {
			inner := factory(n.orders[in.Order], node.OrderDecision{})
			attest = func(ctx context.Context, event domain.OrderEvent) (domain.EventAttestation, bool, error) {
				att, ok, err := inner(ctx, event)
				if ok && err == nil && (recorded == nil || event.Type == domain.OrderEventFill) {
					event.Attestation = &att
					recorded = &event
				}
				return att, ok, err
			}
		}
	}
	snapshot := n.snapshotOrderTxn()
	before := len(n.orderEvents[in.Order])
	result, err := n.applyExecutionReport(ctx, in, caller)
	if err != nil {
		return node.ExecutionReportOutcome{}, err
	}
	if attest != nil && len(n.orderEvents[in.Order]) == before {
		n.restoreOrderTxn(snapshot)
		return node.ExecutionReportOutcome{}, fmt.Errorf(
			"fake node: settlement has no event to attest: %w", domain.ErrInvalid,
		)
	}
	if err := n.attestNewEvents(ctx, in.Order, before, attest); err != nil {
		n.restoreOrderTxn(snapshot)
		return node.ExecutionReportOutcome{}, err
	}
	return node.ExecutionReportOutcome{ExecutionReportResult: result, AttestedEvent: recorded}, nil
}

func (n *fakeNode) GetOrder(
	_ context.Context, id domain.ExternalID,
) (domain.OrderDetail, error) {
	n.getOrderCount.Add(1)
	return n.readOrder(id)
}

func (n *fakeNode) readOrder(id domain.ExternalID) (domain.OrderDetail, error) {
	if n.getOrderErr != nil {
		return domain.OrderDetail{}, n.getOrderErr
	}
	order, ok := n.orders[id]
	if !ok {
		return domain.OrderDetail{}, domain.ErrNotFound
	}
	// Fold each event's persisted attestation into the returned events, mirroring
	// the node's GetOrder read-back. Copy the slice so the stored stream is not
	// mutated with per-read attestation pointers.
	stored := n.orderEvents[id]
	events := make([]domain.OrderEvent, len(stored))
	copy(events, stored)
	for i := range events {
		if att, ok := n.attestations[events[i].ExternalID]; ok {
			stamped := att
			events[i].Attestation = &stamped
		}
	}
	detail := domain.OrderDetail{Order: order, Events: events}
	if review, ok := n.orderReviews[id]; ok {
		detail.Review = &review
	}
	return detail, nil
}

func (n *fakeNode) PersistEventAttestation(
	_ context.Context, _ node.MutationKey, eventID domain.ExternalID, att domain.EventAttestation,
) error {
	n.persistAttestationCalls = append(n.persistAttestationCalls, eventID)
	if n.persistAttestationErr != nil {
		return n.persistAttestationErr
	}
	if n.attestations == nil {
		n.attestations = make(map[domain.ExternalID]domain.EventAttestation)
	}
	// Write-once, and only when the event exists: a retry or later write never
	// clobbers an already-issued envelope, and a missing event is a tolerated
	// no-op.
	if _, done := n.attestations[eventID]; !done && n.eventExists(eventID) {
		n.attestations[eventID] = att
	}
	return nil
}

func (n *fakeNode) ListOrders(
	context.Context, domain.AccountID, domain.Source, int,
) ([]domain.Order, error) {
	return nil, nil
}

func (n *fakeNode) ListOrderRows(
	_ context.Context, filter store.OrderListFilter,
) (store.OrderListPage, error) {
	n.lastOrderFilter = filter
	return n.orderRowsPage, nil
}

func (n *fakeNode) ListAllOrders(
	_ context.Context, account domain.AccountID, _ domain.Source,
) ([]domain.Order, error) {
	n.recordCall("ListAllOrders", account)
	var orders []domain.Order
	for _, order := range n.allOrders {
		if account == "" || order.Account == account {
			orders = append(orders, order)
		}
	}
	return orders, nil
}

func (n *fakeNode) CountOrders(
	_ context.Context, restriction domain.AccountRestriction,
) (int, error) {
	n.countRestrictions = append(n.countRestrictions, restriction)
	return 0, nil
}

func (n *fakeNode) CountActiveOrders(
	_ context.Context, restriction domain.AccountRestriction,
) (int, error) {
	n.countRestrictions = append(n.countRestrictions, restriction)
	return 0, nil
}

func (n *fakeNode) CountOrdersSince(
	_ context.Context, _ time.Time, restriction domain.AccountRestriction,
) (int, error) {
	n.countRestrictions = append(n.countRestrictions, restriction)
	return 0, nil
}

func (n *fakeNode) ListOrderEvents(
	context.Context, domain.ExternalID,
) ([]domain.OrderEvent, error) {
	return nil, nil
}

func (n *fakeNode) ListTrades(
	_ context.Context, account domain.AccountID, _ domain.Source, _ int,
) ([]domain.Trade, error) {
	n.recordCall("ListTrades", account)
	return nil, nil
}

func (n *fakeNode) ListAllTrades(
	_ context.Context, account domain.AccountID, _ domain.Source,
) ([]domain.Trade, error) {
	n.recordCall("ListAllTrades", account)
	var trades []domain.Trade
	for _, trade := range n.allTrades {
		if account == "" || trade.Account == account {
			trades = append(trades, trade)
		}
	}
	return trades, nil
}

func (n *fakeNode) ListTradeRows(
	_ context.Context, filter store.TradeListFilter,
) (store.TradeListPage, error) {
	n.lastTradeFilter = filter
	return store.TradeListPage{}, nil
}

func (n *fakeNode) ListAudit(context.Context, int) ([]domain.AuditRow, error) {
	return n.audit, nil
}

func (n *fakeNode) ListAuditRows(
	_ context.Context, filter store.AuditListFilter,
) (store.AuditListPage, error) {
	n.lastAuditFilter = filter
	return store.AuditListPage{}, nil
}

func (n *fakeNode) ListAuditFiltered(
	_ context.Context, filter domain.AuditFilter, _ int,
) ([]domain.AuditRow, error) {
	n.auditFilters = append(n.auditFilters, filter)
	actions := make(map[domain.AuditAction]struct{}, len(filter.Actions))
	for _, action := range filter.Actions {
		actions[action] = struct{}{}
	}
	out := make([]domain.AuditRow, 0, len(n.audit))
	for _, row := range n.audit {
		if filter.Account != "" && row.Account != filter.Account {
			continue
		}
		if filter.Source != "" && row.Source != filter.Source {
			continue
		}
		if len(actions) > 0 {
			if _, ok := actions[row.Action]; !ok {
				continue
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func (n *fakeNode) AppendAudit(
	_ context.Context, _ node.MutationKey, entry store.AuditEntry, _ domain.Caller,
) error {
	n.auditCalls = append(n.auditCalls, entry)
	if n.auditErr != nil {
		return n.auditErr
	}
	return nil
}

func (n *fakeNode) CheckOrder(
	_ context.Context, probe domain.OrderProbe,
) (domain.CheckResult, error) {
	n.recordCall("CheckOrder", probe.Account)
	n.checkProbes = append(n.checkProbes, probe)
	return n.checkResult, nil
}

func (n *fakeNode) ListMcpAccess(context.Context) (map[string]bool, error) {
	return n.mcpAccess, nil
}

func (n *fakeNode) SetMcpAccess(
	_ context.Context, _ node.MutationKey, command string, enabled bool, _ domain.Caller,
) error {
	n.setMcpAccessCall = append(n.setMcpAccessCall,
		setMcpAccessCall{command: command, enabled: enabled})
	if n.mcpAccess == nil {
		n.mcpAccess = make(map[string]bool)
	}
	n.mcpAccess[command] = enabled
	return nil
}

func (n *fakeNode) Setting(_ context.Context, key string) (string, bool, error) {
	value, ok := n.settings[key]
	return value, ok, nil
}

func (n *fakeNode) SpotFundsLimitMode(_ context.Context) (domain.SpotFundsLimitModeState, error) {
	return n.spotFundsLimitMode, nil
}

func (n *fakeNode) SetSpotFundsLimitMode(
	_ context.Context, _ node.MutationKey, mode domain.SpotFundsLimitMode, caller domain.Caller,
) (domain.LimitSpotFundsLimitMode, error) {
	n.setSpotFundsLimitModeCalls = append(n.setSpotFundsLimitModeCalls,
		setSpotFundsLimitModeCall{mode: mode, caller: caller})
	n.spotFundsLimitMode.Mode = mode
	n.spotFundsLimitMode.Stored = true
	n.limits.SpotFundsLimitModes = []domain.LimitSpotFundsLimitMode{{
		Scope: domain.ScopeGlobal, Mode: mode,
	}}
	return n.limits.SpotFundsLimitModes[0], nil
}

func (n *fakeNode) SetSetting(
	_ context.Context, _ node.MutationKey, key, value string, caller domain.Caller,
) error {
	n.setSettingCalls = append(n.setSettingCalls,
		setSettingCall{key: key, value: value, caller: caller})
	if n.settings == nil {
		n.settings = make(map[string]string)
	}
	n.settings[key] = value
	return nil
}

func (n *fakeNode) ListMarketDataInstances(
	context.Context,
) ([]domain.MarketDataInstance, error) {
	return n.mdInstances, nil
}

func (n *fakeNode) GetMarketDataInstance(
	_ context.Context, id domain.ExternalID,
) (domain.MarketDataInstance, bool, error) {
	for _, instance := range n.mdInstances {
		if instance.ExternalID == id {
			return instance, true, nil
		}
	}
	return domain.MarketDataInstance{}, false, nil
}

func (n *fakeNode) CreateMarketDataInstance(
	_ context.Context, _ node.MutationKey, instance domain.MarketDataInstance, _ domain.Caller,
) (domain.MarketDataInstance, error) {
	if instance.ExternalID.IsZero() {
		instance.ExternalID = n.newOrderExternalID()
	}
	n.mdInstances = append(n.mdInstances, instance)
	return instance, nil
}

func (n *fakeNode) SetMarketDataInstanceEnabled(
	_ context.Context, _ node.MutationKey, id domain.ExternalID, enabled bool, _ domain.Caller,
) error {
	for i := range n.mdInstances {
		if n.mdInstances[i].ExternalID == id {
			n.mdInstances[i].Enabled = enabled
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) UpdateMarketDataInstanceSettings(
	_ context.Context, _ node.MutationKey, id domain.ExternalID, label, credentials string, _ domain.Caller,
) error {
	for i := range n.mdInstances {
		if n.mdInstances[i].ExternalID == id {
			n.mdInstances[i].Label = label
			n.mdInstances[i].Credentials = credentials
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) DeleteMarketDataInstance(
	_ context.Context, _ node.MutationKey, id domain.ExternalID, _ domain.Caller,
) error {
	for i := range n.mdInstances {
		if n.mdInstances[i].ExternalID == id {
			n.mdInstances = append(n.mdInstances[:i], n.mdInstances[i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) ListMarketDataInstruments(
	_ context.Context, instance domain.ExternalID,
) ([]domain.MarketDataInstrument, error) {
	instruments := append(
		[]domain.MarketDataInstrument(nil), n.mdInstruments[instance.String()]...,
	)
	for index := range instruments {
		if instruments[index].BaseAssetID == 0 {
			instruments[index].BaseAssetID = testMarketDataAssetID(instruments[index].BaseAsset)
		}
		if instruments[index].QuoteAssetID == 0 {
			instruments[index].QuoteAssetID = testMarketDataAssetID(instruments[index].QuoteAsset)
		}
	}
	return instruments, nil
}

func (n *fakeNode) UpsertMarketDataInstrument(
	_ context.Context, _ node.MutationKey, instrument domain.MarketDataInstrument, _ domain.Caller,
	_ domain.MissingAssetPolicy,
) error {
	if n.mdInstruments == nil {
		n.mdInstruments = make(map[string][]domain.MarketDataInstrument)
	}
	key := instrument.Instance.String()
	for index := range n.mdInstruments[key] {
		if n.mdInstruments[key][index].ExternalSymbol == instrument.ExternalSymbol {
			n.mdInstruments[key][index] = instrument
			return nil
		}
	}
	n.mdInstruments[key] = append(n.mdInstruments[key], instrument)
	return nil
}

func (n *fakeNode) SetMarketDataInstrumentEnabled(
	_ context.Context, _ node.MutationKey,
	instance domain.ExternalID, externalSymbol string, enabled bool, _ domain.Caller,
) error {
	key := instance.String()
	for i := range n.mdInstruments[key] {
		if n.mdInstruments[key][i].ExternalSymbol == externalSymbol {
			n.mdInstruments[key][i].Enabled = enabled
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) DeleteMarketDataInstrument(
	_ context.Context, _ node.MutationKey,
	instance domain.ExternalID, externalSymbol string, _ domain.Caller,
) error {
	key := instance.String()
	instruments := n.mdInstruments[key]
	for i := range instruments {
		if instruments[i].ExternalSymbol == externalSymbol {
			n.mdInstruments[key] = append(instruments[:i], instruments[i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

func (n *fakeNode) Close() error { return nil }

func (n *fakeNode) CredentialsSealed() bool {
	return true
}

func (n *fakeNode) CreateTradingConnection(
	ctx context.Context, _ node.MutationKey,
	connection domain.TradingConnection, caller domain.Caller,
) (domain.TradingConnection, error) {
	return domain.TradingConnection{}, domain.ErrNotImplemented
}

func (n *fakeNode) UpdateTradingConnectionSettings(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, label, credentials string, caller domain.Caller,
) error {
	return domain.ErrNotImplemented
}

func (n *fakeNode) SetTradingConnectionEnabled(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, enabled bool, caller domain.Caller,
) error {
	return domain.ErrNotImplemented
}

func (n *fakeNode) UpsertTradingInstrument(
	ctx context.Context, _ node.MutationKey,
	instrument domain.TradingInstrument, caller domain.Caller,
	_ domain.MissingAssetPolicy,
) error {
	return domain.ErrNotImplemented
}

func (n *fakeNode) DeleteTradingInstrument(
	ctx context.Context, _ node.MutationKey,
	connection domain.ExternalID, externalSymbol string, caller domain.Caller,
) error {
	return domain.ErrNotImplemented
}

func (n *fakeNode) DeleteTradingConnection(
	ctx context.Context, _ node.MutationKey,
	id domain.ExternalID, caller domain.Caller,
) error {
	return domain.ErrNotImplemented
}

func (n *fakeNode) PutTradingAccess(
	ctx context.Context, _ node.MutationKey,
	access domain.TradingAccess, requireFeeAccount bool, caller domain.Caller,
) error {
	n.recordCall("PutTradingAccess", access.Account, access.AccountGroup)
	return nil
}

func (n *fakeNode) SetTradingConnectionFeeAccount(
	ctx context.Context, _ node.MutationKey,
	connection domain.ExternalID, account domain.AccountID, caller domain.Caller,
) error {
	n.recordCall("SetTradingConnectionFeeAccount", account)
	return nil
}

func (n *fakeNode) RecordVenueFeeSkipped(
	ctx context.Context, _ node.MutationKey,
	connection domain.ExternalID, feeID, reason string, caller domain.Caller,
) error {
	return domain.ErrNotImplemented
}

func (n *fakeNode) RemoveTradingAccess(
	ctx context.Context, _ node.MutationKey,
	connection domain.ExternalID, account domain.AccountID, accountGroup string, requireFeeAccount bool, caller domain.Caller,
) error {
	n.recordCall("RemoveTradingAccess", account, accountGroup)
	return nil
}

func (n *fakeNode) GetTradingConnection(ctx context.Context, id domain.ExternalID) (domain.TradingConnection, bool, error) {
	for _, connection := range n.tradingConnections {
		if connection.ExternalID == id {
			return connection, true, nil
		}
	}
	return domain.TradingConnection{}, false, nil
}

func (n *fakeNode) ListTradingConnections(ctx context.Context) ([]domain.TradingConnection, error) {
	return n.tradingConnections, nil
}

func (n *fakeNode) ListTradingInstruments(ctx context.Context, connection domain.ExternalID) ([]domain.TradingInstrument, error) {
	return nil, nil
}

func (n *fakeNode) ListTradingAccess(ctx context.Context, account domain.AccountID) ([]domain.TradingAccess, error) {
	n.recordCall("ListTradingAccess", account)
	var grants []domain.TradingAccess
	for _, grant := range n.tradingAccess {
		if grant.Account == account {
			grants = append(grants, grant)
		}
	}
	return grants, nil
}

func (n *fakeNode) ListTradingAccessForConnection(ctx context.Context, connection domain.ExternalID) ([]store.TradingAccessListRow, error) {
	var rows []store.TradingAccessListRow
	for _, grant := range n.tradingAccess {
		if grant.Connection != connection {
			continue
		}
		row := store.TradingAccessListRow{Access: grant}
		for _, account := range n.accounts {
			if grant.Account != "" && account.Code == grant.Account {
				row.Group = account.GroupCode
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (n *fakeNode) GetVenueOrder(ctx context.Context, order domain.ExternalID) (domain.VenueOrder, bool, error) {
	n.recordCall("GetVenueOrder", order)
	return domain.VenueOrder{}, false, nil
}

func (n *fakeNode) EarliestVenueOrderTime(ctx context.Context, connection domain.ExternalID) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

type fakeMarketDataRuntime struct {
	registry   *marketdata.Registry
	statuses   map[string]marketdata.InstanceRuntimeStatus
	applied    map[string]marketdata.AppliedInstanceConfig
	intervals  map[string]time.Duration
	pushed     []domain.MarketDataInstrument
	pushErr    error
	restarts   int
	stops      int
	sink       marketdata.Sink
	restartErr error
	useSinkErr error
	snapshots  []marketdata.QuoteSnapshot
}

type backendTestSink struct{}

func (*backendTestSink) Push(marketdata.QuoteUpdate) error { return nil }

func (r *fakeMarketDataRuntime) InstanceStatuses() map[string]marketdata.InstanceRuntimeStatus {
	return r.statuses
}

func (r *fakeMarketDataRuntime) AppliedConfig() map[string]marketdata.AppliedInstanceConfig {
	return r.applied
}

func (r *fakeMarketDataRuntime) QuoteSnapshots() []marketdata.QuoteSnapshot {
	return append([]marketdata.QuoteSnapshot(nil), r.snapshots...)
}

func (r *fakeMarketDataRuntime) Registry() *marketdata.Registry {
	return r.registry
}

func (r *fakeMarketDataRuntime) setRegistry(registry *marketdata.Registry) {
	r.registry = registry
}

func (r *fakeMarketDataRuntime) QuoteUpdateInterval(
	instanceID, external string,
) (time.Duration, bool) {
	d, ok := r.intervals[instanceID+"\x00"+external]
	return d, ok
}

func (r *fakeMarketDataRuntime) Restart() error {
	r.restarts++
	return r.restartErr
}

func (r *fakeMarketDataRuntime) Stop() {
	r.stops++
}

func (r *fakeMarketDataRuntime) UseSink(sink marketdata.Sink) error {
	if r.useSinkErr != nil {
		return r.useSinkErr
	}
	r.sink = sink
	return nil
}

func (r *fakeMarketDataRuntime) PushManual(
	_ context.Context, _ string, instrument domain.MarketDataInstrument,
) error {
	r.pushed = append(r.pushed, instrument)
	return r.pushErr
}

func newTestService(t *testing.T) (*backend.Service, *fakeNode) {
	t.Helper()
	fn := &fakeNode{orders: make(map[domain.ExternalID]domain.Order)}
	svc := newOfficerService(t, fn, nil, nil)
	return svc, fn
}

func newTestServiceWithMarketDataRuntime(
	t *testing.T, md backend.MarketDataRuntime,
) (*backend.Service, *fakeNode) {
	t.Helper()
	registry := firstPartyMarketDataRegistry(t)
	registryTarget, ok := md.(interface {
		setRegistry(*marketdata.Registry)
	})
	if !ok {
		t.Fatalf("market data runtime cannot store registry: %T", md)
	}
	registryTarget.setRegistry(registry)

	fn := &fakeNode{orders: make(map[domain.ExternalID]domain.Order)}
	svc := newOfficerService(t, fn, md, nil)
	return svc, fn
}

// newTestServiceWithSigner builds a service with a fake signer for the approval
// flow tests.
func newTestServiceWithSigner(
	t *testing.T, signer fwsigning.Service,
) (*backend.Service, *fakeNode) {
	t.Helper()
	fn := &fakeNode{orders: make(map[domain.ExternalID]domain.Order)}
	svc := newOfficerService(t, fn, nil, signer)
	return svc, fn
}

// newOfficerService builds the service the Officer composition builds over n:
// the native engine's lock decoder, the first-party market-data providers, and
// the Officer MCP catalogue, plus any further options a test composes in.
func newOfficerService(
	t *testing.T, n node.Node, md backend.MarketDataRuntime, signer fwsigning.Service,
	opts ...backend.Option,
) *backend.Service {
	t.Helper()
	if fake, ok := n.(*fakeNode); ok && signer != nil {
		fake.attestor = backend.NewOrderAttestor(signer)
	}
	svc, err := backend.New(
		n, md, signer, engine.LockSettlementPrice,
		append([]backend.Option{
			backend.WithMarketDataRegistry(firstPartyMarketDataRegistry(t)),
			backend.WithMCPCatalogProvider(officerToolRegistry()),
		}, opts...)...,
	)
	if err != nil {
		t.Fatalf("backend.New: %v", err)
	}
	return svc
}

// firstPartyMarketDataRegistry registers the first-party market-data providers
// in the order the default composition registers them.
func firstPartyMarketDataRegistry(t *testing.T) *marketdata.Registry {
	t.Helper()
	registry := marketdata.NewRegistry()
	for _, provider := range appmarketdata.FirstPartyProviders() {
		if err := registry.Register(provider); err != nil {
			t.Fatalf("register market data provider %s: %v", provider.Type, err)
		}
	}
	return registry
}
