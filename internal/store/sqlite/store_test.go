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

// Skeleton tests for the rebuilt SQLite store: schema migration and foreign-key
// enforcement, single-realm ForRealm enforcement, the shared external-id and
// engine-id helpers, and group-1 (asset, principal, account groups, account)
// round-trips by code. The table groups still stubbed are not covered here.

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/migration"
	fwstore "go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/store/schema"
	"go.openpit.dev/officer/internal/access"
	"go.openpit.dev/officer/internal/store/relational"
	sqlitedriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// rawDB returns the realm's shared connection pool directly, for tests that
// reach past the RealmStore surface to seed or inspect rows with raw SQL. It is
// the test-only counterpart of the guarded db() accessor and assumes the store
// is open (these tests never race Close); the guarded accessor's closed-store
// behaviour is covered by TestRealmDataOpAfterCloseReturnsClosedError.
func (r *realmStore) rawDB() *sql.DB { return r.store.currentDB() }

func newSnapshotReader(
	t *testing.T,
	writer *realmStore,
	matches func(string) bool,
	write func(context.Context) error,
) *realmStore {
	t.Helper()
	writerDB := writer.rawDB()
	// WAL lets the writer commit while the reader holds its snapshot.
	var journalMode string
	if err := writerDB.QueryRowContext(t.Context(), `PRAGMA journal_mode = WAL`).Scan(&journalMode); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal mode = %q, want wal", journalMode)
	}

	var once sync.Once
	var writeErr error
	var matched bool
	readerDB := sql.OpenDB(snapshotConnector{
		driver: writerDB.Driver(),
		dsn:    sqliteDSN(writer.store.path),
		beforeQuery: func(ctx context.Context, query string) error {
			if !matches(query) {
				return nil
			}
			once.Do(func() {
				matched = true
				writeErr = write(ctx)
			})
			return writeErr
		},
	})
	t.Cleanup(func() {
		if err := readerDB.Close(); err != nil {
			t.Errorf("close snapshot reader: %v", err)
		}
		if !matched {
			t.Error("snapshot reader never issued the expected query")
		}
	})
	readerStore := &sqliteStore{}
	readerStore.db.Store(readerDB)
	readerStore.enumCodes.Store(writer.store.enumCodes.Load())
	return &realmStore{store: readerStore}
}

type snapshotConnector struct {
	driver      driver.Driver
	dsn         string
	beforeQuery func(context.Context, string) error
}

func (c snapshotConnector) Driver() driver.Driver { return c.driver }

func (c snapshotConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return snapshotConn{Conn: conn, beforeQuery: c.beforeQuery}, nil
}

type snapshotConn struct {
	driver.Conn
	beforeQuery func(context.Context, string) error
}

func (c snapshotConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c snapshotConn) QueryContext(
	ctx context.Context, query string, args []driver.NamedValue,
) (driver.Rows, error) {
	if err := c.beforeQuery(ctx, query); err != nil {
		return nil, fmt.Errorf("commit write before snapshot query: %w", err)
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

// migratedDatabase is a database file migrated once per test binary without
// options. Migrating from scratch costs about half a second under -race, and
// paid by each of the package's several hundred cases it put the package past
// go test's -timeout on a loaded machine.
var migratedDatabase struct {
	once  sync.Once
	bytes []byte
	err   error
}

func migratedDatabaseBytes() ([]byte, error) {
	migratedDatabase.once.Do(func() {
		dir, err := os.MkdirTemp("", "officer-sqlite-migrated-")
		if err != nil {
			migratedDatabase.err = err
			return
		}
		defer func() { _ = os.RemoveAll(dir) }()
		path := filepath.Join(dir, "officer.db")
		s, err := New(path, domain.DefaultRealm)
		if err != nil {
			migratedDatabase.err = fmt.Errorf("New: %w", err)
			return
		}
		if err := s.Migrate(context.Background()); err != nil {
			_ = s.Close()
			migratedDatabase.err = fmt.Errorf("Migrate: %w", err)
			return
		}
		if err := s.Close(); err != nil {
			migratedDatabase.err = fmt.Errorf("Close: %w", err)
			return
		}
		migratedDatabase.bytes, migratedDatabase.err = os.ReadFile(path)
	})
	return migratedDatabase.bytes, migratedDatabase.err
}

// newTestStore opens a fresh migrated SQLite store in a temp file and returns it
// with its default realm handle. Without options the file starts as a copy of
// the once-migrated database; options steer migration itself (the master key's
// state machine, the pre-migration copy), so with them it migrates from scratch.
func newTestStore(t testing.TB, opts ...Option) (fwstore.Store, fwstore.RealmStore) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	if len(opts) == 0 {
		migrated, err := migratedDatabaseBytes()
		if err != nil {
			t.Fatalf("migrate shared test database: %v", err)
		}
		if err := os.WriteFile(path, migrated, 0o600); err != nil {
			t.Fatalf("copy migrated test database: %v", err)
		}
	}
	s, err := New(path, domain.DefaultRealm, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := s.BindExecutionPolicyProviders(policyFixtureClassifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	// These disposable files test store behaviour, not recovery after power loss.
	// Avoid per-transaction disk journal flushes on Windows test runners.
	if _, err := s.(*sqliteStore).currentDB().ExecContext(
		ctx, `PRAGMA journal_mode = MEMORY; PRAGMA synchronous = OFF`,
	); err != nil {
		t.Fatalf("configure temporary test database: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	rs, err := s.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm(default): %v", err)
	}
	return s, rs
}

type transactionCodeError struct {
	code int
}

func (e *transactionCodeError) Error() string { return fmt.Sprintf("sqlite code %d", e.code) }
func (e *transactionCodeError) Code() int     { return e.code }

type transactionBeginDriver struct {
	onBegin  func()
	beginErr error
}

func (d *transactionBeginDriver) Connect(context.Context) (driver.Conn, error) {
	return d, nil
}

func (d *transactionBeginDriver) Driver() driver.Driver { return d }

func (d *transactionBeginDriver) Open(string) (driver.Conn, error) { return d, nil }

func (d *transactionBeginDriver) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected Prepare call")
}

func (d *transactionBeginDriver) Close() error { return nil }

func (d *transactionBeginDriver) Begin() (driver.Tx, error) {
	return nil, errors.New("unexpected Begin call")
}

func (d *transactionBeginDriver) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	d.onBegin()
	return nil, d.beginErr
}

func TestBeginTxClassifiesCancellation(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		code     int
		canceled bool
		classify bool
	}{
		{"canceled_interrupt", sqlite3.SQLITE_INTERRUPT, true, true},
		{"live_interrupt", sqlite3.SQLITE_INTERRUPT, false, false},
		{"canceled_busy", sqlite3.SQLITE_BUSY, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			original := &transactionCodeError{code: test.code}
			db := sql.OpenDB(&transactionBeginDriver{
				onBegin: func() {
					if test.canceled {
						cancel()
					}
				},
				beginErr: original,
			})
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})
			tx, err := beginTx(ctx, db, nil)
			if tx != nil {
				t.Fatal("expected nil transaction after BEGIN failure")
			}
			if !test.classify {
				if err != original {
					t.Fatalf("error changed: got %v, want original %v", err, original)
				}
				return
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("missing cancellation: %v", err)
			}
			var preserved *transactionCodeError
			if !errors.As(err, &preserved) || preserved != original {
				t.Fatalf("missing original SQLite error: %v", err)
			}
		})
	}
}

func TestClassifyTxCancel(t *testing.T) {
	t.Parallel()
	interrupt := &transactionCodeError{code: sqlite3.SQLITE_INTERRUPT}
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if canceled {
				cancel()
			}
			for _, test := range []struct {
				name     string
				err      error
				classify bool
			}{
				{"interrupt", interrupt, true},
				{"wrapped_interrupt", fmt.Errorf("begin: %w", interrupt), true},
				{"extended_interrupt", &transactionCodeError{code: sqlite3.SQLITE_INTERRUPT | 1<<8}, true},
				{"tx_done", sql.ErrTxDone, true},
				{"wrapped_tx_done", fmt.Errorf("store: commit x: %w", sql.ErrTxDone), true},
				{"busy", &transactionCodeError{code: sqlite3.SQLITE_BUSY}, false},
				{"plain", errors.New("store failed"), false},
				{"canceled", context.Canceled, false},
				{"wrapped_canceled", fmt.Errorf("store: %w", context.Canceled), false},
				{"already_classified", classifyTxCancel(ctx, sql.ErrTxDone), false},
				{"nil", nil, false},
			} {
				t.Run(test.name, func(t *testing.T) {
					t.Parallel()
					got := classifyTxCancel(ctx, test.err)
					if !canceled || !test.classify {
						if got != test.err {
							t.Fatalf("error changed: got %v, want original %v", got, test.err)
						}
						return
					}
					if !errors.Is(got, context.Canceled) {
						t.Fatalf("missing cancellation: %v", got)
					}
					if !errors.Is(got, test.err) {
						t.Fatalf("missing original error %v: %v", test.err, got)
					}
					var original, preserved *transactionCodeError
					if errors.As(test.err, &original) &&
						(!errors.As(got, &preserved) || preserved != original) {
						t.Fatalf("missing original SQLite error: %v", got)
					}
				})
			}
		})
	}
}

func TestRollbackTransactionClassifiesCancellation(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		canceled bool
		err      error
		classify bool
	}{
		{"canceled_tx_done", true, sql.ErrTxDone, true},
		{"canceled_genuine_error", true, errors.New("store failed"), false},
		{"live_tx_done", false, sql.ErrTxDone, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, realm := newTestStore(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			got := func() (result error) {
				tx, err := beginTx(ctx, realm.(*realmStore).rawDB(), nil)
				if err != nil {
					t.Fatalf("beginTx: %v", err)
				}
				defer rollbackTransaction(ctx, &result, tx)
				if test.canceled {
					cancel()
				}
				return test.err
			}()
			if !test.classify {
				if got != test.err {
					t.Fatalf("error changed: got %v, want original %v", got, test.err)
				}
				return
			}
			if !errors.Is(got, context.Canceled) || !errors.Is(got, test.err) {
				t.Fatalf("expected cancellation and original error %v, got %v", test.err, got)
			}
		})
	}
}

