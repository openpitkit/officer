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
	"fmt"
	"sort"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

func (r *memoryRealm) CreatePrincipal(
	_ context.Context, principal domain.Principal,
) error {
	if _, ok := r.principals[principal.Code]; ok {
		return domain.ErrAlreadyExists
	}
	r.principals[principal.Code] = principal
	return nil
}

func (r *memoryRealm) GetPrincipal(
	_ context.Context, code string,
) (domain.Principal, bool, error) {
	principal, ok := r.principals[code]
	return principal, ok, nil
}

func (r *memoryRealm) ListPrincipals(context.Context) ([]domain.Principal, error) {
	out := make([]domain.Principal, 0, len(r.principals))
	for _, principal := range r.principals {
		out = append(out, principal)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
}

func (r *memoryRealm) UpdatePrincipal(
	_ context.Context, principal domain.Principal,
) error {
	if _, ok := r.principals[principal.Code]; !ok {
		return domain.ErrNotFound
	}
	r.principals[principal.Code] = principal
	return nil
}

func (r *memoryRealm) DeletePrincipal(_ context.Context, code string) error {
	if _, ok := r.principals[code]; !ok {
		return domain.ErrNotFound
	}
	delete(r.principals, code)
	return nil
}

func (r *memoryRealm) CreateAccount(
	ctx context.Context, account domain.Account,
) (domain.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Account{}, err
	}
	if _, ok := r.accounts[account.Code]; ok {
		return domain.Account{}, domain.ErrAlreadyExists
	}
	if account.GroupCode != "" {
		if _, ok := r.groups[account.GroupCode]; !ok {
			return domain.Account{}, domain.ErrInvalid
		}
	}
	if err := r.validateTradingAccessModes(account, r.tradingAccess); err != nil {
		return domain.Account{}, err
	}
	r.nextAccountID++
	account.EngineAccountID = r.nextAccountID
	if account.Pnl == "" {
		account.Pnl = "0"
	}
	r.accounts[account.Code] = account
	return account, nil
}

func (r *memoryRealm) GetAccount(
	_ context.Context, code domain.AccountID,
) (domain.Account, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	account, ok := r.accounts[code]
	account = r.accountWithCurrencyCascade(account)
	return account, ok, nil
}

func (r *memoryRealm) ListAccounts(ctx context.Context) ([]domain.Account, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listAccountsLocked(ctx)
}

func (r *memoryRealm) listAccountsLocked(context.Context) ([]domain.Account, error) {
	out := make([]domain.Account, 0, len(r.accounts))
	for _, account := range r.accounts {
		out = append(out, r.accountWithCurrencyCascade(account))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
}

// venueAccess mirrors the SQLite list flag: a grant to the account itself, or
// to the group when one is given. Pass an empty account for a group row; the
// default group's empty code matches no grant.
func (r *memoryRealm) venueAccess(account domain.AccountID, group string) bool {

	for _, access := range r.tradingAccess {
		if account != "" && access.Account == account {
			return true
		}
		if group != "" && access.AccountGroup == group {
			return true
		}
	}
	return false
}

func (r *memoryRealm) ListAccountRows(
	ctx context.Context, filter store.AccountListFilter,
) (store.AccountListPage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.AccountListPage{}, err
	}
	if filter.Venue != (store.VenueFilter{}) {
		return store.AccountListPage{}, fmt.Errorf(
			"memory store: venue filter is not supported: %w", domain.ErrNotImplemented)
	}
	accounts, err := r.listAccountsLocked(ctx)
	if err != nil {
		return store.AccountListPage{}, err
	}
	out := make([]store.AccountListRow, 0, len(accounts))
	for _, account := range accounts {
		row := store.AccountListRow{
			Account:     account,
			VenueAccess: r.venueAccess(account.Code, account.GroupCode),
		}
		for _, balance := range r.balances {
			if balance.Account == account.Code {
				row.PositionCount++
			}
		}
		if !restrictionMatches(filter.Restriction, row.Account.Code) ||
			!textMatchesAny(filter.Code, string(row.Account.Code), row.Account.Title) ||
			!textMatches(filter.BlockReason, row.Account.BlockReason) ||
			!statusMatches(filter.Status, row.Account.Blocked) ||
			!countMatches(filter.Position, row.PositionCount) {
			continue
		}
		if filter.GroupCode != nil && row.Account.GroupCode != *filter.GroupCode {
			continue
		}
		out = append(out, row)
	}
	sortAccountRows(out, filter.Sort)
	total := len(out)
	out = pageRows(out, filter.Page)
	return store.AccountListPage{Rows: out, Total: total}, nil
}

