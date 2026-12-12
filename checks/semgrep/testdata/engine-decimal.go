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

package fixture

import (
	"encoding/json"
	"regexp"

	"github.com/shopspring/decimal"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/openpit/param"
)

func parseDecimalDirect(raw string) (decimal.Decimal, error) {
	// ruleid: engine-decimal
	return decimal.NewFromString(raw)
}

func parseDecimalRequired(raw string) decimal.Decimal {
	// ruleid: engine-decimal
	return decimal.RequireFromString(raw)
}

func parseDecimalSafe(raw string) (decimal.Decimal, error) {
	// ok: engine-decimal
	return domain.ParseEngineDecimal(raw)
}

func bypasses(raw string, data []byte, re *regexp.Regexp, other *token) {
	// ruleid: engine-decimal
	decimal.NewFromFormattedString(raw, re)
	// ruleid: engine-decimal
	decimal.NewFromFloat(1)
	// ruleid: engine-decimal
	decimal.NewFromFloat32(1)
	// ruleid: engine-decimal
	decimal.NewFromFloatWithExponent(1, 0)
	var value decimal.Decimal
	var optional decimal.NullDecimal
	// ruleid: engine-decimal
	value.UnmarshalText(data)
	// ruleid: engine-decimal
	value.UnmarshalJSON(data)
	// ruleid: engine-decimal
	value.Scan(raw)
	// ruleid: engine-decimal
	optional.UnmarshalJSON(data)
	// ruleid: engine-decimal
	optional.Scan(raw)
	// ok: engine-decimal
	other.UnmarshalText(data)
	// ok: engine-decimal
	other.UnmarshalJSON(data)
	// ok: engine-decimal
	other.Scan(raw)
}

func CompareDecimalStrings(left, right string) int {
	// ok: engine-decimal
	a, _ := decimal.NewFromString(left)
	// ok: engine-decimal
	b := decimal.RequireFromString(right)
	return a.Cmp(b)
}

func compareOther(left, right string) int {
	// ruleid: engine-decimal
	a, _ := decimal.NewFromString(left)
	// ruleid: engine-decimal
	return a.Cmp(decimal.RequireFromString(right))
}

type quoteInput struct {
	// ruleid: engine-decimal
	Price decimal.Decimal `json:"price"`
}

type optionalInput struct {
	// ruleid: engine-decimal
	Price decimal.NullDecimal `json:"price"`
}

type mcpInput struct {
	// ruleid: engine-decimal
	Fee *decimal.NullDecimal `json:"fee,omitempty"`
}

type body struct {
	Price decimal.Decimal
}

type computed struct {
	// ok: engine-decimal
	Price decimal.Decimal
}

func decodeParameter(data []byte, dst *body) error {
	// ruleid: engine-decimal
	return json.Unmarshal(data, dst)
}

func decodeValue(data []byte, dst body) error {
	// ruleid: engine-decimal
	return json.Unmarshal(data, &dst)
}

func decodePointerWithoutResult(data []byte, dst *body) {
	// ruleid: engine-decimal
	json.Unmarshal(data, dst)
}

func decodeValueWithoutResult(data []byte, dst body) {
	// ruleid: engine-decimal
	json.Unmarshal(data, &dst)
}

func (computed) decodeInto(data []byte, dst *body) {
	// ruleid: engine-decimal
	json.Unmarshal(data, dst)
}

func (dst *body) decode(data []byte) error {
	// ruleid: engine-decimal
	return json.Unmarshal(data, dst)
}

func decodeInline(data []byte) error {
	// ruleid: engine-decimal
	json.Unmarshal(data, new(body))
	// ruleid: engine-decimal
	return json.Unmarshal(data, &body{})
}

