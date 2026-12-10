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
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/migration"
	fwstore "go.openpit.dev/officer/framework/store"
	sqlitedriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func positionRow(maxPosition, maxShort string) domain.LimitPosition {
	return domain.LimitPosition{
		Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset,
		Account: "acc-1", Asset: "AAPL", MaxPosition: maxPosition, MaxShort: maxShort,
	}
}

// requirePositionRows compares every read path with want, in key order.
func requirePositionRows(t *testing.T, r fwstore.RealmStore, want ...domain.LimitPosition) {
	t.Helper()
	ctx := t.Context()
	listed, err := r.ListPositionLimits(ctx, "")
	if err != nil || !slices.Equal(listed, want) {
		t.Fatalf("listed %+v, %v; want %+v", listed, err, want)
	}
	kind := fwstore.PolicyKindPosition
	page, err := r.ListPolicyRows(ctx, fwstore.PolicyListFilter{Kind: &kind})
	if err != nil || page.Total != len(want) {
		t.Fatalf("policy rows %+v, %v; want %d", page, err, len(want))
	}
	rows := make([]domain.LimitPosition, 0, len(page.Rows))
	for _, row := range page.Rows {
		rows = append(rows, *row.Position)
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("policy rows %+v, want %+v", rows, want)
	}
	if exported := snapshotBackupData(t, ctx, r).PositionLimits; !slices.Equal(exported, want) {
		t.Fatalf("exported %+v, want %+v", exported, want)
	}
}