func (r *memoryRealm) SetAccountArchived(_ context.Context, code domain.AccountID, archived bool, _ func(string) (bool, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[code]
	if !ok {
		return domain.ErrNotFound
	}
	account.Archived = archived
	r.accounts[code] = account
	return nil
}

func (r *memoryRealm) SetAccountBlocked(
	_ context.Context, code domain.AccountID, blocked bool, reason string,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[code]
	if !ok {
		return domain.ErrNotFound
	}
	if blocked {
		if account.Blocked && account.BlockCode != "" {
			return fmt.Errorf(
				"account %q is already blocked by typed cause %q: %w",
				code, account.BlockCode, domain.ErrConflict,
			)
		}
		account.Blocked = true
		account.BlockReason = reason
		account.BlockPolicy = ""
		account.BlockCode = ""
		account.BlockDetails = ""
	} else {
		account.Blocked = false
		account.BlockReason = ""
		account.BlockPolicy = ""
		account.BlockCode = ""
		account.BlockDetails = ""
	}
	r.accounts[code] = account
	return nil
}

func (r *memoryRealm) SetAccountBlock(
	_ context.Context, block domain.AccountBlock,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[block.Account]
	if !ok {
		return domain.ErrNotFound
	}
	if account.Blocked {
		return nil
	}
	account.Blocked = true
	account.BlockReason = domain.NormalizeReason(block.Reason)
	account.BlockPolicy = block.Policy
	account.BlockCode = block.Code
	account.BlockDetails = block.Details
	r.accounts[block.Account] = account
	return nil
}

func (r *memoryRealm) SetAccountGroup(
	_ context.Context, code domain.AccountID, groupCode string,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[code]
	if !ok {
		return domain.ErrNotFound
	}
	if groupCode != "" {
		if _, ok := r.groups[groupCode]; !ok {
			return domain.ErrInvalid
		}
	}
	account.GroupCode = groupCode
	if err := r.validateTradingAccessModes(account, r.tradingAccess); err != nil {
		return err
	}
	r.accounts[code] = account
	return nil
}

func (r *memoryRealm) SetAccountCurrency(
	_ context.Context, code domain.AccountID, change store.CurrencyChange,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[code]
	if !ok {
		return domain.ErrNotFound
	}
	return r.commitCurrencyChange(change, func() {
		account.Currency = change.Currency
		r.accounts[code] = account
	})
}

// commitCurrencyChange checks the whole change before assign writes the
// currency. The caller holds r.mu.
func (r *memoryRealm) commitCurrencyChange(change store.CurrencyChange, assign func()) error {
	if change.Currency != "" {
		if _, ok := r.assets[change.Currency]; !ok {
			return domain.ErrInvalid
		}
	}
	for _, code := range change.PnlResets {
		if _, ok := r.accounts[code]; !ok {
			return domain.ErrNotFound
		}
	}
	for _, entry := range change.Audit {
		if err := validateMemoryAudit(entry); err != nil {
			return err
		}
	}
	assign()
	for _, code := range change.PnlResets {
		account := r.accounts[code]
		account.Pnl, account.PnlHaltReason = "0", ""
		r.accounts[code] = account
	}
	for _, entry := range change.Audit {
		r.audit = append(r.audit, r.auditRow(entry))
	}
	return nil
}

func (r *memoryRealm) SetAccountPnl(
	_ context.Context,
	code domain.AccountID,
	pnl string,
	haltReason domain.PnlHaltReason,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[code]
	if !ok {
		return domain.ErrNotFound
	}
	if err := domain.ValidatePnlHaltReason(haltReason); err != nil {
		return err
	}
	account.Pnl = pnl
	account.PnlHaltReason = haltReason
	r.accounts[code] = account
	return nil
}

func (r *memoryRealm) SetAccountNotes(
	_ context.Context, code domain.AccountID, notes string,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account, ok := r.accounts[code]
	if !ok {
		return domain.ErrNotFound
	}
	account.Notes = notes
	r.accounts[code] = account
	return nil
}

func (r *memoryRealm) accountWithCurrencyCascade(account domain.Account) domain.Account {
	groupCurrency := ""
	if account.GroupCode != "" {
		if group, ok := r.groups[account.GroupCode]; ok {
			groupCurrency = group.Currency
		}
	}
	defaultCurrency := ""
	if group, ok := r.groups[""]; ok {
		defaultCurrency = group.Currency
	}
	account.GroupCurrency = groupCurrency
	account.DefaultCurrency = defaultCurrency
	account.EffectiveCurrency, account.CurrencyOrigin =
		domain.ResolveCurrencyCascade(account.Currency, groupCurrency, defaultCurrency)
	return account
}

func (r *memoryRealm) UpdateAccount(
	_ context.Context, oldCode domain.AccountID, account domain.Account,
) (domain.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok := r.accounts[oldCode]
	if !ok {
		return domain.Account{}, domain.ErrNotFound
	}
	if oldCode != account.Code {
		if _, ok := r.accounts[account.Code]; ok {
			return domain.Account{}, domain.ErrAlreadyExists
		}
		delete(r.accounts, oldCode)
		if err := r.renameAccountReferences(oldCode, account.Code); err != nil {
			return domain.Account{}, err
		}
	}
	current.Code = account.Code
	current.Title = account.Title
	r.accounts[account.Code] = current
	return current, nil
}

func (r *memoryRealm) renameAccountReferences(oldCode, newCode domain.AccountID) error {
	for id, connection := range r.tradingConnections {
		if connection.FeeAccount == oldCode {
			connection.FeeAccount = newCode
			r.tradingConnections[id] = connection
		}
	}
	nextBalances := map[string]domain.Balance{}
	for key, balance := range r.balances {
		if balance.Account == oldCode {
			balance.Account = newCode
			key = balanceKey(newCode, balance.Asset)
		}
		nextBalances[key] = balance
	}
	r.balances = nextBalances

	var err error
	r.rateLimits, err = renameAccountLimits(r.rateLimits, oldCode,
		func(limit *domain.LimitRate) { limit.Account = newCode })
	if err != nil {
		return err
	}
	r.orderSizeLimits, err = renameAccountLimits(r.orderSizeLimits, oldCode,
		func(limit *domain.LimitOrderSize) { limit.Account = newCode })
	if err != nil {
		return err
	}
	r.positionLimits, err = renameAccountLimits(r.positionLimits, oldCode,
		func(limit *domain.LimitPosition) { limit.Account = newCode })
	if err != nil {
		return err
	}
	r.spotFundsPnlBoundsLimits, err = renameAccountLimits(r.spotFundsPnlBoundsLimits, oldCode,
		func(limit *domain.LimitSpotFundsPnlBounds) { limit.Account = newCode })
	if err != nil {
		return err
	}

	for i := range r.adjustments {
		if r.adjustments[i].Account == oldCode {
			r.adjustments[i].Account = newCode
		}
	}
	for id, order := range r.orders {
		if order.Account == oldCode {
			order.Account = newCode
			r.orders[id] = order
		}
	}
	for i := range r.trades {
		if r.trades[i].Account == oldCode {
			r.trades[i].Account = newCode
		}
	}
	return nil
}

func renameAccountLimits[Limit domain.KeyedLimit](
	limits map[domain.LimitKey]Limit,
	oldCode domain.AccountID,
	rename func(*Limit),
) (map[domain.LimitKey]Limit, error) {
	out := map[domain.LimitKey]Limit{}
	for key, limit := range limits {
		if key.Account() == oldCode {
			rename(&limit)
			var err error
			key, err = domain.StoredLimitKey(limit)
			if err != nil {
				return nil, err
			}
		}
		out[key] = limit
	}
	return out, nil
}

func (r *memoryRealm) DeleteAccount(
	_ context.Context, code domain.AccountID, force bool,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.accounts[code]; !ok {
		return domain.ErrNotFound
	}
	for _, connection := range r.tradingConnections {
		if connection.FeeAccount == code {
			return fmt.Errorf("account %q is the fee account of trading connection %q: %w", code, connection.Label, domain.ErrConflict)
		}
	}
	var rateLimits, orderSizeLimits, positionLimits, pnlBounds int
	for _, limit := range r.rateLimits {
		if limit.Account == code {
			rateLimits++
		}
	}
	for _, limit := range r.orderSizeLimits {
		if limit.Account == code {
			orderSizeLimits++
		}
	}
	for _, limit := range r.positionLimits {
		if limit.Account == code {
			positionLimits++
		}
	}
	for _, limit := range r.spotFundsPnlBoundsLimits {
		if limit.Account == code {
			pnlBounds++
		}
	}
	balances := 0
	for key, b := range r.balances {
		if b.Account == code {
			balances++
			if force {
				delete(r.balances, key)
			}
		}
	}
	if !force {
		dependents := memoryDependents([]memoryDependentCount{
			{kind: "balance", count: balances},
			{kind: "limit_rate", count: rateLimits},
			{kind: "limit_order_size", count: orderSizeLimits},
			{kind: "limit_position", count: positionLimits},
			{kind: "limit_spot_funds_pnl_bound", count: pnlBounds},
		})
		if len(dependents) > 0 {
			return domain.NewHasDependentsError(dependents)
		}
	}
	for key := range r.rateLimits {
		if key.Account() == code {
			delete(r.rateLimits, key)
		}
	}
	for key := range r.orderSizeLimits {
		if key.Account() == code {
			delete(r.orderSizeLimits, key)
		}
	}
	for key := range r.positionLimits {
		if key.Account() == code {
			delete(r.positionLimits, key)
		}
	}
	for key := range r.spotFundsPnlBoundsLimits {
		if key.Account() == code {
			delete(r.spotFundsPnlBoundsLimits, key)
		}
	}
	delete(r.accounts, code)
	return nil
}

func sortAccountRows(rows []store.AccountListRow, spec store.SortSpec) {
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i], rows[j]
		cmp := 0
		switch spec.Column {
		case "blockReason":
			cmp = compareStrings(left.Account.BlockReason, right.Account.BlockReason)
		case "group":
			cmp = compareStrings(left.Account.GroupCode, right.Account.GroupCode)
		case "positionCount":
			cmp = compareInts(left.PositionCount, right.PositionCount)
		case "status":
			cmp = compareBools(left.Account.Blocked, right.Account.Blocked)
		case "title":
			cmp = compareStrings(left.Account.Title, right.Account.Title)
		case "venueAccess":
			cmp = compareBools(left.VenueAccess, right.VenueAccess)
		default:
			cmp = compareStrings(string(left.Account.Code), string(right.Account.Code))
		}
		if cmp == 0 {
			cmp = compareStrings(string(left.Account.Code), string(right.Account.Code))
		}
		return sortCompare(cmp, spec.Descending)
	})
}