func decode(data []byte, decoder *json.Decoder) {
	var quote quoteInput
	// ruleid: engine-decimal
	json.Unmarshal(data, &quote)
	var fee optionalInput
	// ruleid: engine-decimal
	decoder.Decode(&fee)
	var anonymous struct {
		// ruleid: engine-decimal
		Amount decimal.Decimal `json:"amount"`
	}
	// ruleid: engine-decimal
	json.Unmarshal(data, &anonymous)
	var text struct {
		Price string `json:"price"`
	}
	// ok: engine-decimal
	json.Unmarshal(data, &text)
	// ok: engine-decimal
	json.Marshal(computed{})

	ptr := new(body)
	// ruleid: engine-decimal
	json.Unmarshal(data, ptr)
	initialized := body{}
	// ruleid: engine-decimal
	decoder.Decode(&initialized)
	req := &body{}
	// ruleid: engine-decimal
	httpx.DecodeBody(w, r, req)
	var request body
	// ruleid: engine-decimal
	httpx.DecodeBodyAllowUnknownFields(w, r, &request)
	var pointer *body
	// ruleid: engine-decimal
	json.Unmarshal(data, &pointer)
	var quotes []body
	// ruleid: engine-decimal
	json.Unmarshal(data, &quotes)
	byCode := map[string]*body{}
	// ruleid: engine-decimal
	decoder.Decode(&byCode)
	var amounts []decimal.Decimal
	// ruleid: engine-decimal
	json.Unmarshal(data, &amounts)
	var amount decimal.NullDecimal
	// ruleid: engine-decimal
	httpx.DecodeBody(w, r, &amount)
	// ok: engine-decimal
	json.Marshal(initialized)
}

func sdkPrice(raw string) (param.Price, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromString(raw)
}

