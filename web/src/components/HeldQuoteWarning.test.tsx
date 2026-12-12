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

import { screen } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Balance,
  MarketDataInstrument,
  MarketDataStatus,
  PagedResult,
} from "@/api/types";
import { HeldQuoteWarning } from "@/components/HeldQuoteWarning";
import i18n from "@/i18n";
import { renderWithApi } from "@/test/apiClient";

const fetchBalancesPage = vi.fn<() => Promise<PagedResult<Balance>>>();
const fetchMarketData = vi.fn<() => Promise<MarketDataStatus>>();

function held(asset: string, fields: Partial<Balance> = {}): Balance {
  return {
    shortProceeds: [],
    account: "desk-alpha",
    asset,
    available: "1",
    held: "0",
    incoming: "0",
    averageEntryPrice: "",
    realizedPnl: "",
    realizedPnlHaltReason: "",
    unrealizedPnl: "",
    unrealizedPnlHaltReason: "",
    unrealizedPnlMissingQuotes: [],
    accountCurrency: "USD",
    accountArchived: false,
    updatedAt: "2026-06-24T16:41:52Z",
    ...fields,
  };
}

const quote = {
  asOf: "2026-06-24T16:41:52Z",
  receivedAt: "2026-06-24T16:41:52Z",
  mark: "600",
  bid: "",
  ask: "",
};

function pair(
  baseAsset: string,
  quoteAsset: string,
  received?: MarketDataInstrument["quote"],
): MarketDataInstrument {
  return {
    instanceId: "feed",
    externalSymbol: `${baseAsset}${quoteAsset}`,
    baseAsset,
    quoteAsset,
    manualPrice: "",
    enabled: true,
    syntheticInverse: true,
    stale: false,
    quote: received,
  };
}

function render(
  rows: Balance[],
  instruments: MarketDataInstrument[] = [],
  total = rows.length,
) {
  fetchBalancesPage.mockResolvedValue({ items: rows, total });
  fetchMarketData.mockResolvedValue({
    providers: [],
    instances: [
      {
        id: "feed",
        provider: "byo",
        label: "Feed",
        enabled: true,
        state: "running",
        verifiesSymbols: false,
        searchesSymbols: false,
        instruments,
        diagnostics: [],
      },
    ],
    freshnessSeconds: 5,
    restartRequired: false,
  });
  renderWarning();
}

function proceeds(...currencies: string[]): Balance["shortProceeds"] {
  return currencies.map((currency) => ({
    currency,
    amount: "80",
    costBasis: "",
  }));
}

/** The server's answer for a position it found no quotes for. */
function missingFx(...assets: string[]): Partial<Balance> {
  return {
    unrealizedPnlHaltReason: "missing_fx",
    unrealizedPnlMissingQuotes: assets,
  };
}

function renderWarning() {
  renderWithApi(
    <I18nextProvider i18n={i18n}>
      <HeldQuoteWarning
        currency="USD"
        account="desk-alpha"
        describe={(pairs) => `Missing: ${pairs}`}
      />
    </I18nextProvider>,
    { api: { fetchBalancesPage, fetchMarketData } },
  );
}

beforeEach(async () => {
  vi.resetAllMocks();
  await i18n.changeLanguage("en");
});

