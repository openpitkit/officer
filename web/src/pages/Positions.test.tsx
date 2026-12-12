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

import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  errorResponse,
  jsonResponse,
  limitedAccountVisibility,
  makeApi,
  renderWithApi as render,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import { deferred } from "@/test/deferred";
import { DEFAULT_SEARCH_DEBOUNCE_MS } from "@/lib/useDebounce";
import {
  chooseDialogOption,
  confirmRefusedSegment,
  filterSetShare,
  shareLinkParams,
  shareLinkUrl,
  skeletonColumns,
  reopenFilterLink,
  storeDecimals,
} from "@/test/pageHelpers";
import { I18nextProvider } from "react-i18next";
import { useState } from "react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Account,
  Adjustment,
  Balance,
  BalanceListFilters,
  BusinessCsvEntity,
  BusinessCsvExportFilters,
  Group,
} from "@/api/types";
import type { PollingResult } from "@/api/usePolling";
import { useAccounts } from "@/api/useAccounts";
import { useAdjustmentsPage } from "@/api/useAdjustments";
import { useBalancesPage } from "@/api/useBalances";
import { SidebarProvider } from "@/components/SidebarContext";
import {
  allowAllAuth,
  ApiError,
  AuthProvider,
  MAX_LIST_LIMIT,
  openReferencePageFeatures,
  unregisterRoute,
  type GlobalAdjustmentsFilter,
} from "@/framework";
import i18n from "@/i18n";
import { formatDate, formatTime } from "@/i18n/format";
import { setAccountScope } from "@/lib/accountScope";
import { GlobalAccountFilterProvider } from "@/lib/GlobalAccountFilterProvider";
import { ACTIVE_STATUS_QUERY } from "@/lib/orderStatus";
import { Positions } from "@/pages/Positions";
import { registerOfficerDefaults } from "@/register";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";

vi.mock("@/api/useAccounts", () => ({ useAccounts: vi.fn() }));
vi.mock("@/api/useAdjustments", () => ({ useAdjustmentsPage: vi.fn() }));
vi.mock("@/api/useBalances", () => ({ useBalancesPage: vi.fn() }));
// PreMigrationBackupBanner polls GET /database/pre-migration-backups.
vi.mock("@/api/usePreMigrationBackups", () => ({
  usePreMigrationBackups: () => ({
    load: { state: "ready", data: [], error: null },
    reload: () => {},
  }),
}));
// SensitiveDataBanner polls GET /credential-storage.
vi.mock("@/api/useCredentialStorage", () => ({
  useCredentialStorage: () => ({
    load: {
      state: "ready",
      data: {
        credentialsSealed: true,
        plaintextTradingKeys: false,
        plaintextMarketDataKeys: false,
      },
      error: null,
    },
    reload: () => {},
  }),
}));
vi.mock("@/api/useMarketData", () => ({
  useMarketData: () => ({
    load: { state: "ready", data: { restartRequired: false }, error: null },
    reload: () => {},
  }),
}));
vi.mock("@/components/TableControls", async () => {
  const actual = await vi.importActual<
    typeof import("@/components/TableControls")
  >("@/components/TableControls");
  const dialogs = await vi.importActual<
    typeof import("@/components/BusinessCsvDialogs")
  >("@/components/BusinessCsvDialogs");
  return {
    ...actual,
    CsvTransferMenu: ({
      exports,
    }: {
      exports?: {
        entity: BusinessCsvEntity;
        filters?: BusinessCsvExportFilters;
        label: string;
      }[];
    }) => (
      <>
        {exports?.map((item) => (
          <dialogs.BusinessCsvExportDialog
            key={`export-${item.entity}-${item.label}`}
            entity={item.entity}
            filters={item.filters}
            trigger={(open) => (
              <button type="button" onClick={open}>
                {item.label}
              </button>
            )}
          />
        ))}
      </>
    ),
  };
});
function ready<T>(data: T): PollingResult<T> {
  return { load: { state: "ready", data, error: null }, reload: vi.fn() };
}

function readyPage<T>(
  items: T[],
): PollingResult<{ items: T[]; total: number }> {
  return ready({ items, total: items.length });
}

const useAccountsMock = vi.mocked(useAccounts);
const useAdjustmentsMock = vi.mocked(useAdjustmentsPage);
const useBalancesMock = vi.mocked(useBalancesPage);
const createAdjustmentMock = vi.fn();
const setBalanceRealizedPnlMock = vi.fn();
const exportBusinessCsvMock = vi.fn();
const fetchAdjustmentsMock = vi.fn();
const fetchAssetsMock = vi.fn();
const fetchBalancesMock = vi.fn();
const fetchBalancesPageMock = vi.fn();
const fetchAccountsMock = vi.fn();
const fetchGroupsMock = vi.fn();

function lastBalanceFilters(): BalanceListFilters | undefined {
  const calls = useBalancesMock.mock.calls;
  return calls[calls.length - 1]?.[0];
}

function lastAdjustmentsFilter(): GlobalAdjustmentsFilter | undefined {
  const calls = useAdjustmentsMock.mock.calls;
  return calls[calls.length - 1]?.[0];
}

const proto = window.HTMLElement.prototype as HTMLElement & {
  hasPointerCapture?: (pointerId: number) => boolean;
  setPointerCapture?: (pointerId: number) => void;
};
proto.hasPointerCapture = () => false;
proto.setPointerCapture = () => {};
proto.scrollIntoView = () => {};

const account: Account = {
  status: "active",
  code: "Bucks McMoneyface",
  title: "Bucks McMoneyface",
  blocked: false,
  blockReason: "",
  blockSource: "none",
  accountBlocked: false,
  accountBlockReason: "",
  groupBlocked: false,
  groupBlockReason: "",
  group: "",
  notes: "",
  pnlHaltReason: "",
};

const balance: Balance = {
  shortProceeds: [],
  account: "Bucks McMoneyface",
  asset: "AAPL",
  available: "0",
  held: "0",
  incoming: "500",
  averageEntryPrice: "",
  realizedPnl: "0",
  realizedPnlHaltReason: "",
  unrealizedPnl: "",
  unrealizedPnlHaltReason: "",
  unrealizedPnlMissingQuotes: [],
  accountCurrency: "USD",
  accountArchived: false,
  updatedAt: "2026-06-24T16:41:52Z",
};

const group: Group = {
  code: "equity-desks",
  title: "Equity desks",
  blocked: false,
  blockReason: "",
  notes: "",
};

function acceptedAdjustment(request: Adjustment["request"]): Adjustment {
  const accepted: NonNullable<Adjustment["accepted"]> = {
    shortProceeds: [],
    balanceDelta: request.balance ? "600" : "",
    balanceResult: request.balance ? "600" : "",
    heldDelta: request.held ? "10" : "",
    heldResult: request.held ? "10" : "",
    incomingDelta: request.incoming ? "-50" : "",
    incomingResult: request.incoming ? "450" : "",
  };
  if (request.realizedPnl) {
    accepted.realizedPnlResult = { delta: "", result: request.realizedPnl };
  }
  return {
    id: "adj-alpha-10",
    account: "Bucks McMoneyface",
    at: "2026-06-24T16:42:00Z",
    source: "panel",
    asset: request.asset,
    status: "accepted",
    request,
    accepted,
  };
}

function acceptedHaltedAdjustment(
  request: Adjustment["request"],
  reason: string,
): Adjustment {
  const adjustment = acceptedAdjustment(request);
  return {
    ...adjustment,
    accepted: {
      ...adjustment.accepted!,
      realizedPnlHaltReason: reason,
    },
  };
}

function renderPositions(
  initialEntry = "/positions",
  auth?: RenderWithApiOptions["auth"],
  referencePageFeatures?: RenderWithApiOptions["referencePageFeatures"],
  page = <Positions />,
) {
  return render(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-test-theme" defaultMode="light">
        <DisplayPreferencesProvider
          densityStorageKey="pit-test-density"
          tradeStyleStorageKey="pit-test-style"
        >
          <MemoryRouter initialEntries={[initialEntry]}>
            <SidebarProvider>{page}</SidebarProvider>
            <LocationProbe />
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      auth,
      referencePageFeatures,
      api: {
        createAdjustment: createAdjustmentMock,
        setBalanceRealizedPnl: setBalanceRealizedPnlMock,
        exportBusinessCsv: exportBusinessCsvMock,
        fetchAccounts: fetchAccountsMock,
        fetchAdjustmentsPage: fetchAdjustmentsMock,
        fetchAssets: fetchAssetsMock,
        fetchBalances: fetchBalancesMock,
        fetchBalancesPage: fetchBalancesPageMock,
        fetchGroups: fetchGroupsMock,
      },
    },
  );
}

it("keeps an unlisted position account local", async () => {
  renderPositions("/positions", { visibility: limitedAccountVisibility });
  const input = screen.getByLabelText("Filter by account");
  fireEvent.change(input, { target: { value: "unlisted-account" } });

  await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalled());
  expect(input).toHaveValue("unlisted-account");
  expect(
    screen.getByRole("button", { name: /global account filter/i }),
  ).toBeDisabled();
});

function LocationProbe() {
  const { pathname, search } = useLocation();
  return (
    <output
      data-testid="location"
      data-pathname={pathname}
      data-search={search}
    />
  );
}

beforeEach(async () => {
  vi.clearAllMocks();
  registerOfficerDefaults(["orders"]);
  await i18n.changeLanguage("en");
  useAccountsMock.mockReturnValue(ready<Account[]>([account]));
  useAdjustmentsMock.mockReturnValue(readyPage<Adjustment>([]));
  useBalancesMock.mockReturnValue(readyPage<Balance>([balance]));
  createAdjustmentMock.mockImplementation(async (_account, body) =>
    acceptedAdjustment(body as unknown as Adjustment["request"]),
  );
  setBalanceRealizedPnlMock.mockImplementation(
    async (_account, body: { asset: string; realizedPnl: string }) => ({
      ...balance,
      asset: body.asset,
      realizedPnl: body.realizedPnl,
    }),
  );
  exportBusinessCsvMock.mockResolvedValue({
    blob: new Blob(["csv"]),
    filename: "positions.csv",
  });
  fetchAssetsMock.mockResolvedValue([
    { code: balance.asset, title: balance.asset, assetClass: "" },
  ]);
  fetchAdjustmentsMock.mockResolvedValue({ items: [], total: 0 });
  fetchAccountsMock.mockResolvedValue([account]);
  fetchGroupsMock.mockResolvedValue([group]);
  Object.defineProperty(URL, "createObjectURL", {
    configurable: true,
    value: vi.fn(() => "blob:positions-csv"),
  });
  Object.defineProperty(URL, "revokeObjectURL", {
    configurable: true,
    value: vi.fn(),
  });
  HTMLAnchorElement.prototype.click = () => {};
});

const invalidNumber =
  "Enter a number such as 1234.5: a point for decimals, no commas or spaces.";
const invalidDecimal =
  "Enter a number such as 0.5: a digit before and after the point, no commas or spaces.";

/** The field keeps `text` as typed and shows `message` once, in its own box. */
function expectRefusedText(
  field: HTMLElement,
  text: string,
  message = invalidNumber,
) {
  fireEvent.change(field, { target: { value: text } });
  expect(field).toHaveValue(text);
  expect(field).toHaveAccessibleDescription(message);
  expect(
    within(field.parentElement!.parentElement!).getAllByText(message),
  ).toHaveLength(1);
  fireEvent.keyDown(field, { key: "ArrowUp" });
  expect(field).toHaveValue(text);
}

