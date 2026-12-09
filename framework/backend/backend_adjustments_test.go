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
	"reflect"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
)

type balanceValuationNode struct {
	node.Node
	filter store.BalanceListFilter
	page   store.BalanceListPage
}

func (n *balanceValuationNode) ListBalanceRows(_ context.Context, filter store.BalanceListFilter) (store.BalanceListPage, error) {
	n.filter = filter
	return n.page, nil
}

type balanceValuationScope struct{ EveryAccount }

func (balanceValuationScope) List(domain.Caller, domain.AccountID) (domain.AccountRestriction, error) {
	return domain.AccountRestriction{Account: "visible"}, nil
}

func TestBalanceValuationListBoundary(t *testing.T) {
	ctx := systemCtx()
	balance := domain.Balance{Account: "visible", Asset: "AAPL", Available: "2", Held: "1", AverageEntryPrice: "10"}
	n := &balanceValuationNode{page: store.BalanceListPage{Rows: []store.BalanceListRow{{Balance: balance, UnrealizedPnl: "6"}}, Total: 1}}
	svc, err := New(n, nil, nil, testLockSettlementPrice, WithAccountScope(balanceValuationScope{}))
	if err != nil {
		t.Fatal(err)
	}
	page, err := svc.ListBalanceRows(ctx, store.BalanceListFilter{Restriction: domain.AccountRestriction{Account: "hidden"}})
	if err != nil {
		t.Fatal(err)
	}
	if !n.filter.IncludeUnrealizedPnl {
		t.Fatal("ListBalanceRows did not request unrealized valuation")
	}
	if n.filter.Restriction.Account != "visible" {
		t.Fatalf("restriction = %+v, want visible", n.filter.Restriction)
	}
	if page.Rows[0].UnrealizedPnl != "6" {
		t.Fatalf("list valuation = %+v", page)
	}
	balances, err := svc.ListBalances(ctx, "visible", "AAPL")
	if err != nil {
		t.Fatal(err)
	}
	if n.filter.IncludeUnrealizedPnl {
		t.Fatal("ListBalances requested quotes for business export")
	}
	if !reflect.DeepEqual(balances, []domain.Balance{balance}) {
		t.Fatalf("business balance changed = %+v", balances)
	}
}
