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

import type * as ReactRouterDomModule from "react-router-dom";
import type * as UseAssetClassesModule from "@/api/useAssetClasses";
import type * as UseAssetsModule from "@/api/useAssets";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  limitedAccountVisibility,
  renderWithApi as render,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import { reopenFilterLink } from "@/test/pageHelpers";
import { registerOfficerDefaults } from "@/register";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Asset,
  AssetClass,
  AssetClassListFilters,
  AssetListFilters,
  PagedResult,
  TextMatchMode,
} from "@/api/types";
import type { PollingResult } from "@/api/usePolling";
import { useAssets } from "@/api/useAssets";
import { useAssetClasses } from "@/api/useAssetClasses";
import { SidebarProvider } from "@/components/SidebarContext";
import { ApiError } from "@/framework";
import i18n from "@/i18n";
import { Assets } from "@/pages/Assets";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";

const navigateMock = vi.fn();

vi.mock("@/api/useAssets", () => ({ useAssets: vi.fn() }));
vi.mock("@/api/useAssetClasses", () => ({ useAssetClasses: vi.fn() }));
// PreMigrationBackupBanner polls GET /database/pre-migration-backups.
vi.mock("@/api/usePreMigrationBackups", () => ({
  usePreMigrationBackups: () => ({
    load: { state: "ready", data: [], error: null },
    reload: () => {},
  }),
}));
vi.mock("@/api/useMarketData", () => ({
  useMarketData: () => ({
    load: { state: "ready", data: { restartRequired: false }, error: null },
    reload: () => {},
  }),
}));
vi.mock("react-router-dom", async () => {
  const actual =
    await vi.importActual<typeof ReactRouterDomModule>("react-router-dom");
  return { ...actual, useNavigate: () => navigateMock };
});

const createAssetMock = vi.fn();
const updateAssetMock = vi.fn();
const deleteAssetMock = vi.fn();
const createAssetClassMock = vi.fn();
const updateAssetClassMock = vi.fn();
const deleteAssetClassMock = vi.fn();
const reloadMock = vi.fn();
const reloadClassesMock = vi.fn();
const useAssetsMock = vi.mocked(useAssets);
const useAssetClassesMock = vi.mocked(useAssetClasses);

function removeStoredPreference(key: string) {
  try {
    window.localStorage?.removeItem(key);
  } catch {
    // Test environments may expose no localStorage; the app falls back to cookies.
  }
  document.cookie = `${encodeURIComponent(key)}=; Max-Age=0; Path=/; SameSite=Lax`;
}

function setStoredPreference(key: string, value: string) {
  try {
    window.localStorage?.setItem(key, value);
  } catch {
    // Keep the cookie mirror in sync with the production storage fallback.
  }
  document.cookie = `${encodeURIComponent(key)}=${encodeURIComponent(value)}; Path=/; SameSite=Lax`;
}

function ready<T>(data: T, reload: () => void): PollingResult<T> {
  return { load: { state: "ready", data, error: null }, reload };
}

const assets: Asset[] = [
  { code: "BTC", title: "Bitcoin", assetClass: "crypto" },
  { code: "AAPL", title: "Apple Inc.", assetClass: "equity" },
];

const assetClasses: AssetClass[] = [
  {
    code: "crypto",
    title: "Cryptocurrencies",
    notes: "Digital assets",
    assetCount: 1,
  },
  { code: "equity", title: "Equities", notes: "", assetCount: 1 },
];

function matchesText(
  value: string,
  filter: string | undefined,
  mode: TextMatchMode = "contains",
) {
  if (filter === undefined || filter.trim() === "") {
    return true;
  }
  const actual = value.toLowerCase();
  const expected = filter.trim().toLowerCase();
  switch (mode) {
    case "exact":
      return actual === expected;
    case "starts_with":
      return actual.startsWith(expected);
    case "ends_with":
      return actual.endsWith(expected);
    default:
      return actual.includes(expected);
  }
}

function filterAssets(filters: AssetListFilters = {}) {
  return assets.filter(
    (asset) =>
      (matchesText(asset.code, filters.code, filters.codeMatch) ||
        matchesText(asset.title, filters.code, filters.codeMatch)) &&
      matchesText(asset.assetClass, filters.class, filters.classMatch),
  );
}

