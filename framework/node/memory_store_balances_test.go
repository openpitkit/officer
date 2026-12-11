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
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

func (r *memoryRealm) UpsertBalance(_ context.Context, balance domain.Balance) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := prepareShortProceeds(&balance, r.assets); err != nil {
		return err
	}
	balance.AccountCurrency = ""
	r.balances[balanceKey(balance.Account, balance.Asset)] = balance
	return nil
}

func prepareShortProceeds(balance *domain.Balance, assets map[string]domain.Asset) error {
	if err := domain.ValidateShortProceeds(balance.ShortProceeds); err != nil {
		return err
	}
	for _, entry := range balance.ShortProceeds {
		if _, ok := assets[entry.Currency]; !ok {
			return fmt.Errorf("unknown proceeds currency %q: %w", entry.Currency, domain.ErrInvalid)
		}
	}
	balance.ShortProceeds = slices.Clone(balance.ShortProceeds)
	sortShortProceeds(balance.ShortProceeds)
	return nil
}

func sortShortProceeds(entries []domain.ShortProceeds) {
	slices.SortFunc(entries, func(a, b domain.ShortProceeds) int {
		return compareStrings(a.Currency, b.Currency)
	})
}

func (r *memoryRealm) GetBalance(
	_ context.Context, account domain.AccountID, asset string,
) (domain.Balance, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	balance, ok := r.balances[balanceKey(account, asset)]
	if ok {
		balance = r.balanceWithAccountCurrency(balance)
	}
	return balance, ok, nil
}

func (r *memoryRealm) ListBalances(
	ctx context.Context, account domain.AccountID, asset string,
) ([]domain.Balance, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listBalancesLocked(ctx, account, asset)
}

func (r *memoryRealm) listBalancesLocked(
	_ context.Context, account domain.AccountID, asset string,
) ([]domain.Balance, error) {
	var out []domain.Balance
	for _, balance := range r.balances {
		if account != "" && balance.Account != account {
			continue
		}
		if asset != "" && balance.Asset != asset {
			continue
		}
		out = append(out, r.balanceWithAccountCurrency(balance))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Account == out[j].Account {
			return out[i].Asset < out[j].Asset
		}
		return out[i].Account < out[j].Account
	})
	return out, nil
}

func (r *memoryRealm) balanceWithAccountCurrency(
	balance domain.Balance,
) domain.Balance {
	balance.ShortProceeds = slices.Clone(balance.ShortProceeds)
	account, ok := r.accounts[balance.Account]
	if ok {
		balance.AccountCurrency =
			r.accountWithCurrencyCascade(account).EffectiveCurrency
	}
	return balance
}

