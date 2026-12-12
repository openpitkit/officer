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
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { McpCommand } from "@/api/types";
import type * as UseMcpAccessModule from "@/api/useMcpAccess";
import { useMcpAccess } from "@/api/useMcpAccess";
import { SidebarProvider } from "@/components/SidebarContext";
import i18n from "@/i18n";
import { McpAccess } from "@/pages/McpAccess";
import { renderWithApi as render } from "@/test/apiClient";
import { deferred } from "@/test/deferred";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";

vi.mock("@/api/useMcpAccess");
// The connect block requests the agent token; it is not under test here.
vi.mock("@/components/ConnectAgent", () => ({ ConnectAgent: () => null }));
// The page chrome polls market data and pre-migration backups on mount.
vi.mock("@/api/useMarketData", () => ({
  useMarketData: () => ({
    load: { state: "ready", data: { restartRequired: false }, error: null },
    reload: () => {},
  }),
}));
vi.mock("@/api/usePreMigrationBackups", () => ({
  usePreMigrationBackups: () => ({
    load: { state: "ready", data: [], error: null },
    reload: () => {},
  }),
}));

const useMcpAccessMock = vi.mocked(useMcpAccess);
const getMcpCommandsMock =
  vi.fn<(signal?: AbortSignal) => Promise<McpCommand[]>>();
const setMcpCommandMock =
  vi.fn<(name: string, enabled: boolean) => Promise<McpCommand>>();

const unblock: McpCommand = {
  name: "unblock_account",
  title: "Unblock account",
  agentDescription: "Lifts an account block.",
  mutating: true,
  protective: true,
  implemented: true,
  enabled: false,
};

/** Renders the page under a host that allows every route except `denied`. */
function renderPage(denied: string[] = []) {
  render(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-test-theme" defaultMode="light">
        <DisplayPreferencesProvider
          densityStorageKey="pit-test-density"
          tradeStyleStorageKey="pit-test-style"
        >
          <MemoryRouter>
            <SidebarProvider>
              <McpAccess />
            </SidebarProvider>
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      api: {
        getMcpCommands: getMcpCommandsMock,
        setMcpCommand: setMcpCommandMock,
      },
      auth: { can: (routeId) => !denied.includes(routeId) },
    },
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  getMcpCommandsMock.mockReset();
  setMcpCommandMock.mockReset();
  useMcpAccessMock.mockReturnValue({
    load: { state: "ready", data: [unblock], error: null },
    reload: vi.fn(),
    publish: vi.fn(),
  });
});

