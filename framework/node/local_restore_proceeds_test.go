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
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
)

func TestRestoreProceedsPlan(t *testing.T) {
	row := func(account domain.AccountID, usd, eur string) backup.Balance {
		return backup.Balance{Account: account, Asset: "X", Available: "-1", Held: "0", Incoming: "0", ShortProceeds: []domain.ShortProceeds{
			{Currency: "USD", Amount: usd}, {Currency: "EUR", Amount: eur},
		}}
	}
	snap := func(b ...backup.Balance) restoreRuntimeSnapshot {
		return restoreRuntimeSnapshot{data: backup.Data{Balances: b}}
	}
	x, y := row("A", "5", "2"), row("B", "2", "5")
	for _, after := range []restoreRuntimeSnapshot{snap(y), snap(x), snap(y, row("A", "2", "5")),
		snap(row("A", "5.0000000000000000000000000001", "2"), y), snap(row("A", "2", "5"), row("B", "5", "2"))} {
		plan, err := classifyRestoreRuntimeDelta(snap(x, y), after)
		if err != nil || !plan.rebuild || plan.reason != "restore changes short-sale proceeds" {
			t.Fatalf("proceeds plan %+v: %v", plan, err)
		}
	}
	plan, err := classifyRestoreRuntimeDelta(snap(x), snap(row("A", "5.00", "2")))
	if err != nil || plan.rebuild || plan.runtimeChanged {
		t.Fatalf("equal amount plan %+v: %v", plan, err)
	}
	if _, err := classifyRestoreRuntimeDelta(snap(x), snap(x, x)); err == nil || errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected internal duplicate error: %v", err)
	}
}