function filterAssetClasses(filters: AssetClassListFilters = {}) {
  return assetClasses.filter((assetClass) =>
    matchesText(assetClass.code, filters.code, filters.codeMatch),
  );
}

function pageResult<T>(
  items: T[],
  filters: { limit?: number; offset?: number } = {},
): PagedResult<T> {
  const start = filters.offset ?? 0;
  const limit = filters.limit;
  return {
    items: limit === undefined ? items : items.slice(start, start + limit),
    total: items.length,
  };
}

function renderAssets(
  initialPath = "/assets",
  options: RenderWithApiOptions = {},
) {
  return render(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-test-theme" defaultMode="light">
        <DisplayPreferencesProvider
          densityStorageKey="pit-test-density"
          tradeStyleStorageKey="pit-test-style"
        >
          <MemoryRouter initialEntries={[initialPath]}>
            <SidebarProvider>
              <Assets />
            </SidebarProvider>
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      ...options,
      api: {
        createAsset: createAssetMock,
        updateAsset: updateAssetMock,
        deleteAsset: deleteAssetMock,
        createAssetClass: createAssetClassMock,
        updateAssetClass: updateAssetClassMock,
        deleteAssetClass: deleteAssetClassMock,
        fetchAssets: async (filters?: AssetListFilters | AbortSignal) =>
          filterAssets(filters instanceof AbortSignal ? undefined : filters),
        fetchAssetClasses: async (
          filters?: AssetClassListFilters | AbortSignal,
        ) =>
          filterAssetClasses(
            filters instanceof AbortSignal ? undefined : filters,
          ),
        ...options.api,
      },
    },
  );
}

beforeEach(async () => {
  vi.clearAllMocks();
  registerOfficerDefaults(["orders", "positions", "audit"]);
  removeStoredPreference("pit-officer-assets-page-size");
  removeStoredPreference("pit-officer-asset-classes-page-size");
  await i18n.changeLanguage("en");
  useAssetsMock.mockImplementation((filters) =>
    ready(pageResult(filterAssets(filters), filters), reloadMock),
  );
  useAssetClassesMock.mockImplementation((filters) =>
    ready(pageResult(filterAssetClasses(filters), filters), reloadClassesMock),
  );
});

afterEach(() => {
  vi.useRealTimers();
});

