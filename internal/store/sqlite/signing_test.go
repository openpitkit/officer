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
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	fwsigning "go.openpit.dev/officer/framework/signing"
	fwstore "go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/signing"
)

func rotationKey(id string, seedByte byte) domain.SigningKey {
	seed := bytes.Repeat([]byte{seedByte}, ed25519.SeedSize)
	return domain.SigningKey{
		CreatedAt: time.Now().UTC(), KeyID: id, Alg: fwsigning.AlgEd25519, Active: true,
		PrivateKey: seed, PublicKey: ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey),
	}
}

// seedSigningRow creates states that cannot be reached by normal rotation,
// such as verification-only records and a damaged store with two active keys.
func seedSigningRow(t *testing.T, ctx context.Context, rs fwstore.RealmStore, key domain.SigningKey) {
	t.Helper()
	sealed, err := rs.(*realmStore).store.sealValue(
		signingKeyTable, signingPrivateKeyColumn, key.KeyID, key.PrivateKey,
	)
	if err != nil {
		t.Fatal(err)
	}
	key.PrivateKey = sealed
	seedStoredSigningKey(t, ctx, rs, key)
}

func TestSigningKeyRotateGetList(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, rs := newTestStore(t, WithMasterKey(mustStoreMasterKey(t, 0x81)))
	key := rotationKey("key-uuid-1", 1)
	priv, pub := key.PrivateKey, key.PublicKey
	if err := rs.RotateSigningKey(ctx, key); err != nil {
		t.Fatal(err)
	}

	// GetSigningKey returns the key with both BLOBs byte-exact.
	got, err := rs.GetSigningKey(ctx, "key-uuid-1")
	if err != nil {
		t.Fatalf("GetSigningKey: %v", err)
	}
	if !bytes.Equal(got.PrivateKey, priv) {
		t.Fatalf("private key round-trip = %v, want %v", got.PrivateKey, priv)
	}
	if !bytes.Equal(got.PublicKey, pub) {
		t.Fatalf("public key round-trip = %v, want %v", got.PublicKey, pub)
	}
	if got.KeyID != "key-uuid-1" || got.Alg != "ed25519" || !got.Active {
		t.Fatalf("GetSigningKey metadata = %+v", got)
	}
	if !got.CreatedAt.Equal(key.CreatedAt) {
		t.Fatalf("created_at round-trip = %v, want %v", got.CreatedAt, key.CreatedAt)
	}

	// GetActiveSigningKey returns the same active key.
	active, ok, err := rs.GetActiveSigningKey(ctx)
	if err != nil || !ok {
		t.Fatalf("GetActiveSigningKey: ok=%v err=%v", ok, err)
	}
	if active.KeyID != "key-uuid-1" || !bytes.Equal(active.PrivateKey, priv) {
		t.Fatalf("GetActiveSigningKey = %+v", active)
	}

	// ListSigningKeys surfaces the key but never the private material.
	list, err := rs.ListSigningKeys(ctx)
	if err != nil {
		t.Fatalf("ListSigningKeys: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("ListSigningKeys len = %d, want 1", len(list))
	}
	if list[0].PrivateKey != nil {
		t.Fatalf("ListSigningKeys leaked private key: %v", list[0].PrivateKey)
	}
	if !bytes.Equal(list[0].PublicKey, pub) {
		t.Fatalf("ListSigningKeys public key = %v, want %v", list[0].PublicKey, pub)
	}

	// Missing key is ErrNotFound.
	if _, err := rs.GetSigningKey(ctx, "ghost"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSigningKey(missing) error = %v, want ErrNotFound", err)
	}
}

func TestSigningRotationRejectsInvalidOrReusedIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, rs := newTestStore(t, WithMasterKey(mustStoreMasterKey(t, 0x82)))
	first, next := rotationKey("first", 1), rotationKey("next", 2)
	if err := rs.RotateSigningKey(ctx, first); err != nil {
		t.Fatal(err)
	}
	assertActive := func(want domain.SigningKey) {
		t.Helper()
		got, found, err := rs.GetActiveSigningKey(ctx)
		if err != nil || !found || got.KeyID != want.KeyID ||
			!bytes.Equal(got.PrivateKey, want.PrivateKey) || !bytes.Equal(got.PublicKey, want.PublicKey) {
			t.Fatalf("expected unchanged active key %q: found=%v err=%v", want.KeyID, found, err)
		}
	}
	for name, invalidate := range map[string]func(*domain.SigningKey){
		"inactive":         func(k *domain.SigningKey) { k.Active = false },
		"empty ID":         func(k *domain.SigningKey) { k.KeyID = "" },
		"algorithm":        func(k *domain.SigningKey) { k.Alg = fwsigning.AlgNone },
		"short seed":       func(k *domain.SigningKey) { k.PrivateKey = k.PrivateKey[:1] },
		"wrong public key": func(k *domain.SigningKey) { k.PublicKey = first.PublicKey },
	} {
		t.Run(name, func(t *testing.T) {
			key := next
			invalidate(&key)
			if err := rs.RotateSigningKey(ctx, key); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("invalid key: %v", err)
			}
		})
		assertActive(first)
	}
	assertDuplicateRejected := func() {
		t.Helper()
		if err := rs.RotateSigningKey(ctx, rotationKey(first.KeyID, 3)); !errors.Is(err, domain.ErrAlreadyExists) {
			t.Fatalf("reused signing key ID: %v", err)
		}
	}
	assertDuplicateRejected()
	assertActive(first)
	if err := rs.RotateSigningKey(ctx, next); err != nil {
		t.Fatal(err)
	}
	assertDuplicateRejected()
	assertActive(next)
	old, err := rs.GetSigningKey(ctx, first.KeyID)
	if err != nil || old.Active || len(old.PrivateKey) != 0 || !bytes.Equal(old.PublicKey, first.PublicKey) {
		t.Fatalf("retired identity changed: %v", err)
	}
}