describe("Positions video guides", () => {
  it("shows both balance guides above empty balances", async () => {
    useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    await act(async () => {
      renderPositions();
    });
    expect(screen.getByText("No balances")).toBeInTheDocument();
    for (const [name, id] of [
      ["Video: why Officer needs balances", "na6qjWOZodc"],
      ["Video: balances and cash movements", "6Dv9wQnFnRM"],
    ]) {
      expect(screen.getByRole("link", { name })).toHaveAttribute(
        "href",
        `https://www.youtube.com/watch?v=${id}`,
      );
    }
  });

  it("hides balance guides when a balance exists", async () => {
    await act(async () => {
      renderPositions();
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });

  it("keeps the pager and hides the empty state and guides on an empty page with a nonzero server total", async () => {
    useBalancesMock.mockImplementation((filters) =>
      ready({ items: filters?.offset ? [] : [balance], total: 101 }),
    );
    await act(async () => {
      renderPositions();
    });
    const user = userEvent.setup();
    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
    expect(lastBalanceFilters()?.offset).toBeGreaterThan(0);
    expect(screen.queryByText("No balances")).not.toBeInTheDocument();
    expect(
      screen.getAllByRole("button", { name: "Previous" })[0],
    ).toBeEnabled();
    expect(screen.queryAllByRole("link", { name: /^Video:/ })).toHaveLength(0);
  });

  it("shows the no-match state, not the seeding prompt, under a filter", async () => {
    useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    await act(async () => {
      renderPositions("/positions?account=zzz");
    });
    expect(screen.getByText("No matching balances")).toBeInTheDocument();
    expect(screen.queryByText("No balances")).not.toBeInTheDocument();
    expect(
      screen.queryByText(
        "Use Adjustment to set opening balances for an account and asset.",
      ),
    ).not.toBeInTheDocument();
  });

  it.each([
    ["positions", "availableMode=gt&availableMin=1"],
    ["history", "atMin=2026-01-01T12%3A00"],
  ])("keeps %s guides hidden when clearing a range", async (tab, filter) => {
    vi.useFakeTimers();
    try {
      useBalancesMock.mockImplementation((filters) =>
        readyPage<Balance>(filters?.availableMode ? [] : [balance]),
      );
      useAdjustmentsMock.mockImplementation((filters) =>
        readyPage<Adjustment>(
          filters?.atMode
            ? []
            : [
                acceptedAdjustment({
                  type: "deposit",
                  asset: "USD",
                  balance: { mode: "absolute", value: "10" },
                }),
              ],
        ),
      );
      await act(async () => {
        renderPositions(`/positions?tab=${tab}&${filter}`);
      });
      expect(screen.queryAllByRole("link", { name: /^Video:/ })).toHaveLength(
        0,
      );

      fireEvent.click(
        screen.getByRole("button", { name: /clear all filters/i }),
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(299);
      });
      if (tab === "positions") {
        expect(lastBalanceFilters()?.availableMode).toBe("gt");
        expect(screen.getByText("No matching balances")).toBeInTheDocument();
      } else {
        expect(lastAdjustmentsFilter()?.atMode).toBeUndefined();
        expect(screen.getByText("adj-alpha-10")).toBeVisible();
      }
      expect(screen.queryAllByRole("link", { name: /^Video:/ })).toHaveLength(
        0,
      );

      await act(async () => {
        await vi.advanceTimersByTimeAsync(1);
      });
      if (tab === "positions") {
        expect(lastBalanceFilters()?.availableMode).toBeUndefined();
        expect(screen.queryByText("No balances")).not.toBeInTheDocument();
      } else {
        expect(
          useAdjustmentsMock.mock.calls.at(-1)?.[0]?.atMode,
        ).toBeUndefined();
        expect(screen.queryByText("No adjustments")).not.toBeInTheDocument();
      }
      expect(screen.queryAllByRole("link", { name: /^Video:/ })).toHaveLength(
        0,
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    "asset=USD",
    "account=desk",
    "group=desk",
    "availableMode=gt&availableMin=1",
  ])("hides balance guides with filter %s", async (filter) => {
    useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    await act(async () => {
      renderPositions(`/positions?${filter}`);
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });

  it("shows only the cash movements guide above empty history", async () => {
    await act(async () => {
      renderPositions("/positions?tab=history");
    });
    expect(screen.getByText("No adjustments")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Video: balances and cash movements" }),
    ).toHaveAttribute("href", "https://www.youtube.com/watch?v=6Dv9wQnFnRM");
    expect(
      screen.queryByRole("link", { name: "Video: why Officer needs balances" }),
    ).not.toBeInTheDocument();
  });

  it("hides history guides when an adjustment exists", async () => {
    useAdjustmentsMock.mockReturnValue(
      readyPage([
        acceptedAdjustment({
          type: "deposit",
          asset: "USD",
          balance: { mode: "absolute", value: "10" },
        }),
      ]),
    );
    await act(async () => {
      renderPositions("/positions?tab=history");
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });

  it.each([
    "asset=USD",
    "account=desk",
    "source=mcp",
    "type=deposit",
    "status=rejected",
    "id=movement-1",
    "atMin=2026-01-01T12%3A00",
  ])("hides history guides with filter %s", async (filter) => {
    await act(async () => {
      renderPositions(`/positions?tab=history&${filter}`);
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });

  it.each(["positions", "history"])(
    "hides %s guides when stale",
    async (tab) => {
      const stale = {
        load: {
          state: "ready" as const,
          data: { items: [], total: 0 },
          error: "Offline",
        },
        reload: vi.fn(),
      };
      useBalancesMock.mockReturnValue(stale);
      useAdjustmentsMock.mockReturnValue(stale);
      await act(async () => {
        renderPositions(`/positions?tab=${tab}`);
      });
      expect(
        screen.queryByRole("link", { name: /^Video:/ }),
      ).not.toBeInTheDocument();
    },
  );

  it.each([
    ["positions", "loading"],
    ["positions", "error"],
    ["history", "loading"],
    ["history", "error"],
  ])("hides %s guides while %s", async (tab, state) => {
    const poll = {
      load:
        state === "loading"
          ? { state: "loading" as const, data: null, error: null }
          : { state: "error" as const, data: null, error: "Offline" },
      reload: vi.fn(),
    };
    useBalancesMock.mockReturnValue(poll);
    useAdjustmentsMock.mockReturnValue(poll);
    await act(async () => {
      renderPositions(`/positions?tab=${tab}`);
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });
});

describe("Positions shown decimals", () => {
  const long: Balance = {
    ...balance,
    available: "1.5",
    held: "2.98765",
    incoming: "1234.98765",
    averageEntryPrice: "185.98765",
    realizedPnl: "12.98765",
    unrealizedPnl: "-0.00001",
    shortProceeds: [
      { currency: "EUR", amount: "7.98765", costBasis: "8.98765" },
    ],
  };
  const historyRow: Adjustment = {
    ...acceptedAdjustment({
      type: "deposit",
      asset: "AAPL",
      balance: { mode: "delta", value: "1.98765" },
      held: { mode: "absolute", value: "2.5" },
      incoming: { mode: "delta", value: "3.98765" },
      averageEntryPrice: "185.98765",
      realizedPnl: "12.5",
      shortProceeds: {
        currency: "EUR",
        amount: { mode: "delta", value: "4.98765" },
        costBasis: "5.98765",
      },
    }),
    accepted: {
      shortProceeds: [
        {
          currency: "EUR",
          delta: "4.98765",
          result: "6.98765",
          costBasis: "7.98765",
        },
      ],
      balanceDelta: "1.98765",
      balanceResult: "8.98765",
      heldDelta: "0.5",
      heldResult: "2.5",
      incomingDelta: "3.98765",
      incomingResult: "9.98765",
      realizedPnlResult: { delta: "", result: "12.5" },
    },
  };

  it("cuts and pads every amount of a position, and the panel stays full", async () => {
    storeDecimals(2);
    useBalancesMock.mockReturnValue(readyPage<Balance>([long]));
    renderPositions();
    expect(screen.getByRole("button", { name: "Decimals: 2" })).toBeVisible();
    const open = screen.getByRole("button", {
      name: /open adjustment panel for bucks mcmoneyface aapl/i,
    });
    const row = within(open.closest("tr")!);
    const exactText = { normalizer: (value: string) => value };
    for (const value of [
      "1.50",
      "2.98",
      "1\u202f234.98",
      "185.98",
      "+12.98",
      "-0.00",
      "7.98",
      "8.98",
    ]) {
      expect(row.getByText(value, exactText)).toBeVisible();
    }

    await userEvent.setup().click(open);
    const panel = within(screen.getByRole("region", { name: "Adjustment" }));
    for (const value of ["1.5", "2.98765", "1\u202f234.98765", "+12.98765"]) {
      expect(panel.getByText(value, exactText)).toBeVisible();
    }
  });

  it("cuts and pads the request and the outcome of a history row", () => {
    storeDecimals(2);
    useAdjustmentsMock.mockReturnValue(readyPage([historyRow]));
    renderPositions("/positions?tab=history");
    expect(screen.getByRole("button", { name: "Decimals: 2" })).toBeVisible();
    expect(
      screen.getByRole("cell", {
        name: "balance Δ1.98 · held =2.50 · incoming Δ3.98 · avg 185.98 · Short proceeds EUR delta 4.98 · Short proceeds cost 5.98 · realized P&L =12.50",
      }),
    ).toBeVisible();
    expect(
      screen.getByRole("cell", {
        name: "EUR Δ4.98 → 6.98 · Short proceeds cost 7.98 · balance Δ1.98 → 8.98 · held 2.50 · incoming Δ3.98 → 9.98 · realized P&L 12.50",
      }),
    ).toBeVisible();
  });

  it("drops the closing zeros of P&L in single-account mode whatever is chosen", () => {
    storeDecimals(4);
    setAccountScope({
      accounts: false,
      account: long.account,
      accountPnlReset: false,
    });
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([{ ...long, realizedPnl: "12.5" }]),
    );
    renderPositions();
    const row = within(
      screen
        .getByRole("button", { name: /open adjustment panel for aapl/i })
        .closest("tr")!,
    );
    expect(row.getByText("+12.5")).toBeVisible();
    expect(row.getByText("-0")).toBeVisible();
    expect(row.getByText("1.5000")).toBeVisible();
  });
});

describe("Positions adjustment panel", () => {
  it("groups current and result values while keeping adjustment inputs raw", async () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          available: "5100.00",
          held: "1200.00",
          incoming: "1500.00",
          averageEntryPrice: "1185.25",
          realizedPnl: "1042.10",
        },
      ]),
    );
    renderPositions();
    await userEvent.setup().click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );
    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    const exactText = { normalizer: (value: string) => value };
    for (const value of ["5\u202f100.00", "1\u202f200.00", "1\u202f500.00"]) {
      expect(scope.getByText(value, exactText)).toBeVisible();
    }

    for (const [label, raw, displayed] of [
      ["Available adjustment amount", "6100.00", "6\u202f100.00"],
      ["Held adjustment amount", "2200.00", "2\u202f200.00"],
      ["Incoming adjustment amount", "2500.00", "2\u202f500.00"],
      ["Average entry price (optional)", "+2185.25", "+2\u202f185.25"],
      ["Realized P&L", "2042.10", "+2\u202f042.10"],
    ]) {
      const input = scope.getByLabelText(label);
      fireEvent.change(input, { target: { value: raw } });
      expect(input).toHaveValue(raw);
      expect(scope.getByText(displayed, exactText)).toBeVisible();
    }
  });

  it("returns focus to the opener when the panel closes from within", async () => {
    const user = userEvent.setup();
    renderPositions();

    const opener = screen.getByRole("button", {
      name: /open adjustment panel for bucks mcmoneyface aapl/i,
    });
    await user.click(opener);

    const panel = screen.getByRole("region", { name: "Adjustment" });
    expect(panel).toHaveFocus();

    await user.click(within(panel).getByRole("button", { name: "Cancel" }));

    expect(opener).toHaveFocus();
  });

  it("does not move focus back when it left the adjustment panel", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const outsideControl = screen.getByRole("button", {
      name: /open new adjustment panel/i,
    });
    outsideControl.focus();
    fireEvent.click(within(panel).getByRole("button", { name: "Cancel" }));

    expect(outsideControl).toHaveFocus();
  });

  it("cancels after closing an open identity autocomplete", async () => {
    const user = userEvent.setup();
    renderPositions();

    const draftRow = screen
      .getAllByRole("row")
      .find((row) => row.textContent?.includes("New position"));
    const openPanel = () =>
      user.click(
        within(draftRow!).getByRole("button", {
          name: /open new adjustment panel/i,
        }),
      );

    await openPanel();
    let panel = screen.getByRole("region", { name: "Adjustment" });
    const accountInput = within(panel).getByLabelText("Account");
    await user.type(accountInput, "B");
    await screen.findByRole("option", { name: "Bucks McMoneyface" });
    expect(accountInput).toHaveAttribute("aria-expanded", "true");

    await user.keyboard("{Escape}");
    expect(panel).toBeInTheDocument();
    expect(accountInput).toHaveAttribute("aria-expanded", "false");

    await user.keyboard("{Escape}");
    expect(
      screen.queryByRole("region", { name: "Adjustment" }),
    ).not.toBeInTheDocument();

    await openPanel();
    panel = screen.getByRole("region", { name: "Adjustment" });
    const bounds = within(panel).getByRole("button", {
      name: /bounds \(optional\)/i,
    });
    await user.click(bounds);
    bounds.focus();
    await user.keyboard("{Escape}");
    expect(
      screen.queryByRole("region", { name: "Adjustment" }),
    ).not.toBeInTheDocument();

    await openPanel();
    panel = screen.getByRole("region", { name: "Adjustment" });
    await user.click(within(panel).getByRole("button", { name: "Cancel" }));
    expect(
      screen.queryByRole("region", { name: "Adjustment" }),
    ).not.toBeInTheDocument();
    expect(createAdjustmentMock).not.toHaveBeenCalled();
  });

  it("opens from a balance row and submits the intended payload", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const scope = within(panel);

    expect(scope.getAllByText("500").length).toBeGreaterThan(0);
    expect(
      scope.getAllByRole("button", { name: /increase/i }).length,
    ).toBeGreaterThan(0);
    expect(
      scope.getAllByRole("button", { name: /decrease/i }).length,
    ).toBeGreaterThan(0);
    expect(scope.queryByLabelText("Lower")).not.toBeInTheDocument();

    // NumberStepper's own test covers keystroke drafts; this test checks the
    // payload, and typing each character re-renders the whole page.
    const enter = (field: HTMLElement, value: string) =>
      fireEvent.change(field, { target: { value } });
    enter(scope.getByLabelText("Available adjustment amount"), "600");
    enter(scope.getByLabelText("Held adjustment amount"), "10");
    enter(scope.getByLabelText("Incoming adjustment amount"), "-50");
    enter(scope.getByLabelText("Average entry price (optional)"), "142.50");
    enter(scope.getByLabelText("Realized P&L"), "-12.50");
    await user.click(
      scope.getByRole("button", { name: /bounds \(optional\)/i }),
    );
    enter(scope.getAllByLabelText("Lower")[0], "-100");
    enter(scope.getAllByLabelText("Upper")[0], "1000");

    expect(scope.getByLabelText("Average entry price (optional)")).toHaveValue(
      "142.50",
    );
    await user.click(scope.getByRole("button", { name: "Deposit" }));

    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));
    expect(scope.getByText("balance")).toBeInTheDocument();
    expect(scope.getAllByText("600").length).toBeGreaterThan(0);
    expect(scope.queryByText(/Δ600/)).not.toBeInTheDocument();
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "Bucks McMoneyface",
      {
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "absolute", value: "600" },
        held: { mode: "absolute", value: "10" },
        incoming: { mode: "absolute", value: "-50" },
        averageEntryPrice: "142.50",
        realizedPnl: "-12.50",
        balanceBounds: { lower: "-100", upper: "1000" },
      },
      "reject",
      "reject",
    );
    expect(setBalanceRealizedPnlMock).not.toHaveBeenCalled();
  });

  it("keeps the entered values and allows resubmit after a successful submit", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const scope = within(panel);

    await user.type(scope.getByLabelText("Available adjustment amount"), "600");
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));

    // The value stays put - no auto-reset - and the field is still editable.
    const amount = scope.getByLabelText("Available adjustment amount");
    expect(amount).toHaveValue("600");
    expect(amount).not.toBeDisabled();

    // The operator can tweak and submit again without reopening the panel.
    const submit = scope.getByRole("button", { name: /submit adjustment/i });
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(2));
  });

  it("disables adjustment submission while a numeric draft is invalid", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    const amount = scope.getByLabelText("Available adjustment amount");
    const submit = scope.getByRole("button", { name: /submit adjustment/i });
    await user.type(amount, "600");
    expect(submit).toBeEnabled();

    await user.clear(amount);
    await user.type(amount, ".");
    expect(amount).toHaveValue(".");
    expect(amount).toBeInvalid();
    expect(submit).toBeDisabled();
    expect(createAdjustmentMock).not.toHaveBeenCalled();
  });

  it("submits realized PnL through one adjustment request", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const scope = within(panel);
    await user.type(scope.getByLabelText("Realized P&L"), "-12.50");
    await user.click(scope.getByRole("button", { name: "Manual correction" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "Bucks McMoneyface",
      {
        type: "correction",
        asset: "AAPL",
        realizedPnl: "-12.50",
      },
      "reject",
      "reject",
    );
    expect(setBalanceRealizedPnlMock).not.toHaveBeenCalled();
    expect(scope.getByText("realized P&L")).toBeInTheDocument();
    expect(scope.getAllByText("-12.50").length).toBeGreaterThan(0);
  });

  it("shows an accepted PnL halt without a numeric result", async () => {
    const user = userEvent.setup();
    createAdjustmentMock.mockImplementationOnce(async (_account, body) =>
      acceptedHaltedAdjustment(
        body as unknown as Adjustment["request"],
        "missing_initial_pnl",
      ),
    );
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    await user.type(
      scope.getByLabelText("Average entry price (optional)"),
      "142.50",
    );
    await user.click(scope.getByRole("button", { name: "Manual correction" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    const warning = await scope.findByRole("note", {
      name: /authoritative initial P&L value is unavailable/i,
    });
    expect(warning.parentElement).toHaveClass(
      "border-[var(--warn)]",
      "bg-[var(--warn-dim)]",
    );
    expect(warning.parentElement).not.toHaveClass("border-[var(--ok)]");
    expect(
      within(warning.parentElement as HTMLElement).queryByText(
        /^realized P&L$/i,
      ),
    ).not.toBeInTheDocument();
  });

  it("does not reapply a delta adjustment through a second realized-PnL call on retry", async () => {
    const user = userEvent.setup();
    const appliedDeltas: string[] = [];
    createAdjustmentMock
      .mockRejectedValueOnce(new Error("temporary failure"))
      .mockImplementationOnce(async (_account, body) => {
        const request = body as unknown as Adjustment["request"];
        if (request.balance?.mode === "delta") {
          appliedDeltas.push(request.balance.value);
        }
        return acceptedAdjustment(request);
      });

    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const scope = within(panel);
    await user.click(scope.getByLabelText("Available adjustment mode"));
    await user.click(screen.getByRole("option", { name: "delta" }));
    await user.type(scope.getByLabelText("Available adjustment amount"), "25");
    await user.type(scope.getByLabelText("Realized P&L"), "-12.50");
    await user.click(scope.getByRole("button", { name: "Deposit" }));

    const submit = scope.getByRole("button", { name: /submit adjustment/i });
    await user.click(submit);
    expect(
      await scope.findByText(/Outcome unknown.*temporary failure/),
    ).toBeInTheDocument();

    await user.click(submit);
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(2));
    expect(setBalanceRealizedPnlMock).not.toHaveBeenCalled();
    expect(appliedDeltas).toEqual(["25"]);
    expect(createAdjustmentMock).toHaveBeenLastCalledWith(
      "Bucks McMoneyface",
      {
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "delta", value: "25" },
        realizedPnl: "-12.50",
      },
      "reject",
      "reject",
    );
  });

  it("clears a single amount field with its inline reset control", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    const amount = scope.getByLabelText("Available adjustment amount");
    await user.type(amount, "600");
    expect(amount).toHaveValue("600");

    // A clear control appears while the field has a value; one click clears it.
    const clears = scope.getAllByRole("button", { name: /clear field/i });
    await user.click(clears[0]!);
    expect(amount).toHaveValue("");
  });

  it("renders the draft row as a single spanning 'New position' cell without a copy button", async () => {
    const user = userEvent.setup();
    renderPositions();

    const draftRow = screen
      .getAllByRole("row")
      .find((r) => r.textContent?.includes("New position"));
    expect(draftRow).toBeDefined();
    // The label lives in one spanning cell; the only control is the adjust edit.
    const cells = within(draftRow!).getAllByRole("cell");
    expect(cells).toHaveLength(2);
    expect(
      within(draftRow!).queryByRole("button", { name: /copy/i }),
    ).not.toBeInTheDocument();
    expect(
      within(draftRow!).getByRole("button", {
        name: /open new adjustment panel/i,
      }),
    ).toBeInTheDocument();
    await user.click(
      within(draftRow!).getByRole("button", {
        name: /open new adjustment panel/i,
      }),
    );
    expect(
      screen.getByRole("region", { name: "Adjustment" }),
    ).toBeInTheDocument();
  });

  it("requires a non-zero amount before creating a position", async () => {
    const user = userEvent.setup();
    renderPositions();

    const draftRow = screen
      .getAllByRole("row")
      .find((r) => r.textContent?.includes("New position"));
    await user.click(
      within(draftRow!).getByRole("button", {
        name: /open new adjustment panel/i,
      }),
    );

    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    await user.type(scope.getByLabelText("Account"), "my");
    await user.type(scope.getByLabelText("Asset"), "AAPL");
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    const average = scope.getByLabelText(/average entry price/i);
    await user.type(average, "150");

    const submit = scope.getByRole("button", { name: /submit adjustment/i });
    expect(submit).toBeDisabled();
    await user.keyboard("{Enter}");
    expect(
      scope.getByText(
        "Enter a non-zero Available, Held, or Incoming value to create a position.",
      ),
    ).toBeInTheDocument();
    expect(createAdjustmentMock).not.toHaveBeenCalled();

    const amount = scope.getByLabelText("Available adjustment amount");
    await user.type(amount, "0");
    expect(submit).toBeDisabled();
    await user.clear(amount);
    await user.type(amount, "1");
    expect(submit).toBeEnabled();
  });

  it("leaves a refused amount to its field before the new-position amount rule", async () => {
    const user = userEvent.setup();
    renderPositions();

    const draftRow = screen
      .getAllByRole("row")
      .find((row) => row.textContent?.includes("New position"));
    await user.click(
      within(draftRow!).getByRole("button", {
        name: /open new adjustment panel/i,
      }),
    );

    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    await user.type(scope.getByLabelText("Account"), "my");
    await user.type(scope.getByLabelText("Asset"), "AAPL");
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    await user.type(scope.getByLabelText(/average entry price/i), "150{Enter}");
    const amountRule =
      "Enter a non-zero Available, Held, or Incoming value to create a position.";
    expect(scope.getByRole("alert")).toHaveTextContent(amountRule);

    const amount = scope.getByLabelText("Available adjustment amount");
    for (const [typed, message] of [
      [".", invalidNumber],
      ["5", invalidDecimal],
    ]) {
      await user.type(amount, `${typed}{Enter}`);
      expect(amount).toHaveAccessibleDescription(message);
      expect(screen.getAllByText(message)).toHaveLength(1);
      expect(scope.queryByRole("alert")).not.toBeInTheDocument();
      expect(screen.queryByText(amountRule)).not.toBeInTheDocument();
    }
    expect(createAdjustmentMock).not.toHaveBeenCalled();

    await user.clear(amount);
    await user.type(amount, "0.5");
    expect(screen.queryByText(invalidDecimal)).not.toBeInTheDocument();
    expect(scope.queryByRole("alert")).not.toBeInTheDocument();
    expect(
      scope.getByRole("button", { name: /submit adjustment/i }),
    ).toBeEnabled();
  });

  it("leaves a refusal on submit to the closed bounds or the result that marks it", async () => {
    const user = userEvent.setup();
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([{ ...balance, available: "unreadable" }]),
    );
    renderPositions();
    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );
    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    const amount = scope.getByLabelText("Available adjustment amount");
    const expectOnlyMarksAfterEnter = (marks: number) => {
      fireEvent.keyDown(amount, { key: "Enter" });
      expect(scope.getAllByText("Invalid decimal")).toHaveLength(marks);
      expect(scope.queryByRole("alert")).toBeNull();
      expect(scope.queryByText(invalidDecimal)).toBeNull();
      expect(createAdjustmentMock).not.toHaveBeenCalled();
    };
    const bounds = scope.getByRole("button", { name: /bounds/i });
    await user.click(bounds);
    const lower = scope.getAllByLabelText("Lower")[0];
    fireEvent.change(lower, { target: { value: "1,5" } });
    await user.click(bounds);
    expect(lower).not.toBeInTheDocument();
    expect(bounds).toHaveTextContent("Invalid decimal");
    expectOnlyMarksAfterEnter(1);

    await user.click(scope.getByLabelText("Available adjustment mode"));
    await user.click(screen.getByRole("option", { name: "delta" }));
    fireEvent.change(amount, { target: { value: "1" } });
    expect(amount).not.toHaveAttribute("aria-invalid");
    expectOnlyMarksAfterEnter(2);

    await user.click(bounds);
    fireEvent.change(scope.getAllByLabelText("Lower")[0], {
      target: { value: "1.5" },
    });
    expect(bounds).not.toHaveTextContent("Invalid decimal");
    expectOnlyMarksAfterEnter(1);
  });

  it("keeps refused texts of the panel and sends nothing until each is corrected", async () => {
    const user = userEvent.setup();
    renderPositions();
    const scope = within(await openDraftPanel(user));
    await user.type(scope.getByLabelText("Account"), "my");
    await user.type(scope.getByLabelText("Asset"), "AAPL");
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    await user.click(
      scope.getByRole("button", { name: /adjustment bounds|bounds/i }),
    );
    const submit = scope.getByRole("button", { name: /submit adjustment/i });
    const available = scope.getByLabelText("Available adjustment amount");
    fireEvent.change(available, { target: { value: "1" } });
    expect(submit).toBeEnabled();

    const fields = [
      available,
      scope.getByLabelText("Held adjustment amount"),
      scope.getByLabelText("Incoming adjustment amount"),
      scope.getByLabelText(/average entry price/i),
      scope.getByRole("textbox", { name: /realized P&L/i }),
      ...scope.getAllByLabelText("Lower"),
      ...scope.getAllByLabelText("Upper"),
    ];
    expect(fields).toHaveLength(11);
    for (const [index, field] of fields.entries()) {
      for (const text of ["1e3", "1,234.50", " 20", " "]) {
        expectRefusedText(field, text);
        expect(submit).toBeDisabled();
      }
      expectRefusedText(field, ".5", invalidDecimal);
      expect(submit).toBeDisabled();
      fireEvent.keyDown(field, { key: "Enter" });
      expect(createAdjustmentMock).not.toHaveBeenCalled();
      expect(screen.getAllByText(invalidDecimal)).toHaveLength(1);
      fireEvent.change(field, { target: { value: `${index + 1}.50` } });
      expect(screen.queryByText(invalidDecimal)).toBeNull();
      expect(scope.queryByRole("alert")).toBeNull();
      expect(submit).toBeEnabled();
    }
    await user.click(submit);
    await waitFor(() =>
      expect(createAdjustmentMock).toHaveBeenCalledExactlyOnceWith(
        "my",
        {
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "absolute", value: "1.50" },
          held: { mode: "absolute", value: "2.50" },
          incoming: { mode: "absolute", value: "3.50" },
          averageEntryPrice: "4.50",
          realizedPnl: "5.50",
          balanceBounds: { lower: "6.50", upper: "9.50" },
          heldBounds: { lower: "7.50", upper: "10.50" },
          incomingBounds: { lower: "8.50", upper: "11.50" },
        },
        "reject",
        "reject",
      ),
    );
  });

  it("shows no result for a refused amount instead of calling it no change", async () => {
    const user = userEvent.setup();
    renderPositions();
    const scope = within(await openDraftPanel(user));
    const available = scope.getByLabelText("Available adjustment amount");
    const row = within(available.closest<HTMLElement>(".grid")!);
    const result = row.getByText("Result").nextElementSibling;
    expect(result).toHaveTextContent("No change");
    expectRefusedText(available, "1e3");
    expect(result).toHaveTextContent(/^-$/);
    fireEvent.change(available, { target: { value: "1000" } });
    expect(result).toHaveTextContent(/^1\s000$/);
  });

  it("keeps draft values after submit and clears them with reset all", async () => {
    const user = userEvent.setup();
    renderPositions();

    const draftRow = screen
      .getAllByRole("row")
      .find((r) => r.textContent?.includes("New position"));
    await user.click(
      within(draftRow!).getByRole("button", {
        name: /open new adjustment panel/i,
      }),
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const scope = within(panel);
    const resetAll = scope.getByRole("button", { name: /reset all/i });
    expect(resetAll).toBeDisabled();

    const account = scope.getByLabelText("Account");
    const asset = scope.getByLabelText("Asset");
    const amount = scope.getByLabelText("Available adjustment amount");

    const deposit = scope.getByRole("button", { name: "Deposit" });

    await user.type(account, "my");
    await user.type(asset, "AAPL");
    await user.type(amount, "600");
    await user.click(deposit);
    expect(resetAll).toBeEnabled();

    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "my",
      {
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "absolute", value: "600" },
      },
      "reject",
      "reject",
    );
    expect(account).toHaveValue("my");
    expect(asset).toHaveValue("AAPL");
    expect(amount).toHaveValue("600");
    expect(deposit).toHaveAttribute("aria-pressed", "true");

    await user.click(resetAll);
    expect(account).toHaveValue("");
    expect(asset).toHaveValue("");
    expect(amount).toHaveValue("");
    expect(deposit).toHaveAttribute("aria-pressed", "false");
    expect(resetAll).toBeDisabled();
    expect(
      scope.getByRole("button", { name: /submit adjustment/i }),
    ).toBeDisabled();
  });

  it("offers to create a missing account from the new-position adjustment", async () => {
    const user = userEvent.setup();
    createAdjustmentMock.mockRejectedValueOnce(
      new ApiError(
        "missing AAPL",
        "asset_missing",
        404,
        undefined,
        undefined,
        "AAPL",
      ),
    );
    createAdjustmentMock
      .mockRejectedValueOnce(
        new ApiError(
          'adjustment: account "fresh-account" does not exist',
          "account_missing",
          404,
          undefined,
          "fresh-account",
        ),
      )
      .mockImplementationOnce(async (_account, body) =>
        acceptedAdjustment(body as unknown as Adjustment["request"]),
      );
    renderPositions();

    const draftRow = screen
      .getAllByRole("row")
      .find((row) => row.textContent?.includes("New position"));
    await user.click(
      within(draftRow!).getByRole("button", {
        name: /open new adjustment panel/i,
      }),
    );
    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    await user.type(scope.getByLabelText("Account"), "fresh-account");
    await user.type(scope.getByLabelText("Asset"), "AAPL");
    await user.type(scope.getByLabelText("Available adjustment amount"), "10");
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    expect(await screen.findByRole("alertdialog")).toHaveTextContent("AAPL");
    await user.click(screen.getByRole("button", { name: "Create asset" }));
    const confirmDialog = await screen.findByRole("alertdialog", {
      name: "Account does not exist",
    });
    expect(createAdjustmentMock).toHaveBeenNthCalledWith(
      1,
      "fresh-account",
      {
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "absolute", value: "10" },
      },
      "reject",
      "reject",
    );

    await user.click(
      within(confirmDialog).getByRole("button", {
        name: "Create account and continue",
      }),
    );
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(3));
    expect(createAdjustmentMock).toHaveBeenNthCalledWith(
      3,
      "fresh-account",
      {
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "absolute", value: "10" },
      },
      "create",
      "create",
    );
    const [account, body] = createAdjustmentMock.mock.calls[0];
    expect(createAdjustmentMock.mock.calls).toEqual([
      [account, body, "reject", "reject"],
      [account, body, "reject", "create"],
      [account, body, "create", "create"],
    ]);
  });

  it("refuses to submit without a type and sends the chosen one", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    expect(
      within(scope.getByRole("group", { name: "Type" })).queryAllByRole(
        "button",
        { pressed: true },
      ),
    ).toHaveLength(0);
    await user.type(scope.getByLabelText("Available adjustment amount"), "600");
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    expect(scope.getByRole("alert")).toHaveTextContent(
      "Choose the adjustment type.",
    );
    expect(createAdjustmentMock).not.toHaveBeenCalled();

    await user.click(scope.getByRole("button", { name: "Withdrawal" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "Bucks McMoneyface",
      {
        type: "withdrawal",
        asset: "AAPL",
        balance: { mode: "absolute", value: "600" },
      },
      "reject",
      "reject",
    );
  });

  it("opens the draft panel from the page action with current filters", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?account=Bucks%20McMoneyface");

    await user.type(screen.getByLabelText("Filter by asset"), "AAPL");
    await user.click(screen.getByRole("button", { name: /apply filters/i }));
    await user.click(
      screen.getAllByRole("button", { name: /^adjustment$/i })[0],
    );

    expect(screen.getByLabelText("Account")).toHaveValue("Bucks McMoneyface");
    expect(screen.getByLabelText("Asset")).toHaveValue("AAPL");
  });

  it("does not reset an open draft panel when filters change later", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?account=Bucks%20McMoneyface");

    await user.click(
      screen.getAllByRole("button", { name: /^adjustment$/i })[0],
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const accountInput = within(panel).getByLabelText("Account");
    const assetInput = within(panel).getByLabelText("Asset");
    expect(accountInput).toHaveValue("Bucks McMoneyface");
    expect(assetInput).toHaveValue("");

    await user.type(assetInput, "MSFT");
    await user.clear(screen.getByLabelText("Filter by account"));
    await user.type(screen.getByLabelText("Filter by account"), "desk-beta");
    await user.clear(screen.getByLabelText("Filter by asset"));
    await user.type(screen.getByLabelText("Filter by asset"), "AAPL");
    await user.click(screen.getByRole("button", { name: /apply filters/i }));

    expect(accountInput).toHaveValue("Bucks McMoneyface");
    expect(assetInput).toHaveValue("MSFT");
  });

  it("keeps an open draft panel when a new balance appears after reload", async () => {
    const user = userEvent.setup();
    useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    renderPositions();

    await user.click(
      screen.getAllByRole("button", { name: /^adjustment$/i })[0],
    );

    let panel = screen.getByRole("region", { name: "Adjustment" });
    await user.type(within(panel).getByLabelText("Account"), "my");
    await user.type(within(panel).getByLabelText("Asset"), "AAPL");
    await user.type(
      within(panel).getByLabelText("Available adjustment amount"),
      "600",
    );

    useBalancesMock.mockReturnValue(readyPage<Balance>([balance]));
    await user.type(screen.getByLabelText("Filter by asset"), "MSFT");

    panel = screen.getByRole("region", { name: "Adjustment" });
    expect(within(panel).getByLabelText("Account")).toHaveValue("my");
    expect(within(panel).getByLabelText("Asset")).toHaveValue("AAPL");
    expect(
      within(panel).getByLabelText("Available adjustment amount"),
    ).toHaveValue("600");
  });

  it("shows empty balances as the empty state alone, and the draft without it", async () => {
    const user = userEvent.setup();
    useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    renderPositions();

    expect(screen.getByText("No balances")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByText("New position")).not.toBeInTheDocument();

    await user.click(
      screen.getAllByRole("button", { name: /^adjustment$/i }).at(-1)!,
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    expect(screen.queryByText("No balances")).not.toBeInTheDocument();
    expect(screen.getByRole("table")).toBeInTheDocument();

    await user.click(within(panel).getByRole("button", { name: "Close" }));

    expect(screen.getByText("No balances")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("suggests known accounts and assets inside the draft panel", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getAllByRole("button", { name: /^adjustment$/i })[0],
    );

    const panel = screen.getByRole("region", { name: "Adjustment" });
    const accountInput = within(panel).getByLabelText("Account");
    const assetInput = within(panel).getByLabelText("Asset");

    await user.clear(accountInput);
    await user.type(accountInput, "Bu");
    await user.click(
      await screen.findByRole("option", { name: "Bucks McMoneyface" }),
    );
    expect(accountInput).toHaveValue("Bucks McMoneyface");

    await user.type(assetInput, "AA");
    await user.click(await screen.findByRole("option", { name: "AAPL" }));
    expect(assetInput).toHaveValue("AAPL");
  });

  it("reports an asset-suggestion lookup failure until a later lookup succeeds", async () => {
    const user = userEvent.setup();
    const error = new Error("asset lookup failed");
    const consoleError = vi
      .spyOn(console, "error")
      .mockImplementation(() => {});
    // The lookup fails for the query typed below, not for the first call: a
    // slow machine also looks up "A" while "AA" is being typed.
    fetchAssetsMock.mockImplementation(async ({ code }: { code: string }) => {
      if (code === "AA") {
        throw error;
      }
      return [];
    });
    renderPositions();

    await user.click(
      screen.getAllByRole("button", { name: /^adjustment$/i })[0],
    );
    const panel = screen.getByRole("region", { name: "Adjustment" });
    const asset = within(panel).getByLabelText("Asset");
    await user.type(asset, "AA");

    await waitFor(() => expect(consoleError).toHaveBeenCalledWith(error));
    expect(
      await within(panel).findByText("Asset suggestions could not be loaded."),
    ).toBeInTheDocument();

    await user.type(asset, "P");
    await waitFor(() =>
      expect(
        within(panel).queryByText("Asset suggestions could not be loaded."),
      ).not.toBeInTheDocument(),
    );
    consoleError.mockRestore();
  });
});

