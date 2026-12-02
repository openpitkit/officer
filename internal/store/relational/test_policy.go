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
	"encoding/json"
	"errors"
	"fmt"
	"go.openpit.dev/officer/framework/domain"
	httpapi "go.openpit.dev/officer/framework/web/httpapi/dto"
	"io"
	"math"
	"strings"
)

func ExecutionPolicyConnection(ctx context.Context, q sqlQueryer, connection domain.ExternalID, providers func() (domain.ExecutionPolicyProviderLookup, error)) (int64, bool, error) {
	classifier, err := providers()
	if err != nil {
		return 0, false, err
	}
	var id int64
	var provider string
	if err := q.QueryRowContext(ctx, `SELECT id, provider FROM trading_connection WHERE external_id = ?`, connection.Bytes()).Scan(&id, &provider); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, fmt.Errorf("trading connection %s: %w", connection, domain.ErrNotFound)
		}
		return 0, false, fmt.Errorf("store: read test policy connection: %w", err)
	}
	class, err := domain.ProviderSupportsExecutionPolicy(classifier, provider)
	return id, class, err
}

func ReadTestExecutionPolicy(ctx context.Context, q sqlQueryer, id int64, connection domain.ExternalID) (domain.TestExecutionPolicyState, error) {
	var state domain.TestExecutionPolicyState
	var rules string
	if err := q.QueryRowContext(ctx, `SELECT revision, rules FROM trading_test_policy WHERE connection_id = ?`, id).Scan(&state.Revision, &rules); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return state, fmt.Errorf("store: test policy missing for connection %s", connection)
		}
		return state, fmt.Errorf("store: read test policy: %w", err)
	}
	decoded, err := DecodeStoredTestExecutionPolicy(state.Revision, rules)
	if err != nil {
		return domain.TestExecutionPolicyState{}, domain.Internal(err)
	}
	return decoded, nil
}

func DecodeStoredTestExecutionPolicy(revision uint64, rules string) (domain.TestExecutionPolicyState, error) {
	if revision == 0 || revision > math.MaxInt64 {
		return domain.TestExecutionPolicyState{}, fmt.Errorf("store: invalid test policy revision %d", revision)
	}
	policy, err := DecodeTestExecutionPolicy(rules)
	if err != nil {
		return domain.TestExecutionPolicyState{}, err
	}
	return domain.TestExecutionPolicyState{Revision: revision, Policy: policy}, nil
}

func DecodeTestExecutionPolicy(rules string) (domain.TestExecutionPolicy, error) {
	var raw json.RawMessage
	decoder := json.NewDecoder(strings.NewReader(rules))
	if err := decoder.Decode(&raw); err != nil {
		return domain.TestExecutionPolicy{}, fmt.Errorf("store: decode test policy: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return domain.TestExecutionPolicy{}, fmt.Errorf("store: trailing data in test policy")
	}
	var dto httpapi.TestExecutionPolicyDTO
	if err := json.Unmarshal([]byte(`{"rules":`+string(raw)+`}`), &dto); err != nil {
		return domain.TestExecutionPolicy{}, fmt.Errorf("store: decode test policy: %w", err)
	}
	policy, err := httpapi.FromTestExecutionPolicyDTO(dto)
	if err != nil {
		return domain.TestExecutionPolicy{}, fmt.Errorf("store: invalid test policy: %w", err)
	}
	return policy, nil
}
