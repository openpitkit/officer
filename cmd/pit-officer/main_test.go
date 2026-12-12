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

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"go.openpit.dev/officer"
	frameworkapp "go.openpit.dev/officer/framework/app"
	"go.openpit.dev/officer/framework/auth"
	fwbackend "go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/internal/config"
	"go.openpit.dev/officer/internal/nonrelease"
	"go.openpit.dev/officer/internal/polltest"
	officerruntime "go.openpit.dev/officer/internal/runtime"
	"go.openpit.dev/openpit"
)

const testBuildCommit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// testSPA stands in for the embedded panel, which holds only the committed
// placeholder until the web build runs.
func testSPA() (fs.FS, error) {
	return fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, nil
}

func TestDatabaseForRelease(t *testing.T) {
	dir := t.TempDir()
	releasePath := dir + string(filepath.Separator) + "." + string(filepath.Separator) + "officer.db"
	stale := filepath.Join(dir, "officer.db.non-release-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	files := snapshotDatabaseFiles(t, stale, stale+"-wal")
	path, _, _, err := databaseForBuild(releasePath, true, testBuildCommit)
	if err != nil {
		t.Fatal(err)
	}
	if path != releasePath {
		t.Fatalf("release path = %q, want configured path %q", path, releasePath)
	}
	assertDatabaseFilesUnchanged(t, files)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(files) {
		t.Fatalf("release selection created or removed files: got %d, want %d", len(entries), len(files))
	}
}

func TestDatabaseForNonRelease(t *testing.T) {
	for _, withRelease := range []bool{false, true} {
		t.Run(fmt.Sprintf("release-exists-%t", withRelease), func(t *testing.T) {
			dir := t.TempDir()
			releasePath := filepath.Join(dir, "officer.db")
			var files map[string]databaseFileSnapshot
			if withRelease {
				files = snapshotDatabaseFiles(t, releasePath, releasePath+"-wal", releasePath+"-shm", releasePath+"-journal")
			}
			path, ownExists, releaseExists, err := databaseForBuild(releasePath, false, testBuildCommit)
			if err != nil {
				t.Fatal(err)
			}
			want := releasePath + ".non-release-" + testBuildCommit
			if path != want || ownExists || releaseExists != withRelease {
				t.Fatalf("database selection = (%q, %t, %t), want (%q, false, %t)", path, ownExists, releaseExists, want, withRelease)
			}
			assertDatabaseFilesUnchanged(t, files)
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != len(files) {
				t.Fatalf("database selection created files: got %d, want %d", len(entries), len(files))
			}
		})
	}
}

func TestSetupServeRemovesStaleBeforeConfigChecks(t *testing.T) {
	cfg := nonReleaseTestConfig(t)
	cfg.RuntimeLibraryPath = "another-runtime-library"
	releasePath := cfg.SQLitePath
	own := releasePath + ".non-release-" + testBuildCommit
	files := snapshotDatabaseFiles(t, releasePath, releasePath+"-wal", own, own+"-wal", own+"-shm", own+"-journal", filepath.Join(filepath.Dir(releasePath), "unrelated"))
	stale := releasePath + ".non-release-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	snapshotDatabaseFiles(t, stale, stale+"-wal")
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	_, closeApp, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, nil, nil, make(chan lifecycleAction, 1))
	if closeApp != nil {
		t.Cleanup(func() {
			if err := closeApp(); err != nil {
				t.Errorf("close serve: %v", err)
			}
		})
	}
	if err == nil || !strings.Contains(err.Error(), "PIT_RUNTIME_LIBRARY_PATH") {
		t.Fatalf("serve error = %v, want runtime-library path refusal after stale removal", err)
	}
	logged := make(map[string]bool)
	decoder := json.NewDecoder(&logs)
	for {
		var entry struct {
			Level string `json:"level"`
			Path  string `json:"path"`
		}
		if err := decoder.Decode(&entry); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		logged[entry.Path] = entry.Level == "INFO"
	}
	for _, path := range []string{stale, stale + "-wal"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale file %q stat = %v, want not exist", path, err)
		}
		if !logged[path] {
			t.Fatalf("removed path %q missing from info logs: %v", path, logged)
		}
	}
	assertDatabaseFilesUnchanged(t, files)
}

