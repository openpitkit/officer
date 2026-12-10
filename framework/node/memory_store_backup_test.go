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
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	pitengine "go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	fwsigning "go.openpit.dev/officer/framework/signing"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/relational"
)

func (r *memoryRealm) ExportBackup(
	ctx context.Context, scope backup.Scope,
) (backup.Archive, error) {
	return backup.NewArchive(
		time.Now().UTC(),
		"memory",
		backup.RealmLabel{Code: string(domain.DefaultRealm)},
		scope,
		r.exportData(ctx),
		backup.CredentialFormPlaintext,
	), nil
}

func (r *memoryRealm) RestoreBackup(
	ctx context.Context, archive backup.Archive, opts backup.RestoreOptions,
) (backup.RestoreSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := archive.Upgrade(); err != nil {
		return backup.RestoreSummary{}, err
	}
	if opts.Mode == "" {
		return backup.RestoreSummary{}, domain.ErrInvalid
	}
	if err := backup.ValidateCredentialForm(archive.CredentialForm); err != nil {
		return backup.RestoreSummary{}, err
	}
	data := archive.Data
	if err := backup.ValidateAccountBlocks(data.Accounts); err != nil {
		return backup.RestoreSummary{}, err
	}
	for _, review := range data.OrderReviews {
		if review.Held == nil {
			return backup.RestoreSummary{}, fmt.Errorf("store: restore %s order review %q missing held: %w", backup.SectionActivityHistory, review.Order, domain.ErrInvalid)
		}
	}
	// Mirror the real store: the normalized scope drives whether runtime data can
	// land (Normalize force-includes the accounts+groups and market-data parents an
	// account-addressed restore lands). The node, not the store, classifies whether
	// the committed delta requires an engine replacement.
	writesRuntime := opts.Scope.All || backup.TouchesRuntime(opts.Scope.Normalize())
	if writesRuntime {
		for _, restored := range data.Accounts {
			account := domain.Account{Code: domain.AccountID(restored.Code), GroupCode: restored.GroupCode}
			if err := r.validateTradingAccessModes(account, r.tradingAccess); err != nil {
				return backup.RestoreSummary{}, err
			}
		}
		if err := r.restoreRuntime(ctx, archive, opts); err != nil {
			return backup.RestoreSummary{}, err
		}
	} else {
		restoreAssets(data.Assets, opts.Mode, r.assets, &r.nextAssetID)
		if opts.Scope.Normalize().Included(backup.SectionGeneralSettings) {
			r.restoreSigningKeys(data.SigningKeys, opts.Mode)
			r.settings = map[string]string{}
			for _, entry := range data.Settings {
				r.settings[entry.Key] = entry.Value
			}
		}
		for key := range r.mcpAccess {
			delete(r.mcpAccess, key)
		}
		for key, value := range data.McpAccess {
			r.mcpAccess[key] = value
		}
	}
	summary := backup.NewSummary()
	for _, section := range opts.Scope.Normalize().IncludedSections() {
		count := r.sectionCount(ctx, section)
		summary.AddApplied(section, count)
	}
	return summary, nil
}

func (r *memoryRealm) exportData(context.Context) backup.Data {
	r.mu.RLock()
	defer r.mu.RUnlock()
	data := backup.Data{
		Assets:          make([]backup.Asset, 0, len(r.assets)),
		Principals:      make([]domain.Principal, 0, len(r.principals)),
		Groups:          make([]backup.AccountGroup, 0, len(r.groups)),
		Accounts:        make([]backup.Account, 0, len(r.accounts)),
		Balances:        make([]backup.Balance, 0, len(r.balances)),
		RateLimits:      make([]domain.LimitRate, 0, len(r.rateLimits)),
		OrderSizeLimits: make([]domain.LimitOrderSize, 0, len(r.orderSizeLimits)),
		PositionLimits:  make([]domain.LimitPosition, 0, len(r.positionLimits)),
		SpotFundsPnlBoundsLimits: make(
			[]domain.LimitSpotFundsPnlBounds,
			0,
			len(r.spotFundsPnlBoundsLimits),
		),
		Adjustments:           append([]domain.AccountAdjustmentRecord(nil), r.adjustments...),
		Orders:                make([]backup.OrderRecord, 0, len(r.orders)),
		OrderEvents:           r.exportEvents(),
		Trades:                append([]domain.Trade(nil), r.trades...),
		Audit:                 append([]domain.AuditRow(nil), r.audit...),
		MarketDataInstances:   make([]backup.MarketDataInstance, 0, len(r.instances)),
		MarketDataInstruments: make([]backup.MarketDataInstrument, 0, len(r.instruments)),
		SigningKeys:           make([]backup.SigningKey, 0, len(r.signingKeys)),
		Settings:              make([]backup.SettingEntry, 0, len(r.settings)),
		McpAccess:             make(map[string]bool, len(r.mcpAccess)),
	}
	for _, asset := range r.assets {
		data.Assets = append(data.Assets, backup.Asset{
			Code: asset.Code, Title: asset.Title, AssetClass: asset.AssetClass,
		})
	}
	for _, principal := range r.principals {
		data.Principals = append(data.Principals, principal)
	}
	for _, group := range r.groups {
		if group.Code == "" {
			data.DefaultGroupCurrency = group.Currency
			continue
		}
		data.Groups = append(data.Groups, backup.AccountGroup{
			Code: group.Code, Title: group.Title, Currency: group.Currency, Notes: group.Notes,
			BlockReason: group.BlockReason, Blocked: group.Blocked,
		})
	}
	for _, account := range r.accounts {
		data.Accounts = append(data.Accounts, backup.Account{
			Code: string(account.Code), Title: account.Title, Pnl: account.Pnl,
			PnlHaltReason: account.PnlHaltReason,
			Currency:      account.Currency,
			GroupCode:     account.GroupCode, Notes: account.Notes,
			BlockReason: account.BlockReason, BlockPolicy: account.BlockPolicy,
			BlockCode: account.BlockCode, BlockDetails: account.BlockDetails,
			Blocked: account.Blocked, Archived: account.Archived,
		})
	}
	for _, balance := range r.balances {
		data.Balances = append(data.Balances, backup.Balance{
			ShortProceeds:         slices.Clone(balance.ShortProceeds),
			UpdatedAt:             balance.UpdatedAt,
			Available:             balance.Available,
			Held:                  balance.Held,
			Incoming:              balance.Incoming,
			RealizedPnl:           balance.RealizedPnl,
			RealizedPnlHaltReason: balance.RealizedPnlHaltReason,
			AverageEntryPrice:     balance.AverageEntryPrice,
			Asset:                 balance.Asset,
			Account:               balance.Account,
		})
	}
	for _, limit := range r.rateLimits {
		data.RateLimits = append(data.RateLimits, limit)
	}
	for _, limit := range r.orderSizeLimits {
		data.OrderSizeLimits = append(data.OrderSizeLimits, limit)
	}
	for _, limit := range r.positionLimits {
		data.PositionLimits = append(data.PositionLimits, limit)
	}
	for _, limit := range r.spotFundsPnlBoundsLimits {
		data.SpotFundsPnlBoundsLimits = append(data.SpotFundsPnlBoundsLimits, limit)
	}
	for _, order := range r.orders {
		data.Orders = append(data.Orders, backup.OrderRecord{Order: order})
	}
	for id, review := range r.orderReviews {
		held := review.Held
		row := backup.OrderReview{Order: id, Mode: review.Mode, Held: &held}
		if review.Destination != nil {
			row.Connection = review.Destination.Connection
			row.VenueAccount = review.Destination.VenueAccount
			row.Route = review.Destination.Route
		}
		data.OrderReviews = append(data.OrderReviews, row)
	}
	for _, instance := range r.instances {
		data.MarketDataInstances = append(data.MarketDataInstances,
			backup.MarketDataInstance{
				ExternalID:  instance.ExternalID,
				Provider:    instance.Provider,
				Label:       instance.Label,
				Credentials: []byte(instance.Credentials),
				Enabled:     instance.Enabled,
			},
		)
	}
	for _, instrument := range r.instruments {
		data.MarketDataInstruments = append(data.MarketDataInstruments,
			backup.MarketDataInstrument{
				Instance:       instrument.Instance,
				ExternalSymbol: instrument.ExternalSymbol,
				BaseAsset:      instrument.BaseAsset,
				QuoteAsset:     instrument.QuoteAsset,
				ManualPrice:    instrument.ManualPrice,
				Enabled:        instrument.Enabled,
			},
		)
	}
	for _, key := range r.signingKeys {
		data.SigningKeys = append(data.SigningKeys, backup.SigningKey{
			CreatedAt: key.CreatedAt, KeyID: key.KeyID, Alg: key.Alg,
			PublicKey: key.PublicKey, Active: key.Active,
		})
	}
	for key, value := range r.settings {
		data.Settings = append(data.Settings,
			backup.SettingEntry{Key: key, Value: value})
	}
	for key, value := range r.mcpAccess {
		data.McpAccess[key] = value
	}
	return data
}