describe("Positions business CSV", () => {
  it("applies advanced position filters only after apply", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    await user.type(within(dialog).getAllByPlaceholderText("Value")[0], "10");

    expect(lastBalanceFilters()).not.toEqual(
      expect.objectContaining({ availableMin: "10" }),
    );
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();

    await user.click(
      within(dialog).getByRole("button", {
        name: /apply advanced filter/i,
      }),
    );

    await waitFor(() =>
      expect(lastBalanceFilters()).toEqual(
        expect.objectContaining({
          availableMode: "eq",
          availableMin: "10",
        }),
      ),
    );
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    expect(screen.getByText(/available: Equals 10/i)).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: "Remove all advanced filters" }),
    );
    expect(screen.queryByText(/available: Equals 10/i)).not.toBeInTheDocument();
  });

  it("maps less-than position ranges to the max query bound", async () => {
    renderPositions(
      "/positions?availableMode=lt&availableMin=10&availableMax=99",
    );

    await waitFor(() =>
      expect(lastBalanceFilters()).toEqual(
        expect.objectContaining({
          availableMode: "lt",
          availableMax: "10",
        }),
      ),
    );
  });

  it("disables advanced position filters while a numeric value is invalid", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    const available = within(dialog).getAllByPlaceholderText("Value")[0];
    await user.type(available, ".");

    expect(
      within(dialog).getByRole("button", {
        name: /apply advanced filter/i,
      }),
    ).toBeDisabled();

    expect(
      screen.getByRole("dialog", { name: /more filters/i }),
    ).toBeInTheDocument();
    expect(available).toBeInvalid();
    expect(available).toHaveProperty("validationMessage", invalidNumber);
    expect(within(dialog).getAllByText(invalidNumber)).toHaveLength(1);
    expect(lastBalanceFilters()).not.toEqual(
      expect.objectContaining({
        availableMode: "eq",
        availableMin: expect.any(String),
      }),
    );
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
  });

  // Value inputs share the "Value" placeholder, so the advanced dialog's rows
  // are addressed by their order: available, held, incoming, avg entry price,
  // realized PnL, updated.
  it.each([
    [
      "avg entry price",
      3,
      /currency for the avg entry price threshold/i,
      {
        averageEntryPriceMode: "eq",
        averageEntryPriceMin: "10",
        averageEntryPriceCurrency: "USD",
      },
    ],
    [
      "realized P&L",
      4,
      /currency for the realized P&L threshold/i,
      {
        realizedPnlMode: "eq",
        realizedPnlMin: "10",
        realizedPnlCurrency: "USD",
      },
    ],
  ])(
    "blocks a %s threshold until it names a currency, then sends both",
    async (_label, valueIndex, currencyLabel, expected) => {
      const user = userEvent.setup();
      renderPositions();

      await user.click(screen.getByRole("button", { name: /more filters/i }));
      const dialog = screen.getByRole("dialog", { name: /more filters/i });
      const field = within(dialog).getAllByPlaceholderText("Value")[valueIndex];
      await user.type(field, "10");

      // The threshold is set but carries no unit: it cannot be compared
      // against a column each account keeps in its own currency.
      const currency = within(dialog).getByRole("combobox", {
        name: currencyLabel,
      });
      expect(currency).toBeInvalid();
      expect(
        within(dialog).getByText(
          /select the currency the threshold is given in/i,
        ),
      ).toBeInTheDocument();
      expect(
        within(dialog).getByRole("button", { name: /apply advanced filter/i }),
      ).toBeDisabled();

      await user.type(currency, "USD");

      expect(currency).not.toBeInvalid();
      expect(
        within(dialog).queryByText(
          /Only positions held in this account currency are compared/i,
        ),
      ).not.toBeInTheDocument();
      await user.click(
        within(dialog).getByRole("button", { name: /apply advanced filter/i }),
      );
      await waitFor(() =>
        expect(lastBalanceFilters()).toEqual(expect.objectContaining(expected)),
      );
    },
  );

  it("drops a denominated threshold without its currency from a shared link", async () => {
    // A link can carry a threshold whose currency was dropped. Ignore it
    // completely rather than showing a condition the backend never receives.
    renderPositions("/positions?realizedPnlMode=gt&realizedPnlMin=50");

    await waitFor(() => expect(lastBalanceFilters()).toBeDefined());
    expect(lastBalanceFilters()).not.toEqual(
      expect.objectContaining({ realizedPnlMode: "gt" }),
    );
    expect(lastBalanceFilters()).not.toEqual(
      expect.objectContaining({ realizedPnlMin: expect.any(String) }),
    );
    expect(
      screen.queryByText(/realized P&L: Greater than 50/i),
    ).not.toBeInTheDocument();
  });

  it("restores a denominated threshold and its currency from a shared link", async () => {
    renderPositions(
      "/positions?realizedPnlMode=gt&realizedPnlMin=50&realizedPnlCurrency=EUR",
    );

    await waitFor(() =>
      expect(lastBalanceFilters()).toEqual(
        expect.objectContaining({
          realizedPnlMode: "gt",
          realizedPnlMin: "50",
          realizedPnlCurrency: "EUR",
        }),
      ),
    );
    expect(
      screen.getByText(/realized P&L: Greater than 50 EUR/i),
    ).toBeInTheDocument();
  });

  it("suggests known groups while typing the group filter", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.type(screen.getByLabelText("Filter by group"), "equ");

    await user.click(
      await screen.findByRole("option", { name: "equity-desks" }),
    );
    await waitFor(() =>
      expect(lastBalanceFilters()).toEqual(
        expect.objectContaining({ groupCode: "equity-desks" }),
      ),
    );
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.getByLabelText("Filter by group")).toHaveValue("");
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
  });

  it("applies identity position filters when Enter is pressed", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.type(screen.getByLabelText("Filter by account"), "desk-alpha");
    expect(lastBalanceFilters()).not.toEqual(
      expect.objectContaining({ account: "desk-alpha" }),
    );
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(lastBalanceFilters()).toEqual(
        expect.objectContaining({ account: "desk-alpha" }),
      ),
    );
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.getByLabelText("Filter by account")).toHaveValue("");
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
  });

  it("exports positions with account, group, and asset filters", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.type(screen.getByLabelText("Filter by account"), "desk-alpha");
    await user.type(screen.getByLabelText("Filter by group"), "equity-desks");
    await user.type(screen.getByLabelText("Filter by asset"), "AAPL");
    await user.click(screen.getByRole("button", { name: /apply filters/i }));
    await user.click(
      screen.getByRole("button", { name: /export positions csv/i }),
    );
    await user.click(screen.getByRole("button", { name: /^export$/i }));

    await waitFor(() => expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1));
    expect(exportBusinessCsvMock).toHaveBeenCalledWith(
      expect.objectContaining({
        entity: "positions",
        filters: {
          account: "desk-alpha",
          asset: "AAPL",
          groupCode: "equity-desks",
        },
      }),
    );
  });

  it("omits the history export when the host disables CSV", () => {
    renderPositions("/positions?tab=history", undefined, {
      ...openReferencePageFeatures,
      csv: false,
    });
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(true);
    expect(
      screen.queryByRole("button", { name: /export history csv/i }),
    ).toBeNull();
  });

  it.each([1, 2])(
    "abandons a delayed history page %i when the caller changes",
    async (delayedPage) => {
      function ScopedPositions() {
        const [user, setUser] = useState({ id: "first" });
        return (
          <AuthProvider value={{ ...allowAllAuth, user }}>
            <button onClick={() => setUser({ id: "second" })}>
              Switch caller
            </button>
            <GlobalAccountFilterProvider>
              <Positions />
            </GlobalAccountFilterProvider>
          </AuthProvider>
        );
      }

      const row = acceptedAdjustment({ type: "deposit", asset: "AAPL" });
      const pending = deferred<{ items: Adjustment[]; total: number }>();
      if (delayedPage === 2) {
        fetchAdjustmentsMock.mockResolvedValueOnce({ items: [row], total: 2 });
      }
      fetchAdjustmentsMock.mockReturnValueOnce(pending.promise);
      renderPositions(
        "/positions?tab=history",
        undefined,
        undefined,
        <ScopedPositions />,
      );
      await act(async () => {
        fireEvent.click(
          screen.getByRole("button", { name: /export history csv/i }),
        );
      });
      expect(fetchAdjustmentsMock).toHaveBeenCalledTimes(delayedPage);
      const signal = fetchAdjustmentsMock.mock.calls[delayedPage - 1][1];
      expect(signal.aborted).toBe(false);
      fireEvent.click(screen.getByRole("button", { name: "Switch caller" }));
      expect(signal.aborted).toBe(true);

      // This host completes the request even though it received an abort.
      await act(async () => {
        pending.resolve({ items: [{ ...row, id: "adj-late" }], total: 2 });
      });
      expect(fetchAdjustmentsMock).toHaveBeenCalledTimes(delayedPage);
      expect(URL.createObjectURL).not.toHaveBeenCalled();
      expect(
        screen.getByRole("button", { name: /export history csv/i }),
      ).toBeEnabled();
      expect(screen.queryByText(/export the history again/i)).toBeNull();
    },
  );

  it.each(["failed", "changed", "empty", "duplicate"])(
    "discards the history export on a %s second page",
    async (failure) => {
      const row = acceptedAdjustment({ type: "deposit", asset: "AAPL" });
      fetchAdjustmentsMock.mockResolvedValueOnce({ items: [row], total: 2 });
      if (failure === "failed") {
        fetchAdjustmentsMock.mockRejectedValueOnce(new Error("offline"));
      } else if (failure === "duplicate") {
        fetchAdjustmentsMock.mockResolvedValueOnce({
          items: [{ ...row }],
          total: 2,
        });
      } else {
        fetchAdjustmentsMock.mockResolvedValueOnce(
          failure === "changed"
            ? { items: [{ ...row, id: "adj-other" }], total: 3 }
            : { items: [], total: 2 },
        );
      }
      renderPositions("/positions?tab=history");
      await userEvent
        .setup()
        .click(screen.getByRole("button", { name: /export history csv/i }));
      expect(
        await screen.findByText(
          failure === "failed" ? "offline" : /export the history again/i,
        ),
      ).toBeVisible();
      expect(URL.createObjectURL).not.toHaveBeenCalled();
    },
  );

  it("reports a host abort when the history export signal is still live", async () => {
    fetchAdjustmentsMock.mockRejectedValueOnce(
      new DOMException("Export cancelled", "AbortError"),
    );
    renderPositions("/positions?tab=history");
    const button = screen.getByRole("button", { name: /export history csv/i });
    await act(async () => {
      fireEvent.click(button);
    });
    expect(fetchAdjustmentsMock).toHaveBeenCalledTimes(1);
    expect(button).toBeEnabled();
    expect(fetchAdjustmentsMock.mock.calls[0][1].aborted).toBe(false);
    expect(screen.getByText(/Export cancelled/)).toBeVisible();
    expect(URL.createObjectURL).not.toHaveBeenCalled();
  });

  it("exports the visible time range before the history list debounce", async () => {
    const min = "2026-01-01T12:00";
    const max = "2026-01-04T12:00";
    const from = "2026-01-02T12:00";
    const to = "2026-01-03T12:00";
    renderPositions(
      `/positions?tab=history&atMode=between&atMin=${min}&atMax=${max}`,
    );
    fireEvent.change(screen.getByDisplayValue(min), {
      target: { value: from },
    });
    fireEvent.change(screen.getByDisplayValue(max), { target: { value: to } });
    expect(lastAdjustmentsFilter()).toMatchObject({
      atMin: new Date(min).toISOString(),
      atMax: new Date(max).toISOString(),
    });
    fireEvent.click(
      screen.getByRole("button", { name: /export history csv/i }),
    );
    await waitFor(() => expect(URL.createObjectURL).toHaveBeenCalledTimes(1));
    expect(fetchAdjustmentsMock).toHaveBeenCalledWith(
      expect.objectContaining({
        atMode: "between",
        atMin: new Date(from).toISOString(),
        atMax: new Date(to).toISOString(),
      }),
      expect.any(AbortSignal),
    );
  });

  it("exports every page in the visible history order with all filters", async () => {
    const user = userEvent.setup();
    const row = acceptedAdjustment({
      type: "venue_fee",
      asset: "AAPL",
      balance: { mode: "delta", value: "-1.5" },
    });
    const items = Array.from({ length: MAX_LIST_LIMIT }, (_, i) => ({
      ...row,
      id: "adj-" + i,
    }));
    const total = items.length + 1;
    fetchAdjustmentsMock
      .mockResolvedValueOnce({ items, total })
      .mockResolvedValueOnce({ items: [{ ...row, id: "adj-last" }], total });
    renderPositions(
      "/positions?tab=history&source=mcp&type=venue_fee&status=accepted&id=adj&atMode=after&atMin=2026-01-01T12:00&sort=type&order=asc",
    );
    const filters = lastAdjustmentsFilter();
    expect(filters).toMatchObject({
      id: "adj",
      source: "mcp",
      type: "venue_fee",
      status: "accepted",
      atMode: "after",
      sort: "type",
      order: "asc",
    });
    await user.click(
      screen.getByRole("button", { name: /export history csv/i }),
    );
    await waitFor(() => expect(URL.createObjectURL).toHaveBeenCalledTimes(1));
    const signal = fetchAdjustmentsMock.mock.calls[0][1];
    expect(signal).toBeInstanceOf(AbortSignal);
    expect(fetchAdjustmentsMock.mock.calls).toEqual([
      [{ ...filters, limit: MAX_LIST_LIMIT, offset: 0 }, signal],
      [{ ...filters, limit: MAX_LIST_LIMIT, offset: MAX_LIST_LIMIT }, signal],
    ]);
    const blob = vi.mocked(URL.createObjectURL).mock.calls.at(-1)?.[0];
    if (!(blob instanceof Blob)) {
      throw new Error("history export did not create a CSV blob");
    }
    const body = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.addEventListener("load", () => resolve(String(reader.result)));
      reader.addEventListener("error", () => reject(reader.error));
      reader.readAsText(blob);
    });
    expect(body).toMatch(/^id,at,account,asset,source,type,status,/);
    expect(body).toContain(",AAPL,panel,venue_fee,accepted,");
    expect(
      body
        .trim()
        .split("\n")
        .slice(1)
        .map((line) => line.split(",")[0]),
    ).toEqual([...items.map((item) => item.id), "adj-last"]);
  });

  // A cell the operator's spreadsheet would execute on open is neutralized with
  // the "treat as text" apostrophe, exactly as the server-side export does.
  // Decimal amounts are exempt, or every negative balance in the file would
  // become text the operator cannot sum.
  it("neutralizes spreadsheet formulas in the history CSV but not decimals", async () => {
    const user = userEvent.setup();
    fetchAdjustmentsMock.mockResolvedValue({
      items: [
        {
          id: "adj-formula",
          account: "Bucks McMoneyface",
          at: "2026-06-24T16:42:00Z",
          source: "panel",
          asset: "AAPL",
          status: "rejected",
          request: {
            type: "correction",
            asset: "AAPL",
            balance: { mode: "absolute", value: "-10.5" },
          },
          rejected: {
            code: "account_adjustment_bounds_exceeded",
            reason: "=cmd|calc!A1",
            details: "@SUM(1)",
          },
        },
      ],
      total: 1,
    });
    renderPositions("/positions?tab=history");

    await user.click(
      screen.getByRole("button", { name: /export history csv/i }),
    );

    await waitFor(() => expect(fetchAdjustmentsMock).toHaveBeenCalledTimes(1));
    const blob = vi.mocked(URL.createObjectURL).mock.calls.at(-1)?.[0];
    if (!(blob instanceof Blob)) {
      throw new Error("history export did not create a CSV blob");
    }
    const body = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.addEventListener("load", () => resolve(String(reader.result)));
      reader.addEventListener("error", () => reject(reader.error));
      reader.readAsText(blob);
    });
    expect(body).toContain("'=cmd|calc!A1");
    expect(body).toContain("'@SUM(1)");
    expect(body).toContain(",-10.5,");
    expect(body).not.toContain("'-10.5");
  });
});

/** Find a balance data row by its account, defaulting to the seeded one. */
function balanceRow(account = "Bucks McMoneyface"): HTMLElement {
  const row = screen
    .getAllByRole("row")
    .find(
      (r) =>
        r.textContent?.includes(account) && r.textContent?.includes("AAPL"),
    );
  if (!row) {
    throw new Error(`balance row not found: ${account}`);
  }
  return row;
}

describe("Positions balance row asset cell", () => {
  it("keeps the account copy button but drops it from the asset cell", () => {
    renderPositions();

    const row = balanceRow();
    const scope = within(row);
    // The account keeps its inline copy control; the asset cell no longer does.
    const copyButtons = scope.getAllByRole("button", { name: /copy/i });
    expect(copyButtons).toHaveLength(1);
    // The asset filter action is still present.
    expect(
      scope.getByRole("button", { name: /filter by aapl/i }),
    ).toBeInTheDocument();
  });

  it("renders a focusable realized-PnL halt warning", () => {
    useBalancesMock.mockReturnValue(
      readyPage([
        {
          ...balance,
          realizedPnlHaltReason: "arithmetic_overflow",
        },
      ]),
    );

    renderPositions();

    const warning = within(balanceRow()).getByRole("note", {
      name: /exact arithmetic exceeded the supported numeric range/i,
    });
    expect(warning).toHaveAttribute("tabindex", "0");
  });
});

describe("Positions account orders navigation", () => {
  it("omits all order shortcuts when the orders page is absent", () => {
    unregisterRoute("orders");
    useBalancesMock.mockReturnValue(readyPage([{ ...balance, held: "10" }]));
    renderPositions();

    expect(
      within(balanceRow()).queryAllByRole("button", { name: /orders for/i }),
    ).toHaveLength(0);
  });

  it("opens all orders filtered to the balance account", async () => {
    const user = userEvent.setup();
    renderPositions();

    const button = within(balanceRow()).getByRole("button", {
      name: /open orders for Bucks McMoneyface/i,
    });
    await user.click(button);

    const location = screen.getByTestId("location");
    expect(location).toHaveAttribute("data-pathname", "/orders");
    expect(
      new URLSearchParams(location.getAttribute("data-search") ?? "").get(
        "account",
      ),
    ).toBe("Bucks McMoneyface");
  });

  it("opens the account orders link in a new tab with a modifier click", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    renderPositions();

    const button = within(balanceRow()).getByRole("button", {
      name: /open orders for Bucks McMoneyface/i,
    });
    fireEvent.click(button, { metaKey: true });

    expect(open).toHaveBeenCalledWith(
      expect.stringContaining("/orders?account=Bucks+McMoneyface"),
      "_blank",
      "noopener,noreferrer",
    );
    open.mockRestore();
  });
});

describe("Positions value denomination", () => {
  it("does not offer sorting for account-currency values", () => {
    renderPositions();

    expect(
      screen.queryByRole("button", { name: "Sort by Avg entry price" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Sort by Realized P&L" }),
    ).not.toBeInTheDocument();
  });

  // The case the account currency exists for: one asset traded against several
  // quote assets. No single fill's quote asset denominates the slot, so the
  // account currency is what the table must show.
  it("labels avg entry price and realized PnL with the account currency", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          available: "5000.00",
          held: "1200.00",
          incoming: "1500.00",
          averageEntryPrice: "1185.25",
          realizedPnl: "1042.10",
          accountCurrency: "USD",
        },
      ]),
    );
    renderPositions();

    const row = balanceRow();
    const scope = within(row);
    for (const value of [
      "5\u202f000.00",
      "1\u202f200.00",
      "1\u202f500.00",
      "1\u202f185.25",
      "+1\u202f042.10",
    ]) {
      expect(
        scope.getByText(value, { normalizer: (text) => text }),
      ).toBeInTheDocument();
    }
    // One unit label per denominated value, and it is the account currency -
    // not the position asset and not any fill's quote asset.
    expect(scope.getAllByText("USD")).toHaveLength(2);
    expect(scope.queryByText("EUR")).not.toBeInTheDocument();
  });

  it("shows the same figures under each account's own currency", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          account: "usd-desk",
          realizedPnl: "100",
          accountCurrency: "USD",
        },
        {
          ...balance,
          account: "eur-desk",
          realizedPnl: "100",
          accountCurrency: "EUR",
        },
      ]),
    );
    renderPositions();

    // Equal numbers, different units: the reader can tell they are not
    // comparable without being told the currency.
    expect(within(balanceRow("usd-desk")).getByText("USD")).toBeInTheDocument();
    expect(within(balanceRow("eur-desk")).getByText("EUR")).toBeInTheDocument();
  });

  it("marks a value whose account sets no currency as having no unit", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        { ...balance, realizedPnl: "42.10", accountCurrency: "" },
      ]),
    );
    renderPositions();

    const scope = within(balanceRow());
    expect(scope.getByText("+42.10")).toBeInTheDocument();
    expect(scope.queryByText("USD")).not.toBeInTheDocument();
    expect(scope.getByTitle(/account sets no currency/i)).toBeInTheDocument();
  });

  // A halted P&L and a denominated one are shown by the same cell. The halt
  // wins: there is no current number to label. The average entry price is a
  // separate value and keeps its unit regardless.
  it("labels no unit on a halted PnL but still denominates avg entry price", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          averageEntryPrice: "185.25",
          realizedPnl: "42.10",
          realizedPnlHaltReason: "missing_fx",
          accountCurrency: "USD",
        },
      ]),
    );
    renderPositions();

    const scope = within(balanceRow());
    expect(
      scope.getByRole("note", {
        name: /was missing\. Add the pair to a source .* set the realized P&L of the position and, if they are unknown, its average entry price and short proceeds cost\.$/i,
      }),
    ).toBeInTheDocument();
    // The halted figure is withheld, so it carries no unit to misread.
    expect(scope.queryByText("+42.10")).not.toBeInTheDocument();
    expect(scope.getByText("185.25")).toBeInTheDocument();
    expect(scope.getAllByText("USD")).toHaveLength(1);
  });
});

