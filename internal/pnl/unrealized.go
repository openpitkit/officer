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

// Package pnl evaluates read-time position P&L by the SDK Spot Funds rule.
package pnl

import (
	"errors"
	"fmt"
	"strings"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/openpit/param"
)

// Unrealized returns the position's unrealized P&L in account currency, or
// its halt reason. Both are empty for a non-position balance. quote reads the
// engine-resolved mark for (base, quote), accepting expired quotes; false
// means no mark. Read failures and invalid stored decimals are errors.
// Nothing is persisted and a realized halt is never carried into the result.
func Unrealized(
	row domain.Balance,
	quote func(base, quote string) (param.Price, bool, error),
) (string, domain.PnlHaltReason, error) {
	if row.AverageEntryPrice == "" && row.RealizedPnlHaltReason == "" {
		return "", "", nil
	}
	available, err := param.NewPositionSizeFromString(row.Available)
	if err != nil {
		return "", "", fmt.Errorf("parse available: %w", err)
	}
	held, err := param.NewPositionSizeFromString(row.Held)
	if err != nil {
		return "", "", fmt.Errorf("parse held: %w", err)
	}
	owned, err := available.CheckedAdd(held)
	if err != nil {
		return "", domain.PnlHaltReasonArithmeticOverflow, nil
	}
	if owned.IsZero() {
		return "0", "", nil
	}
	if row.AccountCurrency == "" {
		return "", domain.PnlHaltReasonMissingAccountCurrency, nil
	}
	factor, err := param.NewPriceFromInt64(1)
	if err != nil {
		return "", "", fmt.Errorf("create identity price: %w", err)
	}
	if row.Asset != row.AccountCurrency {
		var found bool
		factor, found, err = quote(row.Asset, row.AccountCurrency)
		if err != nil {
			return "", "", err
		}
		if !found {
			factor, found, err = quote(row.AccountCurrency, row.Asset)
			if err != nil {
				return "", "", err
			}
			if found && !factor.IsZero() {
				one, err := param.NewVolumeFromInt64(1)
				if err != nil {
					return "", "", fmt.Errorf("create identity volume: %w", err)
				}
				quantity, err := one.CalculateQuantity(factor)
				if errors.Is(err, param.ErrOverflow) {
					return "", domain.PnlHaltReasonMissingFx, nil
				}
				if err != nil {
					return "", "", fmt.Errorf("divide reverse mark: %w", err)
				}
				digits := quantity.String()
				if strings.HasPrefix(factor.String(), "-") {
					digits = "-" + digits
				}
				factor, err = param.NewPriceFromString(digits)
				if err != nil {
					return "", "", fmt.Errorf("convert reverse factor to price: %w", err)
				}
			}
		}
		if !found {
			return "", domain.PnlHaltReasonMissingFx, nil
		}
	}
	if row.AverageEntryPrice == "" {
		return "", domain.PnlHaltReasonMissingCostBasis, nil
	}
	average, err := param.NewPriceFromString(row.AverageEntryPrice)
	if err != nil {
		return "", "", fmt.Errorf("parse average entry price: %w", err)
	}
	diff, err := factor.CheckedSub(average)
	if err != nil {
		return "", domain.PnlHaltReasonArithmeticOverflow, nil
	}
	quantity, side, err := owned.OpenQuantity()
	if err != nil {
		return "", "", fmt.Errorf("read open quantity: %w", err)
	}
	value, err := diff.CalculatePositionSize(quantity)
	if err == nil && side.IsSell() {
		value, err = value.CheckedNeg()
	}
	if err != nil {
		return "", domain.PnlHaltReasonArithmeticOverflow, nil
	}
	return value.String(), "", nil
}