func TestDatabaseForBuildRefusesErrors(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Run("missing-commit", func(t *testing.T) {
		dir := t.TempDir()
		if _, _, _, err := databaseForBuild(filepath.Join(dir, "officer.db"), false, ""); err == nil {
			t.Fatal("database selection accepted a missing commit")
		}
		assertEmptyDirectory(t, dir)
	})
	t.Run("stale-removal", func(t *testing.T) {
		releasePath := filepath.Join(t.TempDir(), "officer.db")
		stale := releasePath + ".non-release-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		if err := os.Mkdir(stale, 0o700); err != nil {
			t.Fatal(err)
		}
		snapshotDatabaseFiles(t, filepath.Join(stale, "child"))
		cfg := config.Config{SQLitePath: releasePath}
		_, closeApp, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, nil, nil, make(chan lifecycleAction, 1))
		if closeApp != nil {
			t.Cleanup(func() {
				if err := closeApp(); err != nil {
					t.Errorf("close serve: %v", err)
				}
			})
		}
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) || pathErr.Op != "remove" || pathErr.Path != stale || !strings.Contains(err.Error(), stale) {
			t.Fatalf("serve error = %v, want a remove *os.PathError for %q", err, stale)
		}
	})
	t.Run("release-is-directory", func(t *testing.T) {
		releasePath := filepath.Join(t.TempDir(), "officer.db")
		if err := os.Mkdir(releasePath, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := databaseForBuild(releasePath, false, testBuildCommit); err == nil {
			t.Fatal("database selection accepted a release path that is a directory")
		}
	})
}

func setup(
	ctx context.Context,
	cfg config.Config,
	logger *slog.Logger,
	fatalHook func(error),
) (*frameworkapp.App, error) {
	appConfig, err := resolveAppConfig(cfg)
	if err != nil {
		return nil, err
	}
	return buildApp(ctx, appConfig, testSPA, logger, fatalHook)
}

func TestSetupRefusesLinkedDatabase(t *testing.T) {
	for _, link := range []string{"symlink", "hard-link", "hard-link-release-symlink"} {
		t.Run(link, func(t *testing.T) {
			cfg := nonReleaseTestConfig(t)
			dir := filepath.Dir(cfg.SQLitePath)
			releaseTarget := cfg.SQLitePath
			if link == "hard-link-release-symlink" {
				releaseTarget = filepath.Join(dir, "release-target.db")
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			fatalHook := func(err error) {
				t.Errorf("unexpected fatal shutdown: %v", err)
			}
			releaseConfig := cfg
			releaseConfig.SQLitePath = releaseTarget
			initial, err := setup(context.Background(), releaseConfig, logger, fatalHook)
			if err != nil {
				t.Fatal(err)
			}
			if err := initial.Close(); err != nil {
				t.Fatal(err)
			}
			releaseBytes, err := os.ReadFile(releaseTarget)
			if err != nil {
				t.Fatal(err)
			}
			releaseInfo, err := os.Stat(releaseTarget)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]databaseFileSnapshot{
				releaseTarget: {data: releaseBytes, modTime: releaseInfo.ModTime()},
			}
			makeSymlink := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
						t.Skipf("os.Symlink requires Windows privilege: %v", err)
					}
					t.Fatal(err)
				}
			}
			if releaseTarget != cfg.SQLitePath {
				makeSymlink(releaseTarget, cfg.SQLitePath)
			}
			own := cfg.SQLitePath + ".non-release-" + testBuildCommit
			reason := "is the release file itself"
			if link == "symlink" {
				makeSymlink(releaseTarget, own)
				reason = "is not a regular file (links and other file types are refused)"
			} else if err := os.Link(releaseTarget, own); err != nil {
				t.Fatal(err)
			}
			entries := snapshotDirectoryEntries(t, dir)
			_, closeApp, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, fatalHook, nil, make(chan lifecycleAction, 1))
			assertDirectoryEntriesUnchanged(t, dir, entries)
			if closeApp != nil {
				if closeErr := closeApp(); closeErr != nil {
					t.Errorf("close unexpectedly opened service: %v", closeErr)
				}
			}
			want := fmt.Sprintf("non-release database %q %s: remove that path before starting", own, reason)
			if err == nil || err.Error() != want {
				t.Errorf("linked database error = %v, want %q", err, want)
			}
			assertDatabaseFilesUnchanged(t, files)
		})
	}
}

func TestSetupServeRelease(t *testing.T) {
	for _, withStale := range []bool{false, true} {
		t.Run(fmt.Sprintf("stale-exists-%t", withStale), func(t *testing.T) {
			cfg := nonReleaseTestConfig(t)
			dir := filepath.Dir(cfg.SQLitePath)
			var files map[string]databaseFileSnapshot
			if withStale {
				stale := cfg.SQLitePath + ".non-release-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
				files = snapshotDatabaseFiles(t, stale, stale+"-wal", stale+".prepare-1")
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			handler, closeApp, err := setupServe(context.Background(), cfg, true, "", testSPA, logger, func(err error) {
				t.Errorf("unexpected fatal shutdown: %v", err)
			}, nil, make(chan lifecycleAction, 1))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := closeApp(); err != nil {
					t.Errorf("close release serve: %v", err)
				}
			})
			assertApplicationSession(t, handler)
			if _, err := os.Stat(cfg.SQLitePath); err != nil {
				t.Fatalf("configured release database stat: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.Contains(entry.Name(), ".non-release-") {
					if _, exists := files[filepath.Join(dir, entry.Name())]; !exists {
						t.Errorf("release serve created non-release entry %q", entry.Name())
					}
				}
			}
			assertDatabaseFilesUnchanged(t, files)
		})
	}
}

