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

import type * as FrameworkModule from "@/framework";
import type * as TableControlsModule from "@/components/TableControls";
import type * as BusinessCsvDialogsModule from "@/components/BusinessCsvDialogs";
import type * as UseOrdersModule from "@/api/useOrders";
import type * as UseTradesModule from "@/api/useTrades";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import {
  jsonResponse,
  limitedAccountVisibility,
  makeApi,
  renderWithApi as render,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import {
  chooseDialogOption,
  confirmRefusedSegment,
  filterSetShare,
  shareLinkParams,
  reopenFilterLink,
  storeDecimals,
} from "@/test/pageHelpers";
import { holdPolling } from "@/test/polling";
import { I18nextProvider } from "react-i18next";
import { Link, MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Balance,
  BusinessCsvEntity,
  BusinessCsvExportFilters,
  Order,
  OrderDetail,
  OrderReview,
  OrderEvent,
  OrderListFilters,
  Trade,
  TradingDestination,
  VenueOrder,
} from "@/api/types";
import type { PollingResult } from "@/api/usePolling";
import {
  ApiError,
  openReferencePageFeatures,
  registerRoute,
  resetRoutes,
  type ApiErrorCode,
  type OfficerApi,
  type ReferencePageFeature,
} from "@/framework";
import { badgeVariants } from "@/components/ui/badge";
import { buttonVariants } from "@/components/ui/button";
import { SidebarProvider } from "@/components/SidebarContext";
import i18n from "@/i18n";
import { formatDate, formatDateTime, formatTime } from "@/i18n/format";
import { Orders } from "@/pages/Orders";
import { registerOfficerDefaults } from "@/register";
import { Detail as OrderReviewAlertDetail } from "@/alerts/OrderReviewAlert";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";
import { setAccountScope } from "@/lib/accountScope";
import { DEFAULT_SEARCH_DEBOUNCE_MS } from "@/lib/useDebounce";

// Replace the polling hooks with ready-empty stubs and the one-shot account
// fetch so the page renders without any network traffic.
vi.mock("@/api/useOrders", () => ({ useOrdersPage: vi.fn() }));
vi.mock("@/api/useTrades", () => ({ useTradesPage: vi.fn() }));
vi.mock("@/api/useBalances", () => ({ useBalances: vi.fn() }));
vi.mock("@/framework", async () => {
  const actual = await vi.importActual<typeof FrameworkModule>("@/framework");
  const { VenueFilterStandIn } = await import("@/test/venueFilterStandIn");
  return {
    ...actual,
    ShareLinkButton: ({ href, title }: { href: string; title?: string }) => (
      <a href={href} aria-label={title}>
        {title}
      </a>
    ),
    VenueFilter: VenueFilterStandIn,
  };
});
// The page chrome renders PendingRestartBanner, which polls market data on
// mount. Stub it to a settled, no-restart state so its async update does not
// fire outside act() in synchronous renders.
vi.mock("@/api/useMarketData", () => ({
  useMarketData: () => ({
    load: { state: "ready", data: { restartRequired: false }, error: null },
    reload: () => {},
  }),
}));
// PreMigrationBackupBanner polls GET /database/pre-migration-backups.
vi.mock("@/api/usePreMigrationBackups", () => ({
  usePreMigrationBackups: () => ({
    load: { state: "ready", data: [], error: null },
    reload: () => {},
  }),
}));
vi.mock("@/api/useTrading", () => ({
  useTrading: vi.fn(() => ({
    load: {
      state: "ready",
      data: {
        providers: [
          {
            type: "alpaca",
            title: "Alpaca",
            volumeOrders: false,
            venueAccounts: true,
            verifiesSymbols: true,
            searchesSymbols: true,
            unlinkedFees: true,
          },
        ],
        connections: [
          {
            id: "alpaca-paper",
            provider: "alpaca",
            label: "Primary Alpaca",
            mode: "paper",
            enabled: true,
            venueIdentity: "PA-1",
            state: "running",
            secrets: { apiKey: true, apiSecret: true },
            instruments: [],
            access: [],
            diagnostics: [],
            feeAccount: "",
          },
        ],
      },
      error: null,
    },
    reload: () => {},
  })),
}));
vi.mock("@/components/TableControls", async () => {
  const actual = await vi.importActual<typeof TableControlsModule>(
    "@/components/TableControls",
  );
  const dialogs = await vi.importActual<typeof BusinessCsvDialogsModule>(
    "@/components/BusinessCsvDialogs",
  );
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

import { useBalances } from "@/api/useBalances";
import { useOrdersPage } from "@/api/useOrders";
import { useTradesPage } from "@/api/useTrades";
import { useTrading } from "@/api/useTrading";
import {
  VENUE_FILTER_ANY,
  VENUE_FILTER_NONE,
  venueConnectionFilterValue,
} from "@/components/data";

function readyEmpty<T>(data: T): PollingResult<T> {
  return { load: { state: "ready", data, error: null }, reload: vi.fn() };
}

function readyPage<T>(
  items: T[],
): PollingResult<{ items: T[]; total: number }> {
  return readyEmpty({ items, total: items.length });
}

function readyPageWithTotal<T>(
  items: T[],
  total: number,
): PollingResult<{ items: T[]; total: number }> {
  return readyEmpty({ items, total });
}

const useOrdersMock = vi.mocked(useOrdersPage);
const useTradesMock = vi.mocked(useTradesPage);
const useBalancesMock = vi.mocked(useBalances);
const useTradingMock = vi.mocked(useTrading);
const defaultTradingResult = useTradingMock.getMockImplementation()!();

function lastOrderFilters(): OrderListFilters | undefined {
  const calls = useOrdersMock.mock.calls;
  return calls[calls.length - 1]?.[0];
}

function lastTradeFilters() {
  const calls = useTradesMock.mock.calls;
  return calls[calls.length - 1]?.[0];
}

// Suggestion lookups answer by the queried prefix, ASCII case-insensitively as
// the store's LIKE does, so a case does not depend on how many debounced
// lookups typing produced.
function codesStartingWith(codes: string[], prefix: string) {
  return codes
    .filter((item) => item.toLowerCase().startsWith(prefix.toLowerCase()))
    .map((item) => ({ code: item }));
}

function answerAccountSuggestions(...codes: string[]) {
  fetchAccountsMock.mockImplementation(async ({ code }: { code: string }) =>
    codesStartingWith(codes, code),
  );
}

function answerAssetSuggestions(...codes: string[]) {
  fetchAssetsMock.mockImplementation(async ({ code }: { code: string }) =>
    codesStartingWith(codes, code),
  );
}

function orderFilterWasRequested(
  match: (filters: OrderListFilters) => boolean,
): boolean {
  return useOrdersMock.mock.calls.some(
    ([filters]) => filters !== undefined && match(filters),
  );
}
const checkOrderMock = vi.fn();
const submitOrderMock = vi.fn();
const exportBusinessCsvMock = vi.fn();
const fetchAccountsMock = vi.fn();
const fetchAssetsMock = vi.fn();
const fetchTradingDestinationsMock = vi.fn();
const fetchOrderDetailMock = vi.fn();
const fetchEventReproductionMock = vi.fn();
const fetchPublicKeyByIdMock = vi.fn();
const submitExecutionReportMock = vi.fn();
const confirmOrderMock = vi.fn();
const cancelOrderMock = vi.fn();
const confirmOrderReviewMock = vi.fn();
const forceOrderReviewMock = vi.fn();
const cancelOrderReviewMock = vi.fn();
const sendPaperOrderMock = vi.fn();
const sendLiveOrderMock = vi.fn();

const proto = window.HTMLElement.prototype as HTMLElement & {
  hasPointerCapture?: (pointerId: number) => boolean;
  setPointerCapture?: (pointerId: number) => void;
};
proto.hasPointerCapture = () => false;
proto.setPointerCapture = () => {};
proto.scrollIntoView = () => {};

const sampleOrder: Order = {
  id: "ord-alpha-1",
  account: "desk-alpha",
  at: "2026-06-24T00:00:00Z",
  source: "panel",
  baseAsset: "AAPL",
  quoteAsset: "USD",
  side: "buy",
  amountKind: "quantity",
  amountValue: "100",
  commissionSubtotals: [],
  leavesQuantity: "100",
  price: "0",
  status: "accepted",
  displayPrice: "",
  dropCopy: false,
  signed: false,
};

const sampleTrade: Trade = {
  id: "trade-venue-1",
  order: sampleOrder.id,
  account: sampleOrder.account,
  at: sampleOrder.at,
  source: sampleOrder.source,
  baseAsset: sampleOrder.baseAsset,
  quoteAsset: sampleOrder.quoteAsset,
  side: sampleOrder.side,
  quantity: "1",
  price: "100",
  lockPrice: "",
};

const alpacaDestination: TradingDestination = {
  volumeOrders: false,
  connection: "alpaca-paper",
  label: "Primary Alpaca",
  provider: "alpaca",
  mode: "paper",
  enabled: true,
  venueAccount: "PA-1",
  state: "running",
};

const executionDestination: TradingDestination = {
  ...alpacaDestination,
  provider: "execution",
  label: "Execution",
  volumeOrders: true,
};

const binanceDestination: TradingDestination = {
  ...alpacaDestination,
  connection: "binance-paper",
  label: "Binance testnet",
  provider: "binance",
  venueAccount: "",
};

const bybitDestination: TradingDestination = {
  ...binanceDestination,
  connection: "bybit-paper",
  label: "Bybit testnet",
  provider: "bybit",
};

const linkedVenueOrder: VenueOrder = {
  connection: "alpaca-paper",
  venueAccount: "PA-1",
  route: { timeInForce: "day" },
  clientOrderId: sampleOrder.id,
  venueOrderId: "venue-123",
  sendAttempted: true,
  createdAt: "2026-06-24T00:01:00Z",
};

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

type RenderOrdersOptions = Pick<
  RenderWithApiOptions,
  "auth" | "persistGlobalAccount" | "referencePageFeatures"
>;

function renderOrders(
  initialEntry: string,
  navigation?: ReactNode,
  apiOverrides?: Partial<OfficerApi>,
  options: RenderOrdersOptions = {},
) {
  return render(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-test-theme" defaultMode="light">
        <DisplayPreferencesProvider
          densityStorageKey="pit-test-density"
          tradeStyleStorageKey="pit-test-style"
        >
          <MemoryRouter initialEntries={[initialEntry]}>
            {navigation}
            <SidebarProvider>
              <Orders />
            </SidebarProvider>
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      ...options,
      api: {
        checkOrder: checkOrderMock,
        submitOrder: submitOrderMock,
        exportBusinessCsv: exportBusinessCsvMock,
        fetchAccounts: fetchAccountsMock,
        fetchAssets: fetchAssetsMock,
        fetchTradingDestinations: fetchTradingDestinationsMock,
        fetchOrderDetail: fetchOrderDetailMock,
        fetchEventReproduction: fetchEventReproductionMock,
        fetchPublicKeyById: fetchPublicKeyByIdMock,
        submitExecutionReport: submitExecutionReportMock,
        confirmOrder: confirmOrderMock,
        cancelOrder: cancelOrderMock,
        confirmOrderReview: confirmOrderReviewMock,
        forceOrderReview: forceOrderReviewMock,
        cancelOrderReview: cancelOrderReviewMock,
        sendPaperOrder: sendPaperOrderMock,
        sendLiveOrder: sendLiveOrderMock,
        ...apiOverrides,
      },
    },
  );
}

beforeEach(async () => {
  // Reset, not clear: clearing keeps queued *Once results, so a case that
  // ends before its submit (a timeout on a stalled machine) would hand its
  // queued submitOrder result to the next cases.
  vi.resetAllMocks();
  resetRoutes();
  registerOfficerDefaults(["positions"]);
  useTradingMock.mockReturnValue(defaultTradingResult);
  await i18n.changeLanguage("en");
  useOrdersMock.mockReturnValue(readyPage<Order>([]));
  useTradesMock.mockReturnValue(readyPage<Trade>([]));
  useBalancesMock.mockReturnValue(readyEmpty<Balance[]>([]));
  removeStoredPreference("pit-officer-orders-submit-tab");
  removeStoredPreference("pit-officer-orders-venue-mode");
  fetchAccountsMock.mockResolvedValue([]);
  fetchAssetsMock.mockResolvedValue([]);
  fetchTradingDestinationsMock.mockResolvedValue([]);
  checkOrderMock.mockResolvedValue({
    verdict: "accept",
    held: false,
    passed: true,
    rejects: [],
    reviews: [],
    wouldDisplayPrice: "",
    wouldBlock: null,
  });
  submitOrderMock.mockResolvedValue({
    id: sampleOrder.id,
    approval: {
      signedApproval: "hold-envelope",
      keyId: "key-1",
      id: sampleOrder.id,
      verdict: "accept",
      reasons: [],
    },
  });
  exportBusinessCsvMock.mockResolvedValue({
    blob: new Blob(["csv"]),
    filename: "business.csv",
  });
  submitExecutionReportMock.mockResolvedValue({
    id: "report-alpha-1",
    blocks: [],
    outcomes: [],
    signedAttestation: "",
    attestationKeyId: "",
    signed: false,
  });
  confirmOrderMock.mockResolvedValue({
    order: { ...sampleOrder, status: "committed" },
    signedAttestation: "",
    attestationKeyId: "",
    signed: false,
  });
  cancelOrderMock.mockResolvedValue({
    order: { ...sampleOrder, status: "rolled_back" },
    signedAttestation: "",
    attestationKeyId: "",
    signed: false,
  });
  sendPaperOrderMock.mockResolvedValue({
    signedApproval: "paper-envelope",
    keyId: "key-1",
    id: sampleOrder.id,
    verdict: "accept",
    reasons: [],
    venueSend: {
      status: "acknowledged",
      venueOrder: linkedVenueOrder,
    },
  });
  fetchOrderDetailMock.mockResolvedValue({
    order: sampleOrder,
    events: [],
    trades: [],
  });
  Object.defineProperty(URL, "createObjectURL", {
    configurable: true,
    value: vi.fn(() => "blob:orders-csv"),
  });
  Object.defineProperty(URL, "revokeObjectURL", {
    configurable: true,
    value: vi.fn(),
  });
  HTMLAnchorElement.prototype.click = () => {};
});

afterEach(() => {
  vi.useRealTimers();
});

describe("Orders page tabs", () => {
  it("switches from orders to trades and back by clicking tabs", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    expect(
      screen.getByRole("tabpanel", { name: /^orders$/i }),
    ).toHaveTextContent(i18n.t("orders:empty.orders.title"));
    expect(
      screen.queryByRole("tabpanel", { name: /^trades$/i }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /^trades$/i }));
    expect(
      screen.getByRole("tabpanel", { name: /^trades$/i }),
    ).toHaveTextContent(i18n.t("orders:empty.trades.title"));
    expect(
      screen.queryByRole("tabpanel", { name: /^orders$/i }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /^orders$/i }));
    expect(
      screen.getByRole("tabpanel", { name: /^orders$/i }),
    ).toHaveTextContent(i18n.t("orders:empty.orders.title"));
    expect(
      screen.queryByRole("tabpanel", { name: /^trades$/i }),
    ).not.toBeInTheDocument();
  });
});

describe("Orders video guide plaque", () => {
  const PLAQUE = "Learn how this section works";

  it("shows the MCP guide while no order exists at all", () => {
    renderOrders("/orders");

    const panel = screen.getByRole("tabpanel", { name: /^orders$/i });
    expect(within(panel).getByText(PLAQUE)).toBeInTheDocument();
    expect(
      within(panel).getByRole("link", {
        name: "Video: connecting an agent over MCP",
      }),
    ).toHaveAttribute(
      "href",
      "https://www.youtube.com/watch?v=zq7a9xc0GD0&t=121s",
    );
  });

  it("hides the plaque when a filter empties the list", () => {
    renderOrders("/orders?account=desk-alpha");

    expect(screen.queryByText(PLAQUE)).not.toBeInTheDocument();
  });

  it("hides the plaque once an order exists", () => {
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    renderOrders("/orders");

    expect(screen.queryByText(PLAQUE)).not.toBeInTheDocument();
  });

  it("hides the plaque while the list is stale", () => {
    const stale: PollingResult<{ items: Order[]; total: number }> = {
      load: {
        state: "ready",
        data: { items: [], total: 0 },
        error: "Offline",
      },
      reload: vi.fn(),
    };
    useOrdersMock.mockReturnValue(stale);
    renderOrders("/orders");

    expect(screen.queryByText(PLAQUE)).not.toBeInTheDocument();
  });
});

describe("Orders account pre-fill", () => {
  it("suggests accounts and assets inside the add order dialog", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([{ code: "desk-alpha" }]);
    fetchAssetsMock.mockImplementation(async (filters) => {
      if (filters.code === "AA") {
        return [{ code: "AAPL", title: "Apple Inc.", assetClass: "equity" }];
      }
      if (filters.code === "US") {
        return [{ code: "USD", title: "US Dollar", assetClass: "cash" }];
      }
      return [];
    });
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk");
    expect(
      await within(dialog).findByRole("option", { name: "desk-alpha" }),
    ).toBeInTheDocument();

    await user.type(within(dialog).getByLabelText("Base asset"), "AA");
    expect(
      await within(dialog).findByRole("option", { name: "AAPL" }),
    ).toBeInTheDocument();

    await user.type(within(dialog).getByLabelText("Quote asset"), "US");
    expect(
      await within(dialog).findByRole("option", { name: "USD" }),
    ).toBeInTheDocument();
  });

  it("applies advanced order filters only after apply", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    await user.type(within(dialog).getAllByPlaceholderText("Value")[0], "100");

    expect(lastOrderFilters()).not.toEqual(
      expect.objectContaining({ amountMin: "100" }),
    );
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();

    await user.click(
      within(dialog).getByRole("button", {
        name: /apply advanced filter/i,
      }),
    );

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({
          amountMode: "greater_than",
          amountMin: "100",
        }),
      ),
    );
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    expect(screen.getByText(/amount: Greater than 100/i)).toBeInTheDocument();
  });

  it("disables advanced order filters while a numeric value is invalid", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    const amount = within(dialog).getAllByPlaceholderText("Value")[0];
    await user.type(amount, ".");

    expect(
      within(dialog).getByRole("button", {
        name: /apply advanced filter/i,
      }),
    ).toBeDisabled();

    expect(
      screen.getByRole("dialog", { name: /more filters/i }),
    ).toBeInTheDocument();
    expect(amount).toBeInvalid();
    expect(amount).toHaveProperty("validationMessage", invalidNumber);
    expect(within(dialog).getAllByText(invalidNumber)).toHaveLength(1);
    expect(lastOrderFilters()).not.toEqual(
      expect.objectContaining({
        amountMode: "greater_than",
        amountMin: expect.any(String),
      }),
    );
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
  });

  it("seeds the account filter from the ?account= query param", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha");
    await waitFor(() =>
      expect(screen.getByPlaceholderText(/filter by account/i)).toHaveValue(
        "desk-alpha",
      ),
    );
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.getByPlaceholderText(/filter by account/i)).toHaveValue("");
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
  });

  it("pre-fills the new-order account when a single account is filtered", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha");

    await user.click(screen.getAllByRole("button", { name: /add order/i })[0]);

    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and settle" }),
    );
    expect(within(dialog).getByLabelText("Account")).toHaveValue("desk-alpha");
  });

  it("opens a blank new-order form when no account filter is set", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getAllByRole("button", { name: /add order/i })[0]);

    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and settle" }),
    );
    expect(within(dialog).getByLabelText("Account")).toHaveValue("");
  });

  it("drops the pre-fill once the account filter is cleared", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha");

    const filter = screen.getByPlaceholderText(/filter by account/i);
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    await user.clear(filter);
    await waitFor(() => expect(filter).toHaveValue(""));
    await user.keyboard("{Enter}");
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: /add order/i })[0]);

    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and settle" }),
    );
    expect(within(dialog).getByLabelText("Account")).toHaveValue("");
  });
});

const invalidNumber =
  "Enter a number such as 1234.5: a point for decimals, no commas or spaces.";
const signNotAllowed = "Enter the number without a plus or minus sign.";

/** The field keeps `text` as typed and shows `message` once, in its own box. */
async function expectRefusedText(
  user: ReturnType<typeof userEvent.setup>,
  field: HTMLElement,
  text: string,
  message = invalidNumber,
) {
  await user.clear(field);
  await user.paste(text);
  expect(field).toHaveValue(text);
  expect(field).toHaveAccessibleDescription(message);
  expect(
    within(field.parentElement!.parentElement!).getAllByText(message),
  ).toHaveLength(1);
}

async function waitForLiveCheck() {
  await act(async () => {
    await new Promise((resolve) =>
      window.setTimeout(resolve, DEFAULT_SEARCH_DEBOUNCE_MS + 50),
    );
  });
}

async function openDialog(
  user: ReturnType<typeof userEvent.setup>,
  pickTab = true,
) {
  await user.click(screen.getAllByRole("button", { name: /add order/i })[0]);
  const dialog = await screen.findByRole("dialog");
  if (
    pickTab &&
    within(dialog).queryByRole("tab", { selected: true }) === null
  ) {
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and settle" }),
    );
  }
  return dialog;
}

async function fillOrderFields(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) {
  await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
  await fillOrderFieldsAfterAccount(user, dialog);
}

async function fillOrderFieldsAfterAccount(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) {
  await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
  await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
  await user.click(within(dialog).getByRole("button", { name: "Buy" }));
  await user.click(
    within(dialog).getByRole("button", { name: "Quantity (base)" }),
  );
  await user.type(within(dialog).getByLabelText("Amount"), "10");
}

async function expectPriceRequired(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
  submit: HTMLElement,
  label: string,
  hint: string | RegExp,
) {
  const price = within(dialog).getByLabelText(label);
  expect(price).toHaveAttribute("placeholder", "required");
  expect(within(dialog).getByText(hint)).toBeInTheDocument();
  expect(submit).toBeDisabled();
  await user.type(price, ".");
  expect(submit).toBeDisabled();
  await user.clear(price);
  await user.type(price, "-10");
  expect(submit).toBeEnabled();
}

async function enablePaperSending(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) {
  await user.click(within(dialog).getByRole("tab", { name: "Send to venue" }));
  await user.click(within(dialog).getByRole("button", { name: "Paper" }));
}

async function chooseTimeInForce(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
  option: string | RegExp,
) {
  const select = await within(dialog).findByRole("combobox", {
    name: "Time in force",
  });
  await chooseDialogOption(user, select, option);
}

describe("Orders status filter", () => {
  it("has no status filter by default and applies the active set on the quick button", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    // No status is sent until a filter is chosen.
    await waitFor(() => expect(lastOrderFilters()).toBeDefined());
    expect(lastOrderFilters()).not.toHaveProperty("status");

    await user.click(screen.getByRole("button", { name: /^active$/i }));

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({
          status:
            "submitted,accepted,committed,partially_filled,awaiting_review",
        }),
      ),
    );
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    // The Active quick set is a shorthand, so it is not surfaced as an
    // advanced-filter chip.
    expect(screen.queryByText(/status:/i)).not.toBeInTheDocument();
  });

  it("clears the status filter with the All quick button", async () => {
    const user = userEvent.setup();
    renderOrders(
      "/orders?status=submitted,accepted,committed,partially_filled,awaiting_review",
    );

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({
          status:
            "submitted,accepted,committed,partially_filled,awaiting_review",
        }),
      ),
    );

    await user.click(screen.getByRole("button", { name: /^all$/i }));

    await waitFor(() =>
      expect(lastOrderFilters()).not.toHaveProperty("status"),
    );
  });

  it("opens the advanced status draft with every status selected for All orders", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });

    for (const checkbox of within(dialog).getAllByRole("checkbox")) {
      expect(checkbox).toBeChecked();
    }
  });

  it("does not allow applying an empty advanced status set", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    await user.click(
      within(dialog).getAllByRole("button", { name: /clear all/i })[0],
    );

    expect(
      within(dialog).getByRole("button", { name: /apply advanced filter/i }),
    ).toBeDisabled();
    expect(lastOrderFilters()).not.toHaveProperty("status");
  });

  it("applies a custom status subset from the advanced dialog and shows it as a chip", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    await user.click(
      within(dialog).getAllByRole("button", { name: /clear all/i })[0],
    );
    await user.click(within(dialog).getByRole("checkbox", { name: "Filled" }));
    await user.click(
      within(dialog).getByRole("button", { name: /apply advanced filter/i }),
    );

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({ status: "filled" }),
      ),
    );
    // A genuine custom subset (not All or Active) is surfaced as a chip.
    expect(screen.getByText(/status: Filled/i)).toBeInTheDocument();
  });

  it("selects the whole active group from the advanced group controls", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    await user.click(
      within(dialog).getAllByRole("button", { name: /clear all/i })[0],
    );
    await user.click(
      within(dialog).getAllByRole("button", { name: /select all/i })[1],
    );
    await user.click(
      within(dialog).getByRole("button", { name: /apply advanced filter/i }),
    );

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({
          status:
            "submitted,accepted,committed,partially_filled,awaiting_review",
        }),
      ),
    );
    // Equal to the Active quick set, so no status chip is shown.
    expect(screen.getByText(/active filters/i)).toBeInTheDocument();
    expect(screen.queryByText(/status:/i)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^active$/i })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("normalizes the full advanced status set to the All quick filter", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    await user.click(
      within(dialog).getAllByRole("button", { name: /select all/i })[0],
    );
    await user.click(
      within(dialog).getByRole("button", { name: /apply advanced filter/i }),
    );

    await waitFor(() =>
      expect(lastOrderFilters()).not.toHaveProperty("status"),
    );
    expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^all$/i })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });
});

describe("Orders side & amount-kind toggles", () => {
  it("renders side as buy/sell segmented buttons without a default selection", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    const sideGroup = within(dialog).getByRole("group", { name: "Side" });
    expect(
      within(sideGroup).getByRole("button", { name: "Buy" }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(
      within(sideGroup).getByRole("button", { name: "Sell" }),
    ).toHaveAttribute("aria-pressed", "false");
  });

  it("does not pre-select an amount kind", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    const kindGroup = within(dialog).getByRole("group", {
      name: "Amount kind",
    });
    for (const button of within(kindGroup).getAllByRole("button")) {
      expect(button).toHaveAttribute("aria-pressed", "false");
    }
  });

  it("keeps active account prefill without side or amount-kind defaults", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha");
    const dialog = await openDialog(user);

    expect(within(dialog).getByLabelText("Account")).toHaveValue("desk-alpha");

    const sideGroup = within(dialog).getByRole("group", { name: "Side" });
    expect(
      within(sideGroup).getByRole("button", { name: "Buy" }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(
      within(sideGroup).getByRole("button", { name: "Sell" }),
    ).toHaveAttribute("aria-pressed", "false");

    const kindGroup = within(dialog).getByRole("group", {
      name: "Amount kind",
    });
    for (const button of within(kindGroup).getAllByRole("button")) {
      expect(button).toHaveAttribute("aria-pressed", "false");
    }
  });

  it("clears typed order-entry fields with inline reset controls", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    const fields = [
      within(dialog).getByLabelText("ID (optional)"),
      within(dialog).getByLabelText("Account"),
      within(dialog).getByLabelText("Base asset"),
      within(dialog).getByLabelText("Quote asset"),
      within(dialog).getByLabelText("Amount"),
      within(dialog).getByLabelText("Limit price (required to settle)"),
    ];
    for (const field of fields) {
      await user.type(field, "1");
    }

    const clears = within(dialog).getAllByRole("button", {
      name: /clear field/i,
    });
    expect(clears).toHaveLength(fields.length);

    await user.click(clears[0]!);
    expect(fields[0]).toHaveValue("");
  });
});