func restoreAssets(
	assets []backup.Asset, mode backup.RestoreMode,
	target map[string]domain.Asset, nextID *domain.EngineAssetID,
) {
	for _, asset := range assets {
		stored, ok := target[asset.Code]
		if ok && mode == backup.RestoreModeInsertMissing {
			continue
		}
		if !ok {
			*nextID++
			stored.EngineAssetID = *nextID
		}
		target[asset.Code] = domain.Asset{
			Code:          asset.Code,
			Title:         asset.Title,
			AssetClass:    asset.AssetClass,
			EngineAssetID: stored.EngineAssetID,
		}
	}
}

func (r *memoryRealm) restoreRuntime(
	ctx context.Context, archive backup.Archive, opts backup.RestoreOptions,
) error {
	data := archive.Data
	rateLimits, err := domain.LimitMap(data.RateLimits)
	if err != nil {
		return err
	}
	orderSizeLimits, err := domain.LimitMap(data.OrderSizeLimits)
	if err != nil {
		return err
	}
	positionLimits, err := domain.LimitMap(data.PositionLimits)
	if err != nil {
		return err
	}
	spotFundsPnlBoundsLimits, err := domain.LimitMap(data.SpotFundsPnlBoundsLimits)
	if err != nil {
		return err
	}
	// Only assets survive a rebuild by code. Keep all tentative rows and
	// counters private until the isolated engine accepts the final balances.
	assets := maps.Clone(r.assets)
	nextAssetID, nextGroupID, nextAccountID := r.nextAssetID, r.nextGroupID, r.nextAccountID
	restoreAssets(data.Assets, opts.Mode, assets, &nextAssetID)
	defaultGroup, hadDefaultGroup := r.groups[""]
	groups := map[string]domain.AccountGroup{}
	for _, group := range data.Groups {
		nextGroupID++
		id := domain.EngineGroupID(nextGroupID)
		if group.Code == "" {
			id = 0
		} else if previous, ok := r.groups[group.Code]; ok {
			id = previous.EngineGroupID
		}
		groups[group.Code] = domain.AccountGroup{
			Code: group.Code, Title: group.Title, Currency: group.Currency, Notes: group.Notes,
			BlockReason: group.BlockReason, Blocked: group.Blocked,
			EngineGroupID: id,
		}
	}
	if hadDefaultGroup || data.DefaultGroupCurrency != "" {
		defaultGroup.Code = ""
		defaultGroup.Currency = data.DefaultGroupCurrency
		defaultGroup.EngineGroupID = 0
		groups[""] = defaultGroup
	}
	statusChanged := false
	accounts := map[domain.AccountID]domain.Account{}
	for _, account := range data.Accounts {
		pnl := account.Pnl
		if pnl == "" {
			pnl = "0"
		}
		nextAccountID++
		code := domain.AccountID(account.Code)
		id := nextAccountID
		if previous, ok := r.accounts[code]; ok {
			id = previous.EngineAccountID
			statusChanged = statusChanged || previous.Archived != account.Archived
		}
		accounts[code] = domain.Account{
			Code: code, Title: account.Title, Pnl: pnl, PnlHaltReason: account.PnlHaltReason,
			Currency: account.Currency, GroupCode: account.GroupCode,
			Notes: account.Notes, BlockReason: account.BlockReason,
			BlockPolicy: account.BlockPolicy, BlockCode: account.BlockCode,
			BlockDetails: account.BlockDetails,
			Blocked:      account.Blocked, Archived: account.Archived, EngineAccountID: id,
		}
	}
	balances := map[string]domain.Balance{}
	for _, b := range data.Balances {
		if err := restoreBalance(b, accounts, assets, balances); err != nil {
			return fmt.Errorf("store: restore balance %q/%q: %w", b.Account, b.Asset, err)
		}
	}
	if opts.CheckBalanceSeed == nil && (statusChanged || len(balances) != 0) {
		return errors.New("store: restore requires a balance seed check")
	}
	if len(balances) != 0 {
		prepared := memoryRealm{accounts: accounts, groups: groups, balances: balances}
		rows, err := prepared.listBalancesLocked(ctx, "", "")
		if err != nil {
			return err
		}
		var seedAccounts []domain.Account
		var seedAssets []domain.Asset
		seen := make(map[string]bool)
		addAsset := func(code string) {
			if !seen[code] {
				seedAssets = append(seedAssets, domain.Asset{Code: code, EngineAssetID: assets[code].EngineAssetID})
				seen[code] = true
			}
		}
		for _, row := range rows {
			if len(seedAccounts) == 0 || seedAccounts[len(seedAccounts)-1].Code != row.Account {
				seedAccounts = append(seedAccounts, domain.Account{
					Code: row.Account, EngineAccountID: accounts[row.Account].EngineAccountID,
				})
			}
			addAsset(row.Asset)
			for _, entry := range row.ShortProceeds {
				addAsset(entry.Currency)
			}
		}
		if err := opts.CheckBalanceSeed(rows, seedAccounts, seedAssets); err != nil {
			return err
		}
	}

	r.assets, r.groups, r.accounts, r.balances = assets, groups, accounts, balances
	r.nextAssetID, r.nextGroupID, r.nextAccountID = nextAssetID, nextGroupID, nextAccountID
	r.principals = map[string]domain.Principal{}
	for _, principal := range data.Principals {
		r.principals[principal.Code] = principal
	}
	r.rateLimits = rateLimits
	r.orderSizeLimits = orderSizeLimits
	r.positionLimits = positionLimits
	r.spotFundsPnlBoundsLimits = spotFundsPnlBoundsLimits
	r.adjustments = append([]domain.AccountAdjustmentRecord(nil), data.Adjustments...)
	r.orders = map[domain.ExternalID]domain.Order{}
	for _, record := range data.Orders {
		r.orders[record.Order.ExternalID] = record.Order
	}
	r.orderReviews = map[domain.ExternalID]domain.OrderReview{}
	for _, row := range data.OrderReviews {
		review := domain.OrderReview{Mode: row.Mode, Held: *row.Held}
		if !row.Connection.IsZero() {
			review.Destination = &domain.TradingDestination{
				Connection: row.Connection, VenueAccount: row.VenueAccount, Route: row.Route,
			}
		}
		r.orderReviews[row.Order] = review
	}
	r.attestations = map[domain.ExternalID]domain.EventAttestation{}
	r.events = make([]domain.OrderEvent, 0, len(data.OrderEvents))
	for _, event := range data.OrderEvents {
		if event.Attestation != nil {
			r.attestations[event.ExternalID] = *event.Attestation
			event.Attestation = nil
		}
		r.events = append(r.events, event)
	}
	r.trades = append([]domain.Trade(nil), data.Trades...)
	r.audit = append([]domain.AuditRow(nil), data.Audit...)
	r.instances = map[domain.ExternalID]domain.MarketDataInstance{}
	for _, instance := range data.MarketDataInstances {
		credentials := ""
		enabled := false
		if archive.CredentialForm == backup.CredentialFormPlaintext {
			credentials = string(instance.Credentials)
			enabled = instance.Enabled
		}
		r.instances[instance.ExternalID] = domain.MarketDataInstance{
			ExternalID:  instance.ExternalID,
			Provider:    instance.Provider,
			Label:       instance.Label,
			Credentials: credentials,
			Enabled:     enabled,
		}
	}
	r.instruments = map[string]domain.MarketDataInstrument{}
	for _, instrument := range data.MarketDataInstruments {
		base, baseOK := r.assets[instrument.BaseAsset]
		quote, quoteOK := r.assets[instrument.QuoteAsset]
		stored := domain.MarketDataInstrument{
			Instance:       instrument.Instance,
			ExternalSymbol: instrument.ExternalSymbol,
			BaseAsset:      instrument.BaseAsset,
			QuoteAsset:     instrument.QuoteAsset,
			ManualPrice:    instrument.ManualPrice,
			Enabled:        instrument.Enabled,
		}
		if baseOK {
			stored.BaseAssetID = base.EngineAssetID
		}
		if quoteOK {
			stored.QuoteAssetID = quote.EngineAssetID
		}
		r.instruments[instrumentKey(instrument.Instance, instrument.ExternalSymbol)] = stored
	}
	r.restoreSigningKeys(data.SigningKeys, opts.Mode)
	r.settings = map[string]string{}
	for _, entry := range data.Settings {
		r.settings[entry.Key] = entry.Value
	}
	r.mcpAccess = map[string]bool{}
	for key, value := range data.McpAccess {
		r.mcpAccess[key] = value
	}
	return nil
}