describe("Assets", () => {
  it("omits class and mutation controls under reduced reference rules", async () => {
    const fetchAssetClasses = vi.fn().mockResolvedValue([]);
    const fetchAssetClassesPage = vi
      .fn()
      .mockResolvedValue({ items: [], total: 0 });
    const actual = await vi.importActual<typeof UseAssetClassesModule>(
      "@/api/useAssetClasses",
    );
    useAssetClassesMock.mockImplementation(actual.useAssetClasses);
    renderAssets("/assets?tab=classes&class=crypto", {
      auth: {
        visibility: limitedAccountVisibility,
        hasPermission: () => false,
        can: (id) =>
          id !== "asset_classes.list.get" &&
          !/^(assets|asset_classes)\.(create|update|delete)\b/.test(id),
      },
      api: { fetchAssetClasses, fetchAssetClassesPage },
    });

    expect(screen.queryByRole("button", { name: /^classes$/i })).toBeNull();
    expect(fetchAssetClassesPage).not.toHaveBeenCalled();
    expect(fetchAssetClasses).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "New asset" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^edit asset/i })).toBeNull();
  });

  it("creates an asset and reloads on submit", async () => {
    const user = userEvent.setup();
    createAssetMock.mockResolvedValue({
      code: "ETH",
      title: "Ether",
      assetClass: "crypto",
    });
    renderAssets();

    await user.click(screen.getByRole("button", { name: /new asset/i }));
    const dialog = await screen.findByRole("dialog", { name: /create asset/i });
    await user.type(within(dialog).getByLabelText(/asset code/i), "ETH");
    await user.type(within(dialog).getByLabelText(/^title$/i), "Ether");
    await user.type(within(dialog).getByLabelText(/^class$/i), "crypto");
    await user.click(within(dialog).getByRole("button", { name: /^create$/i }));

    await waitFor(() =>
      expect(createAssetMock).toHaveBeenCalledWith("ETH", "Ether", "crypto"),
    );
    expect(reloadMock).toHaveBeenCalled();
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );
  });

  it("surfaces a client error and keeps the create dialog open", async () => {
    const user = userEvent.setup();
    createAssetMock.mockRejectedValue(
      new ApiError("asset already exists", "conflict", 409),
    );
    renderAssets();

    await user.click(screen.getByRole("button", { name: /new asset/i }));
    const dialog = await screen.findByRole("dialog", { name: /create asset/i });
    await user.type(within(dialog).getByLabelText(/asset code/i), "BTC");
    await user.click(within(dialog).getByRole("button", { name: /^create$/i }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      /asset already exists/i,
    );
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("edits an asset's code, title, and class", async () => {
    const user = userEvent.setup();
    updateAssetMock.mockResolvedValue({
      code: "XBT",
      title: "Bitcoin XBT",
      assetClass: "crypto",
    });
    renderAssets();

    const row = screen.getByText("Bitcoin").closest("tr");
    expect(row).not.toBeNull();
    await user.click(
      within(row as HTMLElement).getByRole("button", { name: /edit asset/i }),
    );
    const dialog = await screen.findByRole("dialog", { name: /edit asset/i });
    const codeInput = within(dialog).getByLabelText(/asset code/i);
    await user.clear(codeInput);
    await user.type(codeInput, "XBT");
    const titleInput = within(dialog).getByLabelText(/^title$/i);
    await user.clear(titleInput);
    await user.type(titleInput, "Bitcoin XBT");
    await user.click(within(dialog).getByRole("button", { name: /^save$/i }));

    await waitFor(() =>
      expect(updateAssetMock).toHaveBeenCalledWith(
        "BTC",
        "XBT",
        "Bitcoin XBT",
        "crypto",
      ),
    );
    expect(reloadMock).toHaveBeenCalled();
  });

  it("deletes an asset after confirmation", async () => {
    const user = userEvent.setup();
    deleteAssetMock.mockResolvedValue(undefined);
    renderAssets();

    const row = screen.getByText("Apple Inc.").closest("tr");
    expect(row).not.toBeNull();
    await user.click(
      within(row as HTMLElement).getByRole("button", { name: /delete aapl/i }),
    );
    const confirm = await screen.findByRole("alertdialog", {
      name: /delete asset/i,
    });
    await user.click(
      within(confirm).getByRole("button", { name: /^delete$/i }),
    );

    await waitFor(() => expect(deleteAssetMock).toHaveBeenCalledWith("AAPL"));
    expect(reloadMock).toHaveBeenCalled();
  });

  it("sends asset search filters to the API", async () => {
    renderAssets();

    expect(screen.getByText("Bitcoin")).toBeInTheDocument();
    expect(screen.getByText("Apple Inc.")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText(/asset search/i), {
      target: { value: "apple" },
    });

    await waitFor(() =>
      expect(useAssetsMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ code: "apple", codeMatch: "contains" }),
        true,
      ),
    );
    expect(screen.queryByText("Bitcoin")).not.toBeInTheDocument();
    expect(screen.getByText("Apple Inc.")).toBeInTheDocument();
  });

  it("restores asset sort from the deep link", async () => {
    renderAssets("/assets?sort=title&order=desc");

    await waitFor(() =>
      expect(useAssetsMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort: "title", order: "desc" }),
        true,
      ),
    );
  });

  it("pages the assets tab through server filters", async () => {
    const user = userEvent.setup();
    setStoredPreference("pit-officer-assets-page-size", "5");
    useAssetsMock.mockImplementation((filters) => {
      const page = pageResult(filterAssets(filters), filters);
      return ready({ ...page, total: 6 }, reloadMock);
    });
    renderAssets();

    await waitFor(() =>
      expect(useAssetsMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ limit: 5, offset: 0 }),
        true,
      ),
    );
    expect(screen.getAllByText("Page 1 of 2")).toHaveLength(2);

    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);

    await waitFor(() =>
      expect(useAssetsMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ limit: 5, offset: 5 }),
        true,
      ),
    );
  });

  it("deep-links to filtered trades from the trades row action", async () => {
    const user = userEvent.setup();
    renderAssets();

    const row = screen.getByText("Bitcoin").closest("tr");
    expect(row).not.toBeNull();
    await user.click(
      within(row as HTMLElement).getByRole("button", { name: /^trades$/i }),
    );

    expect(navigateMock).toHaveBeenCalledWith(
      "/orders?tab=trades&baseAsset=BTC",
    );
  });

  it("seeds the class filter from the ?class= deep link", () => {
    renderAssets("/assets?class=crypto");

    expect(screen.getByText("Bitcoin")).toBeInTheDocument();
    expect(screen.queryByText("Apple Inc.")).not.toBeInTheDocument();
  });

  it("copies a deep link with the active asset filters", async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    renderAssets("/assets?class=crypto");

    await user.type(screen.getByLabelText(/asset search/i), "btc");
    await waitFor(() =>
      expect(useAssetsMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ code: "btc", codeMatch: "contains" }),
        true,
      ),
    );
    fireEvent.click(
      screen.getByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    );

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const url = new URL(writeText.mock.calls[0][0]);
    expect(url.pathname).toBe("/assets");
    expect(url.searchParams.get("class")).toBe("crypto");
    expect(url.searchParams.get("code")).toBe("btc");
    expect(url.searchParams.get("sort")).toBeNull();
  });
});

