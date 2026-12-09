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

package domain

import (
	"encoding/json"
	"time"
)

// SettingKeyDuplicateOrders holds the realm's duplicate order limit.
const SettingKeyDuplicateOrders = "duplicate_orders"

// RejectCodeDuplicateOrder identifies an order rejected by the realm limit.
const RejectCodeDuplicateOrder = "duplicate_order"

// DuplicateOrderLimit rejects attempts with at least Threshold-1 matches
// in the preceding WindowMS milliseconds.
// The zero value means the check is off.
type DuplicateOrderLimit struct {
	Enabled   bool  `json:"enabled"`
	Threshold int   `json:"threshold,omitempty"`
	WindowMS  int64 `json:"windowMs,omitempty"`
}

// Validate checks a complete replacement, including an explicit disable.
func (l DuplicateOrderLimit) Validate() error {
	if !l.Enabled {
		if l.Threshold != 0 || l.WindowMS != 0 {
			return NewValidationError("/enabled", "conflict", "disabled duplicate order limit cannot specify a threshold or window")
		}
		return nil
	}
	if l.Threshold < 2 || l.Threshold > 2147483647 {
		return NewValidationError("/threshold", "range", "threshold must be between 2 and 2147483647")
	}
	if l.WindowMS < 1 || l.WindowMS > int64((1<<63-1)/time.Millisecond) {
		return NewValidationError("/windowMs", "range", "windowMs must be a positive duration in milliseconds")
	}
	return nil
}

// StoredDuplicateOrderLimit reads the canonical setting. A missing row is
// the only implicit off state. A malformed row is a storage error.
func StoredDuplicateOrderLimit(raw string, exists bool) (DuplicateOrderLimit, error) {
	var limit DuplicateOrderLimit
	if !exists {
		return limit, nil
	}
	if err := json.Unmarshal([]byte(raw), &limit); err != nil {
		return DuplicateOrderLimit{}, Internal(err)
	}
	if err := limit.Validate(); err != nil {
		return DuplicateOrderLimit{}, Internal(err)
	}
	canonical, err := json.Marshal(limit)
	if err != nil {
		return DuplicateOrderLimit{}, err
	}
	if string(canonical) != raw {
		return DuplicateOrderLimit{}, Internal(NewValidationError("/duplicateOrders", "format", "invalid stored duplicate order limit"))
	}
	return limit, nil
}
