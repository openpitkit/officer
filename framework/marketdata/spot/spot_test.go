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

package spot_test

import (
	"context"
	"errors"
	"testing"

	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata/spot"
)

func TestSpotProviders(t *testing.T) {
	for name, feed := range map[string]spot.Feed{domain.MarketDataProviderBinance: spot.Binance(), domain.MarketDataProviderKraken: spot.Kraken()} {
		t.Run(name, func(t *testing.T) {
			if feed.Provider.Type != name {
				t.Fatalf("got %q", feed.Provider.Type)
			}
			c, err := feed.Provider.Build(domain.MarketDataInstance{Provider: name})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := feed.Catalogue(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("catalogue cancellation: %v", err)
			}
		})
	}
}
