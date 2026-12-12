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

// Signing group of the SQLite store: Ed25519 signing keys. A signing key is a
// dictionary entity, but unlike the code-keyed dictionaries it is addressed by
// its own UUID key_id (the handle it carries into approval envelopes), so the
// surrogate id never crosses the interface boundary here either. The private key
// is sealed when the store has a sealer, while the public key is always stored
// verbatim. Rotation retires the previous private material and installs a new
// key in one transaction. Historical public keys stay available for verification.

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/signingkey"
	"go.openpit.dev/officer/internal/store/relational"
)

// --- Signing keys -----------------------------------------------------------

// signingKeySelect is the shared projection for signing-key reads that need the
// private material (GetSigningKey, GetActiveSigningKey). The key_id UUID is the
// public handle; the surrogate id is never selected.
const signingKeySelect = `
SELECT key_id, alg, private_key, public_key, created_at, active
FROM signing_key`

const insertSigningKey = `INSERT INTO signing_key
	(key_id, alg, private_key, public_key, created_at, active)
	VALUES (?, ?, ?, ?, ?, ?)`

// GetActiveSigningKey returns the single active key with PrivateKey populated.
// An ambiguous active key set is a store error.
func (r *realmStore) GetActiveSigningKey(
	ctx context.Context,
) (result domain.SigningKey, found bool, resultErr error) {
	db, err := r.db()
	if err != nil {
		return domain.SigningKey{}, false, err
	}
	rows, err := db.QueryContext(ctx, signingKeySelect+` WHERE active = 1 LIMIT 2`)
	if err != nil {
		return domain.SigningKey{}, false, fmt.Errorf("store: get active signing key: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	if !rows.Next() {
		return domain.SigningKey{}, false, rows.Err()
	}
	key, err := scanSigningKeyRow(rows, r.store)
	if err != nil {
		return domain.SigningKey{}, false, fmt.Errorf("store: get active signing key: %w", err)
	}
	if rows.Next() {
		return domain.SigningKey{}, false, errors.New("store: multiple active signing keys")
	}
	if err := rows.Err(); err != nil {
		return domain.SigningKey{}, false, err
	}
	return key, true, nil
}

// GetSigningKey returns the key with the given key id, PrivateKey populated.
// Returns domain.ErrNotFound when absent.
func (r *realmStore) GetSigningKey(
	ctx context.Context, keyID string,
) (domain.SigningKey, error) {
	db, err := r.db()
	if err != nil {
		return domain.SigningKey{}, err
	}
	row := db.QueryRowContext(
		ctx, signingKeySelect+` WHERE key_id = ?`, keyID,
	)
	key, err := scanSigningKeyRow(row, r.store)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SigningKey{}, fmt.Errorf("signing key %q: %w", keyID, domain.ErrNotFound)
	}
	if err != nil {
		return domain.SigningKey{}, fmt.Errorf("store: get signing key: %w", err)
	}
	return key, nil
}

