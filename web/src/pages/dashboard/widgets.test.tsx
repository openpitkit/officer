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

import type * as DashboardModule from "@/components/dashboard";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type {
  AuditEntry,
  MarketDataInstance,
  MarketDataInstrument,
  MarketDataStatus,
  McpCommand,
  Overview,
  TradingConnection,
  TradingSnapshot,
} from "@/api/types";
import { useAudit } from "@/api/useAudit";
import { useMarketData } from "@/api/useMarketData";
import { useMcpAccess } from "@/api/useMcpAccess";
import type { LoadState } from "@/api/usePolling";
import { useTrading } from "@/api/useTrading";
import {
  DashboardItemChips,
  DashboardSourceError,
  DashboardSourceRow,
  DashboardStatusCard,
  type DashboardItemChipsProps,
  type DashboardSourceErrorProps,
  type DashboardSourceRowProps,
  type DashboardStatusCardProps,
} from "@/components/dashboard";
import { setAccountScope } from "@/lib/accountScope";
import { renderWithApi as render } from "@/test/apiClient";
import {
  AuditStrip,
  CountsRow,
  MarketDataCard,
  McpAccessCard,
  TradingConnectionsCard,
} from "@/pages/dashboard/widgets";

vi.mock("@/api/useAudit", () => ({ useAudit: vi.fn() }));
vi.mock("@/api/useMarketData", () => ({ useMarketData: vi.fn() }));
vi.mock("@/api/useMcpAccess", () => ({ useMcpAccess: vi.fn() }));
vi.mock("@/api/useTrading", () => ({ useTrading: vi.fn() }));
// Spies that render the real widgets: the market data cases read the
// rendered card, the trading cases read what the page passes.
vi.mock("@/components/dashboard", async (importOriginal) => {
  const actual = await importOriginal<typeof DashboardModule>();
  return {
    ...actual,
    DashboardItemChips: vi.fn(actual.DashboardItemChips),
    DashboardSourceError: vi.fn(actual.DashboardSourceError),
    DashboardSourceRow: vi.fn(actual.DashboardSourceRow),
    DashboardStatusCard: vi.fn(actual.DashboardStatusCard),
  };
});

const useMarketDataMock = vi.mocked(useMarketData);
const useTradingMock = vi.mocked(useTrading);

function instrument(
  symbol: string,
  fields: Partial<MarketDataInstrument> = {},
): MarketDataInstrument {
  return {
    instanceId: "feed",
    externalSymbol: symbol,
    baseAsset: symbol,
    quoteAsset: "USD",
    manualPrice: "",
    enabled: true,
    syntheticInverse: false,
    stale: false,
    ...fields,
  };
}

function instance(
  id: string,
  fields: Partial<MarketDataInstance> = {},
): MarketDataInstance {
  return {
    id,
    provider: "alpaca",
    label: id,
    enabled: true,
    state: "running",
    verifiesSymbols: false,
    searchesSymbols: false,
    instruments: [],
    diagnostics: [],
    ...fields,
  };
}

function marketData(
  instances: MarketDataInstance[],
  restartRequired = false,
): MarketDataStatus {
  return { providers: [], instances, freshnessSeconds: 30, restartRequired };
}

