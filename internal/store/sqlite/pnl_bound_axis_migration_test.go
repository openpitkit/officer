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
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	sqlitedriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// pnlBoundV1Fixture builds a database whose shared schema stops at 0001, so
// its P&L-bound table has the 0.1 shape without an axis, holding one global
// bound and one account group bound.
func pnlBoundV1Fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "officer.db")
	st := openSQLiteStoreForTest(t, path)
	applyReleasedSchema(t, st, 1)
	if _, err := st.currentDB().ExecContext(t.Context(), `
		INSERT INTO asset (code, title) VALUES ('USD', 'Dollar');
		INSERT INTO limit_spot_funds_pnl_bound (scope, currency_asset_id, lower_bound)
		VALUES ('global', (SELECT id FROM asset WHERE code = 'USD'), '-1000');
		INSERT INTO limit_spot_funds_pnl_bound (scope, currency_asset_id, upper_bound)
		VALUES ('account_group', (SELECT id FROM asset WHERE code = 'USD'), '500');
	`); err != nil {
		t.Fatalf("insert released P&L bounds: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func openRawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func pnlBoundAxes(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT scope, axis FROM limit_spot_funds_pnl_bound`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	axes := make(map[string]string)
	for rows.Next() {
		var scope, axis string
		if err := rows.Scan(&scope, &axis); err != nil {
			t.Fatal(err)
		}
		axes[scope] = axis
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return axes
}

func TestPnlBoundAxisMigrationKeepsV1BoundsRealized(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := pnlBoundV1Fixture(t)
	st := openSQLiteStoreForTest(t, path, WithPreMigrationCopy())
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	// The pre-migration copy is taken before 0002 runs, so it keeps the 0.1 table.
	copies, err := ListPreMigrationCopies(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(copies) != 1 {
		t.Fatalf("published copies = %d, want 1 before 0002", len(copies))
	}
	copyDB := openRawDB(t, filepath.Join(filepath.Dir(path), copies[0].Name))
	var copyAxisColumns int
	if err := copyDB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('limit_spot_funds_pnl_bound')
		WHERE name = 'axis'`).Scan(&copyAxisColumns); err != nil {
		t.Fatal(err)
	}
	if copyAxisColumns != 0 {
		t.Error("pre-migration copy already has the axis column")
	}

	db := openRawDB(t, path)
	want := map[string]string{"global": "realized", "account_group": "realized"}
	got := pnlBoundAxes(t, db)
	if len(got) != len(want) || got["global"] != want["global"] ||
		got["account_group"] != want["account_group"] {
		t.Fatalf("migrated axes = %v, want %v", got, want)
	}

	rs, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	limits, err := rs.ListSpotFundsPnlBoundsLimits(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range limits {
		if limit.Mode != domain.RuleModeReject {
			t.Errorf("migrated bound %+v mode = %q, want reject", limit, limit.Mode)
		}
		if limit.Axis != domain.SpotFundsPnlAxisRealized {
			t.Errorf("migrated bound %+v axis = %q, want realized", limit, limit.Axis)
		}
	}

	// The axis is part of the address: an unrealized bound sits beside the
	// realized one, a second realized bound at the same address does not.
	if _, err := db.Exec(`INSERT INTO limit_spot_funds_pnl_bound
		(axis, scope, currency_asset_id, lower_bound)
		VALUES ('unrealized', 'global', (SELECT id FROM asset WHERE code = 'USD'), '-50')`); err != nil {
		t.Fatalf("unrealized bound beside realized: %v", err)
	}
	var sqliteErr *sqlitedriver.Error
	if _, err := db.Exec(`INSERT INTO limit_spot_funds_pnl_bound
		(axis, scope, currency_asset_id, lower_bound)
		VALUES ('realized', 'global', (SELECT id FROM asset WHERE code = 'USD'), '-50')`); !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		t.Fatalf("got %v, want SQLITE_CONSTRAINT_UNIQUE", err)
	}
	if _, err := db.Exec(`INSERT INTO limit_spot_funds_pnl_bound
		(axis, scope, currency_asset_id, lower_bound)
		VALUES ('position', 'global', (SELECT id FROM asset WHERE code = 'USD'), '-50')`); !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
		t.Fatalf("got %v, want SQLITE_CONSTRAINT_CHECK", err)
	}
}
