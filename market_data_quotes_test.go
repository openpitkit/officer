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
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"go.openpit.dev/officer/framework/backend"
	"go.openpit.dev/officer/framework/domain"
	"go.openpit.dev/officer/framework/marketdata"
	frameworkmcp "go.openpit.dev/officer/framework/mcp"
	"go.openpit.dev/officer/mcptools"
)

func TestMarketDataQuotes(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name                      string
		source, instrument, other bool
		age                       time.Duration
		quote                     bool
		mark                      string
		wantStatus                string
	}{
		{"fresh", true, true, false, time.Second, true, "2", "fresh"},
		{"stale", true, true, false, marketdata.FreshnessTTL, true, "2", "stale"},
		{"disabled instrument with cached quote", true, false, false, time.Second, true, "2", "disabled"},
		{"disabled source with cached quote", false, true, true, time.Second, true, "2", "disabled"},
		{"no quote", true, true, false, 0, false, "", "no_quote"},
		{"withdrawn", true, true, false, time.Second, true, "", "no_quote"},
		{"old withdrawal", true, true, false, marketdata.FreshnessTTL, true, "", "no_quote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := backend.MarketDataInstrumentStatus{Instrument: domain.MarketDataInstrument{BaseAsset: "BASE", QuoteAsset: "CASH", Enabled: tc.instrument}}
			if tc.quote {
				i.Quote = &domain.MarketDataQuote{Mark: tc.mark, AsOf: now.Add(-tc.age), ReceivedAt: now}
				if tc.mark != "" {
					i.InverseQuote = &domain.MarketDataQuote{Mark: "0.5", AsOf: i.Quote.AsOf, ReceivedAt: now}
				}
				i.SyntheticInverse = true
			}
			s := backend.MarketDataStatus{Instances: []backend.MarketDataInstanceStatus{{Instance: domain.MarketDataInstance{Enabled: tc.source, Provider: domain.MarketDataProviderBYO, Credentials: "private-fixture"}, Instruments: []backend.MarketDataInstrumentStatus{i}}, {Instance: domain.MarketDataInstance{Enabled: tc.other}}}}
			out, err := marketDataQuotes(s, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			row := out.Quotes[0]
			if row.Status != tc.wantStatus || !row.Manual || row.Derived {
				t.Fatalf("quote = %+v", row)
			}
			if tc.wantStatus == "fresh" || tc.wantStatus == "stale" {
				if row.Mark != "2" || row.Bid != "" || row.Ask != "" || row.AsOf != i.Quote.AsOf.Format(time.RFC3339Nano) || row.ReceivedAt != now.Format(time.RFC3339Nano) || row.AgeMs == nil || *row.AgeMs != tc.age.Milliseconds() {
					t.Fatalf("priced quote = %+v", row)
				}
				inverse, err := marketDataQuotes(s, &quotePair{"CASH", "BASE"}, now)
				if err != nil || len(inverse.Quotes) != 1 || !inverse.Quotes[0].Derived || inverse.Quotes[0].Mark != "0.5" {
					t.Fatalf("inverse = %+v, %v", inverse, err)
				}
			} else if row.Mark != "" || row.Bid != "" || row.Ask != "" || row.AsOf != "" || row.AgeMs != nil || row.ReceivedAt != "" {
				t.Fatalf("unpriced quote = %+v", row)
			}
			wire, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(strings.ToLower(string(wire)), "credential") || strings.Contains(string(wire), "private-fixture") {
				t.Fatal("credentials in quote response")
			}
			_, err = marketDataQuotes(s, &quotePair{"OTHER", "CASH"}, now)
			if !errors.Is(err, domain.ErrNotFound) || !strings.Contains(err.Error(), "OTHER/CASH") {
				t.Fatal(err)
			}
		})
	}
	if _, err := marketDataQuotes(backend.MarketDataStatus{}, nil, now); !errors.Is(err, domain.ErrMarketDataNotConfigured) {
		t.Fatal(err)
	}
}

func TestMarketDataQuotesRequireStandaloneRegistration(t *testing.T) {
	reg := frameworkmcp.NewToolRegistry()
	mcptools.RegisterTools(reg, nil)
	for _, tool := range reg.Descriptors() {
		if tool.Name == "list_market_data_quotes" {
			t.Fatal("quotes registered outside standalone composition")
		}
	}
}
