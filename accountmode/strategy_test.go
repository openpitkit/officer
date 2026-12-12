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

package accountmode_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"go.openpit.dev/officer/accountmode"
	"go.openpit.dev/officer/framework/auth"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
)

const desk domain.AccountID = "desk"

var client = domain.Caller{Source: domain.SourceAPI, Principal: domain.PrincipalOperator}

type scopeCall struct {
	method    string
	caller    domain.Caller
	requested string
}

type recordingScope struct {
	calls      []scopeCall
	features   backend.AccountFeatures
	account    domain.AccountID
	accountErr error
	policy     domain.MissingAccountPolicy
	policyErr  error
	list       domain.AccountRestriction
	listErr    error
	visibleErr error
	groupErr   error
	manageErr  error
}

func (s *recordingScope) Features() backend.AccountFeatures {
	s.calls = append(s.calls, scopeCall{method: "Features"})
	return s.features
}

func (s *recordingScope) Account(caller domain.Caller, requested domain.AccountID) (domain.AccountID, error) {
	s.calls = append(s.calls, scopeCall{"Account", caller, string(requested)})
	return s.account, s.accountErr
}

func (s *recordingScope) MissingAccount(caller domain.Caller, requested domain.MissingAccountPolicy) (domain.MissingAccountPolicy, error) {
	s.calls = append(s.calls, scopeCall{"MissingAccount", caller, string(requested)})
	return s.policy, s.policyErr
}

func (s *recordingScope) List(caller domain.Caller, requested domain.AccountID) (domain.AccountRestriction, error) {
	s.calls = append(s.calls, scopeCall{"List", caller, string(requested)})
	return s.list, s.listErr
}

func (s *recordingScope) Visible(caller domain.Caller, owner domain.AccountID) error {
	s.calls = append(s.calls, scopeCall{"Visible", caller, string(owner)})
	return s.visibleErr
}

func (s *recordingScope) Group(caller domain.Caller, requested string) error {
	s.calls = append(s.calls, scopeCall{"Group", caller, requested})
	return s.groupErr
}

func (s *recordingScope) ManageAccounts(caller domain.Caller) error {
	s.calls = append(s.calls, scopeCall{"ManageAccounts", caller, ""})
	return s.manageErr
}

func singleStrategy(t *testing.T, inner backend.AccountScope) backend.AccountScope {
	t.Helper()
	scope, err := accountmode.NewStrategy(backend.AccountFeatures{Account: desk}, inner)
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func assertScopeCalls(t *testing.T, inner *recordingScope, want ...scopeCall) {
	t.Helper()
	if !slices.Equal(inner.calls, want) {
		t.Fatalf("inner calls = %+v, want %+v", inner.calls, want)
	}
}

func assertModeValidation(t *testing.T, err error, pointer string) {
	t.Helper()
	if !errors.Is(err, domain.ErrInvalid) || domain.ValidationPointer(err) != pointer ||
		domain.ValidationConstraint(err) != "single_account_mode" {
		t.Fatalf("error = %v, want single_account_mode validation at %s", err, pointer)
	}
}

func TestNewStrategy(t *testing.T) {
	inner := &recordingScope{}
	scope, err := accountmode.NewStrategy(backend.AccountFeatures{}, inner)
	if err != nil || scope != inner {
		t.Fatalf("NewStrategy in multi-account mode = (%v, %v), want inner itself", scope, err)
	}

	for _, features := range []backend.AccountFeatures{{}, {Account: desk}} {
		scope, err := accountmode.NewStrategy(features, nil)
		if scope != nil || err == nil || !strings.HasPrefix(err.Error(), "accountmode: ") {
			t.Errorf("NewStrategy(%+v, nil) = (%v, %v), want an accountmode error", features, scope, err)
		}
	}
}

func TestSingleStrategyList(t *testing.T) {
	selection := &domain.AccountSelection{
		Accounts:      []domain.EngineAccountID{1},
		AccountGroups: []domain.EngineGroupID{2},
	}
	for _, tc := range []struct {
		name        string
		requested   domain.AccountID
		restriction domain.AccountRestriction
		unowned     bool
		disjoint    bool
	}{
		{name: "unrestricted", unowned: true},
		{
			name:        "selection",
			requested:   desk,
			restriction: domain.AccountRestriction{Selection: selection},
		},
		{
			name:        "selection with unowned",
			restriction: domain.AccountRestriction{Selection: selection, IncludeUnowned: true},
			unowned:     true,
		},
		{
			name:        "default with unowned",
			restriction: domain.AccountRestriction{Account: desk, IncludeUnowned: true},
			unowned:     true,
		},
		{
			name:        "disjoint",
			restriction: domain.AccountRestriction{Account: "other", Selection: selection},
			disjoint:    true,
		},
		{
			name:        "disjoint with unowned",
			restriction: domain.AccountRestriction{Account: "other", IncludeUnowned: true},
			unowned:     true,
			disjoint:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &recordingScope{list: tc.restriction}
			got, err := singleStrategy(t, inner).List(client, tc.requested)
			assertScopeCalls(t, inner, scopeCall{"List", client, string(tc.requested)})
			if err != nil || got.Account != desk {
				t.Fatalf("List = (%+v, %v), want account %q", got, err, desk)
			}
			if got.IncludeUnowned != tc.unowned {
				t.Errorf("IncludeUnowned = %t, want %t", got.IncludeUnowned, tc.unowned)
			}
			if tc.disjoint {
				if got.Selection == nil || len(got.Selection.Accounts) != 0 ||
					len(got.Selection.AccountGroups) != 0 {
					t.Errorf("selection = %+v, want a non-nil empty selection", got.Selection)
				}
			} else if got.Selection != tc.restriction.Selection {
				// The backend owns cloning, so the strategy keeps the pointer.
				t.Errorf("selection = %p, want the inner pointer %p", got.Selection, tc.restriction.Selection)
			}
		})
	}

	refused := errors.New("list refused")
	inner := &recordingScope{listErr: refused}
	scope := singleStrategy(t, inner)
	_, err := scope.List(client, "other")
	assertModeValidation(t, err, "/account")
	assertScopeCalls(t, inner)
	if _, err := scope.List(client, desk); err != refused {
		t.Errorf("List error = %v, want %v", err, refused)
	}
	assertScopeCalls(t, inner, scopeCall{"List", client, "desk"})
}