describe("Assets classes tab", () => {
  it("switches to the Classes tab and lists asset classes", async () => {
    const user = userEvent.setup();
    renderAssets();

    await user.click(screen.getByRole("button", { name: /^classes$/i }));

    expect(screen.getByText("Cryptocurrencies")).toBeInTheDocument();
    expect(screen.getByText("Equities")).toBeInTheDocument();
  });

  it("pages the classes tab through server filters", async () => {
    const user = userEvent.setup();
    setStoredPreference("pit-officer-asset-classes-page-size", "5");
    useAssetClassesMock.mockImplementation((filters) => {
      const page = pageResult(filterAssetClasses(filters), filters);
      return ready({ ...page, total: 6 }, reloadClassesMock);
    });
    renderAssets();

    await user.click(screen.getByRole("button", { name: /^classes$/i }));
    await waitFor(() =>
      expect(useAssetClassesMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ limit: 5, offset: 0 }),
        true,
      ),
    );
    expect(screen.getAllByText("Page 1 of 2")).toHaveLength(2);

    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);

    await waitFor(() =>
      expect(useAssetClassesMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ limit: 5, offset: 5 }),
        true,
      ),
    );
  });

  it("restores class sort from the deep link", async () => {
    renderAssets("/assets?tab=classes&sort=assetCount&order=desc");

    await waitFor(() =>
      expect(useAssetClassesMock).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort: "assetCount", order: "desc" }),
        true,
      ),
    );
  });

  it("creates an asset class and reloads on submit", async () => {
    const user = userEvent.setup();
    createAssetClassMock.mockResolvedValue({
      code: "fx",
      title: "Foreign exchange",
      notes: "",
      assetCount: 0,
    });
    renderAssets();

    await user.click(screen.getByRole("button", { name: /new class/i }));
    const dialog = await screen.findByRole("dialog", {
      name: /create asset class/i,
    });
    await user.type(within(dialog).getByLabelText(/class code/i), "fx");
    await user.type(
      within(dialog).getByLabelText(/^title$/i),
      "Foreign exchange",
    );
    await user.click(within(dialog).getByRole("button", { name: /^create$/i }));

    await waitFor(() =>
      expect(createAssetClassMock).toHaveBeenCalledWith(
        "fx",
        "Foreign exchange",
        "",
      ),
    );
    expect(reloadClassesMock).toHaveBeenCalled();
  });

  it("edits an asset class code, title, and notes", async () => {
    const user = userEvent.setup();
    updateAssetClassMock.mockResolvedValue({
      code: "digital",
      title: "Digital assets",
      notes: "Crypto",
      assetCount: 1,
    });
    renderAssets();

    await user.click(screen.getByRole("button", { name: /^classes$/i }));
    const row = screen.getByText("Cryptocurrencies").closest("tr");
    expect(row).not.toBeNull();
    await user.click(
      within(row as HTMLElement).getByRole("button", { name: /edit class/i }),
    );
    const dialog = await screen.findByRole("dialog", { name: /edit class/i });
    const codeInput = within(dialog).getByLabelText(/class code/i);
    await user.clear(codeInput);
    await user.type(codeInput, "digital");
    await user.click(within(dialog).getByRole("button", { name: /^save$/i }));

    await waitFor(() =>
      expect(updateAssetClassMock).toHaveBeenCalledWith(
        "crypto",
        "digital",
        "Cryptocurrencies",
        "Digital assets",
      ),
    );
    expect(reloadClassesMock).toHaveBeenCalled();
  });

  it("deletes an asset class after confirmation", async () => {
    const user = userEvent.setup();
    deleteAssetClassMock.mockResolvedValue(undefined);
    renderAssets();

    await user.click(screen.getByRole("button", { name: /^classes$/i }));
    const row = screen.getByText("Equities").closest("tr");
    expect(row).not.toBeNull();
    await user.click(
      within(row as HTMLElement).getByRole("button", {
        name: /delete equity/i,
      }),
    );
    const confirm = await screen.findByRole("alertdialog", {
      name: /delete asset class/i,
    });
    await user.click(
      within(confirm).getByRole("button", { name: /^delete$/i }),
    );

    // The equity class has one linked asset, so deletion forces detachment.
    await waitFor(() =>
      expect(deleteAssetClassMock).toHaveBeenCalledWith("equity", true),
    );
    expect(reloadClassesMock).toHaveBeenCalled();
  });

  it("filters assets to a class via the class filter action", async () => {
    const user = userEvent.setup();
    renderAssets();

    await user.click(screen.getByRole("button", { name: /^classes$/i }));
    const row = screen.getByText("Cryptocurrencies").closest("tr");
    expect(row).not.toBeNull();
    await user.click(
      within(row as HTMLElement).getByRole("button", {
        name: /filter by crypto/i,
      }),
    );

    // Filtering switches back to the Assets tab, narrowed to the crypto class.
    expect(screen.getByText("Bitcoin")).toBeInTheDocument();
    expect(screen.queryByText("Apple Inc.")).not.toBeInTheDocument();
  });
});