describe("Orders submit mode", () => {
  it.each([
    ["immediate", "Submit and settle"],
    ["drop_copy", "Drop copy"],
    ["hold", "Submit and wait"],
    ["venue", "Send to venue"],
  ])(
    "restores %s and focuses Account on the first open",
    async (value, label) => {
      const user = userEvent.setup();
      setStoredPreference("pit-officer-orders-submit-tab", value);
      renderOrders("/orders");
      const dialog = await openDialog(user, false);

      expect(within(dialog).getByRole("tab", { name: label })).toHaveAttribute(
        "aria-selected",
        "true",
      );
      expect(within(dialog).getByLabelText("Account")).toHaveFocus();
    },
  );

  it("shows the sending guide beside the footer buttons only for Send to venue", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    const guide = () =>
      within(dialog).queryByRole("link", {
        name: "Video guide on YouTube: what happens to a sent order",
      });

    // No submit mode is chosen yet.
    expect(guide()).not.toBeInTheDocument();
    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );
    expect(guide()?.nextElementSibling).toBe(
      within(dialog).getByRole("button", { name: "Cancel" }),
    );
    for (const label of ["Submit and settle", "Submit and wait", "Drop copy"]) {
      await user.click(within(dialog).getByRole("tab", { name: label }));
      expect(guide()).not.toBeInTheDocument();
    }
  });

  it("shows the paper-first guide in the submit mode row only for Send to venue", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    const guide = () =>
      within(dialog).queryByRole("link", {
        name: "Video guide on YouTube: a paper account first",
      });

    for (const label of ["Submit and settle", "Submit and wait", "Drop copy"]) {
      await user.click(within(dialog).getByRole("tab", { name: label }));
      expect(guide()).not.toBeInTheDocument();
    }
    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );
    expect(guide()).toHaveAttribute(
      "href",
      "https://www.youtube.com/watch?v=LgDSHpEeHpo",
    );
    expect(guide()?.previousElementSibling).toBe(
      within(dialog).getByRole("tablist", { name: "Submit mode" }),
    );
  });

  it("treats an unknown stored submit tab as no selection", async () => {
    const user = userEvent.setup();
    setStoredPreference("pit-officer-orders-submit-tab", "unknown");
    renderOrders("/orders");
    const dialog = await openDialog(user, false);

    expect(
      within(dialog).queryByRole("tab", { selected: true }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("tabpanel")).not.toBeInTheDocument();
    expect(
      within(dialog).getByText("Select a submit mode."),
    ).toBeInTheDocument();
  });

  it("persists an Officer tab across close, reopen, and a successful send", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    let dialog = await openDialog(user, false);
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    dialog = await openDialog(user, false);
    expect(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(within(dialog).getByLabelText("Account")).toHaveFocus();
    await fillOrderFields(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "Add order" }));
    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(1));
    const detail = await screen.findByRole("dialog", {
      name: `Order ${sampleOrder.id}`,
    });
    expect(within(detail).getByText("Order added")).toBeVisible();
    await within(detail).findByText("Account");
    await user.click(
      within(detail).getAllByRole("button", { name: "Close" })[0],
    );
    dialog = await openDialog(user, false);
    expect(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    ).toHaveAttribute("aria-selected", "true");
  });

  it.each([
    [
      "Submit and settle",
      "Run pre-trade, reserve, and settle at the order price now.",
      "Limit price (required to settle)",
    ],
    [
      "Submit and wait",
      "Run pre-trade, record the lock, and wait for execution reports.",
      "Limit price (optional)",
    ],
  ])(
    "shows the own fields and help for %s",
    async (label, help, priceLabel) => {
      const user = userEvent.setup();
      renderOrders("/orders");
      const dialog = await openDialog(user, false);
      await user.click(within(dialog).getByRole("tab", { name: label }));
      const content = within(dialog).getByRole("tabpanel", { name: label });
      expect(within(content).getByText(help)).toBeInTheDocument();
      expect(
        within(content).getByRole("link", { name: "OpenAPI" }),
      ).toHaveAttribute("href", "/docs");
      expect(
        within(content).queryByRole("group", { name: "Mode" }),
      ).not.toBeInTheDocument();
      expect(within(content).getByLabelText(priceLabel)).toBeInTheDocument();
      await fillOrderFields(user, dialog);
      expect(
        await within(content).findByText("Preview: would pass"),
      ).toBeInTheDocument();
    },
  );

  it("shows the own drop-copy fields without a live check preview", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await within(dialog).findByText("Preview: would pass");
    expect(
      within(dialog).getByRole("link", { name: "Details" }),
    ).toHaveAttribute(
      "href",
      "https://officer.openpit.dev/how-it-works/pre-trade-checks/?officer#three-answers",
    );
    await user.click(within(dialog).getByRole("tab", { name: "Drop copy" }));
    checkOrderMock.mockClear();
    const content = within(dialog).getByRole("tabpanel", { name: "Drop copy" });
    expect(
      within(content).getByText(
        "Run every policy but enforce no rejects or account and group blocks. A limit price is required.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("link", { name: "Details" }),
    ).toHaveAttribute(
      "href",
      "https://officer.openpit.dev/how-it-works/drop-copy/?officer#report-a-trade",
    );
    const price = within(content).getByLabelText(
      "Limit price (required for drop-copy)",
    );
    expect(price).toHaveAttribute("placeholder", "required");
    expect(
      within(content).getByText(
        "Market orders cannot be submitted as drop-copy.",
      ),
    ).toBeInTheDocument();
    expect(within(content).getByLabelText("Account")).toHaveValue("desk-alpha");
    await user.type(price, "100");
    await act(async () => {
      await new Promise((resolve) =>
        window.setTimeout(resolve, DEFAULT_SEARCH_DEBOUNCE_MS + 50),
      );
    });
    expect(checkOrderMock).not.toHaveBeenCalled();
    expect(
      within(content).queryByText("Preview: would pass"),
    ).not.toBeInTheDocument();
  });

  it("moves keyboard focus without selecting a tab until Enter or Space", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    const first = within(dialog).getByRole("tab", {
      name: "Submit and settle",
    });
    expect(first).toHaveFocus();
    expect(first).toHaveAttribute("aria-selected", "false");
    await user.keyboard("{ArrowRight}");
    const hold = within(dialog).getByRole("tab", { name: "Submit and wait" });
    await waitFor(() => expect(hold).toHaveFocus());
    expect(hold).toHaveAttribute("aria-selected", "false");
    expect(within(dialog).queryByLabelText("Account")).not.toBeInTheDocument();
    await user.keyboard("{Enter}");
    expect(hold).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{ArrowRight}");
    const venue = within(dialog).getByRole("tab", { name: "Send to venue" });
    await waitFor(() => expect(venue).toHaveFocus());
    expect(venue).toHaveAttribute("aria-selected", "false");
    expect(hold).toHaveAttribute("aria-selected", "true");
    await user.keyboard(" ");
    expect(venue).toHaveAttribute("aria-selected", "true");
  });

  it("does not pre-select a submit tab or mount fields", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    const tabs = within(dialog).getAllByRole("tab");
    expect(tabs).toHaveLength(4);
    expect(tabs.map((tab) => tab.textContent)).toEqual([
      "Submit and settle",
      "Submit and wait",
      "Send to venue",
      "Drop copy",
    ]);
    for (const tab of tabs) {
      expect(tab).toHaveAttribute("aria-selected", "false");
    }
    expect(within(dialog).queryByRole("tabpanel")).not.toBeInTheDocument();
    expect(within(dialog).queryByLabelText("Account")).not.toBeInTheDocument();
    expect(
      within(dialog).getByText("Select a submit mode."),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: "Add order" }),
    ).toBeDisabled();
  });

  it("keeps a fully seeded clone disabled and skips checks until a submit tab is chosen", async () => {
    const user = userEvent.setup();
    const detail = await openSampleOrderDetail(user, {
      order: { ...sampleOrder, price: "123" },
      events: [],
      trades: [],
    });
    await user.click(
      await within(detail).findByRole("button", {
        name: `Clone order ${sampleOrder.id}`,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });

    for (const tab of within(dialog).getAllByRole("tab")) {
      expect(tab).toHaveAttribute("aria-selected", "false");
    }
    expect(within(dialog).queryByRole("tabpanel")).not.toBeInTheDocument();
    expect(
      within(dialog).getByText("Select a submit mode."),
    ).toBeInTheDocument();
    const submitButton = within(dialog).getByRole("button", {
      name: "Add order",
    });
    expect(submitButton).toBeDisabled();
    await act(async () => {
      await new Promise((resolve) =>
        window.setTimeout(resolve, DEFAULT_SEARCH_DEBOUNCE_MS + 50),
      );
    });
    expect(checkOrderMock).not.toHaveBeenCalled();

    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and settle" }),
    );
    expect(submitButton).toBeEnabled();
    expect(
      within(dialog).queryByText("Select a submit mode."),
    ).not.toBeInTheDocument();
    expect(within(dialog).getByLabelText("Account")).toHaveValue("desk-alpha");
    expect(within(dialog).getByLabelText("Base asset")).toHaveValue("AAPL");
    expect(within(dialog).getByLabelText("Quote asset")).toHaveValue("USD");
    expect(within(dialog).getByLabelText("Amount")).toHaveValue("100");
    expect(
      within(dialog).getByLabelText("Limit price (required to settle)"),
    ).toHaveValue("123");
    expect(within(dialog).getByRole("button", { name: "Buy" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(
      within(dialog).getByRole("button", { name: "Quantity (base)" }),
    ).toHaveAttribute("aria-pressed", "true");
    await within(dialog).findByText("Preview: would pass");
    expect(checkOrderMock).toHaveBeenCalledTimes(1);
  });

  it("keeps submit disabled until side and amount kind are chosen on the active tab", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(
      within(dialog).getByLabelText("ID (optional)"),
      "ord-supplied-000001",
    );
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.type(
      within(dialog).getByLabelText("Limit price (required to settle)"),
      "100",
    );

    const submitButton = within(dialog).getByRole("button", {
      name: /add order/i,
    });

    // Text fields filled on the active tab, but side and amount kind are missing.
    expect(submitButton).toBeDisabled();

    const sideGroup = within(dialog).getByRole("group", { name: "Side" });
    await user.click(within(sideGroup).getByRole("button", { name: /buy/i }));
    // Side chosen, amount kind still missing.
    expect(submitButton).toBeDisabled();

    const kindGroup = within(dialog).getByRole("group", {
      name: "Amount kind",
    });
    await user.click(
      within(kindGroup).getByRole("button", { name: /quantity/i }),
    );
    // Amount kind chosen on the active tab.
    expect(submitButton).toBeEnabled();

    await user.click(submitButton);
    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(1));
    const submitted = submitOrderMock.mock.calls[0][0];
    const missingAccount = submitOrderMock.mock.calls[0][1];
    const signal = submitOrderMock.mock.calls[0][2];
    expect(submitted).toMatchObject({
      id: "ord-supplied-000001",
      account: "desk-alpha",
      baseAsset: "AAPL",
      quoteAsset: "USD",
      side: "buy",
      amountKind: "quantity",
      amountValue: "100",
      mode: "immediate",
    });
    expect(submitted).not.toHaveProperty("submitMode");
    expect(missingAccount).toBe("reject");
    expect(signal).toBeInstanceOf(AbortSignal);
  });

  it("allows volume for modes that settle immediately", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "1000");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /volume/i }));
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and settle/i }),
    );
    await user.type(
      within(dialog).getByLabelText("Limit price (required to settle)"),
      "10",
    );

    expect(
      within(dialog).getByRole("button", { name: /add order/i }),
    ).toBeEnabled();
    expect(submitOrderMock).not.toHaveBeenCalled();

    await user.click(within(dialog).getByRole("tab", { name: /^drop copy/i }));
    await user.clear(
      within(dialog).getByLabelText("Limit price (required for drop-copy)"),
    );
    await user.type(
      within(dialog).getByLabelText("Limit price (required for drop-copy)"),
      "10",
    );
    expect(
      within(dialog).getByRole("button", { name: /submit drop-copy/i }),
    ).toBeEnabled();
  });

  it("requires confirmation for the exclusive drop-copy mode", async () => {
    const user = userEvent.setup();
    submitOrderMock.mockResolvedValueOnce({
      id: "ord-drop-copy-000001",
      status: "committed",
    });
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(within(dialog).getByRole("tab", { name: /^drop copy/i }));

    const modeGroup = within(dialog).getByRole("tablist", {
      name: "Submit mode",
    });
    expect(within(modeGroup).getAllByRole("tab")).toHaveLength(4);
    expect(
      within(modeGroup).getByRole("tab", { name: /^drop copy/i }),
    ).toHaveAttribute("aria-selected", "true");
    expect(
      within(modeGroup).getByRole("tab", { name: /submit and wait/i }),
    ).toHaveAttribute("aria-selected", "false");
    expect(within(dialog).getByLabelText("ID (optional)")).toHaveAttribute(
      "placeholder",
      "server generated when blank",
    );
    expect(
      within(dialog).getByText(
        /use your own unique ID when you need a stable order handle/i,
      ),
    ).toBeInTheDocument();
    const submit = within(dialog).getByRole("button", {
      name: /submit drop-copy/i,
    });
    await expectPriceRequired(
      user,
      dialog,
      submit,
      "Limit price (required for drop-copy)",
      /market orders cannot be submitted as drop-copy/i,
    );

    await user.click(submit);
    expect(submitOrderMock).not.toHaveBeenCalled();

    const confirmation = await screen.findByRole("alertdialog", {
      name: /submit without enforced pre-trade approval/i,
    });
    expect(
      within(confirmation).getByText(
        /neither this submit nor later execution reports are signed or attested/i,
      ),
    ).toBeInTheDocument();
    expect(
      within(confirmation).getByText(
        /if the account is unknown, it will be created with default settings/i,
      ),
    ).toBeInTheDocument();
    const confirmAction = within(confirmation).getByRole("button", {
      name: /submit drop-copy/i,
    });
    expect(confirmAction).toHaveClass(
      ...buttonVariants({ variant: "danger", size: null }).split(" "),
    );
    await user.click(confirmAction);

    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(1));
    expect(submitOrderMock.mock.calls[0][0]).toMatchObject({
      mode: "drop_copy",
    });
    expect(submitOrderMock.mock.calls[0][0]).not.toHaveProperty("id");
    expect(submitOrderMock.mock.calls[0][0]).not.toHaveProperty("dropCopy");
    // Drop-copy reports a fact that already happened, so the account is
    // always created on demand rather than asked about.
    expect(submitOrderMock.mock.calls[0][1]).toBe("create");
  });

  it("requires a provided decimal limit price to submit and settle", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await fillOrderFields(user, dialog);
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and settle/i }),
    );

    const submit = within(dialog).getByRole("button", { name: /add order/i });
    await expectPriceRequired(
      user,
      dialog,
      submit,
      "Limit price (required to settle)",
      "Market orders cannot be settled on submit. Use Submit and wait instead.",
    );
    expect(submitOrderMock).not.toHaveBeenCalled();
  });

  it("offers to create a missing account for an immediate submit and resubmits with create", async () => {
    const user = userEvent.setup();
    submitOrderMock.mockRejectedValueOnce(
      new ApiError(
        'block account: account "desk-new" does not exist',
        "account_missing",
        404,
        undefined,
        "desk-new",
      ),
    );
    submitOrderMock.mockResolvedValueOnce({
      id: sampleOrder.id,
      approval: { verdict: "accept" },
    });
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-new");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and settle/i }),
    );
    await user.type(
      within(dialog).getByLabelText("Limit price (required to settle)"),
      "100",
    );
    await user.click(
      within(dialog).getByRole("button", { name: /add order/i }),
    );

    const confirmation = await screen.findByRole("alertdialog", {
      name: "Account does not exist",
    });
    expect(submitOrderMock).toHaveBeenCalledTimes(1);
    expect(submitOrderMock.mock.calls[0][1]).toBe("reject");

    await user.click(
      within(confirmation).getByRole("button", {
        name: "Create account and continue",
      }),
    );

    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(2));
    expect(submitOrderMock.mock.calls[1][0]).toMatchObject({
      account: "desk-new",
      mode: "immediate",
    });
    expect(submitOrderMock.mock.calls[1][1]).toBe("create");
  });

  it("surfaces a drop-copy validation error returned by the API", async () => {
    const user = userEvent.setup();
    const apiMessage = "Drop-copy market orders require a limit price.";
    submitOrderMock.mockRejectedValueOnce(
      new ApiError(apiMessage, "validation", 400),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(within(dialog).getByRole("tab", { name: /^drop copy/i }));
    await user.type(
      within(dialog).getByLabelText("Limit price (required for drop-copy)"),
      "10",
    );
    await user.click(
      within(dialog).getByRole("button", { name: /submit drop-copy/i }),
    );
    const confirmation = await screen.findByRole("alertdialog", {
      name: /submit without enforced pre-trade approval/i,
    });
    await user.click(
      within(confirmation).getByRole("button", { name: /submit drop-copy/i }),
    );

    expect(await screen.findByText(apiMessage)).toBeInTheDocument();
  });

  it("disables order submission when a numeric field contains an invalid draft", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), ".");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and settle/i }),
    );

    expect(within(dialog).getByLabelText("Amount")).toHaveValue(".");
    expect(
      within(dialog).getByRole("button", { name: /add order/i }),
    ).toBeDisabled();
    expect(submitOrderMock).not.toHaveBeenCalled();
  });

  it("forwards signed amounts and prices and displays the API refusal", async () => {
    const user = userEvent.setup();
    submitOrderMock.mockRejectedValue(
      new ApiError("Signed amount refused by API", "validation", 400),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), ".");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    // The price is optional on hold; immediate requires it (tested apart).
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and wait/i }),
    );

    const submit = within(dialog).getByRole("button", { name: /add order/i });
    expect(submit).toBeDisabled();

    await user.clear(within(dialog).getByLabelText("Amount"));
    await user.type(within(dialog).getByLabelText("Amount"), "-100,25");
    expect(submit).toBeDisabled();
    await user.clear(within(dialog).getByLabelText("Amount"));
    await user.type(within(dialog).getByLabelText("Amount"), "-100.25");
    expect(submit).toBeEnabled();

    await user.type(
      within(dialog).getByLabelText("Limit price (optional)"),
      ".",
    );
    expect(submit).toBeDisabled();

    await user.clear(within(dialog).getByLabelText("Limit price (optional)"));
    await user.type(
      within(dialog).getByLabelText("Limit price (optional)"),
      "-10,000000000000000001",
    );
    expect(submit).toBeDisabled();
    await user.clear(within(dialog).getByLabelText("Limit price (optional)"));
    await user.type(
      within(dialog).getByLabelText("Limit price (optional)"),
      "-10.000000000000000001",
    );
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() =>
      expect(submitOrderMock).toHaveBeenCalledWith(
        expect.objectContaining({
          amountValue: "-100.25",
          price: "-10.000000000000000001",
          mode: "hold",
        }),
        "reject",
        expect.any(AbortSignal),
      ),
    );
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Signed amount refused by API",
    );
  });

  it("neither checks nor submits a refused amount or price until it is corrected", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    );
    await fillOrderFields(user, dialog);
    const amount = within(dialog).getByLabelText("Amount");
    const price = within(dialog).getByLabelText("Limit price (optional)");
    const submit = within(dialog).getByRole("button", { name: "Add order" });
    await user.type(price, "20");
    await within(dialog).findByText("Preview: would pass");
    checkOrderMock.mockClear();

    for (const [field, texts, corrected] of [
      [amount, ["1e3", "1.234,50", "1,234.50", " 10"], "1000.50"],
      [price, ["1e3", "1,5", " 20", " "], "1.5"],
    ] as const) {
      for (const text of texts) {
        await expectRefusedText(user, field, text);
        expect(submit).toBeDisabled();
        await user.type(field, "{Enter}");
        await waitForLiveCheck();
        expect(checkOrderMock).not.toHaveBeenCalled();
        expect(
          within(dialog).queryByText("Preview: would pass"),
        ).not.toBeInTheDocument();
      }
      await user.clear(field);
      await user.paste(corrected);
      expect(field).toBeValid();
      await within(dialog).findByText("Preview: would pass");
      expect(checkOrderMock).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining(
          field === amount
            ? { amountValue: "1000.50", price: "20" }
            : { amountValue: "1000.50", price: "1.5" },
        ),
        expect.any(AbortSignal),
      );
      checkOrderMock.mockClear();
    }
    expect(submitOrderMock).not.toHaveBeenCalled();
    await user.click(submit);
    await waitFor(() =>
      expect(submitOrderMock).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ amountValue: "1000.50", price: "1.5" }),
        "reject",
        expect.any(AbortSignal),
      ),
    );
  });

  it("clears busy after aborting an in-flight submit", async () => {
    const user = userEvent.setup();
    submitOrderMock.mockImplementation(
      (_body, _missingAccount, signal) =>
        new Promise((_, reject) => {
          signal?.addEventListener(
            "abort",
            () => {
              reject(new DOMException("aborted", "AbortError"));
            },
            { once: true },
          );
        }),
    );
    renderOrders("/orders");
    let dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and settle/i }),
    );
    await user.type(
      within(dialog).getByLabelText("Limit price (required to settle)"),
      "100",
    );
    await user.click(
      within(dialog).getByRole("button", { name: /add order/i }),
    );
    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(1));

    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );

    dialog = await openDialog(user);
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and settle/i }),
    );
    await user.type(
      within(dialog).getByLabelText("Limit price (required to settle)"),
      "100",
    );

    expect(
      within(dialog).getByRole("button", { name: /add order/i }),
    ).toBeEnabled();
  });
});

describe("Orders workflow confirm/cancel shortcuts", () => {
  const acceptedEvent: OrderEvent = {
    id: "evt-pre-trade-accepted",
    order: sampleOrder.id,
    at: "2026-06-24T11:08:00Z",
    type: "pre_trade_accepted",
    source: "panel",
    principal: "",
    signed: true,
    alg: "ed25519",
  };

  beforeEach(() => {
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [acceptedEvent],
      trades: [],
    });
  });

  // Fill the add-order dialog with a valid workflow order and submit it. The
  // resulting detail carries the recorded pre-trade accept attestation.
  async function submitWorkflowOrder(user: ReturnType<typeof userEvent.setup>) {
    const dialog = await openDialog(user);
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(
      within(dialog).getByRole("tab", { name: /submit and wait/i }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: /add order/i }),
    );
  }

  it("confirms and cancels from the recorded approval", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await submitWorkflowOrder(user);

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    const confirm = await within(detail).findByRole("button", {
      name: "Confirm",
    });
    await user.click(confirm);

    await waitFor(() =>
      expect(confirmOrderMock).toHaveBeenCalledWith("ord-alpha-1"),
    );
    const cancel = await within(detail).findByRole("button", {
      name: "Cancel order",
    });
    await user.click(cancel);
    await user.type(within(detail).getByLabelText("Leaves quantity"), "100");
    await user.click(
      within(detail).getByRole("button", { name: "Cancel order" }),
    );
    await waitFor(() =>
      expect(cancelOrderMock).toHaveBeenCalledWith("ord-alpha-1", {
        leavesQuantity: "100",
      }),
    );
  });

  it("opens cancellation leaves empty", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await submitWorkflowOrder(user);

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });

    await user.click(
      within(detail).getByRole("button", { name: "Cancel order" }),
    );

    expect(within(detail).getByLabelText("Leaves quantity")).toHaveValue("");
  });

  it.each(["+1.500", "-1.500"])(
    "cancels with raw signed leaves %s",
    async (value) => {
      const user = userEvent.setup();
      renderOrders("/orders");

      await submitWorkflowOrder(user);

      const detail = await screen.findByRole("dialog", {
        name: "Order ord-alpha-1",
      });
      await user.click(
        within(detail).getByRole("button", { name: "Cancel order" }),
      );
      const leaves = within(detail).getByLabelText("Leaves quantity");
      await user.type(leaves, value);
      expect(leaves).toHaveValue(value);
      await user.click(
        within(detail).getByRole("button", { name: "Cancel order" }),
      );

      await waitFor(() =>
        expect(cancelOrderMock).toHaveBeenCalledWith("ord-alpha-1", {
          leavesQuantity: value,
        }),
      );
    },
  );

  it("does not cancel with refused leaves until they are corrected", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    await submitWorkflowOrder(user);
    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    await user.click(
      within(detail).getByRole("button", { name: "Cancel order" }),
    );
    const leaves = within(detail).getByLabelText("Leaves quantity");
    const cancel = within(detail).getByRole("button", { name: "Cancel order" });
    for (const text of ["1e3", "1,5", " 1", " "]) {
      await expectRefusedText(user, leaves, text);
      expect(cancel).toBeDisabled();
    }
    await user.type(leaves, "{Enter}");
    expect(cancelOrderMock).not.toHaveBeenCalled();
    await user.clear(leaves);
    await user.type(leaves, "1.5");
    await user.click(cancel);
    await waitFor(() =>
      expect(cancelOrderMock).toHaveBeenCalledExactlyOnceWith("ord-alpha-1", {
        leavesQuantity: "1.5",
      }),
    );
  });

  it("cancels with no leaves instead of inventing a replacement", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await submitWorkflowOrder(user);

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    await user.click(
      within(detail).getByRole("button", { name: "Cancel order" }),
    );
    const cancel = within(detail).getByRole("button", {
      name: "Cancel order",
    });
    expect(cancel).toBeEnabled();
    await user.click(cancel);

    await waitFor(() =>
      expect(cancelOrderMock).toHaveBeenCalledWith("ord-alpha-1", {}),
    );
  });

  it("does not offer shortcuts for a rejected workflow submit", async () => {
    const user = userEvent.setup();
    const rejectedOrder: Order = { ...sampleOrder, status: "rejected" };
    submitOrderMock.mockResolvedValueOnce({
      id: rejectedOrder.id,
      approval: {
        signedApproval: "rejected-hold-envelope",
        keyId: "key-1",
        id: rejectedOrder.id,
        verdict: "reject",
        reasons: [
          {
            code: "policy_reject",
            scope: "account",
            policy: "daily_loss",
            reason: "Rejected by policy",
            details: "",
          },
        ],
      },
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: rejectedOrder,
      events: [],
      trades: [],
    });
    renderOrders("/orders");

    await submitWorkflowOrder(user);

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    expect(
      within(detail).queryByRole("button", { name: "Confirm" }),
    ).not.toBeInTheDocument();
    expect(
      within(detail).queryByRole("button", { name: "Cancel order" }),
    ).not.toBeInTheDocument();
  });

  it("surfaces execution_report_required after report activity", async () => {
    const user = userEvent.setup();
    confirmOrderMock.mockRejectedValueOnce(
      new ApiError(
        "Submit an explicit execution report for this order.",
        "execution_report_required",
        409,
      ),
    );
    renderOrders("/orders");

    await submitWorkflowOrder(user);

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    await user.click(
      await within(detail).findByRole("button", { name: "Confirm" }),
    );

    expect(
      await within(detail).findByText(
        "Submit an explicit execution report for this order.",
      ),
    ).toBeInTheDocument();
  });

  it("hides shortcuts for a terminal order even with a recorded approval", async () => {
    const user = userEvent.setup();
    const terminalOrder: Order = { ...sampleOrder, status: "filled" };
    submitOrderMock.mockResolvedValueOnce({
      id: terminalOrder.id,
      approval: {
        signedApproval: "hold-envelope",
        keyId: "key-1",
        id: terminalOrder.id,
        verdict: "accept",
        reasons: [],
      },
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: terminalOrder,
      events: [{ ...acceptedEvent, order: terminalOrder.id }],
      trades: [],
    });
    renderOrders("/orders");

    await submitWorkflowOrder(user);

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    expect(
      within(detail).queryByRole("button", { name: "Confirm" }),
    ).not.toBeInTheDocument();
    expect(
      within(detail).queryByRole("button", { name: "Cancel order" }),
    ).not.toBeInTheDocument();
    expect(confirmOrderMock).not.toHaveBeenCalled();
  });

  it("offers shortcuts for an attested hold order not submitted in this session", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    renderOrders("/orders");

    await user.click(screen.getByText("ord-alpha-1"));
    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });

    expect(
      await within(detail).findByRole("button", { name: "Confirm" }),
    ).toBeInTheDocument();
    expect(
      within(detail).getByRole("button", { name: "Cancel order" }),
    ).toBeInTheDocument();
  });

  it("hides Cancel order and keeps Confirm when orders.cancel.post is denied", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    renderOrders("/orders", undefined, undefined, {
      auth: { can: (id: string) => id !== "orders.cancel.post" },
    });

    await user.click(screen.getByText("ord-alpha-1"));
    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });

    expect(
      await within(detail).findByRole("button", { name: "Confirm" }),
    ).toBeInTheDocument();
    expect(
      within(detail).queryByRole("button", { name: "Cancel order" }),
    ).not.toBeInTheDocument();
  });

  it("hides shortcuts without a recorded pre-trade accept attestation", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [
        {
          id: "evt-pre-trade-accepted-unattested",
          order: sampleOrder.id,
          at: "2026-06-24T11:08:00Z",
          type: "pre_trade_accepted",
          source: "panel",
          principal: "",
          signed: false,
        },
      ],
      trades: [],
    });
    renderOrders("/orders");

    await user.click(screen.getByText("ord-alpha-1"));
    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });

    expect(
      within(detail).queryByRole("button", { name: "Confirm" }),
    ).not.toBeInTheDocument();
    expect(
      within(detail).queryByRole("button", { name: "Cancel order" }),
    ).not.toBeInTheDocument();
  });
});

describe("Orders row signed indicator", () => {
  it("shows a key icon next to the id only for a signed order", () => {
    useOrdersMock.mockReturnValue(
      readyPage<Order>([
        sampleOrder,
        { ...sampleOrder, id: "ord-alpha-signed", signed: true },
      ]),
    );
    renderOrders("/orders");

    const rows = screen.getAllByRole("row");
    const unsignedRow = rows.find((row) =>
      row.textContent?.includes("ord-alpha-1"),
    );
    const signedRow = rows.find((row) =>
      row.textContent?.includes("ord-alpha-signed"),
    );
    expect(unsignedRow).toBeDefined();
    expect(signedRow).toBeDefined();

    expect(
      within(unsignedRow as HTMLElement).queryByRole("img", { hidden: true }),
    ).not.toBeInTheDocument();
    expect(
      within(signedRow as HTMLElement).getByRole("img", { hidden: true }),
    ).toBeInTheDocument();
  });
});

describe("Orders drop-copy marker", () => {
  // The badge tone only exists as cva classes, so compare against the exact
  // class set `variant="danger"` produces; `neutral` shares none of them.
  function expectDangerBadge(badge: HTMLElement): void {
    for (const className of badgeVariants({ variant: "danger" }).split(" ")) {
      expect(badge).toHaveClass(className);
    }
  }

  it("shows the danger badge in both the table and detail dialog", async () => {
    const user = userEvent.setup();
    const order: Order = {
      ...sampleOrder,
      id: "ord-drop-copy-1",
      source: "panel",
      dropCopy: true,
    };
    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events: [],
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    const row = screen
      .getAllByRole("row")
      .find((candidate) => candidate.textContent?.includes(order.id));
    expect(row).toBeDefined();
    const rowBadge = within(row as HTMLElement).getByText("DROP COPY");
    expect(rowBadge).toBeInTheDocument();
    expectDangerBadge(rowBadge);

    await user.click(within(row as HTMLElement).getByText(order.id));
    const detail = await screen.findByRole("dialog", {
      name: `Order ${order.id}`,
    });
    const detailBadge = within(detail).getByText("DROP COPY");
    expect(detailBadge).toBeInTheDocument();
    expectDangerBadge(detailBadge);
  });
});

describe("Order status rows", () => {
  it("uses neutral submitted, cancelled and source badges and danger tone for rejected and rolled-back rows", () => {
    const submitted: Order = { ...sampleOrder, status: "submitted" };
    const rejected: Order = {
      ...sampleOrder,
      id: "ord-rejected",
      status: "rejected",
      source: "mcp",
    };
    const cancelled: Order = {
      ...sampleOrder,
      id: "ord-cancelled",
      status: "cancelled",
    };
    const rolledBack: Order = {
      ...sampleOrder,
      id: "ord-rolled-back",
      status: "rolled_back",
    };
    useOrdersMock.mockReturnValue(
      readyPage([submitted, rejected, cancelled, rolledBack]),
    );
    renderOrders("/orders");

    const submittedRow = screen.getByText(submitted.id).closest("tr")!;
    const rejectedRow = screen.getByText(rejected.id).closest("tr")!;
    const neutral = badgeVariants({ variant: "neutral" });
    expect(within(submittedRow).getByText("Submitted")).toHaveClass(neutral, {
      exact: true,
    });
    expect(within(submittedRow).getByText("Panel")).toHaveClass(neutral, {
      exact: true,
    });
    expect(within(rejectedRow).getByText("MCP")).toHaveClass(neutral, {
      exact: true,
    });
    expect(within(rejectedRow).getByText("MCP")).toHaveClass("text-muted-lt");
    expect(screen.getByText("Cancelled")).toHaveClass(neutral, { exact: true });
    const cancelledRow = screen.getByText(cancelled.id).closest("tr")!;
    for (const row of [submittedRow, cancelledRow]) {
      expect(row).not.toHaveClass("bg-[var(--danger-wash)]");
    }
    const rolledBackRow = screen.getByText(rolledBack.id).closest("tr")!;
    for (const row of [rejectedRow, rolledBackRow]) {
      expect(row).toHaveClass("bg-[var(--danger-wash)]");
    }

    act(() => {
      rejectedRow.focus();
    });
    expect(rejectedRow).toHaveClass("bg-[var(--danger-wash)]", "ring-1");
  });
});

describe("Orders ledger display", () => {
  it("shows each current author and keeps the code available", async () => {
    const order = { ...sampleOrder, principal: "p1", principalTitle: "Alex" };
    const trade = { ...sampleTrade, principal: "p2", principalTitle: "Sam" };
    useOrdersMock.mockReturnValue(readyPage([order]));
    fetchOrderDetailMock.mockResolvedValue({
      order,
      events: [
        {
          id: "submitted",
          order: order.id,
          at: order.at,
          type: "pre_trade_accepted",
          source: "panel",
          principal: "p3",
          principalTitle: "Alex",
          signed: false,
          alg: "",
        },
      ],
      trades: [trade],
    });
    renderOrders("/orders");
    expect(screen.getByTitle("p1")).toHaveTextContent("Alex");
    await userEvent.setup().click(screen.getByText(order.id));
    const dialog = within(await screen.findByRole("dialog"));
    expect(await dialog.findByTitle("p1")).toHaveTextContent("Alex");
    expect(dialog.getByTitle("p3")).toHaveTextContent("Alex");
    const fill = dialog.getByText(trade.id).closest("tr")!;
    expect(within(fill).getByTitle("p2")).toHaveTextContent("Sam");
  });

  it("groups order values in both the table and read-only details", async () => {
    const order: Order = {
      ...sampleOrder,
      amountValue: "1200.00",
      price: "2345.67",
      displayPrice: "3456.7800",
      commissionSubtotals: [{ amount: "-1234.50", currency: "USD" }],
    };
    const trade: Trade = {
      ...sampleTrade,
      quantity: "2345.00",
      price: "3456.78",
      lockPrice: "4567.8900",
      commission: { amount: "-2345.60", currency: "USD" },
    };
    useOrdersMock.mockReturnValue(readyPage([order]));
    fetchOrderDetailMock.mockResolvedValue({
      order,
      events: [],
      trades: [trade],
    });
    renderOrders("/orders");
    const row = screen.getByText(order.id).closest("tr")!;
    const expected = [
      "1\u202f200.00 qty",
      "2\u202f345.67",
      "3\u202f456.7800",
      "-1\u202f234.50 USD",
    ];
    const cells = within(row).getAllByRole("cell");
    for (const value of expected) {
      expect(cells.map((cell) => cell.textContent)).toContain(value);
    }

    await userEvent.setup().click(within(row).getByText(order.id));
    const detail = await screen.findByRole("dialog");
    expect(detail).toHaveAccessibleDescription(
      /1\u202f200\.00 qty · 2\u202f345\.67$/,
    );
    const dialog = within(detail);
    for (const value of ["3\u202f456.7800", "-1\u202f234.50 USD"]) {
      expect(
        dialog.getByText(value, { normalizer: (text) => text }),
      ).toBeVisible();
    }

    const tradeRow = dialog.getByText(trade.id).closest("tr")!;
    const tradeCells = within(tradeRow).getAllByRole("cell");
    for (const value of [
      "2\u202f345.00",
      "3\u202f456.78",
      "4\u202f567.8900",
      "-2\u202f345.60 USD",
    ]) {
      expect(tradeCells.map((cell) => cell.textContent)).toContain(value);
    }
  });

  it("cuts the decimals of the orders table and keeps the details full", async () => {
    storeDecimals(2);
    const order: Order = {
      ...sampleOrder,
      amountValue: "1.5",
      price: "2345.6789",
      displayPrice: "3456.7899",
      commissionSubtotals: [{ amount: "-0.0099", currency: "USD" }],
    };
    const trade: Trade = {
      ...sampleTrade,
      quantity: "2345.6789",
      price: "3456",
      lockPrice: "4567.8999",
      commission: { amount: "0.12345", currency: "USD" },
    };
    useOrdersMock.mockReturnValue(readyPage([order]));
    fetchOrderDetailMock.mockResolvedValue({
      order,
      events: [],
      trades: [trade],
    });
    renderOrders("/orders");
    const row = screen.getByText(order.id).closest("tr")!;
    expect(
      within(row)
        .getAllByRole("cell")
        .map((cell) => cell.textContent),
    ).toEqual(
      expect.arrayContaining([
        "1.50 qty",
        "2\u202f345.67",
        "3\u202f456.78",
        "-0.00 USD",
      ]),
    );

    await userEvent.setup().click(within(row).getByText(order.id));
    const detail = await screen.findByRole("dialog");
    expect(detail).toHaveAccessibleDescription(/1\.5 qty · 2\u202f345\.6789$/);
    const tradeRow = within(detail).getByText(trade.id).closest("tr")!;
    expect(
      within(tradeRow)
        .getAllByRole("cell")
        .map((cell) => cell.textContent),
    ).toEqual(
      expect.arrayContaining([
        "2\u202f345.6789",
        "3\u202f456",
        "4\u202f567.8999",
        "0.12345 USD",
      ]),
    );
  });

  it("applies the menu above the trades table to it at once", async () => {
    const user = userEvent.setup();
    useTradesMock.mockReturnValue(
      readyPage<Trade>([
        {
          ...sampleTrade,
          quantity: "1.50000000",
          price: "2345.67899",
          lockPrice: "3456.78999",
          commission: { amount: "0.12345", currency: "USD" },
        },
      ]),
    );
    renderOrders("/orders?tab=trades");
    const cells = () =>
      within(screen.getByText(sampleTrade.id).closest("tr")!)
        .getAllByRole("cell", { hidden: true })
        .map((cell) => cell.textContent);
    expect(cells()).toEqual(
      expect.arrayContaining([
        "1.50000000",
        "2\u202f345.67899",
        "3\u202f456.78999",
        "0.12345 USD",
      ]),
    );

    await user.click(screen.getByRole("button", { name: "Decimals: all" }));
    await user.click(screen.getByRole("menuitemradio", { name: "4" }));
    expect(cells()).toEqual(
      expect.arrayContaining([
        "1.5000",
        "2\u202f345.6789",
        "3\u202f456.7899",
        "0.1234 USD",
      ]),
    );
    await user.click(
      screen.getByRole("menuitemcheckbox", { name: "Hide trailing zeros" }),
    );
    expect(cells()).toEqual(
      expect.arrayContaining(["1.5", "2\u202f345.6789", "0.1234 USD"]),
    );
  });

  it("wraps a cell between its amounts, never between a number and its unit", () => {
    useOrdersMock.mockReturnValue(
      readyPage([
        {
          ...sampleOrder,
          amountValue: "1.11111111111",
          commissionSubtotals: [
            { amount: "1234.50", currency: "USD" },
            { amount: "-0.25", currency: "BTC" },
          ],
        },
      ]),
    );
    renderOrders("/orders");

    for (const amount of [
      "1.11111111111 qty",
      "1\u202f234.50 USD,",
      "-0.25 BTC",
    ]) {
      expect(
        screen.getByText(amount, { normalizer: (text) => text }),
      ).toHaveClass("whitespace-nowrap");
    }
    expect(
      screen.getByRole("cell", { name: "1\u202f234.50 USD, -0.25 BTC" }),
    ).toBeVisible();
  });

  it("maps timeline badges to the domain event types", async () => {
    const cases = [
      ["submitted", "Submitted", "neutral"],
      ["pre_trade_accepted", "Pre-trade accepted", "ok"],
      ["pre_trade_review", "Pre-trade review", "warn"],
      ["pre_trade_rejected", "Pre-trade rejected", "danger"],
      ["committed", "Committed", "ok"],
      ["rolled_back", "Rolled back", "danger"],
      ["confirmed", "Confirmed", "neutral"],
      ["fill", "Fill", "ok"],
      ["commission", "Commission", "neutral"],
      ["cancelled", "Cancelled", "neutral"],
      ["future_event", "future_event", "neutral"],
    ] as const;
    const events: OrderEvent[] = cases.map(([type]) => ({
      id: `event-${type}`,
      order: sampleOrder.id,
      at: sampleOrder.at,
      type,
      source: "api",
      principal: "",
      signed: false,
    }));
    const dialog = within(
      await openSampleOrderDetail(userEvent.setup(), {
        order: sampleOrder,
        events,
        trades: [],
      }),
    );

    for (const [, label, variant] of cases) {
      expect(
        dialog.getByText(label, { selector: "[data-slot=badge]" }),
      ).toHaveClass(badgeVariants({ variant }), { exact: true });
    }
  });
});

describe("Orders drop-copy submission id", () => {
  async function submitDropCopy(externalId?: string) {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    if (externalId) {
      await user.type(
        within(dialog).getByLabelText("ID (optional)"),
        externalId,
      );
    }
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await user.click(within(dialog).getByRole("tab", { name: /^drop copy/i }));
    await user.type(
      within(dialog).getByLabelText("Limit price (required for drop-copy)"),
      "10",
    );
    await user.click(
      within(dialog).getByRole("button", { name: /submit drop-copy/i }),
    );

    const confirmation = await screen.findByRole("alertdialog", {
      name: /submit without enforced pre-trade approval/i,
    });
    await user.click(
      within(confirmation).getByRole("button", { name: /submit drop-copy/i }),
    );

    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(1));
    return submitOrderMock.mock.calls[0][0];
  }

  it("does not send an ID when the operator leaves it blank", async () => {
    const submitted = await submitDropCopy();

    expect(submitted).toMatchObject({ mode: "drop_copy" });
    expect(submitted).not.toHaveProperty("id");
  });

  it("forwards an operator-supplied ID", async () => {
    const submitted = await submitDropCopy("drop-copy-supplied-000001");

    expect(submitted).toMatchObject({
      id: "drop-copy-supplied-000001",
      mode: "drop_copy",
    });
  });
});