func TestMigrateOrderSizeModeFromVersion2(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := openSQLiteStoreForTest(t, filepath.Join(t.TempDir(), "mode-migration.db"))
	source := schema.NewEmbeddedMigrationSource(store.dialect)
	migrations, err := source.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if err := migration.Apply(ctx, store.currentDB(), migrationList(migrations[:2]), migration.Config{}, store.dialect); err != nil {
		t.Fatalf("apply through 0002: %v", err)
	}
	if _, err := store.currentDB().ExecContext(ctx, `INSERT INTO limit_order_size (scope, max_quantity) VALUES ('broker', '10')`); err != nil {
		t.Fatalf("insert released row without mode: %v", err)
	}
	if _, err := store.currentDB().ExecContext(ctx, `INSERT INTO limit_rate (scope, max_orders, window) VALUES ('broker', 10, '1s')`); err != nil {
		t.Fatalf("insert released rate row without mode: %v", err)
	}
	if _, err := store.currentDB().ExecContext(ctx, `INSERT INTO asset (code) VALUES ('USD')`); err != nil {
		t.Fatal(err)
	}
	for _, axis := range domain.SpotFundsPnlAxes {
		if _, err := store.currentDB().ExecContext(ctx, `INSERT INTO limit_spot_funds_pnl_bound
			(axis, scope, currency_asset_id, lower_bound) VALUES (?, 'global', (SELECT id FROM asset WHERE code = 'USD'), '-10')`, axis); err != nil {
			t.Fatalf("insert released %s row without mode: %v", axis, err)
		}
	}
	if err := migration.Apply(ctx, store.currentDB(), source, migration.Config{}, store.dialect); err != nil {
		t.Fatalf("apply 0003: %v", err)
	}
	var mode domain.RuleMode
	if err := store.currentDB().QueryRowContext(ctx, `SELECT mode FROM limit_order_size WHERE scope = 'broker'`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != domain.RuleModeReject {
		t.Fatalf("migrated mode = %q, want reject", mode)
	}
	if err := store.currentDB().QueryRowContext(ctx, `SELECT mode FROM limit_rate WHERE scope = 'broker'`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != domain.RuleModeReject {
		t.Fatalf("migrated rate mode = %q, want reject", mode)
	}
	for _, axis := range domain.SpotFundsPnlAxes {
		if err := store.currentDB().QueryRowContext(ctx, `SELECT mode FROM limit_spot_funds_pnl_bound WHERE axis = ? AND scope = 'global'`, axis).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if mode != domain.RuleModeReject {
			t.Fatalf("migrated %s mode = %q, want reject", axis, mode)
		}
	}
}

func TestMigrateTradeVenueTradeID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newRealmStore(t, domain.DefaultRealm)
	db := rs.(*realmStore).rawDB()
	var columnType string
	var notNull int
	if err := db.QueryRowContext(ctx,
		`SELECT type, "notnull" FROM pragma_table_info('trade') WHERE name = 'venue_trade_id'`,
	).Scan(&columnType, &notNull); err != nil {
		t.Fatal(err)
	}
	if columnType != "TEXT" || notNull != 0 {
		t.Fatalf("venue_trade_id = %s, notnull=%d; want TEXT NULL", columnType, notNull)
	}
	var unique, partial int
	if err := db.QueryRowContext(ctx,
		`SELECT "unique", partial FROM pragma_index_list('trade') WHERE name = 'idx_trades_venue_trade_id'`,
	).Scan(&unique, &partial); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRowContext(ctx,
		`SELECT name FROM pragma_index_info('idx_trades_venue_trade_id')`,
	).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if unique != 0 || partial != 0 || name != "venue_trade_id" {
		t.Fatalf("venue index: unique=%d partial=%d column=%s", unique, partial, name)
	}
}

func TestMigrateAppliesSchemaAndForeignKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, rs := newTestStore(t)

	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != 4 {
		t.Fatalf("schema version = %d, want 4", version)
	}

	// Foreign-key enforcement must be ON: inserting an account whose group link
	// points at a non-existent group surrogate id must be rejected. We reach this
	// through the public path by referencing an unknown group code, which the
	// connector rejects as ErrInvalid before any insert; to prove the PRAGMA
	// itself, run a raw insert with an impossible group_id and expect a failure.
	sq, ok := s.(*sqliteStore)
	if !ok {
		t.Fatalf("store is not *sqliteStore")
	}
	_, err = sq.currentDB().ExecContext(
		ctx,
		`INSERT INTO account (code, group_id) VALUES ('x', 999999)`,
	)
	var sqliteErr *sqlitedriver.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
		t.Fatalf("got %v, want SQLITE_CONSTRAINT_FOREIGNKEY for dangling group_id", err)
	}

	// The store handle is usable: an empty dictionary lists as a non-nil empty
	// slice.
	assets, err := rs.ListAssets(ctx)
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	if assets == nil {
		t.Fatal("ListAssets returned nil, want non-nil empty slice")
	}
	if len(assets) != 0 {
		t.Fatalf("ListAssets len = %d, want 0", len(assets))
	}
}

func TestEnumDictionariesCoverDomainCodes(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	dictionaries, err := s.(*sqliteStore).enumDictionaries()
	if err != nil {
		t.Fatalf("enumDictionaries: %v", err)
	}

	assertDictionaryCodes := func(table string, want []string) {
		t.Helper()
		if got := len(dictionaries.codeToID[table]); got != len(want) {
			t.Fatalf("%s code count = %d, want %d", table, got, len(want))
		}
		for _, code := range want {
			id, err := dictionaries.id(table, table, code)
			if err != nil {
				t.Fatalf("%s id for %q: %v", table, code, err)
			}
			got, err := dictionaries.code(table, table, id)
			if err != nil {
				t.Fatalf("%s code for %d: %v", table, id, err)
			}
			if got != code {
				t.Fatalf("%s code for %d = %q, want %q", table, id, got, code)
			}
		}
	}

	assertDictionaryCodes(sourceKindTable, domainEnumCodes(t, "Source"))
	assertDictionaryCodes(orderEventTypeTable, domainEnumCodes(t, "OrderEventType"))
	assertDictionaryCodes(orderSideTable, domainEnumCodes(t, "OrderSide"))
	assertDictionaryCodes(orderAmountKindTable, domainEnumCodes(t, "OrderAmountKind"))
	assertDictionaryCodes(orderStatusTable, domainEnumCodes(t, "OrderStatus"))
	assertDictionaryCodes(adjustmentStatusTable, domainEnumCodes(t, "AdjustmentStatus"))
	auditActions := make([]string, 0, len(domain.AllAuditActions()))
	for _, action := range domain.AllAuditActions() {
		auditActions = append(auditActions, string(action))
	}
	assertDictionaryCodes(auditActionTable, auditActions)
	assertDictionaryCodes(auditActionTable, domainEnumCodes(t, "AuditAction"))
	assertDictionaryCodes(attestationAlgTable, []string{"ed25519", "none"})
	assertDictionaryCodes(
		attestationRequestTypeTable,
		domainEnumCodes(t, "AttestationRequestType"),
	)
	assertDictionaryCodes(attestationModeTable, []string{"immediate", "hold"})
}

func domainEnumCodes(t *testing.T, typeName string) []string {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller for domain enum source")
	}
	domainDir := filepath.Clean(
		filepath.Join(filepath.Dir(testFile), "../../../framework/domain"),
	)
	entries, err := os.ReadDir(domainDir)
	if err != nil {
		t.Fatalf("read domain source directory: %v", err)
	}

	codes := make([]string, 0)
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") ||
			strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(
			fset, filepath.Join(domainDir, entry.Name()), nil, 0,
		)
		if err != nil {
			t.Fatalf("parse domain source %q: %v", entry.Name(), err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			inheritedType := ""
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok || len(value.Values) != len(value.Names) {
					continue
				}
				if value.Type != nil {
					ident, ok := value.Type.(*ast.Ident)
					if !ok {
						inheritedType = ""
						continue
					}
					inheritedType = ident.Name
				}
				if inheritedType != typeName {
					continue
				}
				for _, expression := range value.Values {
					literal, ok := expression.(*ast.BasicLit)
					if !ok {
						t.Fatalf(
							"%s enum has non-string constant in %q", typeName, entry.Name(),
						)
					}
					code, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatalf(
							"unquote %s enum constant in %q: %v",
							typeName,
							entry.Name(),
							err,
						)
					}
					codes = append(codes, code)
				}
			}
		}
	}
	if len(codes) == 0 {
		t.Fatalf("no %s constants found in %q", typeName, domainDir)
	}
	return codes
}

func TestNewLoadsEnumDictionaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	s, err := New(path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := New(path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("New(reopen): %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	dictionaries, err := reopened.(*sqliteStore).enumDictionaries()
	if err != nil {
		t.Fatalf("enumDictionaries after reopen: %v", err)
	}
	if _, err := dictionaries.id(sourceKindTable, "source", string(domain.SourceSystem)); err != nil {
		t.Fatalf("source_kind system: %v", err)
	}
}

func TestNewOpensEnumDictionariesWithMissingCodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newTestStore(t)
	sq := s.(*sqliteStore)
	codes := []struct {
		code domain.AuditAction
		id   int64
	}{
		{domain.AuditActionDownloadPreMigrationBackup, 53},
		{domain.AuditActionDeletePreMigrationBackup, 54},
	}
	if _, err := sq.currentDB().ExecContext(
		ctx, `DELETE FROM audit_action WHERE code IN (?, ?)`,
		codes[0].code, codes[1].code,
	); err != nil {
		t.Fatalf("delete new audit_action codes: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := New(sq.path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("New(older database): %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	sq = reopened.(*sqliteStore)
	if dictionaries, err := sq.enumDictionaries(); err == nil ||
		!strings.Contains(err.Error(), "unavailable") || dictionaries != nil {
		t.Fatalf("enumDictionaries before Migrate = %v, %v, want unavailable", dictionaries, err)
	}
	if err := sq.Migrate(ctx); err != nil {
		t.Fatalf("Migrate(older database): %v", err)
	}
	dictionaries, err := sq.enumDictionaries()
	if err != nil {
		t.Fatalf("enumDictionaries after Migrate: %v", err)
	}
	for _, seed := range codes {
		var storedID int64
		if err := sq.currentDB().QueryRowContext(
			ctx, `SELECT id FROM audit_action WHERE code = ?`, seed.code,
		).Scan(&storedID); err != nil {
			t.Fatalf("read audit_action %q: %v", seed.code, err)
		}
		if storedID != seed.id {
			t.Fatalf("stored audit_action %q id = %d, want %d", seed.code, storedID, seed.id)
		}
		id, err := dictionaries.id(auditActionTable, "audit action", string(seed.code))
		if err != nil || id != seed.id {
			t.Fatalf("audit_action %q id = %d, %v, want %d", seed.code, id, err, seed.id)
		}
		code, err := dictionaries.code(auditActionTable, "audit action", seed.id)
		if err != nil || code != string(seed.code) {
			t.Fatalf("audit_action id %d code = %q, %v, want %q", seed.id, code, err, seed.code)
		}
	}
}

func TestNewRejectsEnumDictionaryCodeWithWrongStableID(t *testing.T) {
	t.Parallel()
	for _, missingCode := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing_code=%t", missingCode), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s, _ := newTestStore(t)
			sq := s.(*sqliteStore)
			if missingCode {
				if _, err := sq.currentDB().ExecContext(
					ctx, `DELETE FROM audit_action WHERE code = ?`,
					domain.AuditActionDownloadPreMigrationBackup,
				); err != nil {
					t.Fatalf("delete audit_action code: %v", err)
				}
			}
			if _, err := sq.currentDB().ExecContext(
				ctx, `UPDATE audit_action SET id = ? WHERE code = ?`,
				99, domain.AuditActionDeletePreMigrationBackup,
			); err != nil {
				t.Fatalf("change audit_action id: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			reopened, err := New(sq.path, domain.DefaultRealm)
			if reopened != nil {
				_ = reopened.Close()
				t.Fatal("New after audit_action id drift returned a store")
			}
			if err == nil || !strings.Contains(err.Error(), "audit_action") {
				t.Fatalf("New after audit_action id drift = %v, want audit_action error", err)
			}
		})
	}
}

func TestNewRejectsMissingEnumDictionaryCodeWithOccupiedStableID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newTestStore(t)
	sq := s.(*sqliteStore)
	const holdingCode = "renamed_pre_migration_backup"
	if _, err := sq.currentDB().ExecContext(
		ctx, `UPDATE audit_action SET code = ? WHERE id = ?`,
		holdingCode, 53,
	); err != nil {
		t.Fatalf("rename audit_action code: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := New(sq.path, domain.DefaultRealm)
	if reopened != nil {
		_ = reopened.Close()
		t.Fatal("New with occupied audit_action id returned a store")
	}
	if err == nil {
		t.Fatal("New with occupied audit_action id returned no error")
	}
	for _, want := range []string{
		"audit_action", "53", holdingCode,
		string(domain.AuditActionDownloadPreMigrationBackup),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("New with occupied audit_action id = %v, want %q", err, want)
		}
	}
}

func TestMigrateRejectsEnumDictionaryCodeWithWrongStableID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newTestStore(t)
	sq := s.(*sqliteStore)
	if _, err := sq.currentDB().ExecContext(
		ctx, `UPDATE source_kind SET id = ? WHERE code = ?`, 99, domain.SourceSystem,
	); err != nil {
		t.Fatalf("change source_kind id: %v", err)
	}

	err := sq.Migrate(ctx)
	if err == nil || !strings.Contains(err.Error(), "source_kind") {
		t.Fatalf("Migrate after source_kind id drift = %v, want source_kind error", err)
	}
	var id int64
	if err := sq.currentDB().QueryRowContext(
		ctx, `SELECT id FROM source_kind WHERE code = ?`, domain.SourceSystem,
	).Scan(&id); err != nil {
		t.Fatalf("read source_kind after failed Migrate: %v", err)
	}
	if id != 99 {
		t.Fatalf("source_kind id after failed Migrate = %d, want 99", id)
	}
}

func TestMigrateRefusesIncompleteBookkeeping(t *testing.T) {
	t.Parallel()
	for _, recorded := range []string{"shared", "app"} {
		for _, emptyOther := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/empty_other=%t", recorded, emptyOther), func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				path := filepath.Join(t.TempDir(), "officer.db")
				setup := openSQLiteStoreForTest(t, path)
				var source migration.MigrationSource = schema.NewEmbeddedMigrationSource(setup.dialect)
				cfg := migration.Config{}
				otherCfg := migration.Config{Table: appMigrationTable}
				if recorded == "app" {
					source = migrationList{{Version: 1, Name: "app_schema.sql", SQL: appSchemaSQL}}
					cfg, otherCfg = otherCfg, cfg
				}
				if err := migration.Apply(ctx, setup.currentDB(), source, cfg, setup.dialect); err != nil {
					t.Fatalf("record %s schema: %v", recorded, err)
				}
				if recorded == "shared" {
					if _, err := seedEnumDictionaries(ctx, setup.currentDB()); err != nil {
						t.Fatalf("seed shared dictionaries: %v", err)
					}
				}
				if emptyOther {
					if err := migration.Apply(ctx, setup.currentDB(), migrationList{}, otherCfg, setup.dialect); err != nil {
						t.Fatalf("create empty bookkeeping table: %v", err)
					}
				}
				if err := setup.Close(); err != nil {
					t.Fatalf("close setup: %v", err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read database before Migrate: %v", err)
				}

				reopened := openSQLiteStoreForTest(t, path)
				err = reopened.Migrate(ctx)
				if !internalFailureAnswer(err) {
					t.Errorf("Migrate with only %s recorded = %v, want internal error", recorded, err)
				} else {
					for _, want := range []string{strconv.Quote(path), "shared and application migration records that disagree", "created before the application tables existed", "first start interrupted", "must be recreated"} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("Migrate error %q does not mention %q", err, want)
						}
					}
				}
				if reopened.accessSnapshot.Load() != nil {
					t.Error("a refused Migrate published an access snapshot")
				}
				if recorded == "shared" {
					var appTables int
					if err := reopened.currentDB().QueryRowContext(ctx,
						`SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table'
						 AND name IN ('access_state', 'access_credential', 'panel_session', 'seal_report')`,
					).Scan(&appTables); err != nil {
						t.Fatalf("read app tables: %v", err)
					}
					if appTables != 0 {
						t.Errorf("a refused Migrate created %d app tables, want 0", appTables)
					}
				}
				if err := reopened.Close(); err != nil {
					t.Fatalf("close refused store: %v", err)
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read database after Migrate: %v", err)
				}
				if !bytes.Equal(before, after) {
					t.Error("a refused Migrate changed the database bytes")
				}
			})
		}
	}
}

