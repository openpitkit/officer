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

package relational

import (
	"encoding/json"
	"fmt"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/adjustoutcome"
)

// AdjustmentStatus returns the status string for a record whose outcome is
// determined by whether Accepted or Rejected is set.
func AdjustmentStatus(rec domain.AccountAdjustmentRecord) domain.AdjustmentStatus {
	if rec.Rejected != nil {
		return domain.AdjustmentStatusRejected
	}
	return domain.AdjustmentStatusAccepted
}

// AdjustmentTypeID validates the producer-stated type of an adjustment record
// and resolves its dictionary id. A record without a known type is refused.
func AdjustmentTypeID(
	dictionaries dictionaryID, t domain.AdjustmentType,
) (int64, error) {
	if err := domain.ValidateAdjustmentType(t); err != nil {
		return 0, err
	}
	id, err := dictionaries.id(adjustmentTypeTable, "adjustment type", string(t))
	return id, domain.Internal(err)
}

// AdjustmentOutcomeEnvelope is the JSON envelope written to the outcome column.
// Exactly one of Accepted and Rejected is non-nil; this shape is the opaque
// contract between AppendAdjustment and the ListAdjustments read-back path.
type AdjustmentOutcomeEnvelope struct {
	Accepted *domain.AdjustmentOutcomeAccepted `json:"accepted,omitempty"`
	Rejected *domain.AdjustmentOutcomeRejected `json:"rejected,omitempty"`
}

func validateAdjustmentProceeds(rec domain.AccountAdjustmentRecord) error {
	if rec.HasProceedsFields() {
		if err := rec.Request.ValidateProceeds(); err != nil {
			return err
		}
		changes, err := rec.BalanceChanges()
		if err != nil {
			return err
		}
		if err := domain.ValidateProceedsChanges(changes); err != nil {
			return err
		}
		if rec.Accepted != nil {
			if err := adjustoutcome.ValidateProceeds(rec.Request, *rec.Accepted); err != nil {
				return fmt.Errorf("adjustment history: %w: %w", err, domain.ErrInvalid)
			}
		}
	}
	return nil
}

// MarshalAdjustmentOutcome marshals the outcome fields into the opaque JSON
// envelope that is stored in the outcome column.
func MarshalAdjustmentOutcome(rec domain.AccountAdjustmentRecord) ([]byte, error) {
	if err := validateAdjustmentProceeds(rec); err != nil {
		return nil, err
	}
	env := AdjustmentOutcomeEnvelope{
		Accepted: rec.Accepted,
		Rejected: rec.Rejected,
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("store: marshal adjustment outcome: %w", err)
	}
	return b, nil
}
