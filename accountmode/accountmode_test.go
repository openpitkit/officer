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

package accountmode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/businesscsv"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/node"
	fwtrading "go.openpit.dev/officer/framework/trading"
	"go.openpit.dev/officer/internal/store/sqlite"
)

// clientCaller is a client of the control plane; auth.SystemCaller() is the
// venue processing.
var clientCaller = domain.Caller{
	Source: domain.SourceAPI, Principal: domain.PrincipalOperator,
}

// desk is the default account of the single-account scope under test; other
// is an account it does not act on.
const (
	desk  domain.AccountID = "desk"
	other domain.AccountID = "other"
)

func TestSingleAccountScopeForClient(t *testing.T) {
	scope := singleAccount{account: desk, inner: backend.EveryAccount{}}
	if got := scope.Features(); got != (backend.AccountFeatures{Account: desk}) {
		t.Fatalf("Features() = %+v, want the default account fixed", got)
	}
	restriction := domain.AccountRestriction{Account: desk, IncludeUnowned: true}
	for _, requested := range []domain.AccountID{"", desk} {
		if got, err := scope.Account(clientCaller, requested); err != nil || got != desk {
			t.Errorf("Account(%q) = %q, %v; want %q", requested, got, err, desk)
		}
		if got, err := scope.List(clientCaller, requested); err != nil || got != restriction {
			t.Errorf("List(%q) = %+v, %v; want %+v", requested, got, err, restriction)
		}
		if err := scope.Visible(clientCaller, requested); err != nil {
			t.Errorf("Visible(%q) = %v, want nil", requested, err)
		}
	}

	_, err := scope.Account(clientCaller, other)
	assertSingleModeRefusal(t, "Account", err, "/account")
	if err != nil && !strings.Contains(err.Error(), `"desk"`) {
		t.Errorf("Account refusal %q does not name the default account", err)
	}
	_, err = scope.List(clientCaller, other)
	assertSingleModeRefusal(t, "List", err, "/account")
	if err := scope.Visible(clientCaller, other); !errors.Is(err, domain.ErrNotFound) ||
		strings.Contains(err.Error(), string(other)) {
		t.Errorf("Visible(%q) = %v, want not found naming no account", other, err)
	}

	for requested, want := range map[domain.MissingAccountPolicy]domain.MissingAccountPolicy{
		"":                          domain.MissingAccountReject,
		domain.MissingAccountCreate: domain.MissingAccountCreate,
		domain.MissingAccountReject: domain.MissingAccountReject,
		"maybe":                     "maybe",
	} {
		if got, err := scope.MissingAccount(clientCaller, requested); err != nil || got != want {
			t.Errorf("MissingAccount(%q) = %q, %v; want %q", requested, got, err, want)
		}
	}

	if err := scope.Group(clientCaller, ""); err != nil {
		t.Errorf("Group(\"\") = %v, want nil", err)
	}
	assertSingleModeRefusal(t, "Group", scope.Group(clientCaller, "desk-group"), "/accountGroup")
	if err := scope.ManageAccounts(clientCaller); !errors.Is(err, domain.ErrAccountsNotManaged) {
		t.Errorf("ManageAccounts = %v, want accounts not managed", err)
	}
}

func TestSingleAccountScopeForSystemCaller(t *testing.T) {
	scope := singleAccount{account: desk, inner: backend.EveryAccount{}}
	every := backend.EveryAccount{}
	system := auth.SystemCaller()
	for _, account := range []domain.AccountID{"", desk, other} {
		got, gotErr := scope.Account(system, account)
		want, wantErr := every.Account(system, account)
		if got != want || !errors.Is(gotErr, wantErr) {
			t.Errorf("Account(%q) = %q, %v; want %q, %v", account, got, gotErr, want, wantErr)
		}
		gotList, gotErr := scope.List(system, account)
		wantList, wantErr := every.List(system, account)
		if gotList != wantList || !errors.Is(gotErr, wantErr) {
			t.Errorf("List(%q) = %+v, %v; want %+v, %v", account, gotList, gotErr, wantList, wantErr)
		}
		if got, want := scope.Visible(system, account), every.Visible(system, account); !errors.Is(got, want) {
			t.Errorf("Visible(%q) = %v, want %v", account, got, want)
		}
	}
	for _, policy := range []domain.MissingAccountPolicy{
		"", domain.MissingAccountCreate, domain.MissingAccountReject,
	} {
		got, gotErr := scope.MissingAccount(system, policy)
		want, wantErr := every.MissingAccount(system, policy)
		if got != want || !errors.Is(gotErr, wantErr) {
			t.Errorf("MissingAccount(%q) = %q, %v; want %q, %v", policy, got, gotErr, want, wantErr)
		}
	}
	for _, group := range []string{"", "desk-group"} {
		if got, want := scope.Group(system, group), every.Group(system, group); !errors.Is(got, want) {
			t.Errorf("Group(%q) = %v, want %v", group, got, want)
		}
	}
	if got, want := scope.ManageAccounts(system), every.ManageAccounts(system); !errors.Is(got, want) {
		t.Errorf("ManageAccounts = %v, want %v", got, want)
	}
}

// TestSingleAccountScopeReaskedWithItsAnswer re-asks the scope with its own
// answers, as SendPaperOrder does with the account and policy it resolved.
func TestSingleAccountScopeReaskedWithItsAnswer(t *testing.T) {
	scope := singleAccount{account: desk, inner: backend.EveryAccount{}}
	account, err := scope.Account(clientCaller, "")
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if again, err := scope.Account(clientCaller, account); err != nil || again != account {
		t.Errorf("Account(%q) = %q, %v; want the same answer", account, again, err)
	}
	policy, err := scope.MissingAccount(clientCaller, "")
	if err != nil {
		t.Fatalf("MissingAccount: %v", err)
	}
	if again, err := scope.MissingAccount(clientCaller, policy); err != nil || again != policy {
		t.Errorf("MissingAccount(%q) = %q, %v; want the same answer", policy, again, err)
	}
}

