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

package pnl_test

import (
	"encoding/json"
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/pnl"
	"go.openpit.dev/openpit/param"
)

func TestUnrealized(t *testing.T) {
	const max = "79228162514264337593543950335"
	for _, tc := range []struct {
		name, available, held, average, currency, direct, reverse, value string
		halt                                                             domain.PnlHaltReason
		realized                                                         domain.PnlHaltReason
		asset                                                            string
		reads                                                            int
	}{
		{name: "direct", available: "2", held: "1", average: "10", currency: "USD", direct: "12", value: "6", reads: 1},
		{name: "direct precedes reverse", available: "1", held: "0", average: "0", currency: "USD", direct: "3", reverse: "7", value: "3", reads: 1},
		{name: "reverse half scale", available: "1", held: "0", average: "0", currency: "USD", reverse: "2", value: "0.50", reads: 2},
		{name: "reverse third", available: "1", held: "0", average: "0", currency: "USD", reverse: "3", value: "0.3333333333333333333333333333", reads: 2},
		{name: "reverse seventh", available: "1", held: "0", average: "0", currency: "USD", reverse: "7", value: "0.1428571428571428571428571429", reads: 2},
		{name: "reverse 96 bit limit", available: "1", held: "0", average: "0", currency: "USD", reverse: "0.0000000000000000000000000003", value: "3333333333333333333333333333.3", reads: 2},
		{name: "reverse 96 bit round up", available: "1", held: "0", average: "0", currency: "USD", reverse: "0.0000000000000000000000000007", value: "1428571428571428571428571428.6", reads: 2},
		{name: "reverse half even tie", available: "1", held: "0", average: "0", currency: "USD", reverse: "536870912", value: "0.0000000018626451492309570312", reads: 2},
		{name: "reverse negative", available: "1", held: "0", average: "0", currency: "USD", reverse: "-7", value: "-0.1428571428571428571428571429", reads: 2},
		{name: "reverse zero", available: "2", held: "0", average: "3", currency: "USD", reverse: "0", value: "-6", reads: 2},
		{name: "account currency", available: "2", held: "1", average: "0.5", currency: "USD", asset: "USD", value: "1.5"},
		{name: "flat with every input missing", available: "-2", held: "2", realized: domain.PnlHaltReasonMissingInitialPnl, value: "0"},
		{name: "currency outranks fx and basis", available: "1", held: "0", realized: domain.PnlHaltReasonArithmeticOverflow, halt: domain.PnlHaltReasonMissingAccountCurrency},
		{name: "fx outranks basis", available: "1", held: "0", currency: "USD", realized: domain.PnlHaltReasonArithmeticOverflow, halt: domain.PnlHaltReasonMissingFx, reads: 2},
		{name: "missing basis after factor", available: "1", held: "0", currency: "USD", direct: "2", realized: domain.PnlHaltReasonMissingFx, halt: domain.PnlHaltReasonMissingCostBasis, reads: 1},
		{name: "realized halt does not carry", available: "1", held: "0", average: "1", currency: "USD", direct: "2", realized: domain.PnlHaltReasonArithmeticOverflow, value: "1", reads: 1},
		{name: "owned overflow outranks currency", available: max, held: "1", average: "0", halt: domain.PnlHaltReasonArithmeticOverflow},
		{name: "difference overflow", available: "1", held: "0", average: "-" + max, currency: "USD", direct: max, halt: domain.PnlHaltReasonArithmeticOverflow, reads: 1},
		{name: "product overflow", available: "2", held: "0", average: "0", currency: "USD", direct: max, halt: domain.PnlHaltReasonArithmeticOverflow, reads: 1},
		{name: "negative owned", available: "-3", held: "1", average: "10", currency: "USD", direct: "12", value: "-4", reads: 1},
		{name: "cash no valuation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asset := tc.asset
			if asset == "" {
				asset = "AAPL"
			}
			row := domain.Balance{Account: "acc", Asset: asset, Available: tc.available, Held: tc.held,
				AverageEntryPrice: tc.average, AccountCurrency: tc.currency, RealizedPnlHaltReason: tc.realized}
			reads := 0
			value, halt, _, err := pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
				reads++
				mark := tc.direct
				if base == "USD" {
					mark = tc.reverse
				}
				if mark == "" {
					return param.Price{}, false, nil
				}
				price, err := param.NewPriceFromString(mark)
				return price, true, err
			})
			if err != nil || value != tc.value || halt != tc.halt {
				t.Fatalf("unrealized = (%q, %q, %v), want (%q, %q, nil)", value, halt, err, tc.value, tc.halt)
			}
			if reads != tc.reads {
				t.Fatalf("quote reads = %d, want %d", reads, tc.reads)
			}
		})
	}
}