// Match relational.restoreBalances (backup_restore.go:366-433), including
// validation of historical P&L before a halt discards it.
func restoreBalance(
	b backup.Balance, accounts map[domain.AccountID]domain.Account,
	assets map[string]domain.Asset, balances map[string]domain.Balance,
) error {
	if err := domain.ValidatePnlHaltReason(b.RealizedPnlHaltReason); err != nil {
		return err
	}
	for _, field := range []struct{ name, value string }{
		{"available", b.Available},
		{"held", b.Held},
		{"incoming", b.Incoming},
		{"realized_pnl", b.RealizedPnl},
		{"average_entry_price", b.AverageEntryPrice},
	} {
		if field.value == "" {
			continue
		}
		if err := domain.ValidateDecimal(field.value); err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
	}
	if err := domain.ValidateAccountID(b.Account); err != nil {
		return domain.WithValidationPointer("", err)
	}
	if err := domain.ValidateAsset(b.Asset); err != nil {
		return err
	}
	if _, ok := accounts[b.Account]; !ok {
		return fmt.Errorf("unknown account: %w", domain.ErrInvalid)
	}
	if _, ok := assets[b.Asset]; !ok {
		return fmt.Errorf("unknown asset: %w", domain.ErrInvalid)
	}
	for _, entry := range b.ShortProceeds {
		if err := domain.ValidateAsset(entry.Currency); err != nil {
			return fmt.Errorf("proceeds currency %q: %w", entry.Currency, err)
		}
	}
	row := domain.Balance{Account: b.Account, Asset: b.Asset}
	if len(b.ShortProceeds) > 0 {
		row.ShortProceeds = b.ShortProceeds
	}
	if err := prepareShortProceeds(&row, assets); err != nil {
		return err
	}
	if err := relational.RequireAt("balance", b.UpdatedAt); err != nil {
		return err
	}
	at, err := relational.ParseStoredTime("balance.updated_at", relational.TimeString(b.UpdatedAt))
	if err != nil {
		return fmt.Errorf("%w: %w", err, domain.ErrInvalid)
	}
	row.UpdatedAt = at
	row.Available = relational.SettleOrZero(b.Available)
	row.Held = relational.SettleOrZero(b.Held)
	row.Incoming = relational.SettleOrZero(b.Incoming)
	row.RealizedPnlHaltReason = b.RealizedPnlHaltReason
	if relational.NullablePnl(b.RealizedPnl, b.RealizedPnlHaltReason) != nil {
		row.RealizedPnl = b.RealizedPnl
	}
	row.AverageEntryPrice = b.AverageEntryPrice
	balances[balanceKey(b.Account, b.Asset)] = row
	return nil
}

func (r *memoryRealm) restoreSigningKeys(
	keys []backup.SigningKey, mode backup.RestoreMode,
) {
	for _, key := range keys {
		existing, exists := r.signingKeys[key.KeyID]
		if exists && mode == backup.RestoreModeInsertMissing {
			continue
		}
		if exists {
			existing.CreatedAt = key.CreatedAt
			existing.Alg = key.Alg
			existing.PublicKey = append([]byte(nil), key.PublicKey...)
			r.signingKeys[key.KeyID] = existing
			continue
		}
		r.signingKeys[key.KeyID] = domain.SigningKey{
			CreatedAt:  key.CreatedAt,
			KeyID:      key.KeyID,
			Alg:        key.Alg,
			PrivateKey: []byte{},
			PublicKey:  append([]byte(nil), key.PublicKey...),
			Active:     false,
		}
	}
}