describe("Assets split rights", () => {
  const without = (denied: string) => ({
    auth: { can: (id: string) => id !== denied },
  });

  it("hides delete when assets.delete.delete is denied and keeps edit", () => {
    renderAssets("/assets", without("assets.delete.delete"));

    expect(screen.queryByRole("button", { name: "Delete BTC" })).toBeNull();
    expect(
      screen.getAllByRole("button", { name: "Edit asset" })[0],
    ).toBeInTheDocument();
  });

  it("hides the assets tab and does not request assets when assets.list.get is denied", async () => {
    const fetchAssets = vi.fn().mockResolvedValue([]);
    const fetchAssetsPage = vi.fn().mockResolvedValue({ items: [], total: 0 });
    const actual =
      await vi.importActual<typeof UseAssetsModule>("@/api/useAssets");
    useAssetsMock.mockImplementation(actual.useAssets);
    renderAssets("/assets", {
      ...without("assets.list.get"),
      api: { fetchAssets, fetchAssetsPage },
    });

    expect(screen.queryByRole("button", { name: /^assets$/i })).toBeNull();
    expect(
      screen.getByRole("button", { name: /^classes$/i }),
    ).toBeInTheDocument();
    expect(fetchAssetsPage).not.toHaveBeenCalled();
    expect(fetchAssets).not.toHaveBeenCalled();
  });

  it("keeps the row filter by class when the class catalogue read is denied", () => {
    renderAssets("/assets", without("asset_classes.list.get"));

    expect(
      screen.getAllByRole("button", { name: /filter by crypto/i }).length,
    ).toBeGreaterThan(0);
  });

  it("filters the asset list by a ?class= link when the class catalogue read is denied", () => {
    renderAssets("/assets?class=crypto", without("asset_classes.list.get"));

    const last = useAssetsMock.mock.calls[useAssetsMock.mock.calls.length - 1];
    expect(last?.[0]).toEqual(
      expect.objectContaining({ class: "crypto", classMatch: "exact" }),
    );
  });

  it("selects the classes tab when only classes is allowed", () => {
    renderAssets("/assets", without("assets.list.get"));

    expect(screen.getByText("Asset classes")).toBeInTheDocument();
    expect(screen.queryByText("Bitcoin")).toBeNull();
  });

  it("shows no list, action or skeleton and requests no list when every list is denied", () => {
    const loading = <T,>(): PollingResult<T> => ({
      load: { state: "loading", data: null, error: null },
      reload: vi.fn(),
    });
    useAssetsMock.mockImplementation(() => loading<PagedResult<Asset>>());
    useAssetClassesMock.mockImplementation(() =>
      loading<PagedResult<AssetClass>>(),
    );
    renderAssets("/assets", {
      auth: {
        can: (id: string) =>
          id !== "assets.list.get" && id !== "asset_classes.list.get",
      },
    });

    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^assets$/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /^classes$/i })).toBeNull();
    expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
    expect(screen.queryByRole("button", { name: /new asset/i })).toBeNull();
    for (const [, enabled] of useAssetsMock.mock.calls) {
      expect(enabled).toBe(false);
    }
    for (const [, enabled] of useAssetClassesMock.mock.calls) {
      expect(enabled).toBe(false);
    }
  });
});

