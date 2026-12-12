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
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.openpit.dev/officer/framework/alerts"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/migration"
	"go.openpit.dev/officer/framework/secret"
	fwstore "go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/framework/store/schema"
	"go.openpit.dev/officer/internal/access"

	"go.openpit.dev/officer/internal/store/relational"
	sqlitedriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const driverName = "sqlite"

// Compile-time assertions that the SQLite connector satisfies both framework
// seams and is the application's access store.
var (
	_ fwstore.Store      = (*sqliteStore)(nil)
	_ fwstore.RealmStore = (*realmStore)(nil)
	_ access.Store       = (*sqliteStore)(nil)
)

// sqliteStore is the SQLite-backed Store. It is single-realm: it serves exactly
// one realm and rejects any other realm id. Safe for concurrent use: all
// mutations go through database/sql which pools a single connection.
type sqliteStore struct {
	validateAlert         func(alerts.Event) error
	executionPolicyLookup domain.ExecutionPolicyProviderLookup
	db                    atomic.Pointer[sql.DB]
	enumCodes             atomic.Pointer[enumDictionaries]
	configuredMasterKey   *secret.MasterKey
	sealer                atomic.Pointer[secret.MasterKey]
	dialect               sqliteDialect
	path                  string
	databaseFile          string
	realm                 domain.RealmID
	preMigrationCopy      bool
	exclusiveAccess       bool
	ownership             *os.File

	// accessSnapshot is the access state the live database last committed;
	// Migrate publishes the first one.
	accessSnapshot atomic.Pointer[access.Snapshot]
	// accessMu orders every write that changes the access snapshot, and the
	// database swap of Reset, with the publication of the snapshot it
	// leaves, so the published snapshot is always the last one committed.
	// A writer resolves the database only once it holds accessMu.
	accessMu sync.Mutex
	// Serialises alert handlers across realm handles without holding the sole
	// SQL connection while a domain handler calls back into the store.
	alertResolutionMu sync.Mutex

	mu        sync.Mutex
	reachable bool
}

func (s *sqliteStore) BindExecutionPolicyProviders(classifier domain.ExecutionPolicyProviderLookup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if classifier == nil {
		return errors.New("store: nil execution-policy provider lookup")
	}
	if s.executionPolicyLookup != nil {
		return errors.New("store: execution-policy provider lookup already bound")
	}
	s.executionPolicyLookup = classifier
	return nil
}

func (s *sqliteStore) executionPolicyProviders() (domain.ExecutionPolicyProviderLookup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.executionPolicyLookup == nil {
		return nil, errors.New("store: execution-policy provider lookup is not bound")
	}
	return s.executionPolicyLookup, nil
}

// Option customizes a SQLite store instance.
type Option func(*sqliteStore)

// WithExclusiveAccess reserves the database for the lifetime of an Officer
// host. A snapshot reader does not own an engine and needs no such reservation.
func WithExclusiveAccess() Option {
	return func(s *sqliteStore) { s.exclusiveAccess = true }
}

// WithMasterKey records the master key considered by the migration-time secret
// state machine.
func WithMasterKey(key secret.MasterKey) Option {
	return func(s *sqliteStore) {
		keyCopy := key
		s.configuredMasterKey = &keyCopy
	}
}

// WithPreMigrationCopy requires a SQLite copy beside an existing database
// before Migrate applies pending migrations. Reset does not take a copy.
func WithPreMigrationCopy() Option {
	return func(s *sqliteStore) { s.preMigrationCopy = true }
}