function renderMarketDataCard(data: MarketDataStatus) {
  useMarketDataMock.mockReturnValue({
    load: { state: "ready", data, error: null },
    reload: vi.fn(),
  });
  return render(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<MarketDataCard />} />
        <Route path="/market-data" element={<p>market data page</p>} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("MarketDataCard", () => {
  it("says no source is enabled and hides disabled sources", () => {
    renderMarketDataCard(
      marketData([instance("Off feed", { enabled: false })]),
    );

    expect(screen.getByText("Market data")).toBeInTheDocument();
    expect(screen.getByText("No sources enabled")).toBeInTheDocument();
    expect(screen.queryByText("Off feed")).not.toBeInTheDocument();
  });

  it("clips a source error and otherwise names its latest diagnostic", () => {
    const diagnostic = {
      level: "error" as const,
      code: "auth",
      kind: "auth",
      detail: "",
      actions: [],
      at: "2026-10-05T00:00:00Z",
    };
    renderMarketDataCard(
      marketData([
        instance("Feed A", { state: "error", error: "e".repeat(45) }),
        instance("Feed B", {
          state: "error",
          diagnostics: [
            { ...diagnostic, title: "Old" },
            { ...diagnostic, title: "Key rejected" },
          ],
        }),
      ]),
    );

    expect(
      screen.getByText(`Error Feed A: ${"e".repeat(40)}…`),
    ).toBeInTheDocument();
    expect(screen.getByText("Error Feed B - Key rejected")).toBeInTheDocument();
  });

  it("marks a pending source and the required restart", () => {
    renderMarketDataCard(
      marketData([instance("Feed A", { state: "pending" })], true),
    );

    expect(screen.getByText("Restart needed")).toBeInTheDocument();
    expect(screen.getByText("Feed A - Not applied")).toBeInTheDocument();
  });

  it("shows healthy instruments up to the limit and counts the rest", () => {
    renderMarketDataCard(
      marketData([
        instance("Feed A", {
          instruments: [
            instrument("AAA"),
            instrument("BBB"),
            instrument("CCC"),
            instrument("DDD"),
            instrument("EEE"),
            instrument("OFF", { enabled: false }),
          ],
          diagnostics: [
            {
              level: "warn",
              code: "gap",
              kind: "gap",
              title: "Gap",
              detail: "",
              actions: [],
              at: "2026-10-05T00:00:00Z",
            },
          ],
        }),
      ]),
    );

    expect(screen.getByText("Feed A")).toBeInTheDocument();
    expect(screen.getByText("AAA/USD")).toHaveClass("text-[var(--ok)]");
    expect(screen.getByText("CCC/USD")).toBeInTheDocument();
    expect(screen.queryByText("DDD/USD")).not.toBeInTheDocument();
    expect(screen.queryByText("OFF/USD")).not.toBeInTheDocument();
    expect(screen.getByText("+2 OK")).toBeInTheDocument();
    expect(screen.getByText("1 issue(s)")).toBeInTheDocument();
  });

  it("caps stale instruments across sources and counts the rest", () => {
    const stale = (symbol: string) => instrument(symbol, { stale: true });
    renderMarketDataCard(
      marketData([
        instance("Feed A", {
          instruments: [stale("S1"), stale("S2"), stale("S3")],
        }),
        instance("Feed B", {
          instruments: [stale("S4"), stale("S5"), stale("S6")],
        }),
      ]),
    );

    expect(screen.getByText("S1/USD")).toHaveClass("text-[var(--warn)]");
    expect(screen.getByText("S4/USD")).toBeInTheDocument();
    expect(screen.queryByText("S5/USD")).not.toBeInTheDocument();
    expect(screen.getByText("+2 stale")).toBeInTheDocument();
  });

  it("shows manual instruments as neutral and never as stale", () => {
    renderMarketDataCard(
      marketData([
        instance("Manual", {
          provider: "byo",
          instruments: [instrument("MAN", { stale: true })],
        }),
      ]),
    );

    expect(screen.getByText("MAN/USD")).toHaveClass("text-muted-lt");
    expect(screen.queryByText(/stale/)).not.toBeInTheDocument();
  });

  it("opens the market data page", async () => {
    renderMarketDataCard(marketData([]));

    await userEvent.click(screen.getByRole("button"));

    expect(screen.getByText("market data page")).toBeInTheDocument();
  });
});

function command(name: string, fields: Partial<McpCommand> = {}): McpCommand {
  return {
    name,
    title: `${name} from the host`,
    agentDescription: "",
    mutating: false,
    protective: false,
    implemented: true,
    enabled: true,
    ...fields,
  };
}

const changes = { mutating: true };
const dangerous = { mutating: true, protective: true };

function renderMcpCard(load: LoadState<McpCommand[]>) {
  vi.mocked(useMcpAccess).mockReturnValue({
    load,
    reload: vi.fn(),
    publish: vi.fn(),
  });
  return render(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<McpAccessCard />} />
        <Route path="/mcp-access" element={<p>mcp access page</p>} />
      </Routes>
    </MemoryRouter>,
  );
}

const readyMcp = (...data: McpCommand[]) => ({
  state: "ready" as const,
  data,
  error: null,
});

