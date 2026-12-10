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

package restoreproceeds

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestChangedCurrencySwap(t *testing.T) {
	usd := []Entry{{"A", "X", []domain.ShortProceeds{{Currency: "USD", Amount: "5"}}}}
	eur := []Entry{{"A", "X", []domain.ShortProceeds{{Currency: "EUR", Amount: "5"}}}}
	if changed, err := Changed(usd, eur); err != nil || !changed {
		t.Fatalf("USD to EUR: changed=%t err=%v", changed, err)
	}
}

func FuzzChanged(f *testing.F) {
	f.Add([]byte{28, 4, 1, 2, 3})
	f.Add([]byte{0, 0, 0})
	f.Add([]byte{18, 2, 3, 5, 8, 13, 21, 34})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		offset := 0
		next := func() int {
			b := data[offset%len(data)]
			offset++
			return int(b)
		}
		scale := next() % 29
		units := next()%6 + 1
		value, shifted := fmt.Sprint(units), fmt.Sprint(units+1)
		if scale > 0 {
			shifted = value + "." + strings.Repeat("0", scale-1) + "1"
		}
		check := func(a, b []Entry, want, invalid bool) {
			t.Helper()
			for range 2 {
				got, err := Changed(a, b)
				if (err != nil) != invalid || !invalid && got != want {
					t.Fatalf("Changed = %t,%v want changed=%t invalid=%t", got, err, want, invalid)
				}
				a, b = b, a
			}
		}

		// Two assets per account share a currency, even on the shortest input.
		currencies := []string{"USD", "EUR", "GBP", "JPY"}
		first := next() % len(currencies)
		var rows []Entry
		accounts := 2 + next()%3
		for i := range accounts {
			account := domain.AccountID(fmt.Sprintf("A%d", i))
			assets := 2 + next()%3
			for j := range assets {
				row := Entry{Account: account, Asset: fmt.Sprintf("X%d", j)}
				count := 1 + next()%len(currencies)
				if i == 0 && j == 0 {
					count = max(count, 2)
				}
				for k := range count {
					cur := currencies[(first+k)%len(currencies)]
					amount := fmt.Sprintf("%d.%s%d", next()%6+1, strings.Repeat("0", next()%28), next()%9+1)
					row.Proceeds = append(row.Proceeds, domain.ShortProceeds{Currency: cur, Amount: amount})
				}
				rows = append(rows, row)
			}
		}
		rows[0].Proceeds[0].Amount = value
		moved := rows[0]
		moved.Asset = rows[1].Asset
		check(rows[:1], []Entry{moved}, true, false)
		empty := Entry{"B", "Y", nil}
		rows = append(rows, empty)
		check(rows, rows, false, false)
		check(nil, rows, true, false)
		check(rows, rows[:len(rows)-1], false, false)
		variant := slices.Clone(rows)
		for i, row := range rows {
			variant[i].Proceeds = slices.Clone(row.Proceeds)
		}
		item := &variant[0].Proceeds[0]
		item.Amount = shifted
		check(rows, variant, true, false)
		item.Amount = value + ".00"
		check(rows, variant, false, false)
		variant[len(variant)-1].Proceeds = []domain.ShortProceeds{}
		for _, row := range variant {
			slices.Reverse(row.Proceeds)
		}
		slices.Reverse(variant)
		check(rows, variant, false, false)

		x := rows[0]
		x.Proceeds = x.Proceeds[:1]
		y := rows[0]
		y.Proceeds = y.Proceeds[1:]
		check(rows, append([]Entry{y}, rows[1:]...), true, false)
		emptyParent := Entry{x.Account, x.Asset, nil}
		check(rows, []Entry{x, y}, false, true)
		check(rows, []Entry{x, emptyParent}, false, true)
		duplicate := x
		duplicate.Proceeds = slices.Repeat(x.Proceeds, 2)
		check(rows, []Entry{duplicate}, false, true)
		for _, bad := range []Entry{{"", x.Asset, nil}, {x.Account, "", nil}} {
			check(rows, []Entry{bad}, false, true)
		}
		for _, bad := range []domain.ShortProceeds{
			{Currency: "", Amount: value}, {Currency: "..", Amount: value},
			{Currency: x.Proceeds[0].Currency, Amount: "0"},
			{Currency: x.Proceeds[0].Currency, Amount: "-" + value},
			{Currency: x.Proceeds[0].Currency, Amount: value + "e2"},
		} {
			check(rows, []Entry{{x.Account, x.Asset, []domain.ShortProceeds{bad}}}, false, true)
		}
	})
}
