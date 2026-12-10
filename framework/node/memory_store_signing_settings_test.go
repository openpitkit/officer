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

package node

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/signingkey"
)

func (r *memoryRealm) RotateSigningKey(_ context.Context, key domain.SigningKey) error {
	if _, err := signingkey.ActivePrivateKey(key); err != nil || key.CreatedAt.IsZero() {
		return domain.ErrInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.signingKeys[key.KeyID]; ok {
		return domain.ErrAlreadyExists
	}
	for id, k := range r.signingKeys {
		k.Active = false
		k.PrivateKey = nil
		r.signingKeys[id] = k
	}
	key.PrivateKey = slices.Clone(key.PrivateKey)
	key.PublicKey = slices.Clone(key.PublicKey)
	r.signingKeys[key.KeyID] = key
	return nil
}

func (r *memoryRealm) GetActiveSigningKey(
	context.Context,
) (domain.SigningKey, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, key := range r.signingKeys {
		if key.Active {
			key.PrivateKey = slices.Clone(key.PrivateKey)
			key.PublicKey = slices.Clone(key.PublicKey)
			return key, true, nil
		}
	}
	return domain.SigningKey{}, false, nil
}

func (r *memoryRealm) GetSigningKey(
	_ context.Context, keyID string,
) (domain.SigningKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key, ok := r.signingKeys[keyID]
	if !ok {
		return domain.SigningKey{}, domain.ErrNotFound
	}
	key.PrivateKey = slices.Clone(key.PrivateKey)
	key.PublicKey = slices.Clone(key.PublicKey)
	return key, nil
}

func (r *memoryRealm) ListSigningKeys(context.Context) ([]domain.SigningKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.SigningKey, 0, len(r.signingKeys))
	for _, key := range r.signingKeys {
		key.PrivateKey = nil
		key.PublicKey = slices.Clone(key.PublicKey)
		out = append(out, key)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (r *memoryRealm) GetSetting(
	_ context.Context, key string,
) (string, bool, error) {
	value, ok := r.settings[key]
	return value, ok, nil
}

func (r *memoryRealm) SetSetting(_ context.Context, key, value string) error {
	r.settings[key] = value
	return nil
}

func (r *memoryRealm) DeleteSetting(_ context.Context, key string) error {
	if _, ok := r.settings[key]; !ok {
		return fmt.Errorf("setting %q: %w", key, domain.ErrNotFound)
	}
	delete(r.settings, key)
	return nil
}

func (r *memoryRealm) ListMcpAccess(context.Context) (map[string]bool, error) {
	out := make(map[string]bool, len(r.mcpAccess))
	for key, value := range r.mcpAccess {
		out[key] = value
	}
	return out, nil
}

func (r *memoryRealm) SetMcpAccess(
	_ context.Context, command string, enabled bool,
) error {
	r.mcpAccess[command] = enabled
	return nil
}

func TestMemorySigningKeyContract(t *testing.T) {
	r := newMemoryStore("node.db").realm
	ctx := context.Background()
	makeKey := func(id string, seed byte) domain.SigningKey {
		material := bytes.Repeat([]byte{seed}, ed25519.SeedSize)
		return domain.SigningKey{KeyID: id, Alg: "ed25519", Active: true, CreatedAt: time.Now().UTC(), PrivateKey: material, PublicKey: ed25519.NewKeyFromSeed(material).Public().(ed25519.PublicKey)}
	}
	original := makeKey("first", 1)
	if err := r.RotateSigningKey(ctx, original); err != nil {
		t.Fatal(err)
	}
	bad := makeKey("bad", 2)
	bad.PublicKey = original.PublicKey
	if err := r.RotateSigningKey(ctx, bad); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("malformed key: %v", err)
	}
	if err := r.RotateSigningKey(ctx, original); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("reused ID: %v", err)
	}
	got, found, err := r.GetActiveSigningKey(ctx)
	if err != nil || !found || got.KeyID != original.KeyID {
		t.Fatalf("previous key lost: %+v, %v", got, err)
	}
	done := make(chan error, 1)
	go func() { done <- r.RotateSigningKey(ctx, makeKey("second", 2)) }()
	for i := 0; i < 10; i++ {
		if _, _, err := r.GetActiveSigningKey(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := r.GetSigningKey(ctx, original.KeyID); err != nil {
			t.Fatal(err)
		}
		if _, err := r.ListSigningKeys(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	old, err := r.GetSigningKey(ctx, original.KeyID)
	if err != nil || old.Active || len(old.PrivateKey) != 0 {
		t.Fatalf("retired key: %+v, %v", old, err)
	}
}
