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

package integration_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.openpit.dev/officer/backuprestore"
	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	"go.openpit.dev/officer/framework/store"
	"go.openpit.dev/officer/internal/store/sqlite"
)

// restoreArchiveHTTP posts an overwrite restore of everything: the archive
// inline, as a JSON or ZIP file, or both.
func restoreArchiveHTTP(t *testing.T, router http.Handler, inline, file json.RawMessage, zipped bool) restAnswer {
	t.Helper()
	request := map[string]any{"scope": backup.Scope{All: true}, "mode": backup.RestoreModeOverwrite}
	if inline != nil {
		request["archive"] = inline
	}
	if file != nil {
		name := "backup.json"
		if zipped {
			var buf bytes.Buffer
			w := zip.NewWriter(&buf)
			entry, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write(file); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			file, name = buf.Bytes(), "backup.zip"
		}
		request["archiveFile"], request["archiveFilename"] = []byte(file), name
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return restCall(t, router, auth.SystemCaller(), http.MethodPost, "http://localhost:8787/api/v1/backup/restore", string(body))
}

func TestRestoreProceedsHTTP(t *testing.T) {
	app, _, _ := standaloneSession(t, "multi")
	router, err := app.BuildServeHandler(nil, "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	raw := func(version int, available, items string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{
			"credentialForm":"plaintext","unknown":true,
			"manifest":{"source":"test","createdAt":"2026-01-01T00:00:00Z","formatVersion":%d,"realm":{"code":"default"},"sections":["accounts_groups","positions"]},
			"data":{"accounts":[{"code":"desk"}],"assets":[{"code":"USD"},{"code":"AAPL"}],
			"balances":[{"account":"desk","asset":"AAPL","updatedAt":"2026-01-01T00:00:00Z",
				"available":"%s","shortProceeds":%s}]}}`, version, available, items))
	}
	const bucket = `[{"currency":"USD","amount":"5"}]`
	good := raw(7, "-2", bucket)
	check := func(inline, file json.RawMessage, zipped bool, want ...string) {
		t.Helper()
		got := restoreArchiveHTTP(t, router, inline, file, zipped)
		if len(want) == 0 {
			if got.status != http.StatusOK || !strings.Contains(got.body, "positions") {
				t.Fatalf("restore HTTP %d: %s", got.status, got.body)
			}
			return
		}
		requireValidationREST(t, "restore", got)
		for _, part := range append(want, "desk", "AAPL") {
			if !strings.Contains(got.body, part) {
				t.Errorf("restore missing %q in %s", part, got.body)
			}
		}
	}
	for _, items := range []string{"[]", bucket} {
		bad := raw(6, "-2", items)
		check(bad, nil, false, "version 6", "shortProceeds")
		check(nil, bad, false, "version 6", "shortProceeds")
		check(nil, bad, true, "version 6", "shortProceeds")
		check(good, bad, false, "version 6")
		check(bad, good, false)
	}
	for _, version := range []int{6, 7} {
		check(raw(version, "-2", "null"), nil, false)
	}
	check(raw(7, "-2", `[{"currency":"USD","amount":"0"}]`), nil, false, "USD", "positive")
	check(raw(7, "0", bucket), nil, false, "USD", "adjustment 0", "without a short")
	check(good, nil, false)
}

func TestRestoreProceedsOffline(t *testing.T) {
	t.Parallel()
	ctx := systemCtx()
	st, err := sqlite.New(filepath.Join(t.TempDir(), "offline.db"), domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	opts, lookup, err := backuprestore.FirstPartyOptions(backup.RestoreOptions{
		Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BindExecutionPolicyProviders(lookup); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := st.ForRealm(ctx, domain.DefaultRealm)
	if err != nil {
		t.Fatal(err)
	}
	before := refusedProceeds(t, r, "-1")
	archive, err := r.ExportBackup(ctx, opts.Scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]domain.ShortProceeds{{}, before.ShortProceeds} {
		archive.Manifest.FormatVersion = 6
		archive.Data.Balances[0].ShortProceeds = items
		if _, err := r.RestoreBackup(ctx, archive, opts); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "version 6") {
			t.Errorf("format 6 restore %+v: %v", items, err)
		}
	}
	archive.Manifest.FormatVersion = backup.FormatVersion
	must(t, "untouched offline balance", r.UpsertBalance(ctx, domain.Balance{Account: "other", Asset: "AAPL", Available: "-1", Held: "0", Incoming: "0",
		ShortProceeds: []domain.ShortProceeds{{Currency: "USD", Amount: "1"}}}))
	check := opts.CheckBalanceSeed
	calls := 0
	opts.CheckBalanceSeed = func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
		calls++
		if len(rows) != 1 || rows[0].Account != "desk" || rows[0].Asset != "AAPL" {
			t.Fatalf("offline seed set: %+v", rows)
		}
		return check(rows, accounts, assets)
	}
	archive.Data.Balances[0].Available = "0"
	if _, err := r.RestoreBackup(ctx, archive, opts); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "without a short") {
		t.Fatalf("offline SDK refusal: %v", err)
	}
	archive.Data.Balances[0].Available = "-2"
	archive.Data.Balances[0].ShortProceeds = []domain.ShortProceeds{{Currency: "USD", Amount: "2"}}
	if _, err := r.RestoreBackup(ctx, archive, opts); err != nil || calls != 2 {
		t.Fatalf("offline seed calls=%d err=%v", calls, err)
	}
	want := []domain.ShortProceeds{{Currency: "USD", Amount: "2"}}
	if got, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || !ok || got.Available != "-2" || !reflect.DeepEqual(got.ShortProceeds, want) {
		t.Fatalf("offline balance %+v: %v", got, err)
	}
}

func TestRestoreProceedsCompensation(t *testing.T) {
	t.Parallel()
	for _, installed := range []bool{false, true} {
		t.Run(fmt.Sprint(installed), func(t *testing.T) {
			ctx := systemCtx()
			st := openLocalNodeStore(t, filepath.Join(t.TempDir(), "rollback.db"))
			t.Cleanup(func() { _ = st.Close() })
			r, err := st.ForRealm(ctx, domain.DefaultRealm)
			if err != nil {
				t.Fatal(err)
			}
			before := refusedProceeds(t, r, "-2")
			must(t, "untouched cash", r.UpsertBalance(ctx, domain.Balance{Account: "other", Asset: "USD", Available: "7"}))
			account, ok, err := r.GetAccount(ctx, "desk")
			if err != nil || !ok {
				t.Fatalf("initial account: %v", err)
			}
			cause := errors.New("restore audit failed")
			audited, checked := false, false
			wrapped := restoreAuditStore{st, func(current store.RealmStore) error {
				got, ok, err := current.GetAccount(ctx, "desk")
				if err != nil || !ok || !got.Archived {
					t.Fatalf("forward archive %+v: %v", got, err)
				}
				audited = true
				return cause
			}}
			var options []node.LocalOption
			if installed {
				options = append(options, node.WithBalanceSeedCheck(func(rows []domain.Balance, accounts []domain.Account, assets []domain.Asset) error {
					if !audited && len(rows) == 1 && rows[0].Account == "other" && rows[0].Asset == "USD" {
						return engine.CheckBalanceSeed(rows, accounts, assets)
					}
					if !audited || !reflect.DeepEqual(rows, []domain.Balance{before}) {
						t.Fatalf("compensating seed %+v audited=%t", rows, audited)
					}
					checked = true
					return engine.CheckBalanceSeed(rows, accounts, assets)
				}))
			}
			n, _, err := node.NewLocalNode(ctx, domain.DefaultRealm, wrapped, engine.NewOpenPitEngineBuildFunc(), unexpectedFatalShutdown(t), options...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = n.Close() })
			opts := backup.RestoreOptions{Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite, CheckBalanceSeed: engine.CheckBalanceSeed}
			archive, err := r.ExportBackup(ctx, opts.Scope)
			if err != nil {
				t.Fatal(err)
			}
			if !installed {
				archive.Data.Balances[0].Available = "-4"
				for _, check := range []backup.BalanceSeedCheck{nil, engine.CheckBalanceSeed} {
					opts.CheckBalanceSeed = check
					_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), archive, opts, auth.SystemCaller())
					if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "requires a balance seed check") {
						t.Fatalf("missing node check for balance: %v", err)
					}
				}
			}
			// Only the store adds accounts_groups back to the audit-only scope.
			// Matching normalization would remove this compensating reactivation.
			opts.Scope = backup.Scope{Sections: []backup.Section{backup.SectionAuditLog}}
			archive.Manifest.Sections = opts.Scope.Sections
			archive.Data.Accounts[0].Archived = true
			_, _, err = n.RestoreBackup(ctx, node.NewMutationKey(), archive, opts, auth.SystemCaller())
			if installed {
				if !errors.Is(err, cause) || !audited || !checked {
					t.Fatalf("rollback audited=%t checked=%t err=%v", audited, checked, err)
				}
			} else if err == nil || errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "requires a balance seed check") || audited {
				t.Fatalf("missing node check for status: audited=%t err=%v", audited, err)
			}
			after, ok, err := r.GetAccount(ctx, "desk")
			if err != nil || !ok || after.Archived || after.EngineAccountID != account.EngineAccountID {
				t.Fatalf("after rollback %+v: %v", after, err)
			}
			if b, ok, err := r.GetBalance(ctx, "desk", "AAPL"); err != nil || !ok || !reflect.DeepEqual(before, b) {
				t.Fatalf("after rollback %+v: %v", b, err)
			}
		})
	}
}
