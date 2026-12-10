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

// ruleid: cascade-parent
const escaped = "REPLACE INTO \"balance\" VALUES (?)"

// ruleid: cascade-parent
const escapedSpace = "REPLACE INTO\tbalance VALUES (?)"

// ruleid: cascade-parent
const escapedQualified = "REPLACE\rINTO main\n.\tbalance VALUES (?)"

const (
	// ruleid: cascade-parent
	qualified = "REPLACE INTO main.balance VALUES (?)"
	// ruleid: cascade-parent
	badInsert = "INSERT OR REPLACE INTO balance VALUES (?)"
	// ruleid: cascade-parent
	badReplace = "replace into asset VALUES (?)"
	// ok: cascade-parent
	update = "INSERT INTO balance VALUES (?) ON CONFLICT DO UPDATE SET available = ?"
	// ok: cascade-parent
	child = "INSERT OR REPLACE INTO balance_short_proceeds VALUES (?)"
)