describe("Positions unrealized P&L", () => {
  function balanceCell(label = "Unrealized P&L") {
    const table = within(screen.getByRole("table"));
    const header = table.getByRole("columnheader", { name: label });
    const index = table.getAllByRole("columnheader").indexOf(header);
    return within(balanceRow()).getAllByRole("cell")[index];
  }

  it("shows a signed unrealized P&L in the position's account currency", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          averageEntryPrice: "185.25",
          unrealizedPnl: "12.50",
          accountCurrency: "EUR",
        },
      ]),
    );
    renderPositions();

    const cell = balanceCell();
    expect(cell).toHaveTextContent("+12.50");
    expect(within(cell).getByText("EUR")).toBeVisible();
  });

  const quoteHalt = (...assets: string[]) => ({
    unrealizedPnlHaltReason: "missing_fx",
    unrealizedPnlMissingQuotes: assets,
  });
  it.each([
    [
      "its own quote",
      quoteHalt("AAPL"),
      "No quote for AAPL in USD, so the unrealized P&L is not calculated. " +
        "Add the pair AAPL/USD to a source under Market data and restart the " +
        "feeds.",
    ],
    [
      "a quote of its proceeds",
      quoteHalt("EUR"),
      "No quote for EUR in USD, so the unrealized P&L is not calculated. " +
        "Add the pair EUR/USD to a source under Market data and restart the " +
        "feeds.",
    ],
    [
      "both quotes",
      quoteHalt("AAPL", "EUR"),
      "No quotes for AAPL, EUR in USD, so the unrealized P&L is not " +
        "calculated. Add the pairs AAPL/USD, EUR/USD to a source under " +
        "Market data and restart the feeds.",
    ],
    [
      "a cost",
      { unrealizedPnlHaltReason: "missing_cost_basis" },
      "The average entry price or the short proceeds cost is unknown, so the " +
        "unrealized P&L is not calculated. Set it with an adjustment.",
    ],
  ])(
    "shows an unrealized P&L halted without %s and no number",
    (_, halt, name) => {
      useBalancesMock.mockReturnValue(
        readyPage<Balance>([
          { ...balance, averageEntryPrice: "185.25", ...halt },
        ]),
      );
      renderPositions();

      const cell = balanceCell();
      expect(within(cell).getByRole("note", { name })).toBeVisible();
      expect(cell.textContent).toBe("");
    },
  );

  it("says in which order to restart a P&L halted by an unknown cost", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          realizedPnl: "",
          realizedPnlHaltReason: "missing_cost_basis",
        },
      ]),
    );
    renderPositions();

    expect(
      within(balanceCell("Realized P&L")).getByRole("note", {
        name: /short proceeds cost if they are unknown, then the realized P&L of the position\. Then, if the realized P&L of the account has stopped too, reset it\. The cost alone does not restart the calculation\.$/,
      }),
    ).toBeVisible();
  });

  const lostCost = {
    realizedPnlHaltReason: "missing_cost_basis",
    unrealizedPnlHaltReason: "missing_cost_basis",
  };
  const missingQuote = {
    realizedPnlHaltReason: "missing_fx",
    ...quoteHalt("AAPL"),
  };
  const costReason =
    "P&L calculation stopped: the position cost basis or the cost of its " +
    "short proceeds is unavailable.";
  const quoteReason =
    "P&L calculation stopped: a trade or a commission needed a quote to the " +
    "account currency that was missing.";
  const addPair = /Add the pair AAPL\/USD to a source under Market data/;
  it.each([
    ["an archived", "a lost cost", lostCost, costReason, costReason],
    [
      "an active",
      "a lost cost",
      lostCost,
      /With adjustments, set/,
      /Set it with an adjustment\.$/,
    ],
    ["an archived", "a missing quote", missingQuote, quoteReason, addPair],
    [
      "an active",
      "a missing quote",
      missingQuote,
      /then set the realized P&L of the position/,
      addPair,
    ],
  ])(
    "advises on %s account only what it accepts after %s",
    (account, _, halts, realized, unrealized) => {
      useBalancesMock.mockReturnValue(
        readyPage<Balance>([
          {
            ...balance,
            ...halts,
            accountArchived: account === "an archived",
          },
        ]),
      );
      renderPositions();

      expect(
        within(balanceCell("Realized P&L")).getByRole("note", {
          name: realized,
        }),
      ).toBeVisible();
      expect(
        within(balanceCell()).getByRole("note", { name: unrealized }),
      ).toBeVisible();
    },
  );

  it("shows a dash on a row without an unrealized P&L or halt", () => {
    renderPositions();

    expect(balanceCell()).toHaveTextContent(/^-$/);
  });

  it("keeps the P&L columns next to the asset and describes the snapshot", () => {
    renderPositions();

    const table = within(screen.getByRole("table"));
    const headers = table.getAllByRole("columnheader");
    const realized = table.getByRole("columnheader", { name: "Realized P&L" });
    const asset = headers.find((header) =>
      within(header).queryByRole("button", { name: "Sort by Asset" }),
    );
    expect(headers[headers.indexOf(realized) - 1]).toBe(asset);
    const unrealized = headers[headers.indexOf(realized) + 1];
    expect(unrealized).toHaveAccessibleName("Unrealized P&L");
    expect(
      within(unrealized).queryByTitle(
        "Unrealized P&L of the position at the current quote, in the account currency. Calculated when the list is loaded and not stored.",
      ),
    ).toBeInTheDocument();
    expect(within(unrealized).queryByRole("button")).not.toBeInTheDocument();
    expect(within(balanceRow()).getAllByRole("cell")).toHaveLength(
      headers.length,
    );
  });

  it("shows a realized halt and an unrealized amount in their own cells", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          averageEntryPrice: "185.25",
          realizedPnl: "",
          realizedPnlHaltReason: "missing_cost_basis",
          unrealizedPnl: "-4.25",
        },
      ]),
    );
    renderPositions();

    const realized = balanceCell("Realized P&L");
    const unrealized = balanceCell();
    expect(
      within(realized).getByRole("note", { name: /cost basis/i }),
    ).toBeVisible();
    expect(realized.textContent).toBe("");
    expect(within(unrealized).queryByRole("note")).not.toBeInTheDocument();
    expect(unrealized).toHaveTextContent("-4.25");
    expect(within(unrealized).getByText("USD")).toBeVisible();
  });
});

describe("Positions active-orders navigation", () => {
  it("shows the control only for the non-zero incoming balance", () => {
    // The seeded balance has held "0" and incoming "500", so exactly one
    // active-orders control renders (on the incoming cell).
    renderPositions();

    const row = balanceRow();
    expect(
      within(row).getAllByRole("button", {
        name: /active orders for Bucks McMoneyface/i,
      }),
    ).toHaveLength(1);
  });

  it("opens Orders pre-filtered to the account and active statuses in a new tab", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    renderPositions();

    const row = balanceRow();
    const [button] = within(row).getAllByRole("button", {
      name: /active orders for Bucks McMoneyface/i,
    });
    // Modifier-click opens the deep link in a new tab, exactly like the other
    // cross-screen row-action buttons.
    fireEvent.click(button, { metaKey: true });

    expect(open).toHaveBeenCalledWith(
      expect.stringContaining(
        "/orders?account=Bucks+McMoneyface&status=submitted%2Caccepted%2Ccommitted%2Cpartially_filled",
      ),
      "_blank",
      "noopener,noreferrer",
    );
    open.mockRestore();
  });

  it("hides the control for zero held and incoming balances", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([{ ...balance, held: "0", incoming: "0.00" }]),
    );
    renderPositions();

    const row = balanceRow();
    expect(
      within(row).queryByRole("button", { name: /active orders/i }),
    ).not.toBeInTheDocument();
  });
});

describe("Positions history row actions", () => {
  it("shows the current name and code of the adjustment author", () => {
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        {
          ...acceptedAdjustment({
            type: "deposit",
            asset: "AAPL",
            balance: { mode: "absolute", value: "10" },
          }),
          principal: "p4",
          principalTitle: "Former member",
        },
      ]),
    );
    renderPositions("/positions?tab=history");
    expect(screen.getByTitle("p4")).toHaveTextContent("Former member");
  });

  it("keeps external id separate and filters history by row account or asset", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "absolute", value: "10" },
        }),
      ]),
    );
    renderPositions("/positions?tab=history");

    expect(
      screen.getByRole("columnheader", { name: "ID" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("columnheader", { name: "Actions" }),
    ).not.toBeInTheDocument();
    const row = screen
      .getAllByRole("row")
      .find(
        (candidate) =>
          candidate.textContent?.includes("Bucks McMoneyface") &&
          candidate.textContent?.includes("AAPL"),
      );
    expect(row).toBeDefined();
    const scope = within(row as HTMLElement);
    expect(scope.getByText(/balance 600/)).toBeInTheDocument();
    expect(scope.queryByText(/balance Δ/)).not.toBeInTheDocument();

    await user.click(
      scope.getByRole("button", { name: /filter by bucks mcmoneyface/i }),
    );
    expect(screen.getByLabelText("Filter by account")).toHaveValue(
      "Bucks McMoneyface",
    );

    await user.click(scope.getByRole("button", { name: /filter by aapl/i }));
    expect(screen.getByLabelText("Filter by asset")).toHaveValue("AAPL");
  });

  it("keeps refused texts of the dialog and sends nothing until each is corrected", async () => {
    const user = userEvent.setup();
    const request = {
      type: "deposit",
      asset: "AAPL",
      balance: { mode: "absolute", value: "1" },
      held: { mode: "delta", value: "2" },
      incoming: { mode: "absolute", value: "3" },
      averageEntryPrice: "4",
      realizedPnl: "5",
      balanceBounds: { lower: "6", upper: "7" },
      heldBounds: { lower: "8", upper: "9" },
      incomingBounds: { lower: "10", upper: "11" },
    } as const;
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([acceptedAdjustment(request)]),
    );
    renderPositions("/positions?tab=history");
    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    const dialog = within(screen.getByRole("dialog"));
    const submit = dialog.getByRole("button", { name: "Submit" });
    expect(submit).toBeEnabled();
    const fields = Array.from({ length: 11 }, (_, index) =>
      dialog.getByDisplayValue(String(index + 1)),
    );
    for (const field of fields) {
      const value = (field as HTMLInputElement).value;
      for (const text of ["1e3", "1,234.50", " 20", " "]) {
        expectRefusedText(field, text);
        expect(submit).toBeDisabled();
      }
      expectRefusedText(field, ".5", invalidDecimal);
      expect(submit).toBeDisabled();
      fireEvent.change(field, { target: { value } });
      expect(submit).toBeEnabled();
    }
    expect(createAdjustmentMock).not.toHaveBeenCalled();
    await user.click(submit);
    await waitFor(() =>
      expect(createAdjustmentMock).toHaveBeenCalledExactlyOnceWith(
        "Bucks McMoneyface",
        request,
        "reject",
        "reject",
      ),
    );
  });

  it("clones realized PnL into the dialog and submits one adjustment request", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "withdrawal",
          asset: "AAPL",
          balance: { mode: "delta", value: "25" },
          realizedPnl: "-12.50",
        }),
      ]),
    );
    renderPositions("/positions?tab=history");

    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    const dialog = within(screen.getByRole("dialog"));
    expect(dialog.getByRole("button", { name: "Withdrawal" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await user.click(dialog.getByRole("button", { name: /submit/i }));

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "Bucks McMoneyface",
      {
        type: "withdrawal",
        asset: "AAPL",
        balance: { mode: "delta", value: "25" },
        realizedPnl: "-12.50",
      },
      "reject",
      "reject",
    );
    expect(setBalanceRealizedPnlMock).not.toHaveBeenCalled();
  });

  it("refuses to submit the dialog without a type once it is cleared", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "deposit",
          asset: "AAPL",
          realizedPnl: "-12.50",
        }),
      ]),
    );
    renderPositions("/positions?tab=history");

    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    const dialog = within(screen.getByRole("dialog"));
    await user.click(dialog.getByRole("button", { name: "Clear all" }));
    expect(
      within(dialog.getByRole("group", { name: "Type" })).queryAllByRole(
        "button",
        { pressed: true },
      ),
    ).toHaveLength(0);
    await user.type(dialog.getByLabelText("Account"), "Bucks McMoneyface");
    await user.type(dialog.getByLabelText("Asset"), "AAPL");
    await user.type(dialog.getByLabelText("Realized P&L"), "-12.50");
    await user.click(dialog.getByRole("button", { name: "Submit" }));

    expect(dialog.getByRole("alert")).toHaveTextContent(
      "Choose the adjustment type.",
    );
    expect(createAdjustmentMock).not.toHaveBeenCalled();

    await user.click(dialog.getByRole("button", { name: "Manual correction" }));
    await user.click(dialog.getByRole("button", { name: "Submit" }));

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "Bucks McMoneyface",
      {
        type: "correction",
        asset: "AAPL",
        realizedPnl: "-12.50",
      },
      "reject",
      "reject",
    );
  });

  it.each(["edit", "close", "reopen", "inline"])(
    "refreshes a committed adjustment after %s without overlapping writes",
    async (change) => {
      const user = userEvent.setup();
      const result = acceptedAdjustment({
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "delta", value: "25" },
      });
      const history = readyPage([result]);
      const balances = readyPage([balance]);
      useAdjustmentsMock.mockReturnValue(history);
      useBalancesMock.mockReturnValue(balances);
      const pending = deferred<Adjustment>();
      createAdjustmentMock.mockReturnValueOnce(pending.promise);
      if (change === "inline") {
        renderPositions();
        const toggle = screen.getByRole("button", {
          name: /open adjustment panel for bucks mcmoneyface aapl/i,
        });
        await user.click(toggle);
        const panel = within(
          screen.getByRole("region", { name: "Adjustment" }),
        );
        await user.type(
          panel.getByLabelText("Available adjustment amount"),
          "600",
        );
        await user.click(panel.getByRole("button", { name: "Deposit" }));
        await user.click(
          panel.getByRole("button", { name: "Submit adjustment" }),
        );
        await user.click(toggle);
        expect(screen.queryByRole("region", { name: "Adjustment" })).toBeNull();
        await user.click(toggle);
        expect(
          screen.getByLabelText("Available adjustment amount"),
        ).toBeDisabled();
      } else {
        renderPositions("/positions?tab=history");
        const open = () =>
          user.click(
            screen.getByRole("button", { name: /clone adj-alpha-10/i }),
          );
        await open();
        const submit = () => screen.getByRole("button", { name: "Submit" });
        await user.click(submit());
        if (change === "edit") {
          const amount = screen.getByDisplayValue("25");
          await user.type(amount, "0");
          expect(amount).toHaveValue("25");
        } else {
          await user.keyboard("{Escape}");
          expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
          if (change === "reopen") await open();
        }
        if (change !== "close") {
          expect(submit()).toBeDisabled();
          await user.click(submit());
        }
      }
      expect(createAdjustmentMock).toHaveBeenCalledTimes(1);
      expect(history.reload).not.toHaveBeenCalled();
      expect(balances.reload).not.toHaveBeenCalled();
      await act(async () => pending.resolve(result));
      expect(history.reload).toHaveBeenCalledTimes(1);
      expect(balances.reload).toHaveBeenCalledTimes(1);
      if (change === "edit" || change === "reopen") {
        expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();
        expect(screen.getByRole("button", { name: "Clear all" })).toBeEnabled();
        expect(
          screen.getByText(change === "edit" ? "Close" : "Cancel", {
            selector: "button",
          }),
        ).toBeEnabled();
      }
    },
  );

  it("discards a late adjustment refusal after reopening the same clone", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "delta", value: "25" },
        }),
      ]),
    );
    const pending = deferred<Adjustment>();
    createAdjustmentMock.mockReturnValueOnce(pending.promise);
    const missing = new ApiError(
      "missing AAPL",
      "asset_missing",
      404,
      undefined,
      undefined,
      "AAPL",
    );
    createAdjustmentMock.mockRejectedValueOnce(missing);
    renderPositions("/positions?tab=history");
    const open = () =>
      user.click(screen.getByRole("button", { name: /clone adj-alpha-10/i }));
    await open();
    await user.click(screen.getByRole("button", { name: /submit/i }));
    await user.keyboard("{Escape}");
    await open();
    await act(async () => pending.reject(missing));
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /submit/i }));
    const consent = await screen.findByRole("alertdialog");
    await user.click(within(consent).getByRole("button", { name: "Cancel" }));
    expect(createAdjustmentMock).toHaveBeenCalledTimes(2);
    expect(
      within(screen.getByRole("dialog")).getByDisplayValue("AAPL"),
    ).toBeInTheDocument();
  });

  it("offers to create a missing account from the adjust dialog and resubmits with create", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "delta", value: "25" },
          realizedPnl: "-12.50",
        }),
      ]),
    );
    createAdjustmentMock.mockRejectedValueOnce(
      new ApiError(
        "missing AAPL",
        "asset_missing",
        404,
        undefined,
        undefined,
        "AAPL",
      ),
    );
    createAdjustmentMock.mockRejectedValueOnce(
      new ApiError(
        'block account: account "Bucks McMoneyface" does not exist',
        "account_missing",
        404,
        undefined,
        "Bucks McMoneyface",
      ),
    );
    createAdjustmentMock.mockImplementationOnce(async (_account, body) =>
      acceptedAdjustment(body as unknown as Adjustment["request"]),
    );
    renderPositions("/positions?tab=history");

    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    await user.click(screen.getByRole("button", { name: /submit/i }));

    expect(await screen.findByRole("alertdialog")).toHaveTextContent("AAPL");
    await user.click(screen.getByRole("button", { name: "Create asset" }));
    const confirmDialog = await screen.findByRole("alertdialog", {
      name: "Account does not exist",
    });
    expect(createAdjustmentMock).toHaveBeenCalledTimes(2);

    await user.click(
      within(confirmDialog).getByRole("button", {
        name: "Create account and continue",
      }),
    );

    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(3));
    expect(createAdjustmentMock).toHaveBeenNthCalledWith(
      3,
      "Bucks McMoneyface",
      {
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "delta", value: "25" },
        realizedPnl: "-12.50",
      },
      "create",
      "create",
    );
    const [account, body] = createAdjustmentMock.mock.calls[0];
    expect(createAdjustmentMock.mock.calls).toEqual([
      [account, body, "reject", "reject"],
      [account, body, "reject", "create"],
      [account, body, "create", "create"],
    ]);
  });

  it("shows an accepted PnL halt without a numeric result", () => {
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedHaltedAdjustment(
          {
            type: "correction",
            asset: "AAPL",
            averageEntryPrice: "142.50",
          },
          "missing_initial_pnl",
        ),
      ]),
    );
    renderPositions("/positions?tab=history");

    const row = screen
      .getAllByRole("row")
      .find(
        (candidate) =>
          candidate.textContent?.includes("Bucks McMoneyface") &&
          candidate.textContent?.includes("AAPL"),
      );
    expect(row).toBeDefined();
    const scope = within(row as HTMLElement);
    expect(
      scope.getByText(/authoritative initial P&L value is unavailable/i),
    ).toHaveClass("text-[var(--warn)]");
    expect(scope.getByText(/accepted/i)).toHaveClass("border-[var(--warn)]");
  });
});

describe("Positions history adjustment type", () => {
  function typeFilterGroup() {
    return within(screen.getByRole("group", { name: "Type" }));
  }

  it("labels the history source options, never their codes", () => {
    renderPositions("/positions?tab=history");

    for (const label of ["Panel", "API", "MCP", "System"]) {
      expect(screen.getByRole("button", { name: label })).toBeInTheDocument();
    }
    for (const code of ["panel", "api", "mcp", "system"]) {
      expect(
        screen.queryByRole("button", { name: code }),
      ).not.toBeInTheDocument();
    }
  });

  it("narrows history by the chosen type and sends no type for All", async () => {
    const user = userEvent.setup();
    const deposit: Adjustment = {
      ...acceptedAdjustment({
        type: "deposit",
        asset: "AAPL",
        balance: { mode: "delta", value: "100" },
      }),
      id: "adj-deposit",
    };
    const fee: Adjustment = {
      ...acceptedAdjustment({
        type: "venue_fee",
        asset: "AAPL",
        balance: { mode: "delta", value: "-1.5" },
      }),
      id: "adj-fee",
    };
    useAdjustmentsMock.mockImplementation((filter) =>
      readyPage<Adjustment>(
        [deposit, fee].filter(
          (adj) =>
            filter?.type === undefined || adj.request.type === filter.type,
        ),
      ),
    );
    renderPositions("/positions?tab=history");

    expect(lastAdjustmentsFilter()?.type).toBeUndefined();
    expect(
      screen.getByRole("button", { name: /clone adj-deposit/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /clone adj-fee/i }),
    ).toBeInTheDocument();

    await user.click(
      typeFilterGroup().getByRole("button", { name: "Venue fee" }),
    );

    await waitFor(() =>
      expect(lastAdjustmentsFilter()?.type).toBe("venue_fee"),
    );
    expect(
      screen.queryByRole("button", { name: /clone adj-deposit/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /clone adj-fee/i }),
    ).toBeInTheDocument();

    await user.click(typeFilterGroup().getByRole("button", { name: "All" }));

    await waitFor(() => expect(lastAdjustmentsFilter()?.type).toBeUndefined());
    expect(
      screen.getByRole("button", { name: /clone adj-deposit/i }),
    ).toBeInTheDocument();
  });

  it("shows the type label right after the source column and sorts by type", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "venue_fee",
          asset: "AAPL",
          balance: { mode: "delta", value: "-1.5" },
        }),
      ]),
    );
    renderPositions("/positions?tab=history");

    const headers = screen
      .getAllByRole("columnheader")
      .map((header) => header.textContent);
    expect(headers.indexOf("Type")).toBe(headers.indexOf("Source") + 1);
    const row = screen
      .getAllByRole("row")
      .find(
        (candidate) =>
          candidate.textContent?.includes("Bucks McMoneyface") &&
          candidate.textContent?.includes("AAPL"),
      );
    expect(row).toBeDefined();
    expect(
      within(row as HTMLElement).getByText("Venue fee"),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Sort by Type" }));

    await waitFor(() =>
      expect(lastAdjustmentsFilter()).toEqual(
        expect.objectContaining({ sort: "type", order: "asc" }),
      ),
    );
  });

  it("restores the type filter and its sort from the URL and shares them back", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    renderPositions(
      "/positions?tab=history&type=withdrawal&sort=type&order=desc",
    );

    await waitFor(() =>
      expect(lastAdjustmentsFilter()).toMatchObject({
        type: "withdrawal",
        sort: "type",
        order: "desc",
      }),
    );
    expect(
      typeFilterGroup().getByRole("button", { name: "Withdrawal" }),
    ).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(
      screen.getByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    );

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const url = new URL(writeText.mock.calls[0][0]);
    expect(url.searchParams.get("type")).toBe("withdrawal");
  });

  it.each(["fee", "__all__"])(
    "refuses the unknown type %s in the URL instead of loading every type",
    async (type) => {
      const user = userEvent.setup();
      useAdjustmentsMock.mockReturnValue(
        readyPage<Adjustment>([
          acceptedAdjustment({
            type: "deposit",
            asset: "AAPL",
            balance: { mode: "delta", value: "100" },
          }),
        ]),
      );
      renderPositions(`/positions?tab=history&type=${type}`);

      expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(false);
      expect(
        screen.getByText(`unknown adjustment type: ${type}.`, { exact: false }),
      ).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: /clone adj-alpha-10/i }),
      ).not.toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: /export history csv/i }),
      ).toBeDisabled();
      for (const option of typeFilterGroup().getAllByRole("button")) {
        expect(option).toHaveAttribute("aria-pressed", "false");
      }

      await user.click(typeFilterGroup().getByRole("button", { name: "All" }));

      expect(
        screen.queryByText(/unknown adjustment type/i),
      ).not.toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: /clone adj-alpha-10/i }),
      ).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: /export history csv/i }),
      ).toBeEnabled();
      expect(lastAdjustmentsFilter()?.type).toBeUndefined();
    },
  );

  it("clears an unknown type with Clear all", async () => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "delta", value: "100" },
        }),
      ]),
    );
    renderPositions("/positions?tab=history&type=fee&status=rejected");

    expect(
      screen.getByText(/unknown adjustment type: fee\./i),
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );

    expect(
      screen.queryByText(/unknown adjustment type/i),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /export history csv/i }),
    ).toBeEnabled();
    expect(lastAdjustmentsFilter()?.type).toBeUndefined();
  });

  it.each([
    "/positions?tab=history",
    "/positions?tab=history&type=",
    "/positions?tab=history&type=all",
  ])("reads %s as every type", (entry) => {
    renderPositions(entry);

    expect(lastAdjustmentsFilter()?.type).toBeUndefined();
    expect(
      typeFilterGroup().getByRole("button", { name: "All" }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(
      screen.queryByText(/unknown adjustment type/i),
    ).not.toBeInTheDocument();
  });

  it("clears the type filter with Clear all", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?tab=history&type=deposit");

    expect(lastAdjustmentsFilter()?.type).toBe("deposit");
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );

    await waitFor(() => expect(lastAdjustmentsFilter()?.type).toBeUndefined());
    expect(
      typeFilterGroup().getByRole("button", { name: "All" }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
  });
});