func TestLoadBuildsTheStoredScope(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings [][2]string
		want     backend.AccountScope
	}{
		{"no mode", nil, backend.EveryAccount{}},
		{"multi", [][2]string{{SettingKeyMode, ModeMulti}}, backend.EveryAccount{}},
		{
			"single",
			[][2]string{{SettingKeyMode, "single:desk"}},
			singleAccount{account: desk, inner: backend.EveryAccount{}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newTestNode(t)
			createAccounts(t, n, desk)
			storeSettings(t, n, tc.settings...)
			got, err := Load(context.Background(), n)
			if err != nil || got.held() != tc.want {
				t.Fatalf("Load = %#v, %v; want %#v", got, err, tc.want)
			}
			if rows := auditRows(t, n, domain.AuditActionCreateAccount); len(rows) != 1 {
				t.Fatalf("create_account audit rows = %+v, want only the seeded one", rows)
			}
		})
	}
}

func TestRealmsInOneProcessKeepTheirOwnMode(t *testing.T) {
	ctx := clientContext()
	realmA := newRealmTestNode(t, "realm-a")
	createAccounts(t, realmA, other)
	storeSettings(t, realmA, [2]string{SettingKeyMode, ModeMulti})
	realmB := newRealmTestNode(t, "realm-b")
	createAccounts(t, realmB, desk)
	storeSettings(t, realmB, [2]string{SettingKeyMode, "single:desk"})

	scopeA, err := Load(ctx, realmA)
	if err != nil {
		t.Fatalf("Load(realm-a): %v", err)
	}
	if got := scopeA.Features(); got != (backend.AccountFeatures{}) {
		t.Fatalf("Load(realm-a) features = %#v, want every account", got)
	}
	scopeB, err := Load(ctx, realmB)
	if err != nil {
		t.Fatalf("Load(realm-b): %v", err)
	}
	if got := scopeB.Features(); got != (backend.AccountFeatures{Account: desk}) {
		t.Fatalf("Load(realm-b) features = %#v, want the single-account features of desk", got)
	}

	cpA := newTestControlPlane(t, realmA, scopeA)
	state, err := Apply(ctx, cpA, Request{Mode: ModeSingle, Account: string(other)})
	assertState(t, state, err, ModeSingle, other, "", true)
	assertStored(t, realmA, ModeSingle, other)
	if got := scopeA.Features(); got != (backend.AccountFeatures{}) {
		t.Fatalf("realm-a features after Apply = %#v, want every account", got)
	}
	if got := scopeB.Features(); got != (backend.AccountFeatures{Account: desk}) {
		t.Fatalf("realm-b features after Apply on realm-a = %#v, want the single-account features of desk", got)
	}
	assertStored(t, realmB, ModeSingle, desk)

	reloadedA, err := Load(ctx, realmA)
	if err != nil {
		t.Fatalf("reload realm-a: %v", err)
	}
	if got := reloadedA.Features(); got != (backend.AccountFeatures{Account: other}) {
		t.Fatalf("reloaded realm-a features = %#v, want the single-account features of other", got)
	}
	reloadedB, err := Load(ctx, realmB)
	if err != nil {
		t.Fatalf("reload realm-b: %v", err)
	}
	if got := reloadedB.Features(); got != (backend.AccountFeatures{Account: desk}) {
		t.Fatalf("reloaded realm-b features = %#v, want the single-account features of desk", got)
	}

	cpB := newTestControlPlane(t, realmB, scopeB)
	state, err = ApplyDuringSetup(ctx, cpB, scopeB, &setupGate{}, Request{Mode: ModeMulti})
	assertState(t, state, err, ModeMulti, "", "", false)
	if got := scopeB.Features(); got != (backend.AccountFeatures{}) {
		t.Fatalf("realm-b features after its live switch = %#v, want every account", got)
	}
	assertStored(t, realmB, ModeMulti, "")
	if got := scopeA.Features(); got != (backend.AccountFeatures{}) {
		t.Fatalf("original realm-a features after realm-b live switch = %#v, want every account", got)
	}
	if got := reloadedA.Features(); got != (backend.AccountFeatures{Account: other}) {
		t.Fatalf("reloaded realm-a features after realm-b live switch = %#v, want the single-account features of other", got)
	}
	assertStored(t, realmA, ModeSingle, other)
	if rows := auditRows(t, realmA, domain.AuditActionCreateAccount); len(rows) != 1 || rows[0].Account != other {
		t.Fatalf("realm-a create_account audit rows = %+v, want only the seeded one for other", rows)
	}
}

func TestLoadRequiresAccountModeHost(t *testing.T) {
	decorated := struct{ node.Node }{newTestNode(t)}
	if _, err := Load(t.Context(), decorated); err == nil || !strings.Contains(err.Error(), "AccountModeHost") {
		t.Fatalf("load without AccountModeHost: %v", err)
	}
}

func TestArchivedSingleDefault(t *testing.T) {
	ctx := clientContext()
	n := newTestNode(t)
	createAccounts(t, n, desk)
	caller := auth.SystemCaller()
	key := node.NewMutationKey()
	set := func(archived bool) error {
		_, _, err := n.SetAccountArchived(ctx, key, desk, node.AccountStatusChange{Archived: archived}, caller)
		return err
	}
	refused := func(err error) {
		t.Helper()
		if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "desk") || !strings.Contains(err.Error(), "single-account") {
			t.Fatalf("single-account refusal: %v", err)
		}
	}
	if err := set(true); err != nil {
		t.Fatal(err)
	}
	cp := newTestControlPlane(t, n, backend.EveryAccount{})
	for _, code := range []string{"desk", ""} {
		_, err := Apply(ctx, cp, Request{Mode: ModeSingle, Account: code})
		refused(err)
	}
	storeSettings(t, n, [2]string{SettingKeyMode, "single:desk"})
	_, err := Load(ctx, n)
	refused(err)
	if err := set(false); err != nil {
		t.Fatal(err)
	}
	scope, err := Load(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	storeSettings(t, n, [2]string{SettingKeyMode, ModeMulti})
	refused(set(true))
	if scope.Features().Account != desk {
		t.Fatal("running default changed")
	}
}

