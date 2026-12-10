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
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestAccountBatchCollectsEveryCompletion(t *testing.T) {
	for _, distinct := range []bool{false, true} {
		accounts := make([]domain.Account, 10000)
		accounts[0].Code = "first"
		sent, collected := 0, 0
		var first error
		result := runAccountBatch(accounts, func(domain.Account) (accountCompletion, error) {
			i := sent
			sent++
			failure := fmt.Errorf("unavailable")
			if distinct {
				failure = fmt.Errorf("account %d unavailable", i)
			}
			if i == 0 {
				first = failure
			}
			if i%10 == 0 {
				return nil, failure
			}
			return func() (bool, error) {
				if sent != len(accounts) {
					t.Fatalf("await during submission %d", sent)
				}
				collected++
				if i%10 == 1 {
					return false, failure
				}
				return i%10 != 2, nil
			}, nil
		})
		if !errors.Is(result.FirstFailure, first) || result.FirstFailure.Error() != `account "first": `+first.Error() {
			t.Fatalf("first failure = %v", result.FirstFailure)
		}
		result.FirstFailure = nil
		if collected != 9000 || result != (AccountBatchResult{Selected: 10000, Applied: 7000, AlreadyRecorded: 1000, Failed: 2000}) {
			t.Fatalf("collected=%d, result=%+v", collected, result)
		}
		encoded, err := json.Marshal(result)
		if err != nil || len(encoded) > 100 {
			t.Fatalf("encoded %d bytes: %v", len(encoded), err)
		}
	}
}