describe("Orders row filters", () => {
  it("filters orders by the row account and instrument", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    renderOrders("/orders");

    const row = screen
      .getAllByRole("row")
      .find((candidate) => candidate.textContent?.includes("ord-alpha-1"));
    expect(row).toBeDefined();
    const scope = within(row as HTMLElement);

    await user.click(
      scope.getByRole("button", { name: /filter by desk-alpha/i }),
    );
    expect(screen.getByPlaceholderText(/filter by account/i)).toHaveValue(
      "desk-alpha",
    );

    await user.click(
      scope.getByRole("button", { name: /filter by aapl \/ usd/i }),
    );
    expect(screen.getByPlaceholderText("Base")).toHaveValue("AAPL");
    expect(screen.getByPlaceholderText("Quote")).toHaveValue("USD");
  });

  it("exposes order links from trades as new-tab friendly deep links", async () => {
    const user = userEvent.setup();
    useTradesMock.mockReturnValue(
      readyPage<Trade>([
        {
          id: "trd-alpha-1",
          order: "ord-alpha-1",
          account: "desk-alpha",
          at: "2026-06-24T00:00:00Z",
          source: "panel",
          baseAsset: "AAPL",
          quoteAsset: "USD",
          side: "buy",
          quantity: "1200.00",
          price: "2345.67",
          lockPrice: "3456.7800",
          commission: { amount: "-1234.50", currency: "USD" },
        },
      ]),
    );
    renderOrders("/orders?tab=trades");

    await user.click(screen.getByRole("tab", { name: /^trades$/i }));
    const link = screen.getByRole("link", { name: "ord-alpha-1" });
    expect(link).toHaveClass("text-accent", "hover:underline");
    const row = link.closest("tr")!;
    const cells = within(row)
      .getAllByRole("cell")
      .map((cell) => cell.textContent);
    expect(cells).toEqual(
      expect.arrayContaining([
        "1\u202f200.00",
        "2\u202f345.67",
        "3\u202f456.7800",
        "-1\u202f234.50 USD",
      ]),
    );
    expect(link).toHaveAttribute(
      "href",
      expect.stringContaining("order=ord-alpha-1"),
    );
    expect(link).toHaveAttribute(
      "title",
      expect.stringContaining("Ctrl-click"),
    );
  });
});

describe("Order detail account block placement", () => {
  it("shows the account block reason beside the fill event that caused it", async () => {
    const user = userEvent.setup();
    const order = {
      ...sampleOrder,
      id: "ord-alpha-3",
      status: "filled",
      price: "99",
    };
    const events: OrderEvent[] = [
      {
        id: "evt-alpha-1",
        order: "ord-alpha-3",
        at: "2026-06-24T11:07:00Z",
        type: "submitted",
        source: "panel",
        principal: "",
        signed: false,
      },
      {
        id: "evt-alpha-2",
        order: "ord-alpha-3",
        at: "2026-06-24T11:08:00Z",
        type: "fill",
        source: "panel",
        principal: "",
        fillQuantity: "1200.00",
        fillPrice: "2345.67",
        fillLockPrice: "3456.7800",
        commission: { amount: "-1234.50", currency: "USD" },
        rejectCode: "missing_required_field",
        rejectScope: "account",
        rejectReason: "failed to access required field 'remaining quantity'",
        rejectDetails: "failed to access field 'fill.leaves_quantity'",
        signed: false,
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events,
      trades: [],
    });
    renderOrders("/orders");

    await user.click(screen.getByText("ord-alpha-3"));

    const dialog = await screen.findByRole("dialog");
    const blockReason = await within(dialog).findByText(
      /failed to access required field/i,
    );
    const fillEvent = blockReason.closest("li");

    expect(fillEvent).not.toBeNull();
    expect(
      within(fillEvent as HTMLElement).getByText("Fill"),
    ).toBeInTheDocument();
    for (const value of [
      "qty\u00a01\u202f200.00 @ 2\u202f345.67",
      " (lock\u00a03\u202f456.7800)",
      "commission -1\u202f234.50 USD",
    ]) {
      expect(
        within(fillEvent as HTMLElement).getByText(value, {
          normalizer: (text) => text,
        }),
      ).toBeVisible();
    }

    const orderFields = within(dialog).getByText("Account").closest(".grid");
    expect(orderFields).not.toBeNull();
    expect(
      within(orderFields as HTMLElement).queryByText(
        /failed to access required field/i,
      ),
    ).not.toBeInTheDocument();
  });
});

describe("Order detail per-event verification", () => {
  it("shows a key icon on a signed event and opens its per-event panel", async () => {
    const user = userEvent.setup();
    const order = { ...sampleOrder, id: "ord-signed-evt", signed: true };
    const events: OrderEvent[] = [
      {
        id: "evt-unsigned",
        order: "ord-signed-evt",
        at: "2026-06-24T11:07:00Z",
        type: "submitted",
        source: "panel",
        principal: "",
        signed: false,
      },
      {
        id: "evt-signed",
        order: "ord-signed-evt",
        at: "2026-06-24T11:08:00Z",
        type: "fill",
        source: "panel",
        principal: "",
        fillQuantity: "2",
        fillPrice: "99",
        signed: true,
        alg: "ed25519",
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({ order, events, trades: [] });
    fetchEventReproductionMock.mockResolvedValue({
      requestType: "execution_report",
      event: events[1],
      attestation: {
        signedEnvelope: "env-evt-verbatim",
        keyId: "key-e",
        alg: "ed25519",
        requestType: "execution_report",
        mode: "immediate",
        issuedAt: "2026-06-24T11:08:00Z",
        signed: true,
      },
      request: null,
      response: {
        submitResponse: null,
        executionReport: {
          blocks: [],
          signedAttestation: "env-evt-verbatim",
          attestationKeyId: "key-e",
          signed: true,
        },
        confirm: null,
        cancel: null,
      },
      canonicalApproval: '{"requestType":"execution_report"}',
      publicKey: {
        keyId: "key-e",
        alg: "ed25519",
        format: "pem-pkcs8",
        key: "PEM",
      },
      eSign: { alg: "ed25519", noESign: false, signed: true },
      signature: "sig-e",
      reason: "",
    });
    fetchPublicKeyByIdMock.mockResolvedValue({
      keyId: "key-e",
      alg: "ed25519",
      format: "raw-base64",
      key: "RAW",
    });

    renderOrders("/orders");
    await user.click(screen.getByText("ord-signed-evt"));

    const dialog = await screen.findByRole("dialog");
    // The signed fill event exposes a verify affordance; the unsigned submit
    // event does not.
    const signedButton = within(dialog).getByRole("button", {
      name: /Reproduce and verify this event's signature/i,
    });
    expect(
      within(dialog).queryByRole("button", {
        name: /Reproduce this event's unsigned attestation/i,
      }),
    ).not.toBeInTheDocument();

    await user.click(signedButton);

    // The per-event reproduction panel opens and requests the (order, event).
    await waitFor(() => expect(fetchEventReproductionMock).toHaveBeenCalled());
    const [orderId, eventId] = fetchEventReproductionMock.mock.calls[0];
    expect(orderId).toBe("ord-signed-evt");
    expect(eventId).toBe("evt-signed");

    // The verbatim envelope renders inside the opened panel.
    await waitFor(() =>
      expect(
        screen
          .getAllByRole("textbox")
          .some(
            (el) => (el as HTMLTextAreaElement).value === "env-evt-verbatim",
          ),
      ).toBe(true),
    );
  });
});

describe("Orders business CSV export", () => {
  it("exports orders with account and source filters but no display size", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha&source=panel");

    await user.click(
      screen.getByRole("button", { name: /export orders csv/i }),
    );
    await user.click(screen.getByRole("button", { name: /^export$/i }));

    await waitFor(() => expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1));
    expect(exportBusinessCsvMock).toHaveBeenCalledWith(
      expect.objectContaining({
        entity: "orders",
        filters: {
          account: "desk-alpha",
          source: "panel",
        },
      }),
    );
    expect(exportBusinessCsvMock.mock.calls[0][0].filters).not.toHaveProperty(
      "limit",
    );
  });

  it("normalizes URL _all source before loading and exporting orders", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha&source=_all");

    expect(useOrdersMock).toHaveBeenCalledWith(
      expect.objectContaining({ account: "desk-alpha", source: undefined }),
      true,
    );
    expect(useTradesMock).toHaveBeenCalledWith(
      expect.objectContaining({
        account: "desk-alpha",
        source: undefined,
        limit: 50,
        offset: 0,
      }),
      true,
    );

    await user.click(
      screen.getByRole("button", { name: /export orders csv/i }),
    );
    await user.click(screen.getByRole("button", { name: /^export$/i }));

    await waitFor(() => expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1));
    expect(exportBusinessCsvMock).toHaveBeenCalledWith(
      expect.objectContaining({
        entity: "orders",
        filters: { account: "desk-alpha" },
      }),
    );
    expect(exportBusinessCsvMock.mock.calls[0][0].filters).not.toHaveProperty(
      "source",
    );
    expect(exportBusinessCsvMock.mock.calls[0][0].filters).not.toHaveProperty(
      "limit",
    );
  });

  it("exports trades with account and source filters but no display size", async () => {
    const user = userEvent.setup();
    renderOrders("/orders?account=desk-alpha&source=api");

    await user.click(screen.getByRole("tab", { name: /^trades$/i }));
    await user.click(
      screen.getByRole("button", { name: /export trades csv/i }),
    );
    await user.click(screen.getByRole("button", { name: /^export$/i }));

    await waitFor(() => expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1));
    expect(exportBusinessCsvMock).toHaveBeenCalledWith(
      expect.objectContaining({
        entity: "trades",
        filters: {
          account: "desk-alpha",
          source: "api",
        },
      }),
    );
    expect(exportBusinessCsvMock.mock.calls[0][0].filters).not.toHaveProperty(
      "limit",
    );
  });

  it("downloads using the returned business CSV filename", async () => {
    const user = userEvent.setup();
    const anchors: HTMLAnchorElement[] = [];
    const realCreateElement = document.createElement.bind(document);
    const createElementSpy = vi
      .spyOn(document, "createElement")
      .mockImplementation(((
        tagName: string,
        options?: ElementCreationOptions,
      ) => {
        const element = realCreateElement(tagName, options);
        if (tagName === "a") {
          anchors.push(element as HTMLAnchorElement);
        }
        return element;
      }) as typeof document.createElement);
    exportBusinessCsvMock.mockResolvedValueOnce({
      blob: new Blob(["orders"]),
      filename: "orders-export.csv",
    });
    renderOrders("/orders");

    await user.click(
      screen.getByRole("button", { name: /export orders csv/i }),
    );
    await user.click(screen.getByRole("button", { name: /^export$/i }));

    await waitFor(() => expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1));
    expect(anchors.at(-1)?.download).toBe("orders-export.csv");
    createElementSpy.mockRestore();
  });
});

describe("Execution report leaves contract", () => {
  function alphaFourOrder() {
    return {
      ...sampleOrder,
      id: "ord-alpha-4",
      status: "filled" as const,
      price: "12",
      leavesQuantity: "2",
      displayPrice: "12",
    };
  }

  async function openReport(
    user: ReturnType<typeof userEvent.setup>,
    order = alphaFourOrder(),
  ) {
    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events: [],
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText("ord-alpha-4"));
    await screen.findByRole("dialog", { name: "Order ord-alpha-4" });
    await user.click(
      screen.getByRole("button", { name: "Submit execution report" }),
    );
    await screen.findByLabelText("Target status");
  }

  async function selectStatus(
    user: ReturnType<typeof userEvent.setup>,
    label: string,
  ) {
    await chooseDialogOption(
      user,
      screen.getByLabelText("Target status"),
      label,
    );
  }

  it.each([
    ["Filled", "filled"],
    ["Partially filled", "partially_filled"],
  ] as const)(
    "forwards valid decimal drafts verbatim for %s",
    async (label, status) => {
      const user = userEvent.setup();
      await openReport(user);
      await selectStatus(user, label);

      const leaves = screen.getByLabelText("Leaves quantity");
      expect(leaves).toHaveValue("");
      expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
      expect(
        screen.getByRole("button", { name: "Calculate leaves quantity" }),
      ).toBeInTheDocument();

      const quantity = screen.getByLabelText("Fill quantity");
      await user.clear(quantity);
      await user.type(quantity, "1.500");
      expect(quantity).toHaveValue("1.500");

      const price = screen.getByLabelText("Fill price");
      await user.clear(price);
      await user.type(price, "1.500");
      expect(price).toHaveValue("1.500");

      const lockPrice = screen.getByLabelText("Lock price (optional)");
      await user.clear(lockPrice);
      await user.type(lockPrice, "1.500");
      expect(lockPrice).toHaveValue("1.500");

      await user.type(leaves, "+1.500");
      expect(leaves).toHaveValue("+1.500");
      await user.click(screen.getByRole("button", { name: "Submit" }));

      await waitFor(() =>
        expect(submitExecutionReportMock).toHaveBeenLastCalledWith(
          "ord-alpha-4",
          {
            status,
            quantity: "1.500",
            price: "1.500",
            leavesQuantity: "+1.500",
            lockPrice: "1.500",
          },
        ),
      );
    },
  );

  it("keeps refused execution-report texts and submits only corrected ones", async () => {
    const user = userEvent.setup();
    await openReport(user);
    expect(
      screen.getByRole("link", {
        name: "Video guide on YouTube: reporting an execution by hand",
      }).nextElementSibling,
    ).toBe(screen.getByRole("button", { name: "Cancel" }));

    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    const submit = screen.getByRole("button", { name: "Submit" });
    const fields = [
      [screen.getByLabelText("Fill quantity"), " 2", "2"],
      [screen.getByLabelText("Fill price"), " 12", "12"],
      [screen.getByLabelText("Lock price (optional)"), " 12", "12"],
    ] as const;

    for (const [field, invalidValue, validValue] of fields) {
      for (const text of [invalidValue, "1e3", "1,5"]) {
        await expectRefusedText(user, field, text);
        expect(submit).toBeDisabled();
      }
      expect(submitExecutionReportMock).not.toHaveBeenCalled();

      await user.clear(field);
      await user.type(field, validValue);
      expect(field).toHaveValue(validValue);
      expect(submit).toBeEnabled();
    }
    const leaves = screen.getByLabelText("Leaves quantity");
    await expectRefusedText(user, leaves, " 0");
    expect(submit).toBeDisabled();
    expect(submitExecutionReportMock).not.toHaveBeenCalled();
    await user.clear(leaves);
    await user.type(leaves, "0");
    await user.click(submit);
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledExactlyOnceWith(
        "ord-alpha-4",
        {
          status: "filled",
          quantity: "2",
          price: "12",
          lockPrice: "12",
          leavesQuantity: "0",
        },
      ),
    );
  });

  it("refuses a commission-only fill draft the API would reject", async () => {
    const user = userEvent.setup();
    await openReport(user);

    await user.clear(screen.getByLabelText("Fill quantity"));
    await user.clear(screen.getByLabelText("Fill price"));
    await user.clear(screen.getByLabelText(/lock price/i));
    await user.type(screen.getByLabelText("Leaves quantity"), "1");
    await user.click(screen.getByRole("button", { name: "Fee" }));
    await user.type(screen.getByLabelText("Commission amount"), "0.50");
    await user.type(screen.getByLabelText("Commission currency"), "USD");

    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(submitExecutionReportMock).not.toHaveBeenCalled();
  });

  it("forwards signed leaves and displays the API refusal", async () => {
    const user = userEvent.setup();
    submitExecutionReportMock.mockRejectedValue(
      new ApiError("Signed leaves refused by API", "validation", 400),
    );
    await openReport(user);
    await selectStatus(user, "Accepted");

    const leaves = screen.getByLabelText("Leaves quantity");
    await user.type(leaves, "-1");
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "accepted",
        leavesQuantity: "-1",
      }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Signed leaves refused by API",
    );
  });

  it("explains malformed leaves while Submit is disabled", async () => {
    const user = userEvent.setup();
    await openReport(user);
    await selectStatus(user, "Accepted");

    const leaves = screen.getByLabelText("Leaves quantity");
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeEnabled();

    await user.type(leaves, ".");

    expect(leaves).toHaveAccessibleDescription(invalidNumber);
    expect(screen.getAllByText(invalidNumber)).toHaveLength(1);
    expect(submit).toBeDisabled();
  });

  it("keeps terminal no-fill leaves optional and sends no synthetic value", async () => {
    const user = userEvent.setup();
    await openReport(user);
    await selectStatus(user, "Cancelled");

    expect(screen.queryByLabelText("Fill quantity")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Fill price")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("");
    expect(screen.getByLabelText("Leaves quantity")).toBeValid();
    expect(screen.queryByText(invalidNumber)).not.toBeInTheDocument();
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeEnabled();
    await user.click(submit);

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "cancelled",
      }),
    );
  });

  it("records optional workflow leaves exactly as the operator entered them", async () => {
    const user = userEvent.setup();
    await openReport(user);
    await selectStatus(user, "Accepted");

    expect(screen.queryByLabelText("Fill quantity")).not.toBeInTheDocument();
    const leaves = screen.getByLabelText("Leaves quantity");
    await user.type(leaves, "1.23000");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "accepted",
        leavesQuantity: "1.23000",
      }),
    );
  });
  it("clones execution-report event commission and resulting status", async () => {
    const user = userEvent.setup();
    const order = alphaFourOrder();
    const events: OrderEvent[] = [
      {
        id: "evt-alpha-fill",
        order: order.id,
        at: "2026-06-24T11:08:00Z",
        type: "fill",
        source: "panel",
        principal: "",
        fillQuantity: "1",
        fillPrice: "12",
        fillLockPrice: "12",
        leavesQuantity: "1",
        orderStatus: "partially_filled",
        commission: { amount: "-0.50", currency: "USD" },
        signed: false,
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events,
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByLabelText(`Clone execution report from order ${order.id}`),
    );

    expect(await screen.findByLabelText("Fill quantity")).toHaveValue("1");
    expect(screen.getByLabelText("Fill price")).toHaveValue("12");
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("1");
    expect(screen.getByLabelText("Commission amount")).toHaveValue("0.50");
    expect(screen.getByRole("button", { name: "Rebate" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByLabelText("Commission currency")).toHaveValue("USD");

    await user.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(order.id, {
        status: "partially_filled",
        quantity: "1",
        price: "12",
        leavesQuantity: "1",
        lockPrice: "12",
        commission: { amount: "-0.50", currency: "USD" },
      }),
    );
  });

  it("clones a filled execution-report event without replacing fill quantity by leaves", async () => {
    const user = userEvent.setup();
    const order = alphaFourOrder();
    const events: OrderEvent[] = [
      {
        id: "evt-alpha-filled",
        order: order.id,
        at: "2026-06-24T11:09:00Z",
        type: "fill",
        source: "panel",
        principal: "",
        fillQuantity: "1",
        fillPrice: "12",
        fillLockPrice: "12",
        leavesQuantity: "0",
        orderStatus: "filled",
        signed: false,
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events,
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByLabelText(`Clone execution report from order ${order.id}`),
    );

    expect(await screen.findByLabelText("Fill quantity")).toHaveValue("1");
    expect(screen.getByLabelText("Fill price")).toHaveValue("12");
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("0");

    await user.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(order.id, {
        status: "filled",
        quantity: "1",
        price: "12",
        leavesQuantity: "0",
        lockPrice: "12",
      }),
    );
  });

  it("clones a terminal report without fill fields it cannot carry", async () => {
    const user = userEvent.setup();
    const order = alphaFourOrder();
    const events: OrderEvent[] = [
      {
        id: "evt-alpha-cancel-fill",
        order: order.id,
        at: "2026-06-24T11:10:00Z",
        type: "fill",
        source: "panel",
        principal: "",
        fillQuantity: "1.5",
        fillPrice: "12",
        fillLockPrice: "12",
        leavesQuantity: "0.5",
        orderStatus: "cancelled",
        commission: { amount: "-0.75", currency: "USD" },
        signed: false,
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events,
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByLabelText(`Clone execution report from order ${order.id}`),
    );

    expect(await screen.findByLabelText("Leaves quantity")).toHaveValue("0.5");
    expect(screen.queryByLabelText("Fill quantity")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Fill price")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Commission amount")).toHaveValue("0.75");
    expect(screen.getByLabelText("Commission currency")).toHaveValue("USD");

    await user.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(order.id, {
        status: "cancelled",
        leavesQuantity: "0.5",
        commission: { amount: "-0.75", currency: "USD" },
      }),
    );
  });

  it("calculates leaves quantity for a partial fill", async () => {
    const user = userEvent.setup();
    await openReport(user);
    await selectStatus(user, "Partially filled");

    await user.clear(screen.getByLabelText("Fill quantity"));
    await user.type(screen.getByLabelText("Fill quantity"), "0.5");
    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );

    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("1.5");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "partially_filled",
        quantity: "0.5",
        price: "12",
        leavesQuantity: "1.5",
        lockPrice: "12",
      }),
    );
  });

  it("leaves fill quantity empty when the remaining quantity is unknown", async () => {
    const user = userEvent.setup();
    const order = {
      ...alphaFourOrder(),
      amountKind: "volume" as const,
      amountValue: "3",
      leavesQuantity: "",
    };

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events: [],
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByRole("button", { name: "Submit execution report" }),
    );

    expect(screen.getByLabelText("Fill quantity")).toHaveValue("");
    expect(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    ).toBeDisabled();
  });

  it("calculates and forwards negative remaining quantities", async () => {
    const user = userEvent.setup();
    await openReport(user, { ...alphaFourOrder(), leavesQuantity: "-10" });

    const quantity = screen.getByLabelText("Fill quantity");
    expect(quantity).toHaveValue("-10");
    await user.clear(quantity);
    await user.type(quantity, "-2");
    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("-8");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "filled",
        quantity: "-2",
        price: "12",
        leavesQuantity: "-8",
        lockPrice: "12",
      }),
    );
  });

  it("seeds fill quantity from remaining leaves and calculates zero", async () => {
    const user = userEvent.setup();
    await openReport(user);

    const submit = screen.getByRole("button", { name: "Submit" });
    expect(screen.getByLabelText("Fill quantity")).toHaveValue("2");
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("");
    expect(submit).toBeDisabled();
    expect(screen.getByLabelText("Leaves quantity")).toBeValid();
    expect(screen.queryByText(invalidNumber)).not.toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("0");
    expect(submit).toBeEnabled();
    await user.click(submit);

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "filled",
        quantity: "2",
        price: "12",
        leavesQuantity: "0",
        lockPrice: "12",
      }),
    );
  });

  it("submits structured commission when all optional fields are set", async () => {
    const user = userEvent.setup();
    await openReport(user);

    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    await user.click(screen.getByRole("button", { name: "Fee" }));
    const commission = screen.getByLabelText("Commission amount");
    await user.type(screen.getByLabelText("Commission currency"), " USD ");
    await expectRefusedText(user, commission, "-0.50", signNotAllowed);
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    await user.clear(commission);
    await user.type(commission, "0.50");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "filled",
        quantity: "2",
        price: "12",
        leavesQuantity: "0",
        lockPrice: "12",
        commission: { amount: "0.50", currency: "USD" },
      }),
    );
  });

  it.each([
    { mode: "Fee", amount: "5" },
    { mode: "Rebate", amount: "-5" },
  ])(
    "refuses a sign in the amount of a $mode, which states it itself",
    async ({ mode, amount }) => {
      const user = userEvent.setup();
      await openReport(user);
      await user.click(
        screen.getByRole("button", { name: "Calculate leaves quantity" }),
      );
      await user.click(screen.getByRole("button", { name: mode }));
      await user.type(screen.getByLabelText("Commission currency"), "USD");
      const commission = screen.getByLabelText("Commission amount");
      const submit = screen.getByRole("button", { name: "Submit" });
      for (const [text, message] of [
        ["+5", signNotAllowed],
        ["-0", signNotAllowed],
        ["-5", signNotAllowed],
        ["1e3", invalidNumber],
        [" 5", invalidNumber],
      ]) {
        await expectRefusedText(user, commission, text, message);
        expect(submit).toBeDisabled();
      }
      await user.type(commission, "{Enter}");
      expect(submitExecutionReportMock).not.toHaveBeenCalled();
      await user.clear(commission);
      await user.type(commission, "5");
      expect(commission).toBeValid();
      await user.click(submit);
      await waitFor(() =>
        expect(submitExecutionReportMock).toHaveBeenCalledExactlyOnceWith(
          "ord-alpha-4",
          expect.objectContaining({
            commission: { amount, currency: "USD" },
          }),
        ),
      );
    },
  );

  it("disables submit while a structured commission is incomplete", async () => {
    const user = userEvent.setup();
    await openReport(user);

    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    await user.click(screen.getByRole("button", { name: "Fee" }));
    await user.type(screen.getByLabelText("Commission amount"), "0.50");

    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(submitExecutionReportMock).not.toHaveBeenCalled();
  });

  it("disables submit while a visible numeric draft is invalid", async () => {
    const user = userEvent.setup();
    await openReport(user);

    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeEnabled();

    const quantity = screen.getByLabelText("Fill quantity");
    await user.clear(quantity);
    await user.type(quantity, ".");

    expect(quantity).toHaveValue(".");
    expect(submit).toBeDisabled();
    expect(submitExecutionReportMock).not.toHaveBeenCalled();
  });

  it("forwards signed fill economics and displays the API refusal", async () => {
    const user = userEvent.setup();
    submitExecutionReportMock.mockRejectedValue(
      new ApiError("Signed fill refused by API", "validation", 400),
    );
    await openReport(user);

    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    const submit = screen.getByRole("button", { name: "Submit" });
    const quantity = screen.getByLabelText("Fill quantity");
    const price = screen.getByLabelText("Fill price");
    const lockPrice = screen.getByLabelText("Lock price (optional)");

    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("0");
    expect(submit).toBeEnabled();

    await user.clear(quantity);
    await user.type(quantity, ".");
    expect(submit).toBeDisabled();
    await user.clear(quantity);
    await user.type(quantity, "-2");
    expect(submit).toBeEnabled();

    await user.clear(price);
    await user.type(price, ".");
    expect(submit).toBeDisabled();
    await user.clear(price);
    await user.type(price, "-12");
    expect(submit).toBeEnabled();

    await user.clear(lockPrice);
    await user.type(lockPrice, ".");
    expect(submit).toBeDisabled();
    await user.clear(lockPrice);
    await user.type(lockPrice, "-11");
    expect(submit).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Fee" }));
    await user.type(screen.getByLabelText("Commission amount"), "0");
    await user.type(screen.getByLabelText("Commission currency"), "USD");
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "filled",
        quantity: "-2",
        price: "-12",
        lockPrice: "-11",
        leavesQuantity: "0",
        commission: { amount: "0", currency: "USD" },
      }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Signed fill refused by API",
    );
  });

  it("reflects the server's post-report state, not the requested one", async () => {
    const user = userEvent.setup();
    const order = { ...alphaFourOrder(), status: "partially_filled" as const };
    const serverResolved = {
      ...order,
      status: "committed" as const,
      leavesQuantity: "1",
    };
    const swapToResolved = vi.fn(() => {
      useOrdersMock.mockReturnValue(readyPage<Order>([serverResolved]));
    });
    useOrdersMock.mockReturnValue({
      load: { state: "ready", data: { items: [order], total: 1 }, error: null },
      reload: swapToResolved,
    });
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events: [],
      trades: [],
      approval: null,
    });
    fetchOrderDetailMock.mockResolvedValueOnce({
      order: serverResolved,
      events: [],
      trades: [],
      approval: null,
    });
    renderOrders("/orders");

    const row = screen.getByText(order.id).closest("tr");
    expect(row).not.toBeNull();
    expect(
      within(row as HTMLElement).getByText("Partially filled"),
    ).toBeInTheDocument();

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByRole("button", { name: "Submit execution report" }),
    );
    await user.click(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    );
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() => expect(swapToResolved).toHaveBeenCalled());
    await waitFor(() =>
      expect(
        within(row as HTMLElement).getByText("Committed"),
      ).toBeInTheDocument(),
    );
    expect(
      within(row as HTMLElement).queryByText("Filled"),
    ).not.toBeInTheDocument();
    await waitFor(() => expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2));
    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(
      within(
        screen.getByRole("dialog", { name: `Order ${order.id}` }),
      ).getByText("Committed"),
    ).toBeInTheDocument();
  });

  it("preserves commission and leaves draft after switching to a workflow status", async () => {
    const user = userEvent.setup();
    await openReport(user);

    await user.click(screen.getByRole("button", { name: "Fee" }));
    await user.type(screen.getByLabelText("Commission amount"), "0.50");
    await user.type(screen.getByLabelText("Commission currency"), "USD");
    await selectStatus(user, "Accepted");

    expect(screen.queryByLabelText("Fill quantity")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Fill price")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Commission amount")).toHaveValue("0.50");
    expect(screen.getByLabelText("Commission currency")).toHaveValue("USD");
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("");
    expect(
      screen.getByRole("button", { name: "Calculate leaves quantity" }),
    ).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith("ord-alpha-4", {
        status: "accepted",
        commission: { amount: "0.50", currency: "USD" },
      }),
    );
  });

  it("drops cloned fill fields when switching to a workflow status", async () => {
    const user = userEvent.setup();
    const order = alphaFourOrder();
    const trades: Trade[] = [
      {
        id: "trd-alpha-9",
        order: order.id,
        account: order.account,
        at: "2026-06-24T11:08:00Z",
        source: "panel",
        baseAsset: order.baseAsset,
        quoteAsset: order.quoteAsset,
        side: order.side,
        quantity: "2",
        price: "12",
        lockPrice: "12",
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events: [],
      trades,
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByLabelText("Clone execution report for trade trd-alpha-9"),
    );
    await selectStatus(user, "Accepted");

    expect(screen.queryByLabelText("Fill quantity")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Fill price")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(order.id, {
        status: "accepted",
      }),
    );
  });

  it("keeps a trade row's fill quantity while seeding its leaves calculation", async () => {
    const user = userEvent.setup();
    const order = alphaFourOrder();
    const trades: Trade[] = [
      {
        id: "trd-alpha-9",
        order: order.id,
        account: order.account,
        at: "2026-06-24T11:08:00Z",
        source: "panel",
        baseAsset: order.baseAsset,
        quoteAsset: order.quoteAsset,
        side: order.side,
        quantity: "1",
        price: "12",
        lockPrice: "12",
      },
    ];

    useOrdersMock.mockReturnValue(readyPage<Order>([order]));
    fetchOrderDetailMock.mockResolvedValueOnce({
      order,
      events: [],
      trades,
      approval: null,
    });
    renderOrders("/orders");

    await user.click(screen.getByText(order.id));
    await screen.findByRole("dialog", { name: `Order ${order.id}` });
    await user.click(
      screen.getByLabelText("Clone execution report for trade trd-alpha-9"),
    );

    expect(await screen.findByLabelText("Fill quantity")).toHaveValue("1");
    expect(screen.getByLabelText("Fill price")).toHaveValue("12");
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("");

    const calculate = screen.getByRole("button", {
      name: "Calculate leaves quantity",
    });
    expect(calculate).toBeEnabled();
    await user.click(calculate);
    expect(screen.getByLabelText("Leaves quantity")).toHaveValue("1");

    await user.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(order.id, {
        status: "filled",
        quantity: "1",
        price: "12",
        leavesQuantity: "1",
        lockPrice: "12",
      }),
    );
  });

  it("keeps the parent dialog's modality lock when a nested info dialog closes", async () => {
    const user = userEvent.setup();
    await openReport(user);

    expect(document.body.style.pointerEvents).toBe("none");

    await user.click(
      screen.getByRole("button", { name: "Commission details" }),
    );
    const info = await screen.findByRole("dialog", { name: "Commission" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(info).not.toBeInTheDocument());

    expect(screen.getByLabelText("Target status")).toBeInTheDocument();
    await waitFor(() => expect(document.body.style.pointerEvents).toBe("none"));
  });
});

describe("Orders filter, debounce, sort and pagination", () => {
  it("ignores the legacy externalId trade query parameter", async () => {
    renderOrders("/orders?externalId=legacy-trade");

    await waitFor(() => expect(lastTradeFilters()?.id).toBeUndefined());
  });

  it("applies an identity filter only after Enter", async () => {
    vi.useFakeTimers();
    fetchAccountsMock.mockResolvedValueOnce([{ code: "desk-zeta" }]);
    renderOrders("/orders");

    const accountInput = screen.getByPlaceholderText(/filter by account/i);
    fireEvent.change(accountInput, { target: { value: "desk-zeta" } });

    expect(orderFilterWasRequested((f) => f.account === "desk-zeta")).toBe(
      false,
    );

    act(() => {
      vi.advanceTimersByTime(299);
    });
    expect(orderFilterWasRequested((f) => f.account === "desk-zeta")).toBe(
      false,
    );

    await act(async () => {
      vi.advanceTimersByTime(1);
      await Promise.resolve();
    });
    expect(
      screen.getByRole("option", { name: "desk-zeta" }),
    ).toBeInTheDocument();
    expect(orderFilterWasRequested((f) => f.account === "desk-zeta")).toBe(
      false,
    );

    act(() => {
      fireEvent.keyDown(accountInput, { key: "Enter" });
      vi.runOnlyPendingTimers();
    });
    expect(orderFilterWasRequested((f) => f.account === "desk-zeta")).toBe(
      true,
    );
  });

  it("applies an order account suggestion when it is selected", async () => {
    const user = userEvent.setup();
    answerAccountSuggestions("desk-alpha");
    renderOrders("/orders");

    await user.type(screen.getByPlaceholderText(/filter by account/i), "des");
    await user.click(await screen.findByRole("option", { name: "desk-alpha" }));

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({ account: "desk-alpha" }),
      ),
    );
  });

  it("applies the first order account suggestion on Enter", async () => {
    const user = userEvent.setup();
    answerAccountSuggestions("desk-alpha");
    renderOrders("/orders");

    await user.type(screen.getByPlaceholderText(/filter by account/i), "DES");
    await screen.findByRole("option", { name: "desk-alpha" });
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({ account: "desk-alpha" }),
      ),
    );
  });

  it("applies all edited order identity filters when Enter accepts a suggestion", async () => {
    const user = userEvent.setup();
    answerAssetSuggestions("AAPL");
    renderOrders("/orders");

    await user.type(
      screen.getByPlaceholderText(/filter by account/i),
      "desk-alpha",
    );
    await user.type(screen.getByPlaceholderText("Base"), "AA");
    await screen.findByRole("option", { name: "AAPL" });
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(lastOrderFilters()).toEqual(
        expect.objectContaining({
          account: "desk-alpha",
          baseAsset: "AAPL",
        }),
      ),
    );
  });

  it("applies a trade asset suggestion when it is selected", async () => {
    const user = userEvent.setup();
    answerAssetSuggestions("AAPL");
    renderOrders("/orders?tab=trades");
    await user.click(screen.getByRole("tab", { name: /^trades$/i }));

    await user.type(screen.getByPlaceholderText("Base"), "AA");
    await user.click(await screen.findByRole("option", { name: "AAPL" }));

    await waitFor(() =>
      expect(lastTradeFilters()).toEqual(
        expect.objectContaining({ baseAsset: "AAPL" }),
      ),
    );
  });

  it("resets to the first page when a filter changes", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(
      readyPageWithTotal<Order>([sampleOrder], 120),
    );
    renderOrders("/orders");

    // Page size is 50, total 120 → advance to the second page first.
    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
    await waitFor(() => expect(lastOrderFilters()?.offset).toBe(50));

    // Any filter change must drop back to offset 0.
    const baseInput = screen.getByPlaceholderText("Base");
    fireEvent.change(baseInput, {
      target: { value: "AAPL" },
    });
    fireEvent.keyDown(baseInput, { key: "Enter" });
    await waitFor(() => expect(lastOrderFilters()?.offset).toBe(0));
  });

  it("keeps the active sort across a filter change", async () => {
    useOrdersMock.mockReturnValue(
      readyPageWithTotal<Order>([sampleOrder], 120),
    );
    renderOrders("/orders");

    // Default sort is at/desc; it must survive a filter edit.
    expect(lastOrderFilters()).toMatchObject({ sort: "at", order: "desc" });

    const baseInput = screen.getByPlaceholderText("Base");
    fireEvent.change(baseInput, {
      target: { value: "AAPL" },
    });
    fireEvent.keyDown(baseInput, { key: "Enter" });
    await waitFor(() =>
      expect(lastOrderFilters()).toMatchObject({ sort: "at", order: "desc" }),
    );
  });

  it("opens the detail dialog on an exact-lookup hit", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.type(screen.getByPlaceholderText(/^exact id$/i), "ord-alpha-1");
    await user.click(screen.getByRole("button", { name: /^open$/i }));

    expect(
      await screen.findByRole("dialog", { name: "Order ord-alpha-1" }),
    ).toBeInTheDocument();
    expect(fetchOrderDetailMock).toHaveBeenCalledWith("ord-alpha-1");
  });

  it("shows the not-found dialog on an exact-lookup miss", async () => {
    const user = userEvent.setup();
    fetchOrderDetailMock.mockRejectedValueOnce(new Error("not found"));
    renderOrders("/orders");

    await user.type(
      screen.getByPlaceholderText(/^exact id$/i),
      "ord-missing-9",
    );
    await user.click(screen.getByRole("button", { name: /^open$/i }));

    expect(
      await screen.findByText(/no order with id ord-missing-9/i),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("dialog", { name: "Order ord-missing-9" }),
    ).not.toBeInTheDocument();
  });

  it("reads the server total to drive pagination", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(
      readyPageWithTotal<Order>([sampleOrder], 120),
    );
    renderOrders("/orders");

    // 120 rows at a page size of 50 → three known pages.
    expect(screen.getAllByText("Page 1 of 3").length).toBeGreaterThan(0);

    const next = screen.getAllByRole("button", { name: "Next" })[0];
    expect(next).toBeEnabled();
    await user.click(next);

    await waitFor(() => expect(lastOrderFilters()?.offset).toBe(50));
  });
});