describe("Positions row navigation to history", () => {
  it("opens the history tab pre-filtered by the row account and asset", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(balanceRow());

    // History tab is now active: its source control (history-only) is shown.
    expect(await screen.findByText("Adjustment history")).toBeInTheDocument();
    expect(screen.getByLabelText("Filter by account")).toHaveValue(
      "Bucks McMoneyface",
    );
    expect(screen.getByLabelText("Filter by asset")).toHaveValue("AAPL");
  });

  it("does not navigate when the adjust control is used", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      screen.getByRole("button", {
        name: /open adjustment panel for bucks mcmoneyface aapl/i,
      }),
    );

    // The adjust panel opens in place; the history view did not take over.
    expect(
      screen.getByRole("region", { name: "Adjustment" }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Adjustment history")).not.toBeInTheDocument();
  });
});

describe("Positions share filter set", () => {
  it("copies a deep link that encodes the active filters", async () => {
    const user = userEvent.setup();
    // Install the spy after userEvent.setup so its own clipboard stub does not
    // shadow it; the share button click uses fireEvent for the same reason.
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    renderPositions();

    await user.type(screen.getByLabelText("Filter by account"), "desk-alpha");
    await user.type(screen.getByLabelText("Filter by asset"), "AAPL");
    await user.click(screen.getByRole("button", { name: /apply filters/i }));
    // fireEvent (not userEvent) so the user-event clipboard stub does not
    // shadow the writeText spy asserted below.
    fireEvent.click(
      screen.getByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    );

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const url = new URL(writeText.mock.calls[0][0]);
    expect(url.pathname).toBe("/positions");
    expect(url.searchParams.get("account")).toBe("desk-alpha");
    expect(url.searchParams.get("asset")).toBe("AAPL");
    expect(url.searchParams.get("sort")).toBe("account");
    expect(url.searchParams.get("order")).toBe("asc");
    // No non-default range or tab params leak into the clean link.
    expect(url.searchParams.get("tab")).toBeNull();
    expect(url.searchParams.get("availableMode")).toBeNull();
  });

  it("restores position sort from query params on mount", async () => {
    renderPositions("/positions?sort=available&order=desc");

    await waitFor(() =>
      expect(lastBalanceFilters()).toEqual(
        expect.objectContaining({ sort: "available", order: "desc" }),
      ),
    );
  });

  it("restores the filter set from query params on mount", async () => {
    renderPositions(
      "/positions?tab=history&account=desk-alpha&asset=AAPL&status=rejected&source=mcp&sort=status&order=asc",
    );

    // The history tab is active and its filters are seeded.
    expect(screen.getByLabelText("Filter by account")).toHaveValue(
      "desk-alpha",
    );
    expect(screen.getByLabelText("Filter by asset")).toHaveValue("AAPL");
    await waitFor(() => {
      const filter =
        useAdjustmentsMock.mock.calls[
          useAdjustmentsMock.mock.calls.length - 1
        ]?.[0];
      expect(filter).toMatchObject({
        account: "desk-alpha",
        order: "asc",
        status: "rejected",
        sort: "status",
        source: "mcp",
      });
    });
  });

  it("ignores the legacy externalId history query parameter", async () => {
    renderPositions("/positions?tab=history&externalId=legacy-adjustment");

    await waitFor(() => {
      const filter =
        useAdjustmentsMock.mock.calls[
          useAdjustmentsMock.mock.calls.length - 1
        ]?.[0];
      expect(filter?.id).toBeUndefined();
    });
  });
});

/** Open the new-position draft panel and return it. */
async function openDraftPanel(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await user.click(
    screen.getByRole("button", { name: /open new adjustment panel/i }),
  );
  return screen.getByRole("region", { name: "Adjustment" });
}

/** Count the table columns and the spans of the balance and draft rows. */
async function balanceTableSpans(user: ReturnType<typeof userEvent.setup>) {
  const table = screen.getByRole("table");
  const columns = within(table).getAllByRole("columnheader").length;
  const adjustmentOpener = within(table).getByRole("button", {
    name: /^Open adjustment panel for /i,
  });
  const row = adjustmentOpener.closest("tr");
  if (!row) {
    throw new Error("balance row not found");
  }
  const balanceColumns = within(row).getAllByRole("cell").length;
  await user.click(adjustmentOpener);
  const adjustmentCell = screen
    .getByRole("region", { name: "Adjustment" })
    .closest("td");
  if (!adjustmentCell) {
    throw new Error("balance adjustment panel cell not found");
  }
  const adjustmentSpan = adjustmentCell.colSpan;
  const draftRow = within(table)
    .getAllByRole("row")
    .find((row) => row.textContent?.includes("New position"));
  if (!draftRow) {
    throw new Error("draft row not found");
  }
  const closed = within(draftRow)
    .getAllByRole("cell")
    .reduce((sum, cell) => sum + (cell as HTMLTableCellElement).colSpan, 0);
  const panelCell = (await openDraftPanel(user)).closest("td");
  if (!panelCell) {
    throw new Error("draft panel cell not found");
  }
  return {
    columns,
    balance: balanceColumns,
    expanded: adjustmentSpan,
    draft: closed,
    expandedDraft: panelCell.colSpan,
  };
}

/** Export the positions CSV and return the filters the export sent. */
async function exportedPositionFilters(
  user: ReturnType<typeof userEvent.setup>,
): Promise<BusinessCsvExportFilters | undefined> {
  await user.click(
    screen.getByRole("button", { name: /export positions csv/i }),
  );
  await user.click(screen.getByRole("button", { name: /^export$/i }));
  await waitFor(() => expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1));
  return exportBusinessCsvMock.mock.calls[0][0].filters;
}

// The account surfaces of both tabs, by name: the sortable column, the row's
// account cell with its filter-by and orders buttons, and the filter bar's
// account and group fields with the global toggle.
async function accountSurfaces(
  user: ReturnType<typeof userEvent.setup>,
  code: string,
) {
  const surfaces: Record<string, HTMLElement | null> = {};
  for (const tab of ["Positions", "History"]) {
    await user.click(screen.getByRole("button", { name: tab }));
    const table = screen.getByRole("table");
    surfaces[`${tab} column`] = within(table).queryByRole("button", {
      name: "Sort by Account",
    });
    surfaces[`${tab} cell`] = within(table).queryByText(code);
    surfaces[`${tab} row filter`] = within(table).queryByRole("button", {
      name: `Filter by ${code}`,
    });
    surfaces[`${tab} account field`] =
      screen.queryByLabelText("Filter by account");
    surfaces[`${tab} global toggle`] = screen.queryByRole("button", {
      name: /global account filter/i,
    });
    if (tab === "Positions") {
      surfaces["Positions row orders"] = within(table).queryByRole("button", {
        name: `Open orders for ${code}`,
      });
      surfaces["Positions group field"] =
        screen.queryByLabelText("Filter by group");
    }
  }
  return surfaces;
}

/** Skeleton column counts of both tabs while their lists load. */
async function loadingSkeletonColumns(
  user: ReturnType<typeof userEvent.setup>,
) {
  const loading = {
    load: { state: "loading", data: null, error: null },
    reload: vi.fn(),
  } as const;
  useBalancesMock.mockReturnValue(loading);
  useAdjustmentsMock.mockReturnValue(loading);
  renderPositions();
  const positions = skeletonColumns();
  await user.click(screen.getByRole("button", { name: "History" }));
  return { positions, history: skeletonColumns() };
}

/** The grid holding an adjustment form's account and asset fields. */
function identityGrid(form: HTMLElement): HTMLElement {
  const grid = within(form).getByText("Asset").closest<HTMLElement>(".grid");
  if (!grid) {
    throw new Error("identity grid not found");
  }
  return grid;
}

// The identity grid classes of the draft panel and of the adjust dialog opened
// by cloning the listed adjustment.
async function identityGridClasses(user: ReturnType<typeof userEvent.setup>) {
  const panel = Array.from(identityGrid(await openDraftPanel(user)).classList);
  await user.click(screen.getByRole("button", { name: "History" }));
  await user.click(screen.getByRole("button", { name: /clone adj-alpha-10/i }));
  const dialog = await screen.findByRole("dialog", {
    name: "Adjust position",
  });
  return { panel, dialog: Array.from(identityGrid(dialog).classList) };
}

describe("Positions account surfaces with accounts shown", () => {
  beforeEach(() => {
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "absolute", value: "10" },
        }),
      ]),
    );
  });

  it("shows the account and group surfaces on both tabs", async () => {
    const user = userEvent.setup();
    renderPositions();

    for (const [name, surface] of Object.entries(
      await accountSurfaces(user, balance.account),
    )) {
      expect(surface, name).not.toBeNull();
    }
  });

  it("carries URL account and group filters into requests, suggestions, CSV and the share link", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?account=desk-alpha&group=equity-desks");

    expect(lastBalanceFilters()).toEqual(
      expect.objectContaining({
        account: "desk-alpha",
        groupCode: "equity-desks",
      }),
    );
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[0]?.account).toBe(
      "desk-alpha",
    );
    await waitFor(() =>
      expect(fetchAccountsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "desk-alpha" }),
        expect.any(AbortSignal),
      ),
    );
    await waitFor(() =>
      expect(fetchGroupsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "equity-desks" }),
        expect.any(AbortSignal),
      ),
    );
    const params = shareLinkParams(filterSetShare("button"));
    expect(params.get("account")).toBe("desk-alpha");
    expect(params.get("group")).toBe("equity-desks");
    expect(await exportedPositionFilters(user)).toEqual({
      account: "desk-alpha",
      groupCode: "equity-desks",
    });
  });

  it("links a balance row's active orders with its account", async () => {
    const user = userEvent.setup();
    renderPositions();

    await user.click(
      within(balanceRow()).getByRole("button", {
        name: "Active orders for Bucks McMoneyface",
      }),
    );

    const location = screen.getByTestId("location");
    expect(location).toHaveAttribute("data-pathname", "/orders");
    const search = new URLSearchParams(
      location.getAttribute("data-search") ?? "",
    );
    expect(search.get("account")).toBe("Bucks McMoneyface");
    expect(search.get("status")).toBe(ACTIVE_STATUS_QUERY);
  });

  it("counts proceeds without adjustment rights", () => {
    const denied = {
      can: (id: string) => id !== "accounts.adjustments.apply.post",
    };
    const view = renderPositions("/positions", denied);
    expect(screen.getAllByRole("columnheader")).toHaveLength(10);
    expect(within(screen.getByRole("table")).getAllByRole("cell")).toHaveLength(
      10,
    );
    view.unmount();
    useBalancesMock.mockReturnValue({
      load: { state: "loading", data: null, error: null },
      reload: vi.fn(),
    });
    renderPositions("/positions", denied);
    expect(skeletonColumns()).toBe(10);
  });

  it("spans the balance and draft rows over every column, the account included", async () => {
    const user = userEvent.setup();
    renderPositions();

    expect(await balanceTableSpans(user)).toEqual({
      columns: 11,
      balance: 11,
      expanded: 11,
      draft: 11,
      expandedDraft: 11,
    });
  });

  it("counts a typed draft account as a field to reset", async () => {
    const user = userEvent.setup();
    renderPositions();

    const panel = await openDraftPanel(user);
    const resetAll = within(panel).getByRole("button", { name: /reset all/i });
    expect(resetAll).toBeDisabled();
    await user.type(within(panel).getByLabelText("Account"), "my");
    expect(resetAll).toBeEnabled();
  });

  it("seeds, suggests and clears the cloned account in the adjust dialog", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?tab=history");

    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Adjust position",
    });
    const accountField = within(dialog).getByLabelText("Account");
    expect(accountField).toHaveValue("Bucks McMoneyface");
    await waitFor(() =>
      expect(fetchAccountsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "Bucks McMoneyface" }),
        expect.any(AbortSignal),
      ),
    );

    await user.click(within(dialog).getByRole("button", { name: "Clear all" }));
    expect(accountField).toHaveValue("");
  });

  it("sizes both loading skeletons to the account column", async () => {
    const user = userEvent.setup();

    expect(await loadingSkeletonColumns(user)).toEqual({
      positions: 11,
      history: 10,
    });
  });

  it("lays the account and asset fields out in two columns", async () => {
    const user = userEvent.setup();
    renderPositions();

    const grids = await identityGridClasses(user);
    expect(grids.panel).toContain("md:grid-cols-2");
    expect(grids.dialog).toContain("grid-cols-2");
  });
});

describe("Positions page with accounts hidden", () => {
  // Lists hold the default account's rows only, as the server narrows them.
  const mainBalance: Balance = { ...balance, account: "main" };
  const mainAdjustment: Adjustment = {
    ...acceptedAdjustment({
      type: "withdrawal",
      asset: "AAPL",
      balance: { mode: "delta", value: "25" },
      realizedPnl: "-12.50",
    }),
    account: "main",
  };

  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
    useBalancesMock.mockReturnValue(readyPage<Balance>([mainBalance]));
    useAdjustmentsMock.mockReturnValue(readyPage<Adjustment>([mainAdjustment]));
    createAdjustmentMock.mockImplementation(async (code: string, body) => ({
      ...acceptedAdjustment(body as unknown as Adjustment["request"]),
      account: code,
    }));
  });

  it("drops the closing zeros of a row's P&L and of nothing else", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...mainBalance,
          available: "5.50",
          held: "3.50",
          averageEntryPrice: "185.50",
          realizedPnl: "0.00",
          unrealizedPnl: "12.50",
          shortProceeds: [{ currency: "USD", amount: "7.50", costBasis: "" }],
        },
      ]),
    );
    renderPositions();

    const row = within(
      screen
        .getByRole("button", { name: "Open adjustment panel for AAPL" })
        .closest("tr")!,
    );
    expect(row.getByText("0").closest("td")).toHaveClass(
      "text-[var(--pnl-flat)]",
    );
    expect(row.getByText("+12.5").closest("td")).toHaveClass(
      "text-[var(--pnl-pos)]",
    );
    for (const kept of ["5.50", "3.50", "185.50", "7.50"]) {
      expect(row.getByText(kept)).toBeVisible();
    }
  });

  it("drops the closing zeros of the P&L in the editor and its outcome, not in the input", async () => {
    const user = userEvent.setup();
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        { ...mainBalance, available: "5.50", realizedPnl: "-0.10" },
      ]),
    );
    createAdjustmentMock.mockImplementation(async (_account, body) => {
      const adjustment = acceptedAdjustment(
        body as unknown as Adjustment["request"],
      );
      return {
        ...adjustment,
        accepted: { ...adjustment.accepted!, balanceResult: "600.50" },
      };
    });
    renderPositions();
    await user.click(
      screen.getByRole("button", { name: "Open adjustment panel for AAPL" }),
    );
    const scope = within(screen.getByRole("region", { name: "Adjustment" }));
    expect(scope.getByText("-0.1")).toBeVisible();
    expect(scope.getByText("5.50")).toBeVisible();

    const input = scope.getByLabelText("Realized P&L");
    await user.type(input, "12.50");
    expect(input).toHaveValue("12.50");
    expect(scope.getByText("+12.5")).toBeVisible();

    await user.type(
      scope.getByLabelText("Available adjustment amount"),
      "600.50",
    );
    await user.click(scope.getByRole("button", { name: "Manual correction" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));
    const outcome = await scope.findByText("realized P&L");
    expect(outcome.nextElementSibling).toHaveTextContent(/^12\.5$/);
    expect(scope.getByText("balance").nextElementSibling).toHaveTextContent(
      /^600\.50$/,
    );
    expect(createAdjustmentMock).toHaveBeenCalledWith(
      "main",
      expect.objectContaining({ realizedPnl: "12.50" }),
      "reject",
      "reject",
    );
  });

  it.each([
    [true, "-12.50"],
    [false, "-12.5"],
  ])(
    "writes the P&L of the history with accounts shown %s as %s",
    async (accounts, shown) => {
      setAccountScope({
        accounts,
        account: accounts ? "" : "main",
        accountPnlReset: false,
      });
      const adjustment = acceptedAdjustment({
        type: "correction",
        asset: "AAPL",
        balance: { mode: "absolute", value: "25.50" },
        realizedPnl: "-12.50",
      });
      useAdjustmentsMock.mockReturnValue(
        readyPage<Adjustment>([
          {
            ...adjustment,
            accepted: { ...adjustment.accepted!, balanceResult: "25.50" },
          },
        ]),
      );
      renderPositions("/positions?tab=history");

      expect(
        await screen.findByText(`balance =25.50 · realized P&L =${shown}`),
      ).toBeVisible();
      expect(
        screen.getByText(`balance 25.50 · realized P&L ${shown}`),
      ).toBeVisible();
    },
  );

  it("shows no account or group surface on either tab", async () => {
    const user = userEvent.setup();
    renderPositions();

    for (const [name, surface] of Object.entries(
      await accountSurfaces(user, mainBalance.account),
    )) {
      expect(surface, name).toBeNull();
    }
  });

  it("keeps URL account and group filters out of requests, suggestions, CSV and the share link", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?account=desk-alpha&group=equity-desks");

    expect(useBalancesMock).toHaveBeenCalled();
    for (const [filters] of useBalancesMock.mock.calls) {
      expect(filters?.account).toBeUndefined();
      expect(filters?.groupCode).toBeUndefined();
    }
    expect(useAdjustmentsMock).toHaveBeenCalled();
    for (const [filters] of useAdjustmentsMock.mock.calls) {
      expect(filters?.account).toBeUndefined();
    }
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
    const params = shareLinkParams(filterSetShare("button"));
    expect(params.has("account")).toBe(false);
    expect(params.has("group")).toBe(false);
    expect(await exportedPositionFilters(user)).toEqual({});
    expect(fetchAccountsMock).not.toHaveBeenCalled();
    expect(fetchGroupsMock).not.toHaveBeenCalled();
  });

  it("names no account on a balance row and links its active orders without one", async () => {
    const user = userEvent.setup();
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    renderPositions();

    expect(
      screen.getByRole("button", { name: "Open adjustment panel for AAPL" }),
    ).toBeInTheDocument();
    const activeOrders = screen.getByRole("button", { name: "Active orders" });
    fireEvent.click(activeOrders, { metaKey: true });
    const href = open.mock.calls[0]?.[0];
    open.mockRestore();
    expect(href).toEqual(expect.stringContaining("/orders?"));
    const opened = new URL(String(href), window.location.origin);
    expect(opened.searchParams.has("account")).toBe(false);
    expect(opened.searchParams.get("status")).toBe(ACTIVE_STATUS_QUERY);

    await user.click(activeOrders);
    const location = screen.getByTestId("location");
    expect(location).toHaveAttribute("data-pathname", "/orders");
    const search = new URLSearchParams(
      location.getAttribute("data-search") ?? "",
    );
    expect(search.has("account")).toBe(false);
    expect(search.get("status")).toBe(ACTIVE_STATUS_QUERY);
  });

  it("opens a balance row's history filtered by its asset alone", async () => {
    const user = userEvent.setup();
    renderPositions();

    const row = screen
      .getByRole("button", { name: "Open adjustment panel for AAPL" })
      .closest("tr");
    if (!row) {
      throw new Error("balance row not found");
    }
    await user.click(row);

    expect(await screen.findByText("Adjustment history")).toBeInTheDocument();
    const filters = useAdjustmentsMock.mock.calls.at(-1)?.[0];
    expect(filters?.asset).toBe("AAPL");
    expect(filters?.account).toBeUndefined();
  });

  it("counts proceeds without adjustment rights", () => {
    const denied = {
      can: (id: string) => id !== "accounts.adjustments.apply.post",
    };
    const view = renderPositions("/positions", denied);
    expect(screen.getAllByRole("columnheader")).toHaveLength(9);
    expect(within(screen.getByRole("table")).getAllByRole("cell")).toHaveLength(
      9,
    );
    view.unmount();
    useBalancesMock.mockReturnValue({
      load: { state: "loading", data: null, error: null },
      reload: vi.fn(),
    });
    renderPositions("/positions", denied);
    expect(skeletonColumns()).toBe(9);
  });

  it("spans the balance and draft rows over every column without the account", async () => {
    const user = userEvent.setup();
    renderPositions();

    expect(await balanceTableSpans(user)).toEqual({
      columns: 10,
      balance: 10,
      expanded: 10,
      draft: 10,
      expandedDraft: 10,
    });
  });

  it("posts inline-panel adjustments to the default account", async () => {
    const user = userEvent.setup();
    renderPositions();

    const scope = within(await openDraftPanel(user));
    expect(scope.queryByLabelText("Account")).not.toBeInTheDocument();
    const resetAll = scope.getByRole("button", { name: /reset all/i });
    expect(resetAll).toBeDisabled();

    await user.type(scope.getByLabelText("Asset"), "AAPL");
    await user.type(scope.getByLabelText("Available adjustment amount"), "600");
    await user.click(scope.getByRole("button", { name: "Deposit" }));
    expect(resetAll).toBeEnabled();
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));

    await user.click(resetAll);
    expect(resetAll).toBeDisabled();
    await user.type(scope.getByLabelText("Asset"), "MSFT");
    await user.type(scope.getByLabelText("Available adjustment amount"), "5");
    await user.click(scope.getByRole("button", { name: "Withdrawal" }));
    await user.click(scope.getByRole("button", { name: /submit adjustment/i }));
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(2));

    expect(createAdjustmentMock.mock.calls).toEqual([
      [
        "main",
        {
          type: "deposit",
          asset: "AAPL",
          balance: { mode: "absolute", value: "600" },
        },
        "reject",
        "reject",
      ],
      [
        "main",
        {
          type: "withdrawal",
          asset: "MSFT",
          balance: { mode: "absolute", value: "5" },
        },
        "reject",
        "reject",
      ],
    ]);
    expect(fetchAccountsMock).not.toHaveBeenCalled();
  });

  it("posts adjust-dialog adjustments to the default account", async () => {
    const user = userEvent.setup();
    renderPositions("/positions?tab=history");

    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    const scope = within(
      await screen.findByRole("dialog", { name: "Adjust position" }),
    );
    expect(scope.queryByLabelText("Account")).not.toBeInTheDocument();
    await user.click(scope.getByRole("button", { name: "Submit" }));
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(1));

    await user.click(scope.getByRole("button", { name: "Clear all" }));
    await user.type(scope.getByLabelText("Asset"), "MSFT");
    await user.type(scope.getByLabelText("Realized P&L"), "5");
    await user.click(scope.getByRole("button", { name: "Manual correction" }));
    await user.click(scope.getByRole("button", { name: "Submit" }));
    await waitFor(() => expect(createAdjustmentMock).toHaveBeenCalledTimes(2));

    expect(createAdjustmentMock.mock.calls).toEqual([
      [
        "main",
        {
          type: "withdrawal",
          asset: "AAPL",
          balance: { mode: "delta", value: "25" },
          realizedPnl: "-12.50",
        },
        "reject",
        "reject",
      ],
      [
        "main",
        { type: "correction", asset: "MSFT", realizedPnl: "5" },
        "reject",
        "reject",
      ],
    ]);
    expect(fetchAccountsMock).not.toHaveBeenCalled();
  });

  it("sizes both loading skeletons without the account column", async () => {
    const user = userEvent.setup();

    expect(await loadingSkeletonColumns(user)).toEqual({
      positions: 10,
      history: 9,
    });
  });

  it("gives the asset field the whole row", async () => {
    const user = userEvent.setup();
    renderPositions();

    const grids = await identityGridClasses(user);
    expect(grids.panel).not.toContain("md:grid-cols-2");
    expect(grids.dialog).not.toContain("grid-cols-2");
  });
});

/** The tab bar box: present only while at least one tab is offered. */
const TAB_BAR = "div.w-fit.gap-1.rounded-card.bg-surface-2.p-1";