// New opens (creating if absent) the SQLite database at path and binds the
// single-realm connector to realm. An empty or invalid realm is rejected with
// an error wrapping domain.ErrInvalid before the database is opened. The caller
// must run Migrate before any read or write, then obtain the RealmStore from
// ForRealm with the same realm. Close releases the underlying connection pool.
// Complete enum dictionaries are loaded on open. Missing tables or codes with free
// stable IDs leave them unavailable until Migrate seeds and verifies them. Codes
// under wrong IDs or stable IDs held by other codes are errors.
//
// The connection uses the original query. Path preserves the operator's name.
// Ownership and temporary files use the resolved file without driver options.
func New(
	path string, realm domain.RealmID, opts ...Option,
) (fwstore.Store, error) {
	if err := domain.ValidateRealmID(realm); err != nil {
		return nil, fmt.Errorf("store: bind realm: %w", err)
	}
	file, err := DatabaseFilePath(path)
	if err != nil {
		return nil, err
	}
	absolute, err := absoluteDatabasePath(path)
	if err != nil {
		return nil, err
	}
	resolved, err := resolveDatabaseFile(path)
	if err != nil {
		return nil, err
	}
	if err := ensurePrivateDatabaseFile(resolved); err != nil {
		return nil, fmt.Errorf("store: open sqlite at %q: %w", resolved, err)
	}
	s := &sqliteStore{
		dialect:      sqliteDialect{},
		path:         absolute,
		databaseFile: resolved,
		realm:        realm,
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.exclusiveAccess {
		s.ownership, err = openOwnershipFile(resolved)
		if err != nil {
			return nil, fmt.Errorf("store: open database lock at %q: %w", resolved, err)
		}
		if err := lockDatabase(s.ownership); err != nil {
			return nil, errors.Join(fmt.Errorf("store: %q: %w", resolved, err), s.ownership.Close())
		}
	}
	db, err := connectSQLite(resolved + strings.TrimPrefix(path, file))
	if err != nil {
		if s.ownership != nil {
			err = errors.Join(err, s.ownership.Close())
		}
		return nil, fmt.Errorf("store: open sqlite at %q: %w", resolved, err)
	}
	s.db.Store(db)
	if dictionaries, err := loadEnumDictionaries(context.Background(), db); err == nil {
		s.enumCodes.Store(dictionaries)
	} else if !isSQLiteMissingTable(err) && !errors.Is(err, errEnumDictionaryCodeMissing) {
		err = errors.Join(err, s.Close())
		return nil, fmt.Errorf("store: load enum dictionaries: %w", err)
	}
	return s, nil
}

// absoluteDatabasePath keeps the operator's name: symlinks stay unresolved.
// Pre-migration copies carry this name.
func absoluteDatabasePath(path string) (string, error) {
	file, err := DatabaseFilePath(path)
	if err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(file)
	if err != nil {
		return "", fmt.Errorf("store: absolute database path: %w", err)
	}
	return absolute, nil
}

func resolveDatabaseFile(path string) (string, error) {
	file, err := DatabaseFilePath(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(file)
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(file); errors.Is(statErr, os.ErrNotExist) {
			parent, base := filepath.Split(file)
			if parent == "" {
				parent = "."
			}
			parent, err = filepath.EvalSymlinks(parent)
			if err == nil {
				resolved = filepath.Join(parent, base)
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("store: resolve database path: %w", err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("store: absolute database path: %w", err)
	}
	if strings.Contains(resolved, "?") {
		return "", fmt.Errorf("store: resolved database path %q contains '?': %w", resolved, domain.ErrInvalid)
	}
	return resolved, nil
}

// DatabaseFilePath returns the file SQLite opens for a store path: the path up
// to a "?" query, which the driver strips before opening it. An empty name, an
// in-memory database and a "file:" URI name no file the store can keep
// private, and are errors.
func DatabaseFilePath(path string) (string, error) {
	name, _, _ := strings.Cut(path, "?")
	if name == "" || name == ":memory:" || strings.HasPrefix(name, "file:") {
		return "", fmt.Errorf("store: database path %q is not a file path", path)
	}
	return name, nil
}

// openSQLiteDB makes the database file at path and its sidecars private, then
// opens it.
func openSQLiteDB(path string) (*sql.DB, error) {
	file, err := DatabaseFilePath(path)
	if err != nil {
		return nil, err
	}
	if err := ensurePrivateDatabaseFile(file); err != nil {
		return nil, err
	}
	return connectSQLite(path)
}

func connectSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open(driverName, sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	// Single open connection avoids "database is locked" under SQLite's file
	// locking. The DSN turns foreign-key enforcement on for every connection.
	db.SetMaxOpenConns(1)
	return db, nil
}

func sqliteDSN(path string) string {
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	return path + separator + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
}

// ForRealm returns the data-access handle bound to realm. The single-realm
// connector accepts only its bound realm id; any other id, the empty one
// included, is rejected as an internal host binding error. The bound
// realm's identity row is ensured so backup labelling has it.
func (s *sqliteStore) ForRealm(
	ctx context.Context, realm domain.RealmID,
) (fwstore.RealmStore, error) {
	if realm != s.realm {
		return nil, fmt.Errorf(
			"store: realm %q not served by this single-realm connector (serves %q)",
			realm, s.realm,
		)
	}
	if err := s.ensureRealmRow(ctx); err != nil {
		return nil, err
	}
	return &realmStore{store: s}, nil
}

// ensureRealmRow inserts the single realm identity row when absent, assigning it
// an external id. Its code is the bound realm id. The insert is one statement
// conditional on the schema's single-row constraint, so concurrent opens of one
// database leave exactly one row. The stored code is then compared with the
// bound realm: a row whose code is another realm means the database was created
// for that realm, and it is rejected with an internal error
// naming both codes rather than served under the bound one. Migrate runs the
// same check before it writes anything else, so a foreign database is refused
// before its secrets are resealed.
func (s *sqliteStore) ensureRealmRow(ctx context.Context) error {
	db := s.currentDB()
	if db == nil {
		return fmt.Errorf("store: sqlite is closed")
	}
	return s.ensureRealmRowDB(ctx, db)
}

func (s *sqliteStore) ensureRealmRowDB(ctx context.Context, db *sql.DB) error {
	xid, err := newExternalID()
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO realm (external_id, code, title) VALUES (?, ?, '')
		 ON CONFLICT (singleton) DO NOTHING`,
		xid.Bytes(), s.realm.String(),
	); err != nil {
		return fmt.Errorf("store: insert realm row: %w", err)
	}
	var code string
	if err := db.QueryRowContext(
		ctx, `SELECT code FROM realm`,
	).Scan(&code); err != nil {
		return fmt.Errorf("store: read realm row: %w", err)
	}
	if code != s.realm.String() {
		return fmt.Errorf(
			"store: database at %q is bound to realm %q, not %q",
			s.path, code, s.realm,
		)
	}
	return nil
}

// Migrate brings the schema up to the version this build expects. Idempotent.
// The one canonical migration is rendered through the dialect before it runs, so
// the surrogate-PK, external-id and boolean tokens become backend-specific DDL.
// The application's own tables follow, and Migrate then publishes the access
// snapshot of the database.
func (s *sqliteStore) Migrate(ctx context.Context) error {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	db := s.currentDB()
	if db == nil {
		return fmt.Errorf("store: sqlite is closed")
	}
	if s.preMigrationCopy {
		if err := s.copyBeforeMigration(ctx, db); err != nil {
			return err
		}
	}
	snapshot, err := s.migrateDB(ctx, db)
	if err != nil {
		return err
	}
	s.accessSnapshot.Store(&snapshot)
	return nil
}

// appSchemaSQL creates the tables Pit Officer keeps apart from the shared
// framework schema. It is released: a database that applied it never runs it
// again, so a change to these tables is a further migration of the set.
//
//go:embed app_schema.sql
var appSchemaSQL string

// appMigrationTable is the bookkeeping table of the application's migration
// set, apart from the shared set's.
const appMigrationTable = "app_schema_migration"

// migrationList is a migration set held in memory.
type migrationList []migration.Migration

// Migrations returns the set as it is.
func (l migrationList) Migrations() ([]migration.Migration, error) {
	return l, nil
}

func (s *sqliteStore) sharedMigrationSet() (migration.MigrationSource, migration.Config) {
	return schema.NewEmbeddedMigrationSource(s.dialect), migration.Config{}
}

func applicationMigrationSet() (migration.MigrationSource, migration.Config) {
	return migrationList{{Version: 1, Name: "app_schema.sql", SQL: appSchemaSQL}},
		migration.Config{Table: appMigrationTable}
}

func migrationRecords(ctx context.Context, db *sql.DB) ([2]bool, error) {
	var recorded [2]bool
	for i, table := range [...]string{"schema_migration", appMigrationTable} {
		var exists bool
		if err := db.QueryRowContext(
			ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = ?)`,
			table,
		).Scan(&exists); err != nil {
			return recorded, fmt.Errorf("store: inspect migration table %s: %w", table, err)
		}
		if !exists {
			continue
		}
		if err := db.QueryRowContext(
			ctx, `SELECT EXISTS(SELECT 1 FROM `+table+`)`,
		).Scan(&recorded[i]); err != nil {
			return recorded, fmt.Errorf("store: read migration table %s: %w", table, err)
		}
	}
	return recorded, nil
}

// migrateDB applies the shared and the application's migration sets to db,
// configures sealing and returns db's access snapshot without publishing it:
// the caller publishes it once db is the live database.
func (s *sqliteStore) migrateDB(
	ctx context.Context, db *sql.DB,
) (access.Snapshot, error) {
	// Refuse mismatched bookkeeping before migrations or seed data can write.
	recorded, err := migrationRecords(ctx, db)
	if err != nil {
		return access.Snapshot{}, err
	}
	if recorded[0] != recorded[1] {
		return access.Snapshot{}, fmt.Errorf(
			"store: database at %q has shared and application migration records that disagree "+
				"(created before the application tables existed or first start interrupted) "+
				"and must be recreated",
			s.path,
		)
	}
	sharedSource, sharedConfig := s.sharedMigrationSet()
	if err := migration.Apply(
		ctx,
		db,
		sharedSource,
		sharedConfig,
		s.dialect,
	); err != nil {
		return access.Snapshot{}, err
	}
	if err := s.ensureRealmRowDB(ctx, db); err != nil {
		return access.Snapshot{}, err
	}
	dictionaries, err := seedEnumDictionaries(ctx, db)
	if err != nil {
		return access.Snapshot{}, err
	}
	// Sealing covers the access credentials, so their table exists first.
	applicationSource, applicationConfig := applicationMigrationSet()
	if err := migration.Apply(
		ctx,
		db,
		applicationSource,
		applicationConfig,
		s.dialect,
	); err != nil {
		return access.Snapshot{}, err
	}
	if err := s.configureSealing(ctx, db); err != nil {
		return access.Snapshot{}, err
	}
	// The snapshot opens the stored tokens, so sealing is configured first.
	snapshot, err := s.loadAccessSnapshot(ctx, db)
	if err != nil {
		return access.Snapshot{}, err
	}
	s.enumCodes.Store(dictionaries)
	return snapshot, nil
}

// SchemaVersion returns the highest applied schema version, or zero.
func (s *sqliteStore) SchemaVersion(ctx context.Context) (int, error) {
	db := s.currentDB()
	if db == nil {
		return 0, fmt.Errorf("store: sqlite is closed")
	}
	return migration.SchemaVersion(ctx, db, migration.Config{})
}

// Ping verifies the database is reachable.
func (s *sqliteStore) Ping(ctx context.Context) error {
	db := s.currentDB()
	if db == nil {
		return fmt.Errorf("store: sqlite is closed")
	}
	err := db.PingContext(ctx)
	s.mu.Lock()
	s.reachable = err == nil
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("store: ping: %w", err)
	}
	return nil
}

// Reset replaces the SQLite contents with a freshly migrated database.
// Access writes wait until restore and snapshot publication complete. An
// error before the restore commits leaves the previous snapshot intact.
func (s *sqliteStore) Reset(ctx context.Context) (result error) {
	path := s.databaseFile
	oldDB := s.currentDB()
	if oldDB == nil {
		return fmt.Errorf("store: reset sqlite: database is closed")
	}

	tmp, err := os.CreateTemp(
		filepath.Dir(path), filepath.Base(path)+".reset-*.db",
	)
	if err != nil {
		return fmt.Errorf("store: reset create temporary sqlite: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if err := RemoveDatabaseFiles(tmpPath); err != nil {
			result = errors.Join(result, fmt.Errorf("store: remove reset temporary sqlite: %w", err))
		}
		if committed && result != nil {
			result = errors.Join(fwstore.ErrResetCommitted, result)
		}
	}()
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("store: reset close temporary sqlite file: %w", err)
	}

	// SQLite opens the empty temporary file as an empty database.
	tmpDB, err := openSQLiteDB(tmpPath)
	if err != nil {
		return fmt.Errorf("store: reset open temporary sqlite at %q: %w", tmpPath, err)
	}
	snapshot, err := s.migrateDB(ctx, tmpDB)
	if err != nil {
		err = errors.Join(err, tmpDB.Close())
		return fmt.Errorf("store: reset migrate: %w", err)
	}
	if err := tmpDB.Close(); err != nil {
		return fmt.Errorf("store: reset close migrated temporary sqlite: %w", err)
	}
	// Keep access writes and their snapshot publication on the same side
	// of the restore, even when Finish or cleanup fails after it commits.
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	conn, err := oldDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: reset acquire sqlite connection: %w", err)
	}
	defer func() {
		result = errors.Join(result, conn.Close())
	}()
	if err := relational.RefuseRunningSchedulerJobs(ctx, conn); err != nil {
		return err
	}
	if err := conn.Raw(func(driverConn any) error {
		restorer, ok := driverConn.(interface {
			NewRestore(string) (*sqlitedriver.Backup, error)
		})
		if !ok {
			return fmt.Errorf("store: sqlite driver does not support online restore")
		}
		restore, err := restorer.NewRestore(tmpPath)
		if err != nil {
			return err
		}
		// Step commits the replacement before Finish and the deferred cleanup.
		// Any later failure must not be reported as an unchanged database.
		return completeBackup(restore, func() {
			committed = true
			s.accessSnapshot.Store(&snapshot)
		})
	}); err != nil {
		return fmt.Errorf("store: reset replace sqlite at %q: %w", path, err)
	}
	return nil
}

