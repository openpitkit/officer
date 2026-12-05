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
	"context"
	"database/sql"
	"errors"
	"fmt"
	"go.openpit.dev/officer/framework/domain"
)

// ResolveInstanceID resolves an instance external id to its surrogate id. A
// missing instance is reported as domain.ErrNotFound.
func ResolveInstanceID(
	ctx context.Context, q sqlQueryer, id domain.ExternalID,
) (int64, error) {
	var sid int64
	err := q.QueryRowContext(
		ctx,
		`SELECT id FROM market_data_instance WHERE external_id = ?`,
		id.Bytes(),
	).Scan(&sid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("market data instance %q: %w", id.String(), domain.ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("store: resolve instance %q: %w", id.String(), err)
	}
	return sid, nil
}
