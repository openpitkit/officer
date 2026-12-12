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

package backend

import (
	"context"
	"time"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/businesscsv"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/engine"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/trading"
)

// ControlPlane is the backend seam consumed by HTTP and extension handlers.
// A method that reads or changes account-owned data - lists, counts, orders,
// limits, trading access, the overview - needs the caller in its context
// (auth.ContextWithCaller): the installed AccountScope answers per caller, so
// such a call without one is refused, under EveryAccount too.
type ControlPlane interface {
	Status(ctx context.Context) (Status, error)
	// AccountFeatures reports the account surfaces the installed AccountScope
	// offers clients.
	AccountFeatures() AccountFeatures
	ListAccounts(ctx context.Context) ([]domain.Account, error)
	ListAccountRows(
		ctx context.Context, filter store.AccountListFilter,
	) (store.AccountListPage, error)
	ExportBackup(ctx context.Context, scope backup.Scope) (backup.Archive, string, error)
	RestoreBackup(
		ctx context.Context,
		archive backup.Archive,
		opts backup.RestoreOptions,
	) (backup.RestoreSummary, error)
	ExportBusinessCSV(
		ctx context.Context,
		req BusinessCSVExportRequest,
	) (businesscsv.ExportFile, error)
	ResetDatabase(ctx context.Context) error
	ListAssets(ctx context.Context) ([]domain.Asset, error)
	ListAssetRows(
		ctx context.Context, filter store.AssetListFilter,
	) (store.AssetListPage, error)
	CreateAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error)
	UpdateAsset(ctx context.Context, oldCode string, asset domain.Asset) (domain.Asset, error)
	DeleteAsset(ctx context.Context, code string, force bool) error
	ListAssetClasses(ctx context.Context) ([]domain.AssetClass, error)
	ListAssetClassRows(
		ctx context.Context, filter store.AssetClassListFilter,
	) (store.AssetClassListPage, error)
	CreateAssetClass(ctx context.Context, class domain.AssetClass) (domain.AssetClass, error)
	UpdateAssetClass(
		ctx context.Context, oldCode string, class domain.AssetClass,
	) (domain.AssetClass, error)
	DeleteAssetClass(ctx context.Context, code string, force bool) error
	CreateAccount(ctx context.Context, account domain.Account, missingAsset domain.MissingAssetPolicy) (domain.Account, error)
	UpdateAccount(
		ctx context.Context,
		oldID domain.AccountID,
		account domain.Account,
	) (domain.Account, error)
	GetAccountState(ctx context.Context, id domain.AccountID) (domain.Account, node.AccountLimits, error)
	BlockAccount(
		ctx context.Context,
		id domain.AccountID,
		reason string,
		missing domain.MissingAccountPolicy,
	) (domain.Account, error)
	UnblockAccount(
		ctx context.Context, id domain.AccountID, missing domain.MissingAccountPolicy,
	) (domain.Account, error)
	DeleteAccount(ctx context.Context, id domain.AccountID, force bool) error
	SetAccountStatus(ctx context.Context, id domain.AccountID, status domain.AccountStatus) (domain.Account, error)
	SetAccountGroup(
		ctx context.Context,
		id domain.AccountID,
		groupCode string,
		missing domain.MissingAccountPolicy,
	) (domain.Account, error)
	SetAccountCurrency(ctx context.Context, id domain.AccountID, currency string, missingAsset domain.MissingAssetPolicy) (domain.Account, error)
	SetAccountNotes(ctx context.Context, id domain.AccountID, notes string) (domain.Account, error)
	ListLimits(ctx context.Context, account domain.AccountID) (node.AccountLimits, error)
	ListPolicyRows(
		ctx context.Context, filter store.PolicyListFilter,
	) (store.PolicyListPage, error)
	// Limit writes return their stored barrier before another writer can
	// change or remove it. A read-back failure is returned as an error.
	PutRateLimit(
		ctx context.Context,
		limit domain.LimitRate,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitRate, error)
	PutOrderSizeLimit(
		ctx context.Context,
		limit domain.LimitOrderSize,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitOrderSize, error)
	// PutPositionLimit sets the account-asset ceiling under the caller resolved
	// from ctx. The SDK enforces the stored ceiling from the next order.
	PutPositionLimit(
		ctx context.Context,
		limit domain.LimitPosition,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy, missingAsset domain.MissingAssetPolicy,
	) (domain.LimitPosition, error)
	PutSpotFundsPnlBoundsLimit(
		ctx context.Context,
		limit domain.LimitSpotFundsPnlBounds,
		write domain.LimitWrite,
		missing domain.MissingAccountPolicy,
	) (domain.LimitSpotFundsPnlBounds, error)
	// SpotFundsLimitMode returns the effective global mode and the visible
	// accounts without an effective currency to which a Spot Funds P&L bound
	// applies, under the caller resolved from ctx.
	SpotFundsLimitMode(ctx context.Context) (domain.SpotFundsLimitModeState, error)
	// PutSpotFundsLimitMode sets the Spot Funds limit-mode meta-policy
	// (domain.PolicySpotFundsLimitMode, global only) under the caller resolved
	// from ctx. A tighten-only caller is refused Enforce to TrackOnly with
	// domain.ErrLoosening.
	PutSpotFundsLimitMode(ctx context.Context, limit domain.LimitSpotFundsLimitMode) (domain.LimitSpotFundsLimitMode, error)
	// DeleteLimit removes the addressed barrier under the caller resolved from
	// ctx. Removing the Spot Funds limit-mode meta-policy restores Enforce and
	// is allowed to a tighten-only caller.
	DeleteLimit(ctx context.Context, target node.LimitTarget) error
	ListAudit(ctx context.Context, count int) ([]domain.AuditRow, error)
	ListAuditFiltered(
		ctx context.Context, filter domain.AuditFilter, count int,
	) ([]domain.AuditRow, error)
	ListAuditRows(
		ctx context.Context, filter store.AuditListFilter,
	) (store.AuditListPage, error)
	ListMcpAccess(ctx context.Context) ([]McpCommand, error)
	SetMcpAccess(ctx context.Context, command string, enabled bool) error
	Setting(ctx context.Context, key string) (string, bool, error)
	// SetSetting upserts one realm-wide setting under the caller resolved from
	// ctx. The key is a code constant owned by one consumer, never client
	// input; domain.SettingKeyNoESign is reserved for the signing configuration
	// (SetNoESign), and domain.SettingKeySpotFundsLimitMode for the Spot Funds
	// limit-mode meta-policy (PutSpotFundsLimitMode, DeleteLimit). Both are
	// refused here.
	SetSetting(ctx context.Context, key, value string) error
	CommandEnabled(ctx context.Context, command string) (bool, error)
	ListMarketData(ctx context.Context) (MarketDataStatus, error)
	RestartMarketData(ctx context.Context) error
	VerifyMarketDataSymbol(
		ctx context.Context, id, externalSymbol string,
	) (MarketDataSymbolVerification, error)
	SearchMarketDataSymbols(
		ctx context.Context, id string, input MarketDataSymbolSearchInput,
	) (MarketDataSymbolSearch, error)
	CreateMarketDataInstance(
		ctx context.Context, instance domain.MarketDataInstance,
	) (domain.MarketDataInstance, error)
	SetMarketDataInstanceEnabled(ctx context.Context, id string, enabled bool) error
	UpdateMarketDataInstanceSettings(
		ctx context.Context, id, label, credentials string,
	) error
	DeleteMarketDataInstance(ctx context.Context, id string) error
	UpsertMarketDataInstrument(ctx context.Context, instrument domain.MarketDataInstrument, missingAsset domain.MissingAssetPolicy) error
	SetMarketDataInstrumentEnabled(
		ctx context.Context, instanceID, externalSymbol string, enabled bool,
	) error
	DeleteMarketDataInstrument(ctx context.Context, instanceID, externalSymbol string) error
	GetTrading(ctx context.Context) (TradingStatus, error)
	// CreateTradingConnection returns the stored settings without credentials.
	// nonReleaseConfirmed means the operator confirmed in the panel enabling
	// trading in a non-release build. It counts only for a panel caller; a
	// release build does not need it.
	CreateTradingConnection(ctx context.Context, connection domain.TradingConnection, nonReleaseConfirmed bool) (domain.TradingConnection, error)
	UpdateTradingConnectionSettings(ctx context.Context, id, label, credentials string) error
	GetTestExecutionPolicy(context.Context, string) (domain.TestExecutionPolicyState, error)
	ReplaceTestExecutionPolicy(context.Context, string, domain.TestExecutionPolicy) (domain.TestExecutionPolicyState, error)
	// SetTradingConnectionEnabled uses nonReleaseConfirmed when the operator
	// confirmed in the panel enabling trading in a non-release build. It counts
	// only for a panel caller; a release build does not need it.
	SetTradingConnectionEnabled(ctx context.Context, id string, enabled, nonReleaseConfirmed bool) error
	CheckTradingConnection(ctx context.Context, id string) (trading.AccountInfo, error)
	UpsertTradingInstrument(ctx context.Context, instrument domain.TradingInstrument, missingAsset domain.MissingAssetPolicy) error
	DeleteTradingInstrument(ctx context.Context, connection, externalSymbol string) error
	DeleteTradingConnection(ctx context.Context, connection string) error
	VerifyTradingSymbol(ctx context.Context, id, external string) (TradingSymbolVerification, error)
	SearchTradingSymbols(ctx context.Context, id, query string) (TradingSymbolSearch, error)
	PutTradingAccess(ctx context.Context, access domain.TradingAccess) error
	RemoveTradingAccess(ctx context.Context, connection domain.ExternalID, account domain.AccountID, accountGroup string) error
	SetTradingFeeAccount(ctx context.Context, connection domain.ExternalID, account domain.AccountID) error
	ListTradingDestinations(ctx context.Context, account domain.AccountID, mode domain.TradingMode) ([]TradingDestinationStatus, error)
	// SendPaperOrder pre-checks, holds, and sends through a paper connection.
	SendPaperOrder(ctx context.Context, o domain.Order, dest SendDestination) (VenueSendResult, error)
	// SendLiveOrder pre-checks, holds, and sends through a live connection.
	SendLiveOrder(ctx context.Context, o domain.Order, dest SendDestination) (VenueSendResult, error)
	CreateGroup(ctx context.Context, group domain.AccountGroup, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error)
	UpdateGroup(
		ctx context.Context,
		oldCode string,
		group domain.AccountGroup,
	) (domain.AccountGroup, error)
	ListGroups(ctx context.Context) ([]domain.AccountGroup, error)
	ListGroupRows(
		ctx context.Context, filter store.GroupListFilter,
	) (store.GroupListPage, error)
	GetGroup(ctx context.Context, code string) (domain.AccountGroup, []domain.Account, error)
	SetGroupNotes(ctx context.Context, code, notes string) (domain.AccountGroup, error)
	SetGroupCurrency(ctx context.Context, code, currency string, missingAsset domain.MissingAssetPolicy) (domain.AccountGroup, error)
	SetDefaultGroupCurrency(ctx context.Context, currency string, missingAsset domain.MissingAssetPolicy) error
	SetGroupBlocked(ctx context.Context, code string, blocked bool, reason string) (domain.AccountGroup, error)
	DeleteGroup(ctx context.Context, code string, force bool) error
	ApplyAdjustment(
		ctx context.Context,
		account domain.AccountID,
		externalID domain.ExternalID,
		req domain.AdjustmentRequest,
		missing domain.MissingAccountPolicy,
		missingAsset domain.MissingAssetPolicy,
	) (domain.AccountAdjustmentRecord, error)
	SetBalanceRealizedPnl(
		ctx context.Context,
		account domain.AccountID,
		asset string,
		realizedPnl string,
		missing domain.MissingAccountPolicy,
		missingAsset domain.MissingAssetPolicy,
	) (domain.Balance, error)
	ListBalances(ctx context.Context, account domain.AccountID, asset string) ([]domain.Balance, error)
	ListBalanceRows(
		ctx context.Context, filter store.BalanceListFilter,
	) (store.BalanceListPage, error)
	ListAdjustments(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.AccountAdjustmentRecord, error)
	ListAllAdjustments(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.AccountAdjustmentRecord, error)
	ListAdjustmentRows(
		ctx context.Context, filter store.AdjustmentListFilter,
	) (store.AdjustmentListPage, error)
	CheckOrder(ctx context.Context, probe domain.OrderProbe) (domain.CheckResult, error)
	ApplyExecutionReport(
		ctx context.Context, in domain.ExecutionReportInput,
	) (engine.ExecutionReportResult, Attestation, error)
	GetOrder(ctx context.Context, id string) (domain.OrderDetail, error)
	ListOrders(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.Order, error)
	ListOrderRows(
		ctx context.Context, filter store.OrderListFilter,
	) (OrderListPage, error)
	ListTrades(
		ctx context.Context, account domain.AccountID, source domain.Source, n int,
	) ([]domain.Trade, error)
	ListTradeRows(
		ctx context.Context, filter store.TradeListFilter,
	) (store.TradeListPage, error)
	Overview(ctx context.Context, since time.Time) (Overview, error)
	ServiceInfo(ctx context.Context) (ServiceInfo, error)
	// CredentialStorage reports whether stored credentials are sealed
	// under the master key and, when they are not, whether trading
	// connections or market-data sources hold keys in plain text. It never
	// returns a credential.
	CredentialStorage(ctx context.Context) (CredentialStorage, error)
	GenerateSigningKey(ctx context.Context) (domain.SigningKey, error)
	ImportSigningKey(ctx context.Context, material, format string) (domain.SigningKey, error)
	ListSigningKeys(ctx context.Context) ([]domain.SigningKey, error)
	ActivePublicKey(ctx context.Context, format string) (string, error)
	PublicKeyByID(ctx context.Context, keyID, format string) (string, error)
	GetNoESign(ctx context.Context) (bool, error)
	SetNoESign(ctx context.Context, off bool) error
	SubmitOrder(
		ctx context.Context,
		o domain.Order,
		mode string,
		missing domain.MissingAccountPolicy,
	) (SignedApproval, error)
	SubmitDropCopyOrder(
		ctx context.Context, o domain.Order, missing domain.MissingAccountPolicy,
	) (domain.Order, error)
	// ConfirmExecution authorizes the shortcut from Officer's recorded signed
	// hold-mode accept approval and records confirmation history.
	ConfirmExecution(
		ctx context.Context, orderID string,
	) (domain.Order, Attestation, error)
	// CancelOrder authorizes the shortcut from Officer's recorded signed
	// hold-mode accept approval and records a terminal cancellation report.
	CancelOrder(
		ctx context.Context, orderID, leavesQuantity, reason string,
	) (domain.Order, Attestation, error)
	// ConfirmOrderReview re-runs pre-trade for a waiting order; a rejection
	// leaves it waiting for another attempt. Only an accepted trading order sends.
	ConfirmOrderReview(ctx context.Context, orderID string) (domain.Order, VenueSendResult, error)
	// ForceOrderReview commits or fills a held waiting order without pre-trade,
	// then sends a trading order. MCP callers return ErrForbidden; non-waiting,
	// non-held or node-lane blocked accounts return ErrConflict before writes.
	// Changed stored chain input returns an internal error. Invalid approvals
	// return ErrApprovalRequired. Trading requires a runtime (ErrNotImplemented), the
	// stored binding and venue account (ErrForbidden) and a venue pre-check
	// (ErrInvalid for refusal, ErrUpstream for upstream failure). Other venue
	// and node errors pass through unchanged and prevent sending. Missing
	// settlement data, an invalid mode or verdict, or no attestation is an error.
	ForceOrderReview(ctx context.Context, orderID string) (domain.Order, VenueSendResult, error)
	// CancelOrderReview cancels a waiting order without sending or holding it.
	// The *AlertFailure result is non-nil only when the cancel committed and
	// the alert close step failed.
	CancelOrderReview(ctx context.Context, orderID string) (domain.Order, Attestation, *AlertFailure, error)
}