func TestArchiveSavedModeAndPartialRestore(t *testing.T) {
	ctx := clientContext()
	n := newTestNode(t)
	createAccounts(t, n, desk)
	scope, err := Load(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	cp := newTestControlPlane(t, n, scope)
	if _, err := Apply(ctx, cp, Request{Mode: ModeSingle, Account: "desk"}); err != nil {
		t.Fatal(err)
	}
	key := node.NewMutationKey()
	caller := auth.SystemCaller()
	set := func() error {
		_, _, err := n.SetAccountArchived(ctx, key, desk, node.AccountStatusChange{Archived: true}, caller)
		return err
	}
	if err := set(); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("archive saved default: %v", err)
	}
	archive, err := n.ExportBackup(ctx, key, backup.Scope{All: true}, caller)
	if err != nil {
		t.Fatal(err)
	}
	archive.Data.Accounts[0].Archived = true
	restore := func(section backup.Section) {
		t.Helper()
		_, _, err := n.RestoreBackup(ctx, key, archive, backup.RestoreOptions{Mode: backup.RestoreModeOverwrite, Scope: backup.Scope{Sections: []backup.Section{section}}}, caller)
		if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "desk") {
			t.Fatalf("restore %s: %v", section, err)
		}
	}
	restore(backup.SectionAccountsGroups)
	if row, _, err := n.GetAccountState(ctx, desk); err != nil || row.Archived {
		t.Fatalf("refused restore committed: %+v %v", row, err)
	}
	if _, err := Apply(ctx, cp, Request{Mode: ModeMulti}); err != nil {
		t.Fatal(err)
	}
	if err := set(); err != nil {
		t.Fatal(err)
	}
	if err := n.SetSetting(ctx, key, SettingKeyMode, "single:desk", caller); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "desk") {
		t.Fatalf("save archived default: %v", err)
	}
	restore(backup.SectionGeneralSettings)
	assertStored(t, n, ModeMulti, "")
}

func TestLoadRecreatesMissingDefaultAccount(t *testing.T) {
	ctx := context.Background()
	n := newTestNode(t)
	storeSettings(t, n, [2]string{SettingKeyMode, "single:desk"})
	got, err := Load(ctx, n)
	if err != nil || got.held() != (singleAccount{account: desk, inner: backend.EveryAccount{}}) {
		t.Fatalf("Load = %#v, %v; want the single-account scope of desk", got, err)
	}
	if _, _, err := n.GetAccountState(ctx, desk); err != nil {
		t.Fatalf("default account after Load: %v", err)
	}
	rows := auditRows(t, n, domain.AuditActionCreateAccount)
	if len(rows) != 1 || rows[0].Account != desk ||
		rows[0].Source != domain.SourceSystem || rows[0].Actor != "" {
		t.Fatalf("create_account audit rows = %+v, want one for desk by the system", rows)
	}
}