func TestMigrateFreshBookkeeping(t *testing.T) {
	t.Parallel()
	for _, emptyShared := range []bool{false, true} {
		for _, emptyApp := range []bool{false, true} {
			t.Run(fmt.Sprintf("empty_shared=%t/empty_app=%t", emptyShared, emptyApp), func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				store := openSQLiteStoreForTest(t, filepath.Join(t.TempDir(), "officer.db"))
				for _, cfg := range []struct {
					empty bool
					table string
				}{{emptyShared, ""}, {emptyApp, appMigrationTable}} {
					if cfg.empty {
						if err := migration.Apply(ctx, store.currentDB(), migrationList{}, migration.Config{Table: cfg.table}, store.dialect); err != nil {
							t.Fatalf("create empty bookkeeping table: %v", err)
						}
					}
				}
				if err := store.Migrate(ctx); err != nil {
					t.Fatalf("Migrate fresh database: %v", err)
				}
				assertMigrationBookkeeping(t, store)
				assertStoredMode(t, store, access.ModeSetup)
				assertSnapshot(t, store.Snapshot(), access.Snapshot{Mode: access.ModeSetup})
				var realms int
				if err := store.currentDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM realm`).Scan(&realms); err != nil {
					t.Fatalf("read realm count: %v", err)
				}
				if realms != 1 {
					t.Fatalf("realm rows = %d, want 1", realms)
				}
				if _, err := loadEnumDictionaries(ctx, store.currentDB()); err != nil {
					t.Fatalf("load dictionaries: %v", err)
				}
			})
		}
	}
}

func TestMigrateCurrentDatabaseRestarts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	store := openSQLiteStoreForTest(t, path)
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate fresh database: %v", err)
	}
	if err := store.CompleteSetupOpen(ctx, accessTestStart); err != nil {
		t.Fatalf("CompleteSetupOpen: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close current database: %v", err)
	}
	reopened := openSQLiteStoreForTest(t, path)
	if err := reopened.Migrate(ctx); err != nil {
		t.Fatalf("Migrate current database: %v", err)
	}
	assertMigrationBookkeeping(t, reopened)
	assertStoredMode(t, reopened, access.ModeOpen)
	assertSnapshot(t, reopened.Snapshot(), access.Snapshot{Mode: access.ModeOpen})
}

func assertMigrationBookkeeping(t *testing.T, store *sqliteStore) {
	t.Helper()
	for table, want := range map[string]int{
		"schema_migration": 4, // Schema, P&L-bound axis, audit identities, account archives.
		appMigrationTable:  1,
	} {
		var rows int
		if err := store.currentDB().QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM `+table,
		).Scan(&rows); err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		if rows != want {
			t.Fatalf("%s rows = %d, want %d", table, rows, want)
		}
	}
}

// TestRealmDataOpAfterCloseReturnsClosedError proves the realm data path fails
// gracefully on a shutdown/Close race: once Close swaps the pool out, a data
// method resolves the pool through the guarded accessor and returns the same
// "store: sqlite is closed" error the lifecycle methods return, rather than
// dereferencing a nil pool and panicking. A read, a write, and a
// transaction-opening method are all exercised because they reach the pool
// through different call shapes.
func TestRealmDataOpAfterCloseReturnsClosedError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	s, err := New(path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	rs, err := s.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm(default): %v", err)
	}

	// Close the store while the realm handle is still held, mirroring a data op
	// racing a shutdown.
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	const want = "store: sqlite is closed"

	// Read path (QueryContext via a helper-returning method).
	if _, err := rs.ListAssets(ctx); err == nil ||
		!strings.Contains(err.Error(), want) {
		t.Fatalf("ListAssets after close = %v, want %q", err, want)
	}

	// Write path that also passes the pool to a helper (resolveAccountID).
	if err := rs.UpsertBalance(ctx, domain.Balance{
		Account: "acc-1", Asset: "USD", Available: "1",
	}); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("UpsertBalance after close = %v, want %q", err, want)
	}

	// Transaction-opening path (BeginTx).
	if _, err := rs.RecordAccountAdjustment(
		ctx, fwstore.AccountAdjustmentPersistence{},
	); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("RecordAccountAdjustment after close = %v, want %q", err, want)
	}
}

func TestForRealmSingleRealmEnforcement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newTestStore(t)

	// The empty realm id is not served; it is never replaced by the bound realm.
	if _, err := s.ForRealm(ctx, ""); !internalFailureAnswer(err) {
		t.Fatalf("ForRealm(empty) error = %v, want internal error", err)
	}

	// A foreign realm id is an internal realm-binding failure.
	_, err := s.ForRealm(ctx, domain.RealmID("other"))
	if !internalFailureAnswer(err) {
		t.Fatalf("ForRealm(other) error = %v, want internal error", err)
	}
}

func TestNewRejectsEmptyRealm(t *testing.T) {
	t.Parallel()
	s, err := New(filepath.Join(t.TempDir(), "officer.db"), "")
	if s != nil {
		_ = s.Close()
	}
	if !errors.Is(err, domain.ErrInvalid) || s != nil {
		t.Fatalf("New(empty realm) returned store=%t err=%v, want ErrInvalid", s != nil, err)
	}
}

func TestForRealmNonDefaultBoundRealm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	s, err := New(path, domain.RealmID("desk-a"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	if _, err := s.ForRealm(ctx, domain.RealmID("desk-a")); err != nil {
		t.Fatalf("ForRealm(desk-a) = %v, want nil", err)
	}
	// The default realm is now foreign to a connector bound to desk-a.
	if _, err := s.ForRealm(ctx, domain.DefaultRealm); !internalFailureAnswer(err) {
		t.Fatalf("ForRealm(default) error = %v, want internal error", err)
	}
}

// TestWritesRejectEmptySource proves every store write that records a source
// refuses an empty one with ErrInvalid naming the record kind and writes
// nothing: the target table's row count is unchanged after the call. The store
// never attributes a record to the system on the caller's behalf.
func TestWritesRejectEmptySource(t *testing.T) {
	t.Parallel()
	ctx, rs := seedOrderFixtures(t)
	realm := rs.(*realmStore)
	order, err := rs.CreateOrder(ctx, sampleOrder())
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}

	cases := []struct {
		name, table, kind string
		write             func() error
	}{
		{"CreateOrder", "order_record", "order", func() error {
			o := sampleOrder()
			o.Source = ""
			_, err := rs.CreateOrder(ctx, o)
			return err
		}},
		{"AppendOrderEvent", "order_event", "order event", func() error {
			_, err := rs.AppendOrderEvent(ctx, domain.OrderEvent{
				Order: order.ExternalID, Type: domain.OrderEventFill,
			})
			return err
		}},
		{"RecordOrderSettlement", "order_event", "order event", func() error {
			_, err := rs.RecordOrderSettlement(ctx, domain.OrderSettlement{
				Order:       order.ExternalID,
				Account:     order.Account,
				OrderStatus: domain.OrderStatusAccepted,
				Events: []domain.OrderEvent{{
					Order: order.ExternalID, Type: domain.OrderEventPreTradeAccepted,
				}},
			})
			return err
		}},
		{"CreateTrade", "trade", "trade", func() error {
			_, err := rs.CreateTrade(ctx, domain.Trade{
				Order: order.ExternalID, Account: "acc-1", BaseAsset: "AAPL", QuoteAsset: "USD",
				Side: domain.OrderSideBuy, Quantity: "1", Price: "1",
			})
			return err
		}},
		{"AppendAdjustment", "adjustment", "adjustment", func() error {
			rec := sampleAdjustment()
			rec.Source = ""
			_, err := rs.AppendAdjustment(ctx, rec)
			return err
		}},
		{"AppendAudit", "audit", "audit", func() error {
			return rs.AppendAudit(ctx, fwstore.AuditEntry{
				Action: domain.AuditActionCreateAccount, Account: "acc-1",
			})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := countRows(t, ctx, realm, tc.table)
			err := tc.write()
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("%s(empty source) = %v, want ErrInvalid", tc.name, err)
			}
			if want := tc.kind + " source is required"; !strings.Contains(err.Error(), want) {
				t.Fatalf("%s(empty source) = %q, want it to contain %q", tc.name, err, want)
			}
			if after := countRows(t, ctx, realm, tc.table); after != before {
				t.Fatalf("%s(empty source) wrote %d %s rows", tc.name, after-before, tc.table)
			}
		})
	}
}

// TestTimeStrTextOrderIsChronological proves the stored timestamp form is fixed
// width: two times within one second whose fractional parts differ in precision
// format to strings of one length whose text order is their chronological
// order, and the parse sites, which keep time.RFC3339Nano, recover the instant.
func TestTimeStrTextOrderIsChronological(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, time.September, 15, 10, 0, 0, 0, time.UTC)
	earlier := base.Add(123450 * time.Microsecond)
	later := base.Add(123456 * time.Microsecond)
	earlierText, laterText := relational.TimeString(earlier), relational.TimeString(later)
	if len(earlierText) != len(laterText) || len(earlierText) != len(relational.TimeString(base)) {
		t.Fatalf(
			"timeStr widths differ: %q %q %q", earlierText, laterText, relational.TimeString(base),
		)
	}
	if earlierText >= laterText {
		t.Fatalf("text order %q >= %q, want chronological", earlierText, laterText)
	}
	if got := relational.TimeString(later.In(time.FixedZone("plus-one", 3600))); got != laterText {
		t.Fatalf("timeStr of a non-UTC time = %q, want %q", got, laterText)
	}
	parsed, err := time.Parse(time.RFC3339Nano, earlierText)
	if err != nil {
		t.Fatalf("time.Parse(RFC3339Nano, %q): %v", earlierText, err)
	}
	if !parsed.Equal(earlier) {
		t.Fatalf("parsed %q = %v, want %v", earlierText, parsed, earlier)
	}
}

