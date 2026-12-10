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
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/web/httpapi"
)

func TestDatabaseOwnership(t *testing.T) {
	t.Parallel()
	const env = "OFFICER_TEST_OWNERSHIP_PATH"
	if path := os.Getenv(env); path != "" {
		db, err := New(path, domain.DefaultRealm, WithExclusiveAccess())
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		os.Exit(0) // Simulate process exit without calling Close.
	}
	path := filepath.Join(t.TempDir(), "owner.db")
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDatabaseOwnership$")
	child.Env = append(os.Environ(), env+"="+path)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child did not acquire database: %s: %v", out, err)
	}
	first, err := New(path, domain.DefaultRealm, WithExclusiveAccess())
	if err != nil {
		t.Fatalf("lock survived process exit: %v", err)
	}
	t.Cleanup(func() { _ = first.Close() })
	for _, name := range []string{path, path + "?_pragma=foreign_keys(1)"} {
		second, err := New(name, domain.DefaultRealm, WithExclusiveAccess())
		if err == nil {
			_ = second.Close()
			t.Fatal("two owners of one database")
		}
		if !errors.Is(err, ErrDatabaseInUse) || !strings.Contains(err.Error(), "owner.db") || !strings.Contains(err.Error(), "/mcp") {
			t.Fatalf("second instance: %v", err)
		}
	}
	if err := first.Ping(t.Context()); err != nil {
		t.Fatalf("original instance after contention: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := New(path, domain.DefaultRealm, WithExclusiveAccess())
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseHardLinkRefusalNamesRemedy(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "owner.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	db, err := New(path, domain.DefaultRealm, WithExclusiveAccess())
	if err == nil {
		_ = db.Close()
		t.Fatal("hard-linked database accepted")
	}
	for _, text := range []string{
		"owner.db", "the file has multiple hard links", "remove the other links",
		"replace the file with a copy", "mount the data directory, not the file",
	} {
		if !strings.Contains(err.Error(), text) {
			t.Fatalf("missing remedy %q: %v", text, err)
		}
	}
}

func TestIndependentWriterWaitsForTransaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	first, _ := newTestStore(t)
	second, err := openSQLiteDB(first.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	db := first.(*sqliteStore).currentDB()
	if _, err := db.ExecContext(ctx, "CREATE TABLE busy_test(value INTEGER)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT INTO busy_test VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	// Reproduce a writer without a busy handler, including its public error.
	withoutWait, err := sql.Open(driverName, first.Path()+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = withoutWait.Close() })
	if _, err := withoutWait.ExecContext(ctx, "INSERT INTO busy_test VALUES(3)"); err == nil {
		t.Fatal("unlocked second writer")
	} else {
		var failure interface{ Code() int }
		if !errors.As(err, &failure) || failure.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("want SQLITE_BUSY, got %v", err)
		}
		if public := httpapi.DescribeErr(err); public.Status != http.StatusInternalServerError || public.Code != "internal" {
			t.Fatalf("public failure: %+v", public)
		}
	}
	var timeout int
	if err := second.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Fatalf("busy timeout = %d, %v", timeout, err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := second.ExecContext(ctx, "INSERT INTO busy_test VALUES(2)")
		result <- err
	}()
	select {
	case err := <-result:
		t.Fatalf("writer returned while the transaction was open: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM busy_test").Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("rows = %d, %v", rows, err)
	}
}