func TestSigningKeyRotationErasesRetiredPrivateMaterial(t *testing.T) {
	t.Parallel()
	for _, sealed := range []bool{false, true} {
		name := "plaintext"
		if sealed {
			name = "sealed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			var opts []Option
			if sealed {
				opts = append(opts, WithMasterKey(mustStoreMasterKey(t, 0x84)))
			}
			st, rs := newTestStore(t, opts...)
			svc, err := signing.New(ctx, rs)
			if err != nil {
				t.Fatalf("signing.New: %v", err)
			}
			first, err := svc.GenerateKey(ctx)
			if err != nil {
				t.Fatalf("GenerateKey(first): %v", err)
			}
			payload := domain.ApprovalPayload{
				Version: 1, Instrument: "AAPL/USD", Side: "buy",
				Quantity: "10", AmountKind: "quantity", AccountID: "acct-1",
				OrderExternalID: "AAAAAAAAAAAAAAAAAAAAAA",
			}
			expect := fwsigning.VerifyParams{
				Instrument: payload.Instrument, Side: payload.Side,
				Quantity: payload.Quantity, AmountKind: payload.AmountKind,
				AccountID: payload.AccountID, OrderExternalID: payload.OrderExternalID,
			}
			var retired []domain.SigningKey
			var envelopes []string
			active := first
			for _, rotate := range []string{"generate", "import"} {
				envelope, err := svc.Sign(ctx, payload)
				if err != nil {
					t.Fatalf("Sign before %s: %v", rotate, err)
				}
				retired = append(retired, active)
				envelopes = append(envelopes, envelope)
				if rotate == "generate" {
					active, err = svc.GenerateKey(ctx)
				} else {
					seed := bytes.Repeat([]byte{0x85}, ed25519.SeedSize)
					active, err = svc.ImportKey(ctx,
						base64.StdEncoding.EncodeToString(seed), signing.FormatRawBase64)
				}
				if err != nil {
					t.Fatalf("rotate via %s: %v", rotate, err)
				}
				for i, old := range retired {
					got, err := rs.GetSigningKey(ctx, old.KeyID)
					if err != nil {
						t.Fatalf("GetSigningKey(retired): %v", err)
					}
					if got.Active || len(got.PrivateKey) != 0 {
						t.Fatalf("%s retired key: active=%v private bytes=%d, want false/0",
							rotate, got.Active, len(got.PrivateKey))
					}
					if got.KeyID != old.KeyID || got.Alg != old.Alg ||
						!got.CreatedAt.Equal(old.CreatedAt) || !bytes.Equal(got.PublicKey, old.PublicKey) {
						t.Fatal("rotation changed retired public key or metadata")
					}
					var stored []byte
					if err := st.(*sqliteStore).currentDB().QueryRowContext(ctx,
						`SELECT private_key FROM signing_key WHERE key_id = ?`, old.KeyID,
					).Scan(&stored); err != nil {
						t.Fatalf("read retired storage: %v", err)
					}
					if sealed != (len(stored) > 0) {
						t.Fatalf("retired storage bytes=%d, sealed=%v", len(stored), sealed)
					}
					result, err := svc.Verify(ctx, envelopes[i], expect)
					if err != nil || !result.Signed || result.Payload.KeyID != old.KeyID {
						t.Fatalf("Verify retired signature: signed=%v err=%v", result.Signed, err)
					}
				}
				got, ok, err := rs.GetActiveSigningKey(ctx)
				if err != nil || !ok || got.KeyID != active.KeyID {
					t.Fatalf("GetActiveSigningKey after %s: ok=%v err=%v", rotate, ok, err)
				}
				if len(got.PrivateKey) != ed25519.SeedSize ||
					!bytes.Equal(ed25519.NewKeyFromSeed(got.PrivateKey).Public().(ed25519.PublicKey), active.PublicKey) {
					t.Fatal("new active private material does not match its public key")
				}
				svc, err = signing.New(ctx, rs)
				if err != nil {
					t.Fatalf("reload signing service: %v", err)
				}
				envelope, err = svc.Sign(ctx, payload)
				if err != nil {
					t.Fatalf("Sign after %s: %v", rotate, err)
				}
				result, err := svc.Verify(ctx, envelope, expect)
				if err != nil || !result.Signed || result.Payload.KeyID != active.KeyID {
					t.Fatalf("Verify new signature: signed=%v err=%v", result.Signed, err)
				}
			}
			// Simulate a damaged store that promotes a retired public key.
			if _, err := st.(*sqliteStore).currentDB().ExecContext(ctx,
				"UPDATE signing_key SET active = (key_id = ?)", first.KeyID); err != nil {
				t.Fatal(err)
			}
			if _, err := signing.New(ctx, rs); !errors.Is(err, signing.ErrNoPrivateMaterial) {
				t.Fatalf("verification-only active startup: %v, want ErrNoPrivateMaterial", err)
			}
		})
	}
}