// TestForRealmRejectsDatabaseBoundToAnotherRealm proves a database created for
// one realm is not served under another: the realm row written on the first
// ForRealm is compared with the bound realm on every later open, so opening the
// same file bound to a different realm fails with ErrInvalid naming both codes,
// at Migrate and at ForRealm alike, while reopening it under the original realm
// still works.
func TestForRealmRejectsDatabaseBoundToAnotherRealm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	// open migrates and binds the database as realm; migrateErr reports what
	// Migrate said, so a foreign database must be refused before Migrate writes
	// anything (it reseals secrets under the bound realm), not only at ForRealm.
	open := func(realm domain.RealmID) (migrateErr, bindErr error) {
		t.Helper()
		s, err := New(path, realm)
		if err != nil {
			t.Fatalf("New(%s): %v", realm, err)
		}
		defer func() {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}()
		if err := s.Migrate(ctx); err != nil {
			return err, nil
		}
		_, err = s.ForRealm(ctx, realm)
		return nil, err
	}

	if migrateErr, bindErr := open("a"); migrateErr != nil || bindErr != nil {
		t.Fatalf("open(a) on a fresh database = %v, %v, want nil", migrateErr, bindErr)
	}
	migrateErr, _ := open("b")
	if !internalFailureAnswer(migrateErr) {
		t.Fatalf("Migrate(b) on a database bound to a = %v, want internal error", migrateErr)
	}
	if !strings.Contains(migrateErr.Error(), `"a"`) ||
		!strings.Contains(migrateErr.Error(), `"b"`) {
		t.Fatalf("Migrate(b) error = %q, want both realm codes named", migrateErr)
	}
	foreign, err := New(path, "b")
	if err != nil {
		t.Fatalf("New(b): %v", err)
	}
	_, bindErr := foreign.ForRealm(ctx, "b")
	if err := foreign.Close(); err != nil {
		t.Fatal(err)
	}
	if !internalFailureAnswer(bindErr) {
		t.Fatalf("ForRealm(b) on a database bound to a = %v, want internal error", bindErr)
	}
	if migrateErr, bindErr := open("a"); migrateErr != nil || bindErr != nil {
		t.Fatalf("open(a) after the rejected open = %v, %v, want nil", migrateErr, bindErr)
	}
}

// TestForRealmConcurrentOpensLeaveOneRealmRow proves the realm identity row
// cannot duplicate: several stores, each on its own connection like separate
// processes over one dataset, call ForRealm at once on a migrated database whose
// row is absent, and exactly one row remains. A direct second insert is refused
// by the schema's single-row constraint itself.
func TestForRealmConcurrentOpensLeaveOneRealmRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "officer.db")
	s, err := New(path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	db := s.(*sqliteStore).currentDB()
	if _, err := db.ExecContext(ctx, `DELETE FROM realm`); err != nil {
		t.Fatalf("delete realm row: %v", err)
	}

	const openers = 8
	stores := make([]fwstore.Store, openers)
	for i := range stores {
		// busy_timeout queues the openers' writes on SQLite's file lock instead
		// of failing them with SQLITE_BUSY.
		opener, err := New(path+"?_pragma=busy_timeout(5000)", domain.DefaultRealm)
		if err != nil {
			t.Fatalf("New(opener %d): %v", i, err)
		}
		t.Cleanup(func() { _ = opener.Close() })
		stores[i] = opener
	}
	start := make(chan struct{})
	errs := make(chan error, openers)
	var wg sync.WaitGroup
	for _, opener := range stores {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := opener.ForRealm(ctx, domain.DefaultRealm)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent ForRealm: %v", err)
		}
	}

	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM realm`).Scan(&rows); err != nil {
		t.Fatalf("count realm rows: %v", err)
	}
	if rows != 1 {
		t.Fatalf("realm rows after concurrent ForRealm = %d, want 1", rows)
	}
	xid, err := newExternalID()
	if err != nil {
		t.Fatalf("newExternalID: %v", err)
	}
	_, err = db.ExecContext(
		ctx,
		`INSERT INTO realm (external_id, code, title) VALUES (?, 'other', '')`,
		xid.Bytes(),
	)
	if !isSQLiteUniqueOn(err, "realm", "singleton") {
		t.Fatalf("second realm row insert = %v, want UNIQUE on realm.singleton", err)
	}
}

func TestResetUpdatesOpenDatabaseAndPersistsNewContents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, rs := newTestStore(t)
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "USD"}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	db := rs.(*realmStore).rawDB()
	if err := s.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM asset`).Scan(&count); err != nil {
		t.Fatalf("read existing connection after Reset: %v", err)
	}
	if count != 0 {
		t.Fatalf("existing connection sees %d assets after Reset, want 0", count)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "EUR"}); err != nil {
		t.Fatalf("CreateAsset after Reset: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := New(s.(*sqliteStore).path, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("New after Reset: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	realm, err := reopened.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatalf("ForRealm after Reset: %v", err)
	}
	assets, err := realm.ListAssets(ctx)
	if err != nil {
		t.Fatalf("ListAssets after reopen: %v", err)
	}
	if len(assets) != 1 || assets[0].Code != "EUR" {
		t.Fatalf("persisted assets after Reset = %+v, want EUR", assets)
	}
}

func TestResetCanceledContextPreservesContents(t *testing.T) {
	t.Parallel()
	s, rs := newTestStore(t)
	if _, err := rs.CreateAsset(context.Background(), domain.Asset{Code: "USD"}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Reset(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Reset canceled context = %v, want context.Canceled", err)
	}
	if _, ok, err := rs.GetAsset(context.Background(), "USD"); err != nil || !ok {
		t.Fatalf("GetAsset after failed Reset: ok=%v err=%v", ok, err)
	}
	temporary, err := filepath.Glob(s.(*sqliteStore).path + ".reset-*")
	if err != nil {
		t.Fatalf("Glob reset files: %v", err)
	}
	if len(temporary) != 0 {
		t.Fatalf("failed Reset left temporary files: %v", temporary)
	}
}

func TestResetCleanupFailureReportsCommitState(t *testing.T) {
	t.Parallel()
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("committed=%t", committed), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s, rs := newTestStore(t)
			accessStore := s.(*sqliteStore)
			session := testSession("reset-cleanup-session", accessTestStart)
			if err := accessStore.CompleteSetupOpen(ctx, accessTestStart); err != nil {
				t.Fatalf("CompleteSetupOpen: %s", redactAccess(t, err))
			}
			enableTokenModeForTest(t, accessStore, session)
			if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "USD"}); err != nil {
				t.Fatalf("CreateAsset: %v", err)
			}
			db := rs.(*realmStore).rawDB()
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatalf("hold SQLite connection: %v", err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			waitCount := db.Stats().WaitCount
			result := make(chan error, 1)
			go func() { result <- s.Reset(ctx) }()

			// Reset waits for the live connection only after closing the migrated
			// temporary database. Block its cleanup without changing that database.
			for db.Stats().WaitCount == waitCount { // Reset queued for a connection.
				select {
				case err := <-result:
					t.Fatalf("Reset returned before queuing for a connection: %v", err)
				default:
				}
				time.Sleep(time.Millisecond)
			}
			temporary, err := filepath.Glob(s.Path() + ".reset-*.db")
			if err != nil || len(temporary) != 1 {
				t.Fatalf("reset temporary databases = %v, error = %v, want one", temporary, err)
			}
			blocker := temporary[0] + "-shm"
			if err := os.Mkdir(blocker, 0o700); err != nil {
				t.Fatalf("create cleanup blocker: %v", err)
			}
			if err := os.WriteFile(filepath.Join(blocker, "keep"), nil, 0o600); err != nil {
				t.Fatalf("populate cleanup blocker: %v", err)
			}
			if committed {
				if err := conn.Close(); err != nil {
					t.Fatalf("release SQLite connection: %v", err)
				}
			} else {
				cancel()
			}
			resetErr := <-result // Reset returned.
			if !committed {
				if err := conn.Close(); err != nil {
					t.Fatalf("close held SQLite connection: %v", err)
				}
			}
			if errors.Is(resetErr, fwstore.ErrResetCommitted) != committed {
				t.Fatalf("Reset error = %v, want committed=%t", resetErr, committed)
			}
			if resetErr == nil || !strings.Contains(resetErr.Error(), "remove reset temporary sqlite") {
				t.Fatalf("Reset error = %v, want cleanup failure", resetErr)
			}
			if !committed && !errors.Is(resetErr, context.Canceled) {
				t.Fatalf("Reset error = %v, want context.Canceled", resetErr)
			}
			_, exists, err := rs.GetAsset(context.Background(), "USD")
			if err != nil || exists == committed {
				t.Fatalf("asset after Reset: exists=%t error=%v, want exists=%t", exists, err, !committed)
			}
			if committed {
				assertSnapshot(t, accessStore.Snapshot(), access.Snapshot{Mode: access.ModeSetup})
				assertStoredMode(t, accessStore, access.ModeSetup)
				if _, err := accessStore.Session(context.Background(), session.IDHash); !errors.Is(err, domain.ErrNotFound) {
					t.Fatalf("Session after committed Reset = %s, want ErrNotFound", redactAccess(t, err))
				}
			} else {
				assertSnapshot(t, accessStore.Snapshot(), fixtureTokenSnapshot())
				assertStoredMode(t, accessStore, access.ModeToken)
				if _, err := accessStore.Session(context.Background(), session.IDHash); err != nil {
					t.Fatalf("Session after uncommitted Reset: %s", redactAccess(t, err))
				}
			}
		})
	}
}

func TestResetDoesNotExposeNilOrUnmigratedDBToReaders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, rs := newTestStore(t)

	done := make(chan struct{})
	errs := make(chan error, 1)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					select {
					case errs <- fmt.Errorf("reader panic: %v", recovered):
					default:
					}
				}
			}()
			for {
				select {
				case <-done:
					return
				default:
				}
				if _, err := rs.ListMarketDataInstances(ctx); err != nil {
					select {
					case errs <- fmt.Errorf("list market-data instances: %w", err):
					default:
					}
					return
				}
				if _, err := rs.ListMcpAccess(ctx); err != nil {
					select {
					case errs <- fmt.Errorf("list mcp access: %w", err):
					default:
					}
					return
				}
			}
		}()
	}

	for i := 0; i < 50; i++ {
		if err := s.Reset(ctx); err != nil {
			close(done)
			wg.Wait()
			t.Fatalf("Reset(%d): %v", i, err)
		}
		select {
		case err := <-errs:
			close(done)
			wg.Wait()
			t.Fatal(err)
		default:
		}
	}
	close(done)
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}
}

func TestExternalIDHelperRoundTrip(t *testing.T) {
	t.Parallel()
	id, err := newExternalID()
	if err != nil {
		t.Fatalf("newExternalID: %v", err)
	}
	if id.IsZero() {
		t.Fatal("newExternalID returned the zero value")
	}
	s := id.String()
	if len(s) != domain.ExternalIDStringLen {
		t.Fatalf("external id string len = %d, want %d", len(s), domain.ExternalIDStringLen)
	}
	parsed, err := domain.ParseExternalID(s)
	if err != nil {
		t.Fatalf("ParseExternalID: %v", err)
	}
	if parsed != id {
		t.Fatalf("round-trip mismatch: %v != %v", parsed, id)
	}

	// Two draws differ with overwhelming probability.
	other, err := newExternalID()
	if err != nil {
		t.Fatalf("newExternalID (second): %v", err)
	}
	if other == id {
		t.Fatal("two external ids collided")
	}
}

func TestAssetRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if err := rs.CreateAssetClass(ctx, domain.AssetClass{Code: "equity", Title: "Equity"}); err != nil {
		t.Fatalf("CreateAssetClass: %v", err)
	}
	asset := domain.Asset{Code: "AAPL", Title: "Apple", AssetClass: "equity"}
	created, err := rs.CreateAsset(ctx, asset)
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if err := domain.ValidateEngineAssetID(created.EngineAssetID); err != nil {
		t.Fatalf("CreateAsset engine id: %v", err)
	}
	asset = created

	got, ok, err := rs.GetAsset(ctx, "AAPL")
	if err != nil || !ok {
		t.Fatalf("GetAsset: ok=%v err=%v", ok, err)
	}
	if got != asset {
		t.Fatalf("GetAsset = %+v, want %+v", got, asset)
	}

	// An unknown class code is rejected: the link is a real foreign key.
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "MSFT", AssetClass: "ghost"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("CreateAsset(unknown class) error = %v, want ErrInvalid", err)
	}

	// Duplicate code is ErrAlreadyExists.
	if _, err := rs.CreateAsset(ctx, asset); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("CreateAsset(dup) error = %v, want ErrAlreadyExists", err)
	}

	// Update mutates title and class in place (no code change).
	asset.Title = "Apple Inc."
	asset.AssetClass = ""
	if _, err := rs.UpdateAsset(ctx, "AAPL", asset); err != nil {
		t.Fatalf("UpdateAsset: %v", err)
	}
	got, _, err = rs.GetAsset(ctx, "AAPL")
	if err != nil {
		t.Fatalf("GetAsset after update: %v", err)
	}
	if got.Title != "Apple Inc." || got.AssetClass != "" {
		t.Fatalf("UpdateAsset result = %+v", got)
	}

	// Update renames the public code; the old code no longer resolves.
	renamed := domain.Asset{Code: "AAPL.US", Title: "Apple Inc."}
	updated, err := rs.UpdateAsset(ctx, "AAPL", renamed)
	if err != nil {
		t.Fatalf("UpdateAsset rename: %v", err)
	}
	if updated.Code != "AAPL.US" || updated.EngineAssetID != asset.EngineAssetID {
		t.Fatalf("UpdateAsset rename result = %+v", updated)
	}
	if _, ok, _ := rs.GetAsset(ctx, "AAPL"); ok {
		t.Fatal("old asset code still resolves after rename")
	}
	if got, ok, _ := rs.GetAsset(ctx, "AAPL.US"); !ok || got.Title != "Apple Inc." {
		t.Fatalf("renamed asset = %+v ok=%v", got, ok)
	}

	// Rename onto an existing code is a conflict.
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "USD"}); err != nil {
		t.Fatalf("CreateAsset USD: %v", err)
	}
	if _, err := rs.UpdateAsset(ctx, "AAPL.US", domain.Asset{Code: "USD"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("UpdateAsset(rename dup) error = %v, want ErrAlreadyExists", err)
	}
	// Rename of a missing asset is ErrNotFound.
	if _, err := rs.UpdateAsset(ctx, "GHOST", domain.Asset{Code: "GHOST2"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("UpdateAsset(missing) error = %v, want ErrNotFound", err)
	}

	// List returns the rows.
	assets, err := rs.ListAssets(ctx)
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	if len(assets) != 2 {
		t.Fatalf("ListAssets len = %d, want 2", len(assets))
	}
	for _, listed := range assets {
		if err := domain.ValidateEngineAssetID(listed.EngineAssetID); err != nil {
			t.Fatalf("ListAssets engine id for %s: %v", listed.Code, err)
		}
	}

	// Delete removes it.
	if err := rs.DeleteAsset(ctx, "AAPL.US", true); err != nil {
		t.Fatalf("DeleteAsset: %v", err)
	}
	if _, ok, _ := rs.GetAsset(ctx, "AAPL.US"); ok {
		t.Fatal("GetAsset after delete returned ok=true")
	}
	// Delete of a missing asset is ErrNotFound.
	if err := rs.DeleteAsset(ctx, "AAPL.US", true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DeleteAsset(missing) error = %v, want ErrNotFound", err)
	}
}

func TestUpdateAssetAllowsCurrencyRenameWithReferences(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, store := newTestStore(t)
	if _, err := store.CreateAsset(ctx, domain.Asset{Code: "USD"}); err != nil {
		t.Fatalf("CreateAsset USD: %v", err)
	}
	if _, err := store.CreateAccount(ctx, domain.Account{
		Code: "direct", Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := store.CreateGroup(ctx, domain.AccountGroup{
		Code: "desk", Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := store.UpdateAsset(
		ctx, "USD", domain.Asset{Code: "USDX"},
	); err != nil {
		t.Fatalf("UpdateAsset currency rename: %v", err)
	}
	account, ok, err := store.GetAccount(ctx, "direct")
	if err != nil || !ok || account.Currency != "USDX" ||
		account.EffectiveCurrency != "USDX" {
		t.Fatalf("direct account after rename = %+v ok=%v err=%v", account, ok, err)
	}
	group, ok, err := store.GetGroup(ctx, "desk")
	if err != nil || !ok || group.Currency != "USDX" {
		t.Fatalf("group after rename = %+v ok=%v err=%v", group, ok, err)
	}
	if err := store.DeleteAsset(ctx, "USDX", true); !errors.Is(err, domain.ErrHasDependents) {
		t.Fatalf("DeleteAsset(currency) = %v, want ErrHasDependents", err)
	}
}

func TestAssetClassRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	class := domain.AssetClass{Code: "equity", Title: "Equity", Notes: "listed shares"}
	if err := rs.CreateAssetClass(ctx, class); err != nil {
		t.Fatalf("CreateAssetClass: %v", err)
	}
	got, ok, err := rs.GetAssetClass(ctx, "equity")
	if err != nil || !ok {
		t.Fatalf("GetAssetClass: ok=%v err=%v", ok, err)
	}
	if got != class {
		t.Fatalf("GetAssetClass = %+v, want %+v", got, class)
	}

	// Duplicate code rejected.
	if err := rs.CreateAssetClass(ctx, class); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("CreateAssetClass(dup) error = %v, want ErrAlreadyExists", err)
	}

	// In-place update mutates title and notes.
	class.Title = "Equities"
	class.Notes = "cash equities"
	updated, err := rs.UpdateAssetClass(ctx, "equity", class)
	if err != nil {
		t.Fatalf("UpdateAssetClass: %v", err)
	}
	if updated.Title != "Equities" || updated.Notes != "cash equities" {
		t.Fatalf("UpdateAssetClass result = %+v", updated)
	}

	list, err := rs.ListAssetClasses(ctx)
	if err != nil {
		t.Fatalf("ListAssetClasses: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("ListAssetClasses len = %d, want 1", len(list))
	}

	// Missing-code update is ErrNotFound.
	if _, err := rs.UpdateAssetClass(ctx, "ghost", domain.AssetClass{Code: "ghost"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("UpdateAssetClass(missing) error = %v, want ErrNotFound", err)
	}

	if err := rs.DeleteAssetClass(ctx, "equity", false); err != nil {
		t.Fatalf("DeleteAssetClass: %v", err)
	}
	if _, ok, _ := rs.GetAssetClass(ctx, "equity"); ok {
		t.Fatal("GetAssetClass after delete returned ok=true")
	}
	if err := rs.DeleteAssetClass(ctx, "equity", false); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DeleteAssetClass(missing) error = %v, want ErrNotFound", err)
	}
}

func TestAssetClassLinkIsForeignKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if err := rs.CreateAssetClass(ctx, domain.AssetClass{Code: "equity"}); err != nil {
		t.Fatalf("CreateAssetClass: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "AAPL", AssetClass: "equity"}); err != nil {
		t.Fatalf("CreateAsset AAPL: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "MSFT", AssetClass: "equity"}); err != nil {
		t.Fatalf("CreateAsset MSFT: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "USD"}); err != nil {
		t.Fatalf("CreateAsset USD: %v", err)
	}

	// A code rename needs no cascade: the class_id foreign key is unchanged, so
	// referencing assets resolve to the new code via the join.
	if _, err := rs.UpdateAssetClass(ctx, "equity", domain.AssetClass{Code: "stock"}); err != nil {
		t.Fatalf("UpdateAssetClass rename: %v", err)
	}
	for _, code := range []string{"AAPL", "MSFT"} {
		asset, _, err := rs.GetAsset(ctx, code)
		if err != nil {
			t.Fatalf("GetAsset %s: %v", code, err)
		}
		if asset.AssetClass != "stock" {
			t.Fatalf("asset %s class = %q, want stock", code, asset.AssetClass)
		}
	}

	// The list row aggregates the asset count for the renamed class.
	page, err := rs.ListAssetClassRows(ctx, fwstore.AssetClassListFilter{})
	if err != nil {
		t.Fatalf("ListAssetClassRows: %v", err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Class.Code != "stock" || page.Rows[0].AssetCount != 2 {
		t.Fatalf("ListAssetClassRows = %+v", page.Rows)
	}

	// Non-forced delete with referencing assets reports dependents.
	if err := rs.DeleteAssetClass(ctx, "stock", false); !errors.Is(err, domain.ErrHasDependents) {
		t.Fatalf("DeleteAssetClass(non-force) error = %v, want ErrHasDependents", err)
	}

	// Forced delete removes the class; ON DELETE SET NULL clears the link.
	if err := rs.DeleteAssetClass(ctx, "stock", true); err != nil {
		t.Fatalf("DeleteAssetClass(force): %v", err)
	}
	asset, _, err := rs.GetAsset(ctx, "AAPL")
	if err != nil {
		t.Fatalf("GetAsset AAPL after force delete: %v", err)
	}
	if asset.AssetClass != "" {
		t.Fatalf("asset class after force delete = %q, want empty", asset.AssetClass)
	}
}

func TestAssetClassListFiltersAndCounts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if err := rs.CreateAssetClass(ctx, domain.AssetClass{Code: "equity", Title: "Equity", Notes: "shares"}); err != nil {
		t.Fatalf("CreateAssetClass equity: %v", err)
	}
	if err := rs.CreateAssetClass(ctx, domain.AssetClass{Code: "fx", Title: "Foreign Exchange", Notes: "currency pairs"}); err != nil {
		t.Fatalf("CreateAssetClass fx: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "AAPL", AssetClass: "equity"}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}

	// Code/title search matches either column.
	page, err := rs.ListAssetClassRows(ctx, fwstore.AssetClassListFilter{
		Code: fwstore.ExactTextMatcher("fx"),
	})
	if err != nil {
		t.Fatalf("ListAssetClassRows code: %v", err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Class.Code != "fx" {
		t.Fatalf("ListAssetClassRows code = %+v", page.Rows)
	}

	// Notes search narrows.
	page, err = rs.ListAssetClassRows(ctx, fwstore.AssetClassListFilter{
		Notes: fwstore.TextMatcher{Fragments: []string{"shares"}},
	})
	if err != nil {
		t.Fatalf("ListAssetClassRows notes: %v", err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Class.Code != "equity" || page.Rows[0].AssetCount != 1 {
		t.Fatalf("ListAssetClassRows notes = %+v", page.Rows)
	}

	// Unfiltered lists both, ordered by code, with per-class asset counts.
	page, err = rs.ListAssetClassRows(ctx, fwstore.AssetClassListFilter{})
	if err != nil {
		t.Fatalf("ListAssetClassRows all: %v", err)
	}
	if page.Total != 2 || len(page.Rows) != 2 {
		t.Fatalf("ListAssetClassRows all total=%d rows=%d", page.Total, len(page.Rows))
	}
	if page.Rows[0].Class.Code != "equity" || page.Rows[0].AssetCount != 1 {
		t.Fatalf("ListAssetClassRows all[0] = %+v", page.Rows[0])
	}
	if page.Rows[1].Class.Code != "fx" || page.Rows[1].AssetCount != 0 {
		t.Fatalf("ListAssetClassRows all[1] = %+v", page.Rows[1])
	}
}

func TestAssetListFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if err := rs.CreateAssetClass(ctx, domain.AssetClass{Code: "equity", Title: "Equity"}); err != nil {
		t.Fatalf("CreateAssetClass equity: %v", err)
	}
	if err := rs.CreateAssetClass(ctx, domain.AssetClass{Code: "crypto", Title: "Crypto"}); err != nil {
		t.Fatalf("CreateAssetClass crypto: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "AAPL", Title: "Apple Inc.", AssetClass: "equity"}); err != nil {
		t.Fatalf("CreateAsset AAPL: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "BTC", Title: "Bitcoin", AssetClass: "crypto"}); err != nil {
		t.Fatalf("CreateAsset BTC: %v", err)
	}

	page, err := rs.ListAssetRows(ctx, fwstore.AssetListFilter{
		Code: fwstore.TextMatcher{Fragments: []string{"Apple"}},
	})
	if err != nil {
		t.Fatalf("ListAssetRows code/title: %v", err)
	}
	if page.Total != 1 || len(page.Rows) != 1 || page.Rows[0].Code != "AAPL" {
		t.Fatalf("code/title filtered page = %+v", page)
	}

	page, err = rs.ListAssetRows(ctx, fwstore.AssetListFilter{
		Class: fwstore.ExactTextMatcher("crypto"),
	})
	if err != nil {
		t.Fatalf("ListAssetRows class: %v", err)
	}
	if page.Total != 1 || len(page.Rows) != 1 || page.Rows[0].Code != "BTC" {
		t.Fatalf("class filtered page = %+v", page)
	}

	page, err = rs.ListAssetRows(ctx, fwstore.AssetListFilter{
		Sort: fwstore.SortSpec{Column: "code"},
		Page: fwstore.PageSpec{Limit: 1, Offset: 1},
	})
	if err != nil {
		t.Fatalf("ListAssetRows page: %v", err)
	}
	if page.Total != 2 || len(page.Rows) != 1 || page.Rows[0].Code != "BTC" {
		t.Fatalf("paged rows = %+v", page)
	}
}

func TestPrincipalRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	p := domain.Principal{Code: "operator", Title: "Desk Operator"}
	if err := rs.CreatePrincipal(ctx, p); err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	got, ok, err := rs.GetPrincipal(ctx, "operator")
	if err != nil || !ok {
		t.Fatalf("GetPrincipal: ok=%v err=%v", ok, err)
	}
	if got != p {
		t.Fatalf("GetPrincipal = %+v, want %+v", got, p)
	}
	if err := rs.CreatePrincipal(ctx, p); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("CreatePrincipal(dup) error = %v, want ErrAlreadyExists", err)
	}
	p.Title = "Senior Operator"
	if err := rs.UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	list, err := rs.ListPrincipals(ctx)
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(list) != 1 || list[0].Title != "Senior Operator" {
		t.Fatalf("ListPrincipals = %+v", list)
	}
	if err := rs.DeletePrincipal(ctx, "operator"); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if err := rs.DeletePrincipal(ctx, "operator"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DeletePrincipal(missing) error = %v, want ErrNotFound", err)
	}
}

func TestGroupRoundTripAndEngineID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	g1, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "alpha", Title: "Alpha"})
	if err != nil {
		t.Fatalf("CreateGroup(alpha): %v", err)
	}
	if err := domain.ValidateEngineGroupID(g1.EngineGroupID); err != nil {
		t.Fatalf("assigned engine group id out of range: %v", err)
	}

	g2, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "beta"})
	if err != nil {
		t.Fatalf("CreateGroup(beta): %v", err)
	}
	if g1.EngineGroupID == g2.EngineGroupID {
		t.Fatalf("engine group ids collided: %d", g1.EngineGroupID)
	}

	// Duplicate code rejected.
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "alpha"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("CreateGroup(dup) error = %v, want ErrAlreadyExists", err)
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: ""}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("CreateGroup(empty) error = %v, want ErrInvalid", err)
	}

	got, ok, err := rs.GetGroup(ctx, "alpha")
	if err != nil || !ok {
		t.Fatalf("GetGroup: ok=%v err=%v", ok, err)
	}
	if got.EngineGroupID != g1.EngineGroupID {
		t.Fatalf("GetGroup engine id = %d, want %d", got.EngineGroupID, g1.EngineGroupID)
	}

	if err := rs.SetGroupNotes(ctx, "alpha", "vip desk"); err != nil {
		t.Fatalf("SetGroupNotes: %v", err)
	}
	if err := rs.SetGroupBlocked(ctx, "alpha", true, "risk review"); err != nil {
		t.Fatalf("SetGroupBlocked: %v", err)
	}
	got, _, _ = rs.GetGroup(ctx, "alpha")
	if got.Notes != "vip desk" || !got.Blocked || got.BlockReason != "risk review" {
		t.Fatalf("group after updates = %+v", got)
	}

	groups, err := rs.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("ListGroups len = %d, want 2", len(groups))
	}

	if err := rs.SetGroupNotes(ctx, "ghost", "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("SetGroupNotes(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := rs.UpdateGroup(ctx, "alpha", domain.AccountGroup{Code: ""}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("UpdateGroup(empty) error = %v, want ErrInvalid", err)
	}
}

func TestAccountRoundTripEngineIDAndGroupLink(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	for _, code := range []string{"EUR", "USD"} {
		if _, err := rs.CreateAsset(ctx, domain.Asset{Code: code}); err != nil {
			t.Fatalf("CreateAsset(%s): %v", code, err)
		}
	}
	if err := rs.SetGroupCurrency(ctx, "", "USD"); err != nil {
		t.Fatalf("SetGroupCurrency(default): %v", err)
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{
		Code: "alpha", Currency: "EUR",
	}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	a1, err := rs.CreateAccount(ctx, domain.Account{
		Code: "acc-1", Title: "Account 1", GroupCode: "alpha", Notes: "n", Pnl: "12.5",
		Blocked: true, BlockReason: "risk",
		PnlHaltReason: domain.PnlHaltReasonMissingAccountCurrency,
	})
	if err != nil {
		t.Fatalf("CreateAccount(acc-1): %v", err)
	}
	if err := domain.ValidateEngineAccountID(a1.EngineAccountID); err != nil {
		t.Fatalf("assigned engine account id out of range: %v", err)
	}
	if a1.Title != "Account 1" || a1.Pnl != "" ||
		a1.PnlHaltReason != domain.PnlHaltReasonMissingAccountCurrency ||
		a1.GroupCode != "alpha" || a1.Notes != "n" ||
		!a1.Blocked || a1.BlockReason != "risk" {
		t.Fatalf("CreateAccount result lost stored fields: %+v", a1)
	}
	if a1.Currency != "" || a1.GroupCurrency != "EUR" ||
		a1.DefaultCurrency != "USD" || a1.EffectiveCurrency != "EUR" ||
		a1.CurrencyOrigin != domain.CurrencyOriginGroup {
		t.Fatalf("CreateAccount result currency cascade = %+v, want group EUR", a1)
	}

	a2, err := rs.CreateAccount(ctx, domain.Account{Code: "acc-2"})
	if err != nil {
		t.Fatalf("CreateAccount(acc-2): %v", err)
	}
	if a1.EngineAccountID == a2.EngineAccountID {
		t.Fatalf("engine account ids collided: %d", a1.EngineAccountID)
	}
	// A fresh account has no P&L value at all: the column is NULL, which reads
	// back as empty, and is never the zero a reported P&L would carry.
	if a2.Pnl != "" || a2.DefaultCurrency != "USD" ||
		a2.EffectiveCurrency != "USD" ||
		a2.CurrencyOrigin != domain.CurrencyOriginDefault {
		t.Fatalf("CreateAccount default-currency result = %+v, want default USD", a2)
	}

	// Read back surfaces the group code, not a surrogate id.
	got, ok, err := rs.GetAccount(ctx, "acc-1")
	if err != nil || !ok {
		t.Fatalf("GetAccount: ok=%v err=%v", ok, err)
	}
	if got.GroupCode != "alpha" {
		t.Fatalf("GetAccount group code = %q, want alpha", got.GroupCode)
	}
	if got.PnlHaltReason != domain.PnlHaltReasonMissingAccountCurrency {
		t.Fatalf("GetAccount pnl halt reason = %q", got.PnlHaltReason)
	}
	if got.EngineAccountID != a1.EngineAccountID {
		t.Fatalf("GetAccount engine id = %d, want %d", got.EngineAccountID, a1.EngineAccountID)
	}

	// acc-2 has no group.
	got2, _, _ := rs.GetAccount(ctx, "acc-2")
	if got2.GroupCode != "" {
		t.Fatalf("acc-2 group code = %q, want empty", got2.GroupCode)
	}

	// Duplicate account code rejected.
	if _, err := rs.CreateAccount(ctx, domain.Account{Code: "acc-1"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("CreateAccount(dup) error = %v, want ErrAlreadyExists", err)
	}

	// Unknown group code on create is ErrInvalid.
	if _, err := rs.CreateAccount(ctx, domain.Account{Code: "acc-3", GroupCode: "ghost"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("CreateAccount(unknown group) error = %v, want ErrInvalid", err)
	}

	// ListGroupAccounts returns only acc-1.
	members, err := rs.ListGroupAccounts(ctx, "alpha")
	if err != nil {
		t.Fatalf("ListGroupAccounts: %v", err)
	}
	if len(members) != 1 || members[0].Code != "acc-1" {
		t.Fatalf("ListGroupAccounts = %+v", members)
	}

	// SetAccountGroup to an unknown group is ErrInvalid; valid clear works.
	if err := rs.SetAccountGroup(ctx, "acc-2", "ghost"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("SetAccountGroup(unknown) error = %v, want ErrInvalid", err)
	}
	if err := rs.SetAccountGroup(ctx, "acc-1", ""); err != nil {
		t.Fatalf("SetAccountGroup(clear): %v", err)
	}
	got, _, _ = rs.GetAccount(ctx, "acc-1")
	if got.GroupCode != "" {
		t.Fatalf("after clear, group code = %q, want empty", got.GroupCode)
	}

	// Block and notes round-trip.
	if err := rs.SetAccountBlocked(ctx, "acc-2", true, "kill"); err != nil {
		t.Fatalf("SetAccountBlocked: %v", err)
	}
	if err := rs.SetAccountNotes(ctx, "acc-2", "watch"); err != nil {
		t.Fatalf("SetAccountNotes: %v", err)
	}
	got2, _, _ = rs.GetAccount(ctx, "acc-2")
	if !got2.Blocked || got2.BlockReason != "kill" || got2.Notes != "watch" {
		t.Fatalf("acc-2 after updates = %+v", got2)
	}

	all, err := rs.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("ListAccounts len = %d, want 2", len(all))
	}

	// Missing account on a setter is ErrNotFound.
	if err := rs.SetAccountNotes(ctx, "ghost", "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("SetAccountNotes(missing) error = %v, want ErrNotFound", err)
	}
}

func TestDeleteGroupDetachesMemberAccount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "alpha"}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{Code: "acc-1", GroupCode: "alpha"}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	if err := rs.DeleteGroup(ctx, "alpha", false); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	account, ok, err := rs.GetAccount(ctx, "acc-1")
	if err != nil || !ok || account.GroupCode != "" {
		t.Fatalf("account after group delete: %+v ok=%v err=%v", account, ok, err)
	}

	if err := rs.DeleteGroup(ctx, "alpha", false); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DeleteGroup(missing) error = %v, want ErrNotFound", err)
	}
}

func TestListAccountRowsFiltersAndCounts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "desk-alpha"}); err != nil {
		t.Fatalf("CreateGroup alpha: %v", err)
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "desk-beta"}); err != nil {
		t.Fatalf("CreateGroup beta: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "AAPL"}); err != nil {
		t.Fatalf("CreateAsset AAPL: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "MSFT"}); err != nil {
		t.Fatalf("CreateAsset MSFT: %v", err)
	}
	for _, account := range []domain.Account{
		{
			Code:      "acc_%_alpha",
			GroupCode: "desk-alpha",
			Notes:     "primary equity desk",
		},
		{
			Code:        "acc-star-beta",
			GroupCode:   "desk-beta",
			Blocked:     true,
			BlockReason: "risk halt",
		},
		{Code: "cash-default", Notes: "cash desk"},
	} {
		if _, err := rs.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
	}
	now := time.Now().UTC()
	for _, balance := range []domain.Balance{
		{Account: "acc_%_alpha", Asset: "AAPL", UpdatedAt: now},
		{Account: "acc_%_alpha", Asset: "MSFT", UpdatedAt: now},
		{Account: "acc-star-beta", Asset: "AAPL", UpdatedAt: now},
	} {
		if err := rs.UpsertBalance(ctx, balance); err != nil {
			t.Fatalf("UpsertBalance %+v: %v", balance, err)
		}
	}

	rows, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		Code: fwstore.TextMatcher{Fragments: []string{"acc_%"}},
	})
	if err != nil {
		t.Fatalf("ListAccountRows code literal: %v", err)
	}
	if got := accountRowCodes(rows.Rows); len(got) != 1 || got[0] != "acc_%_alpha" {
		t.Fatalf("code literal rows = %v, want [acc_%%_alpha]", got)
	}
	if rows.Rows[0].PositionCount != 2 {
		t.Fatalf("position count = %d, want 2", rows.Rows[0].PositionCount)
	}

	group := "desk-beta"
	zero := 0
	rows, err = rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		GroupCode:   &group,
		Status:      fwstore.StatusFilterBlocked,
		BlockReason: fwstore.TextMatcher{Fragments: []string{"risk"}},
		Position: fwstore.CountRangeFilter{
			Min:          &zero,
			MinExclusive: true,
		},
	})
	if err != nil {
		t.Fatalf("ListAccountRows combined: %v", err)
	}
	if got := accountRowCodes(rows.Rows); len(got) != 1 || got[0] != "acc-star-beta" {
		t.Fatalf("combined rows = %v, want [acc-star-beta]", got)
	}

	ungrouped := ""
	rows, err = rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		GroupCode: &ungrouped,
		Position: fwstore.CountRangeFilter{
			Min: &zero,
			Max: &zero,
		},
	})
	if err != nil {
		t.Fatalf("ListAccountRows ungrouped no positions: %v", err)
	}
	if got := accountRowCodes(rows.Rows); len(got) != 1 || got[0] != "cash-default" {
		t.Fatalf("ungrouped rows = %v, want [cash-default]", got)
	}

	two := 2
	rows, err = rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		Position: fwstore.CountRangeFilter{
			Min: &two,
			Max: &two,
		},
	})
	if err != nil {
		t.Fatalf("ListAccountRows position range: %v", err)
	}
	if got := accountRowCodes(rows.Rows); len(got) != 1 || got[0] != "acc_%_alpha" {
		t.Fatalf("position range rows = %v, want [acc_%%_alpha]", got)
	}
}