// RemoveDatabaseFiles removes a database and its sidecars, ignoring absent files.
func RemoveDatabaseFiles(path string) error {
	var result error
	for _, candidate := range DatabaseFiles(path) {
		if err := os.Remove(candidate); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			result = errors.Join(
				result,
				fmt.Errorf("store: remove sqlite %q: %w", candidate, err),
			)
		}
	}
	return result
}

// classifyTxCancel preserves context-ended transaction errors as cancellation.
// modernc's *sqlite.Error carries SQLITE_INTERRUPT through its Code method;
// database/sql may return ErrTxDone after context cancellation rolls back a tx.
// The interrupt is matched by interface, not by type, because *sqlite.Error has
// no exported constructor: any error in the chain whose Code() low byte is
// SQLITE_INTERRUPT counts as an interrupt. Revisit if a domain error with a
// Code() int method appears.
func classifyTxCancel(ctx context.Context, err error) error {
	if err == nil {
		return err
	}
	ctxErr := ctx.Err()
	if ctxErr == nil || errors.Is(err, ctxErr) {
		return err
	}
	var coded interface{ Code() int }
	if errors.Is(err, sql.ErrTxDone) ||
		(errors.As(err, &coded) && coded.Code()&0xff == sqlite3.SQLITE_INTERRUPT) {
		return fmt.Errorf("store: transaction ended by its context: %w: %w", ctxErr, err)
	}
	return err
}

func beginTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions) (*sql.Tx, error) {
	tx, err := db.BeginTx(ctx, opts)
	return tx, classifyTxCancel(ctx, err)
}

// beginReadTx opens a read-only transaction for one store snapshot.
func (r *realmStore) beginReadTx(ctx context.Context, subject string) (*sql.Tx, error) {
	db, err := r.db()
	if err != nil {
		return nil, err
	}
	tx, err := beginTx(ctx, db, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("store: begin %s read: %w", subject, err)
	}
	return tx, nil
}

// rollbackTransaction classifies context cancellation and returns a rollback
// failure alongside the operation result.
func rollbackTransaction(ctx context.Context, result *error, tx *sql.Tx) {
	*result = classifyTxCancel(ctx, *result)
	err := tx.Rollback()
	if err == nil || errors.Is(err, sql.ErrTxDone) {
		return
	}
	rollbackErr := fmt.Errorf("store: rollback transaction: %w", err)
	if *result == nil {
		*result = rollbackErr
		return
	}
	*result = errors.Join(*result, rollbackErr)
}

// Path returns the on-disk location of the database.
func (s *sqliteStore) Path() string { return s.path }

// Close releases the connection pool. Idempotent.
func (s *sqliteStore) Close() error {
	current := s.db.Swap(nil)

	var err error
	if current != nil {
		err = errors.Join(err, current.Close())
		if s.ownership != nil {
			err = errors.Join(err, s.ownership.Close())
		}
	}
	if err != nil {
		return fmt.Errorf("store: close: %w", err)
	}
	return nil
}

