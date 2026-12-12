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

import type * as PageStatesModule from "@/components/PageStates";
import { act, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Overview } from "@/api/types";
import { useMcpAccess } from "@/api/useMcpAccess";
import type { AuthContextValue } from "@/framework/auth/auth-context";
import { registerWidget } from "@/framework/registries/widgets";
import { Dashboard } from "@/pages/Dashboard";
import { registerOfficerDefaults } from "@/register";
import { limitedAccountVisibility, renderWithApi } from "@/test/apiClient";

vi.mock("@/api/useMcpAccess", () => ({ useMcpAccess: vi.fn() }));
vi.mock("@/api/useAudit", () => ({
  useAudit: () => ({
    load: { state: "ready", data: [], error: null },
    reload: vi.fn(),
  }),
}));
vi.mock("@/api/useMarketData", () => ({
  useMarketData: () => ({
    load: { state: "loading", data: null, error: null },
    reload: vi.fn(),
  }),
}));
vi.mock("@/api/useTrading", () => ({
  useTrading: () => ({
    load: { state: "loading", data: null, error: null },
    reload: vi.fn(),
  }),
}));
vi.mock("@/components/Page", () => ({
  Page: ({
    actions,
    children,
  }: {
    actions: React.ReactNode;
    children: React.ReactNode;
  }) => (
    <main>
      {actions}
      {children}
    </main>
  ),
}));
vi.mock("@/components/PageStates", async (importOriginal) => ({
  ...(await importOriginal<typeof PageStatesModule>()),
  ErrorState: () => <div data-testid="error-state" />,
  TableSkeleton: () => <div data-testid="table-skeleton" />,
}));

const useMcpAccessMock = vi.mocked(useMcpAccess);
const fetchOverview = vi.fn();
const mcpResult = {
  load: {
    state: "ready",
    data: [
      {
        name: "list_orders",
        title: "List orders",
        agentDescription: "List orders",
        mutating: false,
        protective: false,
        implemented: true,
        enabled: true,
      },
    ],
    error: null,
  },
  reload: vi.fn(),
  publish: vi.fn(),
} satisfies ReturnType<typeof useMcpAccess>;
const overview: Overview = {
  counts: {
    accounts: 0,
    accountsActive: 0,
    groups: 0,
    groupsActive: 0,
    limits: 0,
    ordersActive: 0,
    ordersToday: 0,
    ordersTotal: 0,
  },
  activity: [],
};

function renderDashboard(auth?: Partial<AuthContextValue>) {
  return renderWithApi(
    <MemoryRouter>
      <Dashboard />
    </MemoryRouter>,
    { auth, api: { fetchOverview } },
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  fetchOverview.mockResolvedValue(overview);
  registerOfficerDefaults(["dashboard"]);
  useMcpAccessMock.mockReturnValue(mcpResult);
});

