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

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  limitedAccountVisibility,
  renderWithApi as render,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import {
  filterSetShare,
  shareLinkParams,
  skeletonColumns,
  reopenFilterLink,
} from "@/test/pageHelpers";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { AuditActionGroup, AuditEntry, PagedResult } from "@/api/types";
import type { PollingResult } from "@/api/usePolling";
import type { AuditFilter } from "@/framework";
import { SidebarProvider } from "@/components/SidebarContext";
import { badgeVariants } from "@/components/ui/badge";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { Audit } from "@/pages/Audit";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";

vi.mock("@/api/useAudit", () => ({
  useAuditPage: vi.fn(),
  useAuditActions: vi.fn(),
}));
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
import { useAuditActions, useAuditPage } from "@/api/useAudit";

const useAuditPageMock = vi.mocked(useAuditPage);
const useAuditActionsMock = vi.mocked(useAuditActions);

const proto = window.HTMLElement.prototype as HTMLElement & {
  hasPointerCapture?: (pointerId: number) => boolean;
  setPointerCapture?: (pointerId: number) => void;
};
proto.hasPointerCapture = () => false;
proto.setPointerCapture = () => {};
proto.scrollIntoView = () => {};

function ready<T>(data: T): PollingResult<T> {
  return { load: { state: "ready", data, error: null }, reload: vi.fn() };
}

const ACTION_GROUPS: AuditActionGroup[] = [
  { category: "control", actions: ["block", "unblock", "set_limit"] },
  { category: "trading", actions: ["submit_order", "execution_report"] },
];

function auditPage(
  items: AuditEntry[],
  total = items.length,
): PollingResult<PagedResult<AuditEntry>> {
  return ready({ items, total });
}

const sampleEntry: AuditEntry = {
  id: "aud-alpha-000000000001",
  at: "2026-06-24T00:00:00Z",
  actor: "operator",
  actorTitle: "Operator",
  action: "block",
  account: "desk-alpha",
  accountTitle: "Desk Alpha",
  group: "",
  detail: { text: "blocked desk-alpha", code: "", params: {}, fields: [] },
  source: "panel",
};

function lastAuditFilter(): AuditFilter | undefined {
  const calls = useAuditPageMock.mock.calls;
  return calls[calls.length - 1]?.[0];
}

function renderAudit(
  initialEntry = "/audit",
  options: RenderWithApiOptions = {},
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
              <Audit />
            </SidebarProvider>
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    options,
  );
}

beforeEach(async () => {
  vi.clearAllMocks();
  await i18n.changeLanguage("en");
  useAuditActionsMock.mockReturnValue(ready<AuditActionGroup[]>(ACTION_GROUPS));
  useAuditPageMock.mockReturnValue(auditPage([sampleEntry]));
});

afterEach(() => {
  vi.useRealTimers();
});

describe("Audit default action filter", () => {
  it("sends the control category on first load", async () => {
    renderAudit();
    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({
        category: "control",
        actions: undefined,
      }),
    );
    expect(lastAuditFilter()?.category).toBe("control");
    expect(lastAuditFilter()?.actions).toBeUndefined();
  });

  it("sends an explicit IN once the operator narrows to a subset", async () => {
    renderAudit("/audit?actions=block,unblock");

    await waitFor(() => {
      const actions = lastAuditFilter()?.actions;
      expect(actions).toBeDefined();
      expect(actions).not.toContain("submit_order");
      expect(actions).toContain("block");
    });
  });

  it("restores the all-actions category from the deep link", async () => {
    renderAudit("/audit?category=all");

    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({
        category: "all",
        actions: undefined,
      }),
    );
    expect(lastAuditFilter()?.actions).toBeUndefined();
  });

  it("marks the default control category as an active action filter", async () => {
    renderAudit();

    expect(await screen.findByText("Active filters")).toBeInTheDocument();
  });

  it("does not mark show-all event types as an active filter", async () => {
    renderAudit("/audit?category=all");

    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({ category: "all" }),
    );
    expect(screen.queryByText("Active filters")).not.toBeInTheDocument();
  });

  it("lets explicit action filters override the category deep link", async () => {
    renderAudit("/audit?category=all&actions=block");

    await waitFor(() => expect(lastAuditFilter()?.actions).toEqual(["block"]));
    expect(lastAuditFilter()?.category).toBeUndefined();
  });
});

