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

package domain

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// New passwords are measured in Unicode code points.
const (
	MinPasswordRunes = 12
	MaxPasswordRunes = 256
)

// PasswordHasWhitespace is the character restriction shared by sign-in,
// current-password checks and the new-password policy.
func PasswordHasWhitespace(password string) bool {
	return strings.IndexFunc(password, unicode.IsSpace) >= 0
}

// ValidateNewPassword applies to creation and replacement only. Hosts with
// named users supply the login and email as identities. The standalone
// panel has a single password and no username.
func ValidateNewPassword(password string, identities ...string) error {
	length := utf8.RuneCountInString(password)
	if length < MinPasswordRunes {
		return NewValidationError("/password", "min_length",
			fmt.Sprintf("password must be at least %d characters", MinPasswordRunes))
	}
	if length > MaxPasswordRunes {
		return NewValidationError("/password", "max_length",
			fmt.Sprintf("password must be at most %d characters", MaxPasswordRunes))
	}
	if PasswordHasWhitespace(password) {
		return NewValidationError("/password", "whitespace", "password must not contain whitespace")
	}
	var letter, digit bool
	for _, r := range password {
		letter = letter || unicode.IsLetter(r)
		digit = digit || unicode.IsDigit(r)
	}
	lower := strings.ToLower(password)
	if simplePassword(lower) {
		return NewValidationError("/password", "sequence", "password must not be a repetition or a simple sequence")
	}
	if !letter {
		return NewValidationError("/password", "letter", "password needs a letter")
	}
	if !digit {
		return NewValidationError("/password", "digit", "password needs a digit")
	}
	for _, id := range identities {
		if id != "" && strings.Contains(lower, strings.ToLower(id)) {
			return NewValidationError("/password", "identity", "password must not contain the login or email")
		}
	}
	return nil
}

// Test the whole value. Runs inside an otherwise unrelated password are fine.
func simplePassword(lower string) bool {
	chars := []rune(lower)
	same, ascending, descending := true, true, true
	for i, current := range chars[1:] {
		previous := chars[i]
		same = same && previous == current
		ascending = ascending && nextPasswordRune(previous, current)
		descending = descending && nextPasswordRune(current, previous)
	}
	return same || ascending || descending
}

func nextPasswordRune(previous, current rune) bool {
	return current == previous+1 ||
		previous == '9' && (current == '0' || current == 'a') ||
		previous == 'z' && (current == 'a' || current == '0')
}
