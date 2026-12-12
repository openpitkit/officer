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

package adjustoutcome

import (
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestValidate(t *testing.T) {
	amount := &domain.AdjustmentAmount{Mode: domain.AdjustmentModeAbsolute, Value: "1"}
	for _, test := range []struct {
		name string
		req  domain.AdjustmentRequest
		got  domain.AdjustmentOutcomeAccepted
	}{
		{"balance", domain.AdjustmentRequest{Balance: amount}, domain.AdjustmentOutcomeAccepted{}},
		{"held", domain.AdjustmentRequest{Held: amount}, domain.AdjustmentOutcomeAccepted{}},
		{"incoming", domain.AdjustmentRequest{Incoming: amount}, domain.AdjustmentOutcomeAccepted{}},
		{"realized P&L", domain.AdjustmentRequest{RealizedPnl: "1"}, domain.AdjustmentOutcomeAccepted{}},
		{"halt", domain.AdjustmentRequest{RealizedPnlHaltReason: domain.PnlHaltReasonMissingFx}, domain.AdjustmentOutcomeAccepted{}},
		{"average", domain.AdjustmentRequest{Incoming: amount}, domain.AdjustmentOutcomeAccepted{
			IncomingResult: "1", IncomingDelta: "1", AverageEntryPrice: "1",
		}},
		{"unrequested proceeds", domain.AdjustmentRequest{AverageEntryPrice: "1"}, domain.AdjustmentOutcomeAccepted{
			ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "USD", Delta: "1", Absolute: "1"}},
		}},
		{"currency", domain.AdjustmentRequest{ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "USD", Amount: *amount}},
			domain.AdjustmentOutcomeAccepted{ShortProceeds: []domain.ShortProceedsOutcome{{Currency: "EUR", Delta: "1", Absolute: "1"}}}},
	} {
		if err := Validate(test.req, test.got); err == nil || errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: want adapter error, got %v", test.name, err)
		}
	}
}

func TestProceedsCostRequiresMovement(t *testing.T) {
	req := domain.AdjustmentRequest{ShortProceeds: &domain.ShortProceedsAdjustment{Currency: "EUR", Amount: domain.AdjustmentAmount{Mode: domain.AdjustmentModeDelta, Value: "0"}}}
	if err := ValidateProceeds(req, domain.AdjustmentOutcomeAccepted{}); err == nil {
		t.Fatal("accepted missing proceeds movement")
	}
}
