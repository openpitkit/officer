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