describe("Positions under split host rights", () => {
  const denying = (denied: string) => ({
    can: (routeId: string) => routeId !== denied,
  });

  it("neither requests nor shows the history when adjustments.list.get is denied", async () => {
    let container!: HTMLElement;
    await act(async () => {
      ({ container } = renderPositions(
        "/positions?tab=history",
        denying("adjustments.list.get"),
      ));
    });

    expect(container.querySelector(TAB_BAR)).not.toBeNull();
    expect(screen.queryByRole("button", { name: "History" })).toBeNull();
    expect(screen.getByRole("button", { name: "Positions" })).toBeVisible();
    expect(screen.getByText("AAPL")).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "Export history CSV" }),
    ).toBeNull();
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(false);
    expect(useBalancesMock.mock.calls.at(-1)?.[1]).toBe(true);
  });

  it("neither requests nor shows the balances when balances.list.get is denied", async () => {
    await act(async () => {
      renderPositions("/positions?sort=type", denying("balances.list.get"));
    });
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[0]).toMatchObject({
      sort: "type",
      order: "asc",
    });

    expect(screen.queryByRole("button", { name: "Positions" })).toBeNull();
    expect(screen.getByRole("button", { name: "History" })).toBeVisible();
    expect(
      screen.getByRole("button", { name: "Export history CSV" }),
    ).toBeVisible();
    expect(screen.queryByText("AAPL")).toBeNull();
    expect(useBalancesMock.mock.calls.at(-1)?.[1]).toBe(false);
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(true);
  });

  it("shows neither list nor export when both lists are denied", async () => {
    let container!: HTMLElement;
    await act(async () => {
      ({ container } = renderPositions("/positions", {
        can: (routeId: string) =>
          routeId !== "balances.list.get" && routeId !== "adjustments.list.get",
      }));
    });

    expect(screen.queryByRole("button", { name: "Positions" })).toBeNull();
    expect(screen.queryByRole("button", { name: "History" })).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Export history CSV" }),
    ).toBeNull();
    expect(container.querySelector(TAB_BAR)).toBeNull();
    expect(screen.queryByText("AAPL")).toBeNull();
    expect(useBalancesMock.mock.calls.at(-1)?.[1]).toBe(false);
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(false);
  });

  it("offers no adjustment opener when accounts.adjustments.apply.post is denied", async () => {
    await act(async () => {
      renderPositions("/positions", denying("accounts.adjustments.apply.post"));
    });

    expect(screen.getByText("AAPL")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Adjustment" })).toBeNull();
    expect(
      screen.queryByRole("columnheader", { name: /Adjustment/ }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: /open .*adjustment panel/i }),
    ).toBeNull();
  });

  it("offers no clone of a history record when accounts.adjustments.apply.post is denied", async () => {
    useAdjustmentsMock.mockReturnValue(
      readyPage<Adjustment>([
        acceptedAdjustment({ type: "deposit", asset: "AAPL" }),
      ]),
    );
    await act(async () => {
      renderPositions(
        "/positions?tab=history",
        denying("accounts.adjustments.apply.post"),
      );
    });

    expect(screen.getByText("adj-alpha-10")).toBeVisible();
    expect(
      screen.queryByRole("button", { name: /clone adj-alpha-10/i }),
    ).toBeNull();
  });

  it("offers no adjustment opener in the empty state when accounts.adjustments.apply.post is denied", async () => {
    useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    await act(async () => {
      renderPositions("/positions", denying("accounts.adjustments.apply.post"));
    });

    expect(screen.getByText("No balances")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Adjustment" })).toBeNull();
  });

  it("keeps the account and group filters as free text when their list routes are denied", async () => {
    const user = userEvent.setup();
    renderPositions("/positions", {
      can: (routeId: string) =>
        routeId !== "accounts.list.get" && routeId !== "groups.list.get",
    });

    await user.type(screen.getByLabelText("Filter by account"), "desk");
    await user.type(screen.getByLabelText("Filter by group"), "equ");
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 400));
    });

    expect(screen.getByLabelText("Filter by account")).toHaveValue("desk");
    expect(screen.getByLabelText("Filter by group")).toHaveValue("equ");
    expect(fetchAccountsMock).not.toHaveBeenCalled();
    expect(fetchGroupsMock).not.toHaveBeenCalled();
  });

  it("does not load account currencies for the advanced filters when accounts.list.get is denied", async () => {
    const user = userEvent.setup();
    renderPositions("/positions", denying("accounts.list.get"));

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    await screen.findByRole("dialog");

    expect(fetchAccountsMock).not.toHaveBeenCalled();
  });

  it("keeps the adjustment openers when only the history list is denied", async () => {
    await act(async () => {
      renderPositions("/positions", denying("adjustments.list.get"));
    });

    expect(screen.getByRole("button", { name: "Adjustment" })).toBeVisible();
    expect(
      screen.getByRole("columnheader", { name: /Adjustment/ }),
    ).toBeVisible();
    expect(
      screen.getByRole("button", {
        name: /open adjustment panel for .*AAPL/i,
      }),
    ).toBeVisible();
  });
});

it.each(["source", "status", "order", "sort"])(
  "refuses unknown %s in a shared link",
  async (name) => {
    renderPositions("/positions?tab=history&" + name + "=unrecognized");
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toHaveTextContent(name);
  },
);

it.each(["availableMode=before", "updatedAtMode=eq"])(
  "blocks positions for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderPositions("/positions?" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(useBalancesMock.mock.calls.at(-1)?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useBalancesMock.mock.calls.at(-1)?.[1]).toBe(true);
  },
);

it.each(["atMode=eq", "sort=held"])(
  "blocks positions?tab=history for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderPositions("/positions?tab=history&" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(true);
  },
);

it("link recovery removes just the positions sort, then fixes one range", async () => {
  const user = userEvent.setup();
  renderPositions(
    "/positions?asset=AAPL&availableMode=bad&heldMode=bad&sort=bad",
  );
  const warning = screen.getByText(/Unknown filter in this link/);
  expect(warning).toHaveTextContent("sort");
  expect(warning).toHaveTextContent("availableMode");
  await user.click(screen.getByRole("button", { name: "Clear sort" }));
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog"));
  await user.type(dialog.getAllByPlaceholderText("Value")[0], "2");
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  const remaining = screen.getByText(/Unknown filter in this link/);
  expect(remaining).toHaveTextContent("heldMode");
  expect(remaining).not.toHaveTextContent(/availableMode|sort/);
  expect(useBalancesMock.mock.calls.at(-1)?.[1]).toBe(false);
  expect(lastBalanceFilters()?.asset).toBe("AAPL");
});

it("link recovery withholds sharing until reset", async () => {
  const user = userEvent.setup();
  renderPositions("/positions?sort=bad");
  const share = () =>
    screen.queryByRole("button", {
      name: /copy a link to the current filter set/i,
    });
  expect(share()).toBeNull();
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(share()).toBeVisible();
});

it("keeps history rows while typing time and clears time immediately", () => {
  const adjustment = acceptedAdjustment({
    type: "deposit",
    asset: "USD",
    balance: { mode: "absolute", value: "10" },
  });
  useAdjustmentsMock.mockImplementation((_, enabled) =>
    enabled
      ? readyPage([adjustment])
      : {
          load: { state: "loading", data: null, error: null },
          reload: vi.fn(),
        },
  );
  const initial = "2026-01-01T12:00";
  renderPositions("/positions?tab=history&atMin=" + initial);
  const field = screen.getByDisplayValue(initial);
  fireEvent.change(field, { target: { value: "2026-01-02T12:00" } });
  expect(screen.getByText("adj-alpha-10")).toBeVisible();
  expect(lastAdjustmentsFilter()?.atMin).toBe(new Date(initial).toISOString());
  fireEvent.change(field, { target: { value: "" } });
  expect(useAdjustmentsMock.mock.lastCall?.[1]).toBe(true);
  expect(lastAdjustmentsFilter()?.atMin).toBeUndefined();
  expect(lastAdjustmentsFilter()?.atMode).toBeUndefined();
});

it.each(["atMin", "atMax"])(
  "never restores cleared history %s while typing its replacement",
  (key) => {
    const min = "2026-01-01T12:00";
    const max = "2026-01-03T12:00";
    renderPositions(
      `/positions?tab=history&atMode=between&atMin=${min}&atMax=${max}`,
    );
    const field = screen.getByDisplayValue(key === "atMin" ? min : max);
    expect(lastAdjustmentsFilter()?.atMode).toBe("between");
    fireEvent.change(field, { target: { value: "" } });
    fireEvent.change(field, { target: { value: "2026-01-02T12:00" } });
    expect(lastAdjustmentsFilter()?.atMode).toBeUndefined();
  },
);

it("link recovery never polls with a refused time operand after reset", async () => {
  const user = userEvent.setup();
  renderPositions("/positions?tab=history&atMode=bad&atMin=2026-01-01T12%3A00");
  expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  await waitFor(() =>
    expect(useAdjustmentsMock.mock.calls.at(-1)?.[1]).toBe(true),
  );
  const first = useAdjustmentsMock.mock.calls.find(([, enabled]) => enabled);
  expect(first?.[0]?.atMode).toBeUndefined();
  expect(first?.[0]?.atMin).toBeUndefined();
});

it.each([
  ["available", "Available"],
  ["held", "Held"],
  ["incoming", "Incoming"],
  ["averageEntryPrice", "Avg entry price"],
  ["realizedPnl", "Realized P&L"],
  ["updatedAt", "Updated"],
])("lets Positions confirm a refused %s operator", async (key, name) => {
  const user = userEvent.setup();
  const time = key === "updatedAt";
  const min = time ? "2026-01-01T12:00" : "1";
  const bound = time ? "updatedAfter" : key + "Min";
  const currency =
    key === "averageEntryPrice" || key === "realizedPnl"
      ? `&${key}Currency=USD`
      : "";
  renderPositions(`/positions?${key}Mode=bogus&${bound}=${min}${currency}`);
  expect(useBalancesMock.mock.lastCall?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog"));
  const operator = dialog.getByRole("combobox", { name });
  expect(operator.textContent).toBe("");
  await chooseDialogOption(user, operator, time ? /after/i : /Equals/);
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  expect(useBalancesMock.mock.lastCall?.[1]).toBe(true);
  expect(lastBalanceFilters()).toMatchObject({
    [key + "Mode"]: time ? "after" : "eq",
    [bound]: time ? new Date(min).toISOString() : min,
  });
});

it("gives the positions table the whole width", () => {
  renderPositions();
  expect(screen.getByRole("main").firstElementChild).not.toHaveClass(
    "max-w-[var(--content-max)]",
  );
});

it("sends and shows the same Positions time bound after between", async () => {
  const user = userEvent.setup();
  const min = "2026-01-01T12:00";
  const max = "2026-01-02T12:00";
  renderPositions(
    `/positions?updatedAtMode=between&updatedAfter=${min}&updatedBefore=${max}`,
  );
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog"));
  await chooseDialogOption(
    user,
    dialog.getByRole("combobox", { name: "Updated" }),
    /before/i,
  );
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  await waitFor(() =>
    expect(lastBalanceFilters()).toMatchObject({
      updatedAtMode: "before",
      updatedBefore: new Date(min).toISOString(),
    }),
  );
  expect(lastBalanceFilters()).not.toHaveProperty("updatedAfter");
  expect(screen.getByText(`Updated: before ${min}`)).toBeVisible();
});

it.each([
  "updatedAtMode=between&updatedAfter=2026-01-01T12:00",
  "availableMode=between&availableMin=1",
  "realizedPnlMode=between&realizedPnlMin=1&realizedPnlCurrency=USD",
])(
  "neither sends nor shows a Positions range that misses a bound: %s",
  (query) => {
    renderPositions("/positions?" + query);
    const names = [...new URLSearchParams(query).keys()];
    const sent = Object.keys(lastBalanceFilters() ?? {});
    expect(sent.filter((name) => names.includes(name))).toEqual([]);
    expect(
      screen.queryByRole("button", { name: "Remove advanced filter" }),
    ).toBeNull();
    expect(screen.queryByText(/active filters/i)).toBeNull();
  },
);

it("removes ranges that have no chip with all advanced filters", async () => {
  const user = userEvent.setup();
  renderPositions(
    "/positions?availableMode=gt&availableMin=1&incomingMode=between&incomingMax=20" +
      "&heldMode=bad&heldMin=5&updatedAtMode=between&updatedAfter=2026-01-01T12:00",
  );
  await user.click(
    screen.getByRole("button", { name: "Remove all advanced filters" }),
  );
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  const shared = [...shareLinkParams(filterSetShare("button")).keys()];
  expect(
    shared.filter((name) => /^(available|incoming|held|updated)/.test(name)),
  ).toEqual([]);
  expect(useBalancesMock.mock.lastCall?.[1]).toBe(true);
  expect(lastBalanceFilters()).not.toHaveProperty("availableMode");
});

it("returns to the first page with all advanced filters removed", async () => {
  const user = userEvent.setup();
  useBalancesMock.mockReturnValue(ready({ items: [balance], total: 100 }));
  renderPositions("/positions?availableMode=gt&availableMin=1");
  await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
  expect(lastBalanceFilters()?.offset).toBe(50);
  await user.click(
    screen.getByRole("button", { name: "Remove all advanced filters" }),
  );
  expect(lastBalanceFilters()?.offset).toBe(0);
});

it.each(["atMode=between&atMin", "atMode=after&atMax"])(
  "does not call the history filtered by an unsent %s",
  (bound) => {
    renderPositions(`/positions?tab=history&${bound}=2026-01-01T12:00`);
    expect(lastAdjustmentsFilter()?.atMode).toBeUndefined();
    expect(screen.queryByText(/active filters/i)).toBeNull();
  },
);

it("clears an unsent history bound with the other filters", async () => {
  const user = userEvent.setup();
  renderPositions(
    "/positions?tab=history&source=system&atMode=between&atMin=2026-01-01T12:00",
  );
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(screen.queryByDisplayValue("2026-01-01T12:00")).toBeNull();
  const shared = shareLinkParams(filterSetShare("button"));
  expect(shared.has("atMode")).toBe(false);
  expect(shared.has("atMin")).toBe(false);
});

it.each([
  ["", 50],
  ["&atMode=between&atMin=2026-01-01T12:00", 50],
  ["&atMode=after&atMin=2026-01-01T12:00", 0],
])(
  "clears history filters%s from the positions and leaves offset %i",
  async (time, offset) => {
    const user = userEvent.setup();
    useAdjustmentsMock.mockReturnValue(
      ready({
        items: [
          acceptedAdjustment({
            type: "deposit",
            asset: "USD",
            balance: { mode: "absolute", value: "10" },
          }),
        ],
        total: 100,
      }),
    );
    renderPositions(
      "/positions?tab=history&availableMode=gt&availableMin=1" + time,
    );
    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
    expect(lastAdjustmentsFilter()?.offset).toBe(50);
    await user.click(screen.getByRole("button", { name: "Positions" }));
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    await waitFor(() =>
      expect(lastBalanceFilters()).not.toHaveProperty("availableMode"),
    );
    expect(lastAdjustmentsFilter()?.offset).toBe(offset);
    await user.click(screen.getByRole("button", { name: "History" }));
    expect(lastAdjustmentsFilter()?.offset).toBe(offset);
    expect(screen.queryByDisplayValue("2026-01-01T12:00")).toBeNull();
  },
);

it.each([
  ["", 50],
  ["&availableMode=between&availableMin=1", 50],
  ["&availableMode=gt&availableMin=1", 0],
])(
  "clears positions filters%s from the history and leaves offset %i",
  async (range, offset) => {
    const user = userEvent.setup();
    useBalancesMock.mockReturnValue(ready({ items: [balance], total: 100 }));
    renderPositions("/positions?source=system" + range);
    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
    expect(lastBalanceFilters()?.offset).toBe(50);
    await user.click(screen.getByRole("button", { name: "History" }));
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(lastBalanceFilters()?.offset).toBe(offset);
    await user.click(screen.getByRole("button", { name: "Positions" }));
    expect(lastBalanceFilters()?.offset).toBe(offset);
    const shared = shareLinkParams(filterSetShare("button"));
    expect(shared.has("availableMode")).toBe(false);
    expect(shared.has("availableMin")).toBe(false);
  },
);

it("shows the bound a Positions less than link sends", () => {
  const after = "2026-01-01T12:00";
  const before = "2026-01-02T12:00";
  renderPositions(
    "/positions?availableMode=less_than&availableMin=1&availableMax=9" +
      `&updatedAtMode=less_than&updatedAfter=${after}&updatedBefore=${before}`,
  );
  expect(lastBalanceFilters()).toMatchObject({
    availableMode: "less_than",
    availableMax: "1",
    updatedAtMode: "less_than",
    updatedBefore: new Date(before).toISOString(),
  });
  expect(screen.getByText("Available: Less than 1")).toBeVisible();
  expect(screen.getByText(`Updated: Less than ${before}`)).toBeVisible();
});

it("edits and shares the bound a Positions less than link on time sends", async () => {
  const user = userEvent.setup();
  const before = "2026-01-02T12:00";
  const edited = "2026-01-03T12:00";
  const page = renderPositions(
    "/positions?updatedAtMode=less_than&updatedAfter=2026-01-01T12:00" +
      `&updatedBefore=${before}`,
  );
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog"));
  const field = dialog.getByDisplayValue(/^2026-/);
  expect(field).toHaveValue(before);
  fireEvent.change(field, { target: { value: edited } });
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  const sent = {
    updatedAtMode: "less_than",
    updatedBefore: new Date(edited).toISOString(),
  };
  await waitFor(() => expect(lastBalanceFilters()).toMatchObject(sent));
  expect(lastBalanceFilters()).not.toHaveProperty("updatedAfter");
  expect(screen.getByText(`Updated: Less than ${edited}`)).toBeVisible();

  const shared = shareLinkUrl(filterSetShare("button"));
  page.unmount();
  useBalancesMock.mockClear();
  renderPositions(shared.pathname + shared.search);
  expect(lastBalanceFilters()).toMatchObject(sent);
  expect(screen.getByText(`Updated: Less than ${edited}`)).toBeVisible();
});

it.each([
  ["source=bad", "Source"],
  ["status=bad", "Status"],
  ["type=all&type=venue_fee", "Type"],
])("leaves refused history %s unselected", async (query, name) => {
  const user = userEvent.setup();
  renderPositions("/positions?tab=history&" + query);
  await confirmRefusedSegment(user, name, "All");
});

it("lets Positions confirm after for a refused time operator", async () => {
  const user = userEvent.setup();
  const min = "2026-01-01T12:00";
  renderPositions("/positions?tab=history&atMode=bogus&atMin=" + min);
  expect(useAdjustmentsMock.mock.lastCall?.[1]).toBe(false);
  const operator = screen.getByRole("combobox", { name: "Filter operator" });
  expect(operator.textContent).toBe("");
  await user.click(operator);
  await user.click(screen.getByRole("option", { name: /after/i }));
  expect(useAdjustmentsMock.mock.lastCall?.[1]).toBe(true);
  expect(lastAdjustmentsFilter()).toMatchObject({
    atMode: "after",
    atMin: new Date(min).toISOString(),
  });
});

it.each([
  "account=desk&asset=BTC&availableMode=gt&availableMin=1&sort=available&order=desc",
  "tab=history&source=system&type=venue_fee&status=accepted&sort=at&order=desc",
])("reopens the Positions share link for %s", (query) => {
  reopenFilterLink(renderPositions, "/positions?" + query);
});

it.each([
  [
    "adjustments.list.get",
    "status=bogus",
    /Unknown filter in this link.*status/,
  ],
  ["adjustments.list.get", "type=bogus", /unknown adjustment type/],
  [
    "balances.list.get",
    "availableMode=bogus",
    /Unknown filter in this link.*availableMode/,
  ],
] as const)(
  "shows and clears the hidden tab issue with %s denied for %s",
  (denied, query, message) => {
    renderPositions("/positions?" + query, {
      can: (route) => route !== denied,
    });
    expect(screen.getByText(message)).toBeVisible();
    expect(
      screen.queryByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    ).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /clear all filters/i }));
    expect(screen.queryByText(message)).toBeNull();
    expect(filterSetShare("button")).toBeVisible();
  },
);

it.each(["Clear all", "Remove advanced"])(
  "discards a refused range with %s",
  async (action) => {
    const user = userEvent.setup();
    renderPositions(
      "/positions?availableMode=bad&availableMin=123&heldMode=bad",
    );
    expect(useBalancesMock.mock.lastCall?.[1]).toBe(false);
    const open = () =>
      user.click(screen.getByRole("button", { name: /more filters/i }));
    if (action === "Clear all") {
      await user.click(
        screen.getByRole("button", { name: /clear all filters/i }),
      );
    } else {
      await open();
      const dialog = within(screen.getByRole("dialog"));
      await user.click(
        dialog.getByRole("button", { name: "Remove advanced filter" }),
      );
      await user.click(
        dialog.getByRole("button", { name: /apply advanced filter/i }),
      );
    }
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useBalancesMock.mock.lastCall?.[1]).toBe(true);
    await open();
    expect(
      within(screen.getByRole("dialog")).queryByDisplayValue("123"),
    ).toBeNull();
  },
);

