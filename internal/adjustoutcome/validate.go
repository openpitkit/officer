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

// Package adjustoutcome checks the engine's accepted adjustment results.
package adjustoutcome

import (
	"fmt"

	"go.openpit.dev/officer/framework/domain"
)

// Validate checks which fields an accepted request may report.
// An absent average is always allowed.
// Only Balance, Held, AverageEntryPrice or numeric RealizedPnl can yield an
// average. A halt clears it even when the request sets a price.
func Validate(req domain.AdjustmentRequest, got domain.AdjustmentOutcomeAccepted) error {
	switch {
	case (req.Balance != nil) != (got.BalanceResult != ""):
		return fmt.Errorf("balance outcome presence mismatch")
	case (req.Held != nil) != (got.HeldResult != ""):
		return fmt.Errorf("held outcome presence mismatch")
	case (req.Incoming != nil) != (got.IncomingResult != ""):
		return fmt.Errorf("incoming outcome presence mismatch")
	case req.RealizedPnlHaltReason != got.RealizedPnlHaltReason ||
		(req.RealizedPnl != "" && req.RealizedPnlHaltReason == "") != (got.RealizedPnlResult != ""):
		return fmt.Errorf("realized P&L outcome mismatch")
	case got.AverageEntryPrice != "" && (req.RealizedPnlHaltReason != "" || !req.ReportsAverage()):
		return fmt.Errorf("unexpected average entry price outcome")
	}
	return ValidateProceeds(req, got)
}

// ValidateProceeds checks the reported currencies against the request.
// A request naming proceeds always reports its currency, even at zero delta.
func ValidateProceeds(req domain.AdjustmentRequest, got domain.AdjustmentOutcomeAccepted) error {
	switch {
	case req.ShortProceeds != nil && len(got.ShortProceeds) == 0:
		return fmt.Errorf("missing short proceeds outcome")
	case len(got.ShortProceeds) > 1:
		return fmt.Errorf("multiple short proceeds outcomes")
	case len(got.ShortProceeds) != 0 && req.ShortProceeds == nil:
		return fmt.Errorf("unrequested short proceeds outcome")
	case len(got.ShortProceeds) != 0 && req.ShortProceeds.Currency != got.ShortProceeds[0].Currency:
		return fmt.Errorf("short proceeds currency %q, want %q", got.ShortProceeds[0].Currency, req.ShortProceeds.Currency)
	}
	for _, change := range got.ShortProceeds {
		if err := domain.ValidateAsset(change.Currency); err != nil {
			return fmt.Errorf("short proceeds currency: %w", err)
		}
	}
	return nil
}
