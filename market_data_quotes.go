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

package officer

import (
	"context"
	"fmt"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
)

type quotePair struct {
	BaseAsset  string `json:"baseAsset"`
	QuoteAsset string `json:"quoteAsset"`
}
type quotesInput struct {
	Pair *quotePair `json:"pair,omitempty" jsonschema:"Exact base and quote asset codes"`
}
type connectionQuote struct {
	Connection     string    `json:"connection"`
	ExternalSymbol string    `json:"externalSymbol"`
	Pair           quotePair `json:"pair"`
	Status         string    `json:"status"`
	Manual         bool      `json:"manual"`
	Derived        bool      `json:"derived"`
	Mark           string    `json:"mark,omitempty"`
	Bid            string    `json:"bid,omitempty"`
	Ask            string    `json:"ask,omitempty"`
	AsOf           string    `json:"asOf,omitempty"`
	ReceivedAt     string    `json:"receivedAt,omitempty"`
	AgeMs          *int64    `json:"ageMs,omitempty"`
}
type quotesOutput struct {
	Quotes []connectionQuote `json:"quotes"`
}

func registerMarketDataQuotes(reg *frameworkmcp.ToolRegistry, svc *backend.Service) {
	d := frameworkmcp.ToolDescriptor{
		Name:             "list_market_data_quotes",
		Title:            "List market data quotes",
		Description:      "Returns quotes by connection and instrument. Stale quotes retain their source and receipt timestamps. The engine excludes stale quotes from order pricing. For a specific order, check_order reports the settlement price the engine would lock, if any.",
		AgentDescription: "Quotes are listed by connection and instrument. Stale quotes retain their source and receipt timestamps. The engine excludes them from order pricing. The order preview reports the settlement price the engine would lock, if any.",
		Implemented:      true,
		DefaultEnabled:   true,
	}
	registerStandaloneTool(reg, d, func(ctx context.Context, _ *sdkmcp.ServerSession, in quotesInput) (string, quotesOutput, error) {
		if in.Pair != nil {
			for _, asset := range []string{in.Pair.BaseAsset, in.Pair.QuoteAsset} {
				if err := domain.ValidateAsset(asset); err != nil {
					return "", quotesOutput{}, frameworkmcp.ToolError(err)
				}
			}
		}
		snapshot, err := svc.ListMarketData(ctx)
		if err != nil {
			return "", quotesOutput{}, frameworkmcp.ToolError(err)
		}
		out, err := marketDataQuotes(snapshot, in.Pair, time.Now())
		if err != nil {
			return "", quotesOutput{}, frameworkmcp.ToolError(err)
		}
		return "Market data quotes", out, nil
	})
}

func marketDataQuotes(snapshot backend.MarketDataStatus, filter *quotePair, now time.Time) (quotesOutput, error) {
	out := quotesOutput{Quotes: []connectionQuote{}}
	add := func(row connectionQuote, active bool, q *domain.MarketDataQuote) {
		if filter != nil && row.Pair != *filter {
			return
		}
		switch {
		case !active:
			row.Status = "disabled"
		case q == nil || (q.Mark == "" && q.Bid == "" && q.Ask == ""):
			row.Status = "no_quote"
		default:
			row.Status = "fresh"
			if marketdata.QuoteStale(q.AsOf, now) {
				row.Status = "stale"
			}
			row.Mark, row.Bid, row.Ask = q.Mark, q.Bid, q.Ask
			row.AsOf, row.ReceivedAt = q.AsOf.Format(time.RFC3339Nano), q.ReceivedAt.Format(time.RFC3339Nano)
			age := now.Sub(q.AsOf).Milliseconds()
			row.AgeMs = &age
		}
		out.Quotes = append(out.Quotes, row)
	}
	enabled := false
	for _, source := range snapshot.Instances {
		instance := source.Instance
		enabled = enabled || instance.Enabled
		for _, status := range source.Instruments {
			i := status.Instrument
			row := connectionQuote{
				Connection: instance.ExternalID.String(), ExternalSymbol: i.ExternalSymbol,
				Pair: quotePair{i.BaseAsset, i.QuoteAsset}, Manual: instance.Provider == domain.MarketDataProviderBYO,
			}

			active := instance.Enabled && i.Enabled
			add(row, active, status.Quote)
			if status.SyntheticInverse {
				row.Pair = quotePair{i.QuoteAsset, i.BaseAsset}
				row.Derived = true
				add(row, active, status.InverseQuote)
			}
		}
	}
	if !enabled {
		return quotesOutput{}, domain.ErrMarketDataNotConfigured
	}
	if filter != nil && len(out.Quotes) == 0 {
		return quotesOutput{}, fmt.Errorf("pair %s/%s: %w", filter.BaseAsset, filter.QuoteAsset, domain.ErrNotFound)
	}
	return out, nil
}
