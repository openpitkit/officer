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

// Package backuprestore composes first-party provider validation for an
// operator restoring a portable archive while the realm is offline.
package backuprestore

import (
	"fmt"

	"go.openpit.dev/officer/engine"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/trading"
	appmarketdata "go.openpit.dev/officer/internal/marketdata"
	apptrading "go.openpit.dev/officer/internal/trading"
)

// FirstPartyOptions applies first-party provider capabilities and the caller's
// build policy. Bind the returned lookup to the target store before applying
// the options. Creating these registries starts no feeds.
//
// FirstPartyOptions sets opts.CheckBalanceSeed (backup.BalanceSeedCheck),
// required when a restore writes balances or changes account status.
// A direct online restore that changes active short-sale proceeds, or clears
// the average price or P&L halt of an open position and leaves neither, also
// requires the check for every remaining active balance, even untouched
// ones. Status changes require the check even for an empty set.
// The check runs synchronously inside the restore transaction holding
// SQLite's single connection. For each nonempty set of balances the check
// builds an isolated OpenPit instance using only its arguments, without
// calling the store or a running engine.
// SDK refusal is a validation error. A missing or failed check is internal.
func FirstPartyOptions(opts backup.RestoreOptions, nonRelease bool) (backup.RestoreOptions, domain.ExecutionPolicyProviderLookup, error) {
	market := marketdata.NewRegistry()
	for _, provider := range appmarketdata.FirstPartyProviders() {
		if err := market.Register(provider); err != nil {
			return backup.RestoreOptions{}, nil, err
		}
	}
	venues := trading.NewRegistry()
	for _, provider := range apptrading.FirstPartyProviders() {
		if err := venues.Register(provider); err != nil {
			return backup.RestoreOptions{}, nil, err
		}
	}
	opts.CheckBalanceSeed = engine.CheckBalanceSeed
	return backend.BuildRestoreOptions(opts, nonRelease, market,
		func(name string) (trading.Provider, error) {
			p, ok := venues.Lookup(name)
			if !ok {
				return trading.Provider{}, fmt.Errorf("unknown trading provider: %w", domain.ErrInvalid)
			}
			return p, nil
		}), venues.SupportsExecutionPolicy, nil
}
