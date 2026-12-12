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

  it("shows the panel's phrase and description instead of the server's", async () => {
    await i18n.changeLanguage("ru");
    useMcpAccessMock.mockReturnValue({
      load: {
        state: "ready",
        data: [
          {
            ...unblock,
            name: "arm_killswitch",
            title: "Arm kill switch",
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
    expect(screen.queryByText("Arm kill switch")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Block an existing account immediately."),
    ).not.toBeInTheDocument();
  });

  it("puts no guide on the page itself", () => {
    renderPage();

    expect(
      screen.queryByRole("link", { name: /^Video guide on YouTube:/ }),
    ).not.toBeInTheDocument();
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
