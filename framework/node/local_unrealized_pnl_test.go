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
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/store"
	bindmd "go.openpit.dev/openpit/marketdata"
	"go.openpit.dev/openpit/param"
)

type balanceRowsReadProbeRealm struct {
	store.RealmStore
	beforeRead func(store.BalanceListFilter)
}

func (s *balanceRowsReadProbeRealm) ListBalanceRows(
	ctx context.Context, filter store.BalanceListFilter,
) (store.BalanceListPage, error) {
	s.beforeRead(filter)
	return s.RealmStore.ListBalanceRows(ctx, filter)
}

func TestListBalanceRowsUnrealized(t *testing.T) {
	ctx := context.Background()
	eng := newFakeEngine()
	n, realm := newTestNode(t, eng)
	seedTestAccount(t, realm, "acc-1")
	if err := realm.SetAccountCurrency(ctx, "acc-1", store.CurrencyChange{Currency: "USD"}); err != nil {
		t.Fatal(err)
	}
	for _, balance := range []domain.Balance{
		{Account: "acc-1", Asset: "AAPL", Available: "2", Held: "1", AverageEntryPrice: "10"},
		{Account: "acc-1", Asset: "USD", Available: "50"},
	} {
		if err := realm.UpsertBalance(ctx, balance); err != nil {
			t.Fatal(err)
		}
	}
	n.realm = &balanceRowsReadProbeRealm{RealmStore: realm, beforeRead: func(filter store.BalanceListFilter) {
		gateHeld := !n.laneGate.TryLock()
		if !gateHeld {
			n.laneGate.Unlock()
		}
		if gateHeld != filter.IncludeUnrealizedPnl {
			t.Fatalf("balance read holds lane gate = %v, want %v", gateHeld, filter.IncludeUnrealizedPnl)
		}
	}}
	reads := 0
	eng.accountingMark = func(_ context.Context, account domain.AccountID, base, quote string) (param.Price, bool, error) {
		reads++
		if account != "acc-1" || base != "AAPL" || quote != "USD" {
			t.Fatalf("mark request = %s/%s/%s", account, base, quote)
		}
		if n.laneGate.TryLock() {
			n.laneGate.Unlock()
			t.Fatal("valuation did not hold lifecycle read gate")
		}
		price, err := param.NewPriceFromString("12")
		return price, true, err
	}
	plain, err := n.ListBalanceRows(ctx, store.BalanceListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if reads != 0 {
		t.Fatalf("quote-free list read quotes %d times", reads)
	}
	for _, row := range plain.Rows {
		if row.UnrealizedPnl != "" || row.UnrealizedPnlHaltReason != "" {
			t.Fatalf("plain row carries valuation: %+v", row)
		}
	}
	valued, err := n.ListBalanceRows(ctx, store.BalanceListFilter{IncludeUnrealizedPnl: true})
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 || valued.Total != plain.Total || len(valued.Rows) != len(plain.Rows) {
		t.Fatalf("valuation changed page or reads: reads=%d plain=%+v valued=%+v", reads, plain, valued)
	}
	for _, row := range valued.Rows {
		if row.Balance.Asset == "AAPL" {
			if row.UnrealizedPnl != "6" || row.UnrealizedPnlHaltReason != "" {
				t.Fatalf("position valuation = %+v, want 6", row)
			}
		} else if row.UnrealizedPnl != "" || row.UnrealizedPnlHaltReason != "" {
			t.Fatalf("cash valuation = %+v, want no fields", row)
		}
	}
	if err := realm.SetAccountArchived(ctx, "acc-1", true, nil); err != nil {
		t.Fatal(err)
	}
	eng.accountingMark = func(_ context.Context, account domain.AccountID, _, _ string) (param.Price, bool, error) {
		if account != "" {
			t.Fatalf("mark of an archived account asked for %q", account)
		}
		price, err := param.NewPriceFromString("13")
		return price, true, err
	}
	archived, err := n.ListBalanceRows(ctx, store.BalanceListFilter{IncludeUnrealizedPnl: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range archived.Rows {
		if row.Balance.Asset == "AAPL" && row.UnrealizedPnl != "9" {
			t.Fatalf("archived position valuation = %+v, want 9", row)
		}
	}
	eng.accountingMark = func(context.Context, domain.AccountID, string, string) (param.Price, bool, error) {
		return param.Price{}, false, bindmd.ErrServiceClosed
	}
	failed, err := n.ListBalanceRows(ctx, store.BalanceListFilter{IncludeUnrealizedPnl: true})
	if !errors.Is(err, bindmd.ErrServiceClosed) || len(failed.Rows) != 0 {
		t.Fatalf("closed service read = %+v, %v, want error without rows", failed, err)
	}
	if _, err := n.ListBalanceRows(ctx, store.BalanceListFilter{}); err != nil {
		t.Fatalf("quote-free read with closed service: %v", err)
	}
}
