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

// Package restoreproceeds compares active short-sale proceeds across a restore.
package restoreproceeds

import (
	"fmt"

	"github.com/shopspring/decimal"

	"go.openpit.dev/officer/framework/domain"
)

// Entry represents one active balance, including an empty bucket.
type Entry struct {
	Account  domain.AccountID
	Asset    string
	Proceeds []domain.ShortProceeds
}

type key struct {
	account         domain.AccountID
	asset, currency string
}

func amounts(entries []Entry) (map[key]decimal.Decimal, error) {
	out := make(map[key]decimal.Decimal)
	seen := make(map[[2]string]bool)
	for _, e := range entries {
		if err := domain.ValidateAccountID(e.Account); err != nil {
			return nil, err
		}
		if err := domain.ValidateAsset(e.Asset); err != nil {
			return nil, err
		}
		parent := [2]string{e.Account.String(), e.Asset}
		if seen[parent] {
			return nil, fmt.Errorf("duplicate balance %q/%q: %w", e.Account, e.Asset, domain.ErrInvalid)
		}
		seen[parent] = true
		if err := domain.ValidateShortProceeds(e.Proceeds); err != nil {
			return nil, err
		}
		for _, p := range e.Proceeds {
			if err := domain.ValidateAsset(p.Currency); err != nil {
				return nil, err
			}
			value, err := domain.ParseEngineDecimal(p.Amount)
			if err != nil {
				return nil, err
			}
			out[key{e.Account, e.Asset, p.Currency}] = value
		}
	}
	return out, nil
}

// Changed compares amounts numerically, independent of row and currency order.
func Changed(before, after []Entry) (bool, error) {
	left, err := amounts(before)
	if err != nil {
		return false, err
	}
	right, err := amounts(after)
	if err != nil {
		return false, err
	}
	if len(left) != len(right) {
		return true, nil
	}
	for k, value := range left {
		if other, ok := right[k]; !ok || !value.Equal(other) {
			return true, nil
		}
	}
	return false, nil
}
