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

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Asset,
  AssetClass,
  MarketDataInstance,
  MarketDataStatus,
} from "@/api/types";
import { WelcomeQuickStart } from "@/components/welcome/WelcomeQuickStart";
import { ApiClientProvider, type OfficerApi } from "@/framework";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { accountRow } from "@/test/apiClient";
import { ThemeProvider } from "@/theme/ThemeProvider";

const createMarketDataInstanceMock = vi.fn();
const createAccountMock = vi.fn();
const createAdjustmentMock = vi.fn();
const createAssetMock = vi.fn();
const createAssetClassMock = vi.fn();
const fetchAccountsMock = vi.fn();
const fetchAssetsMock = vi.fn();
const fetchAssetClassesMock = vi.fn();
const fetchMarketDataMock = vi.fn();
const putLimitMock = vi.fn();
const restartMarketDataMock = vi.fn();
const setAccountCurrencyMock = vi.fn();
const setAccountNotesMock = vi.fn();
const setMarketDataInstanceEnabledMock = vi.fn();
const upsertMarketDataInstrumentMock = vi.fn();
const updateAssetMock = vi.fn();
const updateAssetClassMock = vi.fn();
const fetchPoliciesPageMock = vi.fn();

const PRE_TRADE_ACCOUNTS =
  "Create accounts with balances, then add policy barriers. Orders without enough funds are refused or wait for your decision, except in the Accounting without blocking mode.";
const PRE_TRADE_ACCOUNT =
  "Set the account's balances, then add policy barriers. Orders without enough funds are refused or wait for your decision, except in the Accounting without blocking mode.";

function byoInstance(
  overrides: Partial<MarketDataInstance> = {},
): MarketDataInstance {
  return {
    id: "byo-1",
    provider: "byo",
    label: "FX (static)",
    settings: {},
    secrets: {},
    enabled: true,
    state: "ok",
    verifiesSymbols: false,
    searchesSymbols: false,
    instruments: [],
    diagnostics: [],
    references: {},
    ...overrides,
  };
}

function binanceInstance(
  overrides: Partial<MarketDataInstance> = {},
): MarketDataInstance {
  return {
    ...byoInstance({
      id: "binance-1",
      provider: "binance",
      label: "Binance spot",
      ...overrides,
    }),
  };
}

function marketDataStatus(
  overrides: Partial<MarketDataStatus> = {},
): MarketDataStatus {
  return {
    freshnessSeconds: 10,
    providers: [],
    instances: [],
    restartRequired: false,
    ...overrides,
  };
}

function asset(overrides: Partial<Asset> = {}): Asset {
  return {
    code: "USD",
    title: "US Dollar",
    assetClass: "currency",
    ...overrides,
  };
}

function assetClass(overrides: Partial<AssetClass> = {}): AssetClass {
  return {
    code: "currency",
    title: "Currencies",
    notes:
      "Government-issued cash currencies used for settlement, cash balances, and FX conversion.",
    assetCount: 0,
    ...overrides,
  };
}