describe("Orders venue list integration", () => {
  const connectionLabel = "Alpaca · Paper · Primary Alpaca";

  for (const tab of ["orders", "trades"] as const) {
    const filters = () =>
      tab === "orders" ? lastOrderFilters() : lastTradeFilters();
    const entry = (venue = "") =>
      `/orders?tab=${tab}${venue ? `&venue=${encodeURIComponent(venue)}` : ""}`;
    const seedRows = () => {
      useOrdersMock.mockReturnValue(
        readyPage([
          { ...sampleOrder, venueConnection: "alpaca-paper" },
          { ...sampleOrder, id: "unlinked-order" },
          {
            ...sampleOrder,
            id: "unknown-order",
            venueConnection: "new-connection",
          },
        ]),
      );
      useTradesMock.mockReturnValue(
        readyPage([
          { ...sampleTrade, venueConnection: "alpaca-paper" },
          { ...sampleTrade, id: "unlinked-trade" },
          {
            ...sampleTrade,
            id: "unknown-trade",
            venueConnection: "new-connection",
          },
        ]),
      );
    };

    it(`${tab}: shows linked, unlinked and unknown connection cells after Source`, () => {
      seedRows();
      renderOrders(entry());
      const table = screen.getByRole("table");
      const headers = within(table).getAllByRole("columnheader");
      const sourceIndex = headers.findIndex((header) =>
        header.textContent?.includes("Source"),
      );
      expect(headers[sourceIndex + 1]).toHaveTextContent("Venue");
      const rows = within(table).getAllByRole("row").slice(1);
      expect(
        within(rows[0]).getAllByRole("cell")[sourceIndex + 1],
      ).toHaveTextContent(connectionLabel);
      expect(within(rows[0]).getAllByRole("cell")[sourceIndex + 1]).toHaveClass(
        "whitespace-nowrap",
      );
      expect(
        within(rows[1]).getAllByRole("cell")[sourceIndex + 1].textContent,
      ).toBe(i18n.t("common:value.none"));
      expect(
        within(rows[2]).getAllByRole("cell")[sourceIndex + 1],
      ).toHaveTextContent("new-connection");
      expect(filters()).not.toHaveProperty("venue");
    });

    for (const [option, value] of [
      ["Any venue", VENUE_FILTER_ANY],
      ["Not through a venue", VENUE_FILTER_NONE],
      [connectionLabel, venueConnectionFilterValue("alpaca-paper")],
    ]) {
      it(`${tab}: applies and clears ${option} through the advanced draft`, async () => {
        const user = userEvent.setup();
        useOrdersMock.mockReturnValue(readyPageWithTotal([sampleOrder], 100));
        useTradesMock.mockReturnValue(readyPageWithTotal([sampleTrade], 100));
        renderOrders(entry());
        await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
        expect(filters()?.offset).toBeGreaterThan(0);
        await user.click(screen.getByRole("button", { name: "More filters" }));
        const dialog = screen.getByRole("dialog");
        expect(
          within(dialog).getByRole("group", { name: "Venue" }),
        ).toHaveStyle({
          width: "320px",
        });
        await user.click(within(dialog).getByRole("button", { name: option }));
        expect(filters()).not.toHaveProperty("venue");
        await user.click(
          within(dialog).getByRole("button", { name: "Apply advanced filter" }),
        );
        expect(filters()).toMatchObject({ venue: value, offset: 0 });
        expect(screen.getByText(`Venue: ${option}`)).toBeInTheDocument();
        expect(
          screen.getByRole("button", { name: "More filters 1" }),
        ).toBeInTheDocument();
        expect(
          screen.getByRole("button", { name: "Remove all advanced filters" }),
        ).toBeInTheDocument();
        await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
        expect(filters()?.offset).toBeGreaterThan(0);
        await user.click(
          screen.getAllByRole("button", {
            name: "Remove advanced filter",
          })[0],
        );
        expect(filters()).not.toHaveProperty("venue");
        expect(filters()?.offset).toBe(0);
        expect(screen.queryByText(`Venue: ${option}`)).not.toBeInTheDocument();
      });
    }

    it(`${tab}: normalizes venue=all out of requests, chips, count and share link`, () => {
      renderOrders(entry("all"));
      expect(filters()).not.toHaveProperty("venue");
      expect(screen.queryByText(/^Venue:/)).not.toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "More filters" }),
      ).toBeInTheDocument();
      const share = screen.getByRole("link", {
        name: /Copy a link to the current filter set/i,
      });
      expect(
        new URL(
          share.getAttribute("href")!,
          window.location.origin,
        ).searchParams.has("venue"),
      ).toBe(false);
    });

    for (const action of tab === "orders"
      ? (["all"] as const)
      : (["all", "reset"] as const)) {
      it(`${tab}: clears an applied venue with dialog ${action}`, async () => {
        const user = userEvent.setup();
        const value = venueConnectionFilterValue("alpaca-paper");
        renderOrders(entry(value));
        expect(filters()?.venue).toBe(value);
        await user.click(
          screen.getByRole("button", { name: "More filters 1" }),
        );
        const dialog = screen.getByRole("dialog");
        await user.click(
          action === "all"
            ? within(
                within(dialog).getByRole("group", { name: "Venue" }),
              ).getByRole("button", { name: "All" })
            : within(dialog).getByRole("button", {
                name: "Remove advanced filter",
              }),
        );
        expect(
          within(dialog).getByLabelText("Applied venue draft").textContent,
        ).toBe("");
        expect(filters()?.venue).toBe(value);
        const apply = within(dialog).getByRole("button", {
          name: "Apply advanced filter",
        });
        expect(apply).toBeEnabled();
        await user.click(apply);
        expect(filters()).not.toHaveProperty("venue");
        expect(screen.queryByText(/^Venue:/)).not.toBeInTheDocument();
      });
    }

    if (tab === "orders") {
      it("orders: dialog reset clears the venue draft but cannot be applied while the status draft is empty", async () => {
        const user = userEvent.setup();
        const value = venueConnectionFilterValue("alpaca-paper");
        renderOrders(entry(value));
        expect(filters()?.venue).toBe(value);
        await user.click(
          screen.getByRole("button", { name: "More filters 1" }),
        );
        const dialog = screen.getByRole("dialog");
        await user.click(
          within(dialog).getByRole("button", {
            name: "Remove advanced filter",
          }),
        );
        expect(
          within(dialog).getByLabelText("Applied venue draft").textContent,
        ).toBe("");
        expect(filters()?.venue).toBe(value);
        const apply = within(dialog).getByRole("button", {
          name: "Apply advanced filter",
        });
        expect(apply).toBeDisabled();
        await user.click(apply);
        expect(filters()?.venue).toBe(value);
      });
    }

    it(`${tab}: seeds venue from URL and includes it in the share link`, async () => {
      const user = userEvent.setup();
      const value = venueConnectionFilterValue("alpaca-paper");
      renderOrders(entry(value));
      expect(filters()?.venue).toBe(value);
      expect(screen.getByText(`Venue: ${connectionLabel}`)).toBeInTheDocument();
      const share = screen.getByRole("link", {
        name: /Copy a link to the current filter set/i,
      });
      expect(
        new URL(
          share.getAttribute("href")!,
          window.location.origin,
        ).searchParams.get("venue"),
      ).toBe(value);
      await user.click(screen.getByRole("button", { name: "More filters 1" }));
      expect(
        within(screen.getByRole("dialog")).getByLabelText(
          "Applied venue draft",
        ),
      ).toHaveTextContent(value);
    });

    it(`${tab}: hides column and field without connections but preserves the URL filter and chip`, async () => {
      const user = userEvent.setup();
      if (defaultTradingResult.load.state !== "ready")
        throw new Error("Expected ready fixture");
      useTradingMock.mockReturnValue(
        readyEmpty({ ...defaultTradingResult.load.data, connections: [] }),
      );
      seedRows();
      renderOrders(entry(venueConnectionFilterValue("missing-connection")));
      expect(
        screen.queryByRole("columnheader", { name: "Venue" }),
      ).not.toBeInTheDocument();
      expect(filters()?.venue).toBe(
        venueConnectionFilterValue("missing-connection"),
      );
      expect(screen.getByText("Venue: missing-connection")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "More filters 1" }));
      expect(
        within(screen.getByRole("dialog")).queryByRole("group", {
          name: "Venue",
        }),
      ).not.toBeInTheDocument();
      await user.keyboard("{Escape}");
      await user.click(
        screen.getAllByRole("button", { name: "Remove advanced filter" })[0],
      );
      expect(filters()).not.toHaveProperty("venue");
    });

    it(`${tab}: reports a trading load error and hides the column and field`, async () => {
      const user = userEvent.setup();
      useTradingMock.mockReturnValue({
        load: { state: "error", data: null, error: "Trading unavailable" },
        reload: vi.fn(),
      });
      seedRows();
      renderOrders(entry());
      expect(
        screen.getByText(
          "Trading connections could not be loaded: Trading unavailable",
        ),
      ).toBeInTheDocument();
      expect(
        screen.queryByRole("columnheader", { name: "Venue" }),
      ).not.toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "More filters" }));
      expect(
        within(screen.getByRole("dialog")).queryByRole("group", {
          name: "Venue",
        }),
      ).not.toBeInTheDocument();
    });

    it(`${tab}: hides the column while trading loads`, () => {
      useTradingMock.mockReturnValue({
        load: { state: "loading", data: null, error: null },
        reload: vi.fn(),
      });
      seedRows();
      renderOrders(entry());
      expect(
        screen.queryByRole("columnheader", { name: "Venue" }),
      ).not.toBeInTheDocument();
    });

    it(`${tab}: labels an unknown provider explicitly and includes disabled connections`, () => {
      if (defaultTradingResult.load.state !== "ready")
        throw new Error("Expected ready fixture");
      const snapshot = defaultTradingResult.load.data;
      useTradingMock.mockReturnValue(
        readyEmpty({
          ...snapshot,
          connections: snapshot.connections.map((connection) => ({
            ...connection,
            provider: "unknown-provider",
            enabled: false,
          })),
        }),
      );
      seedRows();
      renderOrders(entry(venueConnectionFilterValue("alpaca-paper")));
      const label = "Unknown venue unknown-provider · Paper · Primary Alpaca";
      expect(screen.getByRole("table")).toHaveTextContent(label);
      expect(screen.getByText(`Venue: ${label}`)).toBeInTheDocument();
    });
  }
});

describe("Orders verify envelope toolbar", () => {
  it("opens the standalone verify-envelope panel from the toolbar", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");

    await user.click(screen.getByRole("button", { name: "Verify envelope" }));

    // The panel opens in verify mode with only the verify tab and its paste box.
    expect(
      await screen.findByPlaceholderText("Paste a base64url envelope…"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("tab", { name: "Reproduction" }),
    ).not.toBeInTheDocument();
  });
});

