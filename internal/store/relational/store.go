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
	"go.openpit.dev/officer/framework/store/schema"
	"time"
)

// storedTimeLayout is the fixed-width form of every stored timestamp: UTC with
// nine fractional digits, so the text order of a timestamp column is
// chronological. time.RFC3339Nano trims trailing zeros, which puts
// 10:00:00.12345Z after 10:00:00.123456Z in text. The parse sites keep
// time.RFC3339Nano, which accepts this width.
const storedTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// TimeString formats t for a stored timestamp column or a comparison against one.
func TimeString(t time.Time) string {
	return t.UTC().Format(storedTimeLayout)
}

// ParseStoredTime parses the text of a stored timestamp column, naming the
// column in the error.
func ParseStoredTime(column, text string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: parse %s %q: %w", column, text, err)
	}
	return parsed, nil
}

// sqlScanner is the scan surface shared by *sql.Row and *sql.Rows.
type sqlScanner interface {
	Scan(...any) error
}

// ResolveAssetID resolves an asset code to its surrogate id for an insert or a
// query. An unknown code is reported as an error wrapping domain.ErrInvalid so a
// dangling dictionary reference never silently inserts a bad foreign key.
func ResolveAssetID(ctx context.Context, q sqlQueryer, code string) (int64, error) {
	return resolveDictID(ctx, q, "asset", "asset", code)
}

// ResolveAccountID resolves an account code to its surrogate id.
func ResolveAccountID(ctx context.Context, q sqlQueryer, code domain.AccountID) (int64, error) {
	return resolveDictID(ctx, q, "account", "account", code.String())
}

// ResolveGroupID resolves a group code to its surrogate id.
func ResolveGroupID(ctx context.Context, q sqlQueryer, code string) (int64, error) {
	return resolveDictID(ctx, q, "account_group", "group", code)
}

// ResolveAssetClassID resolves an asset-class code to its surrogate id.
func ResolveAssetClassID(ctx context.Context, q sqlQueryer, code string) (int64, error) {
	return resolveDictID(ctx, q, "asset_class", "asset class", code)
}

// resolvePrincipalID resolves a principal code to its surrogate id.
func resolvePrincipalID(ctx context.Context, q sqlQueryer, code string) (int64, error) {
	return resolveDictID(ctx, q, "principal", "principal", code)
}

// resolveDictID resolves a dictionary code in table to its surrogate id. The
// label names the dictionary in the error. An unknown code wraps
// domain.ErrInvalid; the table names are internal constants, never user input.
func resolveDictID(
	ctx context.Context, q sqlQueryer, table, label, code string,
) (int64, error) {
	var id int64
	err := q.QueryRowContext(
		ctx, `SELECT id FROM `+table+` WHERE code = ?`, code,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("unknown %s %q: %w", label, code, domain.ErrInvalid)
	}
	if err != nil {
		return 0, fmt.Errorf("store: resolve %s %q: %w", label, code, err)
	}
	return id, nil
}

const (
	sourceKindTable             = schema.SourceKindTable
	orderEventTypeTable         = schema.OrderEventTypeTable
	orderSideTable              = schema.OrderSideTable
	orderAmountKindTable        = schema.OrderAmountKindTable
	orderStatusTable            = schema.OrderStatusTable
	adjustmentStatusTable       = schema.AdjustmentStatusTable
	adjustmentTypeTable         = schema.AdjustmentTypeTable
	auditActionTable            = schema.AuditActionTable
	attestationAlgTable         = schema.AttestationAlgTable
	attestationRequestTypeTable = schema.AttestationRequestTypeTable
	attestationModeTable        = schema.AttestationModeTable
)

// RequireSource rejects an empty source with an error wrapping domain.ErrInvalid
// that names the record kind. Every stored record names the channel it came
// from; the store never attributes a record to the system on the caller's
// behalf.
func RequireSource(kind string, source domain.Source) error {
	if source == "" {
		return fmt.Errorf("%s source is required: %w", kind, domain.ErrInvalid)
	}
	return nil
}

// RequireAt rejects a zero record time with an error that names the record
// kind. Restore is the write path where the caller supplies the row time; the
// store never substitutes its own clock for a missing one.
func RequireAt(kind string, at time.Time) error {
	if at.IsZero() {
		return fmt.Errorf("%s time is required: %w", kind, domain.ErrInvalid)
	}
	return nil
}

// requireProvenance is requireSource and requireAt for a restored row.
func requireProvenance(kind string, source domain.Source, at time.Time) error {
	if err := RequireSource(kind, source); err != nil {
		return err
	}
	return RequireAt(kind, at)
}

// ResolveOptionalPrincipalID resolves an optional principal code: an empty code
// yields a NULL foreign key (sql.NullInt64{Valid:false}); a non-empty unknown
// code wraps domain.ErrInvalid.
func ResolveOptionalPrincipalID(
	ctx context.Context, q sqlQueryer, code string,
) (sql.NullInt64, error) {
	if code == "" {
		return sql.NullInt64{}, nil
	}
	id, err := resolvePrincipalID(ctx, q, code)
	if err != nil {
		return sql.NullInt64{}, err
	}
	return sql.NullInt64{Int64: id, Valid: true}, nil
}
