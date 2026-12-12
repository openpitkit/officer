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

// Package sqlrestore applies portable Officer archives to a realm's relational schema.
package sqlrestore

import (
	"context"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/internal/store/relational"
)

// Tx executes statements on one open transaction bound to the target realm.
type Tx = relational.Tx

// Connector supplies dictionary, credential, provider and audit services.
// AppendAudit is required even when no account changes status.
type Connector = relational.Connector

// Apply validates the target and restores its selected sections. The caller
// commits on success and rolls back on error.
//
// Apply requires opts.CheckBalanceSeed (backup.BalanceSeedCheck) when it
// writes balances or changes account status. The check runs synchronously
// inside tx, which holds SQLite's single connection. The check must use
// only its arguments and must never call the store or a running engine.
// SDK refusal is a validation error. A missing or failed check is internal.
// A direct online restore that changes active short-sale proceeds, or clears
// the average price or P&L halt of an open position and leaves neither, also
// requires the check for every remaining active balance, even untouched
// ones. Status changes require the check even for an empty set.
func Apply(ctx context.Context, tx Tx, plan backup.RestorePlan, opts backup.RestoreOptions, connector Connector) (backup.RestoreSummary, error) {
	return relational.Apply(ctx, tx, plan, opts, connector)
}
