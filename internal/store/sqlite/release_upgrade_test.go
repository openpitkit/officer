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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/migration"
)

// applyReleasedSchema gives the empty database of st the tables of the release
// that shipped the shared migration version: that schema and the application's.
func applyReleasedSchema(t *testing.T, st *sqliteStore, version int) {
	t.Helper()
	ctx, db := t.Context(), st.currentDB()
	source, config := st.sharedMigrationSet()
	migrations, err := source.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if err := migration.Apply(ctx, db, migrationList(migrations[:version]), config, st.dialect); err != nil {
		t.Fatalf("apply the shared schema through version %d: %v", version, err)
	}
	source, config = applicationMigrationSet()
	if err := migration.Apply(ctx, db, source, config, st.dialect); err != nil {
		t.Fatalf("apply the application schema: %v", err)
	}
}

// TestReleaseUpgradesKeepStoredData carries one database through every
// migration. testdata/release_upgrade/<migration> holds the rows a release with
// that migration could store, at least one per table, and every later migration
// must leave their columns as they were. A migration that drops or converts
// released data on purpose needs its expected result stated here.
func TestReleaseUpgradesKeepStoredData(t *testing.T) {
	t.Parallel()
	for name, migrationSet := range map[string]func(*sqliteStore) (migration.MigrationSource, migration.Config){
		"shared": (*sqliteStore).sharedMigrationSet,
		"application": func(*sqliteStore) (migration.MigrationSource, migration.Config) {
			return applicationMigrationSet()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			st := openSQLiteStoreForTest(t, filepath.Join(t.TempDir(), "upgrade.db"))
			db := st.currentDB()
			source, config := migrationSet(st)
			migrations, err := source.Migrations()
			if err != nil {
				t.Fatal(err)
			}
			var stored map[string][]string
			for i, next := range migrations {
				if err := migration.Apply(ctx, db, migrationList(migrations[:i+1]), config, st.dialect); err != nil {
					t.Fatalf("upgrade to %s: %v", next.Name, err)
				}
				for query, want := range stored {
					if name == "shared" && next.Name == "0004_officer_05.sql" && strings.Contains(query, `FROM "trading_connection"`) {
						// 0004 changes only the provider of rows matching the conversion rule.
						for j, row := range want {
							want[j] = strings.Replace(row, "X'C2','test'", "X'C2','execution'", 1)
						}
					}
					if got := queryText(t, db, query); !slices.Equal(got, want) {
						t.Errorf("%s changed released rows\nquery: %s\ngot:  %q\nwant: %q",
							next.Name, query, got, want)
					}
				}
				if broken := queryText(t, db, `SELECT "table" || ' -> ' || parent
					FROM pragma_foreign_key_check`); len(broken) != 0 {
					t.Errorf("%s broke foreign keys: %q", next.Name, broken)
				}
				if i == len(migrations)-1 {
					break
				}
				seedReleasedRows(t, ctx, db, next.Name)
				stored = storedRows(t, db, next.Name)
			}
		})
	}
}

func seedReleasedRows(t *testing.T, ctx context.Context, db *sql.DB, name string) {
	t.Helper()
	rows, err := os.ReadFile(filepath.Join("testdata", "release_upgrade", name))
	if err != nil {
		t.Fatalf("rows stored by the release with %s: %v", name, err)
	}
	if _, err := db.ExecContext(ctx, string(rows)); err != nil {
		t.Fatalf("store the rows of %s: %v", name, err)
	}
}

// storedRows returns every table's rows, keyed by the query reading them
// through the columns the table has now.
func storedRows(t *testing.T, db *sql.DB, name string) map[string][]string {
	t.Helper()
	queries := queryText(t, db, `
		SELECT 'SELECT ' || group_concat('quote("' || c.name || '")', ' || '','' || ') ||
			' FROM "' || s.name || '" ORDER BY 1'
		FROM sqlite_schema AS s JOIN pragma_table_info(s.name) AS c
		WHERE s.type = 'table' AND s.name NOT LIKE 'sqlite_%'
			AND s.name NOT LIKE '%schema_migration'
		GROUP BY s.name`)
	stored := make(map[string][]string, len(queries))
	for _, query := range queries {
		rows := queryText(t, db, query)
		if len(rows) == 0 {
			_, table, _ := strings.Cut(query, " FROM ")
			t.Errorf("testdata/release_upgrade/%s leaves a table empty: %s", name, table)
		}
		stored[query] = rows
	}
	return stored
}

func queryText(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	var texts []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		texts = append(texts, text)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return texts
}