func TestSigningRotationRollsBackWhenInsertFails(t *testing.T) {
	t.Parallel()
	for _, sealed := range []bool{false, true} {
		name := "plaintext"
		if sealed {
			name = "sealed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var opts []Option
			if sealed {
				opts = append(opts, WithMasterKey(mustStoreMasterKey(t, 0x87)))
			}
			st, realm := newTestStore(t, opts...)
			ctx := t.Context()
			svc, err := signing.New(ctx, realm)
			if err != nil {
				t.Fatal(err)
			}
			first, err := svc.GenerateKey(ctx)
			if err != nil {
				t.Fatal(err)
			}
			db := st.(*sqliteStore).currentDB()
			if _, err := db.ExecContext(ctx, `CREATE TRIGGER fail_rotation BEFORE INSERT ON signing_key
				WHEN NOT EXISTS (SELECT 1 FROM signing_key WHERE active = 1)
				BEGIN SELECT RAISE(ABORT, 'forced rotation failure'); END`); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.GenerateKey(ctx); err == nil || !strings.Contains(err.Error(), "forced rotation failure") {
				t.Fatalf("rotation error = %v", err)
			}
			reopened, err := signing.New(ctx, realm)
			if err != nil {
				t.Fatal(err)
			}
			for _, signer := range []*signing.Service{svc, reopened} {
				token, err := signer.Sign(ctx, domain.ApprovalPayload{Version: 1})
				if err != nil {
					t.Fatal(err)
				}
				env, err := fwsigning.DecodeEnvelope(token)
				if err != nil || env.KeyID != first.KeyID {
					t.Fatalf("signing identity after rollback = %q, err = %v", env.KeyID, err)
				}
			}
		})
	}
}