func TestPositionCeilingsStored(t *testing.T) {
	t.Parallel()
	ctx, r := seedLimitFixtures(t)
	db := r.(*realmStore).rawDB()
	for _, limit := range []domain.LimitPosition{
		positionRow("010.50", ""), positionRow("", "+07.0"), positionRow("0", "0"),
		positionRow("", "3"), positionRow("9", ""),
	} {
		if err := r.PutPositionLimit(ctx, limit); err != nil {
			t.Fatalf("put %+v: %v", limit, err)
		}
		requirePositionRows(t, r, limit)
		var maxPosition, maxShort sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT max_position, max_short FROM limit_position`).
			Scan(&maxPosition, &maxShort); err != nil {
			t.Fatal(err)
		}
		if maxPosition != (sql.NullString{String: limit.MaxPosition, Valid: limit.MaxPosition != ""}) ||
			maxShort != (sql.NullString{String: limit.MaxShort, Valid: limit.MaxShort != ""}) {
			t.Fatalf("columns %+v, %+v; want NULL for the unset ceilings of %+v", maxPosition, maxShort, limit)
		}
	}
}

func TestPositionCeilingsConstraints(t *testing.T) {
	t.Parallel()
	ctx, r := seedLimitFixtures(t)
	db := r.(*realmStore).rawDB()
	insert := func(maxPosition, maxShort any) error {
		_, err := db.ExecContext(ctx, `INSERT INTO limit_position (scope, account_id, asset_id, max_position, max_short)
			VALUES ('account_asset', (SELECT id FROM account WHERE code = 'acc-1'),
				(SELECT id FROM asset WHERE code = 'AAPL'), ?, ?)`, maxPosition, maxShort)
		return err
	}
	for _, tc := range []struct {
		name                  string
		maxPosition, maxShort any
	}{
		{"empty long", "", "1"}, {"empty short", "1", ""}, {"neither", nil, nil},
	} {
		var refused *sqlitedriver.Error
		if err := insert(tc.maxPosition, tc.maxShort); !errors.As(err, &refused) || refused.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
			t.Fatalf("%s: %v, want SQLITE_CONSTRAINT_CHECK", tc.name, err)
		}
	}
	if err := insert(nil, "0"); err != nil {
		t.Fatalf("short ceiling alone: %v", err)
	}
	requirePositionRows(t, r, positionRow("", "0"))
}

func TestPositionCeilingsCorrupt(t *testing.T) {
	t.Parallel()
	ctx, r := seedLimitFixtures(t)
	db := r.(*realmStore).rawDB()
	if err := r.PutPositionLimit(ctx, positionRow("10", "5")); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"max_position", "max_short"} {
		for _, text := range []string{"-1", "-0", "-0.00", "1e2", " 5", "ten"} {
			if _, err := db.ExecContext(ctx, `UPDATE limit_position SET `+column+` = ?`, text); err != nil {
				t.Fatal(err)
			}
			_, listErr := r.ListPositionLimits(ctx, "")
			_, rowsErr := r.ListPolicyRows(ctx, fwstore.PolicyListFilter{})
			_, exportErr := r.ExportBackup(ctx, backup.Scope{All: true})
			for path, err := range map[string]error{"list": listErr, "rows": rowsErr, "export": exportErr} {
				if err == nil || errors.Is(err, domain.ErrInvalid) ||
					!strings.Contains(err.Error(), "position limit acc-1:AAPL is corrupt: "+column) {
					t.Errorf("%s of %s %q: %v, want an internal error naming the column", path, column, text, err)
				}
			}
		}
		if _, err := db.ExecContext(ctx, `UPDATE limit_position SET `+column+` = '5'`); err != nil {
			t.Fatal(err)
		}
	}
	requirePositionRows(t, r, positionRow("5", "5"))
}

func TestMigratePositionCeilingsFromVersion3(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSQLiteStoreForTest(t, filepath.Join(t.TempDir(), "ceilings.db"))
	source, config := st.sharedMigrationSet()
	migrations, err := source.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	db := st.currentDB()
	if err := migration.Apply(ctx, db, migrationList(migrations[:3]), config, st.dialect); err != nil {
		t.Fatalf("apply the released schema: %v", err)
	}
	source, config = applicationMigrationSet()
	if err := migration.Apply(ctx, db, source, config, st.dialect); err != nil {
		t.Fatalf("apply the application schema: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO asset (id, code) VALUES (11, 'AAPL'), (12, 'USD');
		INSERT INTO account (id, code) VALUES (21, 'acc-1'), (22, 'acc-2');
		INSERT INTO limit_position (id, scope, account_id, asset_id, max_position, mode) VALUES
			(7, 'account_asset', 21, 11, '+010.50', 'reject'),
			(9, 'account_asset', 21, 11, '0', 'review_with_hold'),
			(12, 'account_asset', 22, 12, '3.000', 'reject')`); err != nil {
		t.Fatalf("insert released rows: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	review, other := positionRow("0", ""), positionRow("3.000", "")
	review.Mode = domain.RuleModeReviewWithHold
	other.Account, other.Asset = "acc-2", "USD"
	requirePositionRows(t, r, positionRow("+010.50", ""), review, other)
	var ids, names string
	var leftovers int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT group_concat(id) FROM (SELECT id FROM limit_position WHERE max_short IS NULL ORDER BY id)),
		(SELECT group_concat(name) FROM (SELECT name FROM pragma_index_list('limit_position') ORDER BY name)),
		(SELECT COUNT(*) FROM sqlite_master WHERE sql LIKE '%limit_position_v3%')`).
		Scan(&ids, &names, &leftovers); err != nil {
		t.Fatal(err)
	}
	if ids != "7,9,12" || names != "idx_limit_position_account,idx_limit_position_asset,uq_limit_position" || leftovers != 0 {
		t.Fatalf("ids %q, indexes %q, %d references to the old table", ids, names, leftovers)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO limit_position (scope, account_id, asset_id, max_short)
		VALUES ('account_asset', 21, 11, '1')`)
	var refused *sqlitedriver.Error
	if !errors.As(err, &refused) || refused.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		t.Fatalf("second row at one key: %v, want SQLITE_CONSTRAINT_UNIQUE", err)
	}
	if err := r.DeleteAccount(ctx, "acc-2", true); err != nil {
		t.Fatal(err)
	}
	requirePositionRows(t, r, positionRow("+010.50", ""), review)
}