func (r *memoryRealm) sectionCount(_ context.Context, section backup.Section) int {
	switch section {
	case backup.SectionAccountsGroups:
		return len(r.groups) + len(r.accounts)
	case backup.SectionPositions:
		return len(r.balances)
	case backup.SectionRiskLimits:
		return len(r.rateLimits) + len(r.orderSizeLimits) + len(r.positionLimits) + len(r.spotFundsPnlBoundsLimits)
	case backup.SectionMarketData:
		return len(r.instances) + len(r.instruments)
	case backup.SectionGeneralSettings:
		return len(r.mcpAccess) + len(r.settings)
	case backup.SectionActivityHistory:
		return len(r.adjustments) + len(r.orders) + len(r.events) + len(r.trades)
	case backup.SectionAuditLog:
		return len(r.audit)
	default:
		return 0
	}
}

type recordedBalanceSeed struct {
	calls    int
	rows     []domain.Balance
	accounts []domain.Account
	assets   []domain.Asset
}

func (s *recordedBalanceSeed) check(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
	s.calls++
	s.rows, s.accounts, s.assets = rows, accounts, assets
	return pitengine.CheckBalanceSeed(rows, accounts, assets)
}

func balanceRestoreArchive() backup.Archive {
	return testArchive(backup.Scope{All: true}, backup.Data{
		Accounts: []backup.Account{{Code: "A", GroupCode: "desk"}},
		Groups:   []backup.AccountGroup{{Code: "desk", Currency: "USD"}},
		Assets:   []backup.Asset{{Code: "AAPL"}, {Code: "USD"}, {Code: "EUR"}},
		Balances: []backup.Balance{{
			Account: "A", Asset: "AAPL", Available: "-5",
			UpdatedAt:   time.Date(2026, 6, 22, 14, 0, 0, 0, time.FixedZone("east", 7200)),
			RealizedPnl: "12.5", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
			ShortProceeds: []domain.ShortProceeds{
				{Currency: "USD", Amount: "7.125"}, {Currency: "EUR", Amount: "4.01"},
			},
		}},
	})
}

func TestMemoryRestoreInvalidBalance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*backup.Archive, *backup.Balance)
	}{
		{"format 6 populated", func(a *backup.Archive, _ *backup.Balance) { a.Manifest.FormatVersion = 6 }},
		{"format 6 empty", func(a *backup.Archive, b *backup.Balance) {
			a.Manifest.FormatVersion = 6
			b.ShortProceeds = []domain.ShortProceeds{}
		}},
		{"currency grammar", func(a *backup.Archive, b *backup.Balance) {
			a.Data.Assets = append(a.Data.Assets, backup.Asset{Code: "US D"})
			b.ShortProceeds[0].Currency = "US D"
		}},
		{"unknown currency", func(_ *backup.Archive, b *backup.Balance) { b.ShortProceeds[0].Currency = "CAD" }},
		{"duplicate currency", func(_ *backup.Archive, b *backup.Balance) { b.ShortProceeds[0].Currency = "EUR" }},
		{"missing account", func(a *backup.Archive, _ *backup.Balance) { a.Data.Accounts = nil }},
		{"missing asset", func(a *backup.Archive, _ *backup.Balance) { a.Data.Assets = a.Data.Assets[1:] }},
		{"available", func(_ *backup.Archive, b *backup.Balance) { b.Available = "1e3" }},
		{"held", func(_ *backup.Archive, b *backup.Balance) { b.Held = "1e3" }},
		{"incoming", func(_ *backup.Archive, b *backup.Balance) { b.Incoming = "1e3" }},
		{"halt reason", func(_ *backup.Archive, b *backup.Balance) { b.RealizedPnlHaltReason = "unknown" }},
		{"halted pnl", func(_ *backup.Archive, b *backup.Balance) { b.RealizedPnl = "1e3" }},
		{"price", func(_ *backup.Archive, b *backup.Balance) { b.AverageEntryPrice = "1e3" }},
		{"zero time", func(_ *backup.Archive, b *backup.Balance) { b.UpdatedAt = time.Time{} }},
		{"UTC overflow", func(_ *backup.Archive, b *backup.Balance) {
			b.UpdatedAt = time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("west", -3600))
		}},
		{"asset separator", func(a *backup.Archive, b *backup.Balance) {
			a.Data.Assets[0].Code, b.Asset = "B\x00C", "B\x00C"
		}},
		{"account separator", func(a *backup.Archive, b *backup.Balance) {
			a.Data.Accounts[0].Code, b.Account = "A\x00B", "A\x00B"
			a.Data.Assets[0].Code, b.Asset = "C", "C"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMemoryStore("invalid.db").realm
			a := balanceRestoreArchive()
			b := &a.Data.Balances[0]
			tc.change(&a, b)
			key := fmt.Sprintf("%q/%q", b.Account, b.Asset)
			var seed recordedBalanceSeed
			assertMemoryIsolationRefusal(t, r, domain.ErrInvalid, func() error {
				_, err := r.RestoreBackup(t.Context(), a, backup.RestoreOptions{
					Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: seed.check,
				})
				if seed.calls != 0 || err == nil || !strings.Contains(err.Error(), key) {
					t.Errorf("want %s refused before seed, calls=%d err=%v", key, seed.calls, err)
				}
				if pointer := domain.ValidationPointer(err); tc.name == "account separator" && pointer != "" {
					t.Errorf("balance account validation pointer = %q, want empty", pointer)
				}
				return err
			})
		})
	}
}

func TestMemoryRestoreBalanceShape(t *testing.T) {
	for _, name := range []string{"short", "empty bucket", "no proceeds", "format 6 absent"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := newMemoryStore("shape.db").realm
			a := balanceRestoreArchive()
			b := &a.Data.Balances[0]
			want := domain.Balance{
				Account: "A", Asset: "AAPL", AccountCurrency: "USD", UpdatedAt: backupTestTime(),
				Available: "-5", Held: "0", Incoming: "0", RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx,
			}
			switch name {
			case "short":
				want.ShortProceeds = []domain.ShortProceeds{
					{Currency: "EUR", Amount: "4.01"}, {Currency: "USD", Amount: "7.125"},
				}
			case "empty bucket":
				b.ShortProceeds = []domain.ShortProceeds{}
			case "no proceeds":
				b.ShortProceeds, b.Available, b.RealizedPnlHaltReason, b.AverageEntryPrice = nil, "", "", "21.4"
				want.Available, want.RealizedPnlHaltReason, want.RealizedPnl, want.AverageEntryPrice = "0", "", "12.5", "21.4"
			case "format 6 absent":
				a.Manifest.FormatVersion = 6
				b.ShortProceeds = nil
			}
			before := fmt.Sprintf("%#v", a)
			var seed recordedBalanceSeed
			_, err := r.RestoreBackup(ctx, a, backup.RestoreOptions{
				Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: seed.check,
			})
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprintf("%#v", a) != before {
				t.Error("restore mutated the archive")
			}
			if seed.calls != 1 || !reflect.DeepEqual(seed.rows, []domain.Balance{want}) {
				t.Errorf("seed calls=%d rows=%#v, want %#v", seed.calls, seed.rows, want)
			}
			if len(b.ShortProceeds) > 0 {
				b.ShortProceeds[0].Amount = "999"
			}
			got, ok, err := r.GetBalance(ctx, "A", "AAPL")
			if err != nil || !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("GetBalance = %#v ok=%t err=%v, want %#v", got, ok, err, want)
			}
			out, err := r.ExportBackup(ctx, backup.Scope{All: true})
			wantExport := []backup.Balance{{
				Account: want.Account, Asset: want.Asset, UpdatedAt: want.UpdatedAt, ShortProceeds: want.ShortProceeds,
				Available: want.Available, Held: want.Held, Incoming: want.Incoming, RealizedPnl: want.RealizedPnl,
				RealizedPnlHaltReason: want.RealizedPnlHaltReason, AverageEntryPrice: want.AverageEntryPrice,
			}}
			if err != nil || !reflect.DeepEqual(out.Data.Balances, wantExport) {
				t.Errorf("export = %#v err=%v, want %#v", out.Data.Balances, err, wantExport)
			}
		})
	}
}