describe("McpAccess protective command confirmation", () => {
  it("puts the can-an-agent-bypass guide before Cancel and enables nothing by itself", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole("checkbox", { name: /unblock_account/ }));
    const dialog = await screen.findByRole("alertdialog");
    const guide = within(dialog).getByRole("link", {
      name: "Video guide on YouTube: can an agent bypass the limits",
    });
    expect(guide).toHaveAttribute(
      "href",
      "https://www.youtube.com/watch?v=jxoP79byyGc",
    );
    expect(guide.nextElementSibling).toBe(
      within(dialog).getByRole("button", { name: "Cancel" }),
    );
    expect(setMcpCommandMock).not.toHaveBeenCalled();
  });

  it("lists the commands without a toggle while the host denies mcp-access.set.put", () => {
    renderPage(["mcp-access.set.put"]);

    expect(screen.getByText("unblock_account")).toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  });

  it("does not request the list while the host denies mcp-access.list.get", () => {
    renderPage(["mcp-access.list.get"]);

    expect(useMcpAccessMock).toHaveBeenCalledWith(false);
    expect(screen.queryByText("unblock_account")).not.toBeInTheDocument();
  });

  it("says that Officer refuses an operator-only command instead of what enabling grants", async () => {
    const user = userEvent.setup();
    useMcpAccessMock.mockReturnValue({
      load: {
        state: "ready",
        data: [{ ...unblock, name: "create_account" }],
        error: null,
      },
      reload: vi.fn(),
      publish: vi.fn(),
    });
    renderPage();

    const flags = screen.getByText("operator only").parentElement!;
    expect([...flags.children].map((flag) => flag.textContent)).toEqual([
      "operator only",
      "protected",
      "mutating",
    ]);
    expect(screen.getByText("Create an account")).toHaveClass("text-muted-lt");

    await user.click(screen.getByRole("checkbox", { name: /create_account/ }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Enable protected command?",
    });
    expect(dialog).toHaveTextContent(
      "The command create_account is operator only: Officer refuses it to an agent even when it is enabled.",
    );
    expect(dialog).toHaveTextContent("If you are unsure, press Cancel");
    expect(dialog).not.toHaveTextContent(/grant/i);
    expect(
      within(dialog).getByRole("button", { name: "Enable anyway" }),
    ).toBeInTheDocument();
  });

  it("shows the panel's phrase and description instead of the server's", async () => {
    await i18n.changeLanguage("ru");
    useMcpAccessMock.mockReturnValue({
      load: {
        state: "ready",
        data: [
          {
            ...unblock,
            name: "arm_killswitch",
            title: "Block an account",
            agentDescription: "Block an existing account immediately.",
          },
        ],
        error: null,
      },
      reload: vi.fn(),
      publish: vi.fn(),
    });
    renderPage();

    const row = screen.getByText("arm_killswitch").closest("tr")!;
    expect(within(row).getByText("Заблокировать счёт")).toBeInTheDocument();
    expect(
      within(row).getByText(/Агент не может разблокировать счёт\.$/),
    ).toBeInTheDocument();
    expect(screen.queryByText("Block an account")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Block an existing account immediately."),
    ).not.toBeInTheDocument();
  });

  it("puts a guide beside the page's note and beside the commands it explains", () => {
    useMcpAccessMock.mockReturnValue({
      load: {
        state: "ready",
        data: [
          unblock,
          ...["submit_order", "submit_drop_copy_order", "arm_killswitch"].map(
            (name) => ({ ...unblock, name }),
          ),
        ],
        error: null,
      },
      reload: vi.fn(),
      publish: vi.fn(),
    });
    renderPage();

    expect(
      within(
        screen.getByText(/^Choose the commands the agent may call/),
      ).getByRole("link", { name: "Details" }),
    ).toHaveAttribute(
      "href",
      "https://officer.openpit.dev/how-it-works/rest-and-mcp/?officer#ai-agent",
    );
    const guide = (name: string) =>
      screen.getByRole("link", { name: `Video guide on YouTube: ${name}` });
    expect(guide("what an agent may do").previousElementSibling).toBe(
      screen.getByText(/^Choose the commands the agent may call/),
    );
    for (const [name, title] of [
      [
        "checking an order before the agent sends it",
        "Check an order and apply it to balances without sending it",
      ],
      ["watching an agent first", "Record an order placed outside Officer"],
      ["letting an agent block an account", "Block an account"],
    ]) {
      expect(guide(name).parentElement).toBe(screen.getByText(title));
    }
    expect(
      screen.getAllByRole("link", { name: /^Video guide on YouTube:/ }),
    ).toHaveLength(4);
  });
});