func TestSingleStrategyAccount(t *testing.T) {
	inner := &recordingScope{account: desk}
	scope := singleStrategy(t, inner)
	for _, requested := range []domain.AccountID{"", desk} {
		got, err := scope.Account(client, requested)
		if got != desk || err != nil {
			t.Errorf("Account(%q) = (%q, %v), want (%q, nil)", requested, got, err, desk)
		}
	}
	_, err := scope.Account(client, "other")
	assertModeValidation(t, err, "/account")
	assertScopeCalls(t, inner, scopeCall{"Account", client, "desk"}, scopeCall{"Account", client, "desk"})

	refused := errors.New("account refused")
	inner.accountErr = refused
	if _, err := scope.Account(client, ""); err != refused {
		t.Errorf("Account error = %v, want %v", err, refused)
	}
	inner.accountErr = nil
	inner.account = "hidden-desk"
	got, err := scope.Account(client, "")
	if got != "" || err == nil || !strings.HasPrefix(err.Error(), "accountmode: ") ||
		strings.Contains(err.Error(), "hidden-desk") {
		t.Errorf("Account = (%q, %v), want an accountmode error without the inner account code", got, err)
	}
}

func TestSingleStrategyMissingAccount(t *testing.T) {
	inner := &recordingScope{}
	scope := singleStrategy(t, inner)
	for _, tc := range []struct {
		requested domain.MissingAccountPolicy
		want      domain.MissingAccountPolicy
	}{
		{"", domain.MissingAccountReject},
		{domain.MissingAccountCreate, domain.MissingAccountCreate},
	} {
		inner.policy = tc.want
		got, err := scope.MissingAccount(client, tc.requested)
		if got != tc.want || err != nil {
			t.Errorf("MissingAccount(%q) = (%q, %v), want (%q, nil)", tc.requested, got, err, tc.want)
		}
	}
	assertScopeCalls(t, inner, scopeCall{"MissingAccount", client, "reject"}, scopeCall{"MissingAccount", client, "create"})

	refused := errors.New("missing-account policy refused")
	inner.policyErr = refused
	if _, err := scope.MissingAccount(client, ""); err != refused {
		t.Errorf("MissingAccount error = %v, want %v", err, refused)
	}

	t.Run("policy rewrite", func(t *testing.T) {
		inner := &recordingScope{policy: domain.MissingAccountCreate}
		got, err := singleStrategy(t, inner).MissingAccount(client, "")
		assertScopeCalls(t, inner, scopeCall{"MissingAccount", client, "reject"})
		if got != "" || err == nil || !strings.HasPrefix(err.Error(), "accountmode: ") {
			t.Errorf("MissingAccount = (%q, %v), want an accountmode error for rewriting reject", got, err)
		}
	})
}

