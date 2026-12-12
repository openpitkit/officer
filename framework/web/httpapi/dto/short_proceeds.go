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

package dto

import "go.openpit.dev/officer/framework/domain"

// ShortProceedsDTO records positive short-sale proceeds received in the named
// currency, kept apart from free money.
type ShortProceedsDTO struct {
	Currency  string `json:"currency"`
	Amount    string `json:"amount"`
	CostBasis string `json:"costBasis"`
}

// ToShortProceedsDTOs preserves stored amounts and currency order.
func ToShortProceedsDTOs(in []domain.ShortProceeds) []ShortProceedsDTO {
	out := make([]ShortProceedsDTO, len(in))
	for i, entry := range in {
		out[i] = ShortProceedsDTO{Currency: entry.Currency, Amount: entry.Amount, CostBasis: entry.CostBasis}
	}
	return out
}