describe("McpAccess groups, search and filters", () => {
  const command = (
    name: string,
    fields: Partial<McpCommand> = {},
  ): McpCommand => ({
    name,
    title: name,
    agentDescription: "",
    mutating: false,
    protective: false,
    implemented: true,
    enabled: true,
    ...fields,
  });
  const reload = vi.fn();

  function show(...data: McpCommand[]) {
    useMcpAccessMock.mockReturnValue({
      load: { state: "ready", data, error: null },
      reload,
      // The server's answer never reaches the list: the row shows the poll's.
      publish: vi.fn(),
    });
  }

  beforeEach(() => {
    reload.mockReset();
    show(
      command("send_live_order", {
        mutating: true,
        protective: true,
        enabled: false,
      }),
      command("cancel", { mutating: true }),
      command("list_orders"),
      command("list_accounts"),
      command("desk_flatten", {
        title: "Flatten the desk",
        agentDescription: "Closes every position.",
      }),
    );
  });

  /** The first line of each row: a group's label or a command's wire name. */
  const rows = () =>
    within(screen.getByRole("table"))
      .getAllByRole("row")
      .slice(1)
      .map(
        (row) =>
          within(row).queryByRole("rowheader")?.textContent ??
          row.querySelector("p + p")!.textContent,
      );
  const group = (name: string) => screen.queryByRole("button", { name });
  const click = (name: string) =>
    userEvent.click(screen.getByRole("button", { name }));
  const search = () => screen.getByRole("textbox", { name: "Search commands" });
  const choose = (filter: string, option: string) =>
    userEvent.click(
      within(screen.getByRole("group", { name: filter })).getByRole("button", {
        name: option,
      }),
    );

  const ALL = [
    "Accounts and groups",
    "list_accounts",
    "Orders and trades",
    "list_orders",
    "cancel",
    "send_live_order",
    "Other commands",
    "desk_flatten",
  ];
  const HEADINGS = [
    "Accounts and groups",
    "Orders and trades",
    "Other commands",
  ];

  it("shows the groups of one table open and folds each on its own", async () => {
    renderPage();
    expect(rows()).toEqual(ALL);
    expect(screen.getByText("Flatten the desk")).toBeInTheDocument();

    expect(group("Orders and trades")).toHaveAttribute("aria-expanded", "true");
    await click("Orders and trades");
    expect(group("Orders and trades")).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(rows()).toEqual([
      "Accounts and groups",
      "list_accounts",
      "Orders and trades",
      "Other commands",
      "desk_flatten",
    ]);

    await click("Orders and trades");
    expect(rows()).toEqual(ALL);
  });

  it("collapses and expands all groups", async () => {
    renderPage();

    await click("Collapse all");
    expect(rows()).toEqual(HEADINGS);
    await click("Expand all");
    expect(rows()).toEqual(ALL);
  });

  it.each([
    { by: "phrase", text: "  with REAL mon ", finds: "send_live_order" },
    { by: "description", text: "every posit", finds: "desk_flatten" },
    { by: "wire name", text: "list_acc", finds: "list_accounts" },
  ])("finds a command by a part of its $by", async ({ text, finds }) => {
    renderPage();

    await userEvent.type(search(), text);

    expect(rows()).toHaveLength(2);
    expect(rows()[1]).toBe(finds);
  });

  it("searches the words of the panel's language", async () => {
    await i18n.changeLanguage("ru");
    renderPage();

    await userEvent.type(
      screen.getByRole("textbox", { name: "Поиск команд" }),
      "реальными",
    );

    expect(rows()).toEqual(["Ордера и сделки", "send_live_order"]);
  });

  it.each([
    { locale: "ru", typed: "Создать счет", finds: "create_account" },
    { locale: "ru", typed: "список счётов", finds: "list_accounts" },
    { locale: "es", typed: "lista de ordenes", finds: "list_orders" },
  ])(
    "finds $finds by '$typed' whatever the marks on its letters",
    async ({ locale, typed, finds }) => {
      await i18n.changeLanguage(locale);
      show(
        command("create_account"),
        command("list_accounts"),
        command("list_orders"),
      );
      renderPage();

      await userEvent.type(screen.getByRole("textbox"), typed);

      expect(rows().slice(1)).toEqual([finds]);
    },
  );

  it("opens a folded group on a match and folds it again once cleared", async () => {
    renderPage();
    await click("Collapse all");

    await userEvent.type(search(), "cancel");
    expect(rows()).toEqual(["Orders and trades", "cancel"]);
    expect(group("Orders and trades")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Expand all" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Collapse all" })).toBeDisabled();

    await click("Clear all filters");
    expect(search()).toHaveValue("");
    expect(rows()).toEqual(HEADINGS);
  });

  it("filters by state and by protection together", async () => {
    renderPage();

    await choose("State", "Disabled");
    expect(rows()).toEqual(["Orders and trades", "send_live_order"]);
    await choose("State", "Enabled");
    expect(rows()).toEqual(ALL.filter((row) => row !== "send_live_order"));
    await choose("State", "All");
    await choose("Protection", "Protected");
    expect(rows()).toEqual(["Orders and trades", "send_live_order"]);
    await choose("Protection", "Not protected");
    expect(rows()).toEqual(ALL.filter((row) => row !== "send_live_order"));

    await choose("State", "Disabled");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.getByText("No matching commands")).toBeInTheDocument();

    await click("Clear all filters");
    expect(rows()).toEqual(ALL);
  });

  describe("after a switch under the state filter", () => {
    const enabledOrders = ["Orders and trades", "list_orders", "cancel"];

    /** Turns `cancel` off under the "Enabled" filter; the next poll has it. */
    async function turnOffCancel() {
      setMcpCommandMock.mockImplementation((name, enabled) => {
        const updated = command(name, { mutating: true, enabled });
        show(updated, command("list_orders"));
        return Promise.resolve(updated);
      });
      show(command("cancel", { mutating: true }), command("list_orders"));
      renderPage();
      await choose("State", "Enabled");
      await userEvent.click(screen.getByRole("checkbox", { name: /cancel/ }));
      expect(
        screen.getByRole("checkbox", { name: /cancel/ }),
      ).not.toBeChecked();
    }

    it("keeps the command's row, with its real state", async () => {
      await turnOffCancel();

      expect(rows()).toEqual(enabledOrders);
      expect(screen.getByText(/^Disabled - returns/)).toBeInTheDocument();
    });

    it("drops the row on Refresh", async () => {
      await turnOffCancel();
      await click("Refresh");

      expect(reload).toHaveBeenCalledOnce();
      expect(rows()).toEqual(["Orders and trades", "list_orders"]);
    });

    it("drops the row on the next change of the search or a filter", async () => {
      await turnOffCancel();
      await userEvent.type(search(), "order");

      expect(rows()).toEqual(["Orders and trades", "list_orders"]);
    });
  });

  it("folds and filters without the right to change", async () => {
    renderPage(["mcp-access.set.put"]);

    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    await click("Accounts and groups");
    expect(rows()).toEqual(ALL.filter((row) => row !== "list_accounts"));
    await choose("Protection", "Protected");
    expect(rows()).toEqual(["Orders and trades", "send_live_order"]);
  });
});