func sdkQuantity(raw, other string) (param.Quantity, error) {
	if err := domain.ValidateDecimalText(other); err != nil {
		return param.Quantity{}, err
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewQuantityFromString(raw)
}

func mismatchedInlineCheck(raw, other string) (price param.Price, err error) {
	if err = domain.ValidateDecimalText(other); err == nil {
		// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
		price, err = param.NewPriceFromString(raw)
	}
	return price, err
}

func mismatchedSeparateCheck(raw, other string) (param.Price, error) {
	var price param.Price
	err := domain.ValidateDecimalText(other)
	if err == nil {
		// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
		price, err = param.NewPriceFromString(raw)
	}
	return price, err
}

func ignoredFailure(raw string) (param.Price, error) {
	if err := domain.ValidateDecimalText(raw); err != nil {
		log.Print(err)
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromString(raw)
}

func ignoredAssignmentFailure(raw string) (param.Price, error) {
	if err := domain.ValidateDecimalText(raw); err != nil {
		log.Print(err)
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(raw)
	return price, err
}

func ignoredLocalAssignmentFailure(raw string) (param.Price, error) {
	if err := ValidateDecimalText(raw); err != nil {
		log.Print(err)
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(raw)
	return price, err
}

func repeatedCall(next func() string) (param.Price, error) {
	if err := domain.ValidateDecimalText(next()); err != nil {
		return param.Price{}, err
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromString(next())
}

func repeatedLocalCall(next func() string) (param.Price, error) {
	if err := ValidateDecimalText(next()); err != nil {
		return param.Price{}, err
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(next())
	return price, err
}

func checkedSelector(input request) (param.Price, error) {
	if err := domain.ValidateDecimalText(input.Order.Price); err != nil {
		return param.Price{}, err
	}
	// ok: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromString(input.Order.Price)
}

func checkedPrice(raw string) (param.Price, error) {
	if err := domain.ValidateDecimalText(raw); err != nil {
		return param.Price{}, err
	}
	// ok: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromString(raw)
}

func uncheckedAmount(value string) (param.Quantity, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	q, err := param.NewQuantityFromString(value)
	return q, err
}

func tradeAmountFrom(value string) (param.Quantity, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	q, err := param.NewQuantityFromString(value)
	return q, err
}

func executionReportFromAccount(reservationRemainder string) (param.Quantity, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	value, err := param.NewQuantityFromString(reservationRemainder)
	return value, err
}

func ParseEngineDecimal(value, other string) (param.Pnl, error) {
	if err := ValidateDecimalText(value); err != nil {
		return param.Pnl{}, err
	}
	// ok: sdk-decimal-text-domain
	// ruleid: sdk-decimal-text, sdk-decimal-text-unrealized
	parsed, err := param.NewPnlFromString(value)
	if err != nil {
		return parsed, err
	}
	value = other
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	second, err := param.NewPnlFromString(value)
	return second, err
}

func localPriceCheck(raw string) (param.Price, error) {
	if err := ValidateDecimalText(raw); err != nil {
		return param.Price{}, err
	}
	// ok: sdk-decimal-text-domain
	// ruleid: sdk-decimal-text, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(raw)
	return price, err
}

func checkedOtherPrice(raw, other string) (param.Price, error) {
	if err := ValidateDecimalText(other); err != nil {
		return param.Price{}, err
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(raw)
	return price, err
}

func changedAfterLocalCheck(raw string) (param.Price, error) {
	if err := ValidateDecimalText(raw); err != nil {
		return param.Price{}, err
	}
	raw = nextPrice()
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(raw)
	return price, err
}

func changedAfterCheck(raw string) (param.Price, error) {
	if err := domain.ValidateDecimalText(raw); err != nil {
		return param.Price{}, err
	}
	raw = nextPrice()
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	price, err := param.NewPriceFromString(raw)
	return price, err
}

func identifiers(raw string) {
	// ok: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	_, _ = param.NewAccountIDFromString(raw)
	// ok: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	_, _ = param.NewAccountGroupIDFromString(raw)
}

func roundedPrice(raw string, strategy param.RoundingStrategy) (param.Price, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromStringRounded(raw, 2, strategy)
}

func Unrealized(row domain.Balance) (param.PositionSize, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain
	available, err := param.NewPositionSizeFromString(row.Available)
	if err != nil {
		return available, err
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPositionSizeFromString(row.Incoming)
}

func misplacedBalance(row domain.Balance) (param.PositionSize, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	available, err := param.NewPositionSizeFromString(row.Available)
	return available, err
}

func checkedSnapshot(balance, other domain.Balance) error {
	if err := domain.ValidateShortProceeds(balance.ShortProceeds); err != nil {
		return err
	}
	expected := make(map[string]param.PositionSize, len(balance.ShortProceeds))
	for _, item := range balance.ShortProceeds {
		// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
		size, err := param.NewPositionSizeFromString(item.Amount)
		if err != nil {
			return err
		}
		expected[item.Currency] = size
	}
	return nil
}

func otherSnapshot(balance, other domain.Balance) error {
	if err := domain.ValidateShortProceeds(balance.ShortProceeds); err != nil {
		return err
	}
	expected := make(map[string]param.PositionSize, len(balance.ShortProceeds))
	for _, item := range other.ShortProceeds {
		// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
		size, err := param.NewPositionSizeFromString(item.Amount)
		if err != nil {
			return err
		}
		expected[item.Currency] = size
	}
	return nil
}

func ownedUnrealized(averageText string, row domain.Balance) (param.Price, error) {
	{
		// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
		average, err := param.NewPriceFromString(averageText)
		if err != nil {
			return average, err
		}
	}
	var average param.Price
	var err error
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain
	average, err = param.NewPriceFromString(row.AverageEntryPrice)
	if err != nil {
		return average, err
	}
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain, sdk-decimal-text-unrealized
	return param.NewPriceFromString(row.Incoming)
}

func proceedsUnrealized(proceeds domain.ShortProceeds) (param.PositionSize, error) {
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain
	amount, err := param.NewQuantityFromString(proceeds.Amount)
	if err != nil {
		return param.PositionSize{}, err
	}
	_ = amount
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain
	cost, err := param.NewPositionSizeFromString(proceeds.CostBasis)
	return cost, err
}

func conversionFactor(digits string) (param.Price, error) {
	var factor param.Price
	var err error
	// ruleid: sdk-decimal-text, sdk-decimal-text-domain
	factor, err = param.NewPriceFromString(digits)
	return factor, err
}