func TestLoadRefusesCorruptSetting(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings [][2]string
		want     []string
	}{
		{
			"single without an account",
			[][2]string{{SettingKeyMode, ModeSingle}},
			[]string{SettingKeyMode, `"single"`},
		},
		{
			"single with an empty account",
			[][2]string{{SettingKeyMode, "single:"}},
			[]string{SettingKeyMode, "default account"},
		},
		{
			"single with an invalid account",
			[][2]string{{SettingKeyMode, "single: desk"}},
			[]string{SettingKeyMode, "default account"},
		},
		{
			"unknown mode",
			[][2]string{{SettingKeyMode, "solo"}},
			[]string{SettingKeyMode, `"solo"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newTestNode(t)
			storeSettings(t, n, tc.settings...)
			scope, err := Load(context.Background(), n)
			if err == nil {
				t.Fatalf("Load = %#v, want an error", scope)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Load error %q does not name %s", err, want)
				}
			}
			if rows := auditRows(t, n, domain.AuditActionCreateAccount); len(rows) != 0 {
				t.Errorf("create_account audit rows = %+v, want none", rows)
			}
		})
	}
}

func TestChosenReadsWithoutCreatingAccounts(t *testing.T) {
	for _, tc := range []struct {
		name, value             string
		stored, chosen, invalid bool
	}{
		{name: "absent"},
		{name: "multi", value: ModeMulti, stored: true, chosen: true},
		{name: "single missing account", value: "single:desk", stored: true, chosen: true},
		{name: "empty", stored: true, invalid: true},
		{name: "unknown", value: "solo", stored: true, invalid: true},
		{name: "invalid account", value: "single: desk", stored: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newTestNode(t)
			if tc.stored {
				storeSettings(t, n, [2]string{SettingKeyMode, tc.value})
			}
			chosen, err := Chosen(context.Background(), n)
			if chosen != tc.chosen || (err != nil) != tc.invalid {
				t.Fatalf("Chosen = %t, %v; want %t, invalid=%t", chosen, err, tc.chosen, tc.invalid)
			}
			if rows := auditRows(t, n, domain.AuditActionCreateAccount); len(rows) != 0 {
				t.Fatalf("Chosen created accounts: %+v", rows)
			}
		})
	}
}

func TestReadReportsStoredChoice(t *testing.T) {
	ctx := clientContext()
	n := newTestNode(t)
	cp := newTestControlPlane(t, n, backend.EveryAccount{})
	state, err := Read(ctx, cp)
	if err != nil || state.Mode != nil || state.Account != "" ||
		!state.Features.Accounts() || state.RestartRequired {
		t.Fatalf("Read with no mode = %s, %v; want no mode and no restart", describe(state), err)
	}
	storeSettings(t, n, [2]string{SettingKeyMode, ModeMulti})
	state, err = Read(ctx, cp)
	if err != nil || state.Mode == nil || *state.Mode != ModeMulti || state.Account != "" ||
		state.RestartRequired {
		t.Fatalf("Read under multi = %s, %v; want multi, no account and no restart",
			describe(state), err)
	}
	storeSettings(t, n, [2]string{SettingKeyMode, "single:desk"})
	state, err = Read(ctx, cp)
	if err != nil || state.Mode == nil || *state.Mode != ModeSingle || state.Account != "desk" ||
		!state.RestartRequired {
		t.Fatalf("Read under single = %s, %v; want single on desk and a restart",
			describe(state), err)
	}
	storeSettings(t, n, [2]string{SettingKeyMode, "solo"})
	if state, err := Read(ctx, cp); err == nil || !strings.Contains(err.Error(), `"solo"`) {
		t.Fatalf("Read with an unknown mode = %s, %v; want an error naming it", describe(state), err)
	}
}

func TestReselectMissingRunningDefault(t *testing.T) {
	ctx := clientContext()
	n := newTestNode(t)
	cp := newTestControlPlane(t, n, singleAccount{account: desk, inner: backend.EveryAccount{}})
	if _, err := Apply(ctx, cp, Request{Mode: ModeMulti}); err != nil {
		t.Fatal(err)
	}
	state, err := Apply(ctx, cp, Request{Mode: ModeSingle})
	assertState(t, state, err, ModeSingle, desk, desk, false)
	assertStored(t, n, ModeSingle, desk)
}

func TestApplyMulti(t *testing.T) {
	ctx := clientContext()
	t.Run("running multi", func(t *testing.T) {
		n := newTestNode(t)
		cp := newTestControlPlane(t, n, backend.EveryAccount{})
		state, err := Apply(ctx, cp, Request{Mode: ModeMulti})
		assertState(t, state, err, ModeMulti, "", "", false)
		assertStored(t, n, ModeMulti, "")
	})
	t.Run("running single", func(t *testing.T) {
		n := newTestNode(t)
		createAccounts(t, n, desk)
		storeSettings(t, n, [2]string{SettingKeyMode, "single:desk"})
		scope := singleAccount{account: desk, inner: backend.EveryAccount{}}
		cp := newTestControlPlane(t, n, scope)
		_, err := cp.SetAccountStatus(ctx, desk, domain.AccountStatusArchived)
		if !errors.Is(err, domain.ErrAccountsNotManaged) {
			t.Fatalf("SetAccountStatus = %v, want ErrAccountsNotManaged", err)
		}
		if !strings.Contains(err.Error(), `"desk"`) || !strings.Contains(err.Error(), "single-account mode") {
			t.Fatalf("SetAccountStatus = %v, want account and mode", err)
		}
		state, err := Apply(ctx, cp, Request{Mode: ModeMulti})
		assertState(t, state, err, ModeMulti, "", desk, true)
		assertStored(t, n, ModeMulti, "")
		if features := cp.AccountFeatures(); features.Account != desk {
			t.Fatalf("running features after Apply = %+v, want desk kept", features)
		}
		// Choosing the running account again, by omission or by name,
		// cancels the pending switch.
		for _, account := range []string{"", "desk"} {
			state, err = Apply(ctx, cp, Request{Mode: ModeSingle, Account: account})
			assertState(t, state, err, ModeSingle, desk, desk, false)
			assertStored(t, n, ModeSingle, desk)
		}
	})
}

func TestApplyDuringSetup(t *testing.T) {
	ctx := clientContext()
	t.Run("in setup", func(t *testing.T) {
		n := newTestNode(t)
		scope, err := Load(context.Background(), n)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cp := newTestControlPlane(t, n, scope)
		gate := &setupGate{}
		state, err := ApplyDuringSetup(ctx, cp, scope, gate, Request{Mode: ModeSingle})
		assertState(t, state, err, ModeSingle, defaultAccount, defaultAccount, false)
		assertStored(t, n, ModeSingle, defaultAccount)
		if gate.runs != 1 || !state.Live {
			t.Fatalf("gate ran %d steps, live %v; want 1 and live", gate.runs, state.Live)
		}
		// The running control plane enforces single-account mode at once.
		if _, err := cp.CreateAccount(ctx, domain.Account{Code: desk}, domain.MissingAssetCreate); !errors.Is(
			err, domain.ErrAccountsNotManaged,
		) {
			t.Fatalf("CreateAccount after the switch = %v, want a single-account refusal", err)
		}
		// And back: multi-account mode takes effect at once as well.
		state, err = ApplyDuringSetup(ctx, cp, scope, gate, Request{Mode: ModeMulti})
		assertState(t, state, err, ModeMulti, "", "", false)
		if _, err := cp.CreateAccount(ctx, domain.Account{Code: desk}, domain.MissingAssetCreate); err != nil {
			t.Fatalf("CreateAccount after switching back = %v, want nil", err)
		}
	})
	t.Run("refused in setup", func(t *testing.T) {
		n := newTestNode(t)
		scope, err := Load(context.Background(), n)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cp := newTestControlPlane(t, n, scope)
		createAccounts(t, n, desk, other)
		state, err := ApplyDuringSetup(ctx, cp, scope, &setupGate{}, Request{Mode: ModeSingle})
		if !validationAt("/account", "required")(err) {
			t.Fatalf("ApplyDuringSetup = %s, %v; want the account required", describe(state), err)
		}
		if scope.held() != (backend.EveryAccount{}) {
			t.Fatalf("scope after a refusal = %#v, want every account kept", scope.held())
		}
	})
	t.Run("settings unreadable after the write", func(t *testing.T) {
		n := newTestNode(t)
		scope, err := Load(context.Background(), n)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		// The answer comes from the write itself: no read back can fail once
		// the choice is stored and in effect.
		cp := &failingReadBack{ControlPlane: newTestControlPlane(t, n, scope)}
		state, err := ApplyDuringSetup(ctx, cp, scope, &setupGate{}, Request{Mode: ModeSingle})
		assertState(t, state, err, ModeSingle, defaultAccount, defaultAccount, false)
		assertStored(t, n, ModeSingle, defaultAccount)
		if !state.Live || scope.held() != (singleAccount{account: defaultAccount, inner: backend.EveryAccount{}}) {
			t.Fatalf("live %v, scope %#v; want live and the stored single account",
				state.Live, scope.held())
		}
	})
	t.Run("setup complete", func(t *testing.T) {
		n := newTestNode(t)
		scope, err := Load(context.Background(), n)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cp := newTestControlPlane(t, n, scope)
		gate := &setupGate{complete: true}
		state, err := ApplyDuringSetup(ctx, cp, scope, gate, Request{Mode: ModeSingle})
		assertState(t, state, err, ModeSingle, defaultAccount, "", true)
		assertStored(t, n, ModeSingle, defaultAccount)
		if gate.runs != 0 || scope.held() != (backend.EveryAccount{}) || state.Live {
			t.Fatalf("gate ran %d steps, scope %#v, live %v; want none, every account kept, not live",
				gate.runs, scope.held(), state.Live)
		}
	})
}

// errReadBack is the failure of failingReadBack.
var errReadBack = errors.New("read back failed")

// failingReadBack is a control plane whose setting reads fail once a setting
// is written through it.
type failingReadBack struct {
	backend.ControlPlane
	written bool
}

func (c *failingReadBack) SetSetting(ctx context.Context, key, value string) error {
	if err := c.ControlPlane.SetSetting(ctx, key, value); err != nil {
		return err
	}
	c.written = true
	return nil
}

func (c *failingReadBack) Setting(ctx context.Context, key string) (string, bool, error) {
	if c.written {
		return "", false, errReadBack
	}
	return c.ControlPlane.Setting(ctx, key)
}

// TestGetRouteReportsLive reads GET /account-mode: a choice takes effect at
// once only while setup is open, in a composition whose scope switches.
func TestGetRouteReportsLive(t *testing.T) {
	n := newTestNode(t)
	scope, err := Load(context.Background(), n)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cp := newTestControlPlane(t, n, scope)
	for _, tc := range []struct {
		name  string
		scope *Scope
		gate  *setupGate
		want  bool
	}{
		{"in setup", scope, &setupGate{}, true},
		{"setup complete", scope, &setupGate{complete: true}, false},
		{"scope of its own", nil, &setupGate{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := Routes(cp, tc.scope, tc.gate, false)[0]
			req := httptest.NewRequestWithContext(clientContext(), http.MethodGet,
				"/account-mode", nil)
			rec := httptest.NewRecorder()
			get.Handler.ServeHTTP(rec, req)
			want := fmt.Sprintf(`{"mode":null,"account":"",`+
				`"features":{"accounts":true,"account":"","accountPnlReset":false},"restartRequired":false,`+
				`"live":%v}`, tc.want)
			if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
				t.Fatalf("GET /account-mode = %d %s, want 200 %s", rec.Code, got, want)
			}
		})
	}
}

// TestSetRouteWithoutScope stores a choice through PUT /account-mode of a
// composition that runs a scope of its own: even in setup the choice waits
// for the next start.
func TestSetRouteWithoutScope(t *testing.T) {
	n := newTestNode(t)
	cp := newTestControlPlane(t, n, backend.EveryAccount{})
	gate := &setupGate{}
	put := Routes(cp, nil, gate, false)[1]
	req := httptest.NewRequestWithContext(clientContext(), http.MethodPut,
		"/account-mode", strings.NewReader(`{"mode":"single"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	put.Handler.ServeHTTP(rec, req)
	want := `{"mode":"single","account":"default",` +
		`"features":{"accounts":true,"account":"","accountPnlReset":false},"restartRequired":true,"live":false}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Fatalf("PUT /account-mode = %d %s, want 200 %s", rec.Code, got, want)
	}
	if gate.runs != 0 {
		t.Fatalf("gate ran %d steps, want none", gate.runs)
	}
}

// setupGate is a SetupGate whose setup is complete once complete is set; runs
// counts the steps it ran.
type setupGate struct {
	complete bool
	runs     int
}

func (g *setupGate) WhileInSetup(fn func() error) error {
	if g.complete {
		return domain.ErrSetupComplete
	}
	g.runs++
	return fn()
}

func TestRoutes(t *testing.T) {
	want := []struct{ id, method, pattern string }{
		{"account-mode.get", http.MethodGet, "/account-mode"},
		{"account-mode.put", http.MethodPut, "/account-mode"},
	}
	routes := Routes(nil, nil, nil, false)
	if len(routes) != len(want) {
		t.Fatalf("routes = %d, want %d", len(routes), len(want))
	}
	for i, route := range routes {
		if route.ID != want[i].id || route.Method != want[i].method ||
			route.Pattern != want[i].pattern || route.Handler == nil {
			t.Errorf("route %d = (%q, %q, %q), want (%q, %q, %q) with a handler",
				i, route.ID, route.Method, route.Pattern,
				want[i].id, want[i].method, want[i].pattern)
		}
	}
}

func TestApplySingleWhileRunningMulti(t *testing.T) {
	ctx := clientContext()
	t.Run("named account", func(t *testing.T) {
		n := newTestNode(t)
		createAccounts(t, n, desk, other)
		cp := newTestControlPlane(t, n, backend.EveryAccount{})
		state, err := Apply(ctx, cp, Request{Mode: ModeSingle, Account: "other"})
		assertState(t, state, err, ModeSingle, other, "", true)
		assertStored(t, n, ModeSingle, other)
	})
	t.Run("the one account", func(t *testing.T) {
		n := newTestNode(t)
		createAccounts(t, n, desk)
		cp := newTestControlPlane(t, n, backend.EveryAccount{})
		state, err := Apply(ctx, cp, Request{Mode: ModeSingle})
		assertState(t, state, err, ModeSingle, desk, "", true)
		assertStored(t, n, ModeSingle, desk)
	})
	t.Run("no account", func(t *testing.T) {
		n := newTestNode(t)
		cp := newTestControlPlane(t, n, backend.EveryAccount{})
		state, err := Apply(ctx, cp, Request{Mode: ModeSingle})
		assertState(t, state, err, ModeSingle, defaultAccount, "", true)
		assertStored(t, n, ModeSingle, defaultAccount)
		rows := auditRows(t, n, domain.AuditActionCreateAccount)
		if len(rows) != 1 || rows[0].Account != defaultAccount ||
			rows[0].Source != clientCaller.Source || rows[0].Actor != clientCaller.Principal {
			t.Fatalf("create_account audit rows = %+v, want one for default by the client", rows)
		}
	})
}

func TestApplyRefusals(t *testing.T) {
	ctx := clientContext()
	for _, tc := range []struct {
		name     string
		accounts []domain.AccountID
		// running is the default account of a process that runs
		// single-account mode; empty for multi-account mode.
		running domain.AccountID
		req     Request
		check   func(error) bool
	}{
		{
			"unknown mode", nil, "", Request{Mode: "solo"},
			validationAt("/mode", "enum"),
		},
		{
			"no mode", nil, "", Request{},
			validationAt("/mode", "required"),
		},
		{
			"multi with an account", []domain.AccountID{desk}, "",
			Request{Mode: ModeMulti, Account: "desk"},
			validationAt("/account", "unsupported_value"),
		},
		{
			"single with a missing account", []domain.AccountID{desk}, "",
			Request{Mode: ModeSingle, Account: "other"},
			func(err error) bool {
				var missing domain.AccountMissingError
				return errors.As(err, &missing) && missing.Account == other
			},
		},
		{
			"single among several accounts", []domain.AccountID{desk, other}, "",
			Request{Mode: ModeSingle},
			validationAt("/account", "required"),
		},
		{
			"single with another account while running single",
			[]domain.AccountID{desk, other}, desk,
			Request{Mode: ModeSingle, Account: "other"},
			func(err error) bool {
				return errors.Is(err, domain.ErrAccountsNotManaged) &&
					strings.Contains(err.Error(), "put multi-account mode into effect first")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newTestNode(t)
			createAccounts(t, n, tc.accounts...)
			var scope backend.AccountScope = backend.EveryAccount{}
			if tc.running != "" {
				storeSettings(t, n, [2]string{SettingKeyMode, "single:" + string(tc.running)})
				scope = singleAccount{account: tc.running, inner: backend.EveryAccount{}}
			}
			before := snapshot(t, n)
			state, err := Apply(ctx, newTestControlPlane(t, n, scope), tc.req)
			if !tc.check(err) {
				t.Fatalf("Apply = %s, %v; want the refusal", describe(state), err)
			}
			if after := snapshot(t, n); after != before {
				t.Fatalf("refused Apply changed the store: %s, was %s", after, before)
			}
		})
	}
}

// TestApplyConcurrentOppositeModes applies opposite modes at once, round after
// round: whichever request lands last, the stored choice must be one the next
// start accepts.
func TestApplyConcurrentOppositeModes(t *testing.T) {
	// perMode requests of each mode race in every round.
	const rounds, perMode = 50, 4
	ctx := clientContext()
	n := newTestNode(t)
	createAccounts(t, n, desk)
	cp := newTestControlPlane(t, n, backend.EveryAccount{})
	for round := range rounds {
		start := make(chan struct{})
		errs := make(chan error, 2*perMode)
		var wg sync.WaitGroup
		for i := range 2 * perMode {
			mode := ModeSingle
			if i%2 == 1 {
				mode = ModeMulti
			}
			wg.Go(func() {
				<-start
				_, err := Apply(ctx, cp, Request{Mode: mode})
				errs <- err
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: Apply: %v", round, err)
			}
		}
		if _, err := Load(context.Background(), n); err != nil {
			t.Fatalf("round %d: stored %s does not load: %v", round, storedChoice(t, n), err)
		}
	}
}

// TestApplyDuringSetupConcurrentOppositeModes races live saves of both modes:
// every answer describes its own switch, never another request's, so none
// reports a restart.
func TestApplyDuringSetupConcurrentOppositeModes(t *testing.T) {
	// perMode requests of each mode race in every round.
	const rounds, perMode = 50, 4
	ctx := clientContext()
	n := newTestNode(t)
	scope, err := Load(context.Background(), n)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cp := newTestControlPlane(t, n, scope)
	gate := &lockingGate{}
	for round := range rounds {
		start := make(chan struct{})
		states := make(chan State, 2*perMode)
		var wg sync.WaitGroup
		for i := range 2 * perMode {
			mode := ModeSingle
			if i%2 == 1 {
				mode = ModeMulti
			}
			wg.Go(func() {
				<-start
				state, err := ApplyDuringSetup(ctx, cp, scope, gate, Request{Mode: mode})
				if err != nil {
					t.Errorf("round %d: ApplyDuringSetup(%s): %v", round, mode, err)
				}
				states <- state
			})
		}
		close(start)
		wg.Wait()
		close(states)
		for state := range states {
			if state.Mode == nil {
				continue
			}
			single := *state.Mode == ModeSingle
			if state.RestartRequired || state.Features.Accounts() == single {
				t.Fatalf("round %d: answer %s describes another request's switch", round, describe(state))
			}
		}
	}
}

// lockingGate is a SetupGate whose setup stays open and which runs one step at
// a time, as access.Service does.
type lockingGate struct {
	mu sync.Mutex
}

func (g *lockingGate) WhileInSetup(fn func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return fn()
}

// TestSingleAccountExportRefusalsPointAtFilters exports every entity with a
// filter single-account mode refuses: the refusal names the filter in the
// export request body, not the list input it reached.
func TestSingleAccountExportRefusalsPointAtFilters(t *testing.T) {
	ctx := clientContext()
	n := newTestNode(t)
	createAccounts(t, n, desk, other)
	cp := newTestControlPlane(t, n, singleAccount{account: desk, inner: backend.EveryAccount{}})
	otherAccount := businesscsv.ExportFilter{Account: other}
	for _, tc := range []struct {
		name    string
		entity  businesscsv.Entity
		filter  businesscsv.ExportFilter
		pointer string
	}{
		{
			"group of accounts", businesscsv.EntityAccounts,
			businesscsv.ExportFilter{GroupCode: "desks", GroupCodeSet: true},
			"/filters/groupCode",
		},
		{"account of accounts", businesscsv.EntityAccounts, otherAccount, "/filters/account"},
		{"account of positions", businesscsv.EntityPositions, otherAccount, "/filters/account"},
		{"account of orders", businesscsv.EntityOrders, otherAccount, "/filters/account"},
		{"account of trades", businesscsv.EntityTrades, otherAccount, "/filters/account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cp.ExportBusinessCSV(ctx, backend.BusinessCSVExportRequest{
				Entity: tc.entity, Delimiter: businesscsv.DelimiterComma, Filter: tc.filter,
			})
			assertSingleModeRefusal(t, "ExportBusinessCSV", err, tc.pointer)
		})
	}
}

// assertSingleModeRefusal checks a single-account-mode refusal: a validation
// error at pointer with the single_account_mode constraint.
func assertSingleModeRefusal(t *testing.T, method string, err error, pointer string) {
	t.Helper()
	if !validationAt(pointer, "single_account_mode")(err) {
		t.Errorf("%s refusal = %v, want single_account_mode at %s", method, err, pointer)
	}
}

// validationAt matches a validation error at pointer with constraint.
func validationAt(pointer, constraint string) func(error) bool {
	return func(err error) bool {
		return errors.Is(err, domain.ErrInvalid) &&
			domain.ValidationPointer(err) == pointer &&
			domain.ValidationConstraint(err) == constraint
	}
}

// assertState checks the State Apply answered: the stored mode and account,
// the running process's default account (empty for every account), and
// whether a restart is required.
func assertState(
	t *testing.T, state State, err error,
	mode string, account, running domain.AccountID, restart bool,
) {
	t.Helper()
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if state.Mode == nil || *state.Mode != mode || state.Account != string(account) ||
		state.Features != (backend.AccountFeatures{Account: running}) ||
		state.RestartRequired != restart {
		t.Fatalf("Apply = %s, want mode %q, account %q, running %q, restart %v",
			describe(state), mode, account, running, restart)
	}
}

// assertStored checks the stored mode setting: the mode, followed by ":" and
// the account when one is given.
func assertStored(t *testing.T, n node.Node, mode string, account domain.AccountID) {
	t.Helper()
	want := mode
	if account != "" {
		want += ":" + string(account)
	}
	if got := storedChoice(t, n); got != fmt.Sprintf("%q", want) {
		t.Fatalf("stored %s, want %q", got, want)
	}
}

// snapshot describes the stored choice and the count of setting writes.
func snapshot(t *testing.T, n node.Node) string {
	t.Helper()
	return fmt.Sprintf("%s, %d setting writes",
		storedChoice(t, n), len(auditRows(t, n, domain.AuditActionSetSetting)))
}

// storedChoice describes the stored mode setting.
func storedChoice(t *testing.T, n node.Node) string {
	t.Helper()
	value, ok, err := n.Setting(context.Background(), SettingKeyMode)
	if err != nil {
		t.Fatalf("Setting(%s): %v", SettingKeyMode, err)
	}
	if !ok {
		return "<absent>"
	}
	return fmt.Sprintf("%q", value)
}

func describe(state State) string {
	mode := "<nil>"
	if state.Mode != nil {
		mode = *state.Mode
	}
	return fmt.Sprintf("{mode %q, account %q, features %+v, restart %v}",
		mode, state.Account, state.Features, state.RestartRequired)
}

func clientContext() context.Context {
	return auth.ContextWithCaller(context.Background(), clientCaller)
}

// newTestNode opens a local node, over the native engine, on a new SQLite
// database.
func newTestNode(t *testing.T) node.Node {
	t.Helper()
	return newRealmTestNode(t, domain.DefaultRealm)
}

func newRealmTestNode(t *testing.T, realm domain.RealmID) node.Node {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.New(filepath.Join(t.TempDir(), "officer.db"), realm)
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	if err := st.BindExecutionPolicyProviders(fwtrading.NewRegistry().SupportsExecutionPolicy); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		t.Fatalf("Migrate: %v", err)
	}
	n, _, err := node.NewLocalNode(
		ctx, realm, st, engine.NewOpenPitEngineBuildFunc(),
		func(err error) { t.Errorf("unexpected fatal shutdown: %v", err) },
		node.WithBalanceSeedCheck(engine.CheckBalanceSeed),
	)
	if err != nil {
		_ = st.Close()
		t.Fatalf("NewLocalNode: %v", err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// An omitted account is resolved before storage. The write's answer carries
// that stored account only when the barrier has an account axis.
func TestSingleAccountLimitWriteAnswersStoredAccount(t *testing.T) {
	for _, tc := range []struct {
		name string
		put  func(context.Context, backend.ControlPlane) (domain.AccountID, error)
		want domain.AccountID
	}{
		{
			"rate account",
			func(ctx context.Context, cp backend.ControlPlane) (domain.AccountID, error) {
				stored, err := cp.PutRateLimit(ctx, domain.LimitRate{
					Mode: domain.RuleModeReject, Scope: domain.ScopeAccount,
					Window: time.Second, MaxOrders: 100,
				}, domain.LimitWriteAdd, "", domain.MissingAssetCreate)
				return stored.Account, err
			},
			desk,
		},
		{
			"rate broker",
			func(ctx context.Context, cp backend.ControlPlane) (domain.AccountID, error) {
				stored, err := cp.PutRateLimit(ctx, domain.LimitRate{
					Mode: domain.RuleModeReject, Scope: domain.ScopeBroker,
					Window: time.Second, MaxOrders: 100,
				}, domain.LimitWriteAdd, "", domain.MissingAssetCreate)
				return stored.Account, err
			},
			"",
		},
		{
			"order size account",
			func(ctx context.Context, cp backend.ControlPlane) (domain.AccountID, error) {
				stored, err := cp.PutOrderSizeLimit(ctx, domain.LimitOrderSize{
					Mode:  domain.RuleModeReject,
					Scope: domain.ScopeAccountUnderlyingAsset,
					Asset: "AAPL", MaxQuantity: "10",
				}, domain.LimitWriteAdd, "", domain.MissingAssetCreate)
				return stored.Account, err
			},
			desk,
		},
		{
			"position account",
			func(ctx context.Context, cp backend.ControlPlane) (domain.AccountID, error) {
				stored, err := cp.PutPositionLimit(ctx, domain.LimitPosition{
					Mode: domain.RuleModeReject, Scope: domain.ScopeAccountAsset,
					Asset: "AAPL", MaxPosition: "10",
				}, domain.LimitWriteAdd, "", domain.MissingAssetCreate)
				return stored.Account, err
			},
			desk,
		},
		{
			"pnl bounds account",
			func(ctx context.Context, cp backend.ControlPlane) (domain.AccountID, error) {
				stored, err := cp.PutSpotFundsPnlBoundsLimit(ctx,
					domain.LimitSpotFundsPnlBounds{
						Mode:     domain.RuleModeReject,
						Axis:     domain.SpotFundsPnlAxisRealized,
						Scope:    domain.ScopeAccount,
						Currency: "USD", LowerBound: "-100",
					}, domain.LimitWriteAdd, "")
				return stored.Account, err
			},
			desk,
		},
		{
			"pnl bounds global",
			func(ctx context.Context, cp backend.ControlPlane) (domain.AccountID, error) {
				stored, err := cp.PutSpotFundsPnlBoundsLimit(ctx,
					domain.LimitSpotFundsPnlBounds{
						Mode:     domain.RuleModeReject,
						Axis:     domain.SpotFundsPnlAxisRealized,
						Scope:    domain.ScopeGlobal,
						Currency: "USD", LowerBound: "-100",
					}, domain.LimitWriteAdd, "")
				return stored.Account, err
			},
			"",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newTestNode(t)
			createAccounts(t, n, desk)
			if _, err := n.SetAccountCurrency(
				clientContext(), node.NewMutationKey(), desk, "USD", clientCaller, domain.MissingAssetCreate,
			); err != nil {
				t.Fatalf("SetAccountCurrency: %v", err)
			}
			cp := newTestControlPlane(t, n, singleAccount{account: desk, inner: backend.EveryAccount{}})
			got, err := tc.put(clientContext(), cp)
			if err != nil {
				t.Fatalf("write with omitted account: %v", err)
			}
			if got != tc.want {
				t.Fatalf("stored barrier account = %q, want %q", got, tc.want)
			}
		})
	}
}

// newTestControlPlane returns the Officer control plane over n running scope.
func newTestControlPlane(
	t *testing.T, n node.Node, scope backend.AccountScope,
) backend.ControlPlane {
	t.Helper()
	cp, err := backend.New(
		n, nil, nil, engine.LockSettlementPrice, backend.WithAccountScope(scope),
	)
	if err != nil {
		t.Fatalf("backend.New: %v", err)
	}
	return cp
}

// createAccounts creates the accounts through the node, as a client.
func createAccounts(t *testing.T, n node.Node, accounts ...domain.AccountID) {
	t.Helper()
	for _, account := range accounts {
		if _, err := n.CreateAccount(
			context.Background(), node.NewMutationKey(), domain.Account{Code: account}, clientCaller, domain.MissingAssetCreate,
		); err != nil {
			t.Fatalf("CreateAccount(%s): %v", account, err)
		}
	}
}

// storeSettings writes the key-value settings in order through the node, as
// the system.
func storeSettings(t *testing.T, n node.Node, settings ...[2]string) {
	t.Helper()
	for _, setting := range settings {
		if err := n.SetSetting(
			context.Background(), node.NewMutationKey(), setting[0], setting[1], auth.SystemCaller(),
		); err != nil {
			t.Fatalf("SetSetting(%s): %v", setting[0], err)
		}
	}
}

// auditRows returns the node's audit rows of action.
func auditRows(t *testing.T, n node.Node, action domain.AuditAction) []domain.AuditRow {
	t.Helper()
	rows, err := n.ListAudit(context.Background(), 1000)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	var matched []domain.AuditRow
	for _, row := range rows {
		if row.Action == action {
			matched = append(matched, row)
		}
	}
	return matched
}
