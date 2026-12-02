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

func ResolveSigningKeyID(ctx context.Context, q sqlQueryer, keyID string) (int64, error) {
	var id int64
	err := q.QueryRowContext(
		ctx, `SELECT id FROM signing_key WHERE key_id = ?`, keyID,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("signing key %q: %w", keyID, domain.ErrInvalid)
	}
	if err != nil {
		return 0, fmt.Errorf("store: resolve signing key %q: %w", keyID, err)
	}
	return id, nil
}