function renderQuickStart() {
  const api = {
    createAsset: createAssetMock,
    createAssetClass: createAssetClassMock,
    createAccount: createAccountMock,
    createAdjustment: createAdjustmentMock,
    createMarketDataInstance: createMarketDataInstanceMock,
    fetchAccounts: fetchAccountsMock,
    fetchAssetClasses: fetchAssetClassesMock,
    fetchAssets: fetchAssetsMock,
    fetchMarketData: fetchMarketDataMock,
    fetchPoliciesPage: fetchPoliciesPageMock,
    putLimit: putLimitMock,
    restartMarketData: restartMarketDataMock,
    setAccountCurrency: setAccountCurrencyMock,
    setAccountNotes: setAccountNotesMock,
    setMarketDataInstanceEnabled: setMarketDataInstanceEnabledMock,
    updateAsset: updateAssetMock,
    updateAssetClass: updateAssetClassMock,
    upsertMarketDataInstrument: upsertMarketDataInstrumentMock,
  } as unknown as OfficerApi;
  render(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-test-theme" defaultMode="light">
        <MemoryRouter>
          <ApiClientProvider config={{ baseUrl: "/app/api/v1" }} api={api}>
            <WelcomeQuickStart />
          </ApiClientProvider>
        </MemoryRouter>
      </ThemeProvider>
    </I18nextProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  createAccountMock.mockResolvedValue({});
  createAdjustmentMock.mockResolvedValue({});
  fetchAccountsMock.mockResolvedValue([]);
  fetchAssetClassesMock.mockResolvedValue([]);
  fetchAssetsMock.mockResolvedValue([]);
  createAssetClassMock.mockImplementation(async (code, title, notes) =>
    assetClass({ code, title, notes }),
  );
  createAssetMock.mockImplementation(async (code, title, assetClassCode) =>
    asset({ code, title, assetClass: assetClassCode }),
  );
  updateAssetClassMock.mockImplementation(
    async (_oldCode, code, title, notes) => assetClass({ code, title, notes }),
  );
  updateAssetMock.mockImplementation(
    async (_oldCode, code, title, assetClassCode) =>
      asset({ code, title, assetClass: assetClassCode }),
  );
  fetchMarketDataMock.mockResolvedValue(marketDataStatus());
  putLimitMock.mockResolvedValue({});
  fetchPoliciesPageMock.mockResolvedValue({ items: [], total: 0 });
  createMarketDataInstanceMock.mockImplementation(async (body) =>
    body.provider === "binance" ? binanceInstance() : byoInstance(),
  );
  setMarketDataInstanceEnabledMock.mockResolvedValue(undefined);
  upsertMarketDataInstrumentMock.mockResolvedValue(
    marketDataStatus({ instances: [byoInstance()] }),
  );
  restartMarketDataMock.mockResolvedValue(
    marketDataStatus({ instances: [byoInstance()] }),
  );
  setAccountCurrencyMock.mockResolvedValue({});
});

