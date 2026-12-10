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
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	fwstore "go.openpit.dev/officer/framework/store"
)

func TestSortKeysMatchPublicLists(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		keys  map[string]struct{}
		build func(fwstore.SortSpec) (string, error)
	}{
		{"asset", fwstore.AssetSortKeys(), assetListOrderBy},
		{"assetClass", fwstore.AssetClassSortKeys(), assetClassListOrderBy},
		{"account", fwstore.AccountSortKeys(), accountListOrderBy},
		{"group", fwstore.GroupSortKeys(), groupListOrderBy},
		{"order", fwstore.OrderSortKeys(), orderListOrderBy},
		{"trade", fwstore.TradeSortKeys(), tradeListSortColumn},
		{"adjustment", fwstore.AdjustmentSortKeys(), adjustmentListSortColumn},
		{"balance", fwstore.BalanceSortKeys(), balanceListOrderBy},
		{"policy", fwstore.PolicySortKeys(), policyListOrderBy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key := range tc.keys {
				if column, err := tc.build(fwstore.SortSpec{Column: key}); err != nil || column == "" {
					t.Fatalf("sort by %q = %q, %v", key, column, err)
				}
			}
			if _, err := tc.build(fwstore.SortSpec{Column: "unknown"}); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("unknown column = %v, want invalid", err)
			}
			if _, err := tc.build(fwstore.SortSpec{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
