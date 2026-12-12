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

package storetest

import (
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestValidateAdjustmentFixture(t *testing.T) {
	amount := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"}
	for _, test := range []struct {
		name string
		req  domain.AdjustmentRequest
		got  domain.AdjustmentOutcomeAccepted
	}{
		{"no value", domain.AdjustmentRequest{}, domain.AdjustmentOutcomeAccepted{}},
		{"second currency", domain.AdjustmentRequest{
			ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: *amount},
		}, domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
			{Currency: "USD", Delta: "1", Absolute: "1"},
			{Currency: "EUR", Delta: "2", Absolute: "2"},
		}}},
		{"proceeds missing currency", domain.AdjustmentRequest{
			ShortProceeds: &domain.ShortProceedsAdjustment{Amount: *amount},
		}, domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
			{Delta: "1", Absolute: "1"},
		}}},
		{"proceeds missing delta", domain.AdjustmentRequest{
			ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: *amount},
		}, domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
			{Currency: "USD", Absolute: "1"},
		}}},
		{"proceeds missing absolute", domain.AdjustmentRequest{
			ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: *amount},
		}, domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{
			{Currency: "USD", Delta: "1"},
		}}},
		{"balance missing delta", domain.AdjustmentRequest{Balance: amount}, domain.AdjustmentOutcomeAccepted{BalanceResult: "1"}},
		{"balance missing result", domain.AdjustmentRequest{AverageEntryPrice: "1"}, domain.AdjustmentOutcomeAccepted{BalanceDelta: "1"}},
		{"held missing delta", domain.AdjustmentRequest{Held: amount}, domain.AdjustmentOutcomeAccepted{HeldResult: "1"}},
		{"held missing result", domain.AdjustmentRequest{AverageEntryPrice: "1"}, domain.AdjustmentOutcomeAccepted{HeldDelta: "1"}},
		{"incoming missing delta", domain.AdjustmentRequest{Incoming: amount}, domain.AdjustmentOutcomeAccepted{IncomingResult: "1"}},
		{"incoming missing result", domain.AdjustmentRequest{AverageEntryPrice: "1"}, domain.AdjustmentOutcomeAccepted{IncomingDelta: "1"}},
		{"realized P&L missing delta", domain.AdjustmentRequest{RealizedPnl: "1"}, domain.AdjustmentOutcomeAccepted{RealizedPnlResult: "1"}},
		{"realized P&L missing result", domain.AdjustmentRequest{AverageEntryPrice: "1"}, domain.AdjustmentOutcomeAccepted{RealizedPnlDelta: "1"}},
	} {
		if err := ValidateAdjustmentFixture(test.req, test.got); err == nil || errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: want fixture error, got %v", test.name, err)
		}
	}
}

func TestAdjustmentRejectsMissingDelta(t *testing.T) {
	for name, out := range map[string]domain.AdjustmentOutcomeAccepted{
		"balance":      {BalanceResult: "1"},
		"held":         {HeldResult: "1"},
		"incoming":     {IncomingResult: "1"},
		"realized P&L": {RealizedPnlResult: "1"},
	} {
		if _, err := buildAdjustment("acc-1", "AAPL", out); err == nil {
			t.Errorf("%s: accepted result without delta", name)
		}
	}
}

func TestAdjustmentDeltas(t *testing.T) {
	cmd := Adjustment(t, "acc-1", "AAPL", domain.AdjustmentOutcomeAccepted{
		BalanceDelta: "-3", BalanceResult: "-2", HeldDelta: "-1", HeldResult: "1",
		IncomingDelta: "2", IncomingResult: "3", RealizedPnlDelta: "-7", RealizedPnlResult: "0",
	})
	got := cmd.Adjustment.Accepted
	if got.BalanceDelta != "-3" || got.HeldDelta != "-1" || got.IncomingDelta != "2" || got.RealizedPnlDelta != "-7" {
		t.Fatalf("changed ordinary deltas: %+v", got)
	}
}
