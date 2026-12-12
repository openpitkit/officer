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

package store

import (
	"cmp"
	"strings"

	"github.com/shopspring/decimal"
)

// CompareDecimalStrings is Officer's money order over stored decimal text, the
// reference order of {{DECIMAL}} columns. It returns -1, 0 or +1 for left vs
// right under a total order that is numeric for decimal values:
//
//   - the empty string is a sentinel (an unset price or average entry price) and
//     sorts below every number, so SQLite gathers unset rows at the low end;
//   - two parseable decimals compare by numeric value, so "100.50" and "100.5"
//     are equal and negatives order correctly;
//   - any other (non-decimal) text is pushed above all numbers and, against
//     another non-decimal, falls back to byte order, so the relation stays a
//     total order as the collation contract requires.
//
// Decimals are the texts accepted by github.com/shopspring/decimal.NewFromString;
// all other non-empty texts are non-decimal.
//
// The SQLite store registers it as its DECIMAL collation. A store that cannot
// call it from SQL (for example, a PostgreSQL ORDER BY key) must order identically
// and pin that ordering against this function. Code that merges or re-sorts
// listed rows must also use the same order.
func CompareDecimalStrings(left, right string) int {
	leftEmpty, rightEmpty := left == "", right == ""
	switch {
	case leftEmpty && rightEmpty:
		return 0
	case leftEmpty:
		return -1
	case rightEmpty:
		return 1
	}
	leftDec, leftErr := decimal.NewFromString(left)
	rightDec, rightErr := decimal.NewFromString(right)
	switch {
	case leftErr == nil && rightErr == nil:
		return compareStoredDecimals(leftDec, rightDec)
	case leftErr != nil && rightErr != nil:
		return strings.Compare(left, right)
	case leftErr != nil:
		return 1
	default:
		return -1
	}
}

// Stored aggregates can exceed the input precision. Preserve the existing
// index order while avoiding a rescale by an untrusted exponent: only values
// with equal leading digit positions need their coefficients aligned.
func compareStoredDecimals(left, right decimal.Decimal) int {
	if left.Sign() != right.Sign() || left.Sign() == 0 {
		return cmp.Compare(left.Sign(), right.Sign())
	}
	place := func(value decimal.Decimal) int64 {
		n := value.Coefficient()
		return int64(len(n.Abs(n).String())) + int64(value.Exponent())
	}
	if order := cmp.Compare(place(left), place(right)); order != 0 {
		return left.Sign() * order
	}
	return left.Cmp(right)
}