// realmStore is the realm-scoped data-access handle the single-realm SQLite
// connector returns. It shares the connector's connection pool; all data access
// for the bound realm goes through it.
type realmStore struct {
	store *sqliteStore
}

func (s *sqliteStore) currentDB() *sql.DB { return s.db.Load() }

// liveDB returns the shared connection pool, or the closed-store error once
// Close has swapped the pool out.
func (s *sqliteStore) liveDB() (*sql.DB, error) {
	db := s.currentDB()
	if db == nil {
		return nil, fmt.Errorf("store: sqlite is closed")
	}
	return db, nil
}

// db returns the shared connection pool, or the closed-store error once Close
// has swapped the pool out. Every realm data method resolves the pool through
// here so a shutdown/Close race fails gracefully with the same error the
// lifecycle methods return instead of dereferencing a nil pool.
func (r *realmStore) db() (*sql.DB, error) {
	return r.store.liveDB()
}

func (r *realmStore) dictionaries() (*enumDictionaries, error) {
	return r.store.enumDictionaries()
}

// --- Shared helpers reused by every table group -----------------------------

// nowStr returns the current time formatted for a stored timestamp column.
func nowStr() string {
	return relational.TimeString(time.Now())
}

// nowStored returns the current time and its stored text. The time is UTC at
// nanosecond precision without a monotonic reading, so it equals what a read of
// the column parses back.
func nowStored() (time.Time, string) {
	now := time.Now().UTC().Round(0)
	return now, relational.TimeString(now)
}