it.each(["sort=wrong", "sort=title&order=no"])(
  "blocks assets for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderAssets("/assets?" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(useAssetsMock.mock.calls.at(-1)?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useAssetsMock.mock.calls.at(-1)?.[1]).toBe(true);
  },
);

it.each(["sort=assetClass"])(
  "blocks assets?tab=classes for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderAssets("/assets?tab=classes&" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(useAssetClassesMock.mock.calls.at(-1)?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useAssetClassesMock.mock.calls.at(-1)?.[1]).toBe(true);
  },
);

it("link recovery removes just the asset sort", async () => {
  const user = userEvent.setup();
  renderAssets("/assets?class=crypto&sort=bad");
  await user.click(screen.getByRole("button", { name: "Clear sort" }));
  expect(useAssetsMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(useAssetsMock.mock.calls.at(-1)?.[0]).toMatchObject({
    class: "crypto",
  });
});

it("link recovery withholds sharing until reset", async () => {
  const user = userEvent.setup();
  renderAssets("/assets?sort=bad");
  const share = () =>
    screen.queryByRole("button", {
      name: /copy a link to the current filter set/i,
    });
  expect(share()).toBeNull();
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(share()).toBeVisible();
});

it.each(["assets", "classes"])(
  "allows sharing on the other tab when %s has a refused sort",
  async (tab) => {
    const user = userEvent.setup();
    renderAssets("/assets?tab=" + tab + "&sort=bogus");
    const other = tab === "assets" ? "Classes" : "Assets";
    await user.click(screen.getByRole("button", { name: other }));
    expect(
      screen.queryByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    ).toBeVisible();
  },
);

it.each([
  "asset=BTC&class=crypto&sort=title&order=desc",
  "tab=classes&code=desk&sort=assetCount&order=asc",
])("reopens the Assets share link for %s", (query) => {
  reopenFilterLink(renderAssets, "/assets?" + query);
});

it.each(["assets", "classes"])(
  "clears text before the first enabled %s request",
  (tab) => {
    const page = renderAssets(
      "/assets?tab=" + tab + "&code=desk&sort=bogus&classSearch=stock",
    );
    const poll = tab === "assets" ? useAssetsMock : useAssetClassesMock;
    expect(poll.mock.lastCall?.[1]).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: /clear all filters/i }));
    const first = poll.mock.calls.find(([, enabled]) => enabled);
    expect(first).toBeDefined();
    expect(first?.[0]?.code).toBeUndefined();
    if (tab === "assets")
      expect(
        useAssetsMock.mock.calls.find(([, enabled]) => enabled)?.[0]?.class,
      ).toBeUndefined();
    page.unmount();
  },
);

it.each(["assets", "classes"])(
  "keeps Refresh enabled when the %s poll is disabled",
  async (tab) => {
    const user = userEvent.setup();
    if (tab === "assets") {
      const actual =
        await vi.importActual<typeof UseAssetsModule>("@/api/useAssets");
      useAssetsMock.mockImplementation(actual.useAssets);
    } else {
      const actual = await vi.importActual<typeof UseAssetClassesModule>(
        "@/api/useAssetClasses",
      );
      useAssetClassesMock.mockImplementation(actual.useAssetClasses);
    }
    renderAssets("/assets?tab=" + tab + "&sort=bad");
    const other = tab === "assets" ? "Classes" : "Assets";
    await user.click(screen.getByRole("button", { name: other }));
    expect(screen.getByRole("button", { name: "Refresh" })).toBeEnabled();
  },
);

it("gives the assets table the whole width", () => {
  renderAssets();
  expect(screen.getByRole("main").firstElementChild).not.toHaveClass(
    "max-w-[var(--content-max)]",
  );
});
