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

package marketdata

import (
	"context"
	"strings"

	"go.openpit.dev/officer/framework/marketdata"
)

// BinanceCatalogue returns the complete pair catalogue without search ranking.
func BinanceCatalogue(ctx context.Context) ([]marketdata.SymbolMatch, error) {
	symbols, err := fetchBinanceSymbols(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]marketdata.SymbolMatch, 0, len(symbols))
	for symbol, assets := range symbols {
		if assets.base != "" && assets.quote != "" {
			result = append(result, marketdata.SymbolMatch{Symbol: symbol, BaseAsset: assets.base, QuoteAsset: assets.quote, SecType: "SPOT"})
		}
	}
	return result, nil
}

// KrakenCatalogue reads canonical, slash-separated WebSocket symbols.
func KrakenCatalogue(ctx context.Context) ([]marketdata.SymbolMatch, error) {
	symbols, err := fetchKrakenSymbols(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]marketdata.SymbolMatch, 0, len(symbols))
	for symbol := range symbols {
		base, quote, ok := strings.Cut(symbol, "/")
		if ok && base != "" && quote != "" {
			result = append(result, marketdata.SymbolMatch{Symbol: symbol, BaseAsset: base, QuoteAsset: quote, SecType: "SPOT"})
		}
	}
	return result, nil
}
