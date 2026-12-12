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

package sqlite

import (
	"context"
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fwstore "go.openpit.dev/officer/framework/store"
)

func TestSQLiteAccountCurrencyCascadeAndAssetDependents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	for _, asset := range []string{"USD", "EUR", "JPY"} {
		if _, err := rs.CreateAsset(ctx, domain.Asset{Code: asset}); err != nil {
			t.Fatalf("CreateAsset(%s): %v", asset, err)
		}
	}
	if err := rs.SetGroupCurrency(ctx, "", fwstore.CurrencyChange{Currency: "USD"}); err != nil {
		t.Fatalf("SetGroupCurrency(default): %v", err)
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{
		Code:     "desk-a",
		Currency: "EUR",
	}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{
		Code:      "account-tier",
		GroupCode: "desk-a",
		Currency:  "JPY",
	}); err != nil {
		t.Fatalf("CreateAccount account-tier: %v", err)
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{
		Code:      "group-tier",
		GroupCode: "desk-a",
	}); err != nil {
		t.Fatalf("CreateAccount group-tier: %v", err)
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{Code: "default-tier"}); err != nil {
		t.Fatalf("CreateAccount default-tier: %v", err)
	}

	accountTier, _, err := rs.GetAccount(ctx, "account-tier")
	if err != nil {
		t.Fatalf("GetAccount account-tier: %v", err)
	}
	if accountTier.EffectiveCurrency != "JPY" ||
		accountTier.CurrencyOrigin != domain.CurrencyOriginAccount ||
		accountTier.GroupCurrency != "EUR" ||
		accountTier.DefaultCurrency != "USD" {
		t.Fatalf("account-tier cascade = %+v", accountTier)
	}
	groupTier, _, err := rs.GetAccount(ctx, "group-tier")
	if err != nil {
		t.Fatalf("GetAccount group-tier: %v", err)
	}
	if groupTier.EffectiveCurrency != "EUR" ||
		groupTier.CurrencyOrigin != domain.CurrencyOriginGroup {
		t.Fatalf("group-tier cascade = %+v", groupTier)
	}
	defaultTier, _, err := rs.GetAccount(ctx, "default-tier")
	if err != nil {
		t.Fatalf("GetAccount default-tier: %v", err)
	}
	if defaultTier.EffectiveCurrency != "USD" ||
		defaultTier.CurrencyOrigin != domain.CurrencyOriginDefault {
		t.Fatalf("default-tier cascade = %+v", defaultTier)
	}

	if err := rs.DeleteAsset(ctx, "USD", true); !errors.Is(err, domain.ErrHasDependents) {
		t.Fatalf("DeleteAsset(USD) = %v, want ErrHasDependents", err)
	}
	if err := rs.SetAccountCurrency(ctx, "account-tier", fwstore.CurrencyChange{Currency: "GBP"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SetAccountCurrency unknown = %v, want ErrInvalid", err)
	}
}

// A currency edit commits its currency, its P&L resets and its audit together:
// a failure of any of them leaves the account as it was.
func TestSQLiteCurrencyChangeIsAtomic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)
	for _, asset := range []string{"USD", "EUR"} {
		if _, err := rs.CreateAsset(ctx, domain.Asset{Code: asset}); err != nil {
			t.Fatalf("CreateAsset(%s): %v", asset, err)
		}
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "desk", Currency: "EUR"}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	stored, err := rs.CreateAccount(ctx, domain.Account{Code: "acc-1", GroupCode: "desk", Pnl: "-12"})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	record := fwstore.AuditEntry{
		Source: domain.SourceSystem, Action: domain.AuditActionResetAccountPnl,
		Account: "acc-1", AccountIdentity: stored.EngineAccountID,
		Detail: domain.NewAuditDetail(domain.AuditDetailResetAccountPnl,
			domain.AuditDetailParams{"account": "acc-1", "previousPnl": "-12"}),
	}
	unsourced := record
	unsourced.Source = ""
	edits := map[string]func(fwstore.CurrencyChange) error{
		"account": func(change fwstore.CurrencyChange) error {
			return rs.SetAccountCurrency(ctx, "acc-1", change)
		},
		"group": func(change fwstore.CurrencyChange) error {
			return rs.SetGroupCurrency(ctx, "desk", change)
		},
		"default group": func(change fwstore.CurrencyChange) error {
			return rs.SetGroupCurrency(ctx, "", change)
		},
	}
	auditRows := func() int {
		t.Helper()
		rows, err := rs.ListAudit(ctx, 100)
		if err != nil {
			t.Fatalf("ListAudit: %v", err)
		}
		return len(rows)
	}
	before, _, err := rs.GetAccount(ctx, "acc-1")
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	audited := auditRows()
	for name, edit := range edits {
		for failure, change := range map[string]fwstore.CurrencyChange{
			"unknown account": {Currency: "USD", PnlResets: []domain.AccountID{"acc-1", "unknown"}},
			"invalid audit": {
				Currency: "USD", PnlResets: []domain.AccountID{"acc-1"},
				Audit: []fwstore.AuditEntry{record, unsourced},
			},
		} {
			if err := edit(change); err == nil {
				t.Fatalf("%s edit with %s succeeded", name, failure)
			}
			after, _, err := rs.GetAccount(ctx, "acc-1")
			if err != nil || after != before || auditRows() != audited {
				t.Fatalf("%s edit with %s left %+v err=%v, want %+v", name, failure, after, err, before)
			}
		}
	}

	if err := edits["account"](fwstore.CurrencyChange{
		Currency: "USD", PnlResets: []domain.AccountID{"acc-1"}, Audit: []fwstore.AuditEntry{record},
	}); err != nil {
		t.Fatalf("SetAccountCurrency: %v", err)
	}
	after, _, err := rs.GetAccount(ctx, "acc-1")
	if err != nil || after.Currency != "USD" || after.Pnl != "0" || auditRows() != audited+1 {
		t.Fatalf("committed edit = %+v err=%v, want USD, P&L 0 and one audit row", after, err)
	}
}