func snapshotDirectoryEntries(t *testing.T, dir string) map[string]os.FileInfo {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]os.FileInfo, len(entries))
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = info
	}
	return files
}

func assertDirectoryEntriesUnchanged(t *testing.T, dir string, want map[string]os.FileInfo) {
	t.Helper()
	got := snapshotDirectoryEntries(t, dir)
	if len(got) != len(want) {
		t.Errorf("directory entries changed: got %d, want %d", len(got), len(want))
	}
	for name, before := range want {
		after, exists := got[name]
		if !exists {
			t.Errorf("directory entry %q was removed", name)
			continue
		}
		if !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			t.Errorf("directory entry %q changed", name)
		}
	}
}

func TestSetupServeNonRelease(t *testing.T) {
	cfg := nonReleaseTestConfig(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, closeApp, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	}, nil, make(chan lifecycleAction, 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeApp(); err != nil {
			t.Errorf("close serve: %v", err)
		}
	})
	if got := serveBuildStatus(t, handler); got.Phase != nonrelease.PhaseChoice || got.Release || got.ReleaseDatabaseExists {
		t.Fatalf("initial build status = %+v, want non-release choice without release database", got)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://localhost/app/api/v1/build/database", strings.NewReader(`{"fromRelease":false}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("choose empty database = %d %s, want 202", rec.Code, rec.Body)
	}
	polltest.Until(func() bool {
		got := serveBuildStatus(t, handler)
		if got.Phase == nonrelease.PhaseReady {
			return true
		}
		if got.Phase != nonrelease.PhasePreparing {
			t.Fatalf("build status after choice = %+v, want preparing or ready", got)
		}
		return false
	}) // Build is ready after choosing an empty database.
	assertApplicationSession(t, handler)
	own := cfg.SQLitePath + ".non-release-" + testBuildCommit
	if _, err := os.Stat(own); err != nil {
		t.Fatalf("own database stat: %v", err)
	}
	if _, err := os.Stat(cfg.SQLitePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("release database stat = %v, want not exist", err)
	}
	if err := closeApp(); err != nil {
		t.Fatal(err)
	}

	// The next start must reuse the database without asking for a choice.
	reused, closeReused, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	}, nil, make(chan lifecycleAction, 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeReused(); err != nil {
			t.Errorf("close reused serve: %v", err)
		}
	})
	if got := serveBuildStatus(t, reused); got.Phase != nonrelease.PhaseReady || got.Release {
		t.Fatalf("reused build status = %+v, want non-release ready", got)
	}
	assertApplicationSession(t, reused)
	if err := closeReused(); err != nil {
		t.Fatal(err)
	}
}

func TestSetupServeExplicitDatabase(t *testing.T) {
	for _, release := range []bool{false, true} {
		t.Run(fmt.Sprintf("release=%t", release), func(t *testing.T) {
			cfg := nonReleaseTestConfig(t)
			cfg.SQLitePathExplicit = true
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			stale := cfg.SQLitePath + ".non-release-" + strings.Repeat("a", 40)
			if err := os.WriteFile(stale, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				handler, closeApp, err := setupServe(context.Background(), cfg, release, testBuildCommit, testSPA, logger, func(err error) {
					t.Errorf("unexpected fatal shutdown: %v", err)
				}, nil, make(chan lifecycleAction, 1))
				if err != nil {
					t.Fatal(err)
				}
				assertApplicationSession(t, handler)
				if err := closeApp(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(cfg.SQLitePath); err != nil {
				t.Fatalf("explicit database: %v", err)
			}
			if _, err := os.Stat(cfg.SQLitePath + ".non-release-" + testBuildCommit); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected per-build database: %v", err)
			}
			if data, err := os.ReadFile(stale); err != nil || string(data) != "keep" {
				t.Fatalf("explicit selection changed another database: %q, %v", data, err)
			}
		})
	}
}

func TestSetupServeClosePreventsChoice(t *testing.T) {
	cfg := nonReleaseTestConfig(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, closeApp, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	}, nil, make(chan lifecycleAction, 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeApp(); err != nil {
			t.Errorf("close serve: %v", err)
		}
	})
	gate, ok := handler.Handler.(interface{ Close() })
	if !ok {
		t.Fatal("missing database did not produce a gate")
	}
	// Also drain the gate if the cleanup under test fails to close it.
	t.Cleanup(gate.Close)
	if err := closeApp(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://localhost/app/api/v1/build/database", strings.NewReader(`{"fromRelease":false}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "gate closed") {
		t.Fatalf("database choice after serve cleanup = %d %s, want 409 gate closed", rec.Code, rec.Body)
	}
	assertEmptyDirectory(t, filepath.Dir(cfg.SQLitePath))
}

