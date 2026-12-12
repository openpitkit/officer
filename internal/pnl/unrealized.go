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

// Unrealized returns read-time P&L, its halt reason and the assets missing a
// conversion mark. Non-position rows have neither a value nor a reason.
// Missing assets are reported only for missing_fx, in row order. quote accepts
// expired engine-resolved marks. Read failures and invalid stored values fail
// the read; nothing is persisted.
func Unrealized(
	row domain.Balance,
	quote func(base, quote string) (param.Price, bool, error),
) (string, domain.PnlHaltReason, []string, error) {
	foreign := false
	for _, proceeds := range row.ShortProceeds {
		if proceeds.Currency != row.AccountCurrency {
			foreign = true
			break
		}
	}
	position := row.AverageEntryPrice != "" || row.RealizedPnlHaltReason != ""
	if !position && (row.Asset != row.AccountCurrency || !foreign) {
		return "", "", nil, nil
	}
	available, err := param.NewPositionSizeFromString(row.Available)
	if err != nil {
		return "", "", nil, fmt.Errorf("parse available: %w", err)
	}
	held, err := param.NewPositionSizeFromString(row.Held)
	if err != nil {
		return "", "", nil, fmt.Errorf("parse held: %w", err)
	}
	owned, err := available.CheckedAdd(held)
	if err != nil {
		return "", domain.PnlHaltReasonArithmeticOverflow, nil, nil
	}
	short := owned.Compare(param.NewPositionSizeZero()) < 0
	if !position && !short {
		return "", "", nil, nil
	}
	if owned.IsZero() {
		return "0", "", nil, nil
	}
	value, reason, err := ownedUnrealized(row, owned, quote)
	if err != nil {
		return "", "", nil, err
	}
	var missing []string
	if reason == domain.PnlHaltReasonMissingFx {
		missing = append(missing, row.Asset)
	}
	counts := row.AverageEntryPrice != "" || row.Asset == row.AccountCurrency || row.RealizedPnlHaltReason != domain.PnlHaltReasonMissingCostBasis
	if short && counts {
		if err := domain.ValidateShortProceeds(row.ShortProceeds); err != nil {
			return "", "", nil, err
		}
		for _, proceeds := range row.ShortProceeds {
			if proceeds.Currency == row.AccountCurrency {
				continue
			}
			part, halt, err := proceedsUnrealized(proceeds, row.AccountCurrency, quote)
			if err != nil {
				return "", "", nil, err
			}
			if halt == domain.PnlHaltReasonMissingFx {
				missing = append(missing, proceeds.Currency)
			}
			if halt == "" {
				sum, err := value.CheckedAdd(part)
				if err != nil {
					halt = domain.PnlHaltReasonArithmeticOverflow
				} else {
					value = sum
				}
			}
			reason = higherHalt(reason, halt)
		}
	}
	if reason != "" {
		if reason != domain.PnlHaltReasonMissingFx {
			missing = nil
		}
		return "", reason, missing, nil
	}
	return value.String(), "", nil, nil
}

func higherHalt(current, next domain.PnlHaltReason) domain.PnlHaltReason {
	priority := func(reason domain.PnlHaltReason) int {
		switch reason {
		case domain.PnlHaltReasonArithmeticOverflow:
			return 4
		case domain.PnlHaltReasonMissingAccountCurrency:
			return 3
		case domain.PnlHaltReasonMissingFx:
			return 2
		case domain.PnlHaltReasonMissingCostBasis:
			return 1
		}
		return 0
	}
	if priority(next) > priority(current) {
		return next
	}
	return current
}

func ownedUnrealized(
	row domain.Balance,
	owned param.PositionSize,
	quote func(string, string) (param.Price, bool, error),
) (param.PositionSize, domain.PnlHaltReason, error) {
	zero := param.NewPositionSizeZero()
	if row.AccountCurrency == "" {
		return zero, domain.PnlHaltReasonMissingAccountCurrency, nil
	}
	factor, found, err := conversionFactor(row.Asset, row.AccountCurrency, quote)
	if err != nil {
		return zero, "", err
	}
	if !found {
		return zero, domain.PnlHaltReasonMissingFx, nil
	}
	average := factor
	if row.AverageEntryPrice != "" {
		average, err = param.NewPriceFromString(row.AverageEntryPrice)
		if err != nil {
			return zero, "", fmt.Errorf("parse average entry price: %w", err)
		}
	} else if row.Asset != row.AccountCurrency {
		return zero, domain.PnlHaltReasonMissingCostBasis, nil
	}
	diff, err := factor.CheckedSub(average)
	if err != nil {
		return zero, domain.PnlHaltReasonArithmeticOverflow, nil
	}
	quantity, side, err := owned.OpenQuantity()
	if err != nil {
		return zero, "", fmt.Errorf("read open quantity: %w", err)
	}
	value, err := diff.CalculatePositionSize(quantity)
	if err == nil && side.IsSell() {
		value, err = value.CheckedNeg()
	}
	if err != nil {
		return zero, domain.PnlHaltReasonArithmeticOverflow, nil
	}
	return value, "", nil
}

func proceedsUnrealized(
	proceeds domain.ShortProceeds,
	currency string,
	quote func(string, string) (param.Price, bool, error),
) (param.PositionSize, domain.PnlHaltReason, error) {
	zero := param.NewPositionSizeZero()
	if currency == "" {
		return zero, domain.PnlHaltReasonMissingAccountCurrency, nil
	}
	factor, found, err := conversionFactor(proceeds.Currency, currency, quote)
	if err != nil {
		return zero, "", err
	}
	if !found {
		return zero, domain.PnlHaltReasonMissingFx, nil
	}
	amount, err := param.NewQuantityFromString(proceeds.Amount)
	if err != nil {
		return zero, "", fmt.Errorf("parse proceeds amount: %w", err)
	}
	value, err := factor.CalculatePositionSize(amount)
	if err != nil {
		return zero, domain.PnlHaltReasonArithmeticOverflow, nil
	}
	if proceeds.CostBasis == "" {
		return zero, domain.PnlHaltReasonMissingCostBasis, nil
	}
	cost, err := param.NewPositionSizeFromString(proceeds.CostBasis)
	if err != nil {
		return zero, "", fmt.Errorf("parse proceeds cost: %w", err)
	}
	value, err = value.CheckedSub(cost)
	if err != nil {
		return zero, domain.PnlHaltReasonArithmeticOverflow, nil
	}
	return value, "", nil
}

func conversionFactor(
	asset, currency string,
	quote func(string, string) (param.Price, bool, error),
) (param.Price, bool, error) {
	if asset == currency {
		factor, err := param.NewPriceFromInt64(1)
		return factor, true, err
	}
	factor, found, err := quote(asset, currency)
	if err != nil || found {
		return factor, found, err
	}
	factor, found, err = quote(currency, asset)
	if err != nil || !found || factor.IsZero() {
		return factor, found, err
	}
	one, err := param.NewVolumeFromInt64(1)
	if err != nil {
		return param.Price{}, false, fmt.Errorf("create identity volume: %w", err)
	}
	quantity, err := one.CalculateQuantity(factor)
	if errors.Is(err, param.ErrOverflow) {
		return param.Price{}, false, nil
	}
	if err != nil {
		return param.Price{}, false, fmt.Errorf("divide reverse mark: %w", err)
	}
	digits := quantity.String()
	if strings.HasPrefix(factor.String(), "-") {
		digits = "-" + digits
	}
	factor, err = param.NewPriceFromString(digits)
	if err != nil {
		return param.Price{}, false, fmt.Errorf("convert reverse factor to price: %w", err)
	}
	return factor, true, nil
}