describe("Dashboard first load", () => {
  it("keeps the independent audit widget while the overview is loading", () => {
    fetchOverview.mockReturnValue(new Promise(() => {}));

    renderDashboard();

    expect(screen.getByTestId("table-skeleton")).toBeInTheDocument();
    expect(screen.getByText("Recent audit")).toBeInTheDocument();
  });

  it("keeps the independent audit widget when the overview fails", async () => {
    fetchOverview.mockRejectedValue(new Error("offline"));

    renderDashboard();

    expect(await screen.findByTestId("error-state")).toBeInTheDocument();
    expect(screen.getByText("Recent audit")).toBeInTheDocument();
  });

  it("renders the audit and trading connection cards with the ready overview", async () => {
    renderDashboard();

    expect(await screen.findByText("Trading connections")).toBeInTheDocument();
    expect(screen.getByText("Recent audit")).toBeInTheDocument();
    expect(fetchOverview).toHaveBeenCalledWith(expect.any(AbortSignal));
  });

  it("shows status cards in registry order without polling the overview when visibility is limited", async () => {
    await act(async () => {
      renderDashboard({ visibility: limitedAccountVisibility });
    });

    const titles = screen.getAllByText(
      /^(MCP access|Trading connections|Market data)$/,
    );
    expect(titles.map((title) => title.textContent)).toEqual([
      "MCP access",
      "Trading connections",
      "Market data",
    ]);
    expect(fetchOverview).not.toHaveBeenCalled();
    expect(screen.queryByTestId("table-skeleton")).toBeNull();
    expect(screen.queryByTestId("error-state")).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Refresh dashboard" }),
    ).toBeNull();
    expect(screen.queryByText("Recent audit")).toBeNull();
  });

  it("neither renders nor polls for overview widgets denied by the host", async () => {
    registerWidget({
      id: "counts-row",
      order: 10,
      permission: "counts.read",
      Component: () => <div data-testid="overview-counts" />,
    });
    registerWidget({
      id: "activity-columns",
      order: 40,
      permission: "activity.read",
      Component: () => <div data-testid="overview-activity" />,
    });

    await act(async () => {
      renderDashboard({ hasPermission: () => false });
    });
    expect(fetchOverview).not.toHaveBeenCalled();
    expect(screen.queryByTestId("overview-counts")).toBeNull();
    expect(screen.queryByTestId("overview-activity")).toBeNull();

    renderDashboard({ hasPermission: (right) => right === "counts.read" });
    expect(await screen.findByTestId("overview-counts")).toBeInTheDocument();
    expect(fetchOverview).toHaveBeenCalledWith(expect.any(AbortSignal));
    expect(screen.queryByTestId("overview-activity")).toBeNull();
  });

  it("marks nested MCP data stale while the overview stays healthy", async () => {
    useMcpAccessMock.mockReturnValue({
      ...mcpResult,
      load: { ...mcpResult.load, error: "MCP refresh failed" },
    });

    renderDashboard();

    expect(await screen.findByText("list_orders")).toBeInTheDocument();
    expect(screen.getByText("Stale data")).toBeInTheDocument();
  });

  it("tells read-only, mutating and protective MCP chips apart", async () => {
    const command = (name: string, mutating: boolean, protective: boolean) => ({
      name,
      title: name,
      agentDescription: name,
      mutating,
      protective,
      implemented: true,
      enabled: true,
    });
    useMcpAccessMock.mockReturnValue({
      ...mcpResult,
      load: {
        ...mcpResult.load,
        data: [
          command("list_orders", false, false),
          command("send_paper_order", true, false),
          command("send_live_order", true, true),
          command("set_alert_read", true, false),
        ],
      },
    });

    renderDashboard();

    const readOnly = await screen.findByText("list_orders");
    const paper = screen.getByText("send_paper_order");
    const protective = screen.getByText("send_live_order");
    const alert = screen.getByText("set_alert_read");
    const noneOf = (chip: HTMLElement, classes: string[]) => {
      for (const name of classes) expect(chip).not.toHaveClass(name);
    };
    const accent = [
      "border-[var(--danger)]",
      "bg-[var(--danger-dim)]",
      "text-[var(--danger)]",
      "border-[var(--warn)]",
      "bg-[var(--warn-dim)]",
      "text-[var(--warn)]",
    ];

    expect(readOnly).toHaveClass("text-muted-lt", "border-[var(--tag-border)]");
    noneOf(readOnly, ["text-text", ...accent]);
    for (const chip of [paper, alert]) {
      expect(chip).toHaveClass("text-text", "border-[var(--tag-border)]");
      noneOf(chip, ["text-muted-lt", ...accent]);
    }
    expect(protective).toHaveClass(
      "border-[var(--danger)]",
      "text-[var(--danger)]",
    );
    expect(protective).not.toHaveClass("text-text");
  });
});

describe("Dashboard under split rights", () => {
  it("neither requests nor renders the overview while its route is denied, keeping the status cards", async () => {
    await act(async () => {
      renderDashboard({ can: (id) => id !== "overview.get" });
    });

    expect(fetchOverview).not.toHaveBeenCalled();
    expect(
      screen.queryByRole("button", { name: "Refresh dashboard" }),
    ).toBeNull();
    expect(screen.queryByTestId("table-skeleton")).toBeNull();
    expect(screen.getByText("MCP access")).toBeInTheDocument();
    expect(screen.getByText("Trading connections")).toBeInTheDocument();
    expect(screen.getByText("Recent audit")).toBeInTheDocument();
  });

  it("drops the MCP card and its read while its route is denied, keeping the neighbour card and the overview", async () => {
    await act(async () => {
      renderDashboard({ can: (id) => id !== "mcp-access.list.get" });
    });

    expect(screen.queryByText("MCP access")).toBeNull();
    expect(useMcpAccessMock).toHaveBeenLastCalledWith(false);
    expect(screen.getByText("Trading connections")).toBeInTheDocument();
    expect(fetchOverview).toHaveBeenCalledWith(expect.any(AbortSignal));
  });

  it("drops the audit strip while its route is denied, keeping the cards", async () => {
    await act(async () => {
      renderDashboard({ can: (id) => id !== "audit.list.get" });
    });

    expect(screen.queryByText("Recent audit")).toBeNull();
    expect(screen.getByText("MCP access")).toBeInTheDocument();
    expect(screen.getByText("Trading connections")).toBeInTheDocument();
  });
});