describe("WelcomeQuickStart", () => {
  it("renders first-run actions", () => {
    renderQuickStart();

    expect(
      screen.getByRole("button", {
        name: /Create demo account and positions/i,
      }),
    ).toBeDefined();
    expect(
      screen.getByRole("button", {
        name: /Install FX and crypto static prices/i,
      }),
    ).toBeDefined();
    expect(
      screen.getByRole("button", {
        name: /Get FX and crypto rates from Binance/i,
      }),
    ).toBeDefined();
  });

  it("applies the policy preset with missingAccount=create so an unknown demo account is registered", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );
    expect(await screen.findByRole("alertdialog")).toHaveTextContent(
      "BTC, USD",
    );
    expect(putLimitMock).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(putLimitMock).not.toHaveBeenCalled();
    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );
    await user.click(
      await screen.findByRole("button", { name: "Create missing assets" }),
    );
    await waitFor(() => expect(putLimitMock).toHaveBeenCalledTimes(3));
    expect(
      putLimitMock.mock.calls.map(([limit, , policy]) => [limit.asset, policy]),
    ).toEqual([
      ["", "reject"],
      ["BTC", "create"],
      ["USD", "create"],
    ]);
    expect(updateAssetMock).not.toHaveBeenCalled();
    expect(createAssetMock).not.toHaveBeenCalled();

    for (const call of putLimitMock.mock.calls) {
      expect(call[1]).toBe("create");
    }
    expect(putLimitMock).toHaveBeenCalledWith(
      {
        policy: "order_size_limit",
        mode: "reject",
        scope: "account_underlying_asset",
        account: "demo-main",
        accountGroup: "",
        asset: "BTC",
        values: { max_quantity: "2" },
      },
      "create",
      "create",
    );
    expect(putLimitMock).toHaveBeenCalledWith(
      {
        policy: "order_size_limit",
        mode: "reject",
        scope: "account_settlement_asset",
        account: "demo-main",
        accountGroup: "",
        asset: "USD",
        values: { max_notional: "150000" },
      },
      "create",
      "create",
    );
  });

  it("asks only for missing preset codes and keeps existing metadata", async () => {
    const user = userEvent.setup();
    fetchAssetsMock.mockResolvedValue([
      asset({ code: "BTC", title: "Desk", assetClass: "custom" }),
    ]);
    renderQuickStart();
    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );
    const consent = await screen.findByRole("alertdialog");
    expect(consent).toHaveTextContent("USD");
    expect(consent).not.toHaveTextContent("BTC");
    await user.click(screen.getByRole("button", { name: "Create asset" }));
    await waitFor(() => expect(putLimitMock).toHaveBeenCalledTimes(3));
    expect(putLimitMock.mock.calls.map((call) => call[2])).toEqual([
      "reject",
      "reject",
      "create",
    ]);
    expect(updateAssetMock).not.toHaveBeenCalled();
    expect(createAssetMock).not.toHaveBeenCalled();
  });

  it("applies static market-data preset", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Install FX and crypto static prices/i,
      }),
    );

    await waitFor(() => {
      expect(createMarketDataInstanceMock).toHaveBeenCalledWith({
        provider: "byo",
        label: "FX (static)",
        credentials: "",
        enabled: true,
      });
      expect(createAssetClassMock).toHaveBeenCalledWith(
        "currency",
        "Currencies",
        "Government-issued cash currencies used for settlement, cash balances, and FX conversion.",
      );
      expect(createAssetClassMock).toHaveBeenCalledWith(
        "stablecoin",
        "Stablecoins",
        "Tokenized cash-equivalent settlement assets used by crypto venues.",
      );
      expect(createAssetClassMock).toHaveBeenCalledTimes(2);
      expect(createAssetMock).toHaveBeenCalledTimes(6);
      expect(createAssetMock).toHaveBeenCalledWith(
        "USD",
        "US Dollar",
        "currency",
      );
      expect(createAssetMock).toHaveBeenCalledWith("EUR", "Euro", "currency");
      expect(createAssetMock).toHaveBeenCalledWith(
        "USDT",
        "Tether USD",
        "stablecoin",
      );
      expect(createAssetMock).toHaveBeenCalledWith(
        "USDC",
        "USD Coin",
        "stablecoin",
      );
      expect(createAssetMock).toHaveBeenCalledWith(
        "EURI",
        "Eurite",
        "stablecoin",
      );
      expect(createAssetMock).toHaveBeenCalledWith(
        "AEUR",
        "Anchored Coins AEUR",
        "stablecoin",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledTimes(6);
      expect(restartMarketDataMock).toHaveBeenCalledTimes(1);
      expect(upsertMarketDataInstrumentMock).not.toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ baseAsset: "SOL" }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).not.toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ baseAsset: "GBP" }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).not.toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ quoteAsset: "JPY" }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).not.toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ externalSymbol: "EUR/USD" }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "byo-1",
        expect.objectContaining({
          externalSymbol: "USDC/USD",
          baseAsset: "USDC",
          quoteAsset: "USD",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "byo-1",
        expect.objectContaining({
          externalSymbol: "EURI/EUR",
          baseAsset: "EURI",
          quoteAsset: "EUR",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "byo-1",
        expect.objectContaining({
          externalSymbol: "EURI/AEUR",
          baseAsset: "EURI",
          quoteAsset: "AEUR",
        }),
        "reject",
      );
    });
  });

  it("reports how far a preset got before a partial failure", async () => {
    const user = userEvent.setup();
    upsertMarketDataInstrumentMock
      .mockResolvedValueOnce(marketDataStatus({ instances: [byoInstance()] }))
      .mockRejectedValueOnce(new Error("provider refused"));
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Install FX and crypto static prices/i,
      }),
    );

    await waitFor(() => {
      expect(
        screen.getByText(
          /Install FX and crypto static prices partially applied: 10 rows updated before failure: provider refused/i,
        ),
      ).toBeDefined();
    });
    expect(restartMarketDataMock).not.toHaveBeenCalled();
  });

  it("reclasses auto-created preset assets before upserting feeds", async () => {
    const user = userEvent.setup();
    fetchAssetClassesMock.mockResolvedValue([
      assetClass(),
      assetClass({
        code: "stablecoin",
        title: "Stablecoins",
        notes:
          "Tokenized cash-equivalent settlement assets used by crypto venues.",
      }),
      assetClass({
        code: "crypto",
        title: "Crypto assets",
        notes:
          "Native crypto assets used for demo balances and crypto venue risk checks.",
      }),
      assetClass({
        code: "equity",
        title: "Equities",
        notes:
          "Company shares and private-market equity positions used in demo portfolios.",
      }),
    ]);
    fetchAssetsMock.mockResolvedValue([
      asset({ code: "USD", title: "", assetClass: "auto-created" }),
      asset({ code: "EUR", title: "", assetClass: "auto-created" }),
      asset({ code: "BTC", title: "", assetClass: "auto-created" }),
      asset({ code: "ETH", title: "", assetClass: "auto-created" }),
      asset({ code: "USDT", title: "", assetClass: "auto-created" }),
      asset({ code: "USDC", title: "", assetClass: "auto-created" }),
      asset({ code: "EURI", title: "", assetClass: "auto-created" }),
      asset({ code: "AEUR", title: "", assetClass: "auto-created" }),
      asset({ code: "AAPL", title: "", assetClass: "auto-created" }),
      asset({ code: "NVDA", title: "", assetClass: "auto-created" }),
      asset({ code: "SPCX", title: "", assetClass: "auto-created" }),
      asset({ code: "META", title: "", assetClass: "auto-created" }),
      asset({ code: "KO", title: "", assetClass: "auto-created" }),
    ]);
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Install FX and crypto static prices/i,
      }),
    );

    await waitFor(() => {
      expect(updateAssetMock).toHaveBeenCalledWith(
        "USD",
        "USD",
        "US Dollar",
        "currency",
      );
      expect(updateAssetMock).toHaveBeenCalledWith(
        "USDT",
        "USDT",
        "Tether USD",
        "stablecoin",
      );
      expect(updateAssetMock.mock.calls.map(([code]) => code).sort()).toEqual([
        "AEUR",
        "EUR",
        "EURI",
        "USD",
        "USDC",
        "USDT",
      ]);
      expect(createAssetMock).not.toHaveBeenCalled();
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledTimes(6);
    });
  });

  it("keeps an operator's currency class without creating an unused one", async () => {
    fetchAssetsMock.mockResolvedValue([
      asset({ code: "USD", assetClass: "cash" }),
      asset({ code: "EUR", assetClass: "cash" }),
    ]);
    renderQuickStart();
    await userEvent.click(
      screen.getByRole("button", {
        name: /Install FX and crypto static prices/i,
      }),
    );
    await waitFor(() => expect(restartMarketDataMock).toHaveBeenCalledOnce());
    expect(createAssetClassMock.mock.calls.map(([code]) => code)).toEqual([
      "stablecoin",
    ]);
    expect(updateAssetMock).not.toHaveBeenCalled();
  });

  it("seeds demo account assets with explicit classes before positions", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Create demo account and positions/i,
      }),
    );

    await waitFor(() => {
      expect(createAccountMock).toHaveBeenCalledWith(
        "demo-main",
        "",
        "USD",
        "reject",
      );
      expect(setAccountCurrencyMock).toHaveBeenCalledWith(
        "demo-main",
        "USD",
        "reject",
      );
      expect(createAssetClassMock).toHaveBeenCalledWith(
        "crypto",
        "Crypto assets",
        "Native crypto assets used for demo balances and crypto venue risk checks.",
      );
      expect(createAssetMock).toHaveBeenCalledWith("BTC", "Bitcoin", "crypto");
      expect(createAssetMock).toHaveBeenCalledWith("ETH", "Ethereum", "crypto");
      expect(createAssetMock).toHaveBeenCalledWith(
        "USD",
        "US Dollar",
        "currency",
      );
      expect(createAssetMock).toHaveBeenCalledWith(
        "USDT",
        "Tether USD",
        "stablecoin",
      );
      expect(createAssetClassMock).toHaveBeenCalledTimes(3);
      expect(createAssetMock).toHaveBeenCalledTimes(4);
      expect(createAdjustmentMock).toHaveBeenCalledTimes(4);
      for (const [, body] of createAdjustmentMock.mock.calls) {
        expect(body).toMatchObject({ type: "deposit" });
      }
      expect(createAdjustmentMock).toHaveBeenCalledWith(
        "demo-main",
        {
          type: "deposit",
          asset: "USD",
          balance: { mode: "absolute", value: "100000" },
          averageEntryPrice: "1",
        },
        "reject",
        "reject",
      );
      expect(
        createAdjustmentMock.mock.calls.map(([, body]) => body.asset).sort(),
      ).toEqual(["BTC", "ETH", "USD", "USDT"]);
    });
    expect(createAssetMock.mock.invocationCallOrder[0]).toBeLessThan(
      createAdjustmentMock.mock.invocationCallOrder[0],
    );
    expect(createAssetMock.mock.invocationCallOrder[0]).toBeLessThan(
      setAccountCurrencyMock.mock.invocationCallOrder[0],
    );
  });

  it("applies Binance preset with provider-native FX symbols", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Get FX and crypto rates from Binance/i,
      }),
    );

    await waitFor(() => {
      expect(createMarketDataInstanceMock).toHaveBeenCalledWith({
        provider: "binance",
        label: "Binance spot",
        credentials: "",
        enabled: true,
      });
      expect(
        createAssetClassMock.mock.calls.map(([code]) => code).sort(),
      ).toEqual(["currency", "stablecoin"]);
      expect(createAssetMock.mock.calls.map(([code]) => code).sort()).toEqual([
        "EUR",
        "EURI",
        "USD",
        "USDC",
        "USDT",
      ]);
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledTimes(7);
      expect(restartMarketDataMock).toHaveBeenCalledTimes(1);
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "EURUSDT",
          baseAsset: "EUR",
          quoteAsset: "USDT",
          manualPrice: "",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "EURUSDC",
          baseAsset: "EUR",
          quoteAsset: "USDC",
          manualPrice: "",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "EUREURI",
          baseAsset: "EUR",
          quoteAsset: "EURI",
          manualPrice: "",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).not.toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ baseAsset: "GBP" }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "USDCUSDT",
          baseAsset: "USDC",
          quoteAsset: "USDT",
          manualPrice: "",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "USDCUSD",
          baseAsset: "USDC",
          quoteAsset: "USD",
          manualPrice: "",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "EURIUSDT",
          baseAsset: "EURI",
          quoteAsset: "USDT",
          manualPrice: "",
        }),
        "reject",
      );
      expect(upsertMarketDataInstrumentMock).toHaveBeenCalledWith(
        "binance-1",
        expect.objectContaining({
          externalSymbol: "USDTUSD",
          baseAsset: "USDT",
          quoteAsset: "USD",
          manualPrice: "",
        }),
        "reject",
      );
    });
  });

  it("describes the demo account it creates", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Create demo account and positions/i,
      }),
    );

    await waitFor(() =>
      expect(setAccountNotesMock).toHaveBeenCalledExactlyOnceWith(
        "demo-main",
        "Created from the first-run guide. Replace with the real account identifier before production use.",
      ),
    );
  });

  it("links each section to its article", () => {
    renderQuickStart();

    expect(
      screen
        .getAllByRole("link", { name: /^Details / })
        .map((link) => link.getAttribute("href")),
    ).toEqual([
      "https://officer.openpit.dev/how-it-works/balances/?officer#own-record",
      "https://officer.openpit.dev/how-it-works/prices/?officer#what-for",
      "https://officer.openpit.dev/how-it-works/drop-copy/?officer#start-and-correct",
    ]);
  });

  it("links the accounts page under its several-accounts label", () => {
    renderQuickStart();

    expect(screen.getByRole("link", { name: "Open accounts" })).toHaveAttribute(
      "href",
      "/accounts",
    );
    expect(screen.getByText(PRE_TRADE_ACCOUNTS)).toBeInTheDocument();
    expect(screen.queryByText(PRE_TRADE_ACCOUNT)).not.toBeInTheDocument();
  });

  it("checks neither positions nor barriers before writing its own account", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Create demo account and positions/i,
      }),
    );
    await screen.findByText(/^Create demo account and positions applied:/);
    fetchAssetsMock.mockResolvedValue([
      asset({ code: "BTC" }),
      asset({ code: "USD" }),
    ]);
    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );

    await waitFor(() => expect(putLimitMock).toHaveBeenCalledTimes(3));
    expect(fetchAccountsMock).toHaveBeenCalledExactlyOnceWith({
      code: "demo-main",
      codeMatch: "exact",
    });
    expect(fetchPoliciesPageMock).not.toHaveBeenCalled();
  });

  it("refuses to reset the P&L its own account already has", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      accountRow("aaa", { title: "demo-main" }),
      accountRow("demo-main", { effectiveCurrency: "EUR", pnl: "-12" }),
    ]);
    renderQuickStart();

    await user.click(
      screen.getByRole("button", {
        name: /Create demo account and positions/i,
      }),
    );

    expect(
      await screen.findByText(
        /failed: The realized P&L of the account demo-main is non-zero/,
      ),
    ).toBeInTheDocument();
    for (const write of [
      createAssetMock,
      createAccountMock,
      setAccountCurrencyMock,
      createAdjustmentMock,
    ]) {
      expect(write).not.toHaveBeenCalled();
    }
  });
});