func TestSingleStrategyVisible(t *testing.T) {
	refused := errors.New("visibility refused")
	inner := &recordingScope{visibleErr: refused}
	scope := singleStrategy(t, inner)
	for _, owner := range []domain.AccountID{"", desk} {
		if err := scope.Visible(client, owner); err != refused {
			t.Errorf("Visible(%q) error = %v, want %v", owner, err, refused)
		}
	}
	err := scope.Visible(client, "other")
	if err != domain.ErrNotFound || strings.Contains(err.Error(), "other") {
		t.Errorf("Visible error = %v, want ErrNotFound without the other account code", err)
	}
	assertScopeCalls(t, inner, scopeCall{"Visible", client, ""}, scopeCall{"Visible", client, "desk"})
}

func TestSingleStrategyGroupAndManageAccounts(t *testing.T) {
	refused := errors.New("group refused")
	inner := &recordingScope{groupErr: refused}
	scope := singleStrategy(t, inner)
	if err := scope.Group(client, ""); err != refused {
		t.Errorf("Group error = %v, want %v", err, refused)
	}
	assertModeValidation(t, scope.Group(client, "group"), "/accountGroup")
	if err := scope.ManageAccounts(client); !errors.Is(err, domain.ErrAccountsNotManaged) {
		t.Errorf("ManageAccounts error = %v, want ErrAccountsNotManaged", err)
	}
	assertScopeCalls(t, inner, scopeCall{"Group", client, ""})
}

func TestSingleStrategySystemCaller(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "allowed"},
		{name: "refused", err: errors.New("system caller refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := auth.SystemCaller()
			inner := &recordingScope{
				features:   backend.AccountFeatures{Account: "other"},
				account:    "system-account",
				accountErr: tc.err,
				policy:     domain.MissingAccountCreate,
				policyErr:  tc.err,
				list:       domain.AccountRestriction{Account: "system-account"},
				listErr:    tc.err,
				visibleErr: tc.err,
				groupErr:   tc.err,
				manageErr:  tc.err,
			}
			scope := singleStrategy(t, inner)
			if got := scope.Features(); got != (backend.AccountFeatures{Account: desk}) {
				t.Errorf("Features = %+v, want account %q", got, desk)
			}
			if got, err := scope.Account(caller, "other"); got != inner.account || err != tc.err {
				t.Errorf("Account = (%q, %v), want (%q, %v)", got, err, inner.account, tc.err)
			}
			if got, err := scope.MissingAccount(caller, ""); got != inner.policy || err != tc.err {
				t.Errorf("MissingAccount = (%q, %v), want (%q, %v)", got, err, inner.policy, tc.err)
			}
			if got, err := scope.List(caller, "other"); got != inner.list || err != tc.err {
				t.Errorf("List = (%+v, %v), want (%+v, %v)", got, err, inner.list, tc.err)
			}
			if err := scope.Visible(caller, "other"); err != tc.err {
				t.Errorf("Visible error = %v, want %v", err, tc.err)
			}
			if err := scope.Group(caller, "group"); err != tc.err {
				t.Errorf("Group error = %v, want %v", err, tc.err)
			}
			if err := scope.ManageAccounts(caller); err != tc.err {
				t.Errorf("ManageAccounts error = %v, want %v", err, tc.err)
			}
			assertScopeCalls(t, inner,
				scopeCall{"Account", caller, "other"},
				scopeCall{"MissingAccount", caller, ""},
				scopeCall{"List", caller, "other"},
				scopeCall{"Visible", caller, "other"},
				scopeCall{"Group", caller, "group"},
				scopeCall{"ManageAccounts", caller, ""},
			)
		})
	}
}

func TestSingleStrategyEveryAccount(t *testing.T) {
	scope := singleStrategy(t, backend.EveryAccount{})
	got, err := scope.List(client, "")
	want := domain.AccountRestriction{Account: desk, IncludeUnowned: true}
	if got != want || err != nil {
		t.Errorf("List = (%+v, %v), want (%+v, nil)", got, err, want)
	}
}
