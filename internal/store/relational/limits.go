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
	"fmt"
	"go.openpit.dev/officer/framework/domain"
)

type limitKeyIDs struct {
	Account, Asset, Group sql.NullInt64
}

type LimitKeyPredicate struct {
	Table, Where, Noun, Subject string
	Args                        []any
}

type LimitKeyShape uint8

const (
	limitKeyShapeInvalid LimitKeyShape = iota
	limitKeyShapeAsset
	limitKeyShapePnlAxis
)

type limitTable struct {
	name, noun string
	keyShape   LimitKeyShape
}

func LimitTableForPolicy(policy string) (limitTable, error) {
	switch policy {
	case domain.PolicyRateLimit:
		return limitTable{name: "limit_rate", noun: "rate limit", keyShape: limitKeyShapeAsset}, nil
	case domain.PolicyOrderSizeLimit:
		return limitTable{name: "limit_order_size", noun: "order size limit", keyShape: limitKeyShapeAsset}, nil
	case domain.PolicyPositionLimit:
		return limitTable{name: "limit_position", noun: "position limit", keyShape: limitKeyShapeAsset}, nil
	case domain.PolicySpotFundsPnlBoundsKillSwitch,
		domain.PolicySpotFundsUnrealizedPnlBoundsKillSwitch,
		domain.PolicySpotFundsTotalPnlBoundsKillSwitch:
		return limitTable{name: "limit_spot_funds_pnl_bound", noun: "spot funds pnl bounds limit", keyShape: limitKeyShapePnlAxis}, nil
	}
	return limitTable{}, fmt.Errorf("store: policy %q has no limit barrier table", policy)
}

// LimitKeyWhere chooses the barrier table and its complete key predicate.
// The zero key or a key of a policy with no barrier table yields an internal
// error.
func LimitKeyWhere(key domain.LimitKey, ids limitKeyIDs) (LimitKeyPredicate, error) {
	table, err := LimitTableForPolicy(key.Policy())
	if err != nil {
		return LimitKeyPredicate{}, err
	}
	pnlAxis, err := table.pnlAxisKeyed()
	if err != nil {
		return LimitKeyPredicate{}, err
	}
	predicate := LimitKeyPredicate{
		Table: table.name, Noun: table.noun, Subject: string(key.Scope()),
	}
	if pnlAxis {
		axis, ok := domain.SpotFundsPnlAxisOf(key.Policy())
		if !ok {
			return LimitKeyPredicate{}, fmt.Errorf("store: policy %q has no spot funds pnl axis", key.Policy())
		}
		predicate.Where = `axis = ? AND scope = ? AND account_id IS NOT DISTINCT FROM ? AND account_group_id IS NOT DISTINCT FROM ? AND mode = ?`
		predicate.Args = []any{axis, key.Scope(), ids.Account, ids.Group, key.Mode()}
		return predicate, nil
	}
	predicate.Where = `scope = ? AND account_id IS NOT DISTINCT FROM ? AND asset_id IS NOT DISTINCT FROM ? AND mode = ?`
	predicate.Args = []any{key.Scope(), ids.Account, ids.Asset, key.Mode()}
	if key.Policy() == domain.PolicyPositionLimit {
		predicate.Subject = key.Account().String() + ":" + key.Asset()
	}
	return predicate, nil
}

func (table limitTable) pnlAxisKeyed() (bool, error) {
	switch table.keyShape {
	case limitKeyShapeAsset:
		return false, nil
	case limitKeyShapePnlAxis:
		return true, nil
	default:
		return false, fmt.Errorf("store: table %q has invalid limit key shape %d", table.name, table.keyShape)
	}
}

// ResolveLimitKeyIDs resolves the key's non-empty codes to nullable surrogate
// ids. A non-empty unknown code wraps domain.ErrInvalid.
func ResolveLimitKeyIDs(
	ctx context.Context, q sqlQueryer, key domain.LimitKey,
) (limitKeyIDs, error) {
	accountID, groupID, err := ResolveSubjectIDs(ctx, q, key.Account(), key.AccountGroup())
	if err != nil {
		return limitKeyIDs{}, err
	}
	ids := limitKeyIDs{Account: accountID, Group: groupID}
	if key.Asset() != "" {
		id, err := ResolveAssetID(ctx, q, key.Asset())
		if err != nil {
			return limitKeyIDs{}, err
		}
		ids.Asset = sql.NullInt64{Int64: id, Valid: true}
	}
	return ids, nil
}

func ResolveSubjectIDs(
	ctx context.Context,
	q sqlQueryer,
	account domain.AccountID,
	accountGroup string,
) (sql.NullInt64, sql.NullInt64, error) {
	var accountID, groupID sql.NullInt64
	if account != "" {
		id, err := ResolveAccountID(ctx, q, account)
		if err != nil {
			return sql.NullInt64{}, sql.NullInt64{}, err
		}
		accountID = sql.NullInt64{Int64: id, Valid: true}
	}
	if accountGroup != "" {
		id, err := ResolveGroupID(ctx, q, accountGroup)
		if err != nil {
			return sql.NullInt64{}, sql.NullInt64{}, err
		}
		groupID = sql.NullInt64{Int64: id, Valid: true}
	}
	return accountID, groupID, nil
}
