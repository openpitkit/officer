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

// Package modesetting owns the stored account mode shared with restore.
package modesetting

import (
	"fmt"
	"strings"

	"go.openpit.dev/officer/framework/domain"
)

// Key and the accepted encodings of the stored account mode.
const (
	Key    = "account_mode"
	Single = "single"
	Multi  = "multi"
	Prefix = Single + ":"
)

// Default returns an empty code for multi-account mode.
func Default(value string) (domain.AccountID, error) {
	if value == Multi {
		return "", nil
	}
	code, ok := strings.CutPrefix(value, Prefix)
	if !ok {
		return "", fmt.Errorf("accountmode: setting %s holds unknown mode %q", Key, value)
	}
	if err := domain.ValidateAccountID(domain.AccountID(code)); err != nil {
		return "", fmt.Errorf("accountmode: setting %s does not hold the default account single-account mode needs: %v", Key, err)
	}
	return domain.AccountID(code), nil
}

// ArchivedDefault identifies an unusable single-account configuration.
func ArchivedDefault(code domain.AccountID) error {
	return fmt.Errorf("single-account mode requires account %q to be active: %w", code, domain.ErrConflict)
}