// ListSigningKeys returns all keys ordered by created_at DESC (newest first).
// PrivateKey is deliberately NOT populated: a listing never carries private
// material; callers use GetSigningKey/GetActiveSigningKey for that.
func (r *realmStore) ListSigningKeys(ctx context.Context) (result []domain.SigningKey, resultErr error) {
	db, err := r.db()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(
		ctx,
		`SELECT key_id, alg, public_key, created_at, active
		 FROM signing_key ORDER BY created_at DESC, id DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("store: list signing keys: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()

	keys := make([]domain.SigningKey, 0)
	for rows.Next() {
		key, err := scanSigningKeyListRow(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate signing keys: %w", err)
	}
	return keys, nil
}

// RotateSigningKey never overwrites an earlier signing identity, even when the
// input ID collides with the key being retired.
func (r *realmStore) RotateSigningKey(ctx context.Context, key domain.SigningKey) (err error) {
	if _, err := signingkey.ActivePrivateKey(key); err != nil {
		return fmt.Errorf("store: rotate signing key: %v: %w", err, domain.ErrInvalid)
	}
	if err := relational.RequireAt("signing key", key.CreatedAt); err != nil {
		return err
	}
	privateKey, err := r.store.sealValue(signingKeyTable, signingPrivateKeyColumn, key.KeyID, key.PrivateKey)
	if err != nil {
		return err
	}
	db, err := r.db()
	if err != nil {
		return err
	}
	tx, err := beginTx(ctx, db, nil)
	if err != nil {
		return fmt.Errorf("store: begin signing key rotation: %w", err)
	}
	defer rollbackTransaction(ctx, &err, tx)
	if err := r.retireSigningKeys(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, insertSigningKey, key.KeyID, key.Alg, privateKey,
		key.PublicKey, relational.TimeString(key.CreatedAt), key.Active); err != nil {
		if isSQLiteUnique(err) {
			return fmt.Errorf("signing key %q: %w", key.KeyID, domain.ErrAlreadyExists)
		}
		return fmt.Errorf("store: insert active signing key: %w", err)
	}
	return tx.Commit()
}

func (r *realmStore) retireSigningKeys(ctx context.Context, tx *sql.Tx) (err error) {
	rows, err := tx.QueryContext(ctx, `SELECT key_id FROM signing_key WHERE active = 1`)
	if err != nil {
		return fmt.Errorf("store: read active signing keys: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var keyIDs []string
	for rows.Next() {
		var keyID string
		if err := rows.Scan(&keyID); err != nil {
			return fmt.Errorf("store: scan active signing key: %w", err)
		}
		keyIDs = append(keyIDs, keyID)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: iterate active signing keys: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("store: close active signing keys: %w", err)
	}

	for _, keyID := range keyIDs {
		privateKey, err := r.store.sealValue(
			signingKeyTable, signingPrivateKeyColumn, keyID, []byte{},
		)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE signing_key SET active = 0, private_key = ? WHERE key_id = ?`,
			privateKey, keyID,
		); err != nil {
			return fmt.Errorf("store: deactivate signing keys: %w", err)
		}
	}
	return nil
}

// scanSigningKeyRow scans one private-material-bearing key projection from a
// single row, decoding the created_at timestamp and opening the private key
// when the store has a sealer.
func scanSigningKeyRow(row sqlScanner, store *sqliteStore) (domain.SigningKey, error) {
	var (
		key                         domain.SigningKey
		storedPrivateKey, publicKey []byte
		createdAt                   string
	)
	if err := row.Scan(
		&key.KeyID, &key.Alg, &storedPrivateKey, &publicKey, &createdAt, &key.Active,
	); err != nil {
		return domain.SigningKey{}, err
	}
	parsed, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return domain.SigningKey{}, fmt.Errorf("store: parse signing key created_at %q: %w", createdAt, err)
	}
	privateKey, err := store.openValue(
		signingKeyTable, signingPrivateKeyColumn, key.KeyID, storedPrivateKey,
	)
	if err != nil {
		return domain.SigningKey{}, err
	}
	key.PrivateKey = privateKey
	key.PublicKey = publicKey
	key.CreatedAt = parsed
	return key, nil
}

// scanSigningKeyListRow scans one listing projection (no private material).
func scanSigningKeyListRow(rows *sql.Rows) (domain.SigningKey, error) {
	var (
		key       domain.SigningKey
		publicKey []byte
		createdAt string
	)
	if err := rows.Scan(
		&key.KeyID, &key.Alg, &publicKey, &createdAt, &key.Active,
	); err != nil {
		return domain.SigningKey{}, fmt.Errorf("store: scan signing key: %w", err)
	}
	parsed, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return domain.SigningKey{}, fmt.Errorf("store: parse signing key created_at %q: %w", createdAt, err)
	}
	key.PublicKey = publicKey
	key.CreatedAt = parsed
	return key, nil
}
