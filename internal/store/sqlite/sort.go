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
	"fmt"
	fwstore "go.openpit.dev/officer/framework/store"
)

// Only an omitted key selects the natural order. The public list owns the
// accepted keys. SQLite supplies a SQL expression for each one.
func sortColumnFor(spec fwstore.SortSpec, keys map[string]struct{}, expressions map[string]string, natural string) (string, error) {
	if spec.Empty() {
		return natural, nil
	}
	if err := spec.Validate(keys); err != nil {
		return "", err
	}
	column := expressions[spec.Column]
	if column == "" {
		return "", fmt.Errorf("no SQLite expression for sort key %q", spec.Column)
	}
	return column, nil
}