describe("Audit pager", () => {
  it("shows total pages and navigates by offset", async () => {
    const user = userEvent.setup();
    useAuditPageMock.mockReturnValue(auditPage([sampleEntry], 100));
    renderAudit();

    await waitFor(() =>
      expect(screen.getAllByText("Page 1 of 2").length).toBeGreaterThan(0),
    );

    const next = screen.getAllByRole("button", { name: "Next" })[0];
    expect(next).toBeEnabled();
    await user.click(next);

    await waitFor(() => expect(lastAuditFilter()?.offset).toBe(50));
  });

  it("hides the pager on a single page", async () => {
    useAuditPageMock.mockReturnValue(auditPage([sampleEntry]));
    renderAudit();

    expect(await screen.findByText("blocked desk-alpha")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Next" }),
    ).not.toBeInTheDocument();
  });
});

describe("Audit share filter set", () => {
  it("copies a deep link that encodes the active filters", async () => {
    const user = userEvent.setup();
    // Install the spy after userEvent.setup so its own clipboard stub does not
    // shadow it; the share button click uses fireEvent for the same reason.
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    renderAudit();
    expect(
      screen.getByRole("link", {
        name: "Video guide on YouTube: who changed what and why",
      }).nextElementSibling,
    ).toBe(
      screen.getByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    );

    await user.type(
      screen.getByPlaceholderText(/filter by account/i),
      "desk-alpha",
    );
    // fireEvent (not userEvent) so the user-event clipboard stub does not
    // shadow the writeText spy asserted below.
    fireEvent.click(
      screen.getByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    );

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const url = new URL(writeText.mock.calls[0][0]);
    expect(url.pathname).toBe("/audit");
    expect(url.searchParams.get("account")).toBe("desk-alpha");
    // The default control category stays out of the link.
    expect(url.searchParams.get("sort")).toBeNull();
    expect(url.searchParams.get("order")).toBeNull();
    expect(url.searchParams.get("category")).toBeNull();
    expect(url.searchParams.get("actions")).toBeNull();
  });

  it("restores the filter set from query params on mount", async () => {
    renderAudit("/audit?account=desk-alpha&actor=operator&source=mcp");

    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({
        account: "desk-alpha",
        actor: "operator",
        source: "mcp",
      }),
    );
  });

  it("round-trips the all-actions category in share links", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    renderAudit("/audit?category=all");

    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({ category: "all" }),
    );
    fireEvent.click(
      screen.getByRole("button", {
        name: /copy a link to the current filter set/i,
      }),
    );

    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const url = new URL(writeText.mock.calls[0][0]);
    expect(url.pathname).toBe("/audit");
    expect(url.searchParams.get("category")).toBe("all");
    expect(url.searchParams.get("actions")).toBeNull();
  });
});

describe("Audit empty state", () => {
  it("shows the empty state from an empty first page regardless of total", async () => {
    // Total is 0 for every keyset page now; the empty state must key off the
    // first page having no rows, not the total.
    useAuditPageMock.mockReturnValue(auditPage([]));
    renderAudit();

    expect(await screen.findByText("No audit entries")).toBeInTheDocument();
  });

  it("renders the table when the first page has rows", async () => {
    useAuditPageMock.mockReturnValue(auditPage([sampleEntry]));
    renderAudit();

    expect(await screen.findByText("blocked desk-alpha")).toBeInTheDocument();
    expect(screen.queryByText("No audit entries")).not.toBeInTheDocument();
  });
});

it("applies the menu above the table to the decimals of a detail", async () => {
  const user = userEvent.setup();
  useAuditPageMock.mockReturnValue(
    auditPage([
      {
        ...sampleEntry,
        action: "execution_report",
        detail: {
          text: "",
          code: "execution_report",
          params: {
            order: "ord-1.2345",
            account: "desk-alpha",
            base: "BTC",
            quote: "USD",
            qty: "1.98765",
            leavesQty: "0.5",
            status: "partially_filled",
            blocks: "0",
          },
          fields: [{ name: "preReportReserveQty", value: "2.98765" }],
        },
      },
    ]),
  );
  renderAudit();
  await user.click(
    await screen.findByRole("button", { name: "Decimals: all" }),
  );
  await user.click(screen.getByRole("menuitemradio", { name: "2" }));
  expect(
    screen.getByText(
      "Execution report for order ord-1.2345, account desk-alpha, BTC/USD: qty 1.98, remaining 0.50, Partially filled, blocks: 0 pre-report reserve=2.98",
    ),
  ).toBeVisible();
});

