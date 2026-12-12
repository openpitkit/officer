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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsDatabaseAccess(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "private.db")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	initial, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	defaultOwner, _, err := initial.Owner()
	if err != nil || defaultOwner == nil {
		t.Fatalf("default owner: %v", err)
	}
	if err := ensurePrivateDatabaseFile(path); err != nil {
		t.Fatal(err)
	}
	files := DatabaseFiles(path)
	for _, file := range files[1:] {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("sidecar created on open: %s (%v)", file, err)
		}
		if err := os.WriteFile(file, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := ensurePrivateDatabaseFile(path); err != nil {
			t.Fatal(err)
		}
		for i, name := range files {
			sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %s", filepath.Base(name), sd.String())
			owner, _, err := sd.Owner()
			if err != nil {
				t.Fatal(err)
			}
			if owner == nil || (!user.User.Sid.Equals(owner) && !defaultOwner.Equals(owner)) {
				t.Fatalf("unexpected owner of %s: %s", name, sd.String())
			}
			want, err := windows.SecurityDescriptorFromString("O:" + owner.String() + "D:P(A;;FA;;;" + user.User.Sid.String() + ")")
			if err != nil {
				t.Fatal(err)
			}
			// SetSecurityInfo can add the AI flag. It grants no access.
			if got := strings.Replace(sd.String(), "D:PAI(", "D:P(", 1); got != want.String() || got == "" {
				t.Fatalf("expected only owner access: %s", sd.String())
			}
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if i != 0 && string(data) != "existing" {
				t.Fatal("sidecar contents changed")
			}
			f, err := os.OpenFile(name, os.O_RDWR, 0)
			if err != nil {
				t.Fatalf("owner cannot reopen %s for writing: %v", name, err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestWindowsDatabaseRefusesHardLinkedJournal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "private.db")
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, path+"-wal"); err != nil {
		t.Fatal(err)
	}
	if err := ensurePrivateDatabaseFile(path); !errors.Is(err, errFileHardLinked) ||
		!strings.Contains(err.Error(), "private.db-wal") {
		t.Fatalf("hard-linked sidecar: %v, want the refusal naming it", err)
	}
}
