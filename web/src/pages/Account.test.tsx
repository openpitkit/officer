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

import type * as AccountPnlResetModule from "@/api/accountPnlReset";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { fetchCredentialStorage } from "@/api/credentialStorage";
import { resetRealizedAccountPnl } from "@/api/accountPnlReset";
import type { Account as AccountRecord } from "@/api/types";
import { SidebarProvider } from "@/components/SidebarContext";
import { ApiError, registerRoute, resetRoutes } from "@/framework";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { Account } from "@/pages/Account";
import { registerOfficerDefaults } from "@/register";
import {
  accountRow,
  renderWithApi,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import { storeDecimals } from "@/test/pageHelpers";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";

const fetchAccountsMock = vi.fn();
const setAccountCurrencyMock = vi.fn();
const blockAccountMock = vi.fn();
const unblockAccountMock = vi.fn();
const fetchTradingMock = vi.fn();
// PreMigrationBackupBanner polls GET /database/pre-migration-backups.
vi.mock("@/api/usePreMigrationBackups", () => ({
  usePreMigrationBackups: () => ({
    load: { state: "ready", data: [], error: null },
    reload: () => {},
  }),
}));
vi.mock("@/api/credentialStorage");
vi.mock("@/api/accountPnlReset", async () => ({
  ...(await vi.importActual<typeof AccountPnlResetModule>(
    "@/api/accountPnlReset",
  )),
  resetRealizedAccountPnl: vi.fn(),
}));
const fetchCredentialStorageMock = vi.mocked(fetchCredentialStorage);

const NOT_OWN_BLOCK =
  "The block does not come from the account itself. It can be lifted in the several-accounts mode.";

/** The account's links by the id of the page each one opens. */
const PAGE_LINKS = [
  ["positions", "Positions - spot limits for this account"],
  ["orders", "Trading - orders & trades"],
  ["policies", "Policies - risk barriers"],
  ["audit", "Audit - log for this account"],
] as const;

function shownPageLinks() {
  return PAGE_LINKS.filter(
    ([, name]) => screen.queryByRole("button", { name }) !== null,
  ).map(([page]) => page);
}

/** The default account as a GET /accounts row, once normalized. */
function mainAccount(overrides: Partial<AccountRecord> = {}): AccountRecord {
  return accountRow("main", {
    title: "",
    currency: "USD",
    effectiveCurrency: "USD",
    currencyOrigin: "account",
    currencyCascade: { account: "USD", group: "", default: "" },
    pnl: "",
    positionCount: 0,
    venueAccess: false,
    ...overrides,
  });
}

const blockedMain = mainAccount({
  blocked: true,
  blockReason: "Risk halt",
  blockSource: "account",
  accountBlocked: true,
  accountBlockReason: "Risk halt",
});

function answering(account: AccountRecord) {
  fetchAccountsMock.mockResolvedValue([account]);
}

function renderAccount(auth: RenderWithApiOptions["auth"] = {}) {
  renderWithApi(
    <I18nextProvider i18n={i18n}>
      <ThemeProvider storageKey="pit-officer-test-theme" defaultMode="light">
        <DisplayPreferencesProvider
          densityStorageKey="pit-officer-test-density"
          tradeStyleStorageKey="pit-officer-test-trade-style"
        >
          <MemoryRouter initialEntries={["/accounts"]}>
            <SidebarProvider>
              <Account />
            </SidebarProvider>
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      auth,
      api: {
        fetchAccounts: fetchAccountsMock,
        setAccountCurrency: setAccountCurrencyMock,
        blockAccount: blockAccountMock,
        unblockAccount: unblockAccountMock,
        fetchAssets: vi.fn().mockResolvedValue([]),
        fetchTrading: fetchTradingMock,
        // The page frame's banners poll these.
        fetchMarketData: vi.fn().mockResolvedValue({
          providers: [],
          instances: [],
          freshnessSeconds: 10,
          restartRequired: false,
        }),
      },
    },
  );
}

beforeEach(async () => {
  vi.clearAllMocks();
  resetRoutes();
  registerOfficerDefaults(["orders", "positions", "policies", "audit"]);
  fetchTradingMock.mockResolvedValue({ providers: [], connections: [] });
  fetchCredentialStorageMock.mockResolvedValue({
    credentialsSealed: true,
    plaintextTradingKeys: false,
    plaintextMarketDataKeys: false,
    sealedAt: null,
    resealedSecrets: 0,
  });
  await i18n.changeLanguage("en");
  setAccountScope({ accounts: false, account: "main", accountPnlReset: false });
});