func TestSetupServeChecksBeforeChoice(t *testing.T) {
	for _, check := range []string{"runtime-library", "master-key"} {
		t.Run(check, func(t *testing.T) {
			cfg := nonReleaseTestConfig(t)
			want := "loaded at process start"
			if check == "runtime-library" {
				cfg.RuntimeLibraryPath = filepath.Join(t.TempDir(), "other-runtime")
			} else {
				t.Setenv(config.EnvMasterKey, "not-base64!")
				want = "master key environment variable"
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			_, closeApp, err := setupServe(context.Background(), cfg, false, testBuildCommit, testSPA, logger, func(err error) {
				t.Errorf("unexpected fatal shutdown: %v", err)
			}, nil, make(chan lifecycleAction, 1))
			if closeApp != nil {
				if err := closeApp(); err != nil {
					t.Fatal(err)
				}
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("serve config error = %v, want %q before choice", err, want)
			}
			assertEmptyDirectory(t, filepath.Dir(cfg.SQLitePath))
		})
	}
}

func TestRunWithoutBuildCommit(t *testing.T) {
	_, want := fwbackend.BuildCommit()
	if want == nil || !strings.Contains(want.Error(), "just build") {
		t.Fatalf("test binary BuildCommit error = %v, want missing commit and recipe", want)
	}
	dir := t.TempDir()
	t.Setenv(config.EnvSQLitePath, filepath.Join(dir, "officer.db"))
	t.Setenv(config.EnvMasterKeyFile, filepath.Join(dir, "master-key"))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runServe([]string{"-open-browser=false"}, logger, nil)
	if err == nil || err.Error() != want.Error() {
		t.Fatalf("serve error = %v, want BuildCommit error %v", err, want)
	}
	assertEmptyDirectory(t, dir)
}

func TestSetupServeInitialConfig(t *testing.T) {
	for _, release := range []bool{false, true} {
		for _, fixture := range []string{"simple", "multi-unsealed", "multi-sealed", "multi-track-only"} {
			t.Run(fmt.Sprintf("release-%t/%s", release, fixture), func(t *testing.T) {
				cfg := nonReleaseTestConfig(t)
				if fixture != "multi-sealed" {
					for _, name := range []string{config.EnvMasterKey, config.EnvMasterKeyFile} {
						if err := os.Unsetenv(name); err != nil {
							t.Fatal(err)
						}
					}
					var err error
					cfg, err = config.Load([]string{"-sqlite-path", cfg.SQLitePath}, os.LookupEnv)
					if err != nil {
						t.Fatal(err)
					}
				}
				initial, err := officer.LoadInitialSetup("../../examples/setup/simple.json")
				if err != nil {
					t.Fatal(err)
				}
				if fixture != "simple" {
					initial.AccountMode = "multi"
				}
				if fixture == "multi-track-only" {
					initial.FundsLimitMode = domain.SpotFundsLimitModeTrackOnly
				}
				if fixture == "multi-sealed" {
					initial.Encryption = "enabled"
				}
				cfg.InitialSetup = initial
				logger := slog.New(slog.NewTextHandler(io.Discard, nil))
				start := func() (http.Handler, func() error, error) {
					return setupServe(context.Background(), cfg, release, testBuildCommit, testSPA, logger,
						func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) }, nil, make(chan lifecycleAction, 1))
				}
				request := func(handler http.Handler, method, path, body string) string {
					t.Helper()
					rec := httptest.NewRecorder()
					req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
					if body != "" {
						req.Header.Set("Content-Type", "application/json")
					}
					handler.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
					}
					return rec.Body.String()
				}
				handler, closeApp, err := start()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := closeApp(); err != nil {
						t.Error(err)
					}
				})
				session := request(handler, http.MethodGet, "/app/api/v1/session", "")
				if !strings.Contains(session, `"setupComplete":true`) || !strings.Contains(session, `"accessMode":"open"`) {
					t.Fatalf("JSON setup session = %s", session)
				}
				mode := request(handler, http.MethodGet, "/api/v1/account-mode", "")
				if !strings.Contains(mode, `"mode":"`+initial.AccountMode+`"`) || strings.Contains(mode, `"restartRequired":true`) {
					t.Fatalf("JSON account mode = %s", mode)
				}
				funds := request(handler, http.MethodGet, "/api/v1/limits/spot-funds-limit-mode", "")
				if !strings.Contains(funds, `"stored":true`) || !strings.Contains(funds, `"mode":"`+string(initial.FundsLimitMode)+`"`) {
					t.Fatalf("JSON funds mode = %s", funds)
				}
				if err := closeApp(); err != nil {
					t.Fatal(err)
				}
				if _, _, err := start(); err == nil || !strings.Contains(err.Error(), "already initialized") {
					t.Fatalf("repeated init error = %v", err)
				}
				cfg.InitialSetup = nil
				handler, closeApp, err = start()
				if err != nil {
					t.Fatalf("open database after refused init: %v", err)
				}
				if got := request(handler, http.MethodGet, "/api/v1/account-mode", ""); got != mode {
					t.Fatalf("refused init changed account mode: %s, want %s", got, mode)
				}
				request(handler, http.MethodPost, "/api/v1/database/reset", `{"confirm":true}`)
				assertApplicationSession(t, handler)
				if err := closeApp(); err != nil {
					t.Fatal(err)
				}
				handler, closeApp, err = start()
				if err != nil {
					t.Fatal(err)
				}
				assertApplicationSession(t, handler)
				if err := closeApp(); err != nil {
					t.Fatal(err)
				}
				cfg.InitialSetup = initial
				handler, closeApp, err = start()
				if err != nil {
					t.Fatalf("initialize unfinished setup: %v", err)
				}
				session = request(handler, http.MethodGet, "/app/api/v1/session", "")
				if !strings.Contains(session, `"setupComplete":true`) {
					t.Fatalf("unfinished setup was not initialized: %s", session)
				}
			})
		}
	}
}

