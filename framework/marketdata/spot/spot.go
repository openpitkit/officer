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

// Package spot lets a host select individual public spot connectors without
// registering the standalone application or the other provider kinds.
package spot

import (
	"context"

	"go.openpit.dev/officer/framework/marketdata"
	venue "go.openpit.dev/officer/internal/marketdata"
)

// Feed pairs a provider with its full, unranked catalogue.
// The caller supplies the request deadline.
type Feed struct {
	Provider  marketdata.Provider
	Catalogue func(context.Context) ([]marketdata.SymbolMatch, error)
}

// Binance returns the Binance Spot connector and its exchange catalogue.
func Binance() Feed {
	return Feed{Provider: venue.BinanceProvider(), Catalogue: venue.BinanceCatalogue}
}

// Kraken returns the Kraken Spot connector and its exchange catalogue.
func Kraken() Feed {
	return Feed{Provider: venue.KrakenProvider(), Catalogue: venue.KrakenCatalogue}
}
