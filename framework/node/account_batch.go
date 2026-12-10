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
	"fmt"

	"go.openpit.dev/officer/framework/domain"
)

// AccountBatchResult counts confirmed effects separately from durable receipts
// found on retry. Failures include submission and execution errors.
type AccountBatchResult struct {
	Selected        int `json:"selected"`
	Applied         int `json:"applied"`
	AlreadyRecorded int `json:"alreadyRecorded"`
	Failed          int `json:"failed"`
	// FirstFailure explains one of the failures. The counts stay bounded, so
	// the others are not kept.
	FirstFailure error `json:"-"`
}

// An operation may need several SDK steps but must not need a decision from
// the caller after submission. False without error means already recorded.
type accountCompletion func() (bool, error)

func runAccountBatch(accounts []domain.Account, fire func(domain.Account) (accountCompletion, error)) AccountBatchResult {
	result := AccountBatchResult{Selected: len(accounts)}
	pending := make([]accountCompletion, 0, len(accounts))
	selected := make([]domain.AccountID, 0, len(accounts))
	fail := func(account domain.AccountID, err error) {
		if result.Failed == 0 {
			result.FirstFailure = fmt.Errorf("account %q: %w", account, err)
		}
		result.Failed++
	}
	for _, account := range accounts {
		wait, err := fire(account)
		if err != nil {
			fail(account.Code, err)
			continue
		}
		pending = append(pending, wait)
		selected = append(selected, account.Code)
	}
	for i, wait := range pending {
		applied, err := wait()
		pending[i] = nil
		switch {
		case err != nil:
			fail(selected[i], err)
		case applied:
			result.Applied++
		default:
			result.AlreadyRecorded++
		}
	}
	return result
}
