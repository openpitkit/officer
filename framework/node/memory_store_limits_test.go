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
	"sort"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
)

func (r *memoryRealm) ListPolicyRows(
	_ context.Context, filter store.PolicyListFilter,
) (store.PolicyListPage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := memoryRestrictionSupported(filter.Restriction); err != nil {
		return store.PolicyListPage{}, err
	}
	wantKind := func(kind store.PolicyKind) bool {
		return (filter.Kind == nil || *filter.Kind == kind) &&
			(filter.Mode == "" || domain.LimitPolicyHasMode(string(kind)))
	}
	out := make([]store.PolicyListRow, 0)
	if wantKind(store.PolicyKindRate) {
		for _, limit := range r.rateLimits {
			if (filter.Mode != "" && limit.Mode != filter.Mode) ||
				!restrictionMatches(filter.Restriction, limit.Account) ||
				!textMatches(filter.Account, string(limit.Account)) ||
				!textMatches(filter.Asset, limit.Asset) {
				continue
			}
			value := limit
			out = append(out, store.PolicyListRow{
				Kind:    store.PolicyKindRate,
				Scope:   limit.Scope,
				Account: limit.Account,
				Asset:   limit.Asset,
				Rate:    &value,
			})
		}
	}
	if wantKind(store.PolicyKindOrderSize) {
		for _, limit := range r.orderSizeLimits {
			if (filter.Mode != "" && limit.Mode != filter.Mode) ||
				!restrictionMatches(filter.Restriction, limit.Account) ||
				!textMatches(filter.Account, string(limit.Account)) ||
				!textMatches(filter.Asset, limit.Asset) {
				continue
			}
			value := limit
			out = append(out, store.PolicyListRow{
				Kind:      store.PolicyKindOrderSize,
				Scope:     limit.Scope,
				Account:   limit.Account,
				Asset:     limit.Asset,
				OrderSize: &value,
			})
		}
	}
	if wantKind(store.PolicyKindPosition) {
		for _, limit := range r.positionLimits {
			if (filter.Mode != "" && limit.Mode != filter.Mode) ||
				(filter.Scope != "" && filter.Scope != limit.Scope) ||
				!restrictionMatches(filter.Restriction, limit.Account) ||
				!textMatches(filter.Account, string(limit.Account)) ||
				!textMatches(filter.AccountGroup, "") ||
				!textMatches(filter.Asset, limit.Asset) {
				continue
			}
			value := limit
			out = append(out, store.PolicyListRow{
				Kind: store.PolicyKindPosition, Scope: limit.Scope,
				Account: limit.Account, Asset: limit.Asset, Position: &value,
			})
		}
	}
	if wantKind(store.PolicyKindSpotFundsPnlBounds) {
		for _, limit := range r.spotFundsPnlBoundsLimits {
			if (filter.Mode != "" && limit.Mode != filter.Mode) ||
				!restrictionMatches(filter.Restriction, limit.Account) ||
				!r.restrictionReachesGroup(
					filter.Restriction, limit.Account, limit.AccountGroup,
				) ||
				!textMatches(filter.Account, string(limit.Account)) {
				continue
			}
			value := limit
			out = append(out, store.PolicyListRow{
				Kind:               store.PolicyKindSpotFundsPnlBounds,
				Scope:              limit.Scope,
				Account:            limit.Account,
				AccountGroup:       limit.AccountGroup,
				SpotFundsPnlBounds: &value,
			})
		}
	}
	// The Spot Funds limit-mode meta-policy is one global row with no axis,
	// present only while its setting holds a value, as the SQLite union lists it.
	if raw, ok := r.settings[domain.SettingKeySpotFundsLimitMode]; ok &&
		wantKind(store.PolicyKindSpotFundsLimitMode) &&
		(filter.Scope == "" || filter.Scope == domain.ScopeGlobal) &&
		restrictionMatches(filter.Restriction, "") &&
		textMatches(filter.Account, "") &&
		textMatches(filter.AccountGroup, "") &&
		textMatches(filter.Asset, "") {
		mode, err := domain.ParseSpotFundsLimitMode(raw)
		if err != nil {
			return store.PolicyListPage{}, fmt.Errorf(
				"setting %q holds invalid stored value %q",
				domain.SettingKeySpotFundsLimitMode, raw,
			)
		}
		out = append(out, store.PolicyListRow{
			Kind:  store.PolicyKindSpotFundsLimitMode,
			Scope: domain.ScopeGlobal,
			SpotFundsLimitMode: &domain.LimitSpotFundsLimitMode{
				Scope: domain.ScopeGlobal, Mode: mode,
			},
		})
	}
	sortPolicyRows(out, filter.Sort)
	total := len(out)
	out = pageRows(out, filter.Page)
	return store.PolicyListPage{Rows: out, Total: total}, nil
}