describe("Orders venue sending", () => {
  it.each(["market", "limit"] as const)(
    "OpenAlgo %s requires a product and sends only that route field",
    async (kind) => {
      const user = userEvent.setup();
      fetchTradingDestinationsMock.mockResolvedValue([
        {
          ...binanceDestination,
          provider: "openalgo",
          connection: "openalgo-paper",
          label: "OpenAlgo paper",
        },
      ]);
      sendPaperOrderMock.mockRejectedValue(
        new ApiError("Request inspected", "upstream", 502),
      );
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFields(user, dialog);
      await enablePaperSending(user, dialog);
      if (kind === "limit")
        await user.type(
          within(dialog).getByLabelText("Limit price (optional)"),
          "42.5",
        );
      const select = await within(dialog).findByRole("combobox", {
        name: "Product",
      });
      expect(select).toHaveTextContent("Choose product");
      expect(select).toBeRequired();
      expect(
        within(dialog).queryByRole("combobox", { name: "Time in force" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).getByRole("link", { name: "About products" }),
      ).toHaveAttribute(
        "href",
        "https://docs.openalgo.in/api-documentation/v1/orders-api/placeorder",
      );
      const submit = within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      });
      expect(submit).toBeDisabled();
      await user.click(submit);
      expect(sendPaperOrderMock).not.toHaveBeenCalled();
      await chooseDialogOption(user, select, "CNC - delivery", (options) => {
        expect(options.map((option) => option.textContent)).toEqual([
          "CNC - delivery",
          "MIS - intraday",
        ]);
      });
      expect(submit).toBeEnabled();
      await user.click(submit);
      await waitFor(() =>
        expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
          {
            account: "desk-alpha",
            baseAsset: "AAPL",
            quoteAsset: "USD",
            side: "buy",
            amountKind: "quantity",
            amountValue: "10",
            ...(kind === "limit" ? { price: "42.5" } : {}),
            destination: {
              connection: "openalgo-paper",
              venueAccount: "",
              route: { product: "CNC" },
            },
          },
          expect.any(AbortSignal),
        ),
      );
    },
  );

  it.each(["row", "detail", "event"])(
    "clones the target and its mode from the %s despite different saved preferences",
    async (source) => {
      const user = userEvent.setup();
      const order = {
        ...sampleOrder,
        venueConnection: alpacaDestination.connection,
      };
      useOrdersMock.mockReturnValue(readyPage([order]));
      fetchOrderDetailMock.mockResolvedValue({
        order,
        events: [
          {
            id: "submitted",
            order: order.id,
            at: order.at,
            type: "submitted",
            source: "panel",
          },
        ],
        trades: [],
        venueOrder: linkedVenueOrder,
      });
      fetchTradingDestinationsMock.mockResolvedValue([
        { ...alpacaDestination, connection: "other", label: "Other Alpaca" },
        alpacaDestination,
      ]);
      setStoredPreference("pit-officer-orders-submit-tab", "hold");
      setStoredPreference("pit-officer-orders-venue-mode", "live");
      renderOrders("/orders");
      const cloneName = `Clone order ${order.id}`;
      if (source === "row") {
        await user.click(
          await screen.findByRole("button", { name: cloneName }),
        );
      } else {
        await user.click(await screen.findByText(order.id));
        const detail = await screen.findByRole("dialog", {
          name: `Order ${order.id}`,
        });
        const buttons = within(detail).getAllByRole("button", {
          name: cloneName,
        });
        await user.click(
          source === "event" ? buttons[0] : buttons[buttons.length - 1],
        );
      }
      const dialog = await screen.findByRole("dialog", { name: "Add order" });
      await waitFor(() =>
        expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
          "desk-alpha",
          "paper",
          expect.any(AbortSignal),
        ),
      );
      expect(
        within(dialog).getByRole("tab", { name: "Send to venue" }),
      ).toHaveAttribute("aria-selected", "true");
      expect(
        await within(dialog).findByRole("combobox", { name: "Target" }),
      ).toHaveTextContent("Primary Alpaca");
      expect(
        within(dialog).getByRole("button", { name: "Paper" }),
      ).toHaveAttribute("aria-pressed", "true");
    },
  );

  it("does not replace a missing cloned target with the only available alternative", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(
      readyPage([
        { ...sampleOrder, venueConnection: alpacaDestination.connection },
      ]),
    );
    fetchTradingDestinationsMock.mockResolvedValue([
      { ...alpacaDestination, connection: "other", label: "Other Alpaca" },
    ]);
    renderOrders("/orders");
    await user.click(
      await screen.findByRole("button", {
        name: `Clone order ${sampleOrder.id}`,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });
    const target = await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    expect(target).toHaveTextContent("Choose a target");
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeDisabled();
    expect(sendPaperOrderMock).not.toHaveBeenCalled();
  });

  it.each(["", "42.5", "-42.5"])(
    "sends Execution orders with limit price %j and no venue parameters",
    async (price) => {
      const user = userEvent.setup();
      fetchTradingDestinationsMock.mockResolvedValue([
        {
          ...alpacaDestination,
          provider: "execution",
          connection: "execution-paper",
          label: "Execution",
        },
      ]);
      sendPaperOrderMock.mockRejectedValue(
        new ApiError("Request inspected", "upstream", 502),
      );
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFields(user, dialog);
      await enablePaperSending(user, dialog);
      if (price.startsWith("-")) {
        await user.clear(within(dialog).getByLabelText("Amount"));
        await user.type(within(dialog).getByLabelText("Amount"), "-100");
      }
      if (price)
        await user.type(
          within(dialog).getByLabelText("Limit price (optional)"),
          price,
        );
      expect(
        within(dialog).getByRole("link", { name: "OpenAPI" }),
      ).toHaveAttribute("href", "/docs");
      expect(
        within(dialog).getByRole("link", { name: "Details" }),
      ).toHaveAttribute(
        "href",
        "https://officer.openpit.dev/how-it-works/pre-trade-checks/?officer#who-sends",
      );
      expect(
        within(dialog).getByText(
          /An approved order goes to the selected trading connection, and its funds are held\./,
        ),
      ).toBeVisible();
      expect(
        within(dialog).queryByRole("combobox", { name: "Time in force" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).queryByText(/Sending to execution is not supported/),
      ).not.toBeInTheDocument();
      const submit = within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      });
      await waitFor(() => expect(submit).toBeEnabled());
      await user.click(submit);
      await waitFor(() =>
        expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
          expect.objectContaining({
            amountValue: price.startsWith("-") ? "-100" : "10",
            destination: {
              connection: "execution-paper",
              venueAccount: alpacaDestination.venueAccount,
              route: {},
            },
          }),
          expect.any(AbortSignal),
        ),
      );
    },
  );

  const coinbaseDestination: TradingDestination = {
    ...binanceDestination,
    connection: "coinbase-live",
    label: "Coinbase live",
    provider: "coinbase",
    mode: "live",
  };

  describe.each([
    {
      venue: "Binance",
      destination: binanceDestination,
      modeButton: "Paper",
      submitLabel: "Submit PAPER order",
      sendMock: sendPaperOrderMock,
      otherSendMock: sendLiveOrderMock,
      docsUrl:
        "https://developers.binance.com/docs/binance-spot-api-docs/enums",
    },
    {
      venue: "Bybit",
      destination: bybitDestination,
      modeButton: "Paper",
      submitLabel: "Submit PAPER order",
      sendMock: sendPaperOrderMock,
      otherSendMock: sendLiveOrderMock,
      docsUrl: "https://bybit-exchange.github.io/docs/v5/enum#timeinforce",
    },
    {
      venue: "OKX",
      destination: {
        ...binanceDestination,
        connection: "okx-paper",
        label: "OKX demo",
        provider: "okx",
      },
      modeButton: "Paper",
      submitLabel: "Submit PAPER order",
      sendMock: sendPaperOrderMock,
      otherSendMock: sendLiveOrderMock,
      docsUrl:
        "https://www.okx.com/docs-v5/en/#order-book-trading-trade-post-place-order",
    },
    {
      venue: "Coinbase",
      destination: coinbaseDestination,
      modeButton: "Live",
      submitLabel: "Submit LIVE order",
      sendMock: sendLiveOrderMock,
      otherSendMock: sendPaperOrderMock,
      docsUrl:
        "https://docs.cdp.coinbase.com/coinbase-app/advanced-trade-apis/guides/orders",
    },
  ])(
    "$venue",
    ({
      destination,
      modeButton,
      submitLabel,
      sendMock,
      otherSendMock,
      docsUrl,
    }) => {
      it.each([
        ["GTC", "GTC - Good till cancelled"],
        ["IOC", "IOC - Immediate or cancel"],
        ["FOK", "FOK - Fill or kill"],
      ])(
        "limit offers exactly its three TIFs and sends %s",
        async (value, label) => {
          const user = userEvent.setup();
          fetchTradingDestinationsMock.mockResolvedValue([destination]);
          sendMock.mockRejectedValue(
            new ApiError("Request inspected", "upstream", 502),
          );
          renderOrders("/orders");
          const dialog = await openDialog(user);
          await fillOrderFields(user, dialog);
          await user.click(
            within(dialog).getByRole("tab", { name: "Send to venue" }),
          );
          await user.click(
            within(dialog).getByRole("button", { name: modeButton }),
          );
          await user.type(
            within(dialog).getByLabelText("Limit price (optional)"),
            "42.5",
          );

          const select = await within(dialog).findByRole("combobox", {
            name: "Time in force",
          });
          expect(select).toHaveTextContent("Choose time in force");
          expect(select).toBeRequired();
          const submit = within(dialog).getByRole("button", {
            name: submitLabel,
          });
          expect(submit).toBeDisabled();
          await user.click(submit);
          expect(sendMock).not.toHaveBeenCalled();
          expect(
            within(dialog).getByRole("link", { name: "About time in force" }),
          ).toHaveAttribute("href", docsUrl);

          await chooseDialogOption(user, select, label, (options) => {
            expect(options.map((option) => option.textContent)).toEqual([
              "GTC - Good till cancelled",
              "IOC - Immediate or cancel",
              "FOK - Fill or kill",
            ]);
          });
          expect(submit).toBeEnabled();
          await user.click(submit);
          await waitFor(() =>
            expect(sendMock).toHaveBeenCalledExactlyOnceWith(
              {
                account: "desk-alpha",
                baseAsset: "AAPL",
                quoteAsset: "USD",
                side: "buy",
                amountKind: "quantity",
                amountValue: "10",
                price: "42.5",
                destination: {
                  connection: destination.connection,
                  venueAccount: "",
                  route: { timeInForce: value },
                },
              },
              expect.any(AbortSignal),
            ),
          );
          expect(otherSendMock).not.toHaveBeenCalled();
        },
      );

      it("market hides TIF and sends an empty route", async () => {
        const user = userEvent.setup();
        fetchTradingDestinationsMock.mockResolvedValue([destination]);
        sendMock.mockRejectedValue(
          new ApiError("Request inspected", "upstream", 502),
        );
        renderOrders("/orders");
        const dialog = await openDialog(user);
        await fillOrderFields(user, dialog);
        await user.click(
          within(dialog).getByRole("tab", { name: "Send to venue" }),
        );
        await user.click(
          within(dialog).getByRole("button", { name: modeButton }),
        );
        await within(dialog).findByRole("combobox", { name: "Target" });

        expect(
          within(dialog).queryByRole("combobox", { name: "Time in force" }),
        ).not.toBeInTheDocument();
        const submit = within(dialog).getByRole("button", {
          name: submitLabel,
        });
        expect(submit).toBeEnabled();
        await user.click(submit);
        await waitFor(() =>
          expect(sendMock).toHaveBeenCalledExactlyOnceWith(
            {
              account: "desk-alpha",
              baseAsset: "AAPL",
              quoteAsset: "USD",
              side: "buy",
              amountKind: "quantity",
              amountValue: "10",
              destination: {
                connection: destination.connection,
                venueAccount: "",
                route: {},
              },
            },
            expect.any(AbortSignal),
          ),
        );
        expect(otherSendMock).not.toHaveBeenCalled();
      });
    },
  );

  it("drops a chosen Binance limit TIF when the price is cleared", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([binanceDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    const price = within(dialog).getByLabelText("Limit price (optional)");
    await user.type(price, "42.5");
    await chooseTimeInForce(user, dialog, "GTC - Good till cancelled");
    await user.clear(price);

    expect(
      within(dialog).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() =>
      expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          destination: {
            connection: "binance-paper",
            venueAccount: "",
            route: {},
          },
        }),
        expect.any(AbortSignal),
      ),
    );
    expect(sendPaperOrderMock.mock.calls[0][0]).not.toHaveProperty("price");
  });

  it("requires a TIF when a Binance market order becomes a limit order", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([binanceDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await within(dialog).findByRole("combobox", { name: "Target" });
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(submit).toBeEnabled();
    await user.type(
      within(dialog).getByLabelText("Limit price (optional)"),
      "42.5",
    );
    expect(submit).toBeDisabled();
    await chooseTimeInForce(user, dialog, "IOC - Immediate or cancel");
    expect(submit).toBeEnabled();
  });

  const etoroDestination: TradingDestination = {
    ...binanceDestination,
    connection: "etoro-demo",
    label: "eToro demo",
    provider: "etoro",
  };

  it("eToro market hides TIF and sends an empty route", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([etoroDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await within(dialog).findByRole("combobox", { name: "Target" });

    expect(
      within(dialog).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() =>
      expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          destination: {
            connection: "etoro-demo",
            venueAccount: "",
            route: {},
          },
        }),
        expect.any(AbortSignal),
      ),
    );
  });

  it("eToro limit offers only IOC and sends it", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([etoroDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await user.type(
      within(dialog).getByLabelText("Limit price (optional)"),
      "42.5",
    );
    const select = await within(dialog).findByRole("combobox", {
      name: "Time in force",
    });
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(submit).toBeDisabled();
    await chooseDialogOption(
      user,
      select,
      "IOC - Immediate or cancel",
      (options) => {
        expect(options.map((option) => option.textContent)).toEqual([
          "IOC - Immediate or cancel",
        ]);
      },
    );
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() =>
      expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          price: "42.5",
          destination: {
            connection: "etoro-demo",
            venueAccount: "",
            route: { timeInForce: "ioc" },
          },
        }),
        expect.any(AbortSignal),
      ),
    );
  });

  it("keeps an unsupported provider disabled", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      { ...alpacaDestination, provider: "unsupported-venue" },
    ]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    expect(
      await within(dialog).findByText(
        "Sending to unsupported-venue is not supported by this panel.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(submit).toBeDisabled();
    await user.click(submit);
    expect(sendPaperOrderMock).not.toHaveBeenCalled();
  });

  const ibDestination: TradingDestination = {
    ...alpacaDestination,
    connection: "ib-paper",
    label: "IB paper",
    provider: "ib",
    venueAccount: "DU123",
  };

  it("shows unsupported-provider text for a constructor destination", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      { ...alpacaDestination, provider: "constructor" },
    ]);
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await enablePaperSending(user, dialog);
    await fillOrderFields(user, dialog);
    expect(
      await within(dialog).findByText(
        i18n.t("orders:addOrder.dialog.venue.unsupportedProvider", {
          provider: "constructor",
        }),
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeDisabled();
    expect(sendPaperOrderMock).not.toHaveBeenCalled();
  });

  it("offers exactly day, gtc and ioc for IB and requires one before sending", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([ibDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await enablePaperSending(user, dialog);
    await fillOrderFields(user, dialog);
    const tif = await within(dialog).findByRole("combobox", {
      name: "Time in force",
    });
    expect(tif).toBeRequired();
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(submit).toBeDisabled();
    await chooseDialogOption(
      user,
      tif,
      "IOC - Immediate or cancel",
      (options) => {
        expect(options.map((option) => option.textContent)).toEqual([
          "DAY - Day",
          "GTC - Good till cancelled",
          "IOC - Immediate or cancel",
        ]);
      },
    );
    expect(submit).toBeEnabled();
    await user.click(submit);
    expect(sendPaperOrderMock).toHaveBeenCalledWith(
      expect.objectContaining({
        destination: {
          connection: "ib-paper",
          venueAccount: "DU123",
          route: { timeInForce: "ioc" },
        },
      }),
      expect.any(AbortSignal),
    );
  });

  it("clears Alpaca opg when switching to IB", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      alpacaDestination,
      ibDestination,
    ]);
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await enablePaperSending(user, dialog);
    await fillOrderFields(user, dialog);
    const target = await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    await chooseDialogOption(user, target, /Primary Alpaca/);
    await chooseTimeInForce(user, dialog, /^OPG/);
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeEnabled();
    await chooseDialogOption(user, target, /IB paper/);
    expect(
      within(dialog).getByRole("combobox", { name: "Time in force" }),
    ).toHaveTextContent("Choose time in force");
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeDisabled();
    await chooseTimeInForce(user, dialog, "DAY - Day");
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeEnabled();
    await user.click(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    );
    expect(sendPaperOrderMock).toHaveBeenCalledWith(
      expect.objectContaining({
        destination: {
          connection: "ib-paper",
          venueAccount: "DU123",
          route: { timeInForce: "day" },
        },
      }),
      expect.any(AbortSignal),
    );
  });

  it("shows the own venue fields and mode-specific submit button", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );
    const content = within(dialog).getByRole("tabpanel", {
      name: "Send to venue",
    });
    expect(
      within(content).getByRole("group", { name: "Mode" }),
    ).toBeInTheDocument();
    expect(
      within(content).getByRole("button", { name: "Volume (quote)" }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: "Submit order" }),
    ).toBeDisabled();
    await fillOrderFields(user, dialog);
    await user.click(within(content).getByRole("button", { name: "Paper" }));
    expect(
      await within(content).findByRole("combobox", { name: "Target" }),
    ).toHaveTextContent(/Primary Alpaca.*Alpaca.*PA-1/);
    expect(
      within(content).getByText(
        "This connection accepts orders by quantity only.",
      ),
    ).toBeInTheDocument();
    expect(
      within(content).getByRole("combobox", { name: "Time in force" }),
    ).toHaveTextContent("Choose time in force");
    await chooseTimeInForce(user, dialog, "DAY - Day");
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeEnabled();
    expect(
      await within(content).findByText("Preview: would pass"),
    ).toBeInTheDocument();
    await user.click(within(content).getByRole("button", { name: "Live" }));
    const live = within(dialog).getByRole("button", {
      name: "Submit LIVE order",
    });
    expect(live).toHaveClass("bg-[var(--danger)]");
    expect(live).toBeDisabled();
    await chooseTimeInForce(user, dialog, "DAY - Day");
    expect(live).toBeEnabled();
  });

  it("sends a live order through the live API from the danger button", async () => {
    const user = userEvent.setup();
    const liveDestination: TradingDestination = {
      ...alpacaDestination,
      connection: "alpaca-live",
      label: "Live Alpaca",
      mode: "live",
      venueAccount: "LA-1",
    };
    fetchTradingDestinationsMock.mockImplementation(
      async (_account: string, mode: string) =>
        mode === "live" ? [liveDestination] : [alpacaDestination],
    );
    sendLiveOrderMock.mockResolvedValue({
      signedApproval: "live-envelope",
      keyId: "key-1",
      id: sampleOrder.id,
      verdict: "accept",
      reasons: [],
      venueSend: { status: "acknowledged", venueOrder: linkedVenueOrder },
    });
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Live" }));
    expect(
      await within(dialog).findByRole("combobox", { name: "Target" }),
    ).toHaveTextContent(/Live Alpaca.*Alpaca.*LA-1/);
    await chooseTimeInForce(user, dialog, "DAY - Day");
    const submit = within(dialog).getByRole("button", {
      name: "Submit LIVE order",
    });
    expect(submit).toHaveClass("bg-[var(--danger)]");
    await user.click(submit);

    expect(sendLiveOrderMock).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        destination: {
          connection: "alpaca-live",
          venueAccount: "LA-1",
          route: { timeInForce: "day" },
        },
      }),
      expect.any(AbortSignal),
    );
    expect(sendPaperOrderMock).not.toHaveBeenCalled();
    expect(
      await screen.findByText("Sent to Alpaca · live. Venue order venue-123."),
    ).toHaveClass("border-[var(--ok)]");
  });

  it("submits quote volume to the selected paper Execution connection", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([executionDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    expect(
      await within(dialog).findByRole("combobox", { name: "Target" }),
    ).toHaveTextContent(executionDestination.label);
    await user.click(
      within(dialog).getByRole("button", { name: "Volume (quote)" }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    );
    expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ amountKind: "volume" }),
      expect.any(AbortSignal),
    );
  });

  it("sends base quantity to a venue when no amount kind was chosen", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([executionDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await enablePaperSending(user, dialog);
    expect(
      within(dialog).getByRole("button", { name: "Quantity (base)" }),
    ).toHaveAttribute("aria-pressed", "true");
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.click(within(dialog).getByRole("button", { name: "Buy" }));
    await user.type(within(dialog).getByLabelText("Amount"), "10");
    await within(dialog).findByRole("combobox", { name: "Target" });
    await user.click(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    );
    expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ amountKind: "quantity", amountValue: "10" }),
      expect.any(AbortSignal),
    );
  });

  it("holds a quote amount back while the target takes quantity only", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      executionDestination,
      {
        ...executionDestination,
        connection: "plain",
        label: "Quantity desk",
        volumeOrders: false,
      },
    ]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    const target = await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    const quantity = within(dialog).getByRole("button", {
      name: "Quantity (base)",
    });
    const volume = within(dialog).getByRole("button", {
      name: "Volume (quote)",
    });
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    const noTarget = "Choose a target that accepts orders by volume.";
    const quantityOnly = "This connection accepts orders by quantity only.";
    expect(volume).toBeDisabled();
    expect(within(dialog).getByText(noTarget)).toBeInTheDocument();

    await chooseDialogOption(user, target, /Execution/);
    expect(volume).toBeEnabled();
    expect(within(dialog).queryByText(noTarget)).not.toBeInTheDocument();
    expect(within(dialog).queryByText(quantityOnly)).not.toBeInTheDocument();
    await user.click(volume);
    expect(submit).toBeEnabled();

    await chooseDialogOption(user, target, /Quantity desk/);
    expect(volume).toBeDisabled();
    expect(volume).toHaveAttribute("aria-pressed", "false");
    expect(quantity).toHaveAttribute("aria-pressed", "false");
    expect(within(dialog).getByText(quantityOnly)).toBeInTheDocument();
    expect(submit).toBeDisabled();

    await chooseDialogOption(user, target, /Execution/);
    expect(volume).toHaveAttribute("aria-pressed", "true");
    await user.click(submit);
    expect(sendPaperOrderMock).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ amountKind: "volume", amountValue: "10" }),
      expect.any(AbortSignal),
    );
  });

  it("never turns a cloned quote amount into base quantity", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(
      readyPage([
        {
          ...sampleOrder,
          amountKind: "volume",
          amountValue: "1000",
          venueConnection: executionDestination.connection,
        },
      ]),
    );
    fetchTradingDestinationsMock.mockResolvedValue([
      { ...executionDestination, volumeOrders: false },
    ]);
    renderOrders("/orders");
    await user.click(
      await screen.findByRole("button", {
        name: `Clone order ${sampleOrder.id}`,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });
    expect(
      await within(dialog).findByRole("combobox", { name: "Target" }),
    ).toHaveTextContent(executionDestination.label);
    const quantity = within(dialog).getByRole("button", {
      name: "Quantity (base)",
    });
    const submit = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(within(dialog).getByLabelText("Amount")).toHaveValue("1000");
    expect(quantity).toHaveAttribute("aria-pressed", "false");
    expect(submit).toBeDisabled();
  });

  it("sends a live Execution order with an empty route", async () => {
    const user = userEvent.setup();
    const destination: TradingDestination = {
      ...alpacaDestination,
      provider: "execution",
      connection: "execution-live",
      label: "Execution desk",
      mode: "live",
      venueAccount: "",
    };
    fetchTradingDestinationsMock.mockResolvedValue([destination]);
    sendLiveOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Live" }));
    expect(
      await within(dialog).findByRole("combobox", { name: "Target" }),
    ).toHaveTextContent(destination.label);
    const submit = within(dialog).getByRole("button", {
      name: "Submit LIVE order",
    });
    expect(submit).toBeEnabled();
    await user.click(submit);
    expect(sendLiveOrderMock).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        destination: {
          connection: destination.connection,
          venueAccount: "",
          route: {},
        },
      }),
      expect.any(AbortSignal),
    );
  });

  it("keeps the existing submit request unchanged while sending is off", async () => {
    const user = userEvent.setup();
    submitOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "validation", 400),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await user.click(
      within(dialog).getByRole("tab", { name: /Submit and wait/ }),
    );

    await user.click(within(dialog).getByRole("button", { name: "Add order" }));

    await waitFor(() =>
      expect(submitOrderMock).toHaveBeenCalledWith(
        {
          account: "desk-alpha",
          baseAsset: "AAPL",
          quoteAsset: "USD",
          side: "buy",
          amountKind: "quantity",
          amountValue: "10",
          mode: "hold",
        },
        "reject",
        expect.any(AbortSignal),
      ),
    );
    expect(
      await within(dialog).findByText("Request inspected"),
    ).toBeInTheDocument();
    expect(sendPaperOrderMock).not.toHaveBeenCalled();
  });

  it("starts with no venue mode when no preference is stored", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );

    expect(
      within(dialog).getByRole("button", { name: "Paper" }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(
      within(dialog).getByRole("button", { name: "Live" }),
    ).toHaveAttribute("aria-pressed", "false");
  });

  it("persists the venue tab and mode across close, reopen, and a successful send", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    let dialog = await openDialog(user, false);

    await enablePaperSending(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    dialog = await openDialog(user, false);

    expect(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByRole("button", { name: "Paper" }),
    ).toHaveAttribute("aria-pressed", "true");

    await fillOrderFields(user, dialog);
    await waitFor(() =>
      expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
        "desk-alpha",
        "paper",
        expect.any(AbortSignal),
      ),
    );
    await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    await chooseTimeInForce(user, dialog, "DAY - Day");
    await user.click(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    );

    const detail = await screen.findByRole("dialog", {
      name: "Order ord-alpha-1",
    });
    await within(detail).findByText("Account");
    await user.click(
      within(detail).getAllByRole("button", { name: "Close" })[0],
    );
    dialog = await openDialog(user, false);
    expect(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByRole("button", { name: "Paper" }),
    ).toHaveAttribute("aria-pressed", "true");
  });

  it("retains the cloned target among several destinations while resetting TIF", async () => {
    const user = userEvent.setup();
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [],
      trades: [],
      venueOrder: linkedVenueOrder,
    });
    let resolveCloneDestinations!: (destinations: TradingDestination[]) => void;
    fetchTradingDestinationsMock
      .mockResolvedValueOnce([alpacaDestination])
      .mockImplementationOnce(
        () =>
          new Promise<TradingDestination[]>((resolve) => {
            resolveCloneDestinations = resolve;
          }),
      );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await chooseTimeInForce(user, dialog, "GTC - Good till cancelled");
    await user.click(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    );

    const detail = await screen.findByRole("dialog", {
      name: `Order ${sampleOrder.id}`,
    });
    await act(async () => {
      await new Promise((resolve) =>
        window.setTimeout(resolve, DEFAULT_SEARCH_DEBOUNCE_MS + 50),
      );
    });
    await user.click(
      await within(detail).findByRole("button", {
        name: `Clone order ${sampleOrder.id}`,
      }),
    );

    const clone = await screen.findByRole("dialog", { name: "Add order" });
    expect(within(clone).getByLabelText("Account")).toHaveValue("desk-alpha");
    expect(
      within(clone).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    expect(
      within(clone).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeDisabled();

    await waitFor(() =>
      expect(fetchTradingDestinationsMock).toHaveBeenCalledTimes(2),
    );
    await act(async () => {
      resolveCloneDestinations([
        { ...alpacaDestination, connection: "other", label: "Other Alpaca" },
        alpacaDestination,
      ]);
      await Promise.resolve();
    });

    expect(
      await within(clone).findByRole("combobox", {
        name: "Target",
      }),
    ).toHaveTextContent(/Primary Alpaca.*Alpaca.*PA-1/);
    expect(
      within(clone).getByRole("combobox", { name: "Time in force" }),
    ).toHaveTextContent("Choose time in force");
    expect(
      within(clone).getByRole("button", {
        name: "Submit PAPER order",
      }),
    ).toBeDisabled();
  });

  it("fetches destinations and preselects the only selectable target", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);

    await waitFor(() =>
      expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
        "desk-alpha",
        "paper",
        expect.any(AbortSignal),
      ),
    );
    expect(
      await within(dialog).findByRole("combobox", {
        name: "Target",
      }),
    ).toHaveTextContent(/Primary Alpaca.*Alpaca.*PA-1/);
    const timeInForce = within(dialog).getByRole("combobox", {
      name: "Time in force",
    });
    expect(timeInForce).toHaveTextContent("Choose time in force");
    expect(timeInForce).toBeRequired();
    expect(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    ).toBeDisabled();

    await chooseTimeInForce(user, dialog, "DAY - Day");
    expect(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    ).toBeEnabled();
  });

  it("keeps current targets when the selected mode is chosen again", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);

    expect(
      await within(dialog).findByRole("combobox", {
        name: "Target",
      }),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Paper" }));

    expect(
      within(dialog).getByRole("combobox", {
        name: "Target",
      }),
    ).toBeInTheDocument();
    expect(fetchTradingDestinationsMock).toHaveBeenCalledTimes(1);
  });

  it("keeps current targets when the exact account suggestion is picked", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([{ code: "desk-alpha" }]);
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await enablePaperSending(user, dialog);
    expect(
      await within(dialog).findByRole("combobox", {
        name: "Target",
      }),
    ).toBeInTheDocument();

    await user.click(within(dialog).getByLabelText("Account"));
    await user.click(
      await within(dialog).findByRole("option", { name: "desk-alpha" }),
    );

    expect(
      within(dialog).getByRole("combobox", {
        name: "Target",
      }),
    ).toBeInTheDocument();
    expect(fetchTradingDestinationsMock).toHaveBeenCalledTimes(1);
  });

  it("refetches targets on reopen with a pre-filled account and stored preferences", async () => {
    const user = userEvent.setup();
    setStoredPreference("pit-officer-orders-submit-tab", "venue");
    setStoredPreference("pit-officer-orders-venue-mode", "paper");
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders?account=desk-alpha");

    let dialog = await openDialog(user);
    expect(
      await within(dialog).findByRole("combobox", {
        name: "Target",
      }),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    dialog = await openDialog(user);
    expect(
      await within(dialog).findByRole("combobox", {
        name: "Target",
      }),
    ).toBeInTheDocument();
    expect(fetchTradingDestinationsMock).toHaveBeenCalledTimes(2);
  });

  it("does not send to the previous account target during the debounce", async () => {
    const user = userEvent.setup();
    let resolveAlpha!: (destinations: TradingDestination[]) => void;
    let resolveBeta!: (destinations: TradingDestination[]) => void;
    fetchTradingDestinationsMock.mockImplementation(
      (account: string) =>
        new Promise<TradingDestination[]>((resolve) => {
          if (account === "desk-alpha") {
            resolveAlpha = resolve;
          } else {
            resolveBeta = resolve;
          }
        }),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await waitFor(() =>
      expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
        "desk-alpha",
        "paper",
        expect.any(AbortSignal),
      ),
    );

    const account = within(dialog).getByLabelText("Account");
    fireEvent.change(account, { target: { value: "desk-beta" } });
    await act(async () => {
      resolveAlpha([alpacaDestination]);
      await Promise.resolve();
    });

    expect(
      within(dialog).queryByRole("combobox", {
        name: "Target",
      }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    const send = within(dialog).getByRole("button", {
      name: "Submit PAPER order",
    });
    expect(send).toBeDisabled();
    await user.click(send);
    expect(sendPaperOrderMock).not.toHaveBeenCalled();

    await waitFor(() =>
      expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
        "desk-beta",
        "paper",
        expect.any(AbortSignal),
      ),
    );
    expect(
      within(dialog).queryByRole("combobox", { name: "Time in force" }),
    ).not.toBeInTheDocument();
    await act(async () => {
      resolveBeta([
        {
          ...alpacaDestination,
          connection: "alpaca-beta",
          label: "Beta Alpaca",
          venueAccount: "PB-1",
        },
      ]);
      await Promise.resolve();
    });

    expect(
      await within(dialog).findByRole("combobox", {
        name: "Target",
      }),
    ).toHaveTextContent(/Beta Alpaca.*Alpaca.*PB-1/);
    expect(
      within(dialog).getByRole("combobox", { name: "Time in force" }),
    ).toHaveTextContent("Choose time in force");
    expect(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    ).toBeDisabled();
  });

  it("requires an explicit choice when several targets are selectable", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      alpacaDestination,
      {
        ...alpacaDestination,
        connection: "alpaca-secondary",
        label: "Secondary Alpaca",
        venueAccount: "PA-2",
      },
    ]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);

    const target = await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    expect(target).toHaveTextContent("Choose a target");
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeDisabled();

    await chooseDialogOption(
      user,
      target,
      /Secondary Alpaca.*PA-2/,
      (_, secondary) => {
        const targets = screen.getByRole("listbox");
        const primary = within(targets).getByRole("option", {
          name: /Primary Alpaca.*PA-1/,
        });
        expect(primary).toHaveAttribute("data-state", "unchecked");
        expect(secondary).toHaveAttribute("data-state", "unchecked");
      },
    );
    expect(target).toHaveTextContent(/Secondary Alpaca.*PA-2/);
    await chooseTimeInForce(user, dialog, "GTC - Good till cancelled");
    expect(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    ).toBeEnabled();
  });

  it("does not allow disabled or unavailable destinations", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      { ...alpacaDestination, enabled: false, label: "Disabled Alpaca" },
      {
        ...alpacaDestination,
        connection: "alpaca-unavailable",
        label: "Unavailable Alpaca",
        state: "unavailable",
        error: "Invalid API key",
      },
    ]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);

    expect(
      await within(dialog).findByText(
        "No paper targets for account desk-alpha.",
      ),
    ).toBeInTheDocument();
    const focusSpy = vi
      .spyOn(HTMLElement.prototype, "focus")
      .mockImplementation(() => {});
    try {
      await user.click(
        within(dialog).getByRole("combobox", { name: "Target" }),
      );
      const targets = await screen.findByRole("listbox");
      expect(
        within(targets).getByRole("option", {
          name: /Disabled Alpaca.*Disabled/,
        }),
      ).toHaveAttribute("data-disabled");
      expect(
        within(targets).getByRole("option", {
          name: /Unavailable Alpaca.*Unavailable: Invalid API key/,
        }),
      ).toHaveAttribute("data-disabled");
      await user.keyboard("{Escape}");
    } finally {
      focusSpy.mockRestore();
    }
  });

  it("keeps a degraded destination selectable and notes its error", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([
      alpacaDestination,
      {
        ...alpacaDestination,
        connection: "alpaca-degraded",
        label: "Degraded Alpaca",
        venueAccount: "PA-2",
        state: "degraded",
        error: "Trade updates refused",
      },
    ]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);

    const target = await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    await chooseDialogOption(
      user,
      target,
      /Degraded Alpaca.*PA-2.*Degraded: Trade updates refused/,
      (_, degraded) => {
        const targets = screen.getByRole("listbox");
        expect(
          within(targets).getByRole("option", { name: /Primary Alpaca/ }),
        ).not.toHaveTextContent("Degraded");
        expect(degraded).not.toHaveAttribute("data-disabled");
      },
    );
    expect(target).toHaveTextContent(
      /Degraded Alpaca.*Degraded: Trade updates refused/,
    );
    await chooseTimeInForce(user, dialog, "GTC - Good till cancelled");
    expect(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    ).toBeEnabled();
  });

  it("explains missing paper and live targets and links to setup", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await enablePaperSending(user, dialog);

    expect(
      await within(dialog).findByText(
        "No paper targets for account desk-alpha.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("link", {
        name: "Set up a trading connection",
      }),
    ).toHaveAttribute("href", "/trading-connections");

    await user.click(within(dialog).getByRole("button", { name: "Live" }));
    expect(
      await within(dialog).findByText(
        "No live targets for account desk-alpha.",
      ),
    ).toBeInTheDocument();
  });

  it("shows a destination fetch error instead of a no-target explanation", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockRejectedValue(
      new ApiError("Destination lookup failed", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await enablePaperSending(user, dialog);

    expect(
      await within(dialog).findByText("Destination lookup failed"),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByText(/No paper targets/),
    ).not.toBeInTheDocument();
  });

  it("disables and clears quote volume when venue sending turns on", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);
    let volume = within(dialog).getByRole("button", {
      name: "Volume (quote)",
    });
    await user.click(volume);
    expect(volume).toHaveAttribute("aria-pressed", "true");

    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );

    volume = within(dialog).getByRole("button", { name: "Volume (quote)" });
    const quantity = within(dialog).getByRole("button", {
      name: "Quantity (base)",
    });
    expect(volume).toBeDisabled();
    expect(volume).toHaveAttribute("aria-pressed", "false");
    expect(quantity).toHaveAttribute("aria-pressed", "false");
    expect(
      within(dialog).getByText(
        "Choose a target that accepts orders by volume.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    ).toHaveAttribute("aria-selected", "true");
  });

  it("ignores the hidden drop-copy price rules while sending to a venue", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await user.click(within(dialog).getByRole("tab", { name: /Drop copy/ }));
    expect(
      within(dialog).getByLabelText("Limit price (required for drop-copy)"),
    ).toBeInTheDocument();

    await enablePaperSending(user, dialog);
    await within(dialog).findByRole("combobox", {
      name: "Target",
    });
    await chooseTimeInForce(user, dialog, "DAY - Day");

    expect(
      within(dialog).getByLabelText("Limit price (optional)"),
    ).toHaveAttribute("placeholder", "leave empty = market");
    expect(
      within(dialog).queryByText(
        "Market orders cannot be submitted as drop-copy.",
      ),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    ).toBeEnabled();
  });

  it("sends the exact paper-order body with the selected TIF", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Request inspected", "upstream", 502),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await user.type(within(dialog).getByLabelText("ID (optional)"), "client-9");
    await fillOrderFields(user, dialog);
    await user.type(
      within(dialog).getByLabelText("Limit price (required to settle)"),
      "42.5",
    );
    await enablePaperSending(user, dialog);
    await chooseTimeInForce(user, dialog, "IOC - Immediate or cancel");

    await user.click(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    );

    await waitFor(() =>
      expect(sendPaperOrderMock).toHaveBeenCalledWith(
        {
          id: "client-9",
          account: "desk-alpha",
          baseAsset: "AAPL",
          quoteAsset: "USD",
          side: "buy",
          amountKind: "quantity",
          amountValue: "10",
          price: "42.5",
          destination: {
            connection: "alpaca-paper",
            venueAccount: "PA-1",
            route: { timeInForce: "ioc" },
          },
        },
        expect.any(AbortSignal),
      ),
    );
    expect(
      await within(dialog).findByText("Request inspected"),
    ).toBeInTheDocument();
    expect(submitOrderMock).not.toHaveBeenCalled();
  });

  it.each([
    [
      "acknowledged",
      {
        status: "acknowledged" as const,
        venueOrder: linkedVenueOrder,
      },
      "Sent to Alpaca · paper. Venue order venue-123.",
      "border-[var(--ok)]",
    ],
    [
      "venue-refused",
      {
        status: "refused" as const,
        error: "Buying power exceeded",
        venueOrder: { ...linkedVenueOrder, venueOrderId: undefined },
      },
      "The order was not placed on Alpaca: Buying power exceeded. Officer recorded it as cancelled.",
      "border-[var(--danger)]",
    ],
    [
      "not-sent refused",
      {
        status: "refused" as const,
        error: "order was not handed to the venue",
      },
      "The order was not placed on Alpaca: order was not handed to the venue. Officer recorded it as cancelled.",
      "border-[var(--danger)]",
    ],
    [
      "unknown",
      { status: "unknown" as const, error: "Request timed out" },
      "The venue did not confirm the order: Request timed out. Officer is reconciling it; the order status below is authoritative.",
      "border-[var(--warn)]",
    ],
    [
      "pre-trade reject",
      undefined,
      "Pre-trade checks rejected the order. Nothing was sent to the venue.",
      "border-[var(--danger)]",
    ],
  ])(
    "opens detail with the %s venue outcome banner",
    async (_, venueSend, text, toneClass) => {
      const user = userEvent.setup();
      fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
      sendPaperOrderMock.mockResolvedValue({
        signedApproval: "paper-envelope",
        keyId: "key-1",
        id: sampleOrder.id,
        verdict: venueSend ? "accept" : "reject",
        reasons: [],
        ...(venueSend ? { venueSend } : {}),
      });
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFields(user, dialog);
      await enablePaperSending(user, dialog);
      await chooseTimeInForce(user, dialog, "DAY - Day");

      await user.click(
        within(dialog).getByRole("button", {
          name: "Submit PAPER order",
        }),
      );

      const banner = await screen.findByText(text);
      expect(banner).toHaveClass(toneClass);
      const detail = screen.getByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      await within(detail).findByText("Account");
    },
  );

  it.each(["", "unknown"])(
    "reloads the list once and reports a contract error for send verdict=%j",
    async (verdict) => {
      const user = userEvent.setup();
      fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
      sendPaperOrderMock.mockResolvedValue({
        id: sampleOrder.id,
        verdict,
        reasons: [],
        signedApproval: "",
        keyId: "",
      });
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFields(user, dialog);
      await enablePaperSending(user, dialog);
      await chooseTimeInForce(user, dialog, "DAY - Day");
      const reload = useOrdersMock.mock.results.at(-1)!.value.reload;
      reload.mockClear();

      await user.click(
        within(dialog).getByRole("button", { name: "Submit PAPER order" }),
      );

      expect(
        await within(dialog).findByText(/Missing trading decision verdict/),
      ).toBeInTheDocument();
      expect(reload).toHaveBeenCalledTimes(1);
      expect(sendPaperOrderMock).toHaveBeenCalledTimes(1);
      expect(within(dialog).getByLabelText("Account")).toHaveValue(
        "desk-alpha",
      );
    },
  );

  it.each([
    ["trading_mode_mismatch", 409],
    ["precondition", 422],
    ["upstream", 502],
  ])("keeps the form after a %s send error", async (code, status) => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    sendPaperOrderMock.mockRejectedValue(
      new ApiError("Server kept this order out", code as ApiErrorCode, status),
    );
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await chooseTimeInForce(user, dialog, "DAY - Day");

    await user.click(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    );

    expect(
      await within(dialog).findByText("Server kept this order out"),
    ).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Account")).toHaveValue("desk-alpha");
    expect(sendPaperOrderMock).toHaveBeenCalledTimes(1);
  });

  it.each(["connection reset", "connection reset.", "connection reset。"])(
    "warns after a network error (%s) without doubling the stop and never retries the send",
    async (message) => {
      const user = userEvent.setup();
      fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
      sendPaperOrderMock.mockRejectedValue(new ApiError(message, "network"));
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFields(user, dialog);
      await enablePaperSending(user, dialog);
      await chooseTimeInForce(user, dialog, "DAY - Day");

      await user.click(
        within(dialog).getByRole("button", {
          name: "Submit PAPER order",
        }),
      );

      expect(
        await within(dialog).findByText(
          "The send request did not complete: connection reset. Check Orders before sending again - the order may already exist.",
        ),
      ).toBeInTheDocument();
      expect(sendPaperOrderMock).toHaveBeenCalledTimes(1);
    },
  );

  it.each([
    [
      "an unreadable successful response",
      new ApiError("response body is not valid JSON.", "internal", 201),
      "response body is not valid JSON",
    ],
    [
      "a venue-send normalization failure",
      new ApiError("venue send payload is invalid。", "internal"),
      "venue send payload is invalid",
    ],
    [
      "a body-less gateway timeout",
      new ApiError("Gateway Timeout", "internal", 504),
      "HTTP 504",
    ],
    [
      "an internal server error",
      new ApiError("Officer internal error", "internal", 500),
      "HTTP 500",
    ],
    [
      "a body-less service unavailable response",
      new ApiError(
        "The risk engine is restarting; retry after it finishes.",
        "engine_restarting",
        503,
      ),
      "HTTP 503",
    ],
  ])("warns after %s and never retries", async (_, sendError, message) => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    sendPaperOrderMock.mockRejectedValue(sendError);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    await enablePaperSending(user, dialog);
    await chooseTimeInForce(user, dialog, "DAY - Day");

    await user.click(
      within(dialog).getByRole("button", {
        name: "Submit PAPER order",
      }),
    );

    expect(
      await within(dialog).findByText(
        `The send request did not complete: ${message}. Check Orders before sending again - the order may already exist.`,
      ),
    ).toBeInTheDocument();
    expect(sendPaperOrderMock).toHaveBeenCalledTimes(1);
  });
});

it.each(["orders", "trades"])(
  "keeps an unlisted account local on %s",
  async (tab) => {
    renderOrders(`/orders?tab=${tab}`, undefined, undefined, {
      auth: { visibility: limitedAccountVisibility },
    });
    const input = screen.getByPlaceholderText(/filter by account/i);
    fireEvent.change(input, { target: { value: "unlisted-account" } });

    await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalled());
    expect(input).toHaveValue("unlisted-account");
    expect(
      screen.getByRole("button", { name: /global account filter/i }),
    ).toBeDisabled();
  },
);

async function openSampleOrderDetail(
  user: ReturnType<typeof userEvent.setup>,
  detail: OrderDetail,
  options: RenderOrdersOptions = {},
) {
  useOrdersMock.mockReturnValue(readyPage<Order>([detail.order]));
  fetchOrderDetailMock.mockResolvedValue(detail);
  renderOrders("/orders", undefined, undefined, options);
  await user.click(screen.getByText(detail.order.id));
  return screen.findByRole("dialog", {
    name: `Order ${detail.order.id}`,
  });
}