// newExternalID draws 16 crypto/rand bytes and encodes them as a domain external
// id. This is the single place machine-record external ids are generated; there
// is no per-insert existence check because 128 bits of randomness make a
// collision negligible. The connector fills this into the external_id column at
// insert time (the SQLite dialect has no server-side random default).
func newExternalID() (domain.ExternalID, error) {
	id, err := domain.NewExternalID()
	if err != nil {
		return domain.ExternalID(""), fmt.Errorf("store: generate external id: %w", err)
	}
	return id, nil
}

// externalIDForInsert returns the external id to write for a user-created
// machine record. A caller-supplied (non-zero) id is used verbatim so the
// operator owns the handle; a zero id is freshly generated by the connector.
// Neither path probes the table first: a supplied id relies on the external_id
// UNIQUE constraint (mapped to domain.ErrAlreadyExists on violation), and a
// generated id needs no check because 128 bits of randomness make a collision
// negligible.
func externalIDForInsert(supplied domain.ExternalID) (domain.ExternalID, error) {
	if !supplied.IsZero() {
		return supplied, nil
	}
	return newExternalID()
}

// sqlQueryer is the read surface shared by *sql.DB and *sql.Tx.
type sqlQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// sqlScanner is the scan surface shared by *sql.Row and *sql.Rows.
type sqlScanner interface {
	Scan(...any) error
}

