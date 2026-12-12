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

package backuprestore

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"go.openpit.dev/officer/framework/backup"
	"go.openpit.dev/officer/framework/domain"
)

func TestFirstPartyOptionsBuildPolicy(t *testing.T) {
	for _, nonRelease := range []bool{false, true} {
		for _, disable := range []bool{false, true} {
			t.Run(fmt.Sprintf("nonRelease=%t/disable=%t", nonRelease, disable), func(t *testing.T) {
				base := backup.RestoreOptions{
					Scope: backup.Scope{All: true}, Mode: backup.RestoreModeOverwrite,
					DisableTradingConnections: disable,
				}
				opts, lookup, err := FirstPartyOptions(base, nonRelease)
				if err != nil {
					t.Fatal(err)
				}
				if want := nonRelease || disable; opts.DisableTradingConnections != want {
					t.Fatalf("DisableTradingConnections = %t, want %t", opts.DisableTradingConnections, want)
				}
				if !reflect.DeepEqual(opts.Scope, base.Scope) || opts.Mode != base.Mode {
					t.Fatal("scope or mode changed")
				}
				if lookup == nil || opts.ValidateMarketDataInstance == nil || opts.TradingProviderRequiresFeeAccount == nil {
					t.Fatal("provider capabilities missing")
				}
				if _, err := opts.TradingProviderRequiresFeeAccount("unknown"); !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("unknown trading provider = %v, want ErrInvalid", err)
				}
				if err := opts.ValidateMarketDataInstance(domain.MarketDataInstance{Provider: "unknown"}); !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("unknown market-data provider = %v, want ErrInvalid", err)
				}
			})
		}
	}
}