describe("McpAccessCard", () => {
  const disclosure = () => screen.queryByRole("button", { name: /MCP access/ });

  it("counts the enabled commands and those that change data, leaving out operator-only ones", () => {
    renderMcpCard(
      readyMcp(
        command("list_orders"),
        command("cancel", dangerous),
        command("send_paper_order", changes),
        command("create_account", dangerous),
        command("delete_account", { ...dangerous, enabled: false }),
      ),
    );

    expect(screen.getByText(/^4 enabled/)).toBeInTheDocument();
    expect(screen.getByText("2 change data")).toHaveClass(
      "font-semibold",
      "text-[var(--warn)]",
    );
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("does not highlight that nothing changes data", () => {
    renderMcpCard(
      readyMcp(command("list_orders"), command("create_account", dangerous)),
    );

    expect(screen.getByText("0 change data")).not.toHaveClass(
      "text-[var(--warn)]",
    );
  });

  it("says in red that real trading is allowed", () => {
    renderMcpCard(readyMcp(command("send_live_order", dangerous)));

    expect(disclosure()).toHaveTextContent(
      "Paper trading: off · Real trading: allowed",
    );
    expect(screen.getByText("allowed")).toHaveClass(
      "font-semibold",
      "text-[var(--danger)]",
    );
  });

  it("says calmly that paper trading is allowed and real trading is off", () => {
    renderMcpCard(
      readyMcp(
        command("send_paper_order", changes),
        command("send_live_order", { ...dangerous, enabled: false }),
      ),
    );

    expect(disclosure()).toHaveTextContent(
      "Paper trading: allowed · Real trading: off",
    );
    expect(screen.getByText("allowed")).toHaveClass("font-semibold");
    expect(screen.getByText("allowed")).not.toHaveClass("text-[var(--danger)]");
    expect(screen.getByText("off")).toHaveClass("text-muted-lt");
  });

  it("does not say that trading is off while a host's own command may trade", () => {
    renderMcpCard(
      readyMcp(
        command("desk_flatten", changes),
        command("send_live_order", { ...dangerous, enabled: false }),
      ),
    );

    expect(disclosure()).toHaveTextContent(/1 enabled · 1 changes data$/);
  });

  it("still says that paper trading is allowed beside a host's own command", () => {
    renderMcpCard(
      readyMcp(
        command("desk_flatten", changes),
        command("send_paper_order", changes),
      ),
    );

    expect(disclosure()).toHaveTextContent(
      /2 change data · Paper trading: allowed$/,
    );
  });

  // Each piece wraps whole, so a separator outside one may get its own line.
  it("ends every piece but the last with its separator", () => {
    renderMcpCard(readyMcp(command("cancel", changes)));

    expect(screen.getByText("1 enabled ·")).toBeInTheDocument();
    expect(screen.getByText("1 changes data").parentElement).toHaveTextContent(
      /^1 changes data ·$/,
    );
    expect(
      screen
        .getAllByText("off")
        .map((state) => state.parentElement?.textContent),
    ).toEqual(["Paper trading: off\u00a0·", "Real trading: off"]);
  });

  it("opens the phrases of the enabled commands by group, seen and changed apart", async () => {
    const user = userEvent.setup();
    renderMcpCard(
      readyMcp(
        command("desk_flatten", changes),
        command("send_live_order", dangerous),
        command("send_paper_order", changes),
        command("list_orders"),
        command("create_account", dangerous),
        command("health"),
        command("delete_account", { ...dangerous, enabled: false }),
      ),
    );
    expect(disclosure()).toHaveAttribute("aria-expanded", "false");
    expect(disclosure()).not.toHaveAttribute("aria-controls");

    await user.click(disclosure()!);

    expect(disclosure()).toHaveAttribute("aria-expanded", "true");
    const table = screen.getByRole("table", { name: "MCP access" });
    expect(disclosure()).toHaveAttribute("aria-controls", table.id);
    const rows = within(table)
      .getAllByRole("row")
      .map((row) =>
        [...(row as HTMLTableRowElement).cells].map((cell) => {
          const phrases = within(cell).queryAllByRole("listitem");
          return phrases.length > 0
            ? phrases.map((phrase) => phrase.textContent)
            : cell.textContent;
        }),
      );
    expect(rows).toEqual([
      ["Area", "Agent can see", "Agent can change"],
      ["Accounts and groups", "-", ["Create an accountoperator only"]],
      [
        "Orders and trades",
        ["List of orders"],
        ["Place an order on a paper account", "Place an order with real money"],
      ],
      ["Audit and service", ["Whether Officer is working"], "-"],
      ["Other commands", "-", ["desk_flatten from the host"]],
    ]);
    expect(screen.getByText("Place an order with real money")).toHaveClass(
      "text-[var(--danger)]",
    );
    expect(screen.getByText("Create an account")).toHaveClass("text-muted-lt");

    await user.click(disclosure()!);
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it.each<{ when: string; load: LoadState<McpCommand[]>; shows: string }>([
    {
      when: "while loading",
      load: { state: "loading", data: null, error: null },
      shows: "MCP access",
    },
    {
      when: "on an error",
      load: { state: "error", data: null, error: "offline" },
      shows: "offline",
    },
    {
      when: "with nothing enabled",
      load: readyMcp(command("cancel", { ...dangerous, enabled: false })),
      shows: "No commands enabled",
    },
  ])("has nothing to open $when, only the link", async ({ load, shows }) => {
    renderMcpCard(load);

    expect(screen.getByText(shows)).toBeInTheDocument();
    expect(disclosure()).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("link", { name: "All commands" }));
    expect(screen.getByText("mcp access page")).toBeInTheDocument();
  });

  it("keeps its table open under a stale mark", async () => {
    const user = userEvent.setup();
    renderMcpCard({ ...readyMcp(command("list_orders")), error: "offline" });

    await user.click(disclosure()!);

    expect(screen.getByText("Stale data")).toBeInTheDocument();
    expect(screen.getByText("List of orders")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "All commands" }),
    ).toBeInTheDocument();
  });
});

function connection(
  label: string,
  fields: Partial<TradingConnection> = {},
): TradingConnection {
  return {
    executionPolicy: false,
    id: label,
    provider: "alpaca",
    label,
    mode: "paper",
    enabled: true,
    venueIdentity: "",
    state: "running",
    secrets: { apiKey: true, apiSecret: true },
    instruments: [],
    access: [],
    diagnostics: [],
    feeAccount: "",
    ...fields,
  };
}

function tradingInstrument(
  symbol: string,
  enabled = true,
): TradingConnection["instruments"][number] {
  return {
    externalSymbol: symbol,
    baseAsset: symbol,
    quoteAsset: "USD",
    enabled,
  };
}

function tradingDiagnostic(
  title: string,
): TradingConnection["diagnostics"][number] {
  return {
    level: "error",
    code: "connection_error",
    kind: "provider",
    title,
    detail: "",
    actions: [],
    at: "2026-10-13T08:00:00Z",
  };
}

function renderTradingCard(connections: TradingConnection[]) {
  const data: TradingSnapshot = {
    providers: [],
    connections,
  };
  const load = { state: "ready" as const, data, error: null };
  useTradingMock.mockReturnValue({ load, reload: vi.fn() });
  render(
    <MemoryRouter>
      <TradingConnectionsCard />
    </MemoryRouter>,
  );
  return load;
}

function lastProps<P>(component: { mock: { calls: unknown[][] } }): P {
  const calls = component.mock.calls;
  expect(calls.length).toBeGreaterThan(0);
  return calls[calls.length - 1][0] as P;
}

describe("TradingConnectionsCard", () => {
  it("opens the trading connections page with the polled snapshot", () => {
    const load = renderTradingCard([]);

    expect(
      lastProps<DashboardStatusCardProps<TradingSnapshot>>(
        vi.mocked(DashboardStatusCard),
      ),
    ).toMatchObject({
      title: "Trading connections",
      to: "/trading-connections",
      load,
    });
  });

  it("says no connection is enabled and hides disabled connections", () => {
    renderTradingCard([connection("Off venue", { enabled: false })]);

    expect(screen.getByText("No connections enabled")).toBeInTheDocument();
    expect(vi.mocked(DashboardSourceRow)).not.toHaveBeenCalled();
  });

  it("passes a running connection's enabled instruments to the chips", () => {
    renderTradingCard([
      connection("Alpaca paper", {
        instruments: [
          tradingInstrument("AAA"),
          tradingInstrument("OFF", false),
          tradingInstrument("BBB"),
        ],
      }),
    ]);

    expect(
      lastProps<DashboardSourceRowProps>(vi.mocked(DashboardSourceRow)),
    ).toMatchObject({ label: "Alpaca paper" });
    expect(screen.getByText("Paper")).toBeInTheDocument();
    expect(screen.getByText("Running")).toHaveClass("text-[var(--ok)]");
    const chips = lastProps<DashboardItemChipsProps>(
      vi.mocked(DashboardItemChips),
    );
    expect(chips).toMatchObject({
      items: [
        { key: "AAA", text: "AAA/USD" },
        { key: "BBB", text: "BBB/USD" },
      ],
      variant: "neutral",
      limit: 3,
    });
    expect(chips.moreLabel(2)).toBe("+2 more");
    expect(vi.mocked(DashboardSourceError)).not.toHaveBeenCalled();
  });

  it("passes an unavailable connection's error to the error chip", () => {
    renderTradingCard([
      connection("Alpaca live", {
        mode: "live",
        state: "unavailable",
        error: "Venue offline",
        instruments: [tradingInstrument("AAA")],
      }),
    ]);

    expect(screen.getByText("Live")).toBeInTheDocument();
    expect(
      lastProps<DashboardSourceErrorProps>(vi.mocked(DashboardSourceError)),
    ).toEqual({ title: "Unavailable", error: "Venue offline" });
    expect(screen.queryByText("Running")).not.toBeInTheDocument();
    expect(vi.mocked(DashboardItemChips)).not.toHaveBeenCalled();
  });

  it("passes an unavailable connection's latest diagnostic to the error chip", () => {
    renderTradingCard([
      connection("Alpaca live", {
        state: "unavailable",
        error: "Venue offline",
        diagnostics: [tradingDiagnostic("Old"), tradingDiagnostic("Latest")],
      }),
    ]);

    expect(
      lastProps<DashboardSourceErrorProps>(vi.mocked(DashboardSourceError)),
    ).toEqual({
      title: "Unavailable",
      error: "Venue offline",
      diagnostic: "Latest",
    });
  });

  it("passes a degraded connection's error and latest diagnostic to the warn chip", () => {
    renderTradingCard([
      connection("Alpaca paper", {
        state: "degraded",
        error: "Trade updates refused",
        instruments: [tradingInstrument("AAA")],
        diagnostics: [tradingDiagnostic("Old"), tradingDiagnostic("Latest")],
      }),
    ]);

    expect(
      lastProps<DashboardSourceErrorProps>(vi.mocked(DashboardSourceError)),
    ).toEqual({
      variant: "warn",
      title: "Degraded",
      error: "Trade updates refused",
      diagnostic: "Latest",
    });
    expect(screen.queryByText("Running")).not.toBeInTheDocument();
    expect(vi.mocked(DashboardItemChips)).not.toHaveBeenCalled();
  });

  it("counts a running connection's diagnostics without nesting a panel in the card", () => {
    const consoleError = vi.spyOn(console, "error");
    try {
      renderTradingCard([
        connection("Alpaca paper", {
          instruments: [tradingInstrument("AAA")],
          diagnostics: [tradingDiagnostic("Gap"), tradingDiagnostic("Lag")],
        }),
      ]);

      expect(screen.getByText("Running")).toHaveClass("text-[var(--ok)]");
      expect(screen.getByText("2 issue(s)")).toBeInTheDocument();
      expect(
        screen.queryByRole("region", { name: "Problems" }),
      ).not.toBeInTheDocument();
      expect(
        consoleError.mock.calls.filter((args) =>
          String(args[0]).includes("cannot be a descendant of"),
        ),
      ).toEqual([]);
    } finally {
      consoleError.mockRestore();
    }
  });

  it("warns about an enabled connection that is stopped", () => {
    renderTradingCard([
      connection("Alpaca paper", {
        state: "stopped",
        instruments: [tradingInstrument("AAA")],
      }),
    ]);

    expect(screen.getByText("Paper")).toBeInTheDocument();
    expect(screen.getByText("Stopped")).toHaveClass("text-[var(--warn)]");
    expect(vi.mocked(DashboardItemChips)).not.toHaveBeenCalled();
    expect(vi.mocked(DashboardSourceError)).not.toHaveBeenCalled();
  });
});

const counts: Overview["counts"] = {
  accounts: 3,
  accountsActive: 2,
  groups: 2,
  groupsActive: 1,
  limits: 4,
  ordersActive: 5,
  ordersToday: 6,
  ordersTotal: 7,
};

const auditEntry: AuditEntry = {
  id: "aud-1",
  at: "2026-10-14T00:00:00Z",
  actor: "operator",
  actorTitle: "Operator",
  action: "set_limit",
  account: "main",
  accountTitle: "Main desk",
  group: "",
  detail: {
    text: "set the order rate limit",
    code: "",
    params: {},
    fields: [],
  },
  source: "panel",
};

/** Render the counts row and return its tile grid. */
function renderCountsRow(): HTMLElement {
  render(
    <MemoryRouter>
      <CountsRow counts={counts} activity={[]} />
    </MemoryRouter>,
  );
  const grid = screen.getByText("Orders").closest("button")?.parentElement;
  if (!grid) {
    throw new Error("counts grid not found");
  }
  return grid;
}

function renderAuditStrip() {
  vi.mocked(useAudit).mockReturnValue({
    load: { state: "ready", data: [auditEntry], error: null },
    reload: vi.fn(),
  });
  render(
    <MemoryRouter>
      <AuditStrip />
    </MemoryRouter>,
  );
}

describe("Dashboard widgets with accounts shown", () => {
  it("shows the accounts and groups tiles beside orders", () => {
    const grid = renderCountsRow();

    expect(screen.getByText("Accounts")).toBeInTheDocument();
    expect(screen.getByText("Groups")).toBeInTheDocument();
    expect(grid).toHaveClass("grid-cols-3");
  });

  it("names the account of an audit row", () => {
    renderAuditStrip();

    expect(screen.getByText("Main desk")).toBeInTheDocument();
    expect(screen.getByText("set the order rate limit")).toBeInTheDocument();
  });
});

describe("Dashboard widgets with accounts hidden", () => {
  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
  });

  it("shows only the orders tile across the row", () => {
    const grid = renderCountsRow();

    expect(screen.queryByText("Accounts")).toBeNull();
    expect(screen.queryByText("Groups")).toBeNull();
    expect(grid.children).toHaveLength(1);
    expect(grid).toHaveClass("grid-cols-1");
  });

  it("shows an audit row without its account", () => {
    renderAuditStrip();

    expect(screen.queryByText("Main desk")).toBeNull();
    expect(screen.getByText("set the order rate limit")).toBeInTheDocument();
  });
});

