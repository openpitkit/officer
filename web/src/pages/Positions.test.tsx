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
  limitedAccountVisibility,
  renderWithApi as render,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import { deferred } from "@/test/deferred";
import {
  chooseDialogOption,
  confirmRefusedSegment,
  filterSetShare,
  shareLinkParams,
  skeletonColumns,
  reopenFilterLink,
} from "@/test/pageHelpers";
import { I18nextProvider } from "react-i18next";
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
  ApiError,
  MAX_LIST_LIMIT,
  type GlobalAdjustmentsFilter,
} from "@/framework";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { ACTIVE_STATUS_QUERY } from "@/lib/orderStatus";
import { Positions } from "@/pages/Positions";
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
  accountCurrency: "USD",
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
    balanceDelta: "600",
    balanceResult: "600",
    heldDelta: "10",
    heldResult: "10",
    incomingDelta: "-50",
    incomingResult: "450",
  };
  if (request.realizedPnl) {
    accepted.realizedPnlResult = request.realizedPnl;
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
) {
  return render(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-test-theme" defaultMode="light">
        <DisplayPreferencesProvider
          densityStorageKey="pit-test-density"
          tradeStyleStorageKey="pit-test-style"
        >
          <MemoryRouter initialEntries={[initialEntry]}>
            <SidebarProvider>
              <Positions />
            </SidebarProvider>
            <LocationProbe />
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      auth,
      api: {
        createAdjustment: createAdjustmentMock,
        setBalanceRealizedPnl: setBalanceRealizedPnlMock,
        exportBusinessCsv: exportBusinessCsvMock,
        fetchAccounts: fetchAccountsMock,
        fetchAdjustmentsPage: fetchAdjustmentsMock,
        fetchAssets: fetchAssetsMock,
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
    expect(await scope.findByText("temporary failure")).toBeInTheDocument();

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

  it("reports an invalid amount before the new-position amount rule", async () => {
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
    await user.type(scope.getByLabelText(/average entry price/i), "150");
    await user.type(scope.getByLabelText("Available adjustment amount"), ".");

    await user.keyboard("{Enter}");
    expect(scope.getByRole("alert")).toHaveTextContent("Invalid decimal");
    expect(
      scope.queryByText(
        "Enter a non-zero Available, Held, or Incoming value to create a position.",
      ),
    ).not.toBeInTheDocument();
    expect(createAdjustmentMock).not.toHaveBeenCalled();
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
    expect(available).toHaveProperty(
      "validationMessage",
      "Enter a valid number.",
    );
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

  it("exports adjustment history with the selected source and type filters", async () => {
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
    fetchAdjustmentsMock.mockResolvedValue({
      items: [
        acceptedAdjustment({
          type: "venue_fee",
          asset: "AAPL",
          balance: { mode: "delta", value: "-1.5" },
        }),
      ],
      total: 1,
    });
    renderPositions("/positions?tab=history&source=mcp&type=venue_fee");

    await user.click(
      screen.getByRole("button", { name: /export history csv/i }),
    );

    await waitFor(() => expect(fetchAdjustmentsMock).toHaveBeenCalledTimes(1));
    expect(fetchAdjustmentsMock).toHaveBeenCalledWith({
      source: "mcp",
      type: "venue_fee",
      limit: MAX_LIST_LIMIT,
      account: undefined,
      asset: undefined,
    });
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
            code: "balance_bound",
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
      scope.getByRole("note", { name: /a required FX quote is unavailable/i }),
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

  it("shows an unrealized P&L halt reason without a number", () => {
    useBalancesMock.mockReturnValue(
      readyPage<Balance>([
        {
          ...balance,
          averageEntryPrice: "185.25",
          unrealizedPnlHaltReason: "missing_fx",
        },
      ]),
    );
    renderPositions();

    const cell = balanceCell();
    expect(
      within(cell).queryByRole("note", {
        name: /a required FX quote is unavailable/i,
      }),
    ).toBeVisible();
    expect(cell.textContent).toBe("");
  });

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

  it("spans the balance and draft rows over every column, the account included", async () => {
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
      positions: 10,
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

  it("spans the balance and draft rows over every column without the account", async () => {
    const user = userEvent.setup();
    renderPositions();

    expect(await balanceTableSpans(user)).toEqual({
      columns: 9,
      balance: 9,
      expanded: 9,
      draft: 9,
      expandedDraft: 9,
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
      positions: 9,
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