func TestInitialConfigRefusesInvalidBeforeCreatingDatabase(t *testing.T) {
	for _, body := range []string{
		`null`, `{} {}`, `{"unknown":true}`, `{"accountMode":"multi"}`,
		`{"accountMode":"multi","fundsLimitMode":"enforce","encryption":"disabled","signing":"disabled","access":"open"}`,
		`{"accountMode":"multi","fundsLimitMode":"enforce","encryption":"enabled","signing":"disabled","access":"open","acknowledged":true}`,
	} {
		t.Run(body, func(t *testing.T) {
			original := nonReleaseTestConfig(t)
			path := filepath.Join(t.TempDir(), "setup.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load([]string{"-sqlite-path", original.SQLitePath, "-init", path}, os.LookupEnv)
			if err == nil {
				_, _, err = setupServe(context.Background(), cfg, false, testBuildCommit, testSPA,
					slog.New(slog.NewTextHandler(io.Discard, nil)), func(error) {}, nil, make(chan lifecycleAction, 1))
			}
			if err == nil || !strings.Contains(err.Error(), "initial setup") {
				t.Fatalf("invalid JSON setup error = %v", err)
			}
			if _, err := os.Stat(original.SQLitePath + ".non-release-" + testBuildCommit); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid setup created database: %v", err)
			}
		})
	}
}

func nonReleaseTestConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	encodedKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	keyPath := filepath.Join(t.TempDir(), "master-key")
	if err := os.WriteFile(keyPath, []byte(encodedKey), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvMasterKey, encodedKey)
	t.Setenv(config.EnvMasterKeyFile, keyPath)
	t.Setenv(config.EnvSQLitePath, filepath.Join(dir, "officer.db"))
	cfg, err := config.Load(nil, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func serveBuildStatus(t *testing.T, handler http.Handler) nonrelease.Status {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/app/api/v1/build", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /build = %d %s, want 200", rec.Code, rec.Body)
	}
	var got nonrelease.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func assertApplicationSession(t *testing.T, handler http.Handler) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/app/api/v1/session", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accessMode":"setup"`) {
		t.Fatalf("application session = %d %s, want setup session", rec.Code, rec.Body)
	}
}

type databaseFileSnapshot struct {
	data    []byte
	modTime time.Time
}

func snapshotDatabaseFiles(t *testing.T, paths ...string) map[string]databaseFileSnapshot {
	t.Helper()
	files := make(map[string]databaseFileSnapshot, len(paths))
	for _, path := range paths {
		data := []byte("preserve " + filepath.Base(path))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = databaseFileSnapshot{data: data, modTime: info.ModTime()}
	}
	return files
}

func assertDatabaseFilesUnchanged(t *testing.T, files map[string]databaseFileSnapshot) {
	t.Helper()
	for path, want := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("preserved file %q: %v", path, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, want.data) || !info.ModTime().Equal(want.modTime) {
			t.Fatalf("file %q changed: data = %q, modtime = %v; want %q, %v", path, data, info.ModTime(), want.data, want.modTime)
		}
	}
}

func assertEmptyDirectory(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("directory %q has %d entries, want no files created", dir, len(entries))
	}
}

func TestSetupResolvesMasterKey(t *testing.T) {
	const malformedKey = "not-base64!"
	t.Setenv(config.EnvMasterKey, malformedKey)
	t.Setenv(config.EnvMasterKeyFile, filepath.Join(t.TempDir(), "missing-master-key"))

	cfg, err := config.Load(nil, os.LookupEnv)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := setup(context.Background(), cfg, logger, func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	}); err == nil {
		t.Fatal("setup() error = nil")
	} else {
		if !strings.Contains(err.Error(), "master key environment variable") {
			t.Fatalf("setup() error = %v, want environment source", err)
		}
		if strings.Contains(err.Error(), malformedKey) {
			t.Fatalf("setup() error exposes key material: %v", err)
		}
	}
}

func TestSetupRejectsARuntimeLibraryPathTheProcessDidNotStartWith(t *testing.T) {
	const configured = "/nonexistent/openpit-runtime-other"
	sqlitePath := filepath.Join(t.TempDir(), "officer.db")
	cfg, err := config.Load([]string{
		"-runtime-library-path", configured, "-sqlite-path", sqlitePath,
	}, os.LookupEnv)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app, err := setup(context.Background(), cfg, logger, func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	})
	if err == nil {
		_ = app.Close()
		t.Fatal("setup accepted a runtime library path the process did not start with")
	}
	for _, want := range []string{
		fmt.Sprintf("%q", configured),
		fmt.Sprintf("%q", openpit.RuntimeLibraryPath()),
		"loaded at process start",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("setup() error = %v, want it to contain %s", err, want)
		}
	}
	if _, statErr := os.Stat(sqlitePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("database stat = %v, want setup to fail before opening the store", statErr)
	}
}

func TestSetupHandsAllowedHostsToRegister(t *testing.T) {
	cfg, err := config.Load([]string{
		"-sqlite-path", filepath.Join(t.TempDir(), "officer.db"),
	}, os.LookupEnv)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// Load refuses this name itself; setting it after Load shows the name
	// reaches Register.
	cfg.AllowedHosts = []string{"officer:8787"}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app, err := setup(context.Background(), cfg, logger, func(err error) {
		t.Errorf("unexpected fatal shutdown: %v", err)
	})
	if err == nil {
		_ = app.Close()
		t.Fatal("setup accepted the allowed host officer:8787")
	}
	if !strings.Contains(err.Error(), `"officer:8787"`) {
		t.Fatalf("setup() error = %v, want it to name the refused host", err)
	}
}

func TestCheckRuntimeLibraryPath(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	loaded := filepath.Join(directory, "runtime.dll")
	separator := string(filepath.Separator)
	tests := []struct {
		name       string
		configured string
		loaded     string
		wantErr    bool
	}{
		{name: "not configured", configured: "", loaded: loaded},
		{name: "same path", configured: loaded, loaded: loaded},
		{name: "trailing slash", configured: loaded + separator, loaded: loaded},
		{name: "forward slashes", configured: filepath.ToSlash(loaded), loaded: loaded},
		{name: "padded", configured: " " + directory + separator + "." + separator + "runtime.dll ", loaded: loaded},
		{name: "different path", configured: filepath.Join(directory, "other.dll"), loaded: loaded, wantErr: true},
		{name: "blank", configured: " ", loaded: loaded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := checkRuntimeLibraryPath(tt.configured, tt.loaded)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("checkRuntimeLibraryPath(%q, %q) = %v, want nil",
						tt.configured, tt.loaded, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("checkRuntimeLibraryPath(%q, %q) = nil, want a mismatch",
					tt.configured, tt.loaded)
			}
			for _, want := range []string{
				fmt.Sprintf("%q", strings.TrimSpace(tt.configured)),
				fmt.Sprintf("%q", tt.loaded),
				"loaded at process start",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v, want it to contain %s", err, want)
				}
			}
		})
	}
}

func TestUtilityCommandsDoNotResolveMasterKey(t *testing.T) {
	t.Setenv(config.EnvMasterKey, "not-base64!")
	t.Setenv(config.EnvMasterKeyFile, filepath.Join(t.TempDir(), "missing-master-key"))

	t.Run("healthcheck", func(t *testing.T) {
		t.Setenv(config.EnvSQLitePath, filepath.Join(t.TempDir(), "officer.db"))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" {
				t.Errorf("request path = %q, want /healthz", r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		addr := strings.TrimPrefix(server.URL, "http://")
		if err := runHealthcheck([]string{"-http-addr", addr}); err != nil {
			t.Fatalf("runHealthcheck: %v", err)
		}
	})

	t.Run("dashboard", func(t *testing.T) {
		sqlitePath := filepath.Join(t.TempDir(), "officer.db")
		t.Setenv(config.EnvSQLitePath, sqlitePath)
		cfg := config.Config{SQLitePath: sqlitePath}
		if err := officerruntime.Write(cfg, officerruntime.State{
			Addr: "127.0.0.1:8787",
			URL:  "http://127.0.0.1:8787/",
		}); err != nil {
			t.Fatalf("Write runtime state: %v", err)
		}

		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		if err := runDashboard([]string{"-no-open"}, logger); err != nil {
			t.Fatalf("runDashboard: %v", err)
		}
	})
}

func TestServiceLifecycleHandlerAuditsBeforeAccepting(t *testing.T) {
	t.Parallel()
	requests := make(chan lifecycleAction, 1)
	var recordedAction lifecycleAction
	var recordedCaller domain.Caller
	controller := &serviceLifecycleController{
		requests: requests,
		record: func(ctx context.Context, action lifecycleAction) error {
			caller, err := auth.CallerFromContext(ctx)
			if err != nil {
				return err
			}
			recordedAction = action
			recordedCaller = caller
			return nil
		},
	}
	handler := controller.handler(lifecycleRestart)

	req := httptest.NewRequest(http.MethodPost, "/app/api/v1/service/restart", nil)
	req = req.WithContext(auth.ContextWithCaller(req.Context(), domain.Caller{
		Source:    domain.SourcePanel,
		Principal: domain.PrincipalOperator,
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if recordedAction != lifecycleRestart ||
		recordedCaller.Source != domain.SourcePanel ||
		recordedCaller.Principal != domain.PrincipalOperator {
		t.Fatalf("recorded = (%q, %+v), want restart from panel operator",
			recordedAction, recordedCaller)
	}
	select {
	case got := <-requests:
		if got != lifecycleRestart {
			t.Fatalf("request = %q, want %q", got, lifecycleRestart)
		}
	default:
		t.Fatalf("lifecycle request was not queued")
	}
}

func TestServiceLifecycleHandlerRejectsWhenAuditFails(t *testing.T) {
	t.Parallel()
	requests := make(chan lifecycleAction, 1)
	controller := &serviceLifecycleController{
		requests: requests,
		record: func(context.Context, lifecycleAction) error {
			return errors.New("audit failed")
		},
	}
	handler := controller.handler(lifecycleRestart)

	req := httptest.NewRequest(http.MethodPost, "/app/api/v1/service/restart", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	select {
	case got := <-requests:
		t.Fatalf("queued lifecycle request despite audit failure: %q", got)
	default:
	}
}

func TestLifecycleAuditMapsKnownActionsAndRejectsUnknown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		action     lifecycleAction
		wantAction domain.AuditAction
		wantDetail string
	}{
		{lifecycleRestart, domain.AuditActionRestartService, "Service restart requested"},
		{lifecycleStop, domain.AuditActionStopService, "Service stop requested"},
	}
	for _, tt := range tests {
		gotAction, gotDetail, err := lifecycleAudit(tt.action)
		if err != nil {
			t.Fatalf("lifecycleAudit(%q) error = %v", tt.action, err)
		}
		if gotAction != tt.wantAction || gotDetail.Text != tt.wantDetail {
			t.Fatalf("lifecycleAudit(%q) = (%q, %q), want (%q, %q)",
				tt.action, gotAction, gotDetail.Text, tt.wantAction, tt.wantDetail)
		}
	}

	gotAction, gotDetail, err := lifecycleAudit(lifecycleAction("pause"))
	if err == nil {
		t.Fatalf("lifecycleAudit(%q) = (%q, %q), want an error", "pause", gotAction, gotDetail)
	}
	if gotAction != "" {
		t.Fatalf("lifecycleAudit(%q) audit action = %q, want none", "pause", gotAction)
	}
	if !strings.Contains(err.Error(), `"pause"`) {
		t.Fatalf("lifecycleAudit error = %v, want it to name the action", err)
	}
}

func TestDrainHTTPForcesHungRequestClosed(t *testing.T) {
	t.Parallel()
	drain := func(t *testing.T, forced time.Duration, handler http.HandlerFunc, during func(drained <-chan error)) string {
		t.Helper()
		started := make(chan struct{})
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			handler(w, r)
		}))
		connections := countConnections(server.Config)
		server.Start()
		t.Cleanup(server.Close)
		answered := make(chan error, 1)
		go func() {
			resp, err := http.Get(server.URL)
			if err == nil {
				err = resp.Body.Close()
			}
			answered <- err
		}()
		<-started

		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		drained := make(chan error, 1)
		go func() {
			drained <- drainHTTP(server.Config, connections, time.Millisecond, forced, logger)
		}()
		during(drained)
		if err := <-drained; err != nil {
			t.Fatalf("drainHTTP = %v, want a hung request to end the drain without an error", err)
		}
		if err := <-answered; err == nil {
			t.Error("the hung request was answered, want its connection closed")
		}
		return logs.String()
	}
	t.Run("handler returns once its connection closes", func(t *testing.T) {
		t.Parallel()
		closed, finish := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(finish) })
		defer release()
		logs := drain(t, time.Minute, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			close(closed)
			// The work a handler still does after its caller is gone.
			<-finish
		}, func(drained <-chan error) {
			<-closed
			select {
			case err := <-drained:
				t.Fatalf("drainHTTP = %v while the handler was running", err)
			case <-time.After(50 * time.Millisecond):
			}
			release()
		})
		if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "http drain timed out") ||
			strings.Contains(logs, "still running") {
			t.Errorf("log = %q, want only a warning about the timed-out drain", logs)
		}
	})
	t.Run("handler never returns", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		// Before the cleanup that waits for the handler.
		defer close(release)
		logs := drain(t, time.Millisecond, func(http.ResponseWriter, *http.Request) { <-release }, func(<-chan error) {})
		if !strings.Contains(logs, "still running") {
			t.Errorf("log = %q, want a warning about the running request", logs)
		}
	})
}

func TestRestartProcessArgsPinsHTTPAddr(t *testing.T) {
	t.Parallel()
	const addr = "127.0.0.1:54321"
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "initialization is not replayed",
			in:   []string{"pit-officer", "serve", "-init", "setup.json", "-http-addr", "127.0.0.1:0", "--init=other.json"},
			want: []string{"pit-officer", "serve", "-http-addr", addr, "-open-browser=false"},
		},
		{
			name: "initialization spelling as a file path is preserved",
			in:   []string{"pit-officer", "serve", "-sqlite-path", "-init", "--init", "setup.json"},
			want: []string{"pit-officer", "serve", "-sqlite-path", "-init", "-http-addr", addr, "-open-browser=false"},
		},
		{
			name: "append",
			in:   []string{"pit-officer", "serve", "-sqlite-path", "db.sqlite"},
			want: []string{
				"pit-officer", "serve", "-sqlite-path", "db.sqlite",
				"-http-addr", addr, "-open-browser=false",
			},
		},
		{
			name: "replace separate short flag",
			in: []string{
				"pit-officer", "serve", "-http-addr", "127.0.0.1:0",
			},
			want: []string{
				"pit-officer", "serve", "-http-addr", addr,
				"-open-browser=false",
			},
		},
		{
			name: "replace separate long flag",
			in: []string{
				"pit-officer", "serve", "--http-addr", "127.0.0.1:0",
			},
			want: []string{
				"pit-officer", "serve", "--http-addr", addr,
				"-open-browser=false",
			},
		},
		{
			name: "replace joined short flag",
			in:   []string{"pit-officer", "serve", "-http-addr=127.0.0.1:0"},
			want: []string{
				"pit-officer", "serve", "-http-addr=" + addr,
				"-open-browser=false",
			},
		},
		{
			name: "replace joined long flag",
			in:   []string{"pit-officer", "serve", "--http-addr=127.0.0.1:0"},
			want: []string{
				"pit-officer", "serve", "--http-addr=" + addr,
				"-open-browser=false",
			},
		},
		{
			name: "complete missing value",
			in:   []string{"pit-officer", "serve", "-http-addr"},
			want: []string{
				"pit-officer", "serve", "-http-addr", addr,
				"-open-browser=false",
			},
		},
		{
			name: "override open browser",
			in: []string{
				"pit-officer", "serve", "-open-browser=true",
				"-http-addr", "127.0.0.1:0",
			},
			want: []string{
				"pit-officer", "serve", "-open-browser=true",
				"-http-addr", addr, "-open-browser=false",
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			original := append([]string(nil), tt.in...)
			got := restartProcessArgs(tt.in, addr)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("restartProcessArgs() = %#v, want %#v", got, tt.want)
			}
			if !reflect.DeepEqual(tt.in, original) {
				t.Fatalf("restartProcessArgs mutated input: %#v", tt.in)
			}
		})
	}
}