describe("McpAccess writes", () => {
  const cancel: McpCommand = { ...unblock, name: "cancel", protective: false };
  const fill: McpCommand = { ...cancel, name: "report_fill" };
  const on = (cmd: McpCommand): McpCommand => ({ ...cmd, enabled: true });
  const toggle = (name: string) =>
    screen.getByRole("checkbox", { name: `Enable ${name}` });
  const staleBar = () =>
    within(screen.getByRole("main")).queryByRole("status", {
      name: "Stale data",
    });

  // The page over the real list hook; the mocked endpoints are the server.
  beforeEach(async () => {
    const actual =
      await vi.importActual<typeof UseMcpAccessModule>("@/api/useMcpAccess");
    useMcpAccessMock.mockImplementation(actual.useMcpAccess);
  });

  it("shows another operator's change from a poll after a toggle", async () => {
    vi.useFakeTimers();
    try {
      getMcpCommandsMock
        .mockResolvedValueOnce([cancel, fill])
        .mockResolvedValueOnce([on(cancel), fill])
        .mockResolvedValueOnce([on(cancel), on(fill)]);
      setMcpCommandMock.mockResolvedValueOnce(on(cancel));
      await act(async () => renderPage());

      await act(async () => {
        fireEvent.click(toggle("cancel"));
      });
      expect(toggle("cancel")).toBeChecked();
      expect(toggle("report_fill")).not.toBeChecked();

      await act(() => vi.advanceTimersByTimeAsync(5000));
      expect(toggle("cancel")).toBeChecked();
      expect(toggle("report_fill")).toBeChecked();
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows the server's answer instead of the value asked for, then the next read", async () => {
    const user = userEvent.setup();
    const answer = deferred<McpCommand>();
    const reread = deferred<McpCommand[]>();
    getMcpCommandsMock
      .mockResolvedValueOnce([cancel])
      .mockReturnValueOnce(reread.promise);
    setMcpCommandMock.mockReturnValueOnce(answer.promise);
    renderPage();

    await screen.findByText("cancel");
    await user.click(toggle("cancel"));
    expect(toggle("cancel")).toBeChecked();

    // Another operator turned the command back before the server answered.
    await act(async () => answer.resolve(cancel));
    expect(toggle("cancel")).not.toBeChecked();

    await act(async () => reread.resolve([on(cancel)]));
    expect(toggle("cancel")).toBeChecked();
  });

  it.each([
    { outcome: "kept", held: on(cancel) },
    { outcome: "refused", held: cancel },
  ])(
    "ends at what the server holds after an error on a change it $outcome",
    async ({ held }) => {
      const user = userEvent.setup();
      const answer = deferred<McpCommand>();
      const reread = deferred<McpCommand[]>();
      getMcpCommandsMock
        .mockResolvedValueOnce([cancel])
        .mockReturnValueOnce(reread.promise);
      setMcpCommandMock.mockReturnValueOnce(answer.promise);
      renderPage();

      await screen.findByText("cancel");
      await user.click(toggle("cancel"));
      expect(toggle("cancel")).toBeChecked();
      expect(staleBar()).not.toBeInTheDocument();

      await act(async () => answer.reject(new Error("audit failed")));
      expect(screen.getByRole("alert")).toHaveTextContent("audit failed");
      expect(toggle("cancel")).not.toBeChecked();
      expect(
        within(staleBar()!).getByRole("button", { name: "Retry" }),
      ).toBeInTheDocument();

      await act(async () => reread.resolve([held]));
      expect((toggle("cancel") as HTMLInputElement).checked).toBe(held.enabled);
      expect(staleBar()).not.toBeInTheDocument();
      expect(screen.getByRole("alert")).toHaveTextContent("audit failed");
    },
  );

  it("keeps the list stale after a failed re-read, whatever another write answers", async () => {
    const user = userEvent.setup();
    const recovered = deferred<McpCommand[]>();
    getMcpCommandsMock
      .mockResolvedValueOnce([cancel, fill])
      .mockRejectedValueOnce(new Error("network down"))
      .mockReturnValueOnce(recovered.promise);
    setMcpCommandMock
      .mockRejectedValueOnce(new Error("audit failed"))
      .mockResolvedValueOnce(on(fill));
    renderPage();

    await screen.findByText("cancel");
    await user.click(toggle("cancel"));
    await waitFor(() => expect(staleBar()).toHaveTextContent("network down"));
    expect(toggle("cancel")).not.toBeChecked();

    await user.click(toggle("report_fill"));
    await waitFor(() => expect(getMcpCommandsMock).toHaveBeenCalledTimes(3));
    expect(toggle("report_fill")).toBeChecked();
    expect(staleBar()).toBeInTheDocument();

    await act(async () => recovered.resolve([cancel, on(fill)]));
    expect(staleBar()).not.toBeInTheDocument();
  });

  it.each([
    { first: cancel, second: fill },
    { first: fill, second: cancel },
  ])(
    "keeps two changes written at once when $first.name is answered first",
    async ({ first, second }) => {
      const user = userEvent.setup();
      const answers = new Map([
        [first.name, deferred<McpCommand>()],
        [second.name, deferred<McpCommand>()],
      ]);
      getMcpCommandsMock
        .mockResolvedValueOnce([cancel, fill])
        // Read before the server took the second change.
        .mockResolvedValueOnce([on(first), second])
        .mockReturnValueOnce(deferred<McpCommand[]>().promise);
      setMcpCommandMock.mockImplementation(
        (name) => answers.get(name)!.promise,
      );
      renderPage();

      await screen.findByText("cancel");
      await user.click(toggle("cancel"));
      await user.click(toggle("report_fill"));
      expect(setMcpCommandMock).toHaveBeenCalledTimes(2);

      await act(async () => answers.get(first.name)!.resolve(on(first)));
      expect(getMcpCommandsMock).toHaveBeenCalledTimes(2);
      expect(toggle(first.name)).toBeChecked();
      expect(toggle(first.name)).toHaveAttribute("aria-disabled", "false");
      expect(toggle(second.name)).toBeChecked();
      expect(toggle(second.name)).toHaveAttribute("aria-disabled", "true");

      await act(async () => answers.get(second.name)!.resolve(on(second)));
      expect(toggle(first.name)).toBeChecked();
      expect(toggle(second.name)).toBeChecked();
      expect(toggle(second.name)).toHaveAttribute("aria-disabled", "false");
    },
  );

  it("enables a protected command only by the dialog's own button", async () => {
    const user = userEvent.setup();
    const answer = deferred<McpCommand>();
    getMcpCommandsMock
      .mockResolvedValueOnce([unblock])
      // The read after the write stays open: only the answer is in the list.
      .mockReturnValueOnce(deferred<McpCommand[]>().promise);
    setMcpCommandMock.mockReturnValueOnce(answer.promise);
    renderPage();
    await screen.findByText("unblock_account");
    const press = async (name: string) => {
      await user.click(toggle("unblock_account"));
      const dialog = await screen.findByRole("alertdialog");
      await user.click(within(dialog).getByRole("button", { name }));
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    };

    await press("Cancel");
    expect(setMcpCommandMock).not.toHaveBeenCalled();
    expect(toggle("unblock_account")).not.toBeChecked();

    await press("Enable anyway");
    expect(setMcpCommandMock.mock.calls).toEqual([["unblock_account", true]]);
    expect(toggle("unblock_account")).toHaveAttribute("aria-disabled", "true");

    await act(async () => answer.resolve(on(unblock)));
    expect(toggle("unblock_account")).toHaveAttribute("aria-disabled", "false");
    expect(toggle("unblock_account")).toBeChecked();
  });

  it("ignores a switch whose write is in flight, confirmation included, and keeps its focus", async () => {
    const user = userEvent.setup();
    getMcpCommandsMock.mockResolvedValueOnce([on(unblock)]);
    setMcpCommandMock.mockReturnValueOnce(deferred<McpCommand>().promise);
    renderPage();

    await screen.findByText("unblock_account");
    await user.click(toggle("unblock_account"));
    expect(toggle("unblock_account")).not.toBeChecked();
    expect(toggle("unblock_account")).toHaveAttribute("aria-disabled", "true");
    expect(toggle("unblock_account")).toBeEnabled();

    // On again would ask for the confirmation of a protective command.
    await user.keyboard(" ");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(setMcpCommandMock.mock.calls).toEqual([["unblock_account", false]]);
    expect(toggle("unblock_account")).not.toBeChecked();
    expect(toggle("unblock_account")).toHaveFocus();
  });
});