describe("Order review panel", () => {
  const review: OrderReview = {
    held: false,
    marks: [
      {
        code: "policy_reject",
        scope: "account",
        policy: "order_size",
        reason: "Size needs review",
        details: "100 > 50",
        mode: "review_without_hold",
      },
    ],
    lastConfirm: null,
    destination: null,
  };
  const waiting: OrderDetail = {
    order: { ...sampleOrder, status: "awaiting_review" },
    events: [],
    trades: [],
    review,
  };
  const rejectedReview: OrderReview = {
    ...review,
    lastConfirm: {
      verdict: "reject",
      reasons: [
        {
          code: "policy_reject",
          scope: "account",
          policy: "spot_funds",
          reason: "Insufficient funds after confirmation",
          details: "Available 20 USD",
        },
      ],
      at: "2026-11-19T10:05:00Z",
    },
  };
  const acceptedDecision = {
    verdict: "accept",
    reasons: [],
    signedApproval: "",
    keyId: "",
    signed: false,
  };

  it("ends the review decision row with the order review guide", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);

    const section = within(dialog).getByRole("region", {
      name: "Order review",
    });
    const guide = within(section).getByRole("link", {
      name: "Video guide on YouTube: reviewing an order",
    });
    expect(guide).toHaveAttribute(
      "href",
      "https://www.youtube.com/watch?v=qE-WXp3Sz78",
    );
    expect(guide.parentElement).toContainElement(
      within(section).getByRole("button", { name: "Confirm" }),
    );
  });

  it.each(["confirm", "force", "cancel"] as const)(
    "shows alert failures without treating a successful %s as an error",
    async (action) => {
      const user = userEvent.setup();
      const dialog = await openSampleOrderDetail(user, {
        ...waiting,
        review: { ...review, held: true },
      });
      const resolvedOrder = {
        ...sampleOrder,
        status: action === "cancel" ? "cancelled" : "committed",
      };
      const mutation =
        action === "cancel"
          ? cancelOrderReviewMock
          : action === "force"
            ? forceOrderReviewMock
            : confirmOrderReviewMock;
      mutation.mockResolvedValue({
        order: resolvedOrder,
        decision: acceptedDecision,
        alertFailure: { step: "close", message: "alert service unavailable" },
      });
      fetchOrderDetailMock.mockResolvedValue({
        order: resolvedOrder,
        events: [],
        trades: [],
      });
      const label =
        action === "cancel"
          ? "Cancel order"
          : action === "force"
            ? "Force"
            : "Confirm";
      await user.click(
        await within(dialog).findByRole("button", { name: label }),
      );
      if (action !== "confirm") {
        const confirmation = await screen.findByRole("alertdialog");
        await user.click(
          within(confirmation).getByRole("button", { name: label }),
        );
      }
      const warningText =
        "The order action succeeded, but the review alert could not be closed: alert service unavailable";
      const expectedBannerText =
        action === "cancel"
          ? warningText
          : `Approved. The caller can now send this order. ${warningText}`;
      const warning = await within(dialog).findByText(expectedBannerText, {
        exact: true,
      });
      expect(warning).toHaveClass("border-[var(--warn)]");
      expect(mutation).toHaveBeenCalledTimes(1);
      expect(
        within(dialog).queryByText("Review decision failed"),
      ).not.toBeInTheDocument();
    },
  );

  it("does not show an alert failure warning after a successful decision without one", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    confirmOrderReviewMock.mockResolvedValue({
      order: { ...sampleOrder, status: "committed" },
      decision: acceptedDecision,
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [],
      trades: [],
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Confirm" }),
    );
    await within(dialog).findByText(
      "Approved. The caller can now send this order.",
    );
    expect(
      within(dialog).queryByText(/review alert could not/),
    ).not.toBeInTheDocument();
  });

  it("opens the alert's order when the search parameter changes on the mounted Orders page", async () => {
    const user = userEvent.setup();
    fetchOrderDetailMock.mockImplementation(async (id: string) => ({
      order: { ...sampleOrder, id },
      events: [],
      trades: [],
    }));
    renderOrders(
      "/orders?order=first-order",
      <OrderReviewAlertDetail
        alert={{
          id: sampleOrder.id,
          type: "order_awaiting_review",
          at: sampleOrder.at,
          source: "panel",
          read: false,
          actions: ["close"],
          deliveries: [],
          payload: {
            order: sampleOrder.id,
            account: "desk-alpha",
            markCode: "size",
          },
        }}
        pending={false}
        resolve={vi.fn()}
      />,
    );
    const first = await screen.findByRole("dialog", {
      name: "Order first-order",
    });
    await within(first).findByText("Accepted");
    await user.click(
      within(first).getAllByRole("button", { name: "Close" }).at(-1)!,
    );
    await user.click(screen.getByRole("button", { name: "Open order" }));
    const second = await screen.findByRole("dialog", {
      name: `Order ${sampleOrder.id}`,
    });
    await within(second).findByText("Accepted");
    expect(fetchOrderDetailMock).toHaveBeenCalledWith(
      sampleOrder.id,
      expect.any(AbortSignal),
    );
  });

  it.each(["button", "Escape"])(
    "reopens the same linked order after closing with %s and preserves other parameters",
    async (close) => {
      const user = userEvent.setup();
      fetchOrderDetailMock.mockResolvedValue(waiting);
      function Navigation() {
        const location = useLocation();
        return (
          <>
            <output aria-label="Current URL">{location.search}</output>
            <Link to={`?order=${sampleOrder.id}`}>Open order again</Link>
          </>
        );
      }
      renderOrders(
        `/orders?order=${sampleOrder.id}&account=desk-alpha`,
        <Navigation />,
      );
      const dialog = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      await within(dialog).findByRole("region", { name: "Order review" });
      if (close === "Escape") {
        await user.keyboard("{Escape}");
      } else {
        await user.click(
          within(dialog).getAllByRole("button", { name: "Close" }).at(-1)!,
        );
      }
      await waitFor(() => {
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
        expect(screen.getByLabelText("Current URL")).toHaveTextContent(
          /^\?account=desk-alpha$/,
        );
      });
      await user.click(screen.getByRole("link", { name: "Open order again" }));
      const reopened = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      await within(reopened).findByRole("region", { name: "Order review" });
    },
  );

  it.each([true, false])(
    "opens a successful review submit with publish alert failure=%s",
    async (hasAlertFailure) => {
      const user = userEvent.setup();
      submitOrderMock.mockResolvedValue({
        id: waiting.order.id,
        approval: {
          verdict: "review",
          reviews: review.marks,
          ...(hasAlertFailure
            ? {
                alertFailure: {
                  step: "publish",
                  message: "alert service unavailable",
                },
              }
            : {}),
        },
      });
      fetchOrderDetailMock.mockResolvedValue(waiting);
      renderOrders("/orders");
      const submit = await openDialog(user);
      await fillOrderFields(user, submit);
      await user.type(
        within(submit).getByLabelText("Limit price (required to settle)"),
        "100",
      );
      await user.click(
        within(submit).getByRole("button", { name: /add order/i }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      const success = "Order added and awaiting operator review.";
      const warning =
        "The order action succeeded, but the review alert could not be created or delivered: alert service unavailable";
      expect(
        await within(dialog).findByText(
          hasAlertFailure ? `${success} ${warning}` : success,
        ),
      ).toHaveClass("border-[var(--warn)]");
      if (!hasAlertFailure) {
        expect(
          within(dialog).queryByText(
            /review alert could not be created or delivered/,
          ),
        ).not.toBeInTheDocument();
      }
      expect(
        await within(dialog).findByText("Size needs review"),
      ).toBeInTheDocument();
      expect(submitOrderMock).toHaveBeenCalledTimes(1);
      expect(
        screen.queryByRole("dialog", { name: "Add order" }),
      ).not.toBeInTheDocument();
    },
  );

  it.each([true, false])(
    "opens a successful paper review send with publish alert failure=%s",
    async (hasAlertFailure) => {
      const user = userEvent.setup();
      fetchOrderDetailMock.mockResolvedValue(waiting);
      fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
      sendPaperOrderMock.mockResolvedValue({
        id: sampleOrder.id,
        verdict: "review",
        reviews: review.marks,
        reasons: [],
        signedApproval: "",
        keyId: "",
        ...(hasAlertFailure
          ? {
              alertFailure: {
                step: "publish",
                message: "alert service unavailable",
              },
            }
          : {}),
      });
      renderOrders("/orders");
      const submit = await openDialog(user);
      await fillOrderFields(user, submit);
      await enablePaperSending(user, submit);
      await chooseTimeInForce(user, submit, "DAY - Day");
      await user.click(
        within(submit).getByRole("button", { name: "Submit PAPER order" }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      const success =
        "The order is awaiting operator review. Nothing was sent to the venue.";
      const warning =
        "The order action succeeded, but the review alert could not be created or delivered: alert service unavailable";
      expect(
        await within(dialog).findByText(
          hasAlertFailure ? `${success} ${warning}` : success,
        ),
      ).toHaveClass("border-[var(--warn)]");
      if (!hasAlertFailure) {
        expect(
          within(dialog).queryByText(
            /review alert could not be created or delivered/,
          ),
        ).not.toBeInTheDocument();
      }
      expect(
        await within(dialog).findByText("Size needs review"),
      ).toBeInTheDocument();
      expect(sendPaperOrderMock).toHaveBeenCalledTimes(1);
      expect(sendLiveOrderMock).not.toHaveBeenCalled();
      expect(
        within(dialog).queryByText(
          "Pre-trade checks rejected the order. Nothing was sent to the venue.",
        ),
      ).not.toBeInTheDocument();
      expect(
        screen.queryByRole("dialog", { name: "Add order" }),
      ).not.toBeInTheDocument();
    },
  );

  const marketBuyHint =
    "Without a price this is a market order. A market buy is checked and reserved at the mark price plus 15%, or at the ask if the ask is higher.";
  const marketBuyShortage =
    "The order had no price, so the engine asked for the mark price plus 15%, or the ask if the ask is higher. With a limit price it asks for that price.";
  const fundsReject = {
    code: "insufficient_funds",
    scope: "account",
    policy: "SpotFundsPolicy",
    reason: "spot funds insufficient",
    details: "asset USD: available 1100, requested 1161.5",
  };

  it("says what money a market buy needs", async () => {
    const user = userEvent.setup();
    checkOrderMock.mockResolvedValue({
      verdict: "reject",
      held: false,
      passed: false,
      reviews: [],
      rejects: [fundsReject],
      wouldDisplayPrice: "",
      wouldBlock: null,
    });
    renderOrders("/orders");
    const dialog = await openDialog(user, false);
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    );
    await fillOrderFields(user, dialog);
    expect(within(dialog).getByText(marketBuyHint)).toBeVisible();
    expect(await within(dialog).findByText(marketBuyShortage)).toBeVisible();

    await user.type(
      within(dialog).getByLabelText("Limit price (optional)"),
      "101",
    );
    expect(await within(dialog).findByText(fundsReject.reason)).toBeVisible();
    expect(within(dialog).queryByText(marketBuyHint)).not.toBeInTheDocument();
    expect(
      within(dialog).queryByText(marketBuyShortage),
    ).not.toBeInTheDocument();

    await user.clear(within(dialog).getByLabelText("Limit price (optional)"));
    expect(within(dialog).getByText(marketBuyHint)).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Sell" }));
    expect(within(dialog).queryByText(marketBuyHint)).not.toBeInTheDocument();
  });

  it.each([
    ["a market buy by quantity", {}, 1],
    ["a limit buy", { price: "101" }, 0],
    ["a market buy by volume", { amountKind: "volume" }, 0],
    ["a market sale", { side: "sell" }, 0],
  ] as const)(
    "explains the refusal of %s in the order detail",
    async (_, fields, count) => {
      const user = userEvent.setup();
      const order: Order = {
        ...sampleOrder,
        price: "",
        status: "rejected",
        ...fields,
      };
      useOrdersMock.mockReturnValue(readyPage<Order>([order]));
      fetchOrderDetailMock.mockResolvedValueOnce({
        order,
        events: [
          {
            id: "evt-refused",
            order: order.id,
            at: order.at,
            type: "pre_trade_rejected",
            source: "panel",
            principal: "",
            rejectCode: fundsReject.code,
            rejectReason: fundsReject.reason,
            rejectDetails: fundsReject.details,
            signed: false,
          },
        ],
        trades: [],
      });
      renderOrders("/orders");
      await user.click(screen.getByText(order.id));
      const dialog = await screen.findByRole("dialog");
      expect(await within(dialog).findByText(fundsReject.reason)).toBeVisible();
      expect(within(dialog).queryAllByText(marketBuyShortage)).toHaveLength(
        count,
      );
    },
  );

  it.each([
    ["reject", "Preview: would reject"],
    ["review", "Preview: would wait for review"],
    ["accept", "Preview: would pass"],
  ])("previews verdict %s as %s", async (verdict, headline) => {
    const user = userEvent.setup();
    checkOrderMock.mockResolvedValue({
      verdict,
      held: false,
      passed: verdict !== "reject",
      reviews: verdict === "review" ? review.marks : [],
      rejects:
        verdict === "reject"
          ? [{ ...review.marks[0], reason: "Size refused" }]
          : [],
      wouldDisplayPrice: verdict === "accept" ? "100" : "",
      wouldBlock: null,
    });
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFields(user, dialog);
    const preview = await within(dialog).findByText(headline);
    if (verdict === "review") {
      expect(preview).toHaveClass("text-[var(--warn)]");
      expect(within(dialog).getByText("Size needs review")).toBeInTheDocument();
      expect(
        within(dialog).getByText("Review without hold"),
      ).toBeInTheDocument();
      expect(
        within(dialog).getByText(/policy\s+order_size/),
      ).toBeInTheDocument();
      expect(
        within(dialog).queryByText("Preview: would pass"),
      ).not.toBeInTheDocument();
    } else {
      expect(
        within(dialog).queryByText("Size needs review"),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).queryByText("Review without hold"),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).queryByText("Preview: would wait for review"),
      ).not.toBeInTheDocument();
    }
    if (verdict === "reject") {
      expect(preview).toHaveClass("text-[var(--danger)]");
      expect(within(dialog).getByText("Size refused")).toBeInTheDocument();
    }
  });

  it.each([true, false])(
    "keeps the review decision with detail available=%s",
    async (detailAvailable) => {
      const user = userEvent.setup();
      submitOrderMock.mockResolvedValue({
        id: waiting.order.id,
        approval: { verdict: "review", reviews: review.marks },
      });
      if (detailAvailable) {
        fetchOrderDetailMock.mockResolvedValue(waiting);
      } else {
        fetchOrderDetailMock.mockRejectedValue(
          new ApiError("Order detail unavailable", "network"),
        );
      }
      renderOrders("/orders");
      const submit = await openDialog(user);
      await fillOrderFields(user, submit);
      await user.type(
        within(submit).getByLabelText("Limit price (required to settle)"),
        "100",
      );
      await user.click(
        within(submit).getByRole("button", { name: /add order/i }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      expect(
        await within(dialog).findByText(
          "Order added and awaiting operator review.",
        ),
      ).toHaveClass("border-[var(--warn)]");
      expect(within(dialog).queryByText("Order added")).not.toBeInTheDocument();
      if (!detailAvailable) {
        expect(
          await within(dialog).findByText(/Order detail unavailable/),
        ).toBeInTheDocument();
      }
    },
  );

  it("reports a rejected submit as rejected when opening order detail", async () => {
    const user = userEvent.setup();
    const order = { ...sampleOrder, status: "rejected" };
    submitOrderMock.mockResolvedValue({
      id: order.id,
      approval: {
        verdict: "reject",
        reasons: [
          {
            code: "policy_reject",
            scope: "account",
            policy: "order_size",
            reason: "Order quantity exceeds the limit",
            details: "10 > 5",
          },
        ],
        reviews: [],
      },
    });
    fetchOrderDetailMock.mockResolvedValue({ order, events: [], trades: [] });
    renderOrders("/orders");
    const submit = await openDialog(user, false);
    await user.click(
      within(submit).getByRole("tab", { name: "Submit and wait" }),
    );
    await fillOrderFields(user, submit);
    await user.click(within(submit).getByRole("button", { name: "Add order" }));

    const detail = await screen.findByRole("dialog", {
      name: `Order ${order.id}`,
    });
    expect(within(detail).queryByText("Order added")).not.toBeInTheDocument();
    expect(
      within(detail).getByText("Pre-trade checks rejected the order."),
    ).toBeVisible();
    expect(await within(detail).findByText("Rejected")).toBeVisible();
  });

  it("shows an unknown submit verdict and refreshes the orders list", async () => {
    const { useOrdersPage: useActualOrdersPage } =
      await vi.importActual<typeof UseOrdersModule>("@/api/useOrders");
    useOrdersMock.mockImplementation(useActualOrdersPage);
    const polling = holdPolling();
    const order = { ...sampleOrder, amountValue: "10", leavesQuantity: "10" };
    let recorded = false;
    const api = makeApi(async (input, init) => {
      const { pathname } = new URL(String(input), "http://localhost");
      if (pathname === "/app/api/v1/orders" && init?.method === "GET") {
        return jsonResponse({
          orders: recorded ? [order] : [],
          total: recorded ? 1 : 0,
        });
      }
      if (pathname === "/app/api/v1/orders/submit" && init?.method === "POST") {
        recorded = true;
        return jsonResponse(
          {
            id: order.id,
            signedApproval: "approval-envelope",
            keyId: "key-1",
            verdict: "deferred",
            reasons: [],
            reviews: [],
          },
          201,
        );
      }
      throw new Error(`Unexpected ${init?.method} ${pathname}`);
    });

    try {
      const user = userEvent.setup();
      renderOrders("/orders", undefined, {
        submitOrder: api.submitOrder,
        fetchOrdersPage: api.fetchOrdersPage,
      });
      const submit = await openDialog(user, false);
      await user.click(
        within(submit).getByRole("tab", { name: "Submit and wait" }),
      );
      await fillOrderFields(user, submit);
      await user.click(
        within(submit).getByRole("button", { name: "Add order" }),
      );

      expect(
        await within(submit).findByText(/verdict "deferred"/),
      ).toBeVisible();
      expect(await screen.findByText(order.id)).toBeVisible();
    } finally {
      polling.restore();
    }
  });

  it("shows review marks and every mode with a Confirm action", async () => {
    const dialog = await openSampleOrderDetail(userEvent.setup(), {
      ...waiting,
      review: {
        ...review,
        marks: ["reject", "review_without_hold", "review_with_hold"].map(
          (mode) => ({
            ...review.marks[0],
            mode: mode as OrderReview["marks"][number]["mode"],
          }),
        ),
      },
    });
    const section = await within(dialog).findByRole("region", {
      name: "Order review",
    });
    for (const label of ["Reject", "Review without hold", "Review with hold"]) {
      expect(within(section).getByText(label)).toBeInTheDocument();
    }
    expect(within(section).getAllByText("policy order_size")).toHaveLength(3);
    expect(within(section).getAllByText("Size needs review")).toHaveLength(3);
    expect(within(section).getAllByText("100 > 50")).toHaveLength(3);
    expect(
      within(section).getByRole("button", { name: "Confirm" }),
    ).toBeEnabled();
    expect(
      within(section).queryByRole("button", { name: "Retry" }),
    ).not.toBeInTheDocument();
  });

  it.each([
    [true, "Held"],
    [false, "Not held"],
  ] as const)(
    "shows held=%s as %s and offers Force only with hold",
    async (held, label) => {
      const dialog = await openSampleOrderDetail(userEvent.setup(), {
        ...waiting,
        review: { ...review, held },
      });
      const section = await within(dialog).findByRole("region", {
        name: "Order review",
      });
      expect(within(section).getByText("Funds")).toBeInTheDocument();
      expect(within(section).getByText(label)).toBeInTheDocument();
      if (held) {
        expect(
          within(section).getByRole("button", { name: "Force" }),
        ).toBeEnabled();
      } else {
        expect(
          within(section).queryByRole("button", { name: "Force" }),
        ).not.toBeInTheDocument();
      }
    },
  );

  it("requires its own danger confirmation before forcing a held trading order", async () => {
    const user = userEvent.setup();
    const heldReview = {
      ...review,
      held: true,
      destination: {
        connection: linkedVenueOrder.connection,
        venueAccount: linkedVenueOrder.venueAccount,
        route: {},
      },
    };
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: heldReview,
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Force" }),
    );
    let confirm = await screen.findByRole("alertdialog", {
      name: "Force this order?",
    });
    expect(
      within(confirm).getByText(/without a pre-trade check/),
    ).toHaveTextContent(
      "The order proceeds as submitted, without a pre-trade check; this decision cannot be undone.",
    );
    expect(within(confirm).getByRole("button", { name: "Force" })).toHaveClass(
      ...buttonVariants({ variant: "danger", size: null }).split(" "),
    );
    await user.click(within(confirm).getByRole("button", { name: "Cancel" }));
    expect(forceOrderReviewMock).not.toHaveBeenCalled();
    expect(confirmOrderReviewMock).not.toHaveBeenCalled();
    const venueOrder = { ...linkedVenueOrder, venueOrderId: "venue-123" };
    let finish!: (value: unknown) => void;
    forceOrderReviewMock.mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    fetchOrderDetailMock.mockResolvedValue({
      order: { ...sampleOrder, status: "committed" },
      events: [],
      trades: [],
      venueOrder,
    });
    await user.click(within(dialog).getByRole("button", { name: "Force" }));
    confirm = await screen.findByRole("alertdialog", {
      name: "Force this order?",
    });
    await user.click(within(confirm).getByRole("button", { name: "Force" }));
    expect(forceOrderReviewMock).toHaveBeenCalledTimes(1);
    expect(forceOrderReviewMock).toHaveBeenCalledWith(sampleOrder.id);
    expect(confirmOrderReviewMock).not.toHaveBeenCalled();
    expect(
      await within(dialog).findByRole("button", { name: "Forcing…" }),
    ).toBeDisabled();
    await act(async () =>
      finish({
        order: { ...sampleOrder, status: "committed" },
        decision: acceptedDecision,
        venueSend: { status: "acknowledged", venueOrder },
      }),
    );
    expect(
      await within(dialog).findByText(
        "Sent to Alpaca · paper. Venue order venue-123.",
      ),
    ).toHaveClass("border-[var(--ok)]");
    expect(
      within(dialog).queryByRole("region", { name: "Order review" }),
    ).not.toBeInTheDocument();
  });

  it("shows a filled banner after forcing a held order without a destination", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: { ...review, held: true },
    });
    const filledOrder = { ...sampleOrder, status: "filled" as const };
    forceOrderReviewMock.mockResolvedValue({
      order: filledOrder,
      decision: acceptedDecision,
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: filledOrder,
      events: [],
      trades: [],
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Force" }),
    );
    const confirm = await screen.findByRole("alertdialog", {
      name: "Force this order?",
    });
    await user.click(within(confirm).getByRole("button", { name: "Force" }));
    expect(await within(dialog).findByText("Order filled.")).toHaveClass(
      "border-[var(--ok)]",
    );
    expect(
      within(dialog).queryByText(
        "Approved. The caller can now send this order.",
      ),
    ).not.toBeInTheDocument();
  });

  it("shows an error after forcing a held order returns an unexpected accepted status", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: { ...review, held: true },
    });
    forceOrderReviewMock.mockResolvedValue({
      order: sampleOrder,
      decision: acceptedDecision,
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Force" }),
    );
    const confirm = await screen.findByRole("alertdialog", {
      name: "Force this order?",
    });
    await user.click(within(confirm).getByRole("button", { name: "Force" }));
    expect(
      await within(dialog).findByText(
        "The review request did not complete: Unexpected order status accepted after an accepted review decision. The decision may already be recorded; the order status shown is authoritative. Check it before retrying.",
      ),
    ).toBeInTheDocument();
    expect(within(dialog).queryByText("Order filled.")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByText(
        "Approved. The caller can now send this order.",
      ),
    ).not.toBeInTheDocument();
  });

  it("keeps a held order waiting and shows the review error when force returns 409", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: { ...review, held: true },
    });
    forceOrderReviewMock.mockRejectedValue(
      new ApiError("Account is blocked", "conflict", 409),
    );
    await user.click(
      await within(dialog).findByRole("button", { name: "Force" }),
    );
    const confirm = await screen.findByRole("alertdialog", {
      name: "Force this order?",
    });
    await user.click(within(confirm).getByRole("button", { name: "Force" }));
    expect(
      await within(dialog).findByText("Account is blocked"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("Awaiting review")).toBeInTheDocument();
    expect(within(dialog).getByText("Held")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Force" })).toBeEnabled();
    expect(confirmOrderReviewMock).not.toHaveBeenCalled();
  });

  it("hides the venue account term when the review destination has no account", async () => {
    const dialog = await openSampleOrderDetail(userEvent.setup(), {
      ...waiting,
      review: {
        ...review,
        destination: {
          connection: alpacaDestination.connection,
          venueAccount: "",
          route: {},
        },
      },
    });
    const section = await within(dialog).findByRole("region", {
      name: "Order review",
    });
    expect(within(section).getByText("Connection")).toBeInTheDocument();
    expect(
      within(section).getByText(alpacaDestination.label),
    ).toBeInTheDocument();
    expect(
      within(section).queryByText("Venue account"),
    ).not.toBeInTheDocument();
  });

  it("shows Retry, rejection reasons and formatted time after a failed confirmation", async () => {
    await i18n.changeLanguage("ru");
    useOrdersMock.mockReturnValue(readyPage<Order>([waiting.order]));
    fetchOrderDetailMock.mockResolvedValue({
      ...waiting,
      review: rejectedReview,
    });
    renderOrders("/orders");
    const user = userEvent.setup();
    await user.click(screen.getByText(waiting.order.id));
    const section = await screen.findByRole("region", { name: "Ревью ордера" });
    expect(
      within(section).getByRole("button", { name: "Повторить" }),
    ).toBeEnabled();
    expect(
      within(section).queryByRole("button", { name: "Подтвердить" }),
    ).not.toBeInTheDocument();
    expect(
      within(section).getByText("Insufficient funds after confirmation"),
    ).toBeInTheDocument();
    expect(
      within(section).getByText(formatDateTime(rejectedReview.lastConfirm!.at)),
    ).toBeInTheDocument();
  });

  it("re-reads a rejected confirm and retries the same operation", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    fetchOrderDetailMock.mockResolvedValue({
      ...waiting,
      review: rejectedReview,
    });
    confirmOrderReviewMock.mockResolvedValue({
      order: waiting.order,
      decision: {
        ...acceptedDecision,
        verdict: "reject",
        reasons: rejectedReview.lastConfirm!.reasons,
      },
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Confirm" }),
    );
    expect(
      await within(dialog).findByText("Insufficient funds after confirmation"),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(confirmOrderReviewMock).toHaveBeenCalledTimes(2),
    );
    expect(confirmOrderReviewMock).toHaveBeenCalledWith(sampleOrder.id);
    expect(fetchOrderDetailMock).toHaveBeenCalledTimes(3);
    expect(confirmOrderMock).not.toHaveBeenCalled();
  });

  it("disables all review decision buttons until the mutation and re-read finish", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: { ...review, held: true },
    });
    let finish!: (value: unknown) => void;
    confirmOrderReviewMock.mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    await user.click(
      await within(dialog).findByRole("button", { name: "Confirm" }),
    );
    expect(
      within(dialog).getByRole("button", { name: "Confirming…" }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: "Force" }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: "Cancel order" }),
    ).toBeDisabled();
    let finishRead!: (value: OrderDetail) => void;
    fetchOrderDetailMock.mockReturnValue(
      new Promise((resolve) => {
        finishRead = resolve;
      }),
    );
    await act(async () =>
      finish({
        order: waiting.order,
        decision: { ...acceptedDecision, verdict: "reject" },
      }),
    );
    await waitFor(() => expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2));
    expect(
      within(dialog).getByRole("button", { name: "Confirming…" }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: "Cancel order" }),
    ).toBeDisabled();
    await act(async () => finishRead(waiting));
    await waitFor(() =>
      expect(
        within(dialog).getByRole("button", { name: "Confirm" }),
      ).toBeEnabled(),
    );
    expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
  });

  it.each([
    [
      "acknowledged",
      "Sent to Alpaca · paper. Venue order venue-123.",
      "committed",
      "border-[var(--ok)]",
    ],
    [
      "refused",
      "The order was not placed on Alpaca: Venue response detail. Officer recorded it as cancelled.",
      "cancelled",
      "border-[var(--danger)]",
    ],
    [
      "unknown",
      "The venue did not confirm the order: Venue response detail. Officer is reconciling it; the order status below is authoritative.",
      "committed",
      "border-[var(--warn)]",
    ],
  ])(
    "shows the %s trading send outcome in the venue detail",
    async (status, message, orderStatus, toneClass) => {
      const user = userEvent.setup();
      const dialog = await openSampleOrderDetail(user, {
        ...waiting,
        review: {
          ...review,
          destination: {
            connection: linkedVenueOrder.connection,
            venueAccount: linkedVenueOrder.venueAccount,
            route: {},
          },
        },
      });
      expect(
        await within(dialog).findByText("Primary Alpaca"),
      ).toBeInTheDocument();
      expect(within(dialog).getByText("PA-1")).toBeInTheDocument();
      const venueOrder = {
        ...linkedVenueOrder,
        venueOrderId: status === "acknowledged" ? "venue-123" : undefined,
      };
      confirmOrderReviewMock.mockResolvedValue({
        order: { ...sampleOrder, status: orderStatus },
        decision: acceptedDecision,
        venueSend: {
          status,
          venueOrder,
          ...(status === "acknowledged"
            ? {}
            : { error: "Venue response detail" }),
        },
      });
      fetchOrderDetailMock.mockResolvedValue({
        order: { ...sampleOrder, status: orderStatus },
        events: [],
        trades: [],
        venueOrder,
      });
      await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
      expect(await within(dialog).findByText(message)).toHaveClass(toneClass);
      expect(
        await within(dialog).findByText("Venue status"),
      ).toBeInTheDocument();
      expect(
        within(dialog).queryByRole("region", { name: "Order review" }),
      ).not.toBeInTheDocument();
      if (status === "acknowledged") {
        expect(within(dialog).getByText("venue-123")).toBeInTheDocument();
      }
    },
  );

  it("shows an accepted gateway order as approved for the caller to send", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    confirmOrderReviewMock.mockResolvedValue({
      order: { ...sampleOrder, status: "committed" },
      decision: acceptedDecision,
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [],
      trades: [],
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Confirm" }),
    );
    expect(
      await within(dialog).findByText(
        "Approved. The caller can now send this order.",
      ),
    ).toHaveClass("border-[var(--ok)]");
    await waitFor(() =>
      expect(
        within(dialog).queryByRole("region", { name: "Order review" }),
      ).not.toBeInTheDocument(),
    );
  });

  it("asks for destructive confirmation before cancelling and re-reads the cancelled order", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    cancelOrderReviewMock.mockResolvedValue({
      order: { ...sampleOrder, status: "cancelled" },
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: { ...sampleOrder, status: "cancelled" },
      events: [],
      trades: [],
    });
    await user.click(
      await within(dialog).findByRole("button", { name: "Cancel order" }),
    );
    const confirmation = await screen.findByRole("alertdialog", {
      name: "Cancel this order?",
    });
    expect(cancelOrderReviewMock).not.toHaveBeenCalled();
    await user.click(
      within(confirmation).getByRole("button", { name: "Cancel order" }),
    );
    await waitFor(() =>
      expect(cancelOrderReviewMock).toHaveBeenCalledWith(sampleOrder.id),
    );
    expect(await within(dialog).findByText("Cancelled")).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("region", { name: "Order review" }),
    ).not.toBeInTheDocument();
    expect(cancelOrderMock).not.toHaveBeenCalled();
  });

  it.each([
    [409, "conflict", "Review decision failed"],
    [503, "engine_restarting", "Review decision failed"],
    [
      200,
      "internal",
      "The review request did not complete: Review decision failed. The decision may already be recorded; the order status shown is authoritative. Check it before retrying.",
    ],
    [
      500,
      "internal",
      "The review request did not complete: HTTP 500. The decision may already be recorded; the order status shown is authoritative. Check it before retrying.",
    ],
    [
      504,
      "internal",
      "The review request did not complete: HTTP 504. The decision may already be recorded; the order status shown is authoritative. Check it before retrying.",
    ],
  ] as const)(
    "shows a REST %s error and re-reads the order",
    async (status, code, message) => {
      const user = userEvent.setup();
      const dialog = await openSampleOrderDetail(user, waiting);
      confirmOrderReviewMock.mockRejectedValue(
        new ApiError("Review decision failed", code, status),
      );
      fetchOrderDetailMock.mockResolvedValue({
        ...waiting,
        review: rejectedReview,
      });
      await user.click(
        await within(dialog).findByRole("button", { name: "Confirm" }),
      );
      expect(await within(dialog).findByText(message)).toBeInTheDocument();
      if (status === 500) {
        expect(
          within(dialog).queryByText("Review decision failed"),
        ).not.toBeInTheDocument();
      }
      expect(
        await within(dialog).findByRole("button", { name: "Retry" }),
      ).toBeEnabled();
      expect(
        within(dialog).getByText("Insufficient funds after confirmation"),
      ).toBeInTheDocument();
      expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
    },
  );

  it("keeps the accepted banner without the stale review card when the decision re-read fails", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    await within(dialog).findByRole("button", { name: "Confirm" });
    confirmOrderReviewMock.mockResolvedValue({
      order: { ...sampleOrder, status: "committed" },
      decision: acceptedDecision,
    });
    fetchOrderDetailMock.mockRejectedValue(
      new ApiError("Order re-read unavailable", "network"),
    );
    await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
    expect(
      await within(dialog).findByText("Order re-read unavailable"),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText("Approved. The caller can now send this order."),
    ).toHaveClass("border-[var(--ok)]");
    expect(
      within(dialog).queryByText("Awaiting review"),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("region", { name: "Order review" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Confirm" }),
    ).not.toBeInTheDocument();
    expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
  });

  it("removes the stale Retry card when a rejected confirm re-read fails", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: rejectedReview,
    });
    confirmOrderReviewMock.mockResolvedValue({
      order: waiting.order,
      decision: {
        ...acceptedDecision,
        verdict: "reject",
        reasons: [
          {
            code: "policy_reject",
            scope: "account",
            policy: "rate_limit",
            reason: "Rate limit exceeded",
            details: "2 > 1",
          },
        ],
      },
    });
    fetchOrderDetailMock.mockRejectedValue(
      new ApiError("Rejected order re-read unavailable", "network"),
    );
    await user.click(
      await within(dialog).findByRole("button", { name: "Retry" }),
    );
    expect(
      await within(dialog).findByText("Rejected order re-read unavailable"),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("region", { name: "Order review" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Retry" }),
    ).not.toBeInTheDocument();
    expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["confirm", "accept"],
    ["confirm", "fail"],
    ["cancel", "accept"],
    ["cancel", "fail"],
  ] as const)(
    "guards a reopened order during a pending %s and refreshes after %s",
    async (action, outcome) => {
      const user = userEvent.setup();
      const other = { ...waiting, order: { ...waiting.order, id: "order-B" } };
      useOrdersMock.mockReturnValue(
        readyPage<Order>([waiting.order, other.order]),
      );
      fetchOrderDetailMock.mockImplementation(async (id) =>
        id === other.order.id ? other : waiting,
      );
      renderOrders("/orders");
      await user.click(screen.getByText(waiting.order.id));
      const dialog = await screen.findByRole("dialog", {
        name: `Order ${waiting.order.id}`,
      });
      let finish!: (value: unknown) => void;
      let fail!: (error: Error) => void;
      const decisionMock =
        action === "confirm" ? confirmOrderReviewMock : cancelOrderReviewMock;
      decisionMock.mockImplementation(
        () =>
          new Promise((resolve, reject) => {
            finish = resolve;
            fail = reject;
          }),
      );
      if (action === "confirm") {
        await user.click(
          await within(dialog).findByRole("button", { name: "Confirm" }),
        );
      } else {
        await user.click(
          await within(dialog).findByRole("button", { name: "Cancel order" }),
        );
        const alert = await screen.findByRole("alertdialog");
        await user.click(
          within(alert).getByRole("button", { name: "Cancel order" }),
        );
      }
      const busyLabel = action === "confirm" ? "Confirming…" : "Cancelling…";
      const otherLabel = action === "confirm" ? "Cancel order" : "Confirm";
      await waitFor(() =>
        expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
      );
      expect(
        within(dialog).getByRole("button", { name: busyLabel }),
      ).toBeDisabled();
      expect(
        within(dialog).getByRole("button", { name: otherLabel }),
      ).toBeDisabled();
      await user.click(
        within(dialog).getAllByRole("button", { name: "Close" }).at(-1)!,
      );
      await user.click(screen.getByText(other.order.id));
      const otherDialog = await screen.findByRole("dialog", {
        name: `Order ${other.order.id}`,
      });
      expect(
        await within(otherDialog).findByRole("button", { name: "Confirm" }),
      ).toBeEnabled();
      expect(
        within(otherDialog).getByRole("button", { name: "Cancel order" }),
      ).toBeEnabled();
      await user.click(
        within(otherDialog).getAllByRole("button", { name: "Close" }).at(-1)!,
      );
      await user.click(screen.getByText(waiting.order.id));
      const reopened = await screen.findByRole("dialog", {
        name: `Order ${waiting.order.id}`,
      });
      await within(reopened).findByRole("region", { name: "Order review" });
      const busyButtons = [
        within(reopened).getByRole("button", { name: busyLabel }),
        within(reopened).getByRole("button", { name: otherLabel }),
      ];
      for (const button of busyButtons) {
        expect(button).toBeDisabled();
        await user.click(button);
      }
      expect(decisionMock).toHaveBeenCalledTimes(1);
      expect(fetchOrderDetailMock).toHaveBeenCalledTimes(3);
      const settled: OrderDetail =
        outcome === "fail"
          ? { ...waiting, review: rejectedReview }
          : {
              order: {
                ...sampleOrder,
                status: action === "confirm" ? "accepted" : "cancelled",
              },
              events: [],
              trades: [],
            };
      let finishRead!: (value: OrderDetail) => void;
      fetchOrderDetailMock.mockImplementation(
        () =>
          new Promise((resolve) => {
            finishRead = resolve;
          }),
      );
      await act(async () => {
        if (outcome === "fail")
          fail(new ApiError("Decision failed", "internal", 500));
        else
          finish({
            order:
              action === "confirm"
                ? { ...settled.order, status: "committed" }
                : settled.order,
            decision: acceptedDecision,
          });
      });
      await waitFor(() =>
        expect(fetchOrderDetailMock).toHaveBeenCalledTimes(4),
      );
      expect(
        within(reopened).queryByRole("region", { name: "Order review" }),
      ).not.toBeInTheDocument();
      await act(async () => {
        finishRead(settled);
      });
      if (outcome === "fail") {
        expect(
          await within(reopened).findByRole("button", { name: "Retry" }),
        ).toBeEnabled();
        expect(
          within(reopened).getByRole("button", { name: "Cancel order" }),
        ).toBeEnabled();
      } else {
        expect(
          await within(reopened).findByText(
            action === "confirm" ? "Accepted" : "Cancelled",
          ),
        ).toBeInTheDocument();
        expect(
          within(reopened).queryByRole("region", { name: "Order review" }),
        ).not.toBeInTheDocument();
      }
      expect(fetchOrderDetailMock).toHaveBeenCalledTimes(4);
    },
  );

  it("shows the decision error above the order after a failed decision leaves review", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    await within(dialog).findByRole("button", { name: "Confirm" });
    confirmOrderReviewMock.mockRejectedValue(
      new ApiError("Order is no longer waiting", "conflict", 409),
    );
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [],
      trades: [],
    });
    await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await within(dialog).findByText("Accepted");
    expect(
      within(dialog).queryByRole("region", { name: "Order review" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getByText("Order is no longer waiting"),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: /dismiss/i }));
    expect(
      within(dialog).queryByText("Order is no longer waiting"),
    ).not.toBeInTheDocument();
  });

  it.each(["accept", "fail"])(
    "reloads the list without a banner when a closed in-flight decision settles with %s",
    async (outcome) => {
      const user = userEvent.setup();
      const dialog = await openSampleOrderDetail(user, waiting);
      await within(dialog).findByRole("button", { name: "Confirm" });
      const reload = useOrdersMock.mock.results.at(-1)!.value.reload;
      let finish!: (value: unknown) => void;
      let fail!: (error: Error) => void;
      confirmOrderReviewMock.mockImplementation(
        (_id, signal?: AbortSignal) =>
          new Promise((resolve, reject) => {
            finish = resolve;
            fail = reject;
            signal?.addEventListener("abort", () =>
              reject(new DOMException("The request was aborted", "AbortError")),
            );
          }),
      );
      await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
      await user.click(
        within(dialog).getAllByRole("button", { name: "Close" }).at(-1)!,
      );
      expect(reload).not.toHaveBeenCalled();
      await act(async () => {
        if (outcome === "accept") {
          finish({
            order: { ...sampleOrder, status: "committed" },
            decision: acceptedDecision,
          });
        } else {
          fail(new ApiError("Decision failed", "internal", 500));
        }
      });
      expect(reload).toHaveBeenCalledTimes(1);
      expect(fetchOrderDetailMock).toHaveBeenCalledTimes(1);
      expect(
        screen.queryByText("Approved. The caller can now send this order."),
      ).not.toBeInTheDocument();
      fetchOrderDetailMock.mockResolvedValue({
        order: sampleOrder,
        events: [],
        trades: [],
      });
      await user.click(screen.getByText(sampleOrder.id));
      const reopened = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      await within(reopened).findByText("Accepted");
      expect(
        within(reopened).queryByText(
          "Approved. The caller can now send this order.",
        ),
      ).not.toBeInTheDocument();
    },
  );

  it.each(["confirm", "cancel"])(
    "warns that a %s decision may be recorded after a network failure",
    async (action) => {
      const user = userEvent.setup();
      const dialog = await openSampleOrderDetail(user, waiting);
      await within(dialog).findByRole("button", { name: "Confirm" });
      const mutation =
        action === "confirm" ? confirmOrderReviewMock : cancelOrderReviewMock;
      mutation.mockRejectedValue(new ApiError("connection reset。", "network"));
      if (action === "confirm") {
        await user.click(
          within(dialog).getByRole("button", { name: "Confirm" }),
        );
      } else {
        await user.click(
          within(dialog).getByRole("button", { name: "Cancel order" }),
        );
        const confirmation = await screen.findByRole("alertdialog");
        await user.click(
          within(confirmation).getByRole("button", { name: "Cancel order" }),
        );
      }
      expect(
        await within(dialog).findByText(
          "The review request did not complete: connection reset. The decision may already be recorded; the order status shown is authoritative. Check it before retrying.",
        ),
      ).toBeInTheDocument();
      expect(mutation).toHaveBeenCalledTimes(1);
      expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
    },
  );

  it("uses the same acknowledged trading banner as submitting to the venue", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: {
        ...review,
        destination: {
          connection: linkedVenueOrder.connection,
          venueAccount: linkedVenueOrder.venueAccount,
          route: {},
        },
      },
    });
    await within(dialog).findByRole("button", { name: "Confirm" });
    const venueSend = { status: "acknowledged", venueOrder: linkedVenueOrder };
    confirmOrderReviewMock.mockResolvedValue({
      order: sampleOrder,
      decision: acceptedDecision,
      venueSend,
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: sampleOrder,
      events: [],
      trades: [],
      venueOrder: linkedVenueOrder,
    });
    await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
    const reviewBanner = await within(dialog).findByText(
      "Sent to Alpaca · paper. Venue order venue-123.",
    );
    const text = reviewBanner.textContent;
    const classes = reviewBanner.className;
    await user.click(
      within(dialog).getAllByRole("button", { name: "Close" }).at(-1)!,
    );
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    sendPaperOrderMock.mockResolvedValue({
      id: sampleOrder.id,
      verdict: "accept",
      reasons: [],
      signedApproval: "",
      keyId: "",
      venueSend,
    });
    const submit = await openDialog(user);
    await fillOrderFields(user, submit);
    await enablePaperSending(user, submit);
    await chooseTimeInForce(user, submit, "DAY - Day");
    await user.click(
      within(submit).getByRole("button", { name: "Submit PAPER order" }),
    );
    const submittedBanner = await screen.findByText(text!);
    expect(submittedBanner.className).toBe(classes);
  });

  it("names an unresolved review connection by id without inventing its mode", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: {
        ...review,
        destination: {
          connection: "missing-connection",
          venueAccount: "PA-1",
          route: {},
        },
      },
    });
    await within(dialog).findByText("missing-connection");
    const section = within(dialog).getByRole("region", {
      name: "Order review",
    });
    expect(within(section).getByText("Venue account")).toBeInTheDocument();
    expect(within(section).getByText("PA-1")).toBeInTheDocument();
    confirmOrderReviewMock.mockResolvedValue({
      order: sampleOrder,
      decision: acceptedDecision,
      venueSend: {
        status: "acknowledged",
        venueOrder: { ...linkedVenueOrder, connection: "missing-connection" },
      },
    });
    await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
    expect(
      await within(dialog).findByText(
        "Sent to missing-connection. Venue order venue-123.",
      ),
    ).toHaveClass("border-[var(--ok)]");
  });

  it("rejects an accepted trading confirmation without a send outcome and re-reads", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      ...waiting,
      review: {
        ...review,
        destination: {
          connection: linkedVenueOrder.connection,
          venueAccount: linkedVenueOrder.venueAccount,
          route: {},
        },
      },
    });
    await within(dialog).findByRole("button", { name: "Confirm" });
    confirmOrderReviewMock.mockResolvedValue({
      order: { ...sampleOrder, status: "committed" },
      decision: acceptedDecision,
    });
    await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
    expect(
      await within(dialog).findByText(
        /Trading send outcome is missing for a review destination/,
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByText(
        "Approved. The caller can now send this order.",
      ),
    ).not.toBeInTheDocument();
    expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
  });

  it.each(["reject", "cancel", "fail", "accept"])(
    "replaces the existing banner when a visible review decision settles with %s",
    async (outcome) => {
      const user = userEvent.setup();
      fetchOrderDetailMock.mockResolvedValue(waiting);
      fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
      sendPaperOrderMock.mockResolvedValue({
        id: sampleOrder.id,
        verdict: "reject",
        reasons: [],
        signedApproval: "",
        keyId: "",
      });
      renderOrders("/orders");
      const submit = await openDialog(user);
      await fillOrderFields(user, submit);
      await enablePaperSending(user, submit);
      await chooseTimeInForce(user, submit, "DAY - Day");
      await user.click(
        within(submit).getByRole("button", { name: "Submit PAPER order" }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: `Order ${sampleOrder.id}`,
      });
      const oldBanner =
        "Pre-trade checks rejected the order. Nothing was sent to the venue.";
      expect(await within(dialog).findByText(oldBanner)).toBeInTheDocument();
      await within(dialog).findByRole("button", { name: "Confirm" });
      if (outcome === "fail") {
        confirmOrderReviewMock.mockRejectedValue(
          new ApiError("Review decision failed", "conflict", 409),
        );
      } else {
        confirmOrderReviewMock.mockResolvedValue({
          order:
            outcome === "accept"
              ? { ...waiting.order, status: "committed" }
              : waiting.order,
          decision: {
            ...acceptedDecision,
            verdict: outcome === "accept" ? "accept" : "reject",
          },
        });
      }
      if (outcome === "cancel") {
        cancelOrderReviewMock.mockResolvedValue({
          order: { ...sampleOrder, status: "cancelled" },
        });
        await user.click(
          within(dialog).getByRole("button", { name: "Cancel order" }),
        );
        const confirmation = await screen.findByRole("alertdialog");
        await user.click(
          within(confirmation).getByRole("button", { name: "Cancel order" }),
        );
      } else {
        await user.click(
          within(dialog).getByRole("button", { name: "Confirm" }),
        );
      }
      await waitFor(() =>
        expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2),
      );
      expect(within(dialog).queryByText(oldBanner)).not.toBeInTheDocument();
      if (outcome === "accept") {
        expect(
          within(dialog).getByText(
            "Approved. The caller can now send this order.",
          ),
        ).toBeInTheDocument();
      }
    },
  );

  it("keeps order B's banner when order A's hidden review decision settles", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, waiting);
    await within(dialog).findByRole("button", { name: "Confirm" });
    const reload = useOrdersMock.mock.results.at(-1)!.value.reload;
    let finish!: (value: unknown) => void;
    confirmOrderReviewMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await user.click(
      within(dialog).getAllByRole("button", { name: "Close" }).at(-1)!,
    );
    const orderB = { ...sampleOrder, id: "order-B" };
    const bannerB = "Order added and awaiting operator review.";
    submitOrderMock.mockResolvedValue({
      id: orderB.id,
      approval: { verdict: "review", reviews: review.marks },
    });
    fetchOrderDetailMock.mockResolvedValue({
      order: orderB,
      events: [],
      trades: [],
    });
    const submit = await openDialog(user);
    await fillOrderFields(user, submit);
    await user.type(
      within(submit).getByLabelText("Limit price (required to settle)"),
      "100",
    );
    await user.click(
      within(submit).getByRole("button", { name: /add order/i }),
    );
    const detailB = await screen.findByRole("dialog", {
      name: "Order order-B",
    });
    expect(await within(detailB).findByText(bannerB)).toBeInTheDocument();
    reload.mockClear();
    fetchOrderDetailMock.mockClear();
    await act(async () => {
      finish({
        order: { ...sampleOrder, status: "committed" },
        decision: acceptedDecision,
      });
    });
    expect(reload).toHaveBeenCalledTimes(1);
    expect(fetchOrderDetailMock).not.toHaveBeenCalled();
    expect(within(detailB).getByText(bannerB)).toBeInTheDocument();
    expect(
      within(detailB).queryByText(
        "Approved. The caller can now send this order.",
      ),
    ).not.toBeInTheDocument();
  });

  it("does not offer execution-report or workflow shortcuts for awaiting_review", async () => {
    const dialog = await openSampleOrderDetail(userEvent.setup(), {
      ...waiting,
      events: [
        {
          id: "accepted",
          order: sampleOrder.id,
          at: sampleOrder.at,
          type: "pre_trade_accepted",
          source: "panel",
          principal: "",
          signed: true,
          alg: "ed25519",
        },
        {
          id: "fill",
          order: sampleOrder.id,
          at: sampleOrder.at,
          type: "fill",
          source: "panel",
          principal: "",
          signed: false,
          fillQuantity: "1",
          fillPrice: "10",
        },
      ],
      trades: [sampleTrade],
    });
    await within(dialog).findByRole("region", { name: "Order review" });
    expect(
      within(dialog).queryByText("Workflow shortcuts"),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Submit execution report" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: /clone execution report/i }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getAllByRole("button", { name: "Confirm" }),
    ).toHaveLength(1);
  });

  it.each(["accepted", "committed", "cancelled", "rejected"])(
    "does not offer review decisions for %s even if review data remains",
    async (status) => {
      const dialog = await openSampleOrderDetail(userEvent.setup(), {
        ...waiting,
        order: { ...sampleOrder, status },
      });
      await within(dialog).findByText(i18n.t(`orders:filter.status.${status}`));
      expect(
        within(dialog).queryByRole("region", { name: "Order review" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).queryByRole("button", { name: "Confirm" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).queryByRole("button", { name: "Retry" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).queryByRole("button", { name: "Cancel order" }),
      ).not.toBeInTheDocument();
    },
  );

  it("shows the waiting status label in the list and the advanced filter option", async () => {
    useOrdersMock.mockReturnValue(readyPage<Order>([waiting.order]));
    renderOrders("/orders");
    expect(screen.getByText("Awaiting review")).toBeInTheDocument();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = screen.getByRole("dialog", { name: /more filters/i });
    expect(
      within(dialog).getByRole("checkbox", { name: "Awaiting review" }),
    ).toBeChecked();
  });
});

describe("Order detail venue section", () => {
  it("OpenAlgo detail shows Product without a time-in-force row", async () => {
    const dialog = await openSampleOrderDetail(userEvent.setup(), {
      order: sampleOrder,
      events: [],
      trades: [],
      venueOrder: {
        ...linkedVenueOrder,
        connection: "openalgo-paper",
        route: { product: "CNC" },
      },
    });
    expect(await within(dialog).findByText("Product")).toBeInTheDocument();
    expect(within(dialog).getByText("CNC")).toBeInTheDocument();
    expect(within(dialog).queryByText("Time in force")).not.toBeInTheDocument();
  });

  it("Binance market detail omits the time-in-force row for an empty route", async () => {
    const dialog = await openSampleOrderDetail(userEvent.setup(), {
      order: { ...sampleOrder, price: "" },
      events: [],
      trades: [],
      venueOrder: {
        ...linkedVenueOrder,
        connection: "binance-paper",
        route: {},
      },
    });
    expect(await within(dialog).findByText("Venue status")).toBeInTheDocument();
    expect(within(dialog).getByText("venue-123")).toBeInTheDocument();
    expect(within(dialog).queryByText("Time in force")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByText(/^(DAY|GTC|IOC|FOK)$/),
    ).not.toBeInTheDocument();
  });

  it("Binance limit detail shows the route GTC", async () => {
    const dialog = await openSampleOrderDetail(userEvent.setup(), {
      order: sampleOrder,
      events: [],
      trades: [],
      venueOrder: {
        ...linkedVenueOrder,
        connection: "binance-paper",
        route: { timeInForce: "GTC" },
      },
    });
    expect(
      await within(dialog).findByText("Time in force"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("GTC")).toBeInTheDocument();
  });

  it.each([
    ["acknowledged", linkedVenueOrder, sampleOrder, "venue-123"],
    [
      "awaiting acknowledgement",
      { ...linkedVenueOrder, venueOrderId: undefined },
      sampleOrder,
      "Awaiting venue acknowledgement",
    ],
    [
      "not acknowledged",
      { ...linkedVenueOrder, venueOrderId: undefined },
      { ...sampleOrder, status: "cancelled" },
      "Not acknowledged by the venue",
    ],
    [
      "not sent",
      {
        ...linkedVenueOrder,
        venueOrderId: undefined,
        sendAttempted: false,
      },
      sampleOrder,
      "Not sent yet",
    ],
  ])(
    "shows the %s venue-order state",
    async (_, venueOrder, order, expected) => {
      const user = userEvent.setup();
      const dialog = await openSampleOrderDetail(user, {
        order,
        events: [],
        trades: [],
        venueOrder,
      });

      expect(within(dialog).getByText("Venue")).toBeInTheDocument();
      expect(within(dialog).getByText("Primary Alpaca")).toBeInTheDocument();
      expect(within(dialog).getByText("PA-1")).toBeInTheDocument();
      expect(within(dialog).getByText(expected)).toBeInTheDocument();
      expect(within(dialog).getByText("DAY")).toBeInTheDocument();
      expect(within(dialog).getByText("Linked at")).toBeInTheDocument();
      expect(
        within(dialog).getByText("No fills from the venue yet."),
      ).toBeInTheDocument();
      expect(
        within(dialog).queryByText(
          "No fills recorded yet. Submit an execution report to create a trade.",
        ),
      ).not.toBeInTheDocument();
    },
  );

  it.each([
    ["submitted", "Submitted"],
    ["accepted", "Accepted"],
    ["committed", "Open"],
    ["partially_filled", "Open"],
    ["filled", "Filled"],
    ["cancelled", "Cancelled, rejected or expired at the venue"],
    ["rejected", "Rejected"],
  ])("maps %s to venue status %s", async (status, expected) => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      order: { ...sampleOrder, status },
      events: [],
      trades: [],
      venueOrder: linkedVenueOrder,
    });

    const venueStatus = within(dialog).getByText("Venue status").parentElement;
    expect(venueStatus).toHaveTextContent(expected);
  });

  it("links venue adjustments when the global account filter allows it", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      order: sampleOrder,
      events: [],
      trades: [],
      venueOrder: linkedVenueOrder,
    });

    expect(
      within(dialog).getByText(
        "Alpaca fees that are not tied to orders are booked later as account adjustments.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("link", { name: "View adjustments" }),
    ).toHaveAttribute(
      "href",
      "/positions?tab=history&account=desk-alpha&source=system",
    );
  });

  it("omits the adjustments link for a different global account", async () => {
    const user = userEvent.setup();
    localStorage.setItem("pit-officer-global-account-filter", "desk-other");
    const dialog = await openSampleOrderDetail(
      user,
      {
        order: sampleOrder,
        events: [],
        trades: [],
        venueOrder: linkedVenueOrder,
      },
      { persistGlobalAccount: true },
    );

    expect(
      within(dialog).getByText(
        "Alpaca fees that are not tied to orders are booked later as account adjustments.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("link", { name: "View adjustments" }),
    ).not.toBeInTheDocument();
  });

  it("uses provider-neutral fee copy when the connection is unknown", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      order: sampleOrder,
      events: [],
      trades: [],
      venueOrder: {
        ...linkedVenueOrder,
        connection: "missing-connection",
      },
    });

    expect(
      within(dialog).getByText(
        "Venue fees that are not tied to orders are booked later as account adjustments.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByText(/missing-connection fees/),
    ).not.toBeInTheDocument();
  });

  it("hides manual execution actions for a venue-linked order", async () => {
    const user = userEvent.setup();
    const acceptedEvent: OrderEvent = {
      id: "evt-accepted",
      order: sampleOrder.id,
      at: sampleOrder.at,
      type: "pre_trade_accepted",
      source: "panel",
      principal: "",
      signed: true,
      alg: "ed25519",
    };
    const fillEvent: OrderEvent = {
      ...acceptedEvent,
      id: "evt-fill",
      type: "fill",
      fillQuantity: "1",
      fillPrice: "10",
    };
    const trade: Trade = {
      id: "trade-1",
      order: sampleOrder.id,
      account: sampleOrder.account,
      at: sampleOrder.at,
      source: "panel",
      baseAsset: sampleOrder.baseAsset,
      quoteAsset: sampleOrder.quoteAsset,
      side: sampleOrder.side,
      quantity: "1",
      price: "10",
      lockPrice: "10",
    };
    const dialog = await openSampleOrderDetail(user, {
      order: sampleOrder,
      events: [acceptedEvent, fillEvent],
      trades: [trade],
      venueOrder: linkedVenueOrder,
    });

    expect(
      within(dialog).getByText(
        "Fills and cancellation of this order come from the venue.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Confirm" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Cancel order" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", {
        name: "Submit execution report",
      }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", {
        name: `Clone execution report from order ${sampleOrder.id}`,
      }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: /clone order/i }),
    ).toBeInTheDocument();
  });

  it("keeps manual execution actions for an ordinary order", async () => {
    const user = userEvent.setup();
    const acceptedEvent: OrderEvent = {
      id: "evt-accepted",
      order: sampleOrder.id,
      at: sampleOrder.at,
      type: "pre_trade_accepted",
      source: "panel",
      principal: "",
      signed: true,
      alg: "ed25519",
    };
    const fillEvent: OrderEvent = {
      ...acceptedEvent,
      id: "evt-fill",
      type: "fill",
      fillQuantity: "1",
      fillPrice: "10",
    };
    const dialog = await openSampleOrderDetail(user, {
      order: sampleOrder,
      events: [acceptedEvent, fillEvent],
      trades: [],
    });

    expect(
      within(dialog).getByRole("button", { name: "Confirm" }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: "Cancel order" }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", {
        name: "Submit execution report",
      }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", {
        name: `Clone execution report from order ${sampleOrder.id}`,
      }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "No fills recorded yet. Submit an execution report to create a trade.",
      ),
    ).toBeInTheDocument();
  });

  it("keeps the verification panel open when polling refreshes a venue order", async () => {
    const user = userEvent.setup();
    const signedEvent: OrderEvent = {
      id: "evt-signed",
      order: sampleOrder.id,
      at: sampleOrder.at,
      type: "fill",
      source: "panel",
      principal: "",
      fillQuantity: "1",
      fillPrice: "10",
      signed: true,
      alg: "ed25519",
    };
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    fetchOrderDetailMock
      .mockResolvedValueOnce({
        order: sampleOrder,
        events: [signedEvent],
        trades: [],
        venueOrder: linkedVenueOrder,
      })
      .mockResolvedValueOnce({
        order: { ...sampleOrder, status: "filled" },
        events: [signedEvent],
        trades: [],
        venueOrder: linkedVenueOrder,
      });
    fetchEventReproductionMock.mockRejectedValue(
      new Error("Verification fixture intentionally unavailable"),
    );
    const polling = holdPolling();

    renderOrders("/orders");
    await user.click(screen.getByText(sampleOrder.id));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(polling.scheduled()).toBe(1);

    const detail = screen.getByRole("dialog", {
      name: `Order ${sampleOrder.id}`,
    });
    await user.click(
      within(detail).getByRole("button", {
        name: "Reproduce and verify this event's signature",
      }),
    );
    const verification = await screen.findByRole("dialog", {
      name: "Reproduce and verify",
    });
    expect(polling.scheduled()).toBe(1);

    await act(async () => {
      polling.tick();
      await Promise.resolve();
    });

    expect(fetchOrderDetailMock).toHaveBeenCalledTimes(2);
    expect(
      within(detail).queryByText(/Loading order details/),
    ).not.toBeInTheDocument();
    expect(
      within(detail).getByText("Venue status").parentElement,
    ).toHaveTextContent("Filled");
    expect(verification).toBeInTheDocument();
    await waitFor(() => expect(polling.scheduled()).toBe(0));

    polling.restore();
  });
});

