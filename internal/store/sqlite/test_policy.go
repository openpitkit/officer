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

package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"go.openpit.dev/officer/framework/domain"
	httpapi "go.openpit.dev/officer/framework/web/httpapi/dto"
	"go.openpit.dev/officer/internal/store/relational"
)

func (r *realmStore) GetTestExecutionPolicy(ctx context.Context, connection domain.ExternalID) (result domain.TestExecutionPolicyState, resultErr error) {
	tx, err := r.beginReadTx(ctx, "test policy")
	if err != nil {
		return domain.TestExecutionPolicyState{}, err
	}
	defer rollbackTransaction(ctx, &resultErr, tx)
	id, class, err := r.executionPolicyConnection(ctx, tx, connection)
	if err != nil {
		return domain.TestExecutionPolicyState{}, err
	}
	if !class {
		return domain.TestExecutionPolicyState{}, fmt.Errorf("trading connection %s: %w", connection, domain.ErrExecutionPolicyUnsupported)
	}
	state, err := relational.ReadTestExecutionPolicy(ctx, tx, id, connection)
	if err != nil {
		return domain.TestExecutionPolicyState{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.TestExecutionPolicyState{}, fmt.Errorf("store: finish test policy read: %w", err)
	}
	return state, nil
}

func (r *realmStore) ReplaceTestExecutionPolicy(
	ctx context.Context, connection domain.ExternalID, policy domain.TestExecutionPolicy,
) (oldState, newState domain.TestExecutionPolicyState, err error) {
	db, err := r.db()
	if err != nil {
		return oldState, newState, err
	}
	tx, err := beginTx(ctx, db, nil)
	if err != nil {
		return oldState, newState, fmt.Errorf("store: begin test policy write: %w", err)
	}
	defer rollbackTransaction(ctx, &err, tx)
	id, class, err := r.executionPolicyConnection(ctx, tx, connection)
	if err != nil {
		return oldState, newState, err
	}
	if !class {
		return oldState, newState, fmt.Errorf("trading connection %s: %w", connection, domain.ErrExecutionPolicyUnsupported)
	}
	if err := domain.ValidateTestExecutionPolicy(policy); err != nil {
		return oldState, newState, err
	}
	oldState, err = relational.ReadTestExecutionPolicy(ctx, tx, id, connection)
	if err != nil {
		return oldState, newState, err
	}
	if oldState.Revision == math.MaxInt64 {
		return oldState, newState, fmt.Errorf("store: test policy revision overflow for connection %s: %w", connection, domain.ErrConflict)
	}
	dto := httpapi.ToTestExecutionPolicyStateDTO(connection, domain.TestExecutionPolicyState{Policy: policy})
	rules, err := json.Marshal(dto.Rules)
	if err != nil {
		return oldState, newState, fmt.Errorf("store: encode test policy: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE trading_test_policy SET revision = ?, rules = ? WHERE connection_id = ?`,
		oldState.Revision+1, string(rules), id,
	); err != nil {
		return oldState, newState, fmt.Errorf("store: replace test policy: %w", err)
	}
	newState, err = relational.ReadTestExecutionPolicy(ctx, tx, id, connection)
	if err != nil {
		return oldState, newState, err
	}
	if err := tx.Commit(); err != nil {
		return oldState, newState, fmt.Errorf("store: commit test policy write: %w", err)
	}
	return oldState, newState, nil
}

func (r *realmStore) executionPolicyConnection(ctx context.Context, q sqlQueryer, connection domain.ExternalID) (int64, bool, error) {
	return relational.ExecutionPolicyConnection(ctx, q, connection, r.store.executionPolicyProviders)
}