describe("Audit action tones", () => {
  it("marks drop-copy submissions as dangerous", async () => {
    useAuditPageMock.mockReturnValue(
      auditPage([
        {
          ...sampleEntry,
          action: "submit_drop_copy_order",
          detail: {
            text: "submitted unsigned drop-copy order",
            code: "",
            params: {},
            fields: [],
          },
        },
      ]),
    );
    renderAudit();

    const action = await screen.findByText("Drop-copy order");
    expect(action).toHaveClass(
      ...badgeVariants({ variant: "danger" }).split(" "),
    );
  });
});

it.each([
  ["panel", "Panel"],
  ["mcp", "MCP"],
] as const)(
  "uses a neutral badge for the %s audit source",
  async (source, label) => {
    useAuditPageMock.mockReturnValue(auditPage([{ ...sampleEntry, source }]));
    renderAudit();

    const table = await screen.findByRole("table");
    expect(within(table).getByText(label)).toHaveClass(
      badgeVariants({ variant: "neutral" }),
      { exact: true },
    );
  },
);

/** The account and group surfaces of the page, each null when absent. */
async function accountSurfaces(accountTitle: string) {
  const table = await screen.findByRole("table");
  return {
    column: within(table).queryByRole("columnheader", { name: "Account" }),
    cell: within(table).queryByText(accountTitle),
    "account field": screen.queryByPlaceholderText("Filter by account…"),
    "group field": screen.queryByPlaceholderText("Exact group code…"),
    "global toggle": screen.queryByRole("button", {
      name: /global account filter/i,
    }),
  };
}

/** Column count of the audit list's loading skeleton. */
function loadingSkeletonColumns(): number {
  useAuditPageMock.mockReturnValue({
    load: { state: "loading", data: null, error: null },
    reload: vi.fn(),
  });
  renderAudit();
  return skeletonColumns();
}

describe("Audit with accounts shown", () => {
  it("keeps an unlisted account local and accepts a server-listed account", async () => {
    const fetchAccounts = vi.fn().mockResolvedValue([{ code: "desk-alpha" }]);
    renderAudit("/audit", {
      auth: { visibility: limitedAccountVisibility },
      api: { fetchAccounts },
    });

    const input = screen.getByPlaceholderText("Filter by account…");
    const pin = screen.getByRole("button", { name: /global account filter/i });
    fireEvent.change(input, { target: { value: "desk-a" } });

    await waitFor(() => expect(lastAuditFilter()?.account).toBe("desk-a"));
    expect(fetchAccounts).toHaveBeenCalledWith(
      expect.objectContaining({ code: "desk-a" }),
      expect.any(AbortSignal),
    );
    expect(pin).toBeDisabled();

    fireEvent.change(input, { target: { value: "desk-alpha" } });
    expect(pin).toBeEnabled();
    fireEvent.click(pin);
    expect(pin).toHaveAttribute("aria-pressed", "true");
  });

  it("does not fetch account suggestions for an unrestricted draft", async () => {
    const fetchAccounts = vi.fn().mockResolvedValue([]);
    renderAudit("/audit", { api: { fetchAccounts } });
    fireEvent.change(screen.getByPlaceholderText("Filter by account…"), {
      target: { value: "desk-a" },
    });

    await waitFor(() => expect(lastAuditFilter()?.account).toBe("desk-a"));
    expect(fetchAccounts).not.toHaveBeenCalled();
  });

  it("shows the account column, account and group filters and global toggle", async () => {
    renderAudit();

    for (const [name, surface] of Object.entries(
      await accountSurfaces("Desk Alpha"),
    )) {
      expect(surface, name).not.toBeNull();
    }
  });

  it("sends URL account and group filters and keeps them in the share link", async () => {
    renderAudit("/audit?account=desk-alpha&group=desk-a");

    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({
        account: "desk-alpha",
        group: "desk-a",
      }),
    );
    const shared = shareLinkParams(filterSetShare("button"));
    expect(shared.get("account")).toBe("desk-alpha");
    expect(shared.get("group")).toBe("desk-a");
  });

  it("loads with a skeleton column per visible column", () => {
    expect(loadingSkeletonColumns()).toBe(7);
  });
});

