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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"go.openpit.dev/officer/framework/marketdata"
	"go.openpit.dev/officer/internal/binance"
	"go.openpit.dev/officer/internal/vendorhttp"
)

var (
	errEmptyCatalogue   = errors.New("empty spot catalogue")
	errMalformedListing = errors.New("malformed spot listing")
)

type krakenStatus int

func (s krakenStatus) Error() string {
	return fmt.Sprintf("kraken AssetPairs: unexpected status %d", s)
}

type krakenRefusal string

func (e krakenRefusal) Error() string { return "kraken AssetPairs: " + string(e) }

// SpotErrorClass describes a failure without exposing provider text.
func SpotErrorClass(err error) string {
	var upgrade *vendorhttp.StreamRefusal
	var b binance.ExchangeInfoStatus
	var k krakenStatus
	var refusal krakenRefusal
	var syntax *json.SyntaxError
	var shape *json.UnmarshalTypeError
	var network net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "timeout"
	case errors.As(err, &upgrade):
		if upgrade.Status == http.StatusTooManyRequests || upgrade.Status == http.StatusTeapot {
			return "rate_limited"
		}
		return "http_status"
	case errors.As(err, &b), errors.As(err, &k):
		if b == http.StatusTooManyRequests || b == http.StatusTeapot || k == http.StatusTooManyRequests {
			return "rate_limited"
		}
		return "http_status"
	case errors.As(err, &refusal):
		if strings.Contains(string(refusal), "Rate limit") {
			return "rate_limited"
		}
		return "rejected"
	case errors.Is(err, errEmptyCatalogue):
		return "empty"
	case errors.Is(err, errMalformedListing), errors.As(err, &syntax), errors.As(err, &shape):
		return "decode"
	}
	return "network"
}

func catalogueError(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: incomplete response: %w", errMalformedListing, err)
	}
	return err
}

// BinanceCatalogue lists tradable spot pairs without filtering panel search.
func BinanceCatalogue(ctx context.Context) ([]marketdata.SymbolMatch, error) {
	rows, err := binance.FetchSpotListings(ctx)
	if err != nil {
		return nil, catalogueError(err)
	}
	if len(rows) == 0 {
		return nil, errEmptyCatalogue
	}
	result := make([]marketdata.SymbolMatch, 0, len(rows))
	for _, r := range rows {
		switch {
		case strings.TrimSpace(r.Symbol) == "":
			return nil, fmt.Errorf("%w: missing symbol", errMalformedListing)
		case strings.TrimSpace(r.BaseAsset) == "" || strings.TrimSpace(r.QuoteAsset) == "":
			return nil, fmt.Errorf("%w: missing baseAsset or quoteAsset", errMalformedListing)
		case strings.TrimSpace(r.Status) == "" || r.IsSpotTradingAllowed == nil:
			return nil, fmt.Errorf("%w: missing status or isSpotTradingAllowed", errMalformedListing)
		}
		if r.Status == "TRADING" && *r.IsSpotTradingAllowed {
			result = append(result, marketdata.SymbolMatch{Symbol: strings.ToUpper(r.Symbol), BaseAsset: r.BaseAsset, QuoteAsset: r.QuoteAsset, SecType: "SPOT"})
		}
	}
	return result, nil
}

// KrakenCatalogue lists online pairs in canonical WebSocket spelling.
func KrakenCatalogue(ctx context.Context) ([]marketdata.SymbolMatch, error) {
	pairs, err := fetchKrakenPairs(ctx)
	if err != nil {
		return nil, catalogueError(err)
	}
	if len(pairs.Result) == 0 {
		return nil, errEmptyCatalogue
	}
	result := make([]marketdata.SymbolMatch, 0, len(pairs.Result))
	for key, data := range pairs.Result {
		var row struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(data, &row); err != nil {
			return nil, fmt.Errorf("kraken AssetPairs: decode: %w", err)
		}
		if strings.TrimSpace(row.Status) == "" {
			return nil, fmt.Errorf("%w: missing status", errMalformedListing)
		}
		symbol := canonicalKrakenSymbol(key)
		base, quote, ok := strings.Cut(symbol, "/")
		if !ok || base == "" || quote == "" || strings.Contains(quote, "/") {
			return nil, fmt.Errorf("%w: expected BASE/QUOTE", errMalformedListing)
		}
		if row.Status == "online" {
			result = append(result, marketdata.SymbolMatch{Symbol: symbol, BaseAsset: base, QuoteAsset: quote, SecType: "SPOT"})
		}
	}
	return result, nil
}
