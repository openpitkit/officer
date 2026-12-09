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
)

func TestAccountArchiveHydration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	realm := newMemoryStore("archive.db").realm
	for _, code := range []domain.AccountID{"working", "archived"} {
		if _, err := realm.CreateAccount(ctx, domain.Account{Code: code}); err != nil {
			t.Fatal(err)
		}
		realm.balances[code.String()] = domain.Balance{Account: code, Asset: "USD", Available: "150"}
	}
	realm.positionLimits[domain.LimitKey{}] = domain.LimitPosition{Account: "archived", Asset: "BTC", MaxPosition: "4"}
	if err := realm.SetAccountArchived(ctx, "archived", true, nil); err != nil {
		t.Fatal(err)
	}
	n := &localNode{realm: realm}
	snapshot, _, err := n.loadSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Accounts) != 1 || snapshot.Accounts[0].Code != "working" || len(snapshot.Balances) != 1 ||
		snapshot.Balances[0].Account != "working" || len(snapshot.PositionLimits) != 0 {
		t.Fatalf("unexpected live state: %+v", snapshot)
	}
	if _, err := readOrderAccount(ctx, realm, "archived"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("archived order account: %v", err)
	}
	if err := realm.SetAccountArchived(ctx, "archived", false, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, _, err = n.loadSnapshot(ctx)
	if err != nil || len(snapshot.Accounts) != 2 || len(snapshot.Balances) != 2 || len(snapshot.PositionLimits) != 1 {
		t.Fatalf("return to service: %+v, %v", snapshot, err)
	}
}