// A failed dry-run as the API returns it: the would-block comes with the
// reject that causes it.
function failedCheckBlocking(account: string, code: string, reason: string) {
  return {
    verdict: "reject",
    held: false,
    passed: false,
    reviews: [],
    rejects: [
      { code, scope: "account", policy: "daily_loss", reason, details: "" },
    ],
    wouldDisplayPrice: "",
    wouldBlock: { account, policy: "daily_loss", code, reason, details: "" },
  };
}

describe("Orders would-block preview with accounts shown", () => {
  it.each([
    ["account_blocked", "", "Account desk-alpha is blocked"],
    [
      "pnl_kill_switch_triggered",
      "Daily loss limit",
      "Would block account desk-alpha - Daily loss limit",
    ],
    ["pnl_kill_switch_triggered", "", "Would block account desk-alpha"],
  ])(
    "previews the %s block with reason %j naming the account",
    async (code, reason, text) => {
      const user = userEvent.setup();
      checkOrderMock.mockResolvedValue(
        failedCheckBlocking("desk-alpha", code, reason),
      );
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFields(user, dialog);

      expect(await within(dialog).findByText(text)).toBeInTheDocument();
    },
  );
});

describe("Orders add-order dialog with accounts hidden", () => {
  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
  });

  it("shows no account field on any tab and fetches no account suggestions", async () => {
    const user = userEvent.setup();
    setStoredPreference("pit-officer-orders-submit-tab", "immediate");
    renderOrders("/orders");
    const dialog = await openDialog(user, false);

    expect(within(dialog).getByLabelText("Base asset")).toHaveFocus();
    for (const label of [
      "Submit and settle",
      "Drop copy",
      "Submit and wait",
      "Send to venue",
    ]) {
      await user.click(within(dialog).getByRole("tab", { name: label }));
      expect(
        within(dialog).queryByLabelText("Account"),
      ).not.toBeInTheDocument();
    }
    await user.type(within(dialog).getByLabelText("Base asset"), "AA");
    await act(async () => {
      await new Promise((resolve) =>
        window.setTimeout(resolve, DEFAULT_SEARCH_DEBOUNCE_MS + 50),
      );
    });
    expect(fetchAssetsMock).toHaveBeenCalled();
    expect(fetchAccountsMock).not.toHaveBeenCalled();
  });

  it("checks and creates a cloned order on the default account", async () => {
    const user = userEvent.setup();
    const detail = await openSampleOrderDetail(user, {
      order: { ...sampleOrder, price: "123" },
      events: [],
      trades: [],
    });
    await user.click(
      await within(detail).findByRole("button", {
        name: `Clone order ${sampleOrder.id}`,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    );
    await within(dialog).findByText("Preview: would pass");
    const order = {
      account: "main",
      baseAsset: "AAPL",
      quoteAsset: "USD",
      side: "buy",
      amountKind: "quantity",
      amountValue: "100",
      price: "123",
    };
    expect(checkOrderMock).toHaveBeenCalledWith(order, expect.any(AbortSignal));

    await user.click(within(dialog).getByRole("button", { name: "Add order" }));

    await waitFor(() =>
      expect(submitOrderMock).toHaveBeenCalledWith(
        { ...order, mode: "hold" },
        "reject",
        expect.any(AbortSignal),
      ),
    );
  });

  it("creates a drop copy on the default account", async () => {
    const user = userEvent.setup();
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFieldsAfterAccount(user, dialog);
    await user.click(within(dialog).getByRole("tab", { name: "Drop copy" }));
    await user.type(
      within(dialog).getByLabelText("Limit price (required for drop-copy)"),
      "100",
    );

    await user.click(
      within(dialog).getByRole("button", { name: "Submit drop-copy" }),
    );
    const confirmation = await screen.findByRole("alertdialog", {
      name: /submit without enforced pre-trade approval/i,
    });
    await user.click(
      within(confirmation).getByRole("button", { name: "Submit drop-copy" }),
    );

    await waitFor(() =>
      expect(submitOrderMock).toHaveBeenCalledWith(
        {
          account: "main",
          baseAsset: "AAPL",
          quoteAsset: "USD",
          side: "buy",
          amountKind: "quantity",
          amountValue: "10",
          price: "100",
          mode: "drop_copy",
        },
        "create",
        expect.any(AbortSignal),
      ),
    );
  });

  it("looks up targets and sends a paper order on the default account", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await fillOrderFieldsAfterAccount(user, dialog);
    await enablePaperSending(user, dialog);

    await waitFor(() =>
      expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
        "main",
        "paper",
        expect.any(AbortSignal),
      ),
    );
    await within(dialog).findByRole("combobox", { name: "Target" });
    await chooseTimeInForce(user, dialog, "DAY - Day");
    await user.click(
      within(dialog).getByRole("button", { name: "Submit PAPER order" }),
    );

    await waitFor(() =>
      expect(sendPaperOrderMock).toHaveBeenCalledWith(
        {
          account: "main",
          baseAsset: "AAPL",
          quoteAsset: "USD",
          side: "buy",
          amountKind: "quantity",
          amountValue: "10",
          destination: {
            connection: "alpaca-paper",
            venueAccount: "PA-1",
            route: { timeInForce: "day" },
          },
        },
        expect.any(AbortSignal),
      ),
    );
    for (const [account] of fetchTradingDestinationsMock.mock.calls) {
      expect(account).toBe("main");
    }
  });

  it.each([
    ["account_blocked", "", "The account is blocked"],
    [
      "pnl_kill_switch_triggered",
      "Daily loss limit",
      "Would block the account - Daily loss limit",
    ],
    ["pnl_kill_switch_triggered", "", "Would block the account"],
  ])(
    "previews the %s block with reason %j without naming the account",
    async (code, reason, text) => {
      const user = userEvent.setup();
      checkOrderMock.mockResolvedValue(
        failedCheckBlocking("main", code, reason),
      );
      renderOrders("/orders");
      const dialog = await openDialog(user);
      await fillOrderFieldsAfterAccount(user, dialog);

      expect(await within(dialog).findByText(text)).toBeInTheDocument();
    },
  );

  it("explains missing targets without naming the account", async () => {
    const user = userEvent.setup();
    fetchTradingDestinationsMock.mockResolvedValue([]);
    renderOrders("/orders");
    const dialog = await openDialog(user);
    await enablePaperSending(user, dialog);

    expect(
      await within(dialog).findByText("No paper targets."),
    ).toBeInTheDocument();
    expect(fetchTradingDestinationsMock).toHaveBeenCalledWith(
      "main",
      "paper",
      expect.any(AbortSignal),
    );
  });
});

// The account surfaces of both tabs, by name: the sortable column, the row's
// account cell and its filter-by button, and the filter-bar field with its
// global toggle.
async function accountSurfaces(
  user: ReturnType<typeof userEvent.setup>,
  account: string,
) {
  const surfaces: Record<string, HTMLElement | null> = {};
  for (const tab of ["orders", "trades"]) {
    await user.click(
      screen.getByRole("tab", { name: new RegExp(`^${tab}$`, "i") }),
    );
    const table = screen.getByRole("table");
    surfaces[`${tab} column`] = within(table).queryByRole("button", {
      name: "Sort by Account",
    });
    surfaces[`${tab} cell`] = within(table).queryByText(account);
    surfaces[`${tab} row filter`] = within(table).queryByRole("button", {
      name: `Filter by ${account}`,
    });
    surfaces[`${tab} field`] =
      screen.queryByPlaceholderText(/filter by account/i);
    surfaces[`${tab} global toggle`] = screen.queryByRole("button", {
      name: /global account filter/i,
    });
  }
  return surfaces;
}

// A fill the engine settled while blocking the order's account, as the order
// detail returns it.
function accountBlockingFill(order: Order): OrderEvent {
  return {
    id: "evt-block-1",
    order: order.id,
    at: "2026-06-24T11:08:00Z",
    type: "fill",
    source: "panel",
    principal: "",
    fillQuantity: "2",
    fillPrice: "99",
    rejectCode: "pnl_kill_switch_triggered",
    rejectScope: "account",
    rejectPolicy: "daily_loss",
    rejectReason: "Daily loss limit",
    signed: false,
  };
}

// Submit an execution report the engine answers with a block on the order's
// account; resolves once the accepted report is shown.
async function submitReportBlockingAccount(
  user: ReturnType<typeof userEvent.setup>,
  order: Order,
) {
  submitExecutionReportMock.mockResolvedValue({
    id: "report-alpha-1",
    blocks: [
      {
        account: order.account,
        code: "pnl_kill_switch_triggered",
        policy: "daily_loss",
        reason: "Daily loss limit",
        details: "",
      },
    ],
    outcomes: [],
    signedAttestation: "",
    attestationKeyId: "",
    signed: false,
  });
  await openSampleOrderDetail(user, {
    order: { ...order, price: "12", displayPrice: "12", leavesQuantity: "2" },
    events: [],
    trades: [],
  });
  await user.click(
    screen.getByRole("button", { name: "Submit execution report" }),
  );
  await user.click(
    screen.getByRole("button", { name: "Calculate leaves quantity" }),
  );
  await user.click(screen.getByRole("button", { name: "Submit" }));
  await screen.findByText("Execution report accepted.");
}

describe("Orders account surfaces with accounts shown", () => {
  it("shows the account column, row filter, filter field and global toggle on both tabs", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    useTradesMock.mockReturnValue(readyPage<Trade>([sampleTrade]));
    renderOrders("/orders");

    for (const [name, surface] of Object.entries(
      await accountSurfaces(user, sampleOrder.account),
    )) {
      expect(surface, name).not.toBeNull();
    }
  });

  it.each(["orders", "trades"])(
    "carries the %s account filter into suggestions and the share link",
    async (tab) => {
      renderOrders(
        `/orders?tab=${tab}&account=+desk-alpha+&baseAsset=+EUR+&quoteAsset=+USD+&id=+fill-7+`,
      );
      for (const filters of [lastOrderFilters(), lastTradeFilters()]) {
        expect(filters).toMatchObject({
          account: "desk-alpha",
          baseAsset: "EUR",
          quoteAsset: "USD",
        });
      }
      expect(lastTradeFilters()?.id).toBe("fill-7");

      await waitFor(() =>
        expect(fetchAccountsMock).toHaveBeenCalledWith(
          expect.objectContaining({ code: "desk-alpha" }),
          expect.any(AbortSignal),
        ),
      );
      expect(shareLinkParams(filterSetShare("link")).get("account")).toBe(
        "desk-alpha",
      );
    },
  );

  it("omits whitespace-only URL filters on both tabs", () => {
    renderOrders(
      "/orders?tab=trades&account=++&id=++&baseAsset=++&quoteAsset=++",
    );
    for (const filters of [lastOrderFilters(), lastTradeFilters()]) {
      expect(filters?.account).toBeUndefined();
      expect(filters?.baseAsset).toBeUndefined();
      expect(filters?.quoteAsset).toBeUndefined();
    }
    expect(lastTradeFilters()?.id).toBeUndefined();
    const link = shareLinkParams(filterSetShare("link"));
    for (const key of ["account", "id", "baseAsset", "quoteAsset"])
      expect(link.has(key)).toBe(false);
  });

  it("names the account in the timeline block banner", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      order: sampleOrder,
      events: [accountBlockingFill(sampleOrder)],
      trades: [],
    });

    expect(
      await within(dialog).findByText("Account desk-alpha blocked:"),
    ).toBeInTheDocument();
  });

  it("names the account in execution-report blocks", async () => {
    const user = userEvent.setup();
    await submitReportBlockingAccount(user, sampleOrder);

    expect(screen.getByText("Account desk-alpha blocked:")).toBeInTheDocument();
  });
});

describe("Orders page with accounts hidden", () => {
  const mainOrder: Order = { ...sampleOrder, account: "main" };
  const mainTrade: Trade = { ...sampleTrade, account: "main" };

  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
  });

  it("shows no account column, row filter, filter field or global toggle on either tab", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([mainOrder]));
    useTradesMock.mockReturnValue(readyPage<Trade>([mainTrade]));
    renderOrders("/orders");

    for (const [name, surface] of Object.entries(
      await accountSurfaces(user, mainOrder.account),
    )) {
      expect(surface, name).toBeNull();
    }
  });

  it.each([
    ["orders", /export orders csv/i],
    ["trades", /export trades csv/i],
  ] as const)(
    "keeps a stale account filter out of %s requests, export and share link",
    async (tab, exportButton) => {
      const user = userEvent.setup();
      localStorage.setItem("pit-officer-global-account-filter", "desk-alpha");
      renderOrders(
        `/orders?tab=${tab}&account=desk-alpha`,
        undefined,
        undefined,
        {
          persistGlobalAccount: true,
        },
      );

      const requested = [
        ...useOrdersMock.mock.calls.map(([filters]) => filters?.account),
        ...useTradesMock.mock.calls.map(([filters]) => filters?.account),
      ];
      expect(requested.length).toBeGreaterThan(0);
      expect(requested.filter((account) => account !== undefined)).toEqual([]);
      expect(screen.queryByText(/active filters/i)).not.toBeInTheDocument();
      expect(shareLinkParams(filterSetShare("link")).has("account")).toBe(
        false,
      );
      expect(fetchAccountsMock).not.toHaveBeenCalled();

      await user.click(screen.getByRole("button", { name: exportButton }));
      await user.click(screen.getByRole("button", { name: /^export$/i }));
      await waitFor(() =>
        expect(exportBusinessCsvMock).toHaveBeenCalledTimes(1),
      );
      expect(exportBusinessCsvMock).toHaveBeenCalledWith(
        expect.objectContaining({ entity: tab, filters: {} }),
      );
    },
  );

  it("shows the order detail without the account and links adjustments without it", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      order: mainOrder,
      events: [],
      trades: [],
      venueOrder: linkedVenueOrder,
    });

    expect(
      await within(dialog).findByRole("link", { name: "View adjustments" }),
    ).toHaveAttribute("href", "/positions?tab=history&source=system");
    expect(within(dialog).queryByText("Account")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("main")).not.toBeInTheDocument();
  });

  it("names no account in the timeline block banner", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(user, {
      order: mainOrder,
      events: [accountBlockingFill(mainOrder)],
      trades: [],
    });

    expect(
      await within(dialog).findByText("Account blocked:"),
    ).toBeInTheDocument();
    expect(within(dialog).queryByText(/Account main/)).not.toBeInTheDocument();
  });

  it("names no account in execution-report blocks", async () => {
    const user = userEvent.setup();
    await submitReportBlockingAccount(user, mainOrder);

    expect(screen.getByText("Account blocked:")).toBeInTheDocument();
    expect(screen.queryByText(/Account main/)).not.toBeInTheDocument();
  });
});