// restrictionReachesGroup mirrors the SQLite policy restriction for a barrier
// that names no account but an account group: under a non-zero restriction it
// is kept only when the restricted account is a member of that group.
func (r *memoryRealm) restrictionReachesGroup(
	restriction domain.AccountRestriction, account domain.AccountID, group string,
) bool {
	return !restriction.Restricted() || account != "" || group == "" ||
		r.accounts[restriction.Account].GroupCode == group
}

// policyRowKey returns the deterministic composite sort key matching the
// connector's default ORDER BY (kind, scope, account, asset).

func sortPolicyRows(rows []store.PolicyListRow, spec store.SortSpec) {
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i], rows[j]
		cmp := 0
		switch spec.Column {
		case "account":
			cmp = compareStrings(string(left.Account), string(right.Account))
		case "accountGroup":
			cmp = compareStrings(left.AccountGroup, right.AccountGroup)
		case "asset":
			cmp = compareStrings(left.Asset, right.Asset)
		case "lowerBound":
			cmp = compareDecimalText(policyLowerBound(left), policyLowerBound(right))
		case "maxNotional":
			cmp = compareDecimalText(policyMaxNotional(left), policyMaxNotional(right))
		case "maxOrders":
			cmp = compareDecimalText(policyMaxOrders(left), policyMaxOrders(right))
		case "maxQuantity":
			cmp = compareDecimalText(policyMaxQuantity(left), policyMaxQuantity(right))
		case "maxPosition":
			cmp = compareDecimalText(policyMaxPosition(left), policyMaxPosition(right))
		case "scope":
			cmp = compareStrings(string(left.Scope), string(right.Scope))
		case "upperBound":
			cmp = compareDecimalText(policyUpperBound(left), policyUpperBound(right))
		default:
			cmp = compareStrings(string(left.Kind), string(right.Kind))
		}
		if cmp == 0 {
			cmp = compareStrings(policyRowKey(left), policyRowKey(right))
		}
		return sortCompare(cmp, spec.Descending)
	})
}

func policyMaxOrders(row store.PolicyListRow) string {
	if row.Rate == nil {
		return ""
	}
	return fmt.Sprintf("%d", row.Rate.MaxOrders)
}

func policyMaxQuantity(row store.PolicyListRow) string {
	if row.OrderSize == nil {
		return ""
	}
	return row.OrderSize.MaxQuantity
}

func policyMaxPosition(row store.PolicyListRow) string {
	if row.Position == nil {
		return ""
	}
	return row.Position.MaxPosition
}

func policyMaxNotional(row store.PolicyListRow) string {
	if row.OrderSize == nil {
		return ""
	}
	return row.OrderSize.MaxNotional
}

func policyLowerBound(row store.PolicyListRow) string {
	if row.SpotFundsPnlBounds != nil {
		return row.SpotFundsPnlBounds.LowerBound
	}
	return ""
}

func policyUpperBound(row store.PolicyListRow) string {
	if row.SpotFundsPnlBounds != nil {
		return row.SpotFundsPnlBounds.UpperBound
	}
	return ""
}

func (r *memoryRealm) ListRateLimits(
	_ context.Context, account domain.AccountID,
) ([]domain.LimitRate, error) {
	var out []domain.LimitRate
	for _, limit := range r.rateLimits {
		if account == "" || limit.Account == account {
			out = append(out, limit)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		if out[i].Asset != out[j].Asset {
			return out[i].Asset < out[j].Asset
		}
		return out[i].Mode < out[j].Mode
	})
	return out, nil
}

func (r *memoryRealm) PutRateLimit(_ context.Context, limit domain.LimitRate) error {
	key, err := domain.StoredLimitKey(limit)
	if err != nil {
		return err
	}
	r.rateLimits[key] = limit
	return nil
}

func (r *memoryRealm) DeleteLimit(_ context.Context, key domain.LimitKey) error {
	switch key.Policy() {
	case domain.PolicyRateLimit:
		if _, ok := r.rateLimits[key]; !ok {
			return domain.ErrNotFound
		}
		delete(r.rateLimits, key)
		return nil
	case domain.PolicyOrderSizeLimit:
		if _, ok := r.orderSizeLimits[key]; !ok {
			return domain.ErrNotFound
		}
		delete(r.orderSizeLimits, key)
		return nil
	case domain.PolicyPositionLimit:
		if _, ok := r.positionLimits[key]; !ok {
			return domain.ErrNotFound
		}
		delete(r.positionLimits, key)
		return nil
	case domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		if _, ok := r.spotFundsPnlBoundsLimits[key]; !ok {
			return domain.ErrNotFound
		}
		delete(r.spotFundsPnlBoundsLimits, key)
		return nil
	}
	return fmt.Errorf("store: policy %q has no limit barrier table", key.Policy())
}

func (r *memoryRealm) ListOrderSizeLimits(
	_ context.Context, account domain.AccountID,
) ([]domain.LimitOrderSize, error) {
	var out []domain.LimitOrderSize
	for _, limit := range r.orderSizeLimits {
		if account == "" || limit.Account == account {
			out = append(out, limit)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		if out[i].Asset != out[j].Asset {
			return out[i].Asset < out[j].Asset
		}
		return out[i].Mode < out[j].Mode
	})
	return out, nil
}