describe("Dashboard cards under split rights", () => {
  const ready = <T,>(data: T) => ({
    load: { state: "ready" as const, data, error: null },
    reload: vi.fn(),
  });

  it("drops the market-data card and its read while its route is denied", () => {
    useMarketDataMock.mockReturnValue(ready(marketData([])));
    const { container } = render(
      <MemoryRouter>
        <MarketDataCard />
      </MemoryRouter>,
      { auth: { can: (id) => id !== "market-data.list.get" } },
    );

    expect(useMarketDataMock).toHaveBeenLastCalledWith(false);
    expect(screen.queryByText("Market data")).not.toBeInTheDocument();
    expect(container).toBeEmptyDOMElement();
  });

  it("drops the trading card and its read while its route is denied", () => {
    useTradingMock.mockReturnValue(ready({ providers: [], connections: [] }));
    const { container } = render(
      <MemoryRouter>
        <TradingConnectionsCard />
      </MemoryRouter>,
      { auth: { can: (id) => id !== "trading.list.get" } },
    );

    expect(useTradingMock).toHaveBeenLastCalledWith(false);
    expect(container).toBeEmptyDOMElement();
  });

  it("drops the audit strip and its read while its route is denied", () => {
    vi.mocked(useAudit).mockReturnValue(ready([auditEntry]));
    const { container } = render(
      <MemoryRouter>
        <AuditStrip />
      </MemoryRouter>,
      { auth: { can: (id) => id !== "audit.list.get" } },
    );

    expect(vi.mocked(useAudit).mock.lastCall?.[4]).toBe(false);
    expect(screen.queryByText("set the order rate limit")).toBeNull();
    expect(container).toBeEmptyDOMElement();
  });

  it("keeps a card whose own route is allowed while a neighbour route is denied", () => {
    useMarketDataMock.mockReturnValue(ready(marketData([])));
    render(
      <MemoryRouter>
        <MarketDataCard />
      </MemoryRouter>,
      { auth: { can: (id) => id !== "trading.list.get" } },
    );

    expect(useMarketDataMock).toHaveBeenLastCalledWith(true);
    expect(screen.getByText("Market data")).toBeInTheDocument();
  });
});
