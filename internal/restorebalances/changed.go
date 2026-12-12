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

// Package restorebalances finds the balance changes of an online restore that a
// running engine cannot take without a rebuild.
package restorebalances

import (
	"fmt"

	"github.com/shopspring/decimal"

	"go.openpit.dev/officer/framework/domain"
)

// Entry represents one active balance, including an empty bucket.
type Entry struct {
	Account           domain.AccountID
	Asset             string
	Proceeds          []domain.ShortProceeds
	Available         string
	Held              string
	AverageEntryPrice string
	PnlHalted         bool
}

type key struct {
	account         domain.AccountID
	asset, currency string
}

type proceedsValue struct {
	amount decimal.Decimal
	cost   decimal.Decimal
	known  bool
}

func amounts(entries []Entry) (map[key]proceedsValue, error) {
	out := make(map[key]proceedsValue)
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
			entry := proceedsValue{amount: value, known: p.CostBasis != ""}
			if entry.known {
				entry.cost, err = domain.ParseEngineDecimal(p.CostBasis)
				if err != nil {
					return nil, err
				}
			}
			out[key{e.Account, e.Asset, p.Currency}] = entry
		}
	}
	return out, nil
}

// RebuildReason says why the active balances of a restore need an engine
// rebuild. It is empty when they need none.
func RebuildReason(before, after []Entry) (string, error) {
	changed, err := proceedsChanged(before, after)
	if err != nil {
		return "", err
	}
	if changed {
		return "restore changes short-sale proceeds", nil
	}
	dropped, err := averageDropped(before, after)
	if err != nil {
		return "", err
	}
	if dropped {
		return "restore clears the average price or P&L halt of an open position", nil
	}
	return "", nil
}

// averageDropped reports an open position that ends without an average price
// and had one or was open with its P&L halted. The engine reads a balance without a price
// as "keep it", and remembers that a halted position lost its price even after
// the halt is gone.
func averageDropped(before, after []Entry) (bool, error) {
	accounted := make(map[[2]string]bool)
	for _, e := range before {
		open, err := isOpen(e)
		if err != nil {
			return false, err
		}
		if e.AverageEntryPrice != "" || e.PnlHalted && open {
			accounted[[2]string{e.Account.String(), e.Asset}] = true
		}
	}
	for _, e := range after {
		if e.AverageEntryPrice != "" || e.PnlHalted || !accounted[[2]string{e.Account.String(), e.Asset}] {
			continue
		}
		if open, err := isOpen(e); err != nil || open {
			return open, err
		}
	}
	return false, nil
}

func isOpen(e Entry) (bool, error) {
	owned, err := domain.AddDecimals(e.Available, e.Held)
	if err != nil {
		return false, fmt.Errorf("balance %q/%q: %w", e.Account, e.Asset, err)
	}
	return owned != "0", nil
}

// proceedsChanged compares amounts and known costs numerically, independent of row and
// currency order.
func proceedsChanged(before, after []Entry) (bool, error) {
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
		if other, ok := right[k]; !ok || !value.amount.Equal(other.amount) || value.known != other.known || value.known && !value.cost.Equal(other.cost) {
			return true, nil
		}
	}
	return false, nil
}