describe("Orders split rights", () => {
  const without = (denied: string) => ({
    auth: { can: (id: string) => id !== denied },
  });

  it("offers no drop-copy tab when orders.submit-drop-copy.post is denied", async () => {
    const user = userEvent.setup();
    renderOrders("/orders", undefined, undefined, {
      auth: without("orders.submit-drop-copy.post").auth,
    });
    const dialog = await openDialog(user);

    expect(
      within(dialog).queryByRole("tab", { name: "Drop copy" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getByRole("tab", { name: "Submit and settle" }),
    ).toBeInTheDocument();
  });

  it("does not send the preview check when orders.check.post is denied and still submits", async () => {
    const user = userEvent.setup();
    renderOrders("/orders", undefined, undefined, {
      auth: without("orders.check.post").auth,
    });
    const dialog = await openDialog(user, false);
    await user.click(
      within(dialog).getByRole("tab", { name: "Submit and wait" }),
    );
    await user.type(within(dialog).getByLabelText("Account"), "desk-alpha");
    await user.type(within(dialog).getByLabelText("Base asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Quote asset"), "USD");
    await user.type(within(dialog).getByLabelText("Amount"), "100");
    await user.click(within(dialog).getByRole("button", { name: /buy/i }));
    await user.click(within(dialog).getByRole("button", { name: /quantity/i }));
    await act(async () => {
      await new Promise((resolve) =>
        window.setTimeout(resolve, DEFAULT_SEARCH_DEBOUNCE_MS + 50),
      );
    });

    expect(checkOrderMock).not.toHaveBeenCalled();
    expect(
      within(dialog).queryByText("Preview: would pass"),
    ).not.toBeInTheDocument();

    await user.click(
      within(dialog).getByRole("button", { name: /add order/i }),
    );
    await waitFor(() => expect(submitOrderMock).toHaveBeenCalledTimes(1));
    expect(checkOrderMock).not.toHaveBeenCalled();
  });

  it("does not request trades and offers no trades tab when trades.list.get is denied", async () => {
    const fetchTradesPage = vi.fn().mockResolvedValue({ items: [], total: 0 });
    const actual =
      await vi.importActual<typeof UseTradesModule>("@/api/useTrades");
    useTradesMock.mockImplementation(actual.useTradesPage);
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    renderOrders(
      "/orders?tab=trades",
      undefined,
      { fetchTradesPage },
      without("trades.list.get"),
    );

    expect(
      screen.queryByRole("tab", { name: /^trades$/i }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^orders$/i })).toBeInTheDocument();
    expect(screen.getByText("ord-alpha-1")).toBeInTheDocument();
    expect(fetchTradesPage).not.toHaveBeenCalled();
  });

  it("does not request orders and offers no orders tab when orders.list.get is denied", async () => {
    const fetchOrdersPage = vi.fn().mockResolvedValue({ items: [], total: 0 });
    const actual =
      await vi.importActual<typeof UseOrdersModule>("@/api/useOrders");
    useOrdersMock.mockImplementation(actual.useOrdersPage);
    useTradesMock.mockReturnValue(readyPage<Trade>([]));
    renderOrders(
      "/orders",
      undefined,
      { fetchOrdersPage },
      without("orders.list.get"),
    );

    expect(
      screen.queryByRole("tab", { name: /^orders$/i }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^trades$/i })).toBeInTheDocument();
    expect(fetchOrdersPage).not.toHaveBeenCalled();
  });

  it("shows no list tab, filter or list action when both lists are denied", async () => {
    const fetchOrdersPage = vi.fn().mockResolvedValue({ items: [], total: 0 });
    const fetchTradesPage = vi.fn().mockResolvedValue({ items: [], total: 0 });
    const actualOrders =
      await vi.importActual<typeof UseOrdersModule>("@/api/useOrders");
    const actualTrades =
      await vi.importActual<typeof UseTradesModule>("@/api/useTrades");
    useOrdersMock.mockImplementation(actualOrders.useOrdersPage);
    useTradesMock.mockImplementation(actualTrades.useTradesPage);
    renderOrders(
      "/orders",
      undefined,
      { fetchOrdersPage, fetchTradesPage },
      {
        auth: {
          can: (id: string) =>
            id !== "orders.list.get" && id !== "trades.list.get",
        },
      },
    );

    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    // A filter control that lives only inside the tabs block.
    expect(
      screen.queryByRole("button", { name: /more filters/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Refresh" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /export orders csv/i }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
    expect(fetchOrdersPage).not.toHaveBeenCalled();
    expect(fetchTradesPage).not.toHaveBeenCalled();
  });

  it("opens no order detail and reads none when orders.get is denied", async () => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
    renderOrders(
      "/orders?order=ord-alpha-1",
      undefined,
      undefined,
      without("orders.get"),
    );

    // The deep link names an order, but its detail stays closed.
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await user.click(screen.getByText("ord-alpha-1"));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(fetchOrderDetailMock).not.toHaveBeenCalled();
    expect(
      screen.queryByPlaceholderText(/^exact id$/i),
    ).not.toBeInTheDocument();
  });
});

describe("Orders features a host omits", () => {
  const omitting = (feature: ReferencePageFeature) => ({
    referencePageFeatures: { ...openReferencePageFeatures, [feature]: false },
  });
  const standalone = { referencePageFeatures: openReferencePageFeatures };
  const forceLabel = /^Force: bypass the check/;

  /** An order with one fill, so all three report buttons have a place. */
  function filledOnce(status: string): OrderDetail {
    return {
      order: { ...sampleOrder, status },
      events: [
        {
          id: "evt-fill",
          order: sampleOrder.id,
          at: sampleOrder.at,
          type: "fill",
          source: "panel",
          principal: "",
          fillQuantity: "1",
          fillPrice: "100",
          fillLockPrice: "",
          leavesQuantity: "99",
          orderStatus: "partially_filled",
          signed: false,
        },
      ],
      trades: [sampleTrade],
    };
  }

  const REPORT_BUTTONS = [
    "Submit execution report",
    `Clone execution report from order ${sampleOrder.id}`,
    `Clone execution report for trade ${sampleTrade.id}`,
  ];

  function shownReportButtons(dialog: HTMLElement) {
    return REPORT_BUTTONS.filter(
      (name) => within(dialog).queryByRole("button", { name }) !== null,
    );
  }

  it("sends a forced report from the standalone panel", async () => {
    const user = userEvent.setup();
    const dialog = await openSampleOrderDetail(
      user,
      filledOnce("cancelled"),
      standalone,
    );
    await user.click(
      within(dialog).getByRole("button", { name: REPORT_BUTTONS[1] }),
    );
    await user.click(await screen.findByRole("checkbox", { name: forceLabel }));
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(sampleOrder.id, {
        status: "partially_filled",
        quantity: "1",
        price: "100",
        leavesQuantity: "99",
        force: true,
      }),
    );
  });

  it("clones a forced report without the forced checkbox or flag when the host omits it", async () => {
    const user = userEvent.setup();
    const detail = filledOnce("partially_filled");
    detail.events[0].executionReport = {
      id: "report-forced",
      baseAsset: sampleOrder.baseAsset,
      quoteAsset: sampleOrder.quoteAsset,
      fillQuantity: "1",
      fillPrice: "100",
      leavesQuantity: "99",
      lockPrice: "",
      commission: null,
      order: sampleOrder.id,
      account: sampleOrder.account,
      side: sampleOrder.side,
      orderStatus: "partially_filled",
      force: true,
    };
    const dialog = await openSampleOrderDetail(
      user,
      detail,
      omitting("forceExecutionReport"),
    );
    await user.click(
      within(dialog).getByRole("button", { name: REPORT_BUTTONS[1] }),
    );
    await screen.findByLabelText("Target status");
    expect(
      screen.queryByRole("checkbox", { name: forceLabel }),
    ).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(sampleOrder.id, {
        status: "partially_filled",
        quantity: "1",
        price: "100",
        leavesQuantity: "99",
      }),
    );
  });

  it("drops a ticked force when the host withdraws it from the open dialog", async () => {
    const user = userEvent.setup();
    const referencePageFeatures = { ...openReferencePageFeatures };
    const dialog = await openSampleOrderDetail(
      user,
      filledOnce("partially_filled"),
      { referencePageFeatures },
    );
    await user.click(
      within(dialog).getByRole("button", { name: REPORT_BUTTONS[1] }),
    );
    await user.click(await screen.findByRole("checkbox", { name: forceLabel }));
    referencePageFeatures.forceExecutionReport = false;
    // Typing renders the dialog again under the new rules.
    await user.type(screen.getByLabelText("Leaves quantity"), "0");
    expect(
      screen.queryByRole("checkbox", { name: forceLabel }),
    ).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() =>
      expect(submitExecutionReportMock).toHaveBeenCalledWith(sampleOrder.id, {
        status: "partially_filled",
        quantity: "1",
        price: "100",
        leavesQuantity: "990",
      }),
    );
  });

  it.each(["filled", "cancelled", "rejected", "rolled_back"])(
    "offers reports on a %s order only with forceExecutionReport",
    async (status) => {
      const user = userEvent.setup();
      const open = await openSampleOrderDetail(
        user,
        filledOnce(status),
        standalone,
      );
      expect(shownReportButtons(open)).toEqual(REPORT_BUTTONS);
      cleanup();

      const omitted = await openSampleOrderDetail(
        user,
        filledOnce(status),
        omitting("forceExecutionReport"),
      );
      expect(shownReportButtons(omitted)).toEqual([]);
    },
  );

  it("offers reports on a working order without forceExecutionReport", async () => {
    const dialog = await openSampleOrderDetail(
      userEvent.setup(),
      filledOnce("partially_filled"),
      omitting("forceExecutionReport"),
    );

    expect(shownReportButtons(dialog)).toEqual(REPORT_BUTTONS);
  });

  it.each([
    ["links", standalone, 1],
    ["does not link", omitting("apiDocs"), 0],
  ] as const)(
    "%s the REST documentation from the add-order dialog",
    async (_, options, links) => {
      const user = userEvent.setup();
      renderOrders("/orders", undefined, undefined, options);
      const dialog = await openDialog(user);

      expect(
        within(dialog).queryAllByRole("link", { name: "OpenAPI" }),
      ).toHaveLength(links);
    },
  );

  // The storage spies must not outlive a test that fails.
  afterEach(() => {
    vi.restoreAllMocks();
  });

  const SUBMIT_TAB_KEY = "pit-officer-orders-submit-tab";
  const VENUE_MODE_KEY = "pit-officer-orders-venue-mode";

  function storeSubmitChoice(tab: string, mode: string) {
    setStoredPreference(SUBMIT_TAB_KEY, tab);
    setStoredPreference(VENUE_MODE_KEY, mode);
  }

  /** The stored submit and venue modes, from localStorage and the cookie. */
  function storedSubmitChoices() {
    const cookies = new Map(
      document.cookie
        .split("; ")
        .map((pair) => pair.split("=") as [string, string]),
    );
    return [SUBMIT_TAB_KEY, VENUE_MODE_KEY].map((key) => [
      window.localStorage.getItem(key),
      cookies.get(key),
    ]);
  }

  function selectedSubmitTabs(dialog: HTMLElement) {
    return within(dialog)
      .queryAllByRole("tab", { selected: true })
      .map((tab) => tab.textContent);
  }

  function pressedVenueModes(dialog: HTMLElement) {
    return ["Paper", "Live"].filter(
      (name) =>
        within(dialog)
          .getByRole("button", { name })
          .getAttribute("aria-pressed") === "true",
    );
  }

  it("restores and saves the submit and venue modes with submitModePreference", async () => {
    const user = userEvent.setup();
    storeSubmitChoice("hold", "live");
    renderOrders("/orders", undefined, undefined, standalone);
    const localRead = vi.spyOn(Storage.prototype, "getItem");
    const cookieRead = vi.spyOn(Document.prototype, "cookie", "get");

    let dialog = await openDialog(user, false);
    expect(selectedSubmitTabs(dialog)).toEqual(["Submit and wait"]);
    expect(localRead).toHaveBeenCalledWith(SUBMIT_TAB_KEY);
    expect(localRead).toHaveBeenCalledWith(VENUE_MODE_KEY);
    await user.click(
      within(dialog).getByRole("tab", { name: "Send to venue" }),
    );
    expect(pressedVenueModes(dialog)).toEqual(["Live"]);
    await user.click(within(dialog).getByRole("button", { name: "Paper" }));
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(storedSubmitChoices()).toEqual([
      ["venue", "venue"],
      ["paper", "paper"],
    ]);

    // Without localStorage values the cookie alone restores the choice.
    window.localStorage.removeItem(SUBMIT_TAB_KEY);
    window.localStorage.removeItem(VENUE_MODE_KEY);
    cookieRead.mockClear();
    dialog = await openDialog(user, false);
    expect(selectedSubmitTabs(dialog)).toEqual(["Send to venue"]);
    expect(pressedVenueModes(dialog)).toEqual(["Paper"]);
    expect(cookieRead).toHaveBeenCalled();
  });

  it("asks for the submit and venue modes on every opening without submitModePreference", async () => {
    const user = userEvent.setup();
    storeSubmitChoice("hold", "live");
    renderOrders(
      "/orders",
      undefined,
      undefined,
      omitting("submitModePreference"),
    );
    const localRead = vi.spyOn(Storage.prototype, "getItem");
    const cookieRead = vi.spyOn(Document.prototype, "cookie", "get");

    for (let opening = 0; opening < 2; opening += 1) {
      const dialog = await openDialog(user, false);
      expect(selectedSubmitTabs(dialog)).toEqual([]);
      expect(within(dialog).getByText("Select a submit mode.")).toBeVisible();
      await user.click(
        within(dialog).getByRole("tab", { name: "Send to venue" }),
      );
      expect(pressedVenueModes(dialog)).toEqual([]);
      await user.click(within(dialog).getByRole("button", { name: "Paper" }));
      expect(pressedVenueModes(dialog)).toEqual(["Paper"]);
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    }

    expect(localRead).not.toHaveBeenCalled();
    expect(cookieRead).not.toHaveBeenCalled();
    expect(storedSubmitChoices()).toEqual([
      ["hold", "hold"],
      ["live", "live"],
    ]);
  });

  it("clones a venue order with its own venue mode without submitModePreference", async () => {
    const user = userEvent.setup();
    const order = {
      ...sampleOrder,
      venueConnection: alpacaDestination.connection,
    };
    useOrdersMock.mockReturnValue(readyPage([order]));
    fetchTradingDestinationsMock.mockResolvedValue([alpacaDestination]);
    storeSubmitChoice("hold", "live");
    renderOrders(
      "/orders",
      undefined,
      undefined,
      omitting("submitModePreference"),
    );
    await user.click(
      screen.getByRole("button", { name: `Clone order ${order.id}` }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });

    expect(selectedSubmitTabs(dialog)).toEqual(["Send to venue"]);
    expect(pressedVenueModes(dialog)).toEqual(["Paper"]);
    expect(
      await within(dialog).findByRole("combobox", { name: "Target" }),
    ).toHaveTextContent("Primary Alpaca");
  });

  it("asks for a submit mode when cloning a denied venue order without submitModePreference", async () => {
    const user = userEvent.setup();
    const order = {
      ...sampleOrder,
      venueConnection: alpacaDestination.connection,
    };
    useOrdersMock.mockReturnValue(readyPage([order]));
    renderOrders("/orders", undefined, undefined, {
      ...omitting("submitModePreference"),
      auth: {
        can: (id) =>
          id !== "orders.send-paper.post" && id !== "orders.send-live.post",
      },
    });
    await user.click(
      screen.getByRole("button", { name: `Clone order ${order.id}` }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });

    expect(selectedSubmitTabs(dialog)).toEqual([]);
    expect(within(dialog).getByText("Select a submit mode.")).toBeVisible();
    const submit = within(dialog).getByRole("button", { name: "Add order" });
    expect(submit).toBeDisabled();
    await user.click(submit);
    expect(submitOrderMock).not.toHaveBeenCalled();
    expect(sendPaperOrderMock).not.toHaveBeenCalled();
    expect(sendLiveOrderMock).not.toHaveBeenCalled();
  });

  it("clones a denied venue order in the first permitted mode with submitModePreference", async () => {
    const user = userEvent.setup();
    const order = {
      ...sampleOrder,
      venueConnection: alpacaDestination.connection,
    };
    useOrdersMock.mockReturnValue(readyPage([order]));
    renderOrders("/orders", undefined, undefined, {
      ...standalone,
      auth: {
        can: (id) =>
          id !== "orders.send-paper.post" && id !== "orders.send-live.post",
      },
    });
    await user.click(
      screen.getByRole("button", { name: `Clone order ${order.id}` }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Add order" });

    expect(selectedSubmitTabs(dialog)).toEqual(["Submit and settle"]);
  });

  it.each([
    ["shows", standalone, 1],
    ["does not show", omitting("mcpGuide"), 0],
  ] as const)(
    "%s the MCP guide above the empty order list",
    (_, options, guides) => {
      renderOrders("/orders", undefined, undefined, options);
      const panel = screen.getByRole("tabpanel", { name: /^orders$/i });

      expect(
        within(panel).queryAllByRole("link", {
          name: "Video: connecting an agent over MCP",
        }),
      ).toHaveLength(guides);
      expect(
        within(panel).queryAllByText("Learn how this section works"),
      ).toHaveLength(guides);
      expect(
        within(panel).getByText(i18n.t("orders:empty.orders.title")),
      ).toBeVisible();
      expect(
        within(panel).getByText(i18n.t("orders:empty.orders.hint")),
      ).toBeVisible();
      expect(
        within(panel).getByRole("button", { name: "Add order" }),
      ).toBeVisible();
    },
  );

  const destination = {
    connection: linkedVenueOrder.connection,
    venueAccount: linkedVenueOrder.venueAccount,
    route: {},
  };

  function heldForReview(
    reviewDestination: OrderReview["destination"],
  ): OrderDetail {
    return {
      order: { ...sampleOrder, status: "awaiting_review" },
      events: [],
      trades: [],
      review: {
        held: true,
        marks: [
          {
            code: "policy_reject",
            scope: "account",
            policy: "order_size",
            reason: "Size needs review",
            details: "100 > 50",
            mode: "review_with_hold",
          },
        ],
        lastConfirm: null,
        destination: reviewDestination,
      },
    };
  }

  async function reviewButtons(dialog: HTMLElement) {
    const section = await within(dialog).findByRole("region", {
      name: "Order review",
    });
    return within(section)
      .getAllByRole("button")
      .map((button) => button.textContent);
  }

  it.each([
    ["a destination", "on", destination, standalone, true],
    ["a destination", "off", destination, omitting("trading"), false],
    ["no destination", "on", null, standalone, true],
    ["no destination", "off", null, omitting("trading"), true],
  ] as const)(
    "decides a held review with %s while trading is %s",
    async (_, __, reviewDestination, options, approvable) => {
      const dialog = await openSampleOrderDetail(
        userEvent.setup(),
        heldForReview(reviewDestination),
        options,
      );

      expect(await reviewButtons(dialog)).toEqual(
        approvable ? ["Confirm", "Cancel order", "Force"] : ["Cancel order"],
      );
    },
  );

  it.each([
    ["orders.review.confirm.post", ["Cancel order", "Force"]],
    ["orders.review.cancel.post", ["Confirm", "Force"]],
    ["orders.review.force.post", ["Confirm", "Cancel order"]],
  ])("hides only its own review button without %s", async (denied, shown) => {
    const dialog = await openSampleOrderDetail(
      userEvent.setup(),
      heldForReview(destination),
      { ...standalone, auth: { can: (id) => id !== denied } },
    );

    expect(await reviewButtons(dialog)).toEqual(shown);
  });

  it("closes the open force confirmation when the host withdraws trading", async () => {
    const user = userEvent.setup();
    const referencePageFeatures = { ...openReferencePageFeatures };
    const dialog = await openSampleOrderDetail(
      user,
      heldForReview(destination),
      { referencePageFeatures },
    );
    await user.click(
      await within(dialog).findByRole("button", { name: "Force" }),
    );
    // The language event renders the page again, here under the same rules.
    await act(() => i18n.changeLanguage("en"));
    expect(
      screen.getByRole("alertdialog", { name: "Force this order?" }),
    ).toBeVisible();

    referencePageFeatures.trading = false;
    await act(() => i18n.changeLanguage("en"));

    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(await reviewButtons(dialog)).toEqual(["Cancel order"]);
    expect(forceOrderReviewMock).not.toHaveBeenCalled();
  });

  it.each([
    ["does not register", true],
    ["keeps from the caller", false],
  ])(
    "shows the venue fees without the adjustments link to a page the host %s",
    async (_, permitted) => {
      resetRoutes();
      if (!permitted) {
        registerRoute({
          id: "positions",
          path: "/positions",
          order: 1,
          permission: "positions.read",
        });
      }
      const dialog = await openSampleOrderDetail(
        userEvent.setup(),
        {
          order: sampleOrder,
          events: [],
          trades: [],
          venueOrder: linkedVenueOrder,
        },
        { auth: { hasPermission: () => permitted } },
      );

      expect(
        within(dialog).getByText(/fees that are not tied to orders/),
      ).toBeInTheDocument();
      expect(
        within(dialog).queryByRole("link", { name: "View adjustments" }),
      ).not.toBeInTheDocument();
    },
  );
});

it.each(["side=no", "status=filled,bogus", "amountMode=eq", "atMode=bad"])(
  "blocks orders for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderOrders("/orders?" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(true);
  },
);

it.each([
  "side=no",
  "atMode=bad",
  "quantityMode=greater_than",
  "priceMode=bad",
  "lockPriceMode=bad",
])("blocks orders?tab=trades for %s until reset", async (query) => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=trades&" + query);
  expect(await screen.findByText(/Unknown filter in this link/)).toBeVisible();
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(true);
});

it("link recovery keeps an Orders time range out of Trades", async () => {
  const user = userEvent.setup();
  const atMin = "2026-01-01T00:00";
  renderOrders("/orders?atMode=greater_than&atMin=" + atMin);
  expect(lastOrderFilters()).toMatchObject({
    atMode: "greater_than",
    atMin: new Date(atMin).toISOString(),
  });
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(lastTradeFilters()).not.toHaveProperty("atMin");
  expect(shareLinkParams(filterSetShare("link")).get("atMode")).toBe(
    "greater_than",
  );
  await user.click(screen.getByRole("tab", { name: "Trades" }));
  const shared = shareLinkParams(filterSetShare("link"));
  expect(shared.has("atMode")).toBe(false);
  expect(shared.has("atMin")).toBe(false);
});

it("link recovery keeps a Trades price range out of Orders", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=trades&priceMode=gt&priceMin=10");
  expect(lastTradeFilters()).toMatchObject({ priceMode: "gt", priceMin: "10" });
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(shareLinkParams(filterSetShare("link")).get("priceMode")).toBe("gt");
  await user.click(screen.getByRole("tab", { name: "Orders" }));
  expect(lastOrderFilters()).not.toHaveProperty("priceMode");
  const shared = shareLinkParams(filterSetShare("link"));
  expect(shared.has("priceMode")).toBe(false);
  expect(shared.has("priceMin")).toBe(false);
});

it.each([
  ["at", "Time", "2026-01-01T12:00"],
  ["quantity", "Qty", "10"],
  ["price", "Price", "10"],
  ["lockPrice", "Order lock price", "10"],
])("lets Trades confirm a refused %s operator", async (key, name, min) => {
  const user = userEvent.setup();
  renderOrders(`/orders?tab=trades&${key}Mode=bogus&${key}Min=${min}`);
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog"));
  const operator = dialog.getByRole("combobox", { name });
  expect(operator.textContent).toBe("");
  const time = key === "at";
  await chooseDialogOption(user, operator, time ? /after/i : /Equals/);
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(lastTradeFilters()).toMatchObject({
    [key + "Mode"]: time ? "after" : "eq",
    [key + "Min"]: time ? new Date(min).toISOString() : min,
  });
  if (key === "price" || time)
    expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(false);
  expect(filterSetShare("link")).toBeVisible();
});

it("link recovery seeds both price ranges before and after a tab switch", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?priceMode=between&priceMin=10&priceMax=20");
  const range = { priceMode: "between", priceMin: "10", priceMax: "20" };
  expect(lastOrderFilters()).toMatchObject(range);
  expect(lastTradeFilters()).toMatchObject(range);
  await user.click(screen.getByRole("tab", { name: /^trades$/i }));
  expect(lastTradeFilters()).toMatchObject(range);
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(true);
});

it("link recovery blocks both price readers and clears both tabs", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?priceMode=bad&priceMin=10&side=no");
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(false);
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("tab", { name: /^trades$/i }));
  expect(screen.getByText(/Unknown filter in this link/)).toHaveTextContent(
    "priceMode",
  );
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(true);
  await user.click(screen.getByRole("tab", { name: /^orders$/i }));
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
});

it("keeps the pinned account on both tabs when clearing a refused link", async () => {
  const user = userEvent.setup();
  localStorage.setItem("pit-officer-global-account-filter", "desk-alpha");
  renderOrders("/orders?side=bad", undefined, undefined, {
    persistGlobalAccount: true,
  });
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(lastOrderFilters()?.account).toBe("desk-alpha");
  expect(lastTradeFilters()?.account).toBe("desk-alpha");
});

it("link recovery clears a refused trade operand before the first poll", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=trades&quantityMode=bad&quantityMin=7");
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  const first = useTradesMock.mock.calls.find(([, enabled]) => enabled);
  expect(first?.[0]).not.toHaveProperty("quantityMin");
  expect(first?.[0]).not.toHaveProperty("quantityMode");
});

it.each([
  ["trades", "priceMode=bad&priceMin=10", "priceMode"],
  ["orders", "status=filled,bogus", "status"],
])(
  "link recovery keeps an untouched %s filter blocked on apply",
  async (tab, query, name) => {
    const user = userEvent.setup();
    renderOrders("/orders?tab=" + tab + "&" + query);
    await user.click(screen.getByRole("button", { name: /more filters/i }));
    const dialog = within(screen.getByRole("dialog"));
    await user.type(dialog.getAllByPlaceholderText("Value")[0], "2");
    await user.click(
      dialog.getByRole("button", { name: /apply advanced filter/i }),
    );
    const list = tab === "orders" ? useOrdersMock : useTradesMock;
    expect(list.mock.calls.at(-1)?.[1]).toBe(false);
    expect(screen.getByText(/Unknown filter in this link/)).toHaveTextContent(
      name,
    );
  },
);

it("link recovery accepts a click on the selected Orders tab", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=bogus");
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("tab", { name: "Orders" }));
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
});

it("link recovery clears only the tab issue on valid tab selection", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=bad&side=no");
  const warning = screen.getByText(/Unknown filter in this link/);
  expect(warning).toHaveTextContent("side");
  expect(warning).toHaveTextContent("tab");
  await user.click(screen.getByRole("tab", { name: /^trades$/i }));
  expect(screen.getByText(/Unknown filter in this link/)).not.toHaveTextContent(
    "tab",
  );
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(false);
});

it("link recovery ignores order-card navigation after an edit", async () => {
  const user = userEvent.setup();
  renderOrders(
    "/orders?side=no",
    <Link to={"?side=no&order=ord-alpha-1"}>Open card</Link>,
  );
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  await user.click(screen.getByText("Open card"));
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(true);
});

it("link recovery withholds sharing until reset", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?status=filled,bogus");
  const share = () =>
    screen.queryByRole("link", {
      name: /copy a link to the current filter set/i,
    });
  expect(share()).toBeNull();
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(share()).toBeVisible();
});

it("link recovery scopes a refused price operator to each consumer", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=trades&priceMode=bad&priceMin=10");
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(false);
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(
    screen.getByRole("button", { name: "Remove advanced filter" }),
  );
  expect(useTradesMock.mock.calls.at(-1)?.[1]).toBe(true);
  expect(lastTradeFilters()).not.toHaveProperty("priceMin");
  expect(useOrdersMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("tab", { name: "Orders" }));
  expect(screen.getByText(/Unknown filter in this link/)).toHaveTextContent(
    "priceMode",
  );
});

it.each([
  ["amount", "Amount", "10"],
  ["price", "Price", "10"],
  ["at", "Submitted", "2026-01-01T12:00"],
])("lets Orders confirm greater than for %s", async (key, name, min) => {
  const user = userEvent.setup();
  renderOrders(`/orders?${key}Mode=bogus&${key}Min=${min}`);
  expect(useOrdersMock.mock.lastCall?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog"));
  const operator = dialog.getByRole("combobox", { name });
  expect(operator.textContent).toBe("");
  await chooseDialogOption(user, operator, /Greater than/);
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  expect(useOrdersMock.mock.lastCall?.[1]).toBe(true);
  expect(lastOrderFilters()).toMatchObject({
    [key + "Mode"]: "greater_than",
    [key + "Min"]: key === "at" ? new Date(min).toISOString() : min,
  });
});

it("gives the Orders table the whole width and splits its time", () => {
  useOrdersMock.mockReturnValue(readyPage<Order>([sampleOrder]));
  renderOrders("/orders");
  expect(screen.getByRole("main").firstElementChild).not.toHaveClass(
    "max-w-[var(--content-max)]",
  );
  const row = within(screen.getByRole("table")).getAllByRole("row")[1];
  expect(within(row).getByText(formatDate(sampleOrder.at))).toBeVisible();
  expect(within(row).getByText(formatTime(sampleOrder.at))).toBeVisible();
});

/** Pick an operator and type its operands in one advanced range control. */
async function setAdvancedRange(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
  option: RegExp,
  ...operands: string[]
) {
  const operator = within(screen.getByRole("dialog")).getByRole("combobox", {
    name,
  });
  await chooseDialogOption(user, operator, option);
  const inputs = operator.closest(".grid")!.querySelectorAll("input");
  operands.forEach((value, index) =>
    fireEvent.change(inputs[index], { target: { value } }),
  );
}

async function applyAdvancedFilters(user: ReturnType<typeof userEvent.setup>) {
  await user.click(
    screen.getByRole("button", { name: /apply advanced filter/i }),
  );
}

/** The range conditions among the names of a request or a share link. */
function rangeParams(names: string[]) {
  return names.filter((name) => /(Mode|Min|Max)$/.test(name));
}

it.each([
  ["amount", "Amount", "10"],
  ["price", "Price", "10"],
  ["at", "Submitted", "2026-01-01T12:00"],
])("sends the Orders less than operand of %s", async (key, name, value) => {
  const user = userEvent.setup();
  renderOrders("/orders");
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  await setAdvancedRange(user, name, /Less than/, value);
  await applyAdvancedFilters(user);
  expect(lastOrderFilters()).toMatchObject({
    [key + "Mode"]: "less_than",
    [key + "Max"]: key === "at" ? new Date(value).toISOString() : value,
  });
  expect(lastOrderFilters()).not.toHaveProperty(key + "Min");
  expect(screen.getByText(`${name}: Less than ${value}`)).toBeVisible();
});

it("combines less than with greater than on another Orders field", async () => {
  const user = userEvent.setup();
  renderOrders("/orders");
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  await setAdvancedRange(user, "Amount", /Less than/, "10");
  await setAdvancedRange(user, "Price", /Greater than/, "5");
  await applyAdvancedFilters(user);
  expect(lastOrderFilters()).toMatchObject({
    amountMode: "less_than",
    amountMax: "10",
    priceMode: "greater_than",
    priceMin: "5",
  });
  expect(screen.getByText("Amount: Less than 10")).toBeVisible();
  expect(screen.getByText("Price: Greater than 5")).toBeVisible();
});

it("shows no chip for an Orders link that names the other bound", () => {
  renderOrders("/orders?amountMode=less_than&amountMin=5");
  expect(lastOrderFilters()).not.toHaveProperty("amountMode");
  expect(screen.queryByText(/Amount: Less than/)).toBeNull();
});

it.each([
  ["orders", "Less than", ["Amount", "Price"], "Submitted", "Less than"],
  ["orders", "Greater than", ["Amount", "Price"], "Submitted", "Greater than"],
  [
    "trades",
    "Less than",
    ["Qty", "Price", "Order lock price"],
    "Time",
    "before",
  ],
])(
  "leaves no chip on %s for an empty %s",
  async (tab, option, numbers, time, timeOption) => {
    const user = userEvent.setup();
    renderOrders("/orders?tab=" + tab);
    await user.click(screen.getByRole("button", { name: /more filters/i }));
    for (const name of numbers) {
      await setAdvancedRange(user, name, new RegExp(option), "10");
      await setAdvancedRange(user, name, new RegExp(option), "");
    }
    const at = "2026-01-01T12:00";
    await setAdvancedRange(user, time, new RegExp(timeOption), at);
    await setAdvancedRange(user, time, new RegExp(timeOption), "");
    await applyAdvancedFilters(user);
    const filters = tab === "orders" ? lastOrderFilters() : lastTradeFilters();
    expect(rangeParams(Object.keys(filters ?? {}))).toEqual([]);
    expect(
      screen.queryByRole("button", { name: "Remove advanced filter" }),
    ).toBeNull();
    expect(screen.queryByText(/active filters/i)).toBeNull();
  },
);

it("removes a Trades bound that has no chip with all advanced filters", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=trades&priceMode=gt&priceMin=5");
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  await setAdvancedRange(user, "Qty", /Between/, "10", "20");
  await setAdvancedRange(user, "Qty", /Less than/, "");
  await applyAdvancedFilters(user);
  await user.click(
    screen.getByRole("button", { name: "Remove all advanced filters" }),
  );
  expect(rangeParams(Object.keys(lastTradeFilters() ?? {}))).toEqual([]);
  const shared = shareLinkParams(filterSetShare("link"));
  expect(rangeParams([...shared.keys()])).toEqual([]);
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  await setAdvancedRange(user, "Qty", /Between/);
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByPlaceholderText("Min")).toHaveValue("");
  expect(dialog.getByPlaceholderText("Max")).toHaveValue("");
});

it.each(["amountMin=5", "amountMode=bad&amountMin=5", "status=bad"])(
  "removes Orders conditions that have no chip with all advanced filters for %s",
  async (query) => {
    const user = userEvent.setup();
    renderOrders(
      "/orders?priceMode=greater_than&priceMin=5&atMode=less_than&" + query,
    );
    await user.click(
      screen.getByRole("button", { name: "Remove all advanced filters" }),
    );
    expect(useOrdersMock.mock.lastCall?.[1]).toBe(true);
    expect(rangeParams(Object.keys(lastOrderFilters() ?? {}))).toEqual([]);
    const shared = shareLinkParams(filterSetShare("link"));
    expect(rangeParams([...shared.keys()])).toEqual([]);
  },
);

it.each([
  ["trades", "orders", "amountMode=greater_than&amountMin=5"],
  ["orders", "trades", "quantityMode=gt&quantityMin=5"],
  // A bound of the kept list that its request does not carry.
  ["trades", "orders", "amountMode=greater_than&amountMin=5&quantityMax=9"],
  ["orders", "trades", "quantityMode=gt&quantityMin=5&amountMin=9"],
])(
  "keeps the %s page when the %s filters of %s are cleared",
  async (kept, cleared, query) => {
    const user = userEvent.setup();
    useOrdersMock.mockReturnValue(readyPageWithTotal([sampleOrder], 100));
    useTradesMock.mockReturnValue(readyPageWithTotal([sampleTrade], 100));
    const [keptFilters, clearedFilters] =
      kept === "trades"
        ? [lastTradeFilters, lastOrderFilters]
        : [lastOrderFilters, lastTradeFilters];
    const openTab = (name: string) =>
      user.click(
        screen.getByRole("tab", { name: new RegExp(`^${name}$`, "i") }),
      );
    renderOrders(`/orders?tab=${kept}&${query}`);
    await user.click(screen.getAllByRole("button", { name: "Next" })[0]);
    expect(keptFilters()?.offset).toBe(50);
    await openTab(cleared);
    expect(rangeParams(Object.keys(clearedFilters() ?? {}))).not.toEqual([]);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(rangeParams(Object.keys(clearedFilters() ?? {}))).toEqual([]);
    expect(keptFilters()?.offset).toBe(50);
    await openTab(kept);
    expect(keptFilters()?.offset).toBe(50);
    const shared = shareLinkParams(filterSetShare("link"));
    expect(rangeParams([...shared.keys()])).toEqual([]);
  },
);

it("clears an Orders range that has no chip with the others", async () => {
  const user = userEvent.setup();
  renderOrders(
    "/orders?amountMode=less_than&priceMode=greater_than&priceMin=5",
  );
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  expect(
    within(screen.getByRole("dialog")).getByRole("combobox", {
      name: "Amount",
    }),
  ).toHaveTextContent("Greater than");
});

it.each([
  ["quantity", "Qty", "lt", "Less than"],
  ["price", "Price", "lt", "Less than"],
  ["lockPrice", "Order lock price", "lt", "Less than"],
  ["quantity", "Qty", "lte", "At most"],
])("sends the Trades %s operand of %s %s", async (key, name, mode, label) => {
  const user = userEvent.setup();
  renderOrders("/orders?tab=trades");
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  await setAdvancedRange(user, name, new RegExp(label), "10");
  await applyAdvancedFilters(user);
  expect(lastTradeFilters()).toMatchObject({
    [key + "Mode"]: mode,
    [key + "Max"]: "10",
  });
  expect(lastTradeFilters()).not.toHaveProperty(key + "Min");
  expect(screen.getByText(`${name}: ${label} 10`)).toBeVisible();
});

it.each([
  ["quantity", "Qty", "lt", "Less than", "10", "20"],
  ["price", "Price", "lt", "Less than", "10", "20"],
  ["lockPrice", "Order lock price", "lt", "Less than", "10", "20"],
  ["at", "Time", "before", "before", "2026-01-01T12:00", "2026-01-02T12:00"],
])(
  "sends and shows the same Trades %s bound after between",
  async (key, name, mode, label, min, max) => {
    const user = userEvent.setup();
    renderOrders("/orders?tab=trades");
    await user.click(screen.getByRole("button", { name: /more filters/i }));
    await setAdvancedRange(user, name, /between/i, min, max);
    await setAdvancedRange(user, name, new RegExp(label));
    await applyAdvancedFilters(user);
    expect(lastTradeFilters()).toMatchObject({
      [key + "Mode"]: mode,
      [key + "Max"]: key === "at" ? new Date(min).toISOString() : min,
    });
    expect(lastTradeFilters()).not.toHaveProperty(key + "Min");
    const field = key === "at" ? "Submitted" : name;
    expect(screen.getByText(`${field}: ${label} ${min}`)).toBeVisible();
  },
);

it.each([
  "account=desk&status=submitted,accepted,committed,partially_filled&source=api&side=sell&amountMode=greater_than&amountMin=2",
  "tab=trades&baseAsset=BTC&side=buy&source=mcp&priceMode=gt&priceMin=1",
])("reopens the Orders share link for %s", (query) => {
  reopenFilterLink(renderOrders, "/orders?" + query, "link");
});

it.each(["orders", "trades"])(
  "leaves refused side unselected on %s",
  async (tab) => {
    const user = userEvent.setup();
    renderOrders("/orders?tab=" + tab + "&side=bad");
    await confirmRefusedSegment(user, "Side", "All sides");
  },
);

it("leaves refused order status unselected in quick filters", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?status=bad");
  await confirmRefusedSegment(user, "Orders", "All");
});

it("leaves refused order status unselected in advanced filters", async () => {
  const user = userEvent.setup();
  renderOrders("/orders?status=bad");
  await user.click(screen.getByRole("button", { name: /more filters/i }));
  const dialog = within(screen.getByRole("dialog", { name: /more filters/i }));
  expect(dialog.queryAllByRole("checkbox", { checked: true })).toHaveLength(0);
  await user.click(dialog.getAllByRole("button", { name: "Select all" })[0]);
  await user.click(
    dialog.getByRole("button", { name: /apply advanced filter/i }),
  );
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  expect(useOrdersMock.mock.lastCall?.[1]).toBe(true);
});

it.each(["orders", "trades"])(
  "clears a refused source on %s by choosing All sources",
  async (tab) => {
    const user = userEvent.setup();
    renderOrders("/orders?tab=" + tab + "&source=bad");
    const poll = tab === "orders" ? useOrdersMock : useTradesMock;
    expect(poll.mock.lastCall?.[1]).toBe(false);
    const source = screen.getByRole("combobox", { name: "Source" });
    expect(source.textContent).toBe("");
    await user.click(source);
    await user.click(screen.getByRole("option", { name: "All sources" }));
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(poll.mock.lastCall?.[1]).toBe(true);
    expect(poll.mock.lastCall?.[0]?.source).toBeUndefined();
  },
);
