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

package domain_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"go.openpit.dev/officer/framework/domain"
)

func TestNewPassword(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/passwords.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Password   string
		Identities []string
		Constraint string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		err := domain.ValidateNewPassword(tc.Password, tc.Identities...)
		if tc.Constraint == "" {
			if err != nil {
				t.Errorf("%q: %v", tc.Password, err)
			}
		} else if domain.ValidationConstraint(err) != tc.Constraint || domain.ValidationPointer(err) != "/password" {
			t.Errorf("%q: got %v, want %s at /password", tc.Password, err, tc.Constraint)
		}
	}
}

func TestPasswordLengthMessages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ password, message string }{
		{"short", "password must be at least 12 characters"},
		{strings.Repeat("x", 257), "password must be at most 256 characters"},
	} {
		if err := domain.ValidateNewPassword(tc.password); err == nil || err.Error() != tc.message {
			t.Errorf("got %v, want %q", err, tc.message)
		}
	}
}