// The engine rejects every order from a member of a blocked group, so the
// account status axis must resolve the group tier too: a member of a blocked
// group is blocked, not active.
func TestListAccountRowsStatusFilterIsEffective(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "desk"}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	for _, account := range []domain.Account{
		{Code: "group-member", GroupCode: "desk"},
		{Code: "own-block", Blocked: true, BlockReason: "risk halt"},
		{Code: "clear"},
	} {
		if _, err := rs.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
	}
	if err := rs.SetGroupBlocked(ctx, "desk", true, "desk halt"); err != nil {
		t.Fatalf("SetGroupBlocked: %v", err)
	}

	blocked, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		Status: fwstore.StatusFilterBlocked,
	})
	if err != nil {
		t.Fatalf("ListAccountRows blocked: %v", err)
	}
	got := accountRowCodes(blocked.Rows)
	slices.Sort(got)
	if !slices.Equal(got, []string{"group-member", "own-block"}) {
		t.Fatalf("blocked rows = %v, want [group-member own-block]", got)
	}
	if blocked.Total != 2 {
		t.Fatalf("blocked total = %d, want 2", blocked.Total)
	}

	active, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		Status: fwstore.StatusFilterActive,
	})
	if err != nil {
		t.Fatalf("ListAccountRows active: %v", err)
	}
	if got := accountRowCodes(active.Rows); !slices.Equal(got, []string{"clear"}) {
		t.Fatalf("active rows = %v, want [clear]", got)
	}
	if active.Total != 1 {
		t.Fatalf("active total = %d, want 1", active.Total)
	}
}