func TestUnrealizedReadAndInputErrors(t *testing.T) {
	row := domain.Balance{Account: "acc", Asset: "AAPL", Available: "1", Held: "0", AverageEntryPrice: "1", AccountCurrency: "USD"}
	failure := errors.New("closed quote service")
	value, halt, _, err := pnl.Unrealized(row, func(string, string) (param.Price, bool, error) { return param.Price{}, false, failure })
	if !errors.Is(err, failure) || value != "" || halt != "" {
		t.Fatalf("read failure = (%q, %q, %v), want error only", value, halt, err)
	}
	value, halt, _, err = pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
		if base == "AAPL" {
			return param.Price{}, false, nil
		}
		return param.Price{}, false, failure
	})
	if !errors.Is(err, failure) || value != "" || halt != "" {
		t.Fatalf("reverse read failure = (%q, %q, %v), want error only", value, halt, err)
	}
	for _, field := range []string{"available", "held", "average"} {
		invalid := row
		switch field {
		case "available":
			invalid.Available = "invalid"
		case "held":
			invalid.Held = "invalid"
		case "average":
			invalid.AverageEntryPrice = "invalid"
		}
		value, halt, _, err := pnl.Unrealized(invalid, func(string, string) (param.Price, bool, error) {
			p, e := param.NewPriceFromString("2")
			return p, true, e
		})
		if err == nil || value != "" || halt != "" {
			t.Fatalf("%s invalid input = (%q, %q, %v), want error only", field, value, halt, err)
		}
	}
}

func TestProceedsCostUnrealized(t *testing.T) {
	row := domain.Balance{Asset: "AAPL", Available: "-1", Held: "0", AverageEntryPrice: "2500", AccountCurrency: "USD"}
	if err := json.Unmarshal([]byte(`[{"currency":"EUR","amount":"0.05","costBasis":"2500"}]`), &row.ShortProceeds); err != nil {
		t.Fatal(err)
	}
	value, halt, _, err := pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
		price := "3000"
		if base == "EUR" {
			price = "60000"
		}
		p, e := param.NewPriceFromString(price)
		return p, true, e
	})
	// Own part -1 * (3000 - 2500) = -500; proceeds 0.05 * 60000 - 2500 = 500.
	if err != nil || halt != "" || value == "" || !numberIsZero(t, value) {
		t.Fatalf("value=%q halt=%q err=%v, want zero", value, halt, err)
	}
}

func TestProceedsCostUnrealizedPriority(t *testing.T) {
	const max = "79228162514264337593543950335"
	for _, tc := range []struct {
		name, asset, average, amount, cost, rate string
		realized, halt                           domain.PnlHaltReason
		value                                    string
	}{
		{name: "unknown", asset: "AAPL", average: "1", amount: "2", rate: "1", halt: domain.PnlHaltReasonMissingCostBasis},
		{name: "missing quote before unknown", asset: "AAPL", average: "1", amount: "2", halt: domain.PnlHaltReasonMissingFx},
		{name: "product before unknown", asset: "AAPL", average: "1", amount: "2", rate: max, halt: domain.PnlHaltReasonArithmeticOverflow},
		{name: "subtraction", asset: "AAPL", average: "1", amount: "1", cost: "-" + max, rate: "1", halt: domain.PnlHaltReasonArithmeticOverflow},
		{name: "account currency implicit average", asset: "USD", amount: "2", cost: "1", rate: "1", value: "1"},
		{name: "account currency explicit average", asset: "USD", average: "1", amount: "2", cost: "1", rate: "1", value: "1"},
		{name: "lost basis not counted", asset: "AAPL", amount: "2", realized: domain.PnlHaltReasonMissingCostBasis, halt: domain.PnlHaltReasonMissingCostBasis},
		{name: "other halt counted", asset: "AAPL", amount: "2", realized: domain.PnlHaltReasonMissingFx, halt: domain.PnlHaltReasonMissingFx},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := domain.Balance{Asset: tc.asset, Available: "-1", Held: "0", AccountCurrency: "USD", AverageEntryPrice: tc.average, RealizedPnlHaltReason: tc.realized}
			if err := json.Unmarshal([]byte(`[{"currency":"EUR","amount":"`+tc.amount+`","costBasis":"`+tc.cost+`"}]`), &row.ShortProceeds); err != nil {
				t.Fatal(err)
			}
			value, halt, _, err := pnl.Unrealized(row, func(base, quote string) (param.Price, bool, error) {
				rate := "1"
				if base == "EUR" {
					rate = tc.rate
				}
				if base == "USD" || rate == "" {
					return param.Price{}, false, nil
				}
				p, e := param.NewPriceFromString(rate)
				return p, true, e
			})
			if err != nil || halt != tc.halt || value != tc.value {
				t.Fatalf("value=%q halt=%q err=%v, want %q %q", value, halt, err, tc.value, tc.halt)
			}
		})
	}
}

func numberIsZero(t *testing.T, value string) bool {
	t.Helper()
	parsed, err := domain.ParseEngineDecimal(value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.IsZero()
}