func (r *memoryRealm) PutOrderSizeLimit(
	_ context.Context, limit domain.LimitOrderSize,
) error {
	if err := limit.Validate(); err != nil {
		return err
	}
	key, err := domain.StoredLimitKey(limit)
	if err != nil {
		return err
	}
	r.orderSizeLimits[key] = limit
	return nil
}

func (r *memoryRealm) ListPositionLimits(_ context.Context, account domain.AccountID) ([]domain.LimitPosition, error) {
	var out []domain.LimitPosition
	for _, limit := range r.positionLimits {
		if account == "" || limit.Account == account {
			out = append(out, limit)
		}
	}
	return out, nil
}

func (r *memoryRealm) PutPositionLimit(_ context.Context, limit domain.LimitPosition) error {
	key, err := domain.StoredLimitKey(limit)
	if err != nil {
		return err
	}
	r.positionLimits[key] = limit
	return nil
}

func (r *memoryRealm) ListSpotFundsPnlBoundsLimits(
	_ context.Context, account domain.AccountID,
) ([]domain.LimitSpotFundsPnlBounds, error) {
	var out []domain.LimitSpotFundsPnlBounds
	for _, limit := range r.spotFundsPnlBoundsLimits {
		if account == "" || limit.Account == account {
			out = append(out, limit)
		}
	}
	return out, nil
}

func (r *memoryRealm) PutSpotFundsPnlBoundsLimit(
	_ context.Context, limit domain.LimitSpotFundsPnlBounds,
) error {
	if err := limit.Validate(); err != nil {
		return err
	}
	if _, ok := r.assets[limit.Currency]; !ok {
		return domain.ErrInvalid
	}
	key, err := domain.StoredLimitKey(limit)
	if err != nil {
		return err
	}
	r.spotFundsPnlBoundsLimits[key] = limit
	return nil
}

func TestMemoryRealmSpotFundsPnlBoundsCurrencyRoundTripAllScopes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("limits.db").realm
	for _, code := range []string{"USD", "EUR"} {
		if _, err := realm.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
	}
	if _, err := realm.CreateGroup(ctx, domain.AccountGroup{Code: "desk-a"}); err != nil {
		t.Fatalf("CreateGroup(desk-a): %v", err)
	}
	if _, err := realm.CreateAccount(ctx, domain.Account{Code: "acc-1"}); err != nil {
		t.Fatalf("CreateAccount(acc-1): %v", err)
	}

	for _, limit := range []domain.LimitSpotFundsPnlBounds{
		{Mode: domain.RuleModeReject, Axis: domain.SpotFundsPnlAxisRealized, Scope: domain.ScopeGlobal, Currency: "USD", LowerBound: "-1"},
		{Mode: domain.RuleModeReject,
			Axis:  domain.SpotFundsPnlAxisRealized,
			Scope: domain.ScopeAccountGroup, AccountGroup: "desk-a",
			Currency: "EUR", LowerBound: "-2",
		},
		{Mode: domain.RuleModeReject,
			Axis:  domain.SpotFundsPnlAxisRealized,
			Scope: domain.ScopeAccount, Account: "acc-1",
			Currency: "USD", LowerBound: "-3",
		},
	} {
		if err := realm.PutSpotFundsPnlBoundsLimit(ctx, limit); err != nil {
			t.Fatalf("PutSpotFundsPnlBoundsLimit(%s): %v", limit.Scope, err)
		}
	}

	limits, err := realm.ListSpotFundsPnlBoundsLimits(ctx, "")
	if err != nil {
		t.Fatalf("ListSpotFundsPnlBoundsLimits: %v", err)
	}
	if len(limits) != 3 {
		t.Fatalf("limits len = %d, want 3: %+v", len(limits), limits)
	}
	gotCurrency := make(map[domain.LimitScope]string, len(limits))
	for _, limit := range limits {
		gotCurrency[limit.Scope] = limit.Currency
	}
	for scope, want := range map[domain.LimitScope]string{
		domain.ScopeGlobal:       "USD",
		domain.ScopeAccountGroup: "EUR",
		domain.ScopeAccount:      "USD",
	} {
		if got := gotCurrency[scope]; got != want {
			t.Fatalf("%s currency = %q, want %q", scope, got, want)
		}
	}

	err = realm.PutSpotFundsPnlBoundsLimit(ctx, domain.LimitSpotFundsPnlBounds{Mode: domain.RuleModeReject,
		Axis:  domain.SpotFundsPnlAxisRealized,
		Scope: domain.ScopeGlobal, Currency: "GHOST", LowerBound: "-4",
	})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("PutSpotFundsPnlBoundsLimit(unknown currency) error = %v, want ErrInvalid", err)
	}
}