func TestRestorePositionCeilings(t *testing.T) {
	t.Parallel()
	ctx, seeded := seedLimitFixtures(t)
	r := seeded.(*realmStore)
	if _, err := r.CreateAccount(ctx, domain.Account{Code: "acc-2"}); err != nil {
		t.Fatal(err)
	}
	other := positionRow("", "4")
	other.Account = "acc-2"
	if err := r.PutPositionLimit(ctx, other); err != nil {
		t.Fatal(err)
	}
	archive, err := r.ExportBackup(ctx, backup.Scope{All: true})
	if err != nil {
		t.Fatal(err)
	}
	scope := backup.Scope{
		Sections: []backup.Section{backup.SectionRiskLimits},
		Accounts: backup.EntitySelector{Accounts: []string{"acc-1"}},
	}
	// The empty row stands for an absent barrier.
	forms := []domain.LimitPosition{{}, positionRow("5", ""), positionRow("", "5"), positionRow("6", "5")}
	for _, mode := range []backup.RestoreMode{backup.RestoreModeInsertMissing, backup.RestoreModeOverwrite, backup.RestoreModeReplaceAll} {
		for _, stored := range forms {
			for _, incoming := range []domain.LimitPosition{{}, positionRow("7", ""), positionRow("", "7"), positionRow("8", "7")} {
				if _, err := r.rawDB().ExecContext(ctx, `DELETE FROM limit_position
					WHERE account_id = (SELECT id FROM account WHERE code = 'acc-1')`); err != nil {
					t.Fatal(err)
				}
				archive.Data.PositionLimits = nil
				if stored.Mode != "" {
					if err := r.PutPositionLimit(ctx, stored); err != nil {
						t.Fatal(err)
					}
				}
				// The unselected account's archived barrier must not travel.
				foreign := other
				foreign.MaxShort = "9"
				archive.Data.PositionLimits = append(archive.Data.PositionLimits, foreign)
				if incoming.Mode != "" {
					archive.Data.PositionLimits = append(archive.Data.PositionLimits, incoming)
				}
				want := stored
				switch {
				case mode == backup.RestoreModeReplaceAll, incoming.Mode != "" && (mode == backup.RestoreModeOverwrite || stored.Mode == ""):
					want = incoming
				}
				if _, err := r.RestoreBackup(ctx, archive, backup.RestoreOptions{Scope: scope, Mode: mode}); err != nil {
					t.Fatalf("%s %+v over %+v: %v", mode, incoming, stored, err)
				}
				if want.Mode == "" {
					requirePositionRows(t, r, other)
				} else {
					requirePositionRows(t, r, want, other)
				}
			}
		}
	}
}

func TestRestorePositionCeilingsRefused(t *testing.T) {
	t.Parallel()
	ctx, seeded := seedLimitFixtures(t)
	r := seeded.(*realmStore)
	if err := r.PutPositionLimit(ctx, positionRow("10", "5")); err != nil {
		t.Fatal(err)
	}
	opts := backup.RestoreOptions{
		Scope: backup.Scope{Sections: []backup.Section{backup.SectionRiskLimits}}, Mode: backup.RestoreModeReplaceAll,
	}
	archive, err := r.ExportBackup(ctx, opts.Scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		limit  domain.LimitPosition
		detail string
	}{
		{positionRow("", ""), "requires at least max_position or max_short"},
		{positionRow("10", "-0"), "max_short must be non-negative"},
		{positionRow("10", "1e2"), "max_short: "},
		{positionRow("-1", "5"), "max_position must be non-negative"},
		{positionRow("ten", "5"), "max_position: "},
	} {
		// The first incoming row is written before the refused one.
		first := positionRow("1", "1")
		first.Asset = "USD"
		archive.Data.PositionLimits = []domain.LimitPosition{first, tc.limit}
		refuseRestore(t, r, archive, opts, true, tc.detail)
	}
	requirePositionRows(t, r, positionRow("10", "5"))
}