// TestListAccountRowsBlockReasonFilterIsEffective holds the reason axis to the
// same effective join as the status axis. The account DTO publishes the group's
// reason for a group-blocked member, so a filter on that exact text must return
// the row that displays it.
func TestListAccountRowsBlockReasonFilterIsEffective(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "desk"}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	for _, account := range []domain.Account{
		{Code: "group-member", GroupCode: "desk"},
		{Code: "own-block", Blocked: true, BlockReason: "risk halt"},
		{Code: "clear"},
	} {
		if _, err := rs.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
	}
	if err := rs.SetGroupBlocked(ctx, "desk", true, "desk halt"); err != nil {
		t.Fatalf("SetGroupBlocked: %v", err)
	}

	page, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		BlockReason: fwstore.ExactTextMatcher("desk halt"),
	})
	if err != nil {
		t.Fatalf("ListAccountRows group reason: %v", err)
	}
	if got := accountRowCodes(page.Rows); !slices.Equal(got, []string{"group-member"}) {
		t.Fatalf("group reason rows = %v, want [group-member]", got)
	}
	if page.Total != 1 {
		t.Fatalf("group reason total = %d, want 1", page.Total)
	}

	// The account's own block still wins attribution, as in the domain.
	page, err = rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		BlockReason: fwstore.ExactTextMatcher("risk halt"),
	})
	if err != nil {
		t.Fatalf("ListAccountRows own reason: %v", err)
	}
	if got := accountRowCodes(page.Rows); !slices.Equal(got, []string{"own-block"}) {
		t.Fatalf("own reason rows = %v, want [own-block]", got)
	}
}

func TestListRowsMatchTitleAndGroupCode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{
		Code:  "g-eq",
		Title: "Equity Desk",
	}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{
		Code:      "acc-1",
		Title:     "Alpha Trader",
		GroupCode: "g-eq",
	}); err != nil {
		t.Fatalf("CreateAccount acc-1: %v", err)
	}
	if _, err := rs.CreateAccount(ctx, domain.Account{Code: "acc-2"}); err != nil {
		t.Fatalf("CreateAccount acc-2: %v", err)
	}

	// Account code search also matches the title.
	rows, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		Code: fwstore.TextMatcher{Fragments: []string{"Trader"}},
	})
	if err != nil {
		t.Fatalf("ListAccountRows title: %v", err)
	}
	if got := accountRowCodes(rows.Rows); len(got) != 1 || got[0] != "acc-1" {
		t.Fatalf("title match rows = %v, want [acc-1]", got)
	}

	// Exact group code narrows accounts by their assigned group.
	groupCode := "g-eq"
	rows, err = rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		GroupCode: &groupCode,
	})
	if err != nil {
		t.Fatalf("ListAccountRows group code: %v", err)
	}
	if got := accountRowCodes(rows.Rows); len(got) != 1 || got[0] != "acc-1" {
		t.Fatalf("group code rows = %v, want [acc-1]", got)
	}

	// Group list code search also matches the group title.
	groupPage, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Code: fwstore.TextMatcher{Fragments: []string{"Equity"}},
	})
	if err != nil {
		t.Fatalf("ListGroupRows title: %v", err)
	}
	if got := groupRowCodes(groupPage.Rows); len(got) != 1 || got[0] != "g-eq" {
		t.Fatalf("group title rows = %v, want [g-eq]", got)
	}

	// Group account-count range selects groups by their member count: g-eq has
	// one account, so a two-account floor excludes it.
	two := 2
	groupPage, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Account: fwstore.CountRangeFilter{Min: &two},
	})
	if err != nil {
		t.Fatalf("ListGroupRows account range: %v", err)
	}
	if got := groupRowCodes(groupPage.Rows); len(got) != 0 {
		t.Fatalf("account range rows = %v, want []", got)
	}
	one := 1
	groupPage, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Code:    fwstore.TextMatcher{Fragments: []string{"g-eq"}},
		Account: fwstore.CountRangeFilter{Min: &one},
	})
	if err != nil {
		t.Fatalf("ListGroupRows account range floor: %v", err)
	}
	if got := groupRowCodes(groupPage.Rows); len(got) != 1 || got[0] != "g-eq" {
		t.Fatalf("account range floor rows = %v, want [g-eq]", got)
	}
}

func TestListGroupRowsFiltersAndCounts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)
	zero := 0

	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{
		Code:  "desk-alpha",
		Notes: "primary group",
	}); err != nil {
		t.Fatalf("CreateGroup alpha: %v", err)
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{
		Code:        "desk-beta",
		Blocked:     true,
		BlockReason: "risk halt",
	}); err != nil {
		t.Fatalf("CreateGroup beta: %v", err)
	}
	if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: "empty"}); err != nil {
		t.Fatalf("CreateGroup empty: %v", err)
	}
	if _, err := rs.CreateAsset(ctx, domain.Asset{Code: "AAPL"}); err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	for _, account := range []domain.Account{
		{Code: "acc-alpha-1", GroupCode: "desk-alpha"},
		{Code: "acc-alpha-2", GroupCode: "desk-alpha"},
		{Code: "acc-beta-1", GroupCode: "desk-beta"},
		{Code: "acc-default"},
	} {
		if _, err := rs.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
	}
	now := time.Now().UTC()
	if err := rs.UpsertBalance(ctx, domain.Balance{
		Account: "acc-alpha-1", Asset: "AAPL", UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertBalance alpha: %v", err)
	}
	if err := rs.UpsertBalance(ctx, domain.Balance{
		Account: "acc-default", Asset: "AAPL", UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertBalance default: %v", err)
	}

	page, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{})
	if err != nil {
		t.Fatalf("ListGroupRows all: %v", err)
	}
	defaultRow, ok := findGroupRow(page.Rows, "")
	if !ok {
		t.Fatalf("default group row missing from %v", groupRowCodes(page.Rows))
	}
	if defaultRow.AccountCount != 1 || defaultRow.PositionCount != 1 {
		t.Fatalf(
			"default counts = accounts %d positions %d, want 1/1",
			defaultRow.AccountCount, defaultRow.PositionCount,
		)
	}
	// Total counts the three real groups; the synthetic default is excluded.
	if page.Total != 3 {
		t.Fatalf("total = %d, want 3", page.Total)
	}
	// The default group is pinned first on the first page.
	if page.Rows[0].Group.Code != "" {
		t.Fatalf("default group not pinned first: %v", groupRowCodes(page.Rows))
	}

	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Code:    fwstore.TextMatcher{Fragments: []string{"desk", "alpha"}},
		Account: fwstore.CountRangeFilter{Min: &zero, MinExclusive: true},
		Position: fwstore.CountRangeFilter{
			Min:          &zero,
			MinExclusive: true,
		},
	})
	if err != nil {
		t.Fatalf("ListGroupRows alpha: %v", err)
	}
	if got := groupRowCodes(page.Rows); len(got) != 1 || got[0] != "desk-alpha" {
		t.Fatalf("alpha rows = %v, want [desk-alpha]", got)
	}
	if page.Rows[0].AccountCount != 2 || page.Rows[0].PositionCount != 1 {
		t.Fatalf(
			"alpha counts = accounts %d positions %d, want 2/1",
			page.Rows[0].AccountCount, page.Rows[0].PositionCount,
		)
	}
	if page.Total != 1 {
		t.Fatalf("alpha total = %d, want 1", page.Total)
	}

	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Status:      fwstore.StatusFilterBlocked,
		BlockReason: fwstore.TextMatcher{Fragments: []string{"risk"}},
		Account:     fwstore.CountRangeFilter{Min: &zero, MinExclusive: true},
	})
	if err != nil {
		t.Fatalf("ListGroupRows blocked notes: %v", err)
	}
	if got := groupRowCodes(page.Rows); len(got) != 1 || got[0] != "desk-beta" {
		t.Fatalf("blocked rows = %v, want [desk-beta]", got)
	}

	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Account: fwstore.CountRangeFilter{Min: &zero, Max: &zero},
	})
	if err != nil {
		t.Fatalf("ListGroupRows no accounts: %v", err)
	}
	if got := groupRowCodes(page.Rows); len(got) != 1 || got[0] != "empty" {
		t.Fatalf("empty rows = %v, want [empty]", got)
	}

	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Code: fwstore.TextMatcher{Fragments: []string{"desk"}},
	})
	if err != nil {
		t.Fatalf("ListGroupRows code filter: %v", err)
	}
	if got := groupRowCodes(page.Rows); slices.Contains(got, "") {
		t.Fatalf("default row bypassed code filter: %v", got)
	}

	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{Status: fwstore.StatusFilterBlocked})
	if err != nil {
		t.Fatalf("ListGroupRows blocked filter: %v", err)
	}
	if got := groupRowCodes(page.Rows); slices.Contains(got, "") {
		t.Fatalf("default row bypassed blocked filter: %v", got)
	}

	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		BlockReason: fwstore.TextMatcher{Fragments: []string{"risk"}},
	})
	if err != nil {
		t.Fatalf("ListGroupRows notes filter: %v", err)
	}
	if got := groupRowCodes(page.Rows); slices.Contains(got, "") {
		t.Fatalf("default row bypassed notes filter: %v", got)
	}
}

