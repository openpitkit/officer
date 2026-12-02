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

	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/framework/trading"
	appmarketdata "go.openpit.dev/officer/internal/marketdata"
	apptrading "go.openpit.dev/officer/internal/trading"
)

// FirstPartyOptions selects the same provider capabilities and build policy
// as the standalone installation. Bind the returned lookup to the target store
// before applying the options. Creating these registries starts no feeds.
func FirstPartyOptions(scope backup.Scope, mode backup.RestoreMode) (backup.RestoreOptions, domain.ExecutionPolicyProviderLookup, error) {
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
	return backup.RestoreOptions{
		Scope:                     scope,
		Mode:                      mode,
		DisableTradingConnections: !backend.ReleaseBuild(),
		ValidateMarketDataInstance: func(instance domain.MarketDataInstance) error {
			return backend.ValidateMarketDataProvider(market, instance)
		},
		TradingProviderRequiresFeeAccount: func(name string) (bool, error) {
			p, ok := venues.Lookup(name)
			if !ok {
				return false, fmt.Errorf("unknown trading provider: %w", domain.ErrInvalid)
			}
			return p.UnlinkedFees, nil
		},
	}, venues.SupportsExecutionPolicy, nil
}