describe("Account page", () => {
  it("keeps notes and unblock but hides currency and reset when archived", async () => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: true,
    });
    answering({ ...blockedMain, status: "archived" });
    renderAccount();
    expect(await screen.findByText("archived")).toBeVisible();
    expect(screen.getByRole("button", { name: "Unblock" })).toBeVisible();
    expect(
      screen.queryByRole("button", {
        name: /^Edit (account|group)|^Reset realized/,
      }),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Edit reference notes" }),
    ).toBeVisible();
  });

  it("keeps vertical account settings with all metadata, counts, warnings and actions", async () => {
    answering(
      mainAccount({
        title: "Main desk",
        group: "desk-group",
        notes: "Operator notes",
        positionCount: 7,
      }),
    );
    fetchTradingMock.mockResolvedValue({
      providers: [],
      connections: [
        {
          id: "paper",
          mode: "paper",
          enabled: false,
          access: [{ account: "main" }],
        },
        {
          id: "live",
          mode: "live",
          enabled: false,
          access: [{ accountGroup: "desk-group" }],
        },
      ],
    });
    renderAccount();
    expect(await screen.findByText("Main desk")).toBeVisible();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.getByText("desk-group")).toBeVisible();
    expect(screen.getByText("Operator notes")).toBeVisible();
    const venues = screen.getByText("Venues").parentElement!;
    expect(await within(venues).findByText("2")).toBeVisible();
    expect(within(venues).getByRole("note")).toHaveAccessibleName(
      /both paper and live/,
    );
    const positions = screen.getByText("Pos").parentElement!;
    expect(within(positions).getByText("7")).toBeVisible();
    expect(
      within(positions).getByRole("button", {
        name: "Positions - spot limits for this account",
      }),
    ).toBeVisible();
    for (const name of [
      "Edit account currency",
      "Edit reference notes",
      "Trading - orders & trades",
      "Policies - risk barriers",
      "Audit - log for this account",
    ]) {
      expect(screen.getByRole("button", { name })).toBeVisible();
    }
    for (const name of ["Edit account", "Edit group assignment"]) {
      const button = screen.getByRole("button", { name });
      expect(button).toBeVisible();
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute(
        "title",
        expect.stringMatching(/^Account identity/),
      );
      await userEvent.setup().click(button);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    }
    expect(
      screen.getByRole("button", { name: /^Delete main: Account identity/ }),
    ).toBeDisabled();
  });
  it("shows every digit of the P&L whatever tables show", async () => {
    storeDecimals(1);
    answering(mainAccount({ pnl: "12.98760" }));
    renderAccount();
    expect(await screen.findByText("+12.9876")).toBeVisible();
  });

  it.each(PAGE_LINKS)(
    "shows only the link to %s when the host registers no other page",
    async (page) => {
      resetRoutes();
      registerOfficerDefaults([page]);
      answering(mainAccount());
      renderAccount({ can: (id) => id !== "accounts.delete" });

      expect(await screen.findByText("USD · account")).toBeVisible();
      expect(shownPageLinks()).toEqual([page]);
    },
  );

  it("hides the link to a registered page the caller may not open", async () => {
    registerRoute({
      id: "orders",
      path: "/orders",
      order: 1,
      permission: "orders.read",
    });
    answering(mainAccount());
    renderAccount({ hasPermission: (right) => right !== "orders.read" });

    expect(await screen.findByText("USD · account")).toBeVisible();
    expect(shownPageLinks()).toEqual(["positions", "policies", "audit"]);
  });

  it("keeps the position count and the delete action without the linked pages", async () => {
    resetRoutes();
    answering(mainAccount({ positionCount: 7 }));
    renderAccount();

    const positions = (await screen.findByText("Pos")).parentElement!;
    expect(within(positions).getByText("7")).toBeVisible();
    expect(shownPageLinks()).toEqual([]);
    const actions = screen.getByText("Actions").parentElement!;
    expect(
      within(actions).getByRole("button", { name: /^Delete main/ }),
    ).toBeVisible();
  });

  it("drops the actions row when it has no action to show", async () => {
    resetRoutes();
    registerOfficerDefaults(["positions"]);
    answering(mainAccount());
    renderAccount({ can: (id) => id !== "accounts.delete" });

    expect(await screen.findByText("Pos")).toBeVisible();
    expect(screen.queryByText("Actions")).not.toBeInTheDocument();
  });

  it("shows authoritative P&L and confirms a supported single-account reset before refreshing", async () => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: true,
    });
    vi.mocked(resetRealizedAccountPnl).mockResolvedValue();
    answering(mainAccount({ pnl: "-1012.00" }));
    renderAccount();
    const action = await screen.findByRole("button", {
      name: "Reset realized P&L for main",
    });
    expect(
      screen.queryByRole("button", { name: "Daily P&L reset" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Account settings" })).toBeVisible();
    expect(
      screen.getByText("-1\u202f012", { normalizer: (text) => text }),
    ).toHaveClass("text-[var(--pnl-neg)]");
    expect(resetRealizedAccountPnl).not.toHaveBeenCalled();
    await userEvent.setup().click(action);
    expect(screen.getByRole("alertdialog")).toHaveTextContent(
      "Reset realized P&L for main?",
    );
    expect(screen.getByRole("alertdialog")).toHaveTextContent(
      "Accounts already blocked stay blocked",
    );
    await userEvent
      .setup()
      .click(screen.getByRole("button", { name: "Reset to 0" }));
    await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalledTimes(2));
    expect(resetRealizedAccountPnl).toHaveBeenCalledWith(
      expect.anything(),
      "main",
    );
  });
  it("shows the default account's currency and block state", async () => {
    answering(mainAccount());
    renderAccount();

    expect(await screen.findByText("USD · account")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Daily P&L reset" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText("active")).toBeInTheDocument();
    expect(screen.queryByText("Reason")).not.toBeInTheDocument();
    expect(fetchAccountsMock).toHaveBeenCalledWith(
      { code: "main", codeMatch: "exact" },
      expect.any(AbortSignal),
    );
  });

  it("shows the block reason of an account blocked on itself", async () => {
    answering(blockedMain);
    renderAccount();

    expect(await screen.findByText("blocked")).toBeInTheDocument();
    expect(screen.getByText("Risk halt")).not.toHaveClass("truncate");
    expect(screen.getByRole("button", { name: "Unblock" })).toBeVisible();
    expect(screen.queryByText(NOT_OWN_BLOCK)).not.toBeInTheDocument();
  });

  it("offers Block and explains a block that does not come from the account", async () => {
    answering(
      mainAccount({
        blocked: true,
        blockReason: "Desk halt",
        blockSource: "group",
        groupBlocked: true,
        groupBlockReason: "Desk halt",
        group: "equity-desks",
      }),
    );
    renderAccount();

    expect(await screen.findByText("blocked")).toBeInTheDocument();
    expect(screen.getByText("Desk halt")).toBeInTheDocument();
    expect(screen.getByText(NOT_OWN_BLOCK)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Block" })).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "Unblock" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText("equity-desks")).toBeInTheDocument();
  });

  it("sets the currency of the default account through the shared dialog", async () => {
    const user = userEvent.setup();
    answering(mainAccount());
    setAccountCurrencyMock.mockResolvedValue(
      mainAccount({ currency: "EUR", effectiveCurrency: "EUR" }),
    );
    renderAccount();

    await user.click(
      await screen.findByRole("button", { name: "Edit account currency" }),
    );
    const dialog = screen.getByRole("dialog", {
      name: "Edit account currency",
    });
    const field = within(dialog).getByLabelText("Account currency");
    await user.clear(field);
    await user.type(field, "EUR");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(setAccountCurrencyMock).toHaveBeenCalledWith(
      "main",
      "EUR",
      "reject",
    );
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "Edit account currency" }),
      ).not.toBeInTheDocument(),
    );
    await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalledTimes(2));
  });

  it.each(["USD", ""])(
    "warns about changing the currency of positions only after assignment (%s)",
    async (currency) => {
      const user = userEvent.setup();
      answering(
        mainAccount({
          currency,
          effectiveCurrency: currency,
          positionCount: 1,
        }),
      );
      renderAccount();

      await user.click(
        await screen.findByRole("button", { name: "Edit account currency" }),
      );

      const dialog = within(
        screen.getByRole("dialog", { name: "Edit account currency" }),
      );
      expect(
        dialog.getByText(
          "Changing the effective currency resets this account's realized P&L to 0.",
        ),
      ).toBeInTheDocument();
      const hint = dialog.queryByText(
        "This account holds non-zero positions. The backend will reject a change that would alter its effective currency.",
      );
      if (currency === "") {
        expect(hint).not.toBeInTheDocument();
      } else {
        expect(hint).toBeInTheDocument();
      }
    },
  );

  it("blocks the default account through the shared dialog", async () => {
    const user = userEvent.setup();
    answering(mainAccount());
    blockAccountMock.mockResolvedValue(blockedMain);
    renderAccount();

    await user.click(await screen.findByRole("button", { name: "Block" }));
    const dialog = screen.getByRole("dialog");
    await user.type(within(dialog).getByLabelText("Reason"), "Risk halt");
    await user.click(within(dialog).getByRole("button", { name: "Block" }));

    expect(blockAccountMock).toHaveBeenCalledWith(
      "main",
      "Risk halt",
      "reject",
    );
    await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalledTimes(2));
  });

  it("unblocks the default account through the shared confirmation", async () => {
    const user = userEvent.setup();
    answering(blockedMain);
    unblockAccountMock.mockResolvedValue(mainAccount());
    renderAccount();

    await user.click(await screen.findByRole("button", { name: "Unblock" }));
    const confirm = screen.getByRole("alertdialog", {
      name: "Unblock account?",
    });
    await user.click(within(confirm).getByRole("button", { name: "Unblock" }));

    expect(unblockAccountMock).toHaveBeenCalledWith("main", "reject");
    await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalledTimes(2));
  });

  it("opens account mode settings in a separate tab", async () => {
    answering(mainAccount());
    renderAccount();

    expect(
      screen.queryByRole("link", { name: "Switch to several accounts" }),
    ).not.toBeInTheDocument();
    await userEvent
      .setup()
      .click(screen.getByRole("tab", { name: "Account settings" }));
    expect(
      await screen.findByRole("heading", { name: "Account mode" }),
    ).toBeVisible();
  });

  it("shows the settings tab to a host allowed only the P&L reset schedule", () => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: true,
    });
    answering(mainAccount());
    renderAccount({ can: (id) => id !== "account-mode.get" });

    expect(
      screen.getByRole("tab", { name: "Account settings" }),
    ).toBeInTheDocument();
  });

  it("hides the settings tab when neither settings section is allowed", () => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: true,
    });
    answering(mainAccount());
    renderAccount({
      can: (id) =>
        id !== "account-mode.get" && id !== "account-pnl-reset-schedule.get",
    });

    expect(screen.queryByRole("tab", { name: "Account settings" })).toBeNull();
    expect(screen.getByRole("tab", { name: "Account" })).toBeInTheDocument();
  });

  it("says the account is not in the database and the next start follows the saved mode", async () => {
    fetchAccountsMock.mockResolvedValue([]);
    renderAccount();

    expect(
      await screen.findByText("The account is not in the database"),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "Its settings cannot be shown or changed now. The next start of Officer follows the saved account mode.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Edit account currency" }),
    ).not.toBeInTheDocument();
  });

  it("offers a retry when the first load fails", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockRejectedValueOnce(
      new ApiError("database is locked", "internal", 500),
    );
    answering(mainAccount());
    renderAccount();

    expect(await screen.findByText("Could not load data")).toBeInTheDocument();
    expect(screen.getByText("database is locked")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByText("USD · account")).toBeInTheDocument();
  });

  it("marks the settings stale when a background poll fails", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      answering(mainAccount());
      renderAccount();
      await screen.findByText("USD · account");

      fetchAccountsMock.mockRejectedValueOnce(
        new ApiError("database is locked", "internal", 500),
      );
      act(() => {
        vi.advanceTimersByTime(5000);
      });

      const stale = await screen.findByRole("status", { name: "Stale data" });
      expect(stale).toHaveTextContent("database is locked");
      expect(screen.getByText("USD · account")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });
});
