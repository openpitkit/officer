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

package storetest

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"go.openpit.dev/officer/internal/store/relational"
)

// RestoreDatabaseRows includes SQLite ids, audit rows and sequence counters
// omitted by backup export.
func RestoreDatabaseRows(t *testing.T, db *sql.DB) map[string][][]any {
	t.Helper()
	tables, err := relational.ScanStrings(db.QueryContext(t.Context(), "SELECT name FROM sqlite_schema WHERE type = 'table'"))
	if err != nil {
		t.Fatal(err)
	}
	result := make(map[string][][]any)
	for _, table := range tables {
		rows, err := db.QueryContext(t.Context(), `SELECT * FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		result[table] = nil
		for rows.Next() {
			values := make([]any, len(cols))
			targets := make([]any, len(cols))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			result[table] = append(result[table], values)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return result
}