describe("HeldQuoteWarning", () => {
  it("names every held asset without a quote once", async () => {
    render(
      [
        held("SOL", { available: "-2" }),
        held("SOL", { account: "desk-beta" }),
        held("BNB", { available: "0", held: "0.5" }),
        held("ETH"),
      ],
      [
        pair("BNB", "USD"),
        pair("SOL", "EUR", quote),
        // The engine converts by the mark, not by the bid and the ask.
        pair("ETH", "USD", { ...quote, mark: "", bid: "599", ask: "601" }),
      ],
    );

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: BNB\/USD, ETH\/USD, SOL\/USD$/,
    );
    expect(fetchBalancesPage).toHaveBeenCalledWith(
      { account: "desk-alpha", groupCode: undefined, limit: 1000 },
      expect.any(AbortSignal),
    );
  });

  it.each([
    ["a direct quote", [pair("BNB", "USD", quote)]],
    ["a reverse quote", [pair("USD", "BNB", quote)]],
    [
      "a reverse quote and a silent direct pair",
      [pair("BNB", "USD"), pair("USD", "BNB", quote)],
    ],
  ])("names only the other asset beside %s", async (_, instruments) => {
    render([held("BNB"), held("SOL")], instruments);

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: SOL\/USD$/,
    );
  });

  // The engine keeps only the last quote of a pair.
  it("names a pair that one of its sources leaves without a mark", async () => {
    render(
      [held("BNB"), held("SOL"), held("A/B")],
      [
        pair("BNB", "USD", quote),
        pair("BNB", "USD", { ...quote, mark: "" }),
        pair("SOL", "USD", quote),
        pair("SOL", "USD"),
        pair("A", "B/USD", quote),
      ],
    );

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: A\/B\/USD, BNB\/USD$/,
    );
  });

  it("takes the engine's word on the quotes of a position", async () => {
    render(
      [
        held("BNB", missingFx("BNB")),
        held("SOL", { unrealizedPnl: "5" }),
        // Its own quote is there; the proceeds have none.
        held("AAPL", {
          available: "-1",
          shortProceeds: proceeds("CHF", "EUR"),
          ...missingFx("EUR"),
        }),
      ],
      [pair("BNB", "USD", quote)],
    );

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: BNB\/USD, EUR\/USD$/,
    );
  });

  it("checks the proceeds currencies of a short position", async () => {
    render(
      [
        held("AAPL", {
          available: "-3",
          held: "1",
          shortProceeds: proceeds("CHF", "EUR", "USD"),
        }),
        // Money owed in the account currency needs no quote of its own.
        held("USD", { available: "-100", shortProceeds: proceeds("GBP") }),
        held("SOL", {
          available: "-1",
          held: "1",
          shortProceeds: proceeds("JPY"),
        }),
      ],
      [pair("AAPL", "USD", quote), pair("USD", "CHF", quote)],
    );

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: EUR\/USD, GBP\/USD$/,
    );
  });

  it("leaves out the proceeds of a row whose side cannot be read", async () => {
    render([
      held("AAPL", { available: "?", shortProceeds: proceeds("EUR") }),
      held("SOL", {
        available: "-3",
        held: "?",
        shortProceeds: proceeds("GBP"),
      }),
    ]);

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: AAPL\/USD, SOL\/USD$/,
    );
  });

  it("leaves out money, flat rows and accounts in another currency", async () => {
    render([
      held("USD"),
      held("SOL", { available: "0.00", incoming: "5" }),
      held("BTC", { available: "-1.0", held: "1" }),
      held("BNB", { accountCurrency: "EUR" }),
      held("ETH"),
    ]);

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: ETH\/USD$/,
    );
  });

  it("names the engine's pairs while the market data has not come", async () => {
    const items = [held("BNB", missingFx("BNB", "EUR")), held("SOL")];
    fetchBalancesPage.mockResolvedValue({ items, total: items.length });
    fetchMarketData.mockReturnValue(new Promise(() => {}));
    renderWarning();

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Missing: BNB\/USD, EUR\/USD$/,
    );
  });

  it("says when some balances were not checked", async () => {
    render([held("USD")], [], 1500);

    expect(await screen.findByRole("status")).toHaveTextContent(
      "Only the first 1 of 1500 balances were checked.",
    );
  });

  it("says that nothing was checked when a read fails", async () => {
    fetchBalancesPage.mockResolvedValue({ items: [held("BNB")], total: 1 });
    fetchMarketData.mockRejectedValue(new Error("feeds are down"));
    renderWarning();

    expect(await screen.findByRole("status")).toHaveTextContent(
      /^Not every held asset was checked for quotes: feeds are down$/,
    );
  });

  it.each([
    ["and the error beside an unanswered one", [held("SOL")], true],
    ["alone when every position is answered", [], false],
  ])(
    "names the engine's pairs without market data, %s",
    async (_, unanswered, reported) => {
      const answered = [
        held("BNB", missingFx("BNB", "EUR")),
        held("ETH", { unrealizedPnl: "5" }),
      ];
      const items = [...answered, ...unanswered];
      fetchBalancesPage.mockResolvedValue({ items, total: items.length });
      fetchMarketData.mockRejectedValue(new Error("feeds are down"));
      renderWarning();

      const status = await screen.findByRole("status");
      expect(status).toHaveTextContent(/^Missing: BNB\/USD, EUR\/USD/);
      expect(status.textContent?.includes("feeds are down")).toBe(reported);
    },
  );
});