describe("short proceeds", () => {
  const base = { asset: "AAPL", type: "deposit" } as const;
  const pair = {
    currency: "USD",
    amount: { mode: "absolute", value: "120" },
  } as const;
  const request = { ...base, shortProceeds: pair };
  const submitName = /^Submit( adjustment)?$/;
  const userField = (field: HTMLElement, value: string) =>
    fireEvent.change(field, { target: { value } });
  const currency = (ui: ReturnType<typeof within>) =>
    ui.getByLabelText("Short proceeds currency");
  const amount = (ui: ReturnType<typeof within>) =>
    ui.getByLabelText("Short proceeds adjustment amount");
  const costName = "Short proceeds cost";
  const cost = (ui: ReturnType<typeof within>) => ui.getByLabelText(costName);
  const submit = (ui: ReturnType<typeof within>) =>
    ui.getByRole("button", { name: submitName });
  const expected = (body: unknown, code = account.code) =>
    expect(createAdjustmentMock.mock.calls).toEqual([
      [code, body, "reject", "reject"],
    ]);
  // The SDK's refusals of a proceeds adjustment.
  const refused = (reason: string, details: string) => ({
    code: "invalid_field_value",
    scope: "account",
    policy: "SpotFundsPolicy",
    reason,
    details,
  });
  const negativeProceeds = (amount: string) =>
    refused(
      "short-sale proceeds cannot be negative",
      `asset "AAPL": proceeds in "USD" would be ${amount}`,
    );
  const proceedsWithoutShort = refused(
    "short-sale proceeds held without a short position",
    'asset "AAPL": available 0, held 0 is not short, but short-sale proceeds remain held',
  );
  const selfCurrency =
    "short proceeds currency must differ from the adjusted asset";
  const refuseSelf = makeApi(async () => {
    const problem = jsonResponse(
      {
        type: "about:blank",
        title: "Unprocessable Content",
        status: 422,
        detail: selfCurrency,
        errors: [
          {
            code: "validation",
            pointer: "/shortProceeds/currency",
            constraint: "unsupported_value",
          },
        ],
      },
      422,
    );
    problem.headers.set("Content-Type", "application/problem+json");
    return problem;
  }).createAdjustment;
  const missingAsset = (asset: string) =>
    makeApi(async () =>
      jsonResponse(
        {
          error: {
            code: "asset_missing",
            message: `asset "${asset}" does not exist`,
            asset,
          },
        },
        404,
      ),
    ).createAdjustment;
  // The account is in USD, and proceeds in the account currency cost themselves.
  function response(
    delta: string,
    result: string,
    body: Adjustment["request"] = request,
    costBasis = result === "0" ? "" : result,
  ) {
    const row = acceptedAdjustment(body);
    row.accepted!.shortProceeds = [
      { currency: body.shortProceeds!.currency, delta, result, costBasis },
    ];
    return row;
  }
  async function editor(
    kind: string,
    user: ReturnType<typeof userEvent.setup>,
    body: Adjustment["request"] = request,
    denied?: string,
    shortProceeds = [
      { currency: "USD", amount: "100", costBasis: "100" },
      { currency: "usd", amount: "15", costBasis: "16" },
    ],
  ) {
    const balances = readyPage([
      {
        ...balance,
        available: "-5",
        averageEntryPrice: "",
        incoming: "0",
        held: "0",
        shortProceeds,
      },
    ]);
    const history = readyPage([acceptedAdjustment(body)]);
    useBalancesMock.mockReturnValue(balances);
    useAdjustmentsMock.mockReturnValue(history);
    const dialog = kind === "clone";
    renderPositions(
      dialog ? "/positions?tab=history" : "/positions",
      denied ? { can: (id) => id !== denied } : undefined,
    );
    const open = async () => {
      await user.click(
        screen.getByRole("button", {
          name: dialog
            ? /clone adj-alpha-10/i
            : /open adjustment panel for bucks/i,
        }),
      );
      return within(
        screen.getByRole(dialog ? "dialog" : "region", {
          name: dialog ? "Adjust position" : "Adjustment",
        }),
      );
    };
    const ui = await open();
    if (!dialog) {
      await user.click(ui.getByRole("button", { name: "Deposit" }));
      userField(currency(ui), "USD");
      userField(amount(ui), "120");
    }
    return { ui, open, balances, history };
  }

  it.each(["0", "25"])(
    "allows a complete draft pair with average and value %s",
    async (value) => {
      const user = userEvent.setup();
      renderPositions();
      const ui = within(await openDraftPanel(user));
      userField(ui.getByLabelText("Account"), account.code);
      userField(ui.getByLabelText("Asset"), "AAPL");
      await user.click(ui.getByRole("button", { name: "Deposit" }));
      userField(ui.getByLabelText(/average entry price/i), "5");
      userField(amount(ui), value);
      expect(ui.getByText("Unknown")).toBeVisible();
      expect(submit(ui)).toBeDisabled();
      const available = ui.getByLabelText("Available adjustment amount");
      userField(available, "-5");
      expect(submit(ui)).toBeDisabled();
      await user.click(submit(ui));
      fireEvent.keyDown(amount(ui), { key: "Enter" });
      expect(ui.getByText("Enter the short proceeds currency.")).toBeVisible();
      expect(createAdjustmentMock).not.toHaveBeenCalled();
      userField(available, "");
      userField(currency(ui), "USD");
      expect(submit(ui)).toBeEnabled();
      const label = ui.getByText("Short proceeds");
      expect(label.lastChild).toBe(
        ui.getByRole("link", {
          name: "Video guide on YouTube: short proceeds",
        }),
      );
      const row = label.closest(".grid")!;
      expect(row.lastElementChild).toHaveTextContent(/^Result-$/);
      if (value === "0") fireEvent.keyDown(amount(ui), { key: "Enter" });
      else await user.click(submit(ui));
      expected({
        ...base,
        averageEntryPrice: "5",
        shortProceeds: { currency: "USD", amount: { mode: "absolute", value } },
      });
    },
  );
  it("uses exact case and registered suggestions without a computed result", async () => {
    const user = userEvent.setup();
    fetchAssetsMock.mockResolvedValue(
      ["USD", "USDC", "EUR", "AAPL", "AMD"].map((code) => ({ code })),
    );
    const { ui } = await editor("inline", user);
    const input = currency(ui);
    userField(input, "usd");
    expect(ui.getByText("15")).toBeVisible();
    await user.click(ui.getByLabelText("Short proceeds adjustment mode"));
    await user.click(screen.getByRole("option", { name: "delta" }));
    userField(amount(ui), "-10.00");
    fireEvent.focus(input);
    await screen.findByRole("option", { name: "USD" });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(input).toHaveValue("usd");
    expect(createAdjustmentMock).not.toHaveBeenCalled();
    expect(
      ui.getByText("Short proceeds").closest(".grid")!.lastElementChild,
    ).toHaveTextContent(/^Result-$/);
    await user.click(submit(ui));
    expected({
      ...base,
      shortProceeds: {
        currency: "usd",
        amount: { mode: "delta", value: "-10.00" },
      },
    });
    await user.click(ui.getByRole("button", { name: "Reset all" }));
    expect(input).toHaveValue("");
    expect(amount(ui)).toHaveValue("");
    userField(input, "A");
    fireEvent.focus(input);
    await screen.findByRole("option", { name: "AMD" });
    expect(screen.queryByRole("option", { name: "AAPL" })).toBeNull();
    userField(input, "E");
    await user.click(await screen.findByRole("option", { name: "EUR" }));
    expect(input).toHaveValue("EUR");
    expect(ui.getByText("EUR").parentElement).toHaveTextContent("0EUR");
    expect(submit(ui)).toBeDisabled();
  });
  it("skips currency lookups while submission disables the picker", async () => {
    const { ui } = await editor("inline", userEvent.setup());
    const pending = deferred<Adjustment>();
    createAdjustmentMock.mockReturnValueOnce(pending.promise);
    vi.useFakeTimers();
    try {
      userField(currency(ui), "EUR");
      fireEvent.click(submit(ui));
      expect(currency(ui)).toBeDisabled();
      await act(async () =>
        vi.advanceTimersByTimeAsync(DEFAULT_SEARCH_DEBOUNCE_MS),
      );
      expect(fetchAssetsMock).not.toHaveBeenCalledWith(
        expect.objectContaining({ code: "EUR" }),
        expect.anything(),
      );
    } finally {
      vi.useRealTimers();
    }
    await act(async () =>
      pending.resolve(
        response("120", "120", {
          ...request,
          shortProceeds: { ...pair, currency: "EUR" },
        }),
      ),
    );
  });
  it("keeps the highlighted currency across a re-render", async () => {
    const user = userEvent.setup();
    fetchAssetsMock.mockResolvedValue([{ code: "USD" }, { code: "USDC" }]);
    const { ui } = await editor("inline", user);
    const input = currency(ui);
    fireEvent.focus(input);
    const option = await screen.findByRole("option", { name: "USDC" });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(option).toHaveAttribute("aria-selected", "true");
    userField(amount(ui), "125");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(input).toHaveValue("USDC");
    await user.click(submit(ui));
    expected({
      ...base,
      shortProceeds: {
        currency: "USDC",
        amount: { mode: "absolute", value: "125" },
      },
    });
  });
  it("keeps USD during a stale USDC suggestion", async () => {
    const user = userEvent.setup();
    const pending = deferred<{ code: string }[]>();
    fetchAssetsMock.mockImplementation(({ code }) =>
      code === "USD" ? pending.promise : Promise.resolve([{ code: "USDC" }]),
    );
    const { ui } = await editor("inline", user);
    const input = currency(ui);
    userField(input, "USDC");
    fireEvent.focus(input);
    await screen.findByRole("option", { name: "USDC" });
    userField(input, "USD");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(ui.getByText("100")).toBeVisible();
    expect(createAdjustmentMock).not.toHaveBeenCalled();
    await user.click(submit(ui));
    expected(request);
    await act(async () => pending.resolve([{ code: "USD" }]));
  });
  /** Types a currency code and lets its suggestion lookup become due. */
  async function typeCurrency(ui: ReturnType<typeof within>, code: string) {
    vi.useFakeTimers();
    try {
      userField(currency(ui), code);
      await act(async () =>
        vi.advanceTimersByTimeAsync(DEFAULT_SEARCH_DEBOUNCE_MS),
      );
    } finally {
      vi.useRealTimers();
    }
  }
  it("looks up a typed currency with asset permission", async () => {
    const { ui } = await editor("inline", userEvent.setup());
    fetchAssetsMock.mockClear();
    await typeCurrency(ui, "GBP");
    expect(fetchAssetsMock).toHaveBeenCalledWith(
      expect.objectContaining({ code: "GBP" }),
      expect.anything(),
    );
  });
  it("shows a known missing amount as zero without asset permission", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("inline", user, request, "assets.list.get");
    fetchAssetsMock.mockClear();
    await typeCurrency(ui, "GBP");
    expect(ui.getByText("GBP").parentElement).toHaveTextContent("0GBP");
    expect(fetchAssetsMock).not.toHaveBeenCalled();
    userField(amount(ui), ".5");
    expect(ui.getByText(invalidDecimal)).toBeVisible();
    expect(submit(ui)).toBeDisabled();
    userField(amount(ui), "0.5");
    expect(submit(ui)).toBeEnabled();
  });
  it("restores a mixed clone and ignores an incomplete disabled pair", async () => {
    const user = userEvent.setup();
    const ordinary = {
      ...base,
      balance: { mode: "delta", value: "-2" },
    } as const;
    const mixed = {
      ...ordinary,
      shortProceeds: { currency: "EUR", amount: { mode: "delta", value: "0" } },
    } as const;
    const { ui, open, balances } = await editor("clone", user, mixed);
    const row = ui
      .getByRole("checkbox", { name: "Short proceeds" })
      .closest(".flex-col");
    expect(row).toHaveTextContent(/^Short proceedsdelta$/);
    // The guide stands in the panel form alone.
    expect(
      ui.queryByRole("link", {
        name: "Video guide on YouTube: short proceeds",
      }),
    ).not.toBeInTheDocument();
    expect(fetchBalancesMock).not.toHaveBeenCalled();
    expect(fetchBalancesPageMock).not.toHaveBeenCalled();
    expect(balances.reload).not.toHaveBeenCalled();
    userField(currency(ui), "");
    expect(submit(ui)).toBeDisabled();
    await user.click(submit(ui));
    expect(ui.getByText("Enter the short proceeds currency.")).toBeVisible();
    expect(createAdjustmentMock).not.toHaveBeenCalled();
    await user.click(ui.getByRole("button", { name: "Clear all" }));
    expect(
      ui.getByRole("checkbox", { name: "Short proceeds" }),
    ).not.toBeChecked();
    await user.keyboard("{Escape}");
    const again = await open();
    expect(currency(again)).toHaveValue("EUR");
    expect(amount(again)).toHaveValue("0");
    await user.click(submit(again));
    expected(mixed);
    createAdjustmentMock.mockClear();
    userField(currency(again), "");
    await user.click(again.getByRole("checkbox", { name: "Short proceeds" }));
    expect(again.queryByText("Enter the short proceeds currency.")).toBeNull();
    await user.click(submit(again));
    expected(ordinary);
  });
  it("keeps an invalid clone amount visible until corrected or disabled", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("clone", user, {
      ...base,
      shortProceeds: {
        currency: "USD",
        amount: { mode: "delta", value: "1_000" },
      },
    });
    expect(amount(ui)).toHaveValue("1_000");
    expect(ui.getByText(invalidNumber)).toBeVisible();
    expect(ui.queryByText(invalidDecimal)).toBeNull();
    expect(submit(ui)).toBeDisabled();
    const enabled = ui.getByRole("checkbox", { name: "Short proceeds" });
    await user.click(enabled);
    expect(ui.queryByText(invalidNumber)).toBeNull();
    await user.click(enabled);
    expect(amount(ui)).toHaveValue("1_000");
    userField(amount(ui), "1000");
    expect(submit(ui)).toBeEnabled();
    await user.click(submit(ui));
    expected({
      ...base,
      shortProceeds: {
        currency: "USD",
        amount: { mode: "delta", value: "1000" },
      },
    });
  });
  it.each(["inline", "clone"])(
    "shows the reported proceeds total after a delta in %s",
    async (kind) => {
      const user = userEvent.setup();
      const body = {
        ...base,
        shortProceeds: {
          currency: "USD",
          amount: { mode: "delta", value: "-100" },
        },
      } as const;
      const { ui } = await editor(kind, user, body, undefined, [
        { currency: "USD", amount: "500", costBasis: "500" },
      ]);
      if (kind === "inline") {
        await user.click(ui.getByLabelText("Short proceeds adjustment mode"));
        await user.click(screen.getByRole("option", { name: "delta" }));
        userField(amount(ui), "-100");
      }
      createAdjustmentMock.mockResolvedValueOnce(response("-100", "400", body));
      await user.click(submit(ui));
      expected(body);
      expect(ui.getByText("Δ-100 → 400")).toBeVisible();
      expect(ui.queryByText(/→ -100/)).toBeNull();
    },
  );
  it.each(["inline", "clone"])(
    "shows accepted results and refusals in %s",
    async (kind) => {
      const user = userEvent.setup();
      const { ui } = await editor(kind, user);
      createAdjustmentMock.mockResolvedValueOnce(response("20", "120"));
      await user.click(submit(ui));
      expect(ui.getByText("Δ20 → 120")).toBeVisible();
      expect(ui.getByText("Short proceeds USD")).toBeVisible();
      const clear = {
        ...base,
        shortProceeds: {
          currency: "USD",
          amount: { mode: "absolute", value: "0" },
        },
      } as const;
      userField(amount(ui), "0");
      createAdjustmentMock.mockResolvedValueOnce(response("-120", "0", clear));
      await user.click(submit(ui));
      expect(ui.getByText("Δ-120 → 0")).toBeVisible();
      createAdjustmentMock.mockImplementationOnce(
        makeApi(async () => {
          const { accepted, ...record } = acceptedAdjustment(clear);
          const realizedPnlResult = { delta: "", result: "" };
          return jsonResponse(
            {
              adjustment: {
                ...record,
                outcome: { accepted: { ...accepted, realizedPnlResult } },
              },
            },
            201,
          );
        }).createAdjustment,
      );
      await user.click(submit(ui));
      expect(
        ui.getByText(/Outcome unknown.*Inconsistent shortProceeds outcome/),
      ).toBeVisible();
      expect(ui.queryByText("Accepted")).toBeNull();
      expect(ui.queryByText("Short proceeds USD")).toBeNull();
      for (const field of ["balance", "held", "incoming"])
        expect(ui.queryByText(field, { selector: "span" })).toBeNull();
      for (const rejected of [negativeProceeds("-1"), proceedsWithoutShort]) {
        const close = rejected === proceedsWithoutShort;
        if (close) {
          if (kind === "clone") {
            await user.click(
              ui.getByRole("checkbox", { name: "Short proceeds" }),
            );
            await user.click(ui.getByRole("checkbox", { name: /^balance$/i }));
          } else userField(amount(ui), "");
          userField(
            ui.getByLabelText(/(Available|balance) adjustment amount/i),
            "0",
          );
        } else userField(amount(ui), "-1");
        const body: Adjustment["request"] = close
          ? { ...base, balance: { mode: "absolute", value: "0" } }
          : {
              ...base,
              shortProceeds: {
                currency: "USD",
                amount: { mode: "absolute", value: "-1" },
              },
            };
        createAdjustmentMock.mockImplementationOnce(
          makeApi(async () =>
            jsonResponse(
              {
                adjustment: {
                  at: "2026-06-24T16:42:00Z",
                  id: "adj-alpha-10",
                  request: body,
                  outcome: { rejected },
                  account: account.code,
                  source: "panel",
                  status: "rejected",
                },
              },
              201,
            ),
          ).createAdjustment,
        );
        await user.click(submit(ui));
        expect(createAdjustmentMock).toHaveBeenNthCalledWith(
          close ? 5 : 4,
          account.code,
          body,
          "reject",
          "reject",
        );
        expect(ui.getByText(rejected.reason)).toBeVisible();
        expect(ui.getByText(rejected.details)).toBeVisible();
      }
      expect(createAdjustmentMock).toHaveBeenCalledTimes(5);
    },
  );
  it.each(["inline", "clone"])(
    "keeps currency errors final in %s",
    async (kind) => {
      const user = userEvent.setup();
      const { ui, balances, history } = await editor(kind, user);
      for (const self of [true, false]) {
        const code = self ? "AAPL" : "GBP";
        userField(currency(ui), code);
        const message = self ? selfCurrency : 'asset "GBP" does not exist';
        createAdjustmentMock.mockImplementationOnce(
          self ? refuseSelf : missingAsset(code),
        );
        await user.click(submit(ui));
        expect(ui.getByText(message)).toBeVisible();
        expect(screen.queryByRole("alertdialog")).toBeNull();
        expected({ ...request, shortProceeds: { ...pair, currency: code } });
        createAdjustmentMock.mockClear();
      }
      expect(balances.reload).not.toHaveBeenCalled();
      expect(history.reload).not.toHaveBeenCalled();
    },
  );
  it.each([
    "account",
    "asset",
    "currency",
    "mode",
    "value",
    "cost",
    "absence",
    "addition",
  ])("reports unknown on substituted %s", async (field) => {
    const user = userEvent.setup();
    const { ui, balances, history } = await editor("inline", user);
    const record = response("20", "120", {
      ...request,
      shortProceeds: { currency: "USD", amount: { ...pair.amount } },
    });
    const p = record.request.shortProceeds!;
    switch (field) {
      case "account":
        record.account = "other";
        break;
      case "asset":
        record.request.asset = "other";
        break;
      case "currency":
        p.currency = "EUR";
        record.accepted!.shortProceeds[0].currency = "EUR";
        break;
      case "mode":
        p.amount.mode = "delta";
        break;
      case "value":
        p.amount.value = "120.0";
        break;
      case "cost":
        p.costBasis = "120";
        break;
      case "absence":
        delete record.request.shortProceeds;
        record.accepted!.shortProceeds = [];
        break;
      case "addition":
        userField(amount(ui), "");
        userField(ui.getByLabelText("Available adjustment amount"), "1");
        break;
    }
    createAdjustmentMock.mockResolvedValueOnce(record);
    await user.click(submit(ui));
    expect(
      ui.getByText(/Outcome unknown.*Bucks McMoneyface.*AAPL.*does not match/),
    ).toBeVisible();
    expect(ui.queryByText("Δ20 → 120")).toBeNull();
    for (const mock of [balances.reload, history.reload, createAdjustmentMock])
      expect(mock).toHaveBeenCalledTimes(1);
  });
  const path = `/app/api/v1/accounts/${encodeURIComponent(account.code)}/adjustments?missingAccount=reject&missingAsset=reject`;
  for (const kind of ["inline", "clone", "close"]) {
    it.each([
      [
        `response from ${path} was not valid JSON`,
        new Response("{", { status: 201 }),
      ],
      ["HTTP 503", errorResponse(503, "engine_restarting")],
      [`network error contacting ${path}: offline`, new Error("offline")],
    ] as const)(
      "preserves late %s outside a reopened editor for " + kind,
      async (diagnostic, reply) => {
        const user = userEvent.setup();
        const { ui, open, balances, history } = await editor(kind, user);
        const sent = "2026-06-24T11:10:01Z";
        const pending = deferred<Response>();
        createAdjustmentMock.mockImplementationOnce(
          makeApi(() => pending.promise).createAdjustment,
        );
        vi.setSystemTime(new Date(sent));
        try {
          await user.click(submit(ui));
        } finally {
          vi.useRealTimers();
        }
        if (kind === "close")
          await user.click(ui.getByRole("button", { name: "Close" }));
        else if (kind === "inline")
          fireEvent.keyDown(amount(ui), { key: "Escape" });
        else await user.keyboard("{Escape}");
        const reopened = await open();
        await act(async () => {
          if (reply instanceof Error) pending.reject(reply);
          else pending.resolve(reply);
        });
        const warning = screen.getByText(/Outcome unknown/);
        expect(warning).toBeVisible();
        expect(warning).toHaveTextContent(
          `Outcome unknown for Bucks McMoneyface / AAPL at ${formatDate(sent)} ${formatTime(sent)} (${diagnostic})`,
        );
        expect(reopened.queryByText(/Outcome unknown/)).toBeNull();
        expected(request);
        for (const mock of [balances.reload, history.reload])
          expect(mock).toHaveBeenCalledTimes(1);
      },
    );
  }
  it.each([false, true])(
    "replaces the page decision across submissions, late rejection %s",
    async (late) => {
      const user = userEvent.setup();
      const { ui, open } = await editor("inline", user);
      const sendAt = async (panel: typeof ui, sent: string) => {
        vi.setSystemTime(new Date(sent));
        try {
          await user.click(submit(panel));
        } finally {
          vi.useRealTimers();
        }
      };
      const identity = (sent: string) =>
        `Bucks McMoneyface / AAPL · ${formatDate(sent)} ${formatTime(sent)}`;
      const first = "2026-06-24T11:10:01Z";
      const second = "2026-06-24T12:15:02Z";
      createAdjustmentMock.mockResolvedValueOnce(response("20", "120"));
      await sendAt(ui, first);
      fireEvent.keyDown(amount(ui), { key: "Escape" });
      expect(screen.getByText("Δ20 → 120")).toBeVisible();
      expect(screen.getByText(identity(first))).toBeVisible();

      const next = await open();
      await user.click(next.getByRole("button", { name: "Deposit" }));
      userField(currency(next), "USD");
      userField(amount(next), "-1");
      const pending = deferred<Adjustment>();
      createAdjustmentMock.mockReturnValueOnce(pending.promise);
      await sendAt(next, second);
      expect(screen.queryByText("Δ20 → 120")).toBeNull();
      if (late) fireEvent.keyDown(amount(next), { key: "Escape" });
      await act(async () =>
        pending.resolve({
          ...acceptedAdjustment({
            ...base,
            shortProceeds: {
              currency: "USD",
              amount: { mode: "absolute", value: "-1" },
            },
          }),
          status: "rejected",
          accepted: undefined,
          rejected: negativeProceeds("-1"),
        }),
      );
      if (!late) {
        expect(
          next.getByText("short-sale proceeds cannot be negative"),
        ).toBeVisible();
        fireEvent.keyDown(amount(next), { key: "Escape" });
      }
      expect(
        screen.getByText("short-sale proceeds cannot be negative"),
      ).toBeVisible();
      expect(screen.getByText(identity(second))).toBeVisible();
      expect(screen.queryByText(identity(first))).toBeNull();

      const third = await open();
      await user.click(third.getByRole("button", { name: "Deposit" }));
      userField(currency(third), "USD");
      userField(amount(third), "120");
      const last = deferred<Adjustment>();
      createAdjustmentMock.mockReturnValueOnce(last.promise);
      await user.click(submit(third));
      expect(
        screen.queryByText("short-sale proceeds cannot be negative"),
      ).toBeNull();
      await act(async () => last.resolve(response("0", "120")));
      expect(third.getByText("Δ0 → 120")).toBeVisible();
      expect(createAdjustmentMock).toHaveBeenCalledTimes(3);
    },
  );
  for (const kind of ["inline", "clone"]) {
    it.each(["reset", "validation"])(
      `keeps the page warning after %s and closing the ${kind} editor`,
      async (action) => {
        const user = userEvent.setup();
        const { ui } = await editor(kind, user);
        createAdjustmentMock.mockRejectedValueOnce(new Error("offline"));
        await user.click(submit(ui));
        const warning = /Outcome unknown.*offline/;
        expect(ui.getByText(warning)).toBeVisible();
        const clone = kind === "clone";
        if (action === "reset") {
          await user.click(
            ui.getByRole("button", { name: clone ? "Clear all" : "Reset all" }),
          );
        } else {
          if (clone) {
            userField(ui.getByLabelText("Asset"), "");
            await user.click(submit(ui));
          } else {
            userField(amount(ui), "");
            fireEvent.keyDown(amount(ui), { key: "Enter" });
          }
          const error = ui.getByRole("alert");
          expect(error).toHaveTextContent(
            clone ? "Asset is required." : "Enter at least one amount",
          );
          await user.click(within(error).getByRole("button"));
          expect(ui.queryByRole("alert")).toBeNull();
        }
        expect(ui.queryByText(warning)).toBeNull();
        await user.click(ui.getByRole("button", { name: "Cancel" }));
        const message = screen.getByText(warning);
        expect(message).toBeVisible();
        const alert = message.closest<HTMLElement>('[role="alert"]')!;
        await user.click(within(alert).getByRole("button"));
        expect(screen.queryByText(warning)).toBeNull();
        expected(request);
      },
    );
  }
  it.each(["inline", "clone"])(
    "shows an unknown outcome once, in the open %s editor and then on the page",
    async (kind) => {
      const user = userEvent.setup();
      const { ui } = await editor(kind, user);
      createAdjustmentMock.mockRejectedValueOnce(new Error("offline"));
      await user.click(submit(ui));
      expect(ui.getByText(/Outcome unknown.*offline/)).toBeVisible();
      expect(screen.getAllByText(/Outcome unknown/)).toHaveLength(1);
      await user.click(ui.getByRole("button", { name: "Cancel" }));
      expect(screen.getAllByText(/Outcome unknown/)).toHaveLength(1);
      expect(screen.getByText(/Outcome unknown.*offline/)).toBeVisible();
      expected(request);
    },
  );
  it("moves an unknown outcome to the page when the editor's copy is dismissed", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("inline", user);
    createAdjustmentMock.mockRejectedValueOnce(new Error("offline"));
    await user.click(submit(ui));
    await user.click(within(ui.getByRole("alert")).getByRole("button"));
    expect(ui.queryByRole("alert")).toBeNull();
    expect(screen.getByText(/Outcome unknown.*offline/)).toBeVisible();
  });
  it.each(["inline", "clone"])(
    "keeps an accepted result through a form error and its dismissal in %s",
    async (kind) => {
      const user = userEvent.setup();
      const { ui } = await editor(kind, user);
      createAdjustmentMock.mockResolvedValueOnce(response("20", "120"));
      await user.click(submit(ui));
      if (kind === "clone") {
        userField(ui.getByLabelText("Asset"), "");
        await user.click(submit(ui));
      } else {
        userField(amount(ui), "");
        fireEvent.keyDown(amount(ui), { key: "Enter" });
      }
      const error = ui.getByRole("alert");
      expect(error).toHaveTextContent(
        kind === "clone" ? "Asset is required." : "Enter at least one amount",
      );
      await user.click(within(error).getByRole("button"));
      expect(ui.queryByRole("alert")).toBeNull();
      expect(ui.getByText("Δ20 → 120")).toBeVisible();
      if (kind === "clone") await user.keyboard("{Escape}");
      else fireEvent.keyDown(amount(ui), { key: "Escape" });
      expect(screen.getByText("Δ20 → 120")).toBeVisible();
      expected(request);
    },
  );
  it("refuses spaces in a proceeds amount", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("clone", user);
    await user.clear(amount(ui));
    await user.type(amount(ui), " 1 20 ");
    expectRefusedText(amount(ui), " 1 20 ");
    expect(submit(ui)).toBeDisabled();
    await user.click(submit(ui));
    expect(createAdjustmentMock).not.toHaveBeenCalled();
    await user.clear(amount(ui));
    await user.type(amount(ui), "120");
    await user.click(submit(ui));
    expected(request);
  });
  it.each(["422", "accepted"])(
    "keeps an unknown outcome on the page on retry before %s",
    async (result) => {
      const user = userEvent.setup();
      const { ui } = await editor("inline", user);
      createAdjustmentMock.mockRejectedValueOnce(new Error("offline"));
      await user.click(submit(ui));
      expect(ui.getByText(/Outcome unknown/)).toBeVisible();

      const retry = deferred<Adjustment>();
      if (result === "422") {
        userField(currency(ui), "AAPL");
        createAdjustmentMock.mockImplementationOnce(refuseSelf);
      } else {
        createAdjustmentMock.mockReturnValueOnce(retry.promise);
      }
      await user.click(submit(ui));
      expect(ui.queryByText(/Outcome unknown/)).toBeNull();
      expect(screen.getByText(/Outcome unknown.*offline/)).toBeVisible();
      if (result === "accepted") {
        await act(async () => retry.resolve(response("20", "120")));
        expect(ui.getByText("Δ20 → 120")).toBeVisible();
      } else {
        expect(ui.getByText(selfCurrency)).toBeVisible();
      }
      expect(screen.getByText(/Outcome unknown.*offline/)).toBeVisible();
    },
  );
  it("dismisses unknown outcomes from two editors independently", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("inline", user);
    createAdjustmentMock.mockRejectedValueOnce(new Error("first failure"));
    await user.click(submit(ui));
    fireEvent.keyDown(amount(ui), { key: "Escape" });
    await user.click(screen.getByRole("button", { name: "History" }));
    await user.click(
      screen.getByRole("button", { name: /clone adj-alpha-10/i }),
    );
    const dialog = within(screen.getByRole("dialog"));
    createAdjustmentMock.mockRejectedValueOnce(new Error("second failure"));
    await user.click(submit(dialog));
    await user.keyboard("{Escape}");

    const first = /Outcome unknown.*first failure/;
    const second = /Outcome unknown.*second failure/;
    const dismiss = async (message: RegExp) => {
      const alert = screen
        .getByText(message)
        .closest<HTMLElement>('[role="alert"]')!;
      await user.click(within(alert).getByRole("button"));
    };
    expect(screen.getByText(first)).toBeVisible();
    expect(screen.getByText(second)).toBeVisible();
    await dismiss(first);
    expect(screen.queryByText(first)).toBeNull();
    expect(screen.getByText(second)).toBeVisible();
    await dismiss(second);
    expect(screen.queryByText(/Outcome unknown/)).toBeNull();
  });
  it("keeps a page warning through a later decision", async () => {
    const user = userEvent.setup();
    const { ui, open } = await editor("clone", user);
    createAdjustmentMock.mockRejectedValueOnce(new Error("offline"));
    await user.click(submit(ui));
    await user.keyboard("{Escape}");
    const next = await open();
    const pending = deferred<Adjustment>();
    createAdjustmentMock.mockReturnValueOnce(pending.promise);
    await user.click(submit(next));
    expect(screen.getByText(/Outcome unknown/)).toBeVisible();
    await user.keyboard("{Escape}");
    await act(async () => pending.resolve(response("20", "120")));
    expect(screen.getByText("Δ20 → 120")).toBeVisible();
    expect(screen.getByText(/Outcome unknown/)).toBeVisible();
  });
  it.each([true, false])(
    "retains an accepted result after the row is removed, history %s",
    async (history) => {
      const user = userEvent.setup();
      const { ui, balances } = await editor(
        "inline",
        user,
        request,
        history ? undefined : "adjustments.list.get",
        [{ currency: "USD", amount: "100", costBasis: "100" }],
      );
      vi.mocked(balances.reload).mockImplementation(() =>
        useBalancesMock.mockReturnValue(readyPage<Balance>([])),
      );
      userField(amount(ui), "0");
      userField(ui.getByLabelText("Available adjustment amount"), "0");
      const body = {
        ...base,
        balance: { mode: "absolute", value: "0" },
        shortProceeds: {
          currency: "USD",
          amount: { mode: "absolute", value: "0" },
        },
      } as const;
      const record = response("-100", "0", body);
      record.accepted!.balanceDelta = "5";
      record.accepted!.balanceResult = "0";
      createAdjustmentMock.mockResolvedValueOnce(record);
      await user.click(submit(ui));
      expect(screen.queryByRole("region", { name: "Adjustment" })).toBeNull();
      expect(screen.getByText("Δ-100 → 0")).toBeVisible();
      expected(body);
    },
  );
  it("keeps an ordinary result after pruning and omits the amountless currency", async () => {
    const user = userEvent.setup();
    const { ui, balances } = await editor(
      "inline",
      user,
      request,
      "adjustments.list.get",
      [],
    );
    vi.mocked(balances.reload).mockImplementation(() => {
      useBalancesMock.mockReturnValue(readyPage<Balance>([]));
    });
    userField(amount(ui), "");
    userField(ui.getByLabelText("Available adjustment amount"), "0");
    const body = {
      ...base,
      balance: { mode: "absolute", value: "0" },
    } as const;
    const record = acceptedAdjustment(body);
    record.accepted = {
      shortProceeds: [],
      balanceDelta: "5",
      balanceResult: "0",
      heldDelta: "",
      heldResult: "",
      incomingDelta: "",
      incomingResult: "",
    };
    createAdjustmentMock.mockResolvedValueOnce(record);
    await user.click(submit(ui));
    expected(body);
    expect(screen.queryByRole("region", { name: "Adjustment" })).toBeNull();
    expect(screen.getByText("0", { selector: "span.nums" })).toBeVisible();
  });
  it("keeps the warning through a failed reload and recovery until dismissal", async () => {
    const user = userEvent.setup();
    const { ui, balances, history } = await editor("inline", user);
    vi.mocked(balances.reload).mockImplementation(() => {
      useBalancesMock.mockReturnValue({
        load: { state: "error", data: null, error: "Read failed" },
        reload: vi.fn(),
      });
    });
    createAdjustmentMock.mockRejectedValueOnce(new Error("offline"));
    await user.click(submit(ui));
    expect(await screen.findByText(/Read failed/)).toBeVisible();
    expect(screen.getByText(/Outcome unknown/)).toBeVisible();
    useBalancesMock.mockReturnValue(readyPage([balance]));
    await user.click(screen.getByRole("button", { name: "History" }));
    await user.click(screen.getByRole("button", { name: "Positions" }));
    expect(balanceRow()).toBeVisible();
    const alert = screen
      .getByText(/Outcome unknown/)
      .closest<HTMLElement>('[role="alert"]')!;
    await user.click(within(alert).getByRole("button"));
    expect(screen.queryByText(/Outcome unknown/)).toBeNull();
    expected(request);
    expect(history.reload).toHaveBeenCalledTimes(1);
  });
  it.each(["clone", "draft"])(
    "binds registration consent to the proceeds snapshot in %s",
    async (kind) => {
      const user = userEvent.setup();
      let ui: ReturnType<typeof within>;
      if (kind === "clone") ({ ui } = await editor(kind, user));
      else {
        renderPositions();
        ui = within(await openDraftPanel(user));
        userField(ui.getByLabelText("Account"), account.code);
        userField(ui.getByLabelText("Asset"), "AAPL");
        await user.click(ui.getByRole("button", { name: "Deposit" }));
        userField(currency(ui), "USD");
        userField(amount(ui), "120");
      }
      const input = amount(ui);
      createAdjustmentMock.mockImplementationOnce(missingAsset("AAPL"));
      await user.click(submit(ui));
      expect(await screen.findByRole("alertdialog")).toBeInTheDocument();
      userField(input, "125");
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expected(request);
    },
  );
  it.each([
    ["120", "20", "120", "USD Δ20 → 120 · Short proceeds cost 120"],
    ["0", "-120", "0", "USD Δ-120 → 0"],
  ])(
    "shows absolute proceeds %s in history",
    (value, delta, result, outcome) => {
      const row = response(delta, result, {
        ...base,
        shortProceeds: { currency: "USD", amount: { mode: "absolute", value } },
      });
      useAdjustmentsMock.mockReturnValue(readyPage([row]));
      renderPositions("/positions?tab=history");
      expect(
        screen.getByRole("cell", {
          name: `Short proceeds USD absolute ${value}`,
        }),
      ).toBeVisible();
      expect(screen.getByRole("cell", { name: outcome })).toBeVisible();
      for (const amount of [
        `USD absolute ${value}`,
        `USD Δ${delta} → ${result}`,
      ]) {
        expect(screen.getByText(amount)).toHaveClass("whitespace-nowrap");
      }
    },
  );
  it("shows a dash for no movements in history", () => {
    const row = acceptedAdjustment({ ...base, averageEntryPrice: "5" });
    useAdjustmentsMock.mockReturnValue(readyPage([row]));
    renderPositions("/positions?tab=history");
    const headers = screen.getAllByRole("columnheader");
    const outcome = screen.getByRole("columnheader", { name: "Outcome" });
    expect(
      screen.getAllByRole("cell")[headers.indexOf(outcome)],
    ).toHaveTextContent(/^-$/);
  });
  it("shows the asset alone in a refused close in history", () => {
    const row: Adjustment = {
      ...acceptedAdjustment({
        ...base,
        balance: { mode: "absolute", value: "0" },
      }),
      accepted: undefined,
      status: "rejected",
      rejected: proceedsWithoutShort,
    };
    useAdjustmentsMock.mockReturnValue(readyPage([row]));
    renderPositions("/positions?tab=history");
    expect(
      screen.getByRole("cell", {
        name: 'short-sale proceeds held without a short position asset "AAPL": available 0, held 0 is not short, but short-sale proceeds remain held',
      }),
    ).toBeVisible();
    expect(screen.getByRole("cell", { name: "balance =0" })).toBeVisible();
  });
  it("shows rejection details and the exact entered amount in history", () => {
    const row: Adjustment = {
      ...acceptedAdjustment({
        ...request,
        shortProceeds: {
          currency: "USD",
          amount: { mode: "absolute", value: "-5.00" },
        },
      }),
      accepted: undefined,
      status: "rejected",
      rejected: negativeProceeds("-5.00"),
    };
    useAdjustmentsMock.mockReturnValue(readyPage([row]));
    renderPositions("/positions?tab=history");
    expect(screen.getByText(/USD absolute -5.00/)).toBeVisible();
    expect(
      screen.getByText("short-sale proceeds cannot be negative"),
    ).toBeVisible();
    expect(screen.getByText(/would be -5\.00$/)).toBeVisible();
  });
  it.each(["inline", "clone"])(
    "keeps a 204 separate and clears an earlier result in %s",
    async (kind) => {
      const user = userEvent.setup();
      const { ui, balances, history } = await editor(kind, user);
      createAdjustmentMock
        .mockResolvedValueOnce(response("20", "120"))
        .mockResolvedValueOnce(null);
      await user.click(submit(ui));
      expect(ui.getByText("Δ20 → 120")).toBeVisible();
      if (kind === "clone") {
        await user.click(ui.getByRole("checkbox", { name: "Short proceeds" }));
        await user.click(ui.getByRole("checkbox", { name: /balance bounds/i }));
        userField(
          within(ui.getByText("Lower").parentElement!).getByRole("textbox"),
          "-10",
        );
      } else {
        userField(amount(ui), "");
        await user.click(
          ui.getByRole("button", { name: /bounds \(optional\)/i }),
        );
        userField(ui.getAllByLabelText("Lower")[0], "-10");
      }
      await user.click(submit(ui));
      expect(createAdjustmentMock).toHaveBeenLastCalledWith(
        account.code,
        { ...base, balanceBounds: { lower: "-10" } },
        "reject",
        "reject",
      );
      expect(ui.queryByText("Δ20 → 120")).toBeNull();
      expect(ui.queryByRole("alert")).toBeNull();
      for (const mock of [
        balances.reload,
        history.reload,
        createAdjustmentMock,
      ])
        expect(mock).toHaveBeenCalledTimes(2);
    },
  );
  it("shows all bucket currencies and foreign costs in a nonsortable column", () => {
    useBalancesMock.mockReturnValue(
      readyPage([
        {
          ...balance,
          shortProceeds: [
            { currency: "CHF", amount: "10", costBasis: "0" },
            { currency: "EUR", amount: "80", costBasis: "-250.50" },
            { currency: "GBP", amount: "5", costBasis: "" },
            { currency: "USD", amount: "100", costBasis: "100" },
          ],
        },
      ]),
    );
    renderPositions();
    const headers = screen.getAllByRole("columnheader");
    const header = screen.getByRole("columnheader", { name: "Short proceeds" });
    expect(within(header).queryByRole("button")).toBeNull();
    expect(
      within(balanceRow()).getAllByRole("cell")[headers.indexOf(header)],
    ).toHaveTextContent(
      /^10CHFCost 0USD80EURCost -250\.50USD5GBPCost Unknown100USD$/,
    );
  });
  const foreign = (
    mode: "absolute" | "delta",
    value: string,
    costBasis?: string,
  ): Adjustment["request"] => ({
    ...base,
    shortProceeds: {
      currency: "EUR",
      amount: { mode, value },
      ...(costBasis === undefined ? {} : { costBasis }),
    },
  });
  it.each(["inline", "clone"])(
    "sends only the cost with a delta of 0 in %s",
    async (kind) => {
      const user = userEvent.setup();
      const body = foreign("delta", "0", "-2500.50");
      const { ui } = await editor(kind, user, body);
      if (kind === "inline") {
        userField(currency(ui), "EUR");
        await user.click(ui.getByLabelText("Short proceeds adjustment mode"));
        await user.click(screen.getByRole("option", { name: "delta" }));
        userField(amount(ui), "0");
        userField(cost(ui), "-2500.50");
      }
      expect(cost(ui)).toHaveValue("-2500.50");
      expect(
        ui.getByText(
          "For the whole resulting amount, in the account currency. To state only the cost, choose delta and enter 0.",
        ),
      ).toBeVisible();
      createAdjustmentMock.mockResolvedValueOnce(
        response("0", "0.05", body, "-2500.50"),
      );
      await user.click(submit(ui));
      expected(body);
      expect(ui.getByText("Δ0 → 0.05")).toBeVisible();
      expect(ui.getByText("-2500.50")).toBeVisible();
    },
  );
  it.each(["inline", "clone"])(
    "refuses a cost that has nothing to apply to next to the field in %s",
    async (kind) => {
      const user = userEvent.setup();
      const { ui } = await editor(kind, user, foreign("absolute", "3"));
      userField(currency(ui), "EUR");
      userField(cost(ui), "5");
      const zero =
        "An absolute amount of 0 has no cost. Clear the cost, or choose delta to keep the amount.";
      for (const [value, stated, error] of [
        ["", "5", "Enter the short proceeds amount too."],
        ["0", "5", zero],
        ["-0.00", "5", zero],
        ["3", ".5", invalidDecimal],
      ]) {
        userField(amount(ui), value);
        userField(cost(ui), stated);
        const message = ui.getByText(error);
        expect(message).toBeVisible();
        expect(message.parentElement).toContainElement(cost(ui));
        expect(submit(ui)).toBeDisabled();
        fireEvent.keyDown(amount(ui), { key: "Enter" });
        fireEvent.keyDown(cost(ui), { key: "Enter" });
        // Only a cost that is no number stops the arrows.
        fireEvent.keyDown(cost(ui), { key: "ArrowUp" });
        expect(cost(ui)).toHaveValue(stated === "5" ? "6" : stated);
      }
      expect(createAdjustmentMock).not.toHaveBeenCalled();
      userField(cost(ui), "0");
      await user.click(submit(ui));
      expected(foreign("absolute", "3", "0"));
    },
  );
  it.each(
    ["inline", "clone"].flatMap((kind) => [
      [kind, "typed", "1e3"],
      [kind, "typed", ".5"],
      [kind, "pasted", "1,234.50"],
      [kind, "pasted", " 20"],
      [kind, "pasted", " "],
    ]),
  )(
    "keeps in %s a %s cost of %j and sends nothing until it is corrected",
    async (kind, how, text) => {
      const user = userEvent.setup();
      const { ui } = await editor(kind, user, foreign("absolute", "3", "5"));
      userField(currency(ui), "EUR");
      userField(amount(ui), "3");
      userField(cost(ui), "5");
      if (how === "typed") {
        await user.clear(cost(ui));
        await user.type(cost(ui), text);
      } else {
        await user.tripleClick(cost(ui));
        await user.paste(text);
      }
      await user.keyboard("{ArrowUp}");
      expect(cost(ui)).toHaveValue(text);
      expect(cost(ui)).toHaveAttribute("aria-invalid", "true");
      // An adjustment refuses ".5", which the field itself reads as a number.
      const refusal = text === ".5" ? invalidDecimal : invalidNumber;
      for (const value of ["", "3"]) {
        userField(amount(ui), value);
        const message = ui.getByText(refusal);
        expect(message).toBeVisible();
        expect(message.parentElement).toContainElement(cost(ui));
      }
      expect(submit(ui)).toBeDisabled();
      await user.click(submit(ui));
      await user.type(cost(ui), "{Enter}");
      expect(createAdjustmentMock).not.toHaveBeenCalled();
      await user.clear(cost(ui));
      await user.type(cost(ui), "1234.50");
      expect(ui.queryByText(refusal)).toBeNull();
      await user.click(submit(ui));
      expected(foreign("absolute", "3", "1234.50"));
    },
  );
  it("answers a refused proceeds amount before its missing currency", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("inline", user);
    userField(currency(ui), "");
    expectRefusedText(amount(ui), "1e3");
    expect(ui.queryByText("Enter the short proceeds currency.")).toBeNull();
    expect(submit(ui)).toBeDisabled();
    userField(amount(ui), "120");
    expect(ui.getByText("Enter the short proceeds currency.")).toBeVisible();
    userField(currency(ui), "USD");
    await user.click(submit(ui));
    expected(request);
  });
  it("hides and does not send a cost of proceeds in the account currency", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("inline", user);
    expect(ui.queryByLabelText(costName)).toBeNull();
    userField(currency(ui), "EUR");
    userField(cost(ui), "5");
    userField(currency(ui), "USD");
    expect(ui.queryByLabelText(costName)).toBeNull();
    await user.click(submit(ui));
    expected(request);
  });
  it("offers the cost where the account currency is not known", async () => {
    const user = userEvent.setup();
    const { ui } = await editor("clone", user);
    expect(cost(ui)).toHaveValue("");
    await user.click(ui.getByRole("checkbox", { name: "Short proceeds" }));
    expect(ui.queryByLabelText(costName)).toBeNull();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Positions" }));
    const draft = within(await openDraftPanel(user));
    userField(currency(draft), "USD");
    userField(cost(draft), "7");
    await user.click(draft.getByRole("button", { name: "Reset all" }));
    expect(cost(draft)).toHaveValue("");
    for (const kept of ["7", " "]) {
      userField(cost(draft), kept);
      expect(draft.getByRole("button", { name: "Reset all" })).toBeEnabled();
    }
  });
  it.each([
    ["a known cost", foreign("delta", "1"), "4", "12.50", "12.50"],
    ["a known zero cost", foreign("delta", "1"), "4", "0", "0"],
    ["an unknown cost", foreign("delta", "1"), "4", "", "Unknown"],
    [
      "a stated cost with no proceeds left",
      foreign("delta", "-1", "7"),
      "0",
      "",
      "not applied: no short proceeds in EUR remain",
    ],
    ["no proceeds left", foreign("delta", "-1"), "0", "", null],
  ])(
    "reports %s after an adjustment and in history",
    async (_, body, result, costBasis, text) => {
      const user = userEvent.setup();
      const delta = body.shortProceeds!.amount.value;
      const { ui, history } = await editor("clone", user, body);
      const record = response(delta, result, body, costBasis);
      createAdjustmentMock.mockResolvedValueOnce(record);
      await user.click(submit(ui));
      const movement = `Δ${delta} → ${result}`;
      const outcome = ui.getByText(movement).closest(".rounded-card")!;
      expect(outcome).toHaveTextContent(
        `AcceptedShort proceeds EUR${movement}` +
          (text === null ? "" : costName + text),
      );
      if (text === null) expect(outcome).not.toHaveTextContent(costName);

      expect(history.reload).toHaveBeenCalledTimes(1);
      useAdjustmentsMock.mockReturnValue(readyPage([record]));
      await user.keyboard("{Escape}");
      const stated = body.shortProceeds!.costBasis;
      expect(
        screen.getByRole("cell", {
          name:
            `Short proceeds EUR delta ${delta}` +
            (stated === undefined ? "" : ` · ${costName} ${stated}`),
        }),
      ).toBeVisible();
      expect(
        screen.getByRole("cell", {
          name:
            `EUR ${movement}` + (text === null ? "" : ` · ${costName} ${text}`),
        }),
      ).toBeVisible();
    },
  );
  it("appends history CSV columns and shows the echoed pair and reported result", async () => {
    const user = userEvent.setup();
    const row = response(
      "-100",
      "400",
      {
        ...base,
        shortProceeds: {
          currency: "USD",
          amount: { mode: "delta", value: "-100.00" },
          costBasis: "-5.00",
        },
      },
      "-5",
    );
    const items = [
      row,
      response("1", "4", foreign("delta", "1"), ""),
      response("-4", "0", foreign("absolute", "0")),
      acceptedAdjustment({ ...base, averageEntryPrice: "5" }),
    ].map((item, index) => ({ ...item, id: "adj-" + index }));
    useAdjustmentsMock.mockReturnValue(readyPage([row]));
    fetchAdjustmentsMock.mockResolvedValue({ items, total: items.length });
    renderPositions("/positions?tab=history");
    expect(
      screen.getByRole("cell", { name: /Short proceeds USD delta -100.00/ }),
    ).toBeVisible();
    expect(screen.getByText(/USD Δ-100 → 400/)).toBeVisible();
    await user.click(
      screen.getByRole("button", { name: "Export history CSV" }),
    );
    await waitFor(() => expect(URL.createObjectURL).toHaveBeenCalled());
    const blob = vi.mocked(URL.createObjectURL).mock.calls[0][0] as Blob;
    const csv = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result));
      reader.onerror = () => reject(reader.error);
      reader.readAsText(blob);
    });
    const [header, ...data] = csv.trim().split("\n");
    expect(header.split(",").slice(-8)).toEqual([
      "rejected_details",
      "short_proceeds_currency",
      "short_proceeds_mode",
      "short_proceeds_value",
      "short_proceeds_delta",
      "short_proceeds_result",
      "short_proceeds_cost",
      "short_proceeds_cost_result",
    ]);
    expect(data.map((line) => line.split(",").slice(-7))).toEqual([
      ["USD", "delta", "-100.00", "-100", "400", "-5.00", "-5"],
      ["EUR", "delta", "1", "1", "4", "", "unknown"],
      ["EUR", "absolute", "0", "-4", "0", "", ""],
      ["", "", "", "", "", "", ""],
    ]);
  });
});