func (r *memoryRealm) ListAccountsBlockingCurrencyChange(
	_ context.Context, accounts []domain.AccountID,
) ([]store.CurrencyChangeBlocker, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	allow := make(map[domain.AccountID]struct{}, len(accounts))
	for _, account := range accounts {
		allow[account] = struct{}{}
	}
	allowed := func(account domain.AccountID) bool {
		if len(allow) == 0 {
			return true
		}
		_, ok := allow[account]
		return ok
	}
	seen := make(map[domain.AccountID]store.CurrencyChangeBlocker)
	mark := func(account domain.AccountID, reason domain.CurrencyChangeReason) {
		if !allowed(account) {
			return
		}
		if _, ok := r.accounts[account]; !ok {
			return
		}
		blocker := seen[account]
		blocker.Account = account
		reason.Account = account
		blocker.Reasons = append(blocker.Reasons, reason)
		if reason.Kind == "pnl_limit" {
			blocker.CurrencyValuedLimit = true
		} else {
			blocker.Other = true
		}
		seen[account] = blocker
	}
	for accountID, account := range r.accounts {
		if !allowed(accountID) {
			continue
		}
		if account.PnlHaltReason != "" {
			mark(accountID, domain.CurrencyChangeReason{Kind: "account_pnl_halt", Value: string(account.PnlHaltReason)})
		}
		if !decimalZeroOrEmpty(account.Pnl) {
			mark(accountID, domain.CurrencyChangeReason{Kind: "account_pnl", Value: account.Pnl})
		}
	}
	for _, balance := range r.balances {
		for _, entry := range balance.ShortProceeds {
			mark(balance.Account, domain.CurrencyChangeReason{Kind: "short_proceeds", Asset: balance.Asset, Currency: entry.Currency, Value: entry.Amount})
		}
		for _, field := range []struct{ kind, value string }{
			{"available", balance.Available}, {"held", balance.Held},
			{"incoming", balance.Incoming}, {"average_entry_price", balance.AverageEntryPrice},
			{"realized_pnl", balance.RealizedPnl},
		} {
			if !decimalZeroOrEmpty(field.value) {
				mark(balance.Account, domain.CurrencyChangeReason{Kind: field.kind, Asset: balance.Asset, Value: field.value})
			}
		}
		if balance.RealizedPnlHaltReason != "" {
			mark(balance.Account, domain.CurrencyChangeReason{Kind: "balance_pnl_halt", Asset: balance.Asset, Value: string(balance.RealizedPnlHaltReason)})
		}
	}
	for _, order := range r.orders {
		if !allowed(order.Account) {
			continue
		}
		if slices.Contains(
			domain.OrderStatusesEligibleForFill(), order.Status,
		) {
			mark(order.Account, domain.CurrencyChangeReason{Kind: "active_order", Order: order.ExternalID.String(), Status: string(order.Status)})
		}
	}
	for _, limit := range r.spotFundsPnlBoundsLimits {
		if limit.LowerBound == "" && limit.UpperBound == "" {
			continue
		}
		reason := domain.CurrencyChangeReason{
			Kind: "pnl_limit", Scope: limit.Scope, Group: limit.AccountGroup,
			Axis: string(limit.Axis), Mode: limit.Mode, Currency: limit.Currency,
			LowerBound: limit.LowerBound, UpperBound: limit.UpperBound,
		}
		switch limit.Scope {
		case domain.ScopeGlobal:
			for accountID := range r.accounts {
				mark(accountID, reason)
			}
		case domain.ScopeAccount:
			mark(limit.Account, reason)
		case domain.ScopeAccountGroup:
			if limit.AccountGroup == "" {
				continue
			}
			for accountID, account := range r.accounts {
				if allowed(accountID) && account.GroupCode == limit.AccountGroup {
					mark(accountID, reason)
				}
			}
		}
	}
	out := make([]store.CurrencyChangeBlocker, 0, len(seen))
	for _, blocker := range seen {
		slices.SortFunc(blocker.Reasons, func(a, b domain.CurrencyChangeReason) int {
			return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Asset, b.Asset), cmp.Compare(a.Order, b.Order),
				cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Group, b.Group), cmp.Compare(a.Axis, b.Axis),
				cmp.Compare(a.Mode, b.Mode), cmp.Compare(a.Currency, b.Currency))
		})
		out = append(out, blocker)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Account < out[j].Account })
	return out, nil
}