func TestSigningRotationRollsBackWhenRetirementFails(t *testing.T) {
	t.Parallel()
	for _, sealed := range []bool{false, true} {
		name := "plaintext"
		if sealed {
			name = "sealed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			var opts []Option
			if sealed {
				opts = append(opts, WithMasterKey(mustStoreMasterKey(t, 0x86)))
			}
			st, rs := newTestStore(t, opts...)
			keys := []domain.SigningKey{rotationKey("first", 1), rotationKey("second", 2)}
			for _, key := range keys {
				seedSigningRow(t, ctx, rs, key)
			}
			next := rotationKey("next", 3)
			db := st.(*sqliteStore).currentDB()
			if _, _, err := rs.GetActiveSigningKey(ctx); err == nil {
				t.Fatal("ambiguous active identity accepted")
			}
			// Fail only after another row was retired, regardless of row order.
			if _, err := db.ExecContext(ctx, `CREATE TRIGGER fail_retirement
				BEFORE UPDATE ON signing_key
				WHEN EXISTS (SELECT 1 FROM signing_key WHERE active = 0)
				BEGIN SELECT RAISE(ABORT, 'forced retirement failure'); END`); err != nil {
				t.Fatalf("create retirement failure trigger: %v", err)
			}
			if err := rs.RotateSigningKey(ctx, next); err == nil ||
				!strings.Contains(err.Error(), "forced retirement failure") {
				t.Fatalf("RotateSigningKey: %v, want forced retirement failure", err)
			}
			for _, key := range keys {
				got, err := rs.GetSigningKey(ctx, key.KeyID)
				if err != nil {
					t.Fatalf("GetSigningKey after rollback: %v", err)
				}
				if !got.Active || !bytes.Equal(got.PrivateKey, key.PrivateKey) ||
					!bytes.Equal(got.PublicKey, key.PublicKey) || got.Alg != key.Alg ||
					!got.CreatedAt.Equal(key.CreatedAt) {
					t.Fatalf("failed retirement changed key %q: active=%v private bytes=%d",
						key.KeyID, got.Active, len(got.PrivateKey))
				}
			}
			if _, err := db.ExecContext(ctx, `DROP TRIGGER fail_retirement`); err != nil {
				t.Fatalf("drop retirement failure trigger: %v", err)
			}
			if err := rs.RotateSigningKey(ctx, next); err != nil {
				t.Fatalf("RotateSigningKey after rollback: %v", err)
			}
			for _, key := range keys {
				got, err := rs.GetSigningKey(ctx, key.KeyID)
				if err != nil || got.Active || len(got.PrivateKey) != 0 {
					t.Fatalf("retirement after rollback: active=%v private bytes=%d err=%v",
						got.Active, len(got.PrivateKey), err)
				}
			}
		})
	}
}

func TestRotateSigningKeyRejectsZeroCreatedAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, rs := newTestStore(t, WithMasterKey(mustStoreMasterKey(t, 0x83)))
	key := rotationKey("k1", 1)
	key.CreatedAt = time.Time{}
	err := rs.RotateSigningKey(ctx, key)
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("RotateSigningKey(zero CreatedAt) = %v, want ErrInvalid", err)
	}
	if want := "signing key time is required"; !strings.Contains(err.Error(), want) {
		t.Fatalf("RotateSigningKey error = %q, want it to contain %q", err, want)
	}
}