func restorePublicKey(seedByte byte) ed25519.PublicKey {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seedByte}, ed25519.SeedSize))
	return key.Public().(ed25519.PublicKey)
}

func restoreOrderAndEvent(orderID, eventID domain.ExternalID) (domain.Order, domain.OrderEvent) {
	order := restoredOrder(orderID, "A")
	order.At = backupTestTime()
	order.Status = domain.OrderStatusCancelled
	order.Leaves, order.ReservedQuantity = "0", "0"
	return order, domain.OrderEvent{
		ExternalID: eventID, Order: order.ExternalID, Type: domain.OrderEventCancelled,
		Source: order.Source, At: order.At,
		Payload: domain.OrderEventPayload{OrderStatus: string(order.Status), LeavesQuantity: order.Leaves},
	}
}

func overwriteRestoreArchive() backup.Archive {
	a := balanceRestoreArchive()
	a.Data.SigningKeys = []backup.SigningKey{{
		KeyID: "new", CreatedAt: backupTestTime(), Alg: fwsigning.AlgEd25519, PublicKey: restorePublicKey(0x53),
	}}
	order, event := restoreOrderAndEvent("order", "new")
	a.Data.Orders = []backup.OrderRecord{{Order: order}}
	a.Data.OrderEvents = []domain.OrderEvent{event}
	return a
}