func TestMemoryRealmListAccountsBlockingCurrencyChangeIncludesAccountPnl(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("node.db").realm
	for _, account := range []domain.Account{
		{Code: "account-pnl", Pnl: "0.000000000000000000000000000000000001"},
		{Code: "zero-pnl", Pnl: "-0.000"},
		{Code: "halted-pnl", PnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency},
		{
			Code:          "halted-stale-pnl",
			Pnl:           "-50000",
			PnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency,
		},
	} {
		if _, err := realm.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount(%s): %v", account.Code, err)
		}
	}
	if err := realm.UpsertBalance(ctx, domain.Balance{
		Account:               "halted-pnl",
		Asset:                 "AAPL",
		RealizedPnlHaltReason: domain.PnlHaltReasonMissingCostBasis,
	}); err != nil {
		t.Fatalf("UpsertBalance(halted-pnl): %v", err)
	}

	got, err := realm.ListAccountsBlockingCurrencyChange(ctx, nil)
	if err != nil {
		t.Fatalf("ListAccountsBlockingCurrencyChange(all): %v", err)
	}
	if len(got) != 3 || got[0].Account != "account-pnl" ||
		got[1].Account != "halted-pnl" ||
		got[2].Account != "halted-stale-pnl" {
		t.Fatalf("ListAccountsBlockingCurrencyChange(all) = %v, want all non-empty P&L states", got)
	}
	for _, blocker := range got {
		if !blocker.Other || blocker.CurrencyValuedLimit {
			t.Fatalf("P&L blocker facts = %+v, want other only", blocker)
		}
	}

	got, err = realm.ListAccountsBlockingCurrencyChange(
		ctx, []domain.AccountID{"zero-pnl"},
	)
	if err != nil {
		t.Fatalf("ListAccountsBlockingCurrencyChange(zero-pnl): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListAccountsBlockingCurrencyChange(zero-pnl) = %v, want empty", got)
	}

	got, err = realm.ListAccountsBlockingCurrencyChange(
		ctx, []domain.AccountID{"halted-pnl", "halted-stale-pnl"},
	)
	if err != nil {
		t.Fatalf("ListAccountsBlockingCurrencyChange(halted-pnl): %v", err)
	}
	if len(got) != 2 || got[0].Account != "halted-pnl" ||
		got[1].Account != "halted-stale-pnl" {
		t.Fatalf("ListAccountsBlockingCurrencyChange(halted-pnl) = %v, want both halted accounts", got)
	}
}