describe("WelcomeQuickStart while accounts are hidden", () => {
  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
    fetchAccountsMock.mockResolvedValue([
      accountRow("main", { positionCount: 0 }),
    ]);
  });

  it("labels the actions for the one account", () => {
    renderQuickStart();

    expect(
      screen.getByRole("button", { name: "Add demo positions" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /demo account/i }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open account" })).toHaveAttribute(
      "href",
      "/accounts",
    );
    expect(screen.getByText(PRE_TRADE_ACCOUNT)).toBeInTheDocument();
    expect(screen.queryByText(PRE_TRADE_ACCOUNTS)).not.toBeInTheDocument();
  });

  it("funds the default account without creating or describing one", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", { name: "Add demo positions" }),
    );

    expect(
      await screen.findByText(/^Add demo positions applied:/),
    ).toBeInTheDocument();
    expect(fetchAccountsMock).toHaveBeenCalledExactlyOnceWith({
      code: "main",
      codeMatch: "exact",
    });
    expect(createAccountMock).not.toHaveBeenCalled();
    expect(setAccountNotesMock).not.toHaveBeenCalled();
    expect(setAccountCurrencyMock).toHaveBeenCalledExactlyOnceWith(
      "main",
      "USD",
      "reject",
    );
    expect(createAdjustmentMock).toHaveBeenCalledTimes(4);
    for (const [account] of createAdjustmentMock.mock.calls) {
      expect(account).toBe("main");
    }
  });

  it("writes the starter barriers for the default account", async () => {
    const user = userEvent.setup();
    renderQuickStart();

    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );
    expect(await screen.findByRole("alertdialog")).toHaveTextContent(
      "BTC, USD",
    );
    expect(putLimitMock).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(putLimitMock).not.toHaveBeenCalled();
    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );
    await user.click(
      await screen.findByRole("button", { name: "Create missing assets" }),
    );
    await waitFor(() => expect(putLimitMock).toHaveBeenCalledTimes(3));
    expect(
      putLimitMock.mock.calls.map(([limit, , policy]) => [limit.asset, policy]),
    ).toEqual([
      ["", "reject"],
      ["BTC", "create"],
      ["USD", "create"],
    ]);
    expect(updateAssetMock).not.toHaveBeenCalled();
    expect(createAssetMock).not.toHaveBeenCalled();

    expect(fetchPoliciesPageMock).toHaveBeenCalledWith({
      account: "main",
      limit: 1000,
    });
    expect(putLimitMock.mock.calls.map(([limit]) => limit.account)).toEqual([
      "main",
      "main",
      "main",
    ]);
  });

  it("refuses to fund an account that holds positions and writes nothing", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      accountRow("main", { positionCount: 2 }),
    ]);
    renderQuickStart();

    await user.click(
      screen.getByRole("button", { name: "Add demo positions" }),
    );

    expect(
      await screen.findByText(
        "Add demo positions failed: The account main already holds positions. The demo writes only into an account without positions.",
      ),
    ).toBeInTheDocument();
    for (const write of [
      createAssetClassMock,
      updateAssetClassMock,
      createAssetMock,
      updateAssetMock,
      createAccountMock,
      setAccountCurrencyMock,
      setAccountNotesMock,
      createAdjustmentMock,
    ]) {
      expect(write).not.toHaveBeenCalled();
    }
  });

  it.each([
    { pnl: "-12", pnlHaltReason: "" },
    { pnl: "0", pnlHaltReason: "missing_account_currency" },
  ])(
    "refuses a currency edit that would reset the P&L of the account: %o",
    async (pnl) => {
      const user = userEvent.setup();
      fetchAccountsMock.mockResolvedValue([
        accountRow("main", {
          positionCount: 0,
          effectiveCurrency: "EUR",
          ...pnl,
        }),
      ]);
      renderQuickStart();

      await user.click(
        screen.getByRole("button", { name: "Add demo positions" }),
      );

      expect(
        await screen.findByText(
          "Add demo positions failed: The realized P&L of the account main is non-zero or its calculation has stopped. The demo sets the currency USD, which would reset it.",
        ),
      ).toBeInTheDocument();
      for (const write of [
        createAssetClassMock,
        createAssetMock,
        setAccountCurrencyMock,
        createAdjustmentMock,
      ]) {
        expect(write).not.toHaveBeenCalled();
      }
    },
  );

  it("funds an account whose P&L is already counted in USD", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      accountRow("main", {
        positionCount: 0,
        effectiveCurrency: "USD",
        pnl: "-12",
      }),
    ]);
    renderQuickStart();

    await user.click(
      screen.getByRole("button", { name: "Add demo positions" }),
    );

    expect(
      await screen.findByText(/^Add demo positions applied:/),
    ).toBeInTheDocument();
  });

  it("allows the starter reject barriers when the demo target has a review barrier", async () => {
    const user = userEvent.setup();
    fetchPoliciesPageMock.mockResolvedValue({
      items: [
        {
          policy: "order_size_limit",
          mode: "review_without_hold",
          scope: "account_underlying_asset",
          account: "main",
          asset: "BTC",
          values: { max_quantity: "5" },
        },
      ],
      total: 1,
    });
    renderQuickStart();

    fetchAssetsMock.mockResolvedValue([
      asset({ code: "BTC" }),
      asset({ code: "USD" }),
    ]);
    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );

    await waitFor(() => expect(putLimitMock).toHaveBeenCalledTimes(3));
    expect(putLimitMock).toHaveBeenCalledWith(
      {
        policy: "order_size_limit",
        mode: "reject",
        scope: "account_underlying_asset",
        account: "main",
        accountGroup: "",
        asset: "BTC",
        values: { max_quantity: "2" },
      },
      "create",
      "reject",
    );
  });

  it.each([
    {
      policy: "order_size_limit",
      scope: "account_underlying_asset",
      asset: "BTC",
      values: { max_quantity: "5" },
    },
    {
      policy: "rate_limit",
      scope: "account",
      asset: "",
      values: { max_orders: "10", window: "1m" },
    },
  ])(
    "recognizes a saved $policy reject barrier as a starter barrier",
    async (barrier) => {
      const user = userEvent.setup();
      fetchPoliciesPageMock.mockResolvedValue({
        items: [
          {
            ...barrier,
            mode: "reject",
            account: "main",
            accountGroup: "",
          },
        ],
        total: 1,
      });
      renderQuickStart();

      await user.click(
        screen.getByRole("button", { name: /Add starter policy barriers/i }),
      );

      expect(
        await screen.findByText(
          "Add starter policy barriers failed: The account main already has a starter barrier. The demo writes only into an account without them.",
        ),
      ).toBeInTheDocument();
      expect(putLimitMock).not.toHaveBeenCalled();
    },
  );

  it("refuses the starter barriers when not every barrier could be read", async () => {
    const user = userEvent.setup();
    fetchPoliciesPageMock.mockResolvedValue({
      items: Array.from({ length: 1000 }, (_, index) => ({
        policy: "order_size_limit",
        mode: "reject",
        scope: "account_underlying_asset",
        account: "main",
        asset: `ASSET${index}`,
        values: { max_quantity: "1" },
      })),
      total: 1001,
    });
    renderQuickStart();

    await user.click(
      screen.getByRole("button", { name: /Add starter policy barriers/i }),
    );

    expect(
      await screen.findByText(
        "Add starter policy barriers failed: Not every barrier of the account main could be read, so the demo writes nothing.",
      ),
    ).toBeInTheDocument();
    expect(putLimitMock).not.toHaveBeenCalled();
  });
});