func restoreTarget(t *testing.T, archived bool) *memoryRealm {
	t.Helper()
	r := newMemoryStore("target.db").realm
	r.assetClasses["stock"] = domain.AssetClass{Code: "stock", Title: "Stocks"}
	r.signingKeys["old"] = domain.SigningKey{
		KeyID: "old", CreatedAt: backupTestTime(), Alg: fwsigning.AlgEd25519, Active: true,
		PrivateKey: bytes.Repeat([]byte{0x51}, ed25519.SeedSize), PublicKey: restorePublicKey(0x51),
	}
	for _, code := range []string{"OLD", "EUR"} {
		if _, err := r.CreateAsset(t.Context(), domain.Asset{Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.CreateGroup(t.Context(), domain.AccountGroup{Code: "desk", Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateAccount(t.Context(), domain.Account{
		Code: "A", Archived: archived, Blocked: true, BlockReason: "hold", GroupCode: "desk",
	}); err != nil {
		t.Fatal(err)
	}
	order, event := restoreOrderAndEvent("old-order", "old")
	order.BaseAsset, order.QuoteAsset = "OLD", "EUR"
	r.orders[order.ExternalID] = order
	r.events = []domain.OrderEvent{event}
	if err := r.UpsertBalance(t.Context(), domain.Balance{
		Account: "A", Asset: "OLD", Available: "7", UpdatedAt: backupTestTime(),
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMemoryRestoreReactivation(t *testing.T) {
	ctx := t.Context()
	r := restoreTarget(t, true)
	oldAccount, oldGroup := r.accounts["A"], r.groups["desk"]
	oldEvents := r.events
	a := overwriteRestoreArchive()
	a.Data.Accounts[0].Blocked, a.Data.Accounts[0].BlockReason = true, "hold"
	a.Data.Balances = append([]backup.Balance{{
		Account: "A", Asset: "USD", Available: "50", UpdatedAt: backupTestTime(),
	}}, a.Data.Balances...)
	var seed recordedBalanceSeed
	_, err := r.RestoreBackup(ctx, a, backup.RestoreOptions{
		Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: seed.check,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, ok, err := r.GetAccount(ctx, "A")
	if err != nil || !ok || account.Archived || !account.Blocked || account.EngineAccountID != oldAccount.EngineAccountID {
		t.Fatalf("reactivated account = %+v, ok=%t err=%v", account, ok, err)
	}
	group, ok, err := r.GetGroup(ctx, "desk")
	if err != nil || !ok || group.EngineGroupID != oldGroup.EngineGroupID {
		t.Fatalf("restored group = %+v, ok=%t err=%v", group, ok, err)
	}
	rows, err := r.ListBalances(ctx, "", "")
	if err != nil || len(rows) != 2 || rows[0].Asset != "AAPL" || rows[1].Asset != "USD" ||
		rows[0].AccountCurrency != "USD" || rows[1].AccountCurrency != "USD" ||
		seed.calls != 1 || !reflect.DeepEqual(seed.rows, rows) {
		t.Fatalf("reactivation seed calls=%d rows=%+v, published=%+v err=%v", seed.calls, seed.rows, rows, err)
	}
	wantAccounts := []domain.Account{{Code: "A", EngineAccountID: account.EngineAccountID}}
	var wantAssets []domain.Asset
	for _, code := range []string{"AAPL", "EUR", "USD"} {
		asset, ok, err := r.GetAsset(ctx, code)
		if err != nil || !ok {
			t.Fatalf("asset %s ok=%t err=%v", code, ok, err)
		}
		wantAssets = append(wantAssets, domain.Asset{Code: code, EngineAssetID: asset.EngineAssetID})
	}
	if !reflect.DeepEqual(seed.accounts, wantAccounts) || !reflect.DeepEqual(seed.assets, wantAssets) {
		t.Fatalf("seed dictionaries = %+v %+v, want %+v %+v", seed.accounts, seed.assets, wantAccounts, wantAssets)
	}
	if r.assetClasses["stock"].Title != "Stocks" || !r.signingKeys["old"].Active ||
		!bytes.Equal(r.signingKeys["old"].PrivateKey, bytes.Repeat([]byte{0x51}, ed25519.SeedSize)) ||
		!bytes.Equal(r.signingKeys["new"].PublicKey, restorePublicKey(0x53)) {
		t.Fatal("overwrite lost asset classes or failed to merge signing keys")
	}
	if oldEvents[0].ExternalID != "old" || len(r.events) != 1 || r.events[0].ExternalID != "new" {
		t.Fatal("overwrite failed to replace events independently")
	}
}

func TestMemoryRestoreSeedRefusal(t *testing.T) {
	for _, archived := range []bool{false, true} {
		t.Run(fmt.Sprintf("archived=%t", archived), func(t *testing.T) {
			r := restoreTarget(t, archived)
			a := overwriteRestoreArchive()
			a.Data.Accounts[0].Archived = archived
			a.Data.Balances[0].Available = "0"
			var seed recordedBalanceSeed
			assertMemoryIsolationRefusal(t, r, domain.ErrInvalid, func() error {
				_, err := r.RestoreBackup(t.Context(), a, backup.RestoreOptions{
					Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: seed.check,
				})
				if seed.calls != 1 || len(seed.rows) != 1 || seed.rows[0].Available != "0" ||
					len(seed.rows[0].ShortProceeds) != 2 || err == nil || !strings.Contains(err.Error(), "rejected") {
					t.Errorf("want SDK refusal, calls=%d rows=%+v err=%v", seed.calls, seed.rows, err)
				}
				return err
			})
		})
	}
}

func TestMemoryRestoreSeedRequired(t *testing.T) {
	for _, name := range []string{"balance", "internal"} {
		t.Run(name, func(t *testing.T) {
			r := restoreTarget(t, false)
			a := overwriteRestoreArchive()
			opts := backup.RestoreOptions{Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite}
			sentinel := errors.New("seed failed")
			var seed recordedBalanceSeed
			if name == "internal" {
				opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
					if err := seed.check(rows, accounts, assets); err != nil {
						return err
					}
					return domain.Internal(sentinel)
				}
			}
			before := fmt.Sprintf("%#v", r)
			_, err := r.RestoreBackup(t.Context(), a, opts)
			if err == nil || errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("want internal refusal, got %v", err)
			}
			if name == "internal" {
				if seed.calls != 1 || !errors.Is(err, sentinel) {
					t.Errorf("lost seed error, calls=%d err=%v", seed.calls, err)
				}
			} else if !strings.Contains(err.Error(), "balance seed check") {
				t.Errorf("missing check not identified: %v", err)
			}
			if fmt.Sprintf("%#v", r) != before {
				t.Error("internal refusal changed the realm")
			}
		})
	}

	for _, tc := range []struct {
		name         string
		existing     *domain.Account
		wantArchived bool
		wantBlocked  bool
		requireCheck bool
	}{
		{
			name: "reactivate", existing: &domain.Account{Code: "A", Archived: true, Blocked: true},
			wantArchived: false, wantBlocked: true, requireCheck: true,
		},
		{
			name: "archive", existing: &domain.Account{Code: "A", Blocked: true},
			wantArchived: true, wantBlocked: true, requireCheck: true,
		},
		{name: "block only", existing: &domain.Account{Code: "A"}, wantBlocked: true},
		{name: "new archived", wantArchived: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			r := newMemoryStore("status.db").realm
			if tc.existing != nil {
				if _, err := r.CreateAccount(ctx, *tc.existing); err != nil {
					t.Fatal(err)
				}
			}
			scope := backup.Scope{All: true}
			a := testArchive(scope, backup.Data{Accounts: []backup.Account{{
				Code: "A", Archived: tc.wantArchived, Blocked: tc.wantBlocked,
			}}})
			opts := backup.RestoreOptions{Scope: scope, Mode: backup.RestoreModeOverwrite}
			before := fmt.Sprintf("%#v", r)
			_, err := r.RestoreBackup(ctx, a, opts)
			if tc.requireCheck {
				if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "balance seed check") {
					t.Fatalf("want internal refusal for missing balance seed check, got %v", err)
				}
				if fmt.Sprintf("%#v", r) != before {
					t.Error("internal refusal changed the realm")
				}
				var seed recordedBalanceSeed
				opts.CheckBalanceSeed = seed.check
				_, err = r.RestoreBackup(ctx, a, opts)
				if seed.calls != 0 {
					t.Fatalf("empty status change calls=%d, want 0", seed.calls)
				}
			}
			if err != nil {
				t.Fatalf("status restore failed: %v", err)
			}
			account, ok := r.accounts["A"]
			if !ok || account.Archived != tc.wantArchived || account.Blocked != tc.wantBlocked {
				t.Fatalf("account A present=%t archived=%t blocked=%t, want present archived=%t blocked=%t",
					ok, account.Archived, account.Blocked, tc.wantArchived, tc.wantBlocked)
			}
		})
	}
}

func TestMemoryRestoreSettingsSkipSeed(t *testing.T) {
	r := restoreTarget(t, false)
	ctx := t.Context()
	if _, err := r.CreateAsset(ctx, domain.Asset{Code: "USD"}); err != nil {
		t.Fatal(err)
	}
	b := domain.Balance{Account: "A", Asset: "OLD", Available: "0", UpdatedAt: backupTestTime(),
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "5"}}}
	if err := r.UpsertBalance(ctx, b); err != nil {
		t.Fatal(err)
	}
	scope := backup.Scope{Sections: []backup.Section{backup.SectionGeneralSettings}}
	a := testArchive(scope, backup.Data{Settings: []backup.SettingEntry{{Key: "setting", Value: "value"}}})
	var seed recordedBalanceSeed
	_, err := r.RestoreBackup(ctx, a, backup.RestoreOptions{
		Scope: scope, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: seed.check,
	})
	if err != nil || seed.calls != 0 || r.settings["setting"] != "value" ||
		!reflect.DeepEqual(r.balances[balanceKey("A", "OLD")], b) {
		t.Fatalf("settings restore touched runtime, calls=%d err=%v", seed.calls, err)
	}
}

func TestMemoryRestoreBlocksBalanceWriter(t *testing.T) {
	ctx := t.Context()
	r := restoreTarget(t, false)
	entered, resume := make(chan struct{}), make(chan struct{})
	refused := errors.New("late refusal")
	restore, write := make(chan error, 1), make(chan error, 1)
	opts := backup.RestoreOptions{Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite}
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		if err := pitengine.CheckBalanceSeed(rows, accounts, assets); err != nil {
			return err
		}
		close(entered)
		<-resume
		return domain.Internal(refused)
	}
	go func() {
		_, err := r.RestoreBackup(ctx, balanceRestoreArchive(), opts)
		restore <- err
	}()
	select {
	case <-entered:
	case err := <-restore:
		t.Fatalf("restore returned before seed: %v", err)
	}
	contended := make(chan struct{}, 1)
	r.mu.contended = contended
	go func() {
		write <- r.UpsertBalance(ctx, domain.Balance{Account: "A", Asset: "OLD", Available: "9", UpdatedAt: backupTestTime()})
	}()
	select {
	case <-contended:
		close(resume)
	case err := <-write:
		close(resume)
		t.Fatalf("writer returned inside seed: %v, restore: %v", err, <-restore)
	}
	if err := <-restore; !errors.Is(err, refused) {
		t.Fatalf("restore error = %v", err)
	}
	if err := <-write; err != nil {
		t.Fatal(err)
	}
	got, ok, err := r.GetBalance(ctx, "A", "OLD")
	if err != nil || !ok || got.Available != "9" || got.AccountCurrency != "EUR" || len(r.balances) != 1 {
		t.Fatalf("write after refusal = %+v ok=%t err=%v", got, ok, err)
	}
}

func TestMemoryRealmOrderReviewBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newMemoryStore("review-backup-source.db").realm
	src.orderReviews["held-order"] = domain.OrderReview{Mode: "hold", Held: true}
	src.orderReviews["immediate-order"] = domain.OrderReview{Mode: "immediate"}
	for id := range src.orderReviews {
		src.orders[id] = domain.Order{
			ExternalID: id, Status: domain.OrderStatusAwaitingReview,
		}
	}
	archive, err := src.ExportBackup(ctx, backup.Scope{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Data.OrderReviews) != 2 {
		t.Fatalf("exported reviews=%+v, want two", archive.Data.OrderReviews)
	}
	for _, row := range archive.Data.OrderReviews {
		if row.Held == nil || *row.Held != src.orderReviews[row.Order].Held {
			t.Fatalf("exported review=%+v, want held=%t", row, src.orderReviews[row.Order].Held)
		}
	}
	dst := newMemoryStore("review-backup-target.db").realm
	opts := backup.RestoreOptions{
		Scope: backup.Scope{All: true}, Mode: backup.RestoreModeReplaceAll, CheckBalanceSeed: pitengine.CheckBalanceSeed,
	}
	if _, err := dst.RestoreBackup(ctx, archive, opts); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dst.orderReviews, src.orderReviews) {
		t.Fatalf("restored reviews=%+v, want %+v", dst.orderReviews, src.orderReviews)
	}
	invalid := archive
	invalid.Data.OrderReviews = append([]backup.OrderReview(nil), archive.Data.OrderReviews...)
	invalid.Data.OrderReviews[1].Held = nil
	invalid.Data.Assets = []backup.Asset{{Code: "must-not-land"}}
	_, err = dst.RestoreBackup(ctx, invalid, opts)
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "missing held") || !strings.Contains(err.Error(), fmt.Sprintf("%q", invalid.Data.OrderReviews[1].Order)) {
		t.Fatalf("restore error=%v, want order and missing held ErrInvalid", err)
	}
	if _, ok := dst.assets["must-not-land"]; ok {
		t.Fatal("missing held restore added asset must-not-land")
	}
	if !reflect.DeepEqual(dst.orderReviews, src.orderReviews) {
		t.Fatalf("missing held restore changed reviews=%+v, want %+v", dst.orderReviews, src.orderReviews)
	}
}

func TestMemoryRealmPositionLimitsBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newMemoryStore("position-backup-source.db").realm
	limit := domain.LimitPosition{Mode: domain.RuleModeReject,
		Scope: domain.ScopeAccountAsset, Account: "acc-1", Asset: "AAPL", MaxPosition: "10.00000001", MaxShort: "4.5",
	}
	if _, err := src.CreateAsset(ctx, domain.Asset{Code: "AAPL"}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateAccount(ctx, domain.Account{Code: "acc-1"}); err != nil {
		t.Fatal(err)
	}
	if err := src.PutPositionLimit(ctx, limit); err != nil {
		t.Fatal(err)
	}
	archive, err := src.ExportBackup(ctx, backup.Scope{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Data.PositionLimits) != 1 || archive.Data.PositionLimits[0] != limit {
		t.Fatalf("exported position limits = %+v, want %+v", archive.Data.PositionLimits, limit)
	}
	dst := newMemoryStore("position-backup-target.db").realm
	stale := limit
	stale.Asset = "USD"
	if err := dst.PutPositionLimit(ctx, stale); err != nil {
		t.Fatal(err)
	}
	summary, err := dst.RestoreBackup(ctx, archive, backup.RestoreOptions{
		CheckBalanceSeed: pitengine.CheckBalanceSeed,
		Scope:            backup.Scope{All: true}, Mode: backup.RestoreModeReplaceAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := dst.ListPositionLimits(ctx, "")
	if err != nil || len(got) != 1 || got[0] != limit {
		t.Fatalf("restored position limits = %+v, err=%v, want %+v", got, err, limit)
	}
	if summary.Applied[backup.SectionRiskLimits] != 1 {
		t.Fatalf("applied risk limits = %d, want 1", summary.Applied[backup.SectionRiskLimits])
	}
}

func TestMemoryRealmRestoreAssetsHonorsMode(t *testing.T) {
	t.Parallel()
	modes := []struct {
		name              string
		mode              backup.RestoreMode
		wantExistingTitle string
		wantExistingClass string
	}{
		{
			name: "insert missing", mode: backup.RestoreModeInsertMissing,
			wantExistingTitle: "old title", wantExistingClass: "old-class",
		},
		{
			name: "overwrite", mode: backup.RestoreModeOverwrite,
			wantExistingTitle: "new title", wantExistingClass: "new-class",
		},
		{
			name: "replace all", mode: backup.RestoreModeReplaceAll,
			wantExistingTitle: "new title", wantExistingClass: "new-class",
		},
	}
	paths := []struct {
		name  string
		scope backup.Scope
	}{
		{
			name: "non runtime",
			scope: backup.Scope{Sections: []backup.Section{
				backup.SectionGeneralSettings,
			}},
		},
		{name: "runtime", scope: backup.Scope{All: true}},
	}
	for _, path := range paths {
		for _, mode := range modes {
			t.Run(path.name+"/"+mode.name, func(t *testing.T) {
				ctx := context.Background()
				realm := newMemoryStore(
					"restore-assets-" + path.name + "-" + string(mode.mode) + ".db",
				).realm
				for _, class := range []string{"old-class", "new-class"} {
					if err := realm.CreateAssetClass(
						ctx,
						domain.AssetClass{Code: class},
					); err != nil {
						t.Fatalf("CreateAssetClass(%s): %v", class, err)
					}
				}
				existing, err := realm.CreateAsset(ctx, domain.Asset{
					Code: "existing", Title: "old title", AssetClass: "old-class",
				})
				if err != nil {
					t.Fatalf("CreateAsset(existing): %v", err)
				}

				_, err = realm.RestoreBackup(
					ctx,
					testArchive(
						backup.Scope{Sections: []backup.Section{
							backup.SectionGeneralSettings,
						}},
						backup.Data{Assets: []backup.Asset{
							{
								Code: "existing", Title: "new title",
								AssetClass: "new-class",
							},
							{
								Code: "missing", Title: "missing title",
								AssetClass: "new-class",
							},
						}},
					),
					backup.RestoreOptions{Scope: path.scope, Mode: mode.mode, CheckBalanceSeed: pitengine.CheckBalanceSeed},
				)
				if err != nil {
					t.Fatalf("RestoreBackup: %v", err)
				}

				gotExisting, ok, err := realm.GetAsset(ctx, existing.Code)
				if err != nil || !ok {
					t.Fatalf(
						"GetAsset(existing) = %+v, ok=%v, err=%v",
						gotExisting,
						ok,
						err,
					)
				}
				if gotExisting.Title != mode.wantExistingTitle ||
					gotExisting.AssetClass != mode.wantExistingClass ||
					gotExisting.EngineAssetID != existing.EngineAssetID {
					t.Fatalf(
						"existing asset = %+v, want title=%q class=%q id=%d",
						gotExisting,
						mode.wantExistingTitle,
						mode.wantExistingClass,
						existing.EngineAssetID,
					)
				}
				gotMissing, ok, err := realm.GetAsset(ctx, "missing")
				if err != nil || !ok {
					t.Fatalf(
						"GetAsset(missing) = %+v, ok=%v, err=%v",
						gotMissing,
						ok,
						err,
					)
				}
				if gotMissing.Title != "missing title" ||
					gotMissing.AssetClass != "new-class" ||
					gotMissing.EngineAssetID == 0 ||
					gotMissing.EngineAssetID == existing.EngineAssetID {
					t.Fatalf(
						"missing asset = %+v, want inserted with a fresh stable id",
						gotMissing,
					)
				}
			})
		}
	}
}

func TestLocalNodeRestoreRollbackPreservesActiveSigningPrivateMaterial(t *testing.T) {
	ctx := context.Background()
	real := newMemoryStore("restore-signing-rollback.db")
	realm, err := real.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm: %v", err)
	}
	privateKey := bytes.Repeat([]byte{0x51}, 32)
	publicKey := ed25519.NewKeyFromSeed(privateKey).Public().(ed25519.PublicKey)
	if err := realm.RotateSigningKey(ctx, domain.SigningKey{
		CreatedAt: time.Now().UTC(),
		KeyID:     "target-active", Alg: "ed25519", PrivateKey: privateKey,
		PublicKey: publicKey, Active: true,
	}); err != nil {
		t.Fatalf("RotateSigningKey: %v", err)
	}
	wrapped := newRealmWrapStore(real, func(inner store.RealmStore) store.RealmStore {
		return &failRestoreAuditRealm{RealmStore: inner}
	})
	n := newTestNodeWithStore(t, wrapped, newFakeEngine(), failOnFatal(t))
	archive := backup.NewArchive(
		time.Now(), "test", backup.RealmLabel{Code: string(domain.DefaultRealm)},
		backup.Scope{Sections: []backup.Section{backup.SectionGeneralSettings}},
		backup.Data{SigningKeys: []backup.SigningKey{{
			KeyID: "incoming", Alg: "ed25519",
			PublicKey: bytes.Repeat([]byte{0x53}, 32), Active: true,
		}}},
		backup.CredentialFormPlaintext,
	)
	if _, _, err := n.RestoreBackup(ctx, NewMutationKey(), archive, backup.RestoreOptions{
		Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite,
	}, testCaller); !errors.Is(err, errRestoreAuditFailed) {
		t.Fatalf("RestoreBackup: got %v, want errRestoreAuditFailed", err)
	}
	active, ok, err := realm.GetActiveSigningKey(ctx)
	if err != nil || !ok {
		t.Fatalf("GetActiveSigningKey after rollback: ok=%v err=%v", ok, err)
	}
	if active.KeyID != "target-active" || !active.Active ||
		!bytes.Equal(active.PrivateKey, privateKey) {
		t.Fatalf("active key after rollback = %+v, want byte-exact target material", active)
	}
	incoming, err := realm.GetSigningKey(ctx, "incoming")
	if err != nil || incoming.Active || len(incoming.PrivateKey) != 0 {
		t.Fatalf("incoming signing key = %+v, %v, want inactive public identity", incoming, err)
	}
}

// A host's realm store may lose a key that the rollback archive cannot restore.
type lostSigningKeyRealm struct{ failRestoreAuditRealm }

func (*lostSigningKeyRealm) ListSigningKeys(context.Context) ([]domain.SigningKey, error) {
	return nil, nil
}

func TestLocalNodeRestoreRollbackRefusesWithoutSigningKey(t *testing.T) {
	ctx := context.Background()
	real := newMemoryStore("restore-signing-rollback-prune.db")
	realm, err := real.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm: %v", err)
	}
	privateKey := bytes.Repeat([]byte{0x61}, 32)
	if err := realm.RotateSigningKey(ctx, domain.SigningKey{
		CreatedAt:  time.Now().UTC(),
		KeyID:      "target-active",
		Alg:        "ed25519",
		PrivateKey: privateKey,
		PublicKey:  ed25519.NewKeyFromSeed(privateKey).Public().(ed25519.PublicKey),
		Active:     true,
	}); err != nil {
		t.Fatalf("RotateSigningKey: %v", err)
	}

	wrapped := newRealmWrapStore(real, func(inner store.RealmStore) store.RealmStore {
		return &lostSigningKeyRealm{failRestoreAuditRealm{RealmStore: inner}}
	})
	engine := newFakeEngine()
	n := newTestNodeWithStore(t, wrapped, engine, failOnFatal(t))
	var fatalErr error
	n.fatal = func(err error) { fatalErr = err }

	archive := backup.NewArchive(
		time.Now(),
		"test",
		backup.RealmLabel{Code: "foreign-realm"},
		backup.Scope{Sections: []backup.Section{backup.SectionGeneralSettings}},
		backup.Data{SigningKeys: []backup.SigningKey{{
			KeyID:     "incoming",
			Alg:       "ed25519",
			PublicKey: bytes.Repeat([]byte{0x63}, 32),
			Active:    true,
		}}},
		backup.CredentialFormPlaintext,
	)
	_, _, err = n.RestoreBackup(ctx, NewMutationKey(), archive, backup.RestoreOptions{
		Scope: backup.Scope{All: true},
		Mode:  backup.RestoreModeReplaceAll,
	}, testCaller)
	if err == nil {
		t.Fatal("RestoreBackup succeeded, want injected post-commit audit failure")
	}
	if !errors.Is(err, errRestoreAuditFailed) {
		t.Fatalf("RestoreBackup error = %v, want audit failure", err)
	}
	for _, want := range []string{
		"rollback not attempted",
		"target-active",
		"archive cannot carry",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("RestoreBackup error = %v, want %q", err, want)
		}
	}
	if fatalErr == nil || !errors.Is(fatalErr, errRestoreAuditFailed) {
		t.Fatalf("fatal error = %v, want reconciliation with audit failure", fatalErr)
	}
	if !engine.running {
		t.Fatal("engine stopped for non-runtime failed restore")
	}

	incoming, err := realm.GetSigningKey(ctx, "incoming")
	if err != nil {
		t.Fatalf("incoming signing key missing after refused rollback: %v", err)
	}
	if incoming.Active || len(incoming.PrivateKey) != 0 {
		t.Fatalf("incoming signing key = %+v, want committed verify-only inactive key", incoming)
	}
}