func TestMemoryRealmListAccountsBlockingCurrencyChangeOrderStatuses(t *testing.T) {
	t.Parallel()

	for _, status := range domain.OrderStatusesEligibleForFill() {
		t.Run(string(status), func(t *testing.T) {
			ctx := context.Background()
			realm := newMemoryStore(string(status) + ".db").realm
			const account domain.AccountID = "acc-1"
			if _, err := realm.CreateAccount(ctx, domain.Account{Code: account}); err != nil {
				t.Fatalf("CreateAccount: %v", err)
			}
			if _, err := realm.CreateOrder(ctx, domain.Order{
				Account: account,
				Status:  status,
			}); err != nil {
				t.Fatalf("CreateOrder(%s): %v", status, err)
			}

			got, err := realm.ListAccountsBlockingCurrencyChange(
				ctx, []domain.AccountID{account},
			)
			if err != nil {
				t.Fatalf("ListAccountsBlockingCurrencyChange(%s): %v", status, err)
			}
			if len(got) != 1 || got[0].Account != account ||
				!got[0].Other || got[0].CurrencyValuedLimit {
				t.Fatalf("active order %s blockers = %v, want %s", status, got, account)
			}
		})
	}

	t.Run("filled", func(t *testing.T) {
		ctx := context.Background()
		realm := newMemoryStore("filled.db").realm
		const account domain.AccountID = "acc-1"
		if _, err := realm.CreateAccount(ctx, domain.Account{Code: account}); err != nil {
			t.Fatalf("CreateAccount: %v", err)
		}
		if _, err := realm.CreateOrder(ctx, domain.Order{
			Account: account,
			Status:  domain.OrderStatusFilled,
		}); err != nil {
			t.Fatalf("CreateOrder(filled): %v", err)
		}

		got, err := realm.ListAccountsBlockingCurrencyChange(
			ctx, []domain.AccountID{account},
		)
		if err != nil {
			t.Fatalf("ListAccountsBlockingCurrencyChange(filled): %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("filled order blockers = %v, want empty", got)
		}
	})
}

func TestMemoryRealmListBalanceRowsValidatesAndDerivesCurrency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("node.db").realm
	for _, code := range []string{"AAPL", "EUR", "USD"} {
		if _, err := realm.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
	}
	if _, err := realm.CreateAccount(ctx, domain.Account{
		Code:     "acc-1",
		Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if err := realm.UpsertBalance(ctx, domain.Balance{
		Account:         "acc-1",
		Asset:           "AAPL",
		RealizedPnl:     "100",
		AccountCurrency: "EUR",
	}); err != nil {
		t.Fatalf("UpsertBalance: %v", err)
	}

	min := "50"
	_, err := realm.ListBalanceRows(ctx, store.BalanceListFilter{
		RealizedPnl: store.DenominatedDecimalRangeFilter{
			Range: store.DecimalRangeFilter{Min: &min},
		},
	})
	if !errors.Is(err, store.ErrCurrencyRequired) {
		t.Fatalf("ListBalanceRows invalid filter = %v, want ErrCurrencyRequired", err)
	}

	page, err := realm.ListBalanceRows(ctx, store.BalanceListFilter{
		RealizedPnl: store.DenominatedDecimalRangeFilter{
			Range:    store.DecimalRangeFilter{Min: &min},
			Currency: "USD",
		},
	})
	if err != nil {
		t.Fatalf("ListBalanceRows: %v", err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Balance.AccountCurrency != "USD" {
		t.Fatalf("rows = %+v, want one USD-denominated balance", page.Rows)
	}
}

func (r *memoryRealm) ListBalanceRows(
	ctx context.Context, filter store.BalanceListFilter,
) (store.BalanceListPage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.BalanceListPage{}, err
	}
	if err := filter.Validate(); err != nil {
		return store.BalanceListPage{}, err
	}
	balances, err := r.listBalancesLocked(ctx, "", "")
	if err != nil {
		return store.BalanceListPage{}, err
	}
	rows := make([]store.BalanceListRow, 0, len(balances))
	for _, balance := range balances {
		row := store.BalanceListRow{
			Balance: balance, AccountArchived: r.accounts[balance.Account].Archived,
		}
		if !restrictionMatches(filter.Restriction, balance.Account) ||
			!textMatches(filter.Account, string(balance.Account)) ||
			!textMatches(filter.Asset, balance.Asset) ||
			!decimalMatches(filter.Available, balance.Available) ||
			!decimalMatches(filter.Held, balance.Held) ||
			!decimalMatches(filter.Incoming, balance.Incoming) ||
			!denominatedDecimalMatches(
				filter.AverageEntryPrice,
				balance.AverageEntryPrice,
				balance.AccountCurrency,
			) ||
			!denominatedDecimalMatches(
				filter.RealizedPnl, balance.RealizedPnl, balance.AccountCurrency,
			) ||
			!timeMatches(filter.UpdatedAt, balance.UpdatedAt) {
			continue
		}
		if filter.GroupCode != nil {
			account, ok := r.accounts[balance.Account]
			if !ok || account.GroupCode != *filter.GroupCode {
				continue
			}
		}
		rows = append(rows, row)
	}
	sortBalanceRows(rows, filter.Sort)
	total := len(rows)
	rows = pageRows(rows, filter.Page)
	return store.BalanceListPage{Rows: rows, Total: total}, nil
}

func (r *memoryRealm) DeleteBalance(
	_ context.Context, account domain.AccountID, asset string,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := balanceKey(account, asset)
	if _, ok := r.balances[key]; !ok {
		return domain.ErrNotFound
	}
	delete(r.balances, key)
	return nil
}

func sortBalanceRows(rows []store.BalanceListRow, spec store.SortSpec) {
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i].Balance, rows[j].Balance
		cmp := 0
		switch spec.Column {
		case "asset":
			cmp = compareStrings(left.Asset, right.Asset)
		case "available":
			cmp = compareDecimalText(left.Available, right.Available)
		case "held":
			cmp = compareDecimalText(left.Held, right.Held)
		case "incoming":
			cmp = compareDecimalText(left.Incoming, right.Incoming)
		case "updatedAt":
			cmp = compareTimes(left.UpdatedAt, right.UpdatedAt)
		default:
			cmp = compareStrings(string(left.Account), string(right.Account))
		}
		if cmp == 0 {
			cmp = compareStrings(string(left.Account), string(right.Account))
		}
		if cmp == 0 {
			cmp = compareStrings(left.Asset, right.Asset)
		}
		return sortCompare(cmp, spec.Descending)
	})
}

func (r *memoryRealm) AppendAdjustment(
	ctx context.Context, rec domain.AccountAdjustmentRecord,
) (domain.AccountAdjustmentRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.appendAdjustmentLocked(rec)
}