// sqlExecer is the write surface shared by *sql.DB and *sql.Tx.
type sqlExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type sqlReadWriter interface {
	sqlQueryer
	sqlExecer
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

type enumDictionaries struct {
	codeToID map[string]map[string]int64
	idToCode map[string]map[int64]string
}

var errEnumDictionaryCodeMissing = errors.New("enum dictionary code is missing")

func seedEnumDictionaries(
	ctx context.Context, db *sql.DB,
) (seeded *enumDictionaries, err error) {
	tx, err := beginTx(ctx, db, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin enum dictionary seed: %w", err)
	}
	defer rollbackTransaction(ctx, &err, tx)

	for _, dictionary := range schema.EnumDictionarySeeds() {
		for _, seed := range dictionary.Codes {
			if _, err := tx.ExecContext(
				ctx,
				`INSERT INTO `+dictionary.Table+` (id, code) VALUES (?, ?)
				 ON CONFLICT(code) DO NOTHING`,
				seed.ID,
				seed.Code,
			); err != nil {
				return nil, fmt.Errorf(
					"store: seed %s %q: %w", dictionary.Table, seed.Code, err,
				)
			}
		}
	}

	result, err := loadEnumDictionaries(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit enum dictionary seed: %w", err)
	}
	return result, nil
}

func loadEnumDictionaries(
	ctx context.Context,
	q sqlQueryer,
) (*enumDictionaries, error) {
	seeds := schema.EnumDictionarySeeds()
	var missingCodeErr error
	result := &enumDictionaries{
		codeToID: make(map[string]map[string]int64, len(seeds)),
		idToCode: make(map[string]map[int64]string, len(seeds)),
	}
	for _, dictionary := range seeds {
		rows, err := q.QueryContext(
			ctx, `SELECT id, code FROM `+dictionary.Table,
		)
		if err != nil {
			return nil, fmt.Errorf(
				"store: load %s dictionary: %w", dictionary.Table, err,
			)
		}
		codes := make(map[string]int64, len(dictionary.Codes))
		ids := make(map[int64]string, len(dictionary.Codes))
		for rows.Next() {
			var id int64
			var code string
			if err := rows.Scan(&id, &code); err != nil {
				err = errors.Join(err, rows.Close())
				return nil, fmt.Errorf(
					"store: scan %s dictionary: %w", dictionary.Table, err,
				)
			}
			codes[code] = id
			ids[id] = code
		}
		if err := rows.Err(); err != nil {
			err = errors.Join(err, rows.Close())
			return nil, fmt.Errorf(
				"store: iterate %s dictionary: %w", dictionary.Table, err,
			)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf(
				"store: close %s dictionary: %w", dictionary.Table, err,
			)
		}
		for _, seed := range dictionary.Codes {
			id, ok := codes[seed.Code]
			if !ok {
				if holdingCode, occupied := ids[seed.ID]; occupied {
					return nil, fmt.Errorf(
						"store: %s dictionary id %d is held by code %q, want code %q",
						dictionary.Table, seed.ID, holdingCode, seed.Code,
					)
				}
				if missingCodeErr == nil {
					missingCodeErr = fmt.Errorf(
						"store: %s dictionary code %q: %w",
						dictionary.Table, seed.Code, errEnumDictionaryCodeMissing,
					)
				}
				continue
			}
			if id != seed.ID {
				return nil, fmt.Errorf(
					"store: %s dictionary code %q has id %d, want %d",
					dictionary.Table,
					seed.Code,
					id,
					seed.ID,
				)
			}
		}
		result.codeToID[dictionary.Table] = codes
		result.idToCode[dictionary.Table] = ids
	}
	if missingCodeErr != nil {
		return nil, missingCodeErr
	}
	return result, nil
}

func (s *sqliteStore) enumDictionaries() (*enumDictionaries, error) {
	dictionaries := s.enumCodes.Load()
	if dictionaries == nil {
		return nil, fmt.Errorf("store: enum dictionaries are unavailable")
	}
	return dictionaries, nil
}

func (d *enumDictionaries) id(table, label, code string) (int64, error) {
	id, ok := d.codeToID[table][code]
	if !ok {
		return 0, fmt.Errorf("unknown %s %q: %w", label, code, domain.ErrInvalid)
	}
	return id, nil
}

func (d *enumDictionaries) code(table, label string, id int64) (string, error) {
	code, ok := d.idToCode[table][id]
	if !ok {
		return "", fmt.Errorf("store: unknown stored %s id %d", label, id)
	}
	return code, nil
}

func isSQLiteMissingTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

// isSQLiteUnique returns true when the error is a SQLite UNIQUE constraint
// violation. modernc.org/sqlite surfaces these as errors whose text contains
// "UNIQUE constraint failed".
func isSQLiteUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// isSQLiteUniqueOn returns true when err is a SQLite UNIQUE constraint violation
// on table.column. modernc.org/sqlite names the offending column in the error
// text ("UNIQUE constraint failed: <table>.<column>"), so a table with several
// UNIQUE columns can tell which one was hit and map each to a distinct error.
func isSQLiteUniqueOn(err error, table, column string) bool {
	return err != nil &&
		strings.Contains(
			err.Error(), "UNIQUE constraint failed: "+table+"."+column,
		)
}