describe("Audit with accounts hidden", () => {
  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
  });

  it("shows no account column, account or group filter, or global toggle", async () => {
    useAuditPageMock.mockReturnValue(
      auditPage([
        {
          ...sampleEntry,
          account: "main",
          accountTitle: "Main desk",
          detail: {
            text: "blocked the default account",
            code: "",
            params: {},
            fields: [],
          },
        },
      ]),
    );
    renderAudit();

    for (const [name, surface] of Object.entries(
      await accountSurfaces("Main desk"),
    )) {
      expect(surface, name).toBeNull();
    }
    expect(screen.getByText("blocked the default account")).toBeInTheDocument();
  });

  it("keeps URL account and group filters out of requests and the share link", async () => {
    renderAudit("/audit?account=desk-alpha&group=desk-a&actor=operator");

    await waitFor(() =>
      expect(lastAuditFilter()).toMatchObject({ actor: "operator" }),
    );
    for (const [filter] of useAuditPageMock.mock.calls) {
      expect(filter?.account).toBeUndefined();
      expect(filter?.group).toBeUndefined();
    }
    const shared = shareLinkParams(filterSetShare("button"));
    expect(shared.get("actor")).toBe("operator");
    expect(shared.has("account")).toBe(false);
    expect(shared.has("group")).toBe(false);
  });

  it("loads with a skeleton column per visible column", () => {
    expect(loadingSkeletonColumns()).toBe(6);
  });
});

describe("Audit under split rights", () => {
  const loading = {
    load: { state: "loading", data: null, error: null },
    reload: vi.fn(),
  } as const;

  it("sends no list request and shows no table, filters, pager or refresh while the list route is denied", () => {
    renderAudit("/audit", { auth: { can: (id) => id !== "audit.list.get" } });

    expect(useAuditPageMock.mock.lastCall?.[1]).toBe(false);
    expect(screen.queryByText("blocked desk-alpha")).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Filter by event type" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByPlaceholderText("Filter by account…"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("combobox", { name: "Page size" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Refresh" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("status", { busy: true }),
    ).not.toBeInTheDocument();
  });

  it("shows the table without the type filter or a skeleton while only the catalogue is denied", () => {
    useAuditActionsMock.mockReturnValue(loading);
    renderAudit("/audit", {
      auth: { can: (id) => id !== "audit.actions.get" },
    });

    expect(useAuditActionsMock.mock.lastCall?.[0]).toBe(false);
    expect(useAuditPageMock.mock.lastCall?.[1]).toBe(true);
    expect(screen.getByText("blocked desk-alpha")).toBeInTheDocument();
    expect(
      screen.queryByRole("status", { busy: true }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Filter by event type" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByPlaceholderText("Filter by account…"),
    ).toBeInTheDocument();
    expect(lastAuditFilter()).toMatchObject({
      category: "control",
      actions: undefined,
    });
  });

  it("still waits on an allowed catalogue before showing the table", () => {
    useAuditActionsMock.mockReturnValue(loading);
    renderAudit();

    expect(screen.queryByText("blocked desk-alpha")).not.toBeInTheDocument();
    expect(screen.getByRole("status", { busy: true })).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Filter by event type" }),
    ).toBeDisabled();
  });
});

it.each(["category=no", "atMode=eq"])(
  "blocks audit for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderAudit("/audit?" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(useAuditPageMock.mock.calls.at(-1)?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(useAuditPageMock.mock.calls.at(-1)?.[1]).toBe(true);
  },
);

it("leaves refused category unselected until Control plane is chosen", async () => {
  const user = userEvent.setup();
  renderAudit("/audit?category=bad");
  await user.click(
    screen.getByRole("button", { name: "Filter by event type" }),
  );
  expect(
    screen.queryAllByRole("menuitemcheckbox", { checked: true }),
  ).toHaveLength(0);
  await user.click(
    screen.getByRole("menuitemcheckbox", { name: "Control plane" }),
  );
  await user.keyboard("{Escape}");
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  expect(lastAuditFilter()?.category).toBe("control");
});