func (r *memoryRealm) appendAdjustmentLocked(
	rec domain.AccountAdjustmentRecord,
) (domain.AccountAdjustmentRecord, error) {
	// Mirror the SQLite store: a record without a known type is never written.
	if err := domain.ValidateAdjustmentType(rec.Request.Type); err != nil {
		return domain.AccountAdjustmentRecord{}, err
	}
	if rec.ExternalID.IsZero() {
		rec.ExternalID = r.nextExternalID()
	} else {
		for _, existing := range r.adjustments {
			if existing.ExternalID == rec.ExternalID {
				return domain.AccountAdjustmentRecord{}, domain.ErrAlreadyExists
			}
		}
	}
	if rec.At.IsZero() {
		rec.At = time.Now().UTC()
	}
	r.adjustments = append(r.adjustments, rec)
	return rec, nil
}

func (r *memoryRealm) RecordAccountAdjustment(
	ctx context.Context, in store.AccountAdjustmentPersistence,
) (domain.AccountAdjustmentRecord, error) {
	changes, err := in.Adjustment.BalanceChanges()
	if err != nil {
		return domain.AccountAdjustmentRecord{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rollback := r.operationRollback()
	if err := r.settleBalances(in.Adjustment.Account, changes, false); err != nil {
		rollback()
		return domain.AccountAdjustmentRecord{}, err
	}
	stored, err := r.appendAdjustmentLocked(in.Adjustment)
	if err != nil {
		rollback()
		return domain.AccountAdjustmentRecord{}, err
	}
	if err := validateMemoryAudit(in.Audit); err != nil {
		rollback()
		return domain.AccountAdjustmentRecord{}, err
	}
	r.audit = append(r.audit, r.auditRow(in.Audit))
	return stored, nil
}

func (r *memoryRealm) ListAdjustments(
	_ context.Context, account domain.AccountID, source domain.Source, n int,
) ([]domain.AccountAdjustmentRecord, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if n <= 0 {
		return []domain.AccountAdjustmentRecord{}, nil
	}
	var out []domain.AccountAdjustmentRecord
	for i := len(r.adjustments) - 1; i >= 0 && len(out) < n; i-- {
		rec := r.adjustments[i]
		if account != "" && rec.Account != account {
			continue
		}
		if source != "" && rec.Source != source {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (r *memoryRealm) ListAdjustmentRows(
	ctx context.Context, filter store.AdjustmentListFilter,
) (store.AdjustmentListPage, error) {
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.AdjustmentListPage{}, err
	}
	if filter.Type != "" {
		if err := domain.ValidateAdjustmentType(filter.Type); err != nil {
			return store.AdjustmentListPage{}, err
		}
	}
	records, err := r.ListAdjustments(ctx, "", "", math.MaxInt)
	if err != nil {
		return store.AdjustmentListPage{}, err
	}
	out := make([]domain.AccountAdjustmentRecord, 0, len(records))
	for _, rec := range records {
		if !filter.ExternalID.IsZero() && rec.ExternalID != filter.ExternalID {
			continue
		}
		if !restrictionMatches(filter.Restriction, rec.Account) ||
			!textMatches(filter.Account, rec.Account.String()) ||
			!textMatches(filter.Asset, rec.Asset) {
			continue
		}
		if filter.Source != "" && rec.Source != filter.Source {
			continue
		}
		if filter.Type != "" && rec.Request.Type != filter.Type {
			continue
		}
		if filter.Status != nil && adjustmentStatus(rec) != *filter.Status {
			continue
		}
		out = append(out, rec)
	}
	total := len(out)
	if filter.Page.Limit > 0 {
		start := min(max(filter.Page.Offset, 0), len(out))
		end := min(start+filter.Page.Limit, len(out))
		out = out[start:end]
	}
	return store.AdjustmentListPage{Rows: out, Total: total}, nil
}

func adjustmentStatus(rec domain.AccountAdjustmentRecord) domain.AdjustmentStatus {
	if rec.Rejected != nil {
		return domain.AdjustmentStatusRejected
	}
	return domain.AdjustmentStatusAccepted
}