func TestListGroupRowsSortAndPage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	// Three real groups with distinct account counts so an accountCount sort has
	// a deterministic order independent of code.
	for _, group := range []domain.AccountGroup{
		{Code: "desk-bravo"},
		{Code: "desk-alpha"},
		{Code: "desk-charlie"},
	} {
		if _, err := rs.CreateGroup(ctx, group); err != nil {
			t.Fatalf("CreateGroup %s: %v", group.Code, err)
		}
	}
	for _, account := range []domain.Account{
		{Code: "acc-a1", GroupCode: "desk-alpha"},
		{Code: "acc-a2", GroupCode: "desk-alpha"},
		{Code: "acc-b1", GroupCode: "desk-bravo"},
		{Code: "acc-ungrouped"},
	} {
		if _, err := rs.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
	}

	// Descending code sort: the default group still pins first; the real groups
	// follow in descending code order.
	page, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Sort: fwstore.SortSpec{Column: "code", Descending: true},
	})
	if err != nil {
		t.Fatalf("ListGroupRows sort desc: %v", err)
	}
	if got := groupRowCodes(page.Rows); !slices.Equal(
		got, []string{"", "desk-charlie", "desk-bravo", "desk-alpha"},
	) {
		t.Fatalf("code desc order = %v", got)
	}
	if page.Total != 3 {
		t.Fatalf("total = %d, want 3", page.Total)
	}

	// accountCount ascending: charlie(0) < bravo(1) < alpha(2); default pinned.
	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Sort: fwstore.SortSpec{Column: "accountCount"},
	})
	if err != nil {
		t.Fatalf("ListGroupRows sort accountCount: %v", err)
	}
	if got := groupRowCodes(page.Rows); !slices.Equal(
		got, []string{"", "desk-charlie", "desk-bravo", "desk-alpha"},
	) {
		t.Fatalf("accountCount asc order = %v", got)
	}

	// First page: default group plus the first real group; Total still 3.
	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Page: fwstore.PageSpec{Limit: 1, Offset: 0},
	})
	if err != nil {
		t.Fatalf("ListGroupRows page 0: %v", err)
	}
	if got := groupRowCodes(page.Rows); !slices.Equal(got, []string{"", "desk-alpha"}) {
		t.Fatalf("page 0 = %v, want [\"\" desk-alpha]", got)
	}
	if page.Total != 3 {
		t.Fatalf("page 0 total = %d, want 3", page.Total)
	}

	// Second page (offset 1): default group excluded, real groups continue from
	// the offset window.
	page, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Page: fwstore.PageSpec{Limit: 1, Offset: 1},
	})
	if err != nil {
		t.Fatalf("ListGroupRows page 1: %v", err)
	}
	if got := groupRowCodes(page.Rows); !slices.Equal(got, []string{"desk-bravo"}) {
		t.Fatalf("page 1 = %v, want [desk-bravo]", got)
	}
	if page.Total != 3 {
		t.Fatalf("page 1 total = %d, want 3", page.Total)
	}
}

// TestListRowsVenueAccess pins the account and group list venue access flag,
// its sort key and the venue filter to one definition: an account's own grant
// or its current group's, and a group's own grant. A grant on a disabled
// connection still counts.
func TestListRowsVenueAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t)

	for _, code := range []string{"desk-granted", "desk-plain"} {
		if _, err := rs.CreateGroup(ctx, domain.AccountGroup{Code: code}); err != nil {
			t.Fatalf("CreateGroup %s: %v", code, err)
		}
	}
	for _, account := range []domain.Account{
		{Code: "acc-own"},
		{Code: "acc-via-group", GroupCode: "desk-granted"},
		{Code: "acc-both", GroupCode: "desk-granted"},
		{Code: "acc-plain", GroupCode: "desk-plain"},
		{Code: "acc-ungrouped"},
	} {
		if _, err := rs.CreateAccount(ctx, account); err != nil {
			t.Fatalf("CreateAccount %s: %v", account.Code, err)
		}
	}
	connections := make(map[string]domain.ExternalID)
	for _, tc := range []struct {
		label   string
		enabled bool
	}{
		{label: "enabled", enabled: true},
		{label: "disabled", enabled: false},
		{label: "ungranted", enabled: true},
	} {
		connection, err := rs.CreateTradingConnection(ctx, domain.TradingConnection{
			Provider:      domain.TradingProviderAlpaca,
			Label:         tc.label,
			VenueIdentity: tc.label,
			Mode:          domain.TradingModePaper,
			Credentials:   `{}`,
			Enabled:       tc.enabled,
		})
		if err != nil {
			t.Fatalf("CreateTradingConnection(%s): %v", tc.label, err)
		}
		connections[tc.label] = connection.ExternalID
	}
	for _, access := range []domain.TradingAccess{
		{Account: "acc-own", Connection: connections["enabled"]},
		{Account: "acc-both", Connection: connections["enabled"]},
		{AccountGroup: "desk-granted", Connection: connections["disabled"]},
	} {
		if err := rs.PutTradingAccess(ctx, access); err != nil {
			t.Fatalf("PutTradingAccess(%s): %v", access.SubjectLabel(), err)
		}
	}

	all, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{})
	if err != nil {
		t.Fatalf("ListAccountRows: %v", err)
	}
	wantAccess := map[string]bool{
		"acc-own": true, "acc-via-group": true, "acc-both": true,
		"acc-plain": false, "acc-ungrouped": false,
	}
	for _, row := range all.Rows {
		code := row.Account.Code.String()
		if row.VenueAccess != wantAccess[code] {
			t.Fatalf("%s VenueAccess = %v, want %v", code, row.VenueAccess, wantAccess[code])
		}
		grants, err := rs.ListTradingAccess(ctx, row.Account.Code)
		if err != nil {
			t.Fatalf("ListTradingAccess(%s): %v", code, err)
		}
		if row.VenueAccess != (len(grants) > 0) {
			t.Fatalf("%s VenueAccess = %v, ListTradingAccess has %d grants",
				code, row.VenueAccess, len(grants))
		}
	}

	connectionFilter := func(label string) fwstore.VenueFilter {
		return fwstore.VenueFilter{
			Mode: fwstore.VenueFilterConnection, ConnectionID: connections[label],
		}
	}
	for _, tc := range []struct {
		name   string
		filter fwstore.VenueFilter
		want   string
	}{
		{name: "any", filter: fwstore.VenueFilter{Mode: fwstore.VenueFilterAny},
			want: "acc-both,acc-own,acc-via-group"},
		{name: "none", filter: fwstore.VenueFilter{Mode: fwstore.VenueFilterNone},
			want: "acc-plain,acc-ungrouped"},
		{name: "own grants", filter: connectionFilter("enabled"),
			want: "acc-both,acc-own"},
		{name: "group grant", filter: connectionFilter("disabled"),
			want: "acc-both,acc-via-group"},
		{name: "ungranted", filter: connectionFilter("ungranted"), want: ""},
		{name: "unknown connection", filter: fwstore.VenueFilter{
			Mode: fwstore.VenueFilterConnection, ConnectionID: "unknown",
		}, want: ""},
	} {
		page, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{Venue: tc.filter})
		if err != nil {
			t.Fatalf("ListAccountRows(%s): %v", tc.name, err)
		}
		if got := strings.Join(accountRowCodes(page.Rows), ","); got != tc.want {
			t.Fatalf("ListAccountRows(%s) = %q, want %q", tc.name, got, tc.want)
		}
		if page.Total != len(page.Rows) {
			t.Fatalf("ListAccountRows(%s) total = %d, want %d", tc.name, page.Total, len(page.Rows))
		}
	}
	paged, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
		Venue: fwstore.VenueFilter{Mode: fwstore.VenueFilterAny},
		Page:  fwstore.PageSpec{Limit: 1, Offset: 1},
	})
	if err != nil {
		t.Fatalf("ListAccountRows(any, paged): %v", err)
	}
	if got := strings.Join(accountRowCodes(paged.Rows), ","); got != "acc-own" || paged.Total != 3 {
		t.Fatalf("ListAccountRows(any, paged) = %q total %d, want acc-own total 3", got, paged.Total)
	}

	for _, tc := range []struct {
		descending bool
		want       string
	}{
		{want: "acc-plain,acc-ungrouped,acc-own,acc-via-group,acc-both"},
		{descending: true, want: "acc-both,acc-via-group,acc-own,acc-ungrouped,acc-plain"},
	} {
		page, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{
			Sort: fwstore.SortSpec{Column: "venueAccess", Descending: tc.descending},
		})
		if err != nil {
			t.Fatalf("ListAccountRows(sort venueAccess, desc=%v): %v", tc.descending, err)
		}
		if got := strings.Join(accountRowCodes(page.Rows), ","); got != tc.want {
			t.Fatalf("sort venueAccess desc=%v = %q, want %q", tc.descending, got, tc.want)
		}
	}

	groups, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{})
	if err != nil {
		t.Fatalf("ListGroupRows: %v", err)
	}
	wantGroupAccess := map[string]bool{"": false, "desk-granted": true, "desk-plain": false}
	if len(groups.Rows) != len(wantGroupAccess) {
		t.Fatalf("ListGroupRows codes = %v", groupRowCodes(groups.Rows))
	}
	for _, row := range groups.Rows {
		if row.VenueAccess != wantGroupAccess[row.Group.Code] {
			t.Fatalf("group %q VenueAccess = %v, want %v",
				row.Group.Code, row.VenueAccess, wantGroupAccess[row.Group.Code])
		}
	}
	for _, tc := range []struct {
		name      string
		filter    fwstore.VenueFilter
		want      string
		wantTotal int
	}{
		{name: "any", filter: fwstore.VenueFilter{Mode: fwstore.VenueFilterAny},
			want: "desk-granted", wantTotal: 1},
		// The default group is never granted, so none selects it; it stays out
		// of Total, which counts real groups.
		{name: "none", filter: fwstore.VenueFilter{Mode: fwstore.VenueFilterNone},
			want: ",desk-plain", wantTotal: 1},
		{name: "group grant", filter: connectionFilter("disabled"),
			want: "desk-granted", wantTotal: 1},
		// Account grants do not make a group's own access.
		{name: "account grants only", filter: connectionFilter("enabled"),
			want: "", wantTotal: 0},
	} {
		page, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{Venue: tc.filter})
		if err != nil {
			t.Fatalf("ListGroupRows(%s): %v", tc.name, err)
		}
		if got := strings.Join(groupRowCodes(page.Rows), ","); got != tc.want {
			t.Fatalf("ListGroupRows(%s) = %q, want %q", tc.name, got, tc.want)
		}
		if page.Total != tc.wantTotal {
			t.Fatalf("ListGroupRows(%s) total = %d, want %d", tc.name, page.Total, tc.wantTotal)
		}
	}
	sorted, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Sort: fwstore.SortSpec{Column: "venueAccess", Descending: true},
	})
	if err != nil {
		t.Fatalf("ListGroupRows(sort venueAccess): %v", err)
	}
	// The default group stays pinned first, outside the real-group sort.
	if got := strings.Join(groupRowCodes(sorted.Rows), ","); got != ",desk-granted,desk-plain" {
		t.Fatalf("group sort venueAccess desc = %q", got)
	}
	sorted, err = rs.ListGroupRows(ctx, fwstore.GroupListFilter{
		Sort: fwstore.SortSpec{Column: "venueAccess"},
	})
	if err != nil {
		t.Fatalf("ListGroupRows(sort venueAccess asc): %v", err)
	}
	if got := strings.Join(groupRowCodes(sorted.Rows), ","); got != ",desk-plain,desk-granted" {
		t.Fatalf("group sort venueAccess asc = %q", got)
	}

	for _, filter := range []fwstore.VenueFilter{
		{Mode: fwstore.VenueFilterConnection},
		{ConnectionID: connections["enabled"]},
		{Mode: "bogus"},
	} {
		if _, err := rs.ListAccountRows(ctx, fwstore.AccountListFilter{Venue: filter}); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("ListAccountRows(%+v) error = %v, want ErrInvalid", filter, err)
		}
		if _, err := rs.ListGroupRows(ctx, fwstore.GroupListFilter{Venue: filter}); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("ListGroupRows(%+v) error = %v, want ErrInvalid", filter, err)
		}
	}
}

func accountRowCodes(rows []fwstore.AccountListRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Account.Code.String())
	}
	return out
}

func groupRowCodes(rows []fwstore.GroupListRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Group.Code)
	}
	return out
}

func findGroupRow(rows []fwstore.GroupListRow, code string) (fwstore.GroupListRow, bool) {
	for _, row := range rows {
		if row.Group.Code == code {
			return row, true
		}
	}
	return fwstore.GroupListRow{}, false
}

func TestNewRefusesResolvedQuestionMark(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("question mark is not a Windows filename")
	}
	dir := filepath.Join(t.TempDir(), "data?private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := New(filepath.Join(alias, "officer.db"), domain.DefaultRealm, WithExclusiveAccess()); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("error = %v", err)
	}
	t.Chdir(dir)
	if _, err := New("cwd.db", domain.DefaultRealm); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("working directory error = %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("created files: %v, %v", entries, err)
	}
	file := filepath.Join(dir, "existing.db")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "db")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := New(link, domain.DefaultRealm); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("symlink error = %v", err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0644 {
		t.Fatalf("file modified: %v %v", info, err)
	}
}