it("link recovery withholds sharing until reset", async () => {
  const user = userEvent.setup();
  renderAudit("/audit?category=bad");
  const share = () =>
    screen.queryByRole("button", {
      name: /copy a link to the current filter set/i,
    });
  expect(share()).toBeNull();
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(share()).toBeVisible();
});

it("keeps audit rows while typing time and clears time immediately", () => {
  useAuditPageMock.mockImplementation((_, enabled) =>
    enabled
      ? auditPage([sampleEntry])
      : {
          load: { state: "loading", data: null, error: null },
          reload: vi.fn(),
        },
  );
  const initial = "2026-01-01T12:00";
  renderAudit("/audit?atMode=before&atMax=" + initial);
  const field = screen.getByDisplayValue(initial);
  fireEvent.change(field, { target: { value: "2026-01-02T12:00" } });
  expect(screen.getByText("blocked desk-alpha")).toBeVisible();
  expect(lastAuditFilter()?.atMax).toBe(new Date(initial).toISOString());
  fireEvent.change(field, { target: { value: "" } });
  expect(useAuditPageMock.mock.lastCall?.[1]).toBe(true);
  expect(lastAuditFilter()?.atMax).toBeUndefined();
  expect(lastAuditFilter()?.atMode).toBeUndefined();
});

it("link recovery never polls with a refused time operand after reset", async () => {
  const user = userEvent.setup();
  renderAudit("/audit?atMode=bad&atMin=2026-01-01T12%3A00");
  expect(useAuditPageMock.mock.calls.at(-1)?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  await waitFor(() =>
    expect(useAuditPageMock.mock.calls.at(-1)?.[1]).toBe(true),
  );
  const first = useAuditPageMock.mock.calls.find(([, enabled]) => enabled);
  expect(first?.[0]?.atMode).toBeUndefined();
  expect(first?.[0]?.atMin).toBeUndefined();
});

it("lets Audit confirm after for a refused time operator", async () => {
  const user = userEvent.setup();
  const min = "2026-01-01T12:00";
  renderAudit("/audit?atMode=bogus&atMin=" + min);
  expect(useAuditPageMock.mock.lastCall?.[1]).toBe(false);
  const operator = screen.getByRole("combobox", { name: "Time" });
  expect(operator.textContent).toBe("");
  await user.click(operator);
  await user.click(screen.getByRole("option", { name: /after/i }));
  expect(useAuditPageMock.mock.lastCall?.[1]).toBe(true);
  expect(lastAuditFilter()).toMatchObject({
    atMode: "after",
    atMin: new Date(min).toISOString(),
  });
});

it.each([
  "account=desk&actions=block&source=panel",
  "group=desk-a&actions=block_group",
  "asset=BTC&category=all&source=system&atMode=between&atMin=2026-01-01T10:00&atMax=2026-01-02T10:00",
])("reopens the Audit share link for %s", (query) => {
  reopenFilterLink(renderAudit, "/audit?" + query);
});

it("clears a refused source by choosing All sources", async () => {
  const user = userEvent.setup();
  renderAudit("/audit?source=bad");
  const poll = useAuditPageMock;
  expect(poll.mock.lastCall?.[1]).toBe(false);
  const source = screen.getByRole("combobox", { name: "Source" });
  expect(source.textContent).toBe("");
  await user.click(source);
  await user.click(screen.getByRole("option", { name: "All sources" }));
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  expect(poll.mock.lastCall?.[1]).toBe(true);
  expect(poll.mock.lastCall?.[0]?.source).toBeUndefined();
});

it("clears text before the first enabled audit request", () => {
  const page = renderAudit(
    "/audit?account=desk&group=ops&asset=BTC&actor=user&source=bad",
  );
  expect(useAuditPageMock.mock.lastCall?.[1]).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: /clear all filters/i }));
  const first = useAuditPageMock.mock.calls.find(([, enabled]) => enabled);
  expect(first?.[0]).toMatchObject({
    account: undefined,
    group: undefined,
    asset: undefined,
    actor: undefined,
    actorMatch: undefined,
  });
  page.unmount();
});

it("gives the audit table the whole width", () => {
  renderAudit();
  expect(screen.getByRole("main").firstElementChild).not.toHaveClass(
    "max-w-[var(--content-max)]",
  );
});
