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

import type * as UseLimitsModule from "@/api/useLimits";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ButtonHTMLAttributes, ReactNode } from "react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type {
  Limit,
  RuleMode,
  PolicyListFilters,
  SpotFundsLimitMode,
} from "@/api/types";
import { useLimitsPage } from "@/api/useLimits";
import {
  useSpotFundsLimitMode,
  type SpotFundsLimitModeState,
} from "@/api/spotFundsLimitMode";
import type { PollingResult } from "@/api/usePolling";
import { SidebarProvider } from "@/components/SidebarContext";
import {
  jsonResponse,
  limitedAccountVisibility,
  makeApi,
  renderWithApi as render,
  type RenderWithApiOptions,
} from "@/test/apiClient";
import { deferred } from "@/test/deferred";
import {
  shareLinkParams,
  shareLinkUrl,
  skeletonColumns,
  reopenFilterLink,
  storeDecimals,
} from "@/test/pageHelpers";
import {
  ApiError,
  type OfficerApi,
  registerPolicy,
  registerRoute,
  unregisterPolicy,
  unregisterRoute,
} from "@/framework";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { registerAppVocabulary } from "@/appDefaults";
import { getPolicyKinds } from "@/framework/registries/vocabulary";
import { LimitDialog } from "@/pages/LimitDialog";
import { Limits } from "@/pages/Limits";
import { DisplayPreferencesProvider } from "@/theme/DisplayPreferencesProvider";
import { ThemeProvider } from "@/theme/ThemeProvider";

vi.mock("@/api/useLimits", async (importOriginal) => ({
  ...(await importOriginal<typeof UseLimitsModule>()),
  useLimitsPage: vi.fn(),
}));
// PreMigrationBackupBanner polls GET /database/pre-migration-backups.
vi.mock("@/api/usePreMigrationBackups", () => ({
  usePreMigrationBackups: () => ({
    load: { state: "ready", data: [], error: null },
    reload: () => {},
  }),
}));
vi.mock("@/api/spotFundsLimitMode", () => ({ useSpotFundsLimitMode: vi.fn() }));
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
    load: {
      state: "ready",
      data: { restartRequired: false, instances: [] },
      error: null,
    },
    reload: () => {},
  }),
}));
vi.mock("@/components/ui/select", async () => {
  const React = await import("react");
  interface SelectContextValue {
    value: string;
    onValueChange: (value: string) => void;
    disabled: boolean;
    open: boolean;
    toggleOpen: () => void;
    close: () => void;
  }

  const SelectContext = React.createContext<SelectContextValue>({
    value: "",
    onValueChange: (value) => {
      void value;
    },
    disabled: false,
    open: false,
    toggleOpen: () => {},
    close: () => {},
  });

  function Select({
    value,
    onValueChange,
    disabled = false,
    children,
  }: {
    value: string;
    onValueChange: (value: string) => void;
    disabled?: boolean;
    children?: ReactNode;
  }) {
    const [open, setOpen] = React.useState(false);
    return (
      <SelectContext.Provider
        value={{
          value,
          onValueChange,
          disabled,
          open,
          toggleOpen: () => setOpen((current) => !current),
          close: () => setOpen(false),
        }}
      >
        {children}
      </SelectContext.Provider>
    );
  }

  function SelectTrigger({
    children,
    onClick,
    ...props
  }: ButtonHTMLAttributes<HTMLButtonElement>) {
    const { disabled, toggleOpen } = React.useContext(SelectContext);
    return (
      <button
        type="button"
        role="combobox"
        {...props}
        disabled={disabled || props.disabled}
        data-disabled={disabled || props.disabled ? "" : undefined}
        onClick={(event) => {
          onClick?.(event);
          if (!disabled) {
            toggleOpen();
          }
        }}
      >
        {children}
      </button>
    );
  }

  function SelectValue() {
    return <span>{React.useContext(SelectContext).value}</span>;
  }

  function SelectContent({ children }: { children?: ReactNode }) {
    return React.useContext(SelectContext).open ? (
      <div role="listbox">{children}</div>
    ) : null;
  }

  function SelectItem({
    value,
    children,
    ...props
  }: ButtonHTMLAttributes<HTMLButtonElement> & { value: string }) {
    const { close, onValueChange } = React.useContext(SelectContext);
    return (
      <button
        type="button"
        role="option"
        {...props}
        onClick={() => {
          onValueChange(value);
          close();
        }}
      >
        {children}
      </button>
    );
  }

  return { Select, SelectContent, SelectItem, SelectTrigger, SelectValue };
});

const useLimitsMock = vi.mocked(useLimitsPage);
const useSpotFundsModeMock = vi.mocked(useSpotFundsLimitMode);
const fetchAccountsMock = vi.fn();
const fetchAssetsMock = vi.fn();
const fetchGroupsMock = vi.fn();
const fetchBalancesPageMock = vi.fn();
const addLimitMock = vi.fn();
const putLimitMock = vi.fn();
const deleteLimitMock = vi.fn();
const invalidNumber =
  "Enter a number such as 1234.5: a point for decimals, no commas or spaces.";

function readyPage(items: Limit[] = []): PollingResult<{
  items: Limit[];
  total: number;
}> {
  return {
    load: { state: "ready", data: { items, total: items.length }, error: null },
    reload: vi.fn(),
  };
}

function lastPolicyListCall() {
  return [...useLimitsMock.mock.calls]
    .reverse()
    .find(([filters]) => filters?.limit !== 1);
}

function lastPolicyFilters(): PolicyListFilters | undefined {
  const calls = useLimitsMock.mock.calls;
  return calls[calls.length - 1]?.[0];
}

function latestPolicyFiltersMatching(
  predicate: (filters: PolicyListFilters | undefined) => boolean,
): PolicyListFilters | undefined {
  for (const [filters] of [...useLimitsMock.mock.calls].reverse()) {
    if (predicate(filters)) {
      return filters;
    }
  }
  return undefined;
}

function renderLimits(
  initialEntry = "/policies",
  options: {
    includeGroupsApi?: boolean;
    fetch?: typeof fetch;
    putLimit?: typeof putLimitMock;
    api?: Pick<OfficerApi, "fetchPoliciesPage" | "deleteLimit">;
    auth?: RenderWithApiOptions["auth"];
  } = {},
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
              <Limits />
            </SidebarProvider>
          </MemoryRouter>
        </DisplayPreferencesProvider>
      </ThemeProvider>
    </I18nextProvider>,
    {
      auth: options.auth,
      fetch:
        options.fetch ??
        (async (input) => {
          if (String(input) !== "/app/api/v1/limits/duplicate-orders")
            throw new Error(String(input));
          return jsonResponse({ enabled: false });
        }),
      api: {
        fetchAccounts: fetchAccountsMock,
        fetchAssets: fetchAssetsMock,
        fetchBalancesPage: fetchBalancesPageMock,
        addLimit: addLimitMock,
        putLimit: options.putLimit ?? putLimitMock,
        deleteLimit: deleteLimitMock,
        ...(options.includeGroupsApi ? { fetchGroups: fetchGroupsMock } : {}),
        ...options.api,
      },
    },
  );
}

it("keeps an unlisted policy account local", async () => {
  renderLimits("/policies", { auth: { visibility: limitedAccountVisibility } });
  const input = screen.getByLabelText("Filter by account");
  fireEvent.change(input, { target: { value: "unlisted-account" } });

  await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalled());
  expect(input).toHaveValue("unlisted-account");
  expect(
    screen.getByRole("button", { name: /global account filter/i }),
  ).toBeDisabled();
});

function renderLimitDialog(
  editing: Limit | null,
  api: Partial<Pick<OfficerApi, "addLimit" | "putLimit">> = {},
  auth: RenderWithApiOptions["auth"] = {},
) {
  const onOpenChange = vi.fn();
  const onSaved = vi.fn();
  render(
    <I18nextProvider i18n={i18n}>
      <LimitDialog
        open
        editing={editing}
        orderSizeCounts={{
          reject: 1,
          review_without_hold: 0,
          review_with_hold: 0,
        }}
        onOpenChange={onOpenChange}
        onSaved={onSaved}
      />
    </I18nextProvider>,
    {
      auth,
      api: {
        fetchAccounts: fetchAccountsMock,
        fetchAssets: fetchAssetsMock,
        fetchBalancesPage: fetchBalancesPageMock,
        addLimit: addLimitMock,
        putLimit: putLimitMock,
        ...api,
      },
    },
  );
  return { onOpenChange, onSaved };
}

/** The dialog over the real client; `fetchMock` answers every limit write. */
function renderLimitDialogOverFetch(
  editing: Limit | null,
  answer: () => Response,
) {
  const fetchMock = vi.fn<typeof fetch>(async () => answer());
  const { addLimit, putLimit } = makeApi(fetchMock);
  renderLimitDialog(editing, { addLimit, putLimit });
  return {
    dialog: screen.getByRole("dialog"),
    fetchMock,
    /** Method and body of the only write sent. */
    write: () => {
      expect(fetchMock).toHaveBeenCalledTimes(1);
      const [, init] = fetchMock.mock.calls[0];
      return [init?.method, JSON.parse(String(init?.body))];
    },
  };
}

beforeEach(async () => {
  vi.clearAllMocks();
  await i18n.changeLanguage("en");
  useLimitsMock.mockReturnValue(readyPage());
  useSpotFundsModeMock.mockReturnValue({
    load: {
      state: "ready",
      data: { mode: "enforce", stored: false, accountsWithoutCurrency: [] },
      error: null,
    },
    reload: vi.fn(),
  });
  fetchAccountsMock.mockResolvedValue([]);
  fetchAssetsMock.mockResolvedValue([]);
  fetchGroupsMock.mockResolvedValue([]);
  fetchBalancesPageMock.mockResolvedValue({ items: [], total: 0 });
  addLimitMock.mockResolvedValue(undefined);
  putLimitMock.mockResolvedValue(undefined);
  deleteLimitMock.mockResolvedValue(undefined);
});

it("reports an unknown policy kind in the list response", async () => {
  const { useLimitsPage: useActualLimitsPage } =
    await vi.importActual<typeof UseLimitsModule>("@/api/useLimits");
  useLimitsMock.mockImplementation(useActualLimitsPage);
  const rate = {
    kind: "rate_limit",
    mode: "reject",
    scope: "account",
    account: "desk-alpha",
    asset: "",
    values: { rate: { windowMs: 60000, maxOrders: 20 } },
  };
  const unknown = {
    ...rate,
    kind: "exposure_limit",
    values: { exposure: { maxNotional: "10000" } },
  };
  const fetchStub = vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input), "http://localhost");
    if (url.pathname !== "/app/api/v1/limits" || init?.method !== "GET") {
      throw new Error(`Unexpected ${init?.method} ${url.pathname}`);
    }
    const policy = url.searchParams.get("policy");
    const policies =
      policy === null ? [rate, unknown] : policy === "rate" ? [rate] : [];
    return jsonResponse({ policies, total: policies.length });
  });
  renderLimits("/policies", { api: makeApi(fetchStub) });

  expect(await screen.findByText(/exposure_limit/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Retry" })).toBeVisible();
  expect(screen.queryByRole("table")).not.toBeInTheDocument();
  expect(fetchStub.mock.calls.map(([, init]) => init?.method)).not.toContain(
    "DELETE",
  );
});

/** The global funds limit mode policy row as GET /limits lists it. */
function modeLimit(mode: SpotFundsLimitMode): Limit {
  return {
    policy: "spot_funds_limit_mode",
    mode: null,
    scope: "global",
    account: "",
    accountGroup: "",
    asset: "",
    values: { mode },
  };
}

/** Make the funds-mode hook answer `mode` with `accountsWithoutCurrency`, and
 *  return the reload it hands the page. */
function answerFundsMode(
  mode: SpotFundsLimitMode,
  accountsWithoutCurrency: string[],
) {
  const reload = vi.fn();
  const poll: PollingResult<SpotFundsLimitModeState> = {
    load: {
      state: "ready",
      data: { mode, stored: true, accountsWithoutCurrency },
      error: null,
    },
    reload,
  };
  useSpotFundsModeMock.mockReturnValue(poll);
  return reload;
}

describe("Limits order-size barrier modes", () => {
  function barrier(mode: RuleMode, account = ""): Limit {
    return {
      policy: "order_size_limit",
      mode,
      scope: account ? "account" : "broker",
      account,
      accountGroup: "",
      asset: "",
      values: { max_quantity: "10" },
    };
  }

  function answerBarriers(rows: Limit[]) {
    useLimitsMock.mockImplementation((filters) =>
      readyPage(
        filters?.policy === "order_size"
          ? rows.filter((row) => row.mode === filters.mode)
          : rows,
      ),
    );
  }

  it.each([
    ["review_without_hold", "Review without hold", 0],
    ["review_without_hold", "Review without hold", 1],
    ["review_with_hold", "Review with hold", 0],
    ["review_with_hold", "Review with hold", 1],
  ] as const)(
    "confirms adding %s only when its existing count is zero (%s, %s)",
    async (mode, label, count) => {
      const user = userEvent.setup();
      answerBarriers([barrier("reject"), ...(count ? [barrier(mode)] : [])]);
      renderLimits();
      await user.click(
        screen.getAllByRole("button", { name: "Add policy" })[0],
      );
      const dialog = screen.getByRole("dialog");
      await chooseInDialog(user, dialog, 0, "Order size limit");
      expect(
        within(dialog).getByRole("radio", { name: "Reject" }),
      ).toBeChecked();
      await user.click(within(dialog).getByRole("radio", { name: label }));
      await user.type(within(dialog).getByLabelText("Max quantity"), "20");
      await user.click(
        within(dialog).getByRole("button", { name: "Add policy" }),
      );
      if (count === 0) {
        const confirm = await screen.findByRole("alertdialog", {
          name: "Rebuild risk engine?",
        });
        expect(addLimitMock).not.toHaveBeenCalled();
        await user.click(
          within(confirm).getByRole("button", { name: "Rebuild and apply" }),
        );
      } else {
        expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
      }
      await waitFor(() =>
        expect(addLimitMock).toHaveBeenCalledWith(
          expect.objectContaining({
            mode,
            policy: "order_size_limit",
            values: { max_quantity: "20" },
          }),
          "reject",
          "reject",
        ),
      );
      expect(useLimitsMock).toHaveBeenCalledWith(
        expect.objectContaining({ policy: "order_size", mode: "reject" }),
        true,
      );
      expect(useLimitsMock).toHaveBeenCalledWith(
        expect.objectContaining({
          policy: "order_size",
          mode,
        }),
        true,
      );
    },
  );

  it.each([
    ["review_without_hold", "Review without hold", 1],
    ["review_without_hold", "Review without hold", 2],
    ["review_with_hold", "Review with hold", 1],
    ["review_with_hold", "Review with hold", 2],
  ] as const)(
    "confirms deleting the last %s barrier (%s, count %s)",
    async (mode, label, count) => {
      const user = userEvent.setup();
      answerBarriers([
        barrier("reject"),
        barrier(mode),
        ...(count === 2 ? [barrier(mode, "another")] : []),
      ]);
      renderLimits();
      const row = screen.getAllByText(label)[0].closest("tr")!;
      await user.click(
        within(row).getByRole("button", { name: "Delete Order size limit" }),
      );
      const confirm = await screen.findByRole("alertdialog", {
        name: "Delete policy barrier?",
      });
      expect(
        within(confirm).getByText(new RegExp(`in mode ${label}`)),
      ).toBeInTheDocument();
      if (count === 1) {
        expect(
          within(confirm).getByText(/rebuilds the risk engine/),
        ).toBeInTheDocument();
      } else {
        expect(
          within(confirm).queryByText(/rebuilds the risk engine/),
        ).not.toBeInTheDocument();
      }
      await user.click(within(confirm).getByRole("button", { name: "Delete" }));
      await waitFor(() =>
        expect(deleteLimitMock).toHaveBeenCalledWith({
          policy: "order_size_limit",
          mode,
          scope: "broker",
          account: "",
          accountGroup: "",
          asset: "",
        }),
      );
    },
  );

  it("rejects an order-size barrier without a mode", () => {
    answerBarriers([{ ...barrier("reject"), mode: null }]);
    expect(() => renderLimits()).toThrow("Missing or unknown limit rule mode");
  });

  it("shows reject and review barriers on the same target as two rows with their modes", () => {
    answerBarriers([barrier("reject"), barrier("review_without_hold")]);
    const errors = vi.spyOn(console, "error");
    renderLimits();
    const rows = within(screen.getByRole("table")).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("Reject")).toBeInTheDocument();
    expect(
      within(rows[1]).getByText("Review without hold"),
    ).toBeInTheDocument();
    expect(
      errors.mock.calls.some((call) => String(call[0]).includes("same key")),
    ).toBe(false);
    errors.mockRestore();
  });

  it("locks the existing order-size mode on edit and preserves it in the write", async () => {
    const user = userEvent.setup();
    renderLimitDialog(barrier("review_without_hold"));
    const dialog = screen.getByRole("dialog");
    const review = within(dialog).getByRole("radio", {
      name: "Review without hold",
    });
    const reject = within(dialog).getByRole("radio", { name: "Reject" });
    expect(review).toBeChecked();
    expect(review).toBeDisabled();
    expect(reject).toBeDisabled();
    await user.click(reject);
    expect(review).toBeChecked();
    const quantity = within(dialog).getByLabelText("Max quantity");
    await user.clear(quantity);
    await user.type(quantity, "25");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(putLimitMock).toHaveBeenCalledWith(
        expect.objectContaining({
          mode: "review_without_hold",
          values: { max_quantity: "25" },
        }),
        "reject",
        "reject",
      ),
    );
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });
});

describe("Limits video guides", () => {
  it.each(["empty", "mode only"])(
    "shows guides for %s policies",
    async (variant) => {
      useLimitsMock.mockReturnValue(
        readyPage(variant === "empty" ? [] : [modeLimit("enforce")]),
      );
      await act(async () => {
        renderLimits();
      });

      for (const [name, id] of [
        ["Video: order size limit", "aXXWLLw3Jm0"],
        ["Video: order rate limit", "BpQoS5UUEsU"],
        ["Video: stopping on P&L", "kkcir-NpZBA"],
      ]) {
        expect(screen.getByRole("link", { name })).toHaveAttribute(
          "href",
          `https://www.youtube.com/watch?v=${id}`,
        );
      }
      if (variant === "mode only") {
        expect(policyRow("Funds limit mode")).toBeInTheDocument();
      }
    },
  );

  it("hides guides with a second policy", async () => {
    useLimitsMock.mockReturnValue(
      readyPage([modeLimit("enforce"), accountRateLimit("acc-1")]),
    );
    await act(async () => {
      renderLimits();
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });

  it("hides guides for a single operator-created policy", async () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("acc-1")]));
    await act(async () => {
      renderLimits();
    });
    expect(
      screen.queryByRole("link", { name: /^Video:/ }),
    ).not.toBeInTheDocument();
  });

  it.each(["account=desk", "accountGroup=desk", "asset=USD", "policy=rate"])(
    "hides guides with filter %s",
    async (filter) => {
      await act(async () => {
        renderLimits(`/policies?${filter}`);
      });
      expect(
        screen.queryByRole("link", { name: /^Video:/ }),
      ).not.toBeInTheDocument();
    },
  );

  it.each(["account=desk", "accountGroup=desk", "asset=USD", "policy=rate"])(
    "shows the no-match state, not the first-policy prompt, with filter %s",
    async (filter) => {
      useLimitsMock.mockReturnValue(readyPage([]));
      await act(async () => {
        renderLimits(`/policies?${filter}`);
      });
      expect(screen.getByText("No matching policies")).toBeInTheDocument();
      expect(screen.queryByText("No policies yet")).not.toBeInTheDocument();
    },
  );

  it("keeps guides hidden when the cleared account draft has not been applied", async () => {
    await act(async () => {
      renderLimits("/policies?account=zzz");
    });
    fireEvent.change(screen.getByLabelText("Filter by account"), {
      target: { value: "" },
    });
    expect(
      latestPolicyFiltersMatching((filters) => filters?.policy === "all")
        ?.account,
    ).toBe("zzz");
    expect(screen.getByText("No matching policies")).toBeInTheDocument();
    expect(screen.queryAllByRole("link", { name: /^Video:/ })).toHaveLength(0);
  });

  it.each(["loading", "error", "stale"])(
    "hides guides while %s",
    async (state) => {
      useLimitsMock.mockReturnValue({
        load:
          state === "stale"
            ? {
                state: "ready",
                data: { items: [], total: 0 },
                error: "Offline",
              }
            : state === "loading"
              ? { state: "loading", data: null, error: null }
              : { state: "error", data: null, error: "Offline" },
        reload: vi.fn(),
      });
      await act(async () => {
        renderLimits();
      });
      expect(
        screen.queryByRole("link", { name: /^Video:/ }),
      ).not.toBeInTheDocument();
    },
  );
});

describe("LimitDialog video guides", () => {
  function guides(): (string | null)[] {
    return within(screen.getByRole("dialog"))
      .queryAllByRole("link", { name: /^Video guide on YouTube:/ })
      .map((link) => link.getAttribute("aria-label"));
  }

  it("ends the policy row with the policy's guide and the mode row with the review guide", () => {
    renderLimitDialog(accountRateLimit("acc-1"));

    expect(guides()).toEqual([
      "Video guide on YouTube: order rate limit",
      "Video guide on YouTube: reviewing an order",
    ]);
    expect(
      within(screen.getByRole("dialog")).getByRole("link", {
        name: "Video guide on YouTube: reviewing an order",
      }),
    ).toHaveAttribute("href", "https://www.youtube.com/watch?v=qE-WXp3Sz78");
  });

  it("ends the policy row of the funds limit mode with the balances guide and its mode row with the waiting order guide", () => {
    renderLimitDialog(modeLimit("enforce"));

    expect(guides()).toEqual([
      "Video guide on YouTube: why Officer needs balances",
      "Video guide on YouTube: an order waiting for review",
    ]);
    const guide = within(screen.getByRole("dialog")).getByRole("link", {
      name: "Video guide on YouTube: an order waiting for review",
    });
    expect(guide).toHaveAttribute(
      "href",
      "https://www.youtube.com/watch?v=qE-WXp3Sz78&t=50s",
    );
    expect(guide.previousElementSibling).toHaveTextContent(/^Mode$/);
  });
});

describe("Limits currency warning", () => {
  beforeEach(() => {
    registerRoute({ id: "accounts", path: "/accounts", order: 1 });
    return () => unregisterRoute("accounts");
  });

  it("renders the hook's warning above the policy filter bar and table, with no mode card", () => {
    answerFundsMode("track_only", ["desk-a"]);
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk-a")]));
    renderLimits();

    expect(useSpotFundsModeMock).toHaveBeenCalled();
    const warning = screen.getByText(
      "P&L bounds block accounts without a currency",
    );
    expect(screen.queryByRole("radiogroup")).not.toBeInTheDocument();
    expect(screen.queryByText("Spot Funds limit mode")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "desk-a" })).toHaveAttribute(
      "href",
      "/accounts?code=desk-a&codeMatch=exact",
    );
    const filter = screen.getByLabelText("Filter by account");
    const table = screen.getByRole("table");
    for (const later of [filter, table]) {
      expect(
        warning.compareDocumentPosition(later) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
  });

  it("passes the hook's load failure and retry to the warning", async () => {
    const user = userEvent.setup();
    const reload = vi.fn();
    useSpotFundsModeMock.mockReturnValue({
      load: { state: "error", data: null, error: "mode unavailable" },
      reload,
    });
    renderLimits();

    expect(
      screen.getByText("Could not load Spot Funds limit mode"),
    ).toBeInTheDocument();
    expect(screen.getByText("mode unavailable")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("refreshes the warning after a policy is saved from the dialog", async () => {
    const user = userEvent.setup();
    const reload = answerFundsMode("enforce", []);
    useLimitsMock.mockReturnValue(readyPage([modeLimit("enforce")]));
    renderLimits();
    await user.click(
      within(policyRow("Funds limit mode")).getByRole("button", {
        name: "Edit Funds limit mode",
      }),
    );
    const dialog = screen.getByRole("dialog");
    await user.click(
      within(dialog).getByRole("radio", {
        name: "Accounting without blocking",
      }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putLimitMock).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
  });

  it("refreshes the warning after a policy is deleted", async () => {
    const user = userEvent.setup();
    const reload = answerFundsMode("track_only", ["desk-a"]);
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk-a")]));
    renderLimits();

    const confirm = await openDeleteConfirm(user, "Rate limit");
    await user.click(within(confirm).getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(deleteLimitMock).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
  });
});

describe("Limits funds limit mode policy", () => {
  it.each([
    ["enforce", "Check funds"],
    ["review_with_hold", "Review with hold"],
    ["review_without_hold", "Review without hold"],
    ["track_only", "Accounting without blocking"],
  ] as const)(
    "shows the localized name of the %s mode, never the wire value",
    (mode, name) => {
      useLimitsMock.mockReturnValue(readyPage([modeLimit(mode)]));
      renderLimits();

      const row = within(policyRow("Funds limit mode"));
      expect(row.getByText("mode")).toBeInTheDocument();
      expect(row.getByText(name)).toBeInTheDocument();
      expect(row.queryByText(mode)).not.toBeInTheDocument();
    },
  );

  it("keeps the chips of the other kinds as stored", () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("acc-1")]));
    renderLimits();

    const row = within(policyRow("Rate limit"));
    expect(row.getByText("max_orders")).toBeInTheDocument();
    expect(row.getByText("100")).toBeInTheDocument();
    expect(row.getByText("1s")).toBeInTheDocument();
    expect(row.getByText("Reject")).toBeInTheDocument();
  });

  it("cuts the decimals of a limit's chips and nothing else", () => {
    storeDecimals(2);
    const target = {
      scope: "broker",
      mode: "reject",
      account: "",
      accountGroup: "",
      asset: "",
    } as const;
    useLimitsMock.mockReturnValue(
      readyPage([
        accountRateLimit("acc-1"),
        {
          ...target,
          policy: "order_size_limit",
          values: { max_quantity: "1.98765", max_notional: "1000" },
        },
        {
          ...target,
          policy: "position_limit",
          values: { max_position: "2.5", max_short: "5.98765" },
        },
        {
          ...target,
          policy: "spot_funds_pnl_bounds_kill_switch",
          values: {
            currency: "USD",
            lower_bound: "-3.98765",
            upper_bound: "4.98765",
          },
        },
      ]),
    );
    renderLimits();
    const rows = within(screen.getByRole("table")).getAllByRole("row");
    for (const [index, shown] of [
      ["100", "1s"],
      ["1.98", "1000.00"],
      ["2.50", "5.98"],
      ["USD", "-3.98", "4.98"],
    ].entries()) {
      for (const value of shown) {
        expect(within(rows[index + 1]).getByText(value)).toBeVisible();
      }
    }
    expect(screen.getByRole("button", { name: "Decimals: 2" })).toBeVisible();
  });

  it("filters by the funds limit mode without polling its count", async () => {
    const user = userEvent.setup();
    renderLimits();

    // The mode never rebuilds the engine, so no rebuild warning reads its
    // count and the page does not ask for it.
    expect(
      latestPolicyFiltersMatching(
        (filters) =>
          filters?.policy === "spot_funds_limit_mode" && filters.limit === 1,
      ),
    ).toBeUndefined();

    const policyField = screen.getByText("Filter by policy").parentElement;
    if (!policyField) {
      throw new Error("policy filter field not found");
    }
    await user.click(within(policyField).getByRole("combobox"));
    await user.click(screen.getByRole("option", { name: "Funds limit mode" }));

    expect(
      latestPolicyFiltersMatching(
        (filters) =>
          filters?.policy === "spot_funds_limit_mode" && filters.limit !== 1,
      ),
    ).toEqual(expect.objectContaining({ policy: "spot_funds_limit_mode" }));
    expect(
      within(screen.getByText(/One mode for all accounts/)).getByRole("link", {
        name: "Details",
      }),
    ).toHaveAttribute(
      "href",
      "https://officer.openpit.dev/how-it-works/fund-check-modes/?officer",
    );
  });

  it("accepts the funds limit mode filter from the URL", () => {
    renderLimits("/policies?policy=spot_funds_limit_mode");

    expect(
      latestPolicyFiltersMatching(
        (filters) =>
          filters?.policy === "spot_funds_limit_mode" && filters.limit !== 1,
      ),
    ).toEqual(expect.objectContaining({ policy: "spot_funds_limit_mode" }));
  });

  it("warns of an engine rebuild when the last rate limit is deleted", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("acc-1")]));
    renderLimits();

    const confirm = await openDeleteConfirm(user, "Rate limit");

    expect(
      within(confirm).getByText(/rebuilds the risk engine/),
    ).toBeInTheDocument();
  });

  it("keeps the permanent mode editable without a delete action", () => {
    useLimitsMock.mockReturnValue(readyPage([modeLimit("track_only")]));
    renderLimits();
    const row = within(policyRow("Funds limit mode"));
    expect(
      row.getByRole("button", { name: "Edit Funds limit mode" }),
    ).toBeEnabled();
    expect(
      row.queryByRole("button", { name: "Delete Funds limit mode" }),
    ).not.toBeInTheDocument();
    expect(deleteLimitMock).not.toHaveBeenCalled();
  });
});

describe("Limits identity filters", () => {
  it("renders the self-computed PnL policy", () => {
    useLimitsMock.mockReturnValue(
      readyPage([
        {
          policy: "spot_funds_pnl_bounds_kill_switch",
          mode: "reject",
          scope: "account_group",
          account: "",
          accountGroup: "desk-a",
          asset: "",
          values: { currency: "USD", lower_bound: "-1000" },
        },
      ]),
    );

    renderLimits();

    expect(screen.getByText("Realized P&L kill switch")).toBeInTheDocument();
    expect(screen.getByText("desk-a")).toBeInTheDocument();
    expect(screen.getByText("USD")).toBeInTheDocument();
  });

  it("accepts the self-computed PnL policy filter from the URL", () => {
    renderLimits("/policies?policy=spot_funds_pnl_bounds");

    expect(
      latestPolicyFiltersMatching(
        (filters) => filters?.policy === "spot_funds_pnl_bounds",
      ),
    ).toEqual(expect.objectContaining({ policy: "spot_funds_pnl_bounds" }));
  });

  it("accepts the SpotFunds account-group filter from the URL", () => {
    renderLimits("/policies?policy=spot_funds_pnl_bounds&accountGroup=desk-a");

    expect(
      latestPolicyFiltersMatching(
        (filters) =>
          filters?.policy === "spot_funds_pnl_bounds" &&
          filters.accountGroup === "desk-a",
      ),
    ).toEqual(
      expect.objectContaining({
        policy: "spot_funds_pnl_bounds",
        accountGroup: "desk-a",
      }),
    );
  });

  it("loads group suggestions", async () => {
    renderLimits("/policies", { includeGroupsApi: true });

    await waitFor(() => expect(fetchGroupsMock).toHaveBeenCalled());
  });

  it("applies account and asset filters when Enter is pressed", async () => {
    const user = userEvent.setup();
    renderLimits();

    await user.type(screen.getByLabelText("Filter by account"), "desk-alpha");
    await user.type(screen.getByLabelText("Filter by asset"), "AAPL");
    expect(lastPolicyFilters()).not.toEqual(
      expect.objectContaining({ account: "desk-alpha", asset: "AAPL" }),
    );

    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(
        latestPolicyFiltersMatching(
          (filters) =>
            filters?.account === "desk-alpha" && filters.asset === "AAPL",
        ),
      ).toEqual(
        expect.objectContaining({
          account: "desk-alpha",
          asset: "AAPL",
        }),
      ),
    );
  });

  it("applies an asset suggestion when it is selected", async () => {
    const user = userEvent.setup();
    fetchAssetsMock.mockResolvedValue([{ code: "AAPL" }]);
    renderLimits();

    await user.type(screen.getByLabelText("Filter by asset"), "AA");
    await waitFor(() => expect(fetchAssetsMock).toHaveBeenCalled());
    await user.click(await screen.findByRole("option", { name: "AAPL" }));

    await waitFor(() =>
      expect(
        latestPolicyFiltersMatching((filters) => filters?.asset === "AAPL"),
      ).toEqual(
        expect.objectContaining({
          asset: "AAPL",
        }),
      ),
    );
  });

  it("keeps the account group in the shared filter link", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    renderLimits(
      "/policies?policy=spot_funds_pnl_bounds&account=acc-1" +
        "&accountGroup=desk-a&asset=BTC",
    );

    fireEvent.click(
      screen.getByRole("button", {
        name: "Copy a link to the current filter set",
      }),
      { ctrlKey: true },
    );

    expect(open).toHaveBeenCalledTimes(1);
    const shared = new URL(open.mock.calls[0][0] as string);
    expect(shared.pathname).toBe("/policies");
    expect(shared.searchParams.get("account")).toBe("acc-1");
    expect(shared.searchParams.get("accountGroup")).toBe("desk-a");
    expect(shared.searchParams.get("asset")).toBe("BTC");
    expect(shared.searchParams.get("policy")).toBe("spot_funds_pnl_bounds");
  });
});

describe("LimitDialog framework controls", () => {
  it("creates a position ceiling through the dialog with its exact value", async () => {
    const user = userEvent.setup();
    renderLimits();
    const dialog = await openAddDialog(user);
    await chooseInDialog(user, dialog, 0, "Position limit");
    expect(within(dialog).getAllByRole("combobox")[0]).toHaveTextContent(
      "account_asset",
    );
    await user.type(within(dialog).getByLabelText("Account"), "acc-1");
    await user.type(within(dialog).getByLabelText("Asset"), "AAPL");
    await user.type(
      within(dialog).getByLabelText("Max position"),
      "+10.000000010",
    );
    expect(within(dialog).getByLabelText("Max position")).toHaveValue(
      "+10.000000010",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(
      screen.queryByText(/rebuilds the risk engine/),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Rebuild and apply" }),
    ).not.toBeInTheDocument();
    await waitFor(() =>
      expect(addLimitMock).toHaveBeenCalledWith(
        {
          policy: "position_limit",
          mode: "reject",
          scope: "account_asset",
          account: "acc-1",
          accountGroup: "",
          asset: "AAPL",
          values: { max_position: "+10.000000010" },
        },
        "reject",
        "reject",
      ),
    );
    expect(putLimitMock).not.toHaveBeenCalled();
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
  });

  it("keeps the add dialog open after a duplicate policy is rejected", async () => {
    const user = userEvent.setup();
    addLimitMock.mockRejectedValueOnce(
      new ApiError(i18n.t("errors:code.limit_exists"), "limit_exists", 409),
    );
    const { onOpenChange, onSaved } = renderLimitDialog(null);
    const dialog = screen.getByRole("dialog");
    await chooseInDialog(user, dialog, 0, "Position limit");
    await user.type(within(dialog).getByLabelText("Account"), "acc-1");
    await user.type(within(dialog).getByLabelText("Asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Max position"), "10");
    const addButton = within(dialog).getByRole("button", {
      name: "Add policy",
    });
    await user.click(addButton);

    expect(
      await within(dialog).findByText(
        "This policy already exists. Edit the existing policy instead.",
      ),
    ).toBeInTheDocument();
    expect(dialog).toBeInTheDocument();
    expect(addButton).toBeEnabled();
    expect(addLimitMock).toHaveBeenCalledTimes(1);
    expect(putLimitMock).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(onSaved).not.toHaveBeenCalled();
  });

  it("shows both position ceilings and selects their policy filter", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(
      readyPage([
        {
          policy: "position_limit",
          mode: "reject",
          scope: "account_asset",
          account: "acc-1",
          accountGroup: "",
          asset: "AAPL",
          values: { max_position: "10.00000001", max_short: "0.5" },
        },
      ]),
    );
    renderLimits();
    const row = within(policyRow("Position limit"));
    expect(row.getByText("max_position").parentElement).toHaveTextContent(
      "max_position=10.00000001",
    );
    expect(row.getByText("max_short").parentElement).toHaveTextContent(
      "max_short=0.5",
    );
    const field = screen.getByText("Filter by policy").parentElement;
    if (!field) {
      throw new Error("policy filter field not found");
    }
    await user.click(within(field).getByRole("combobox"));
    await user.click(screen.getByRole("option", { name: "Position limit" }));
    expect(
      latestPolicyFiltersMatching(
        (filters) => filters?.policy === "position" && filters.limit !== 1,
      ),
    ).toEqual(expect.objectContaining({ policy: "position" }));
  });

  it("accepts the position filter and ceiling sort from the URL", () => {
    renderLimits("/policies?policy=position&sort=maxPosition&order=desc");
    expect(
      latestPolicyFiltersMatching((filters) => filters?.limit !== 1),
    ).toEqual(
      expect.objectContaining({
        policy: "position",
        sort: "maxPosition",
        order: "desc",
      }),
    );
  });

  it("edits a position ceiling while locking its account and asset", async () => {
    const user = userEvent.setup();
    renderLimitDialog({
      policy: "position_limit",
      mode: "reject",
      scope: "account_asset",
      account: "acc-1",
      accountGroup: "",
      asset: "AAPL",
      values: { max_position: "100" },
    });
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByLabelText("Account")).toBeDisabled();
    expect(within(dialog).getByLabelText("Asset")).toBeDisabled();
    const ceiling = within(dialog).getByLabelText("Max position");
    await user.clear(ceiling);
    await user.type(ceiling, "0");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(putLimitMock).toHaveBeenCalledWith(
        {
          policy: "position_limit",
          mode: "reject",
          scope: "account_asset",
          account: "acc-1",
          accountGroup: "",
          asset: "AAPL",
          values: { max_position: "0" },
        },
        "reject",
        "reject",
      ),
    );
    expect(addLimitMock).not.toHaveBeenCalled();
  });

  it("deletes the last position ceiling without a rebuild warning", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(
      readyPage([
        {
          policy: "position_limit",
          mode: "reject",
          scope: "account_asset",
          account: "acc-1",
          accountGroup: "",
          asset: "AAPL",
          values: { max_position: "100" },
        },
      ]),
    );
    renderLimits();
    const confirm = await openDeleteConfirm(user, "Position limit");
    expect(
      within(confirm).queryByText(/rebuilds the risk engine/),
    ).not.toBeInTheDocument();
    await user.click(within(confirm).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(deleteLimitMock).toHaveBeenCalledWith({
        policy: "position_limit",
        mode: "reject",
        scope: "account_asset",
        account: "acc-1",
        accountGroup: "",
        asset: "AAPL",
      }),
    );
  });

  it("renders and submits only the quantity cap for an underlying-asset scope", async () => {
    const user = userEvent.setup();
    renderLimitDialog(null);

    const dialog = screen.getByRole("dialog");

    await chooseInDialog(user, dialog, 0, "Order size limit");

    const maxQuantity = within(dialog).getByLabelText("Max quantity");
    const maxNotional = within(dialog).getByLabelText("Max notional");
    await user.type(maxQuantity, "5");
    await user.type(maxNotional, "1000");

    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", { name: "Underlying asset" }),
    );

    expect(within(dialog).getByLabelText("Max quantity")).toHaveValue("5");
    expect(within(dialog).queryByLabelText("Max notional")).toBeNull();
    await user.type(within(dialog).getByLabelText("Asset"), "AAPL");
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );

    await waitFor(() =>
      expect(addLimitMock).toHaveBeenCalledWith(
        {
          policy: "order_size_limit",
          mode: "reject",
          scope: "underlying_asset",
          account: "",
          accountGroup: "",
          asset: "AAPL",
          values: { max_quantity: "5" },
        },
        "reject",
        "reject",
      ),
    );
  });

  it("restores a hidden order-size cap after returning to broker scope", async () => {
    const user = userEvent.setup();
    renderLimitDialog(null);

    const dialog = screen.getByRole("dialog");

    await chooseInDialog(user, dialog, 0, "Order size limit");
    await user.type(within(dialog).getByLabelText("Max quantity"), "5");
    await user.type(within(dialog).getByLabelText("Max notional"), "1000");

    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", { name: "Underlying asset" }),
    );

    expect(within(dialog).queryByLabelText("Max notional")).toBeNull();

    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(within(dialog).getByRole("option", { name: "Broker" }));

    expect(within(dialog).getByLabelText("Max notional")).toHaveValue("1000");
  });

  it("renders and submits only the notional cap for a settlement-asset scope", async () => {
    const user = userEvent.setup();
    renderLimitDialog(null);

    const dialog = screen.getByRole("dialog");

    await chooseInDialog(user, dialog, 0, "Order size limit");
    await user.type(within(dialog).getByLabelText("Max quantity"), "5");
    await user.type(within(dialog).getByLabelText("Max notional"), "1000");

    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", { name: "Settlement asset" }),
    );

    expect(within(dialog).queryByLabelText("Max quantity")).toBeNull();
    expect(within(dialog).getByLabelText("Max notional")).toHaveValue("1000");
    await user.type(within(dialog).getByLabelText("Asset"), "USD");
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );

    await waitFor(() =>
      expect(addLimitMock).toHaveBeenCalledWith(
        {
          policy: "order_size_limit",
          mode: "reject",
          scope: "settlement_asset",
          account: "",
          accountGroup: "",
          asset: "USD",
          values: { max_notional: "1000" },
        },
        "reject",
        "reject",
      ),
    );
  });

  it("uses clearable numeric steppers and pre-searches account and asset fields", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      { code: "acc-main", effectiveCurrency: "USD" },
    ]);
    fetchAssetsMock.mockResolvedValue([{ code: "AAPL" }]);
    renderLimits();

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");
    await chooseInDialog(user, dialog, 0, "Rate limit");
    const maxOrders = within(dialog).getByLabelText("Max orders");
    const maxOrdersControls = within(maxOrders.parentElement as HTMLElement);

    expect(maxOrders).toHaveAttribute("inputmode", "numeric");
    expect(
      maxOrdersControls.getByRole("button", { name: "Increase" }),
    ).toBeInTheDocument();
    expect(
      maxOrdersControls.getByRole("button", { name: "Decrease" }),
    ).toBeInTheDocument();

    await user.type(maxOrders, "5");
    await user.click(
      maxOrdersControls.getByRole("button", { name: "Clear field" }),
    );
    expect(maxOrders).toHaveValue("");
    await user.type(maxOrders, "1");
    for (const invalid of ["1,25", "1.25", "-2"]) {
      await user.tripleClick(maxOrders);
      await user.paste(invalid);
      expect(maxOrders).toHaveValue(invalid);
      expect(maxOrders).toHaveAccessibleDescription(
        "Enter a whole number, such as 10: digits only.",
      );
    }
    await user.clear(maxOrders);
    await user.type(maxOrders, "1");
    await user.keyboard("{ArrowUp}");
    expect(maxOrders).toHaveValue("2");

    await chooseInDialog(user, dialog, 0, "Order size limit");
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", {
        name: "Account + underlying asset",
      }),
    );

    const account = within(dialog).getByLabelText("Account");
    await user.type(account, "acc");
    await waitFor(() =>
      expect(fetchAccountsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "acc" }),
        expect.any(AbortSignal),
      ),
    );
    await user.click(await screen.findByRole("option", { name: "acc-main" }));
    expect(
      within(account.parentElement as HTMLElement).getByRole("button", {
        name: "Clear field",
      }),
    ).toBeInTheDocument();

    const asset = within(dialog).getByLabelText("Asset");
    await user.type(asset, "AA");
    await waitFor(() =>
      expect(fetchAssetsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "AA" }),
        expect.any(AbortSignal),
      ),
    );
    await user.click(await screen.findByRole("option", { name: "AAPL" }));
    expect(
      within(asset.parentElement as HTMLElement).getByRole("button", {
        name: "Clear field",
      }),
    ).toBeInTheDocument();
  });

  it("pre-searches and clears account groups", async () => {
    const user = userEvent.setup();
    fetchGroupsMock.mockResolvedValue([{ code: "desk-alpha" }]);
    renderLimits("/policies", { includeGroupsApi: true });

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");

    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", { name: "Account group" }),
    );

    const accountGroup = within(dialog).getByLabelText("Account group");
    await user.type(accountGroup, "desk");
    await waitFor(() =>
      expect(fetchGroupsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "desk" }),
        expect.any(AbortSignal),
      ),
    );
    await user.click(await screen.findByRole("option", { name: "desk-alpha" }));
    await user.click(
      within(accountGroup.parentElement as HTMLElement).getByRole("button", {
        name: "Clear field",
      }),
    );
    expect(accountGroup).toHaveValue("");
  });

  it.each([
    ["Realized", "spot_funds_pnl_bounds_kill_switch"],
    ["Unrealized", "spot_funds_unrealized_pnl_bounds_kill_switch"],
    ["Total", "spot_funds_total_pnl_bounds_kill_switch"],
  ] as const)(
    "uses the account currency for a %s PnL barrier",
    async (label, policy) => {
      const user = userEvent.setup();
      fetchAccountsMock.mockResolvedValue([
        { code: "acc-usd", effectiveCurrency: "USD" },
      ]);
      renderLimits();

      await user.click(
        screen.getAllByRole("button", { name: "Add policy" })[0],
      );
      const dialog = screen.getByRole("dialog");

      await chooseInDialog(
        user,
        dialog,
        0,
        `${label} profit and loss kill switch`,
      );
      const currencyValidationMessage = within(dialog).getByText(
        `Enter Currency for ${label} profit and loss kill switch`,
      );
      const currencyWithValidation = within(dialog).getByLabelText("Currency");
      expect(currencyValidationMessage).toHaveAttribute(
        "id",
        "kind-currency-error",
      );
      expect(currencyWithValidation).toHaveAttribute("aria-invalid", "true");
      expect(currencyWithValidation).toHaveAttribute(
        "aria-errormessage",
        currencyValidationMessage.id,
      );
      expect(
        within(dialog).getByText(
          "Currency and at least one P&L bound are required.",
        ),
      ).toBeInTheDocument();
      await user.type(currencyWithValidation, "EUR");
      await user.click(within(dialog).getAllByRole("combobox")[0]);
      await user.click(within(dialog).getByRole("option", { name: "Account" }));

      const account = within(dialog).getByLabelText("Account");
      await user.type(account, "acc");
      await waitFor(() =>
        expect(fetchAccountsMock).toHaveBeenCalledWith(
          expect.objectContaining({ code: "acc" }),
          expect.any(AbortSignal),
        ),
      );
      await user.click(await screen.findByRole("option", { name: "acc-usd" }));

      await waitFor(() =>
        expect(within(dialog).getByLabelText("Currency")).toHaveValue("USD"),
      );
      const currency = within(dialog).getByLabelText("Currency");
      expect(currency).toBeDisabled();
      expect(currency).toHaveAccessibleDescription(
        "Currency is taken from the account.",
      );
      expect(
        within(currency.parentElement as HTMLElement).queryByRole("button", {
          name: "Clear field",
        }),
      ).toBeNull();
      await user.type(currency, "EUR");
      expect(currency).toHaveValue("USD");
      await user.type(within(dialog).getByLabelText("Lower bound"), "-100");

      await user.click(
        within(dialog).getByRole("button", { name: "Add policy" }),
      );
      expect(
        screen.queryByRole("button", { name: "Rebuild and apply" }),
      ).not.toBeInTheDocument();
      await waitFor(() =>
        expect(addLimitMock).toHaveBeenCalledWith(
          {
            policy,
            mode: "reject",
            scope: "account",
            account: "acc-usd",
            accountGroup: "",
            asset: "",
            values: { currency: "USD", lower_bound: "-100" },
          },
          "reject",
          "reject",
        ),
      );
    },
  );

  it("names the held assets without a quote on the account a P&L bound covers", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      { code: "acc-usd", effectiveCurrency: "USD" },
    ]);
    fetchBalancesPageMock.mockResolvedValue({
      items: [
        {
          asset: "BNB",
          available: "1",
          held: "0",
          accountCurrency: "USD",
          unrealizedPnl: "",
          unrealizedPnlHaltReason: "",
        },
      ],
      total: 1,
    });
    renderLimits();
    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");
    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(within(dialog).getByRole("option", { name: "Account" }));
    expect(fetchBalancesPageMock).not.toHaveBeenCalled();

    await user.type(within(dialog).getByLabelText("Account"), "acc");
    await user.click(await screen.findByRole("option", { name: "acc-usd" }));

    expect(
      await within(dialog).findByText(
        "Held assets without a quote now: BNB/USD. Settling a trade or a " +
          "commission in one of them, or covering a short position whose " +
          "proceeds are in one of them, can stop the P&L calculation of the " +
          "account, and this bound then blocks it. First add the pairs to a " +
          "source under Market data and restart the feeds.",
      ),
    ).toBeVisible();
    expect(fetchBalancesPageMock).toHaveBeenCalledWith(
      { account: "acc-usd", groupCode: undefined, limit: 1000 },
      expect.any(AbortSignal),
    );
  });

  const unquoted = (asset: string) => ({
    items: [
      {
        asset,
        available: "1",
        held: "0",
        accountCurrency: "USD",
        unrealizedPnl: "",
        unrealizedPnlHaltReason: "",
      },
    ],
    total: 1,
  });
  const bound = (fields: Partial<Limit>): Limit => ({
    policy: "spot_funds_unrealized_pnl_bounds_kill_switch",
    mode: "reject",
    scope: "account",
    account: "acc-usd",
    accountGroup: "",
    asset: "",
    values: { currency: "USD", lower_bound: "-100" },
    ...fields,
  });

  it("checks held assets when the account lookup fails", async () => {
    fetchAccountsMock.mockRejectedValue(new Error("no rights"));
    fetchBalancesPageMock.mockResolvedValue(unquoted("BNB"));
    renderLimitDialog(bound({}));

    expect(
      await screen.findByText(
        /BNB\/USD\. While the quote is missing, this bound can block an account with an open position in one of them\./,
      ),
    ).toBeVisible();
  });

  it.each(["balances.list.get", "market-data.list.get"])(
    "does not check held assets without the right to %s",
    async (denied) => {
      renderLimitDialog(
        bound({}),
        {},
        { can: (routeId: string) => routeId !== denied },
      );

      expect(screen.getByText(/^Price fail-safe:/)).toBeVisible();
      expect(fetchBalancesPageMock).not.toHaveBeenCalled();
    },
  );

  it("drops the held assets of the previous group at once", async () => {
    const user = userEvent.setup();
    fetchGroupsMock.mockResolvedValue([{ code: "desk-a" }, { code: "desk-b" }]);
    fetchBalancesPageMock.mockResolvedValueOnce(unquoted("BNB"));
    const second = deferred<ReturnType<typeof unquoted>>();
    fetchBalancesPageMock.mockReturnValueOnce(second.promise);
    renderLimits("/policies", { includeGroupsApi: true });
    const dialog = await openAddDialog(user);
    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await chooseInDialog(user, dialog, 1, "Account group");
    const form = within(dialog);
    await user.type(form.getByLabelText("Currency"), "USD");
    const group = form.getByLabelText("Account group");
    await user.type(group, "desk-a");
    expect(await form.findByText(/BNB\/USD/)).toBeVisible();

    await user.type(group, "{Backspace}b");
    expect(form.queryByText(/BNB\/USD/)).toBeNull();
    await waitFor(() =>
      expect(fetchBalancesPageMock).toHaveBeenLastCalledWith(
        { account: undefined, groupCode: "desk-b", limit: 1000 },
        expect.any(AbortSignal),
      ),
    );
    expect(form.queryByText(/BNB\/USD/)).toBeNull();
    await act(async () => second.resolve(unquoted("SOL")));
    expect(form.getByText(/SOL\/USD/)).toBeVisible();
  });

  it("closes after a PnL add when the account lookup finishes during the write", async () => {
    const user = userEvent.setup();
    const lookup = deferred<{ code: string; effectiveCurrency: string }[]>();
    const write = deferred<void>();
    fetchAccountsMock.mockReturnValue(lookup.promise);
    addLimitMock.mockReturnValueOnce(write.promise);
    renderLimits();

    const dialog = await openAddDialog(user);
    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await chooseInDialog(user, dialog, 1, "Account");
    const form = within(dialog);
    await user.type(form.getByLabelText("Currency"), "EUR");
    await user.type(form.getByLabelText("Lower bound"), "-100");
    await user.type(form.getByLabelText("Account"), "desk");
    await waitFor(() =>
      expect(fetchAccountsMock).toHaveBeenCalledWith(
        expect.objectContaining({ code: "desk" }),
        expect.any(AbortSignal),
      ),
    );
    await user.click(form.getByRole("button", { name: "Add policy" }));
    expect(addLimitMock).toHaveBeenCalledTimes(1);

    await act(async () =>
      lookup.resolve([{ code: "desk", effectiveCurrency: "USD" }]),
    );
    expect(form.getByLabelText("Currency")).toHaveValue("USD");
    await act(async () => write.resolve());
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("uses the current inherited account currency when editing a PnL barrier", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      { code: "acc-inherited", currency: "", effectiveCurrency: "JPY" },
    ]);
    renderLimitDialog({
      policy: "spot_funds_pnl_bounds_kill_switch",
      mode: "reject",
      scope: "account",
      account: "acc-inherited",
      accountGroup: "",
      asset: "",
      values: { currency: "USD", lower_bound: "-100" },
    });
    const dialog = screen.getByRole("dialog");
    await waitFor(() =>
      expect(within(dialog).getByLabelText("Currency")).toHaveValue("JPY"),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(putLimitMock).toHaveBeenCalledWith(
        expect.objectContaining({
          account: "acc-inherited",
          values: { currency: "JPY", lower_bound: "-100" },
        }),
        "reject",
        "reject",
      ),
    );
  });

  it("blocks an account PnL barrier without an effective currency", async () => {
    fetchAccountsMock.mockResolvedValue([{ code: "acc-no-currency" }]);
    renderLimitDialog({
      policy: "spot_funds_pnl_bounds_kill_switch",
      mode: "reject",
      scope: "account",
      account: "acc-no-currency",
      accountGroup: "",
      asset: "",
      values: { currency: "USD", lower_bound: "-100" },
    });
    const dialog = screen.getByRole("dialog");
    await waitFor(() =>
      expect(within(dialog).getByLabelText("Currency")).toHaveValue(""),
    );
    const currency = within(dialog).getByLabelText("Currency");
    expect(currency).toBeDisabled();
    expect(currency).not.toHaveAttribute("placeholder");
    expect(currency).toHaveAccessibleDescription(
      "The account has no currency. Set a currency on the account or its group before adding a P&L bound.",
    );
    expect(within(dialog).getByRole("button", { name: "Save" })).toBeDisabled();
    expect(putLimitMock).not.toHaveBeenCalled();
  });

  it("gives the policy a full row and states its fail-safe input", async () => {
    const user = userEvent.setup();
    renderLimits();

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");
    const choose = async (label: string) => {
      await chooseInDialog(user, dialog, 0, label);
    };

    await choose("Realized profit and loss kill switch");
    expect(within(dialog).getByText("Policy").parentElement).toHaveClass(
      "col-span-2",
    );
    expect(within(dialog).getByText(/^FX fail-safe:/)).toBeInTheDocument();
    expect(within(dialog).queryByText(/^Price fail-safe:/)).toBeNull();
    for (const label of [
      "Unrealized profit and loss kill switch",
      "Total profit and loss kill switch",
    ]) {
      await choose(label);
      expect(within(dialog).getByText(/^Price fail-safe:/)).toBeInTheDocument();
      expect(within(dialog).queryByText(/^FX fail-safe:/)).toBeNull();
    }
  });

  it("blocks a malformed PnL currency before submitting the form", async () => {
    const user = userEvent.setup();
    renderLimits();

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");

    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.type(within(dialog).getByLabelText("Currency"), "US D");
    await user.type(within(dialog).getByLabelText("Lower bound"), "-100");

    expect(
      within(dialog).getByText("Asset must not contain whitespace"),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: "Add policy" }),
    ).toBeDisabled();
    expect(addLimitMock).not.toHaveBeenCalled();
    expect(putLimitMock).not.toHaveBeenCalled();
  });

  it("binds asset and account consent to one position limit and cancels without retry", async () => {
    const user = userEvent.setup();
    const missingAsset = new ApiError(
      "missing AAPL",
      "asset_missing",
      404,
      undefined,
      undefined,
      "AAPL",
    );
    addLimitMock
      .mockRejectedValueOnce(missingAsset)
      .mockRejectedValueOnce(missingAsset)
      .mockRejectedValueOnce(
        new ApiError("missing desk", "account_missing", 404, undefined, "desk"),
      );
    renderLimits();
    const dialog = await openAddDialog(user);
    await chooseInDialog(user, dialog, 0, "Position limit");
    await user.type(within(dialog).getByLabelText("Account"), "desk");
    await user.type(within(dialog).getByLabelText("Asset"), "AAPL");
    await user.type(within(dialog).getByLabelText("Max position"), "10");
    const save = within(dialog).getByRole("button", { name: "Add policy" });
    await user.click(save);
    expect(await screen.findByRole("alertdialog")).toHaveTextContent("AAPL");
    await user.click(
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: "Cancel",
      }),
    );
    expect(addLimitMock).toHaveBeenCalledTimes(1);
    await user.click(save);
    await user.click(
      await screen.findByRole("button", { name: "Create asset" }),
    );
    expect(await screen.findByRole("alertdialog")).toHaveTextContent("desk");
    await user.click(
      screen.getByRole("button", { name: "Create account and continue" }),
    );
    const [original] = addLimitMock.mock.calls[0];
    expect(original).toMatchObject({
      account: "desk",
      asset: "AAPL",
      values: { max_position: "10" },
    });
    expect(addLimitMock.mock.calls).toEqual([
      [original, "reject", "reject"],
      [original, "reject", "reject"],
      [original, "reject", "create"],
      [original, "create", "create"],
    ]);
  });

  it.each(["submit", "close", "reopen"])(
    "refreshes a committed limit after %s without overlapping saves",
    async (change) => {
      const user = userEvent.setup();
      const page = readyPage();
      useLimitsMock.mockReturnValue(page);
      const pending = deferred<void>();
      addLimitMock.mockReturnValueOnce(pending.promise);
      renderLimits();
      const dialog = await openAddDialog(user);
      await chooseInDialog(user, dialog, 0, "Position limit");
      const form = within(dialog);
      const account = form.getByLabelText("Account");
      const asset = form.getByLabelText("Asset");
      const amount = form.getByLabelText("Max position");
      await user.type(account, "desk");
      await user.type(asset, "AAPL");
      await user.type(amount, "100");
      const save = form.getByRole("button", { name: "Add policy" });
      await user.click(save);
      if (change === "submit") {
        expect(amount).toBeDisabled();
        expect(account).toBeDisabled();
        expect(asset).toBeDisabled();
        expect(save).toBeDisabled();
        await user.click(save);
      } else {
        await user.keyboard("{Escape}");
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
        if (change === "reopen") {
          const reopened = await openAddDialog(user);
          expect(within(reopened).getByLabelText("Max orders")).toBeDisabled();
        }
      }
      expect(addLimitMock).toHaveBeenCalledTimes(1);
      expect(page.reload).not.toHaveBeenCalled();
      await act(async () => pending.resolve());
      expect(page.reload).toHaveBeenCalled();
      if (change === "reopen") {
        expect(screen.getByLabelText("Max orders")).toBeEnabled();
      } else {
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      }
    },
  );

  it("disables the scope and window unit selects during a rate limit add", async () => {
    const user = userEvent.setup();
    const pending = deferred<void>();
    addLimitMock.mockReturnValueOnce(pending.promise);
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk")]));
    renderLimits();
    const form = within(await openAddDialog(user));
    await user.type(form.getByLabelText("Max orders"), "5");
    await user.type(form.getByLabelText("Window"), "1");
    await user.click(form.getByRole("button", { name: "Add policy" }));
    const [scope, unit] = form.getAllByRole("combobox");
    expect(scope).toHaveAttribute("data-disabled");
    expect(unit).toHaveAttribute("data-disabled");
    await act(async () => pending.resolve());
  });

  it.each(["reopen", "mismatch"])(
    "discards a late account refusal after %s",
    async (change) => {
      const user = userEvent.setup();
      const pending = deferred<void>();
      addLimitMock.mockReturnValueOnce(pending.promise);
      renderLimits();
      const dialog = await openAddDialog(user);
      await chooseInDialog(user, dialog, 0, "Position limit");
      await user.type(within(dialog).getByLabelText("Account"), "desk");
      await user.type(within(dialog).getByLabelText("Asset"), "AAPL");
      await user.type(within(dialog).getByLabelText("Max position"), "10");
      await user.click(
        within(dialog).getByRole("button", { name: "Add policy" }),
      );
      if (change === "reopen") {
        await user.keyboard("{Escape}");
        await openAddDialog(user);
      }
      await act(async () => {
        pending.reject(
          new ApiError(
            "missing desk",
            "account_missing",
            404,
            undefined,
            change === "mismatch" ? "other" : "desk",
          ),
        );
      });
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
      expect(addLimitMock).toHaveBeenCalledTimes(1);
    },
  );

  it("offers to create a missing account and resubmits with missingAccount=create", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([]);
    addLimitMock.mockRejectedValueOnce(
      new ApiError(
        'block account: account "acc-new" does not exist',
        "account_missing",
        404,
        undefined,
        "acc-new",
      ),
    );
    addLimitMock.mockResolvedValueOnce({
      policy: "spot_funds_pnl_bounds_kill_switch",
      mode: "reject",
      scope: "account",
      account: "acc-new",
      accountGroup: "",
      asset: "",
      values: { currency: "USD", lower_bound: "-100" },
    });
    renderLimits();

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");

    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(within(dialog).getByRole("option", { name: "Account" }));

    const account = within(dialog).getByLabelText("Account");
    await user.type(account, "acc-new");
    await user.type(within(dialog).getByLabelText("Currency"), "USD");
    await user.type(within(dialog).getByLabelText("Lower bound"), "-100");

    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );
    // The PnL policy never requires an engine rebuild confirm, so this is the
    // account_missing confirm and only it.
    const confirmDialog = await screen.findByRole("alertdialog", {
      name: "Account does not exist",
    });
    expect(
      within(confirmDialog).getByText(/does not exist yet/),
    ).toBeInTheDocument();
    expect(addLimitMock).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ account: "acc-new" }),
      "reject",
      "reject",
    );

    await user.click(
      within(confirmDialog).getByRole("button", {
        name: "Create account and continue",
      }),
    );

    await waitFor(() => expect(addLimitMock).toHaveBeenCalledTimes(2));
    expect(addLimitMock).toHaveBeenNthCalledWith(
      2,
      {
        policy: "spot_funds_pnl_bounds_kill_switch",
        mode: "reject",
        scope: "account",
        account: "acc-new",
        accountGroup: "",
        asset: "",
        values: { currency: "USD", lower_bound: "-100" },
      },
      "create",
      "reject",
    );
    expect(putLimitMock).not.toHaveBeenCalled();
  });

  it("locks the PnL currency while account barrier identity stays locked", async () => {
    fetchAccountsMock.mockResolvedValue([
      { code: "acc-usd", effectiveCurrency: "USD" },
    ]);
    renderLimitDialog({
      policy: "spot_funds_pnl_bounds_kill_switch",
      mode: "reject",
      scope: "account",
      account: "acc-usd",
      accountGroup: "",
      asset: "",
      values: { currency: "USD", lower_bound: "-100" },
    });
    const dialog = screen.getByRole("dialog");

    expect(within(dialog).getAllByRole("combobox")[0]).toBeDisabled();
    expect(within(dialog).getByLabelText("Account")).toBeDisabled();
    await waitFor(() =>
      expect(within(dialog).getByLabelText("Currency")).toBeDisabled(),
    );
  });

  it("keeps the PnL currency editable while account-group identity stays locked", async () => {
    renderLimitDialog({
      policy: "spot_funds_pnl_bounds_kill_switch",
      mode: "reject",
      scope: "account_group",
      account: "",
      accountGroup: "desk-a",
      asset: "",
      values: { currency: "USD", lower_bound: "-100" },
    });
    const dialog = screen.getByRole("dialog");

    expect(within(dialog).getAllByRole("combobox")[0]).toBeDisabled();
    expect(within(dialog).getByLabelText("Account group")).toBeDisabled();
    expect(within(dialog).getByLabelText("Currency")).toBeEnabled();
  });

  it("shows the server validation error for an unknown PnL currency", async () => {
    const user = userEvent.setup();
    addLimitMock.mockRejectedValueOnce(
      new ApiError("currency XYZ is unknown", "validation", 422),
    );
    renderLimits();

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");

    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.type(within(dialog).getByLabelText("Currency"), "XYZ");
    await user.type(within(dialog).getByLabelText("Lower bound"), "-100");
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );

    expect(
      await screen.findByText("currency XYZ is unknown"),
    ).toBeInTheDocument();
  });
});

/** An account-scope rate limit as GET /limits lists it. */
function accountRateLimit(account: string): Limit {
  return {
    policy: "rate_limit",
    mode: "reject",
    scope: "account",
    account,
    accountGroup: "",
    asset: "",
    values: { max_orders: "100", window: "1s" },
  };
}

/** A group-scope PnL barrier as GET /limits lists it. */
const groupPnlLimit: Limit = {
  policy: "spot_funds_pnl_bounds_kill_switch",
  mode: "reject",
  scope: "account_group",
  account: "",
  accountGroup: "desk-a",
  asset: "",
  values: { currency: "USD", lower_bound: "-1000" },
};

describe.each<[string, Limit]>([
  ["Rate limit", accountRateLimit("acc-1")],
  [
    "Position limit",
    {
      policy: "position_limit",
      mode: "reject",
      scope: "account_asset",
      account: "acc-1",
      accountGroup: "",
      asset: "AAPL",
      values: { max_position: "10" },
    },
  ],
  ["Realized profit and loss kill switch", groupPnlLimit],
])("%s rule modes", (name, barrier) => {
  it("defaults a new barrier to reject", async () => {
    const user = userEvent.setup();
    renderLimits();
    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");
    await chooseInDialog(user, dialog, 0, name);

    const modes = within(dialog).getByRole("radiogroup", {
      name: "Barrier mode",
    });
    expect(within(modes).getAllByRole("radio")).toHaveLength(3);
    const reject = within(modes).getByRole("radio", { name: "Reject" });
    expect(reject).toBeChecked();
    expect(reject).toBeEnabled();
  });

  it("locks the stored rule mode when editing", () => {
    renderLimitDialog({ ...barrier, mode: "review_with_hold" });

    const modes = screen.getByRole("radiogroup", { name: "Barrier mode" });
    expect(
      within(modes).getByRole("radio", { name: "Review with hold" }),
    ).toBeChecked();
    for (const choice of within(modes).getAllByRole("radio")) {
      expect(choice).toBeDisabled();
    }
  });

  it("renders separate rows and confirms deleting the selected review mode", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(
      readyPage([barrier, { ...barrier, mode: "review_with_hold" }]),
    );
    const errors = vi.spyOn(console, "error");
    renderLimits();

    const rows = within(screen.getByRole("table")).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("Reject")).toBeInTheDocument();
    expect(within(rows[1]).getByText("Review with hold")).toBeInTheDocument();
    expect(
      errors.mock.calls.some((call) => String(call[0]).includes("same key")),
    ).toBe(false);
    errors.mockRestore();

    await user.click(within(rows[1]).getByRole("button", { name: /^Delete / }));
    const confirm = await screen.findByRole("alertdialog", {
      name: "Delete policy barrier?",
    });
    expect(
      within(confirm).getByText(/in mode Review with hold/),
    ).toBeInTheDocument();
    await user.click(within(confirm).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(deleteLimitMock).toHaveBeenCalledWith(
        expect.objectContaining({
          policy: barrier.policy,
          mode: "review_with_hold",
        }),
      ),
    );
  });
});

// The account surfaces of the policies list, by name: the sortable column, the
// row's account cell with its filter-by button, and the filter bar's account
// field with the global toggle.
function accountSurfaces(code: string) {
  const table = screen.getByRole("table");
  return {
    column: within(table).queryByRole("button", {
      name: "Sort by Account / group",
    }),
    cell: within(table).queryByText(code),
    "row filter": within(table).queryByRole("button", {
      name: `Filter by ${code}`,
    }),
    "account field": screen.queryByLabelText("Filter by account"),
    "global toggle": screen.queryByRole("button", {
      name: /global account filter/i,
    }),
  };
}

/** The table row of the barrier whose policy badge reads `policy`. */
function policyRow(policy: string): HTMLElement {
  const row = screen.getByText(policy).closest("tr");
  if (!row) {
    throw new Error(`row of ${policy} not found`);
  }
  return row;
}

/** Column count of the policies list's loading skeleton. */
function loadingSkeletonColumns(): number {
  useLimitsMock.mockReturnValue({
    load: { state: "loading", data: null, error: null },
    reload: vi.fn(),
  });
  renderLimits();
  return skeletonColumns();
}

async function openAddDialog(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
  const dialog = screen.getByRole("dialog");
  await chooseInDialog(user, dialog, 0, "Rate limit");
  return dialog;
}

/** Pick `option` in the dialog's policy (0) or scope (1) select. */
async function chooseInDialog(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
  select: 0 | 1,
  option: string,
) {
  if (select === 0) {
    const change = within(dialog).queryByRole("button", {
      name: "Change policy",
    });
    if (change) {
      await user.click(change);
    }
    const group = option.endsWith("profit and loss kill switch")
      ? "P&L"
      : "Orders";
    await user.click(
      within(dialog).getByRole("button", {
        name: new RegExp(`^${group.replace("&", "\\&")}`),
      }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: new RegExp(`^${option}`) }),
    );
    return;
  }
  if (within(dialog).queryAllByRole("combobox").length === 0) {
    await chooseInDialog(user, dialog, 0, "Rate limit");
  }
  await user.click(within(dialog).getAllByRole("combobox")[0]);
  await user.click(within(dialog).getByRole("option", { name: option }));
}

/** The grid holding the dialog's account, group and asset fields. */
function identityGrid(dialog: HTMLElement): HTMLElement {
  const label = within(dialog).getByText("Asset", { selector: "label" });
  const grid = label.parentElement?.parentElement;
  if (!grid) {
    throw new Error("identity grid not found");
  }
  return grid;
}

/** Open the delete confirm of the barrier whose policy badge reads `policy`. */
async function openDeleteConfirm(
  user: ReturnType<typeof userEvent.setup>,
  policy: string,
): Promise<HTMLElement> {
  await user.click(
    within(policyRow(policy)).getByRole("button", {
      name: `Delete ${policy}`,
    }),
  );
  return screen.findByRole("alertdialog", { name: "Delete policy barrier?" });
}

describe("LimitDialog articles", () => {
  const barrier = (policy: string): Limit => ({
    policy,
    mode: "reject",
    scope: "global",
    account: "",
    accountGroup: "",
    asset: "",
    values: {},
  });
  const links = () =>
    within(screen.getByRole("dialog"))
      .getAllByRole("link", { name: /^Details/ })
      .map((link) => link.getAttribute("href"));
  const article = (path: string) =>
    `https://officer.openpit.dev/how-it-works/${path}`;
  const ORDER_REVIEW = article("order-review/?officer#ask-or-reject");
  const MISSING_PRICE = article("loss-limit/?officer#missing-price");
  const THREE_KINDS = article("loss-limit/?officer#three-kinds");

  it.each([
    [
      "rate_limit",
      [article("order-size-and-rate/?officer#too-many"), ORDER_REVIEW],
    ],
    [
      "order_size_limit",
      [article("order-size-and-rate/?officer#extra-zero"), ORDER_REVIEW],
    ],
    [
      "position_limit",
      [
        article("positions-and-short-sales/?officer#set-the-limit"),
        ORDER_REVIEW,
        article("positions-and-short-sales/?officer#buy-back"),
      ],
    ],
    [
      "spot_funds_pnl_bounds_kill_switch",
      [MISSING_PRICE, THREE_KINDS, ORDER_REVIEW],
    ],
    [
      "spot_funds_unrealized_pnl_bounds_kill_switch",
      [MISSING_PRICE, THREE_KINDS, ORDER_REVIEW],
    ],
    [
      "spot_funds_total_pnl_bounds_kill_switch",
      [MISSING_PRICE, THREE_KINDS, ORDER_REVIEW],
    ],
    [
      "spot_funds_limit_mode",
      [
        article("fund-check-modes/?officer"),
        article("fund-check-modes/?officer#check-funds"),
        article("fund-check-modes/?officer#review-without-hold"),
        article("fund-check-modes/?officer#review-with-hold"),
        article("fund-check-modes/?officer#accounting-without-blocking"),
      ],
    ],
  ])("links the choices of %s to their articles", (policy, expected) => {
    renderLimitDialog(barrier(policy));

    expect(links()).toEqual(expected);
  });

  it("names the fail-safe link by the note's title", () => {
    renderLimitDialog(barrier("spot_funds_pnl_bounds_kill_switch"));

    expect(
      screen.getByRole("link", { name: "Details FX fail-safe:" }),
    ).toHaveAttribute("href", MISSING_PRICE);
  });

  it("keeps the risks of a short beside its limit", () => {
    renderLimitDialog(barrier("position_limit"));

    expect(
      screen.getByText(
        /replaces the check that the asset is held, not the check of funds\. Buying back a short can take available funds below zero even at a profit, and after a loss they can stay there\.$/,
      ),
    ).toBeVisible();
  });

  it.each([
    [
      "spot_funds_pnl_bounds_kill_switch",
      /Reject mode blocks the account\. If P&L cannot be calculated, .* the account is blocked in any mode\. Not counted: .* OpenAlgo fills count once the order ends\.$/,
    ],
    [
      "spot_funds_total_pnl_bounds_kill_switch",
      /Reject mode refuses the next order and blocks the account; in review modes the order waits and the account is not blocked for it\. Not counted: .* OpenAlgo fills count once the order ends\.$/,
    ],
  ])("keeps what %s blocks and leaves out of the count", (policy, text) => {
    renderLimitDialog(barrier(policy));

    expect(screen.getByText(text)).toBeVisible();
  });
});

describe("LimitDialog funds limit mode", () => {
  it("warns that a return to the funds check keeps negative balances", async () => {
    const user = userEvent.setup();
    const warning = /^Balances stay as they are, including negative ones/;
    renderLimitDialog(modeLimit("track_only"));

    expect(screen.queryByText(warning)).not.toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: "Check funds" }));
    expect(screen.getByText(warning)).toBeVisible();
    await user.click(screen.getByRole("radio", { name: "Review with hold" }));
    expect(screen.queryByText(warning)).not.toBeInTheDocument();
  });

  it("gives no return warning while the stored mode is the funds check", () => {
    renderLimitDialog(modeLimit("enforce"));

    expect(
      screen.queryByText(/^Balances stay as they are/),
    ).not.toBeInTheDocument();
  });

  it("edits the permanent global mode without identity choices", () => {
    renderLimitDialog(modeLimit("enforce"));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("combobox")).toBeDisabled();
    expect(within(dialog).getByRole("combobox")).toHaveTextContent("global");
    expect(
      within(dialog).queryByRole("radiogroup", { name: "Barrier mode" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Change policy" }),
    ).not.toBeInTheDocument();
    for (const field of ["Account", "Account group", "Asset"]) {
      expect(within(dialog).queryByLabelText(field)).not.toBeInTheDocument();
    }
  });
  it.each([
    ["enforce", "Check funds"],
    ["review_without_hold", "Review without hold"],
    ["review_with_hold", "Review with hold"],
    ["track_only", "Accounting without blocking"],
  ] as const)(
    "preselects the stored mode, locks identity, then saves %s",
    async (mode, name) => {
      const user = userEvent.setup();
      const storedMode = mode === "track_only" ? "enforce" : "track_only";
      renderLimitDialog(modeLimit(storedMode));

      const dialog = screen.getByRole("dialog");
      const choices = within(dialog).getAllByRole("radio");
      expect(choices.map((choice) => choice.getAttribute("value"))).toEqual([
        "enforce",
        "review_without_hold",
        "review_with_hold",
        "track_only",
      ]);
      expect(
        choices.find((choice) => choice.getAttribute("value") === storedMode),
      ).toBeChecked();
      for (const combobox of within(dialog).getAllByRole("combobox")) {
        expect(combobox).toBeDisabled();
      }

      await user.click(within(dialog).getByRole("radio", { name }));
      await user.click(within(dialog).getByRole("button", { name: "Save" }));

      await waitFor(() =>
        expect(putLimitMock).toHaveBeenCalledWith(
          {
            policy: "spot_funds_limit_mode",
            mode: null,
            scope: "global",
            account: "",
            accountGroup: "",
            asset: "",
            values: { mode },
          },
          "reject",
          "reject",
        ),
      );
    },
  );
});

describe("Limits with accounts shown", () => {
  it("shows the account column, filter and global toggle", () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("acc-1")]));
    renderLimits();

    for (const [name, surface] of Object.entries(accountSurfaces("acc-1"))) {
      expect(surface, name).not.toBeNull();
    }
  });

  it("keeps the account and group in row links and every row action", () => {
    useLimitsMock.mockReturnValue(
      readyPage([accountRateLimit("acc-1"), groupPnlLimit]),
    );
    renderLimits();

    const accountRow = within(policyRow("Rate limit"));
    expect(
      shareLinkParams(
        accountRow.getByRole("button", { name: "Copy link (Rate limit)" }),
      ).get("account"),
    ).toBe("acc-1");
    const groupRow = within(policyRow("Realized P&L kill switch"));
    expect(
      shareLinkParams(
        groupRow.getByRole("button", {
          name: "Copy link (Realized P&L kill switch)",
        }),
      ).get("accountGroup"),
    ).toBe("desk-a");
    expect(
      groupRow.getByRole("button", { name: "Edit Realized P&L kill switch" }),
    ).toBeInTheDocument();
    expect(
      groupRow.getByRole("button", { name: "Delete Realized P&L kill switch" }),
    ).toBeInTheDocument();
  });

  it("loads with a skeleton column per visible column", () => {
    expect(loadingSkeletonColumns()).toBe(6);
  });

  it("names the account filter in the no-match hint", () => {
    renderLimits("/policies?policy=rate");

    expect(
      screen.getByText(
        "No barrier matches the current account or policy filter.",
      ),
    ).toBeInTheDocument();
  });

  it("names the account when deleting an account barrier", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("acc-1")]));
    renderLimits();

    const confirm = await openDeleteConfirm(user, "Rate limit");
    expect(
      within(confirm).getByText(
        "This removes the Rate limit barrier in mode Reject on Account account acc-1.",
      ),
    ).toBeInTheDocument();
    await user.click(within(confirm).getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(deleteLimitMock).toHaveBeenCalledWith({
        policy: "rate_limit",
        mode: "reject",
        scope: "account",
        account: "acc-1",
        accountGroup: "",
        asset: "",
      }),
    );
  });

  it("seeds the dialog account from the filter and lays fields in two columns", async () => {
    const user = userEvent.setup();
    renderLimits("/policies?account=acc-1");

    const dialog = await openAddDialog(user);
    await chooseInDialog(user, dialog, 1, "Account + asset");

    expect(within(dialog).getByLabelText("Account")).toHaveValue("acc-1");
    expect(identityGrid(dialog)).toHaveClass("grid-cols-2");
  });
});

describe("Limits with accounts hidden", () => {
  beforeEach(() => {
    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
  });

  it("uses the hidden account currency for a PnL barrier", async () => {
    const user = userEvent.setup();
    fetchAccountsMock.mockResolvedValue([
      { code: "main", effectiveCurrency: "EUR" },
    ]);
    renderLimits();
    const dialog = await openAddDialog(user);
    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await chooseInDialog(user, dialog, 1, "Account");
    expect(within(dialog).queryByLabelText("Account")).toBeNull();
    await waitFor(() =>
      expect(within(dialog).getByLabelText("Currency")).toHaveValue("EUR"),
    );
    await user.type(within(dialog).getByLabelText("Lower bound"), "-100");
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );
    await waitFor(() =>
      expect(addLimitMock).toHaveBeenCalledWith(
        expect.objectContaining({
          account: "main",
          values: { currency: "EUR", lower_bound: "-100" },
        }),
        "reject",
        "reject",
      ),
    );
  });

  it("shows no account column, filter or global toggle", () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("main")]));
    renderLimits();

    for (const [name, surface] of Object.entries(accountSurfaces("main"))) {
      expect(surface, name).toBeNull();
    }
  });

  it("keeps URL account and group filters out of requests, suggestions and the share link", () => {
    renderLimits("/policies?account=desk-alpha&accountGroup=desk-a", {
      includeGroupsApi: true,
    });

    expect(useLimitsMock).toHaveBeenCalled();
    for (const [filters] of useLimitsMock.mock.calls) {
      expect(filters?.account).toBeUndefined();
      expect(filters?.accountGroup).toBeUndefined();
    }
    expect(screen.queryByText("Active filters")).not.toBeInTheDocument();
    const shared = shareLinkParams(
      screen.getByRole("button", {
        name: "Copy a link to the current filter set",
      }),
    );
    expect(shared.has("account")).toBe(false);
    expect(shared.has("accountGroup")).toBe(false);
    expect(fetchAccountsMock).not.toHaveBeenCalled();
    expect(fetchGroupsMock).not.toHaveBeenCalled();
  });

  it("links an account row without the account and leaves a group row read-only", () => {
    useLimitsMock.mockReturnValue(
      readyPage([accountRateLimit("main"), groupPnlLimit]),
    );
    renderLimits();

    const accountRow = within(policyRow("Rate limit"));
    const shared = shareLinkParams(
      accountRow.getByRole("button", { name: "Copy link (Rate limit)" }),
    );
    expect(shared.has("account")).toBe(false);
    expect(
      accountRow.getByRole("button", { name: "Edit Rate limit" }),
    ).toBeInTheDocument();

    const groupRow = within(policyRow("Realized P&L kill switch"));
    expect(groupRow.getByText("Account group")).toBeInTheDocument();
    expect(groupRow.queryAllByRole("button")).toEqual([]);
  });

  it("loads with a skeleton column per visible column", () => {
    expect(loadingSkeletonColumns()).toBe(5);
  });

  it("names no account filter in the no-match hint", () => {
    renderLimits("/policies?policy=rate");

    expect(
      screen.getByText("No barrier matches the current filters."),
    ).toBeInTheDocument();
  });

  it("deletes an account barrier on the default account without naming it", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("main")]));
    renderLimits();

    const confirm = await openDeleteConfirm(user, "Rate limit");
    expect(
      within(confirm).getByText(
        "This removes the Rate limit barrier in mode Reject on Account.",
      ),
    ).toBeInTheDocument();
    await user.click(within(confirm).getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(deleteLimitMock).toHaveBeenCalledWith({
        policy: "rate_limit",
        mode: "reject",
        scope: "account",
        account: "main",
        accountGroup: "",
        asset: "",
      }),
    );
  });

  it("offers no group scope and no account or group field in the dialog", async () => {
    const user = userEvent.setup();
    renderLimits("/policies", { includeGroupsApi: true });

    const dialog = await openAddDialog(user);
    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    expect(
      within(dialog)
        .getAllByRole("option")
        .map((option) => option.textContent),
    ).toEqual(["Global", "Account"]);
    await user.click(within(dialog).getByRole("option", { name: "Account" }));

    expect(within(dialog).queryByLabelText("Account")).toBeNull();
    expect(within(dialog).queryByLabelText("Account group")).toBeNull();
  });

  it("lays the asset field alone across the dialog row", async () => {
    const user = userEvent.setup();
    renderLimits();

    const dialog = await openAddDialog(user);
    await chooseInDialog(user, dialog, 1, "Account + asset");

    expect(within(dialog).queryByLabelText("Account")).toBeNull();
    expect(identityGrid(dialog)).not.toHaveClass("grid-cols-2");
  });

  it("applies the 24-hour ceiling to a rate limit in minutes", async () => {
    const user = userEvent.setup();
    const limit = accountRateLimit("acc-1");
    renderLimitDialog({
      ...limit,
      values: { ...limit.values, window: "1440m" },
    });
    const error = "Must not exceed 24 hours.";
    expect(screen.queryByText(error)).toBeNull();
    const amount = screen.getByLabelText("Window");
    await user.clear(amount);
    await user.type(amount, "1441");
    expect(screen.getByText(error)).toBeVisible();
  });

  it("keeps minutes when replacing a saved rate limit window amount", async () => {
    const user = userEvent.setup();
    const limit = accountRateLimit("acc-1");
    renderLimitDialog({
      ...limit,
      values: { ...limit.values, window: "5m" },
    });
    const amount = screen.getByLabelText("Window");
    await user.clear(amount);
    await user.type(amount, "6");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(putLimitMock).toHaveBeenCalledWith(
        { ...limit, values: { ...limit.values, window: "6m" } },
        "reject",
        "reject",
      ),
    );
  });

  it("writes an account-scope rate limit on the default account", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("main")]));
    renderLimits();

    const dialog = await openAddDialog(user);
    await chooseInDialog(user, dialog, 1, "Account");
    await user.type(within(dialog).getByLabelText("Max orders"), "5");
    await user.type(within(dialog).getByLabelText("Window"), "1.25");
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );

    await waitFor(() =>
      expect(addLimitMock).toHaveBeenCalledWith(
        {
          policy: "rate_limit",
          mode: "reject",
          scope: "account",
          account: "main",
          accountGroup: "",
          asset: "",
          values: { max_orders: "5", window: "1.25s" },
        },
        "reject",
        "reject",
      ),
    );
    expect(fetchAccountsMock).not.toHaveBeenCalled();
  });

  it.each([
    {
      label: "Max orders",
      text: " 5",
      message: "Enter a whole number, such as 10: digits only.",
    },
    {
      label: "Max orders",
      text: "1e3",
      message: "Enter a whole number, such as 10: digits only.",
    },
    { label: "Window", text: "1m", unit: "seconds", message: invalidNumber },
    { label: "Window", text: "1h30", unit: "minutes", message: invalidNumber },
    { label: "Window", text: "1,25", unit: "seconds", message: invalidNumber },
  ])(
    "keeps $text in $label ($unit) and writes nothing until it is corrected",
    async ({ label, text, unit = "seconds", message }) => {
      const user = userEvent.setup();
      useLimitsMock.mockReturnValue(readyPage([accountRateLimit("main")]));
      renderLimits();

      const dialog = await openAddDialog(user);
      await user.type(within(dialog).getByLabelText("Max orders"), "5");
      const amount = within(dialog).getByLabelText("Window");
      await user.type(amount, "2");
      if (unit !== "seconds") {
        await user.click(
          within(dialog).getAllByRole("combobox").at(-1) as HTMLElement,
        );
        await user.click(screen.getByRole("option", { name: unit }));
      }
      const field = within(dialog).getByRole("textbox", { name: label });
      await user.clear(field);
      await user.paste(text);
      expect(field).toHaveValue(text);
      expect(field).toHaveAccessibleDescription(message);
      expect(within(dialog).getAllByText(message)).toHaveLength(1);
      const add = within(dialog).getByRole("button", { name: "Add policy" });
      expect(add).toBeDisabled();
      await user.type(field, "{Enter}");
      expect(addLimitMock).not.toHaveBeenCalled();

      await user.clear(field);
      await user.type(field, "3");
      expect(within(dialog).queryByText(message)).toBeNull();
      await user.click(add);
      await waitFor(() =>
        expect(addLimitMock).toHaveBeenCalledExactlyOnceWith(
          expect.objectContaining({
            values:
              label === "Window"
                ? { max_orders: "5", window: unit === "minutes" ? "3m" : "3s" }
                : { max_orders: "3", window: "2s" },
          }),
          "reject",
          "reject",
        ),
      );
    },
  );

  it("writes a broker rate limit with no account", async () => {
    const user = userEvent.setup();
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("main")]));
    renderLimits();

    const dialog = await openAddDialog(user);
    await user.type(within(dialog).getByLabelText("Max orders"), "5");
    await user.type(within(dialog).getByLabelText("Window"), "1");
    await user.click(
      within(dialog).getByRole("button", { name: "Add policy" }),
    );

    await waitFor(() =>
      expect(addLimitMock).toHaveBeenCalledWith(
        {
          policy: "rate_limit",
          mode: "reject",
          scope: "broker",
          account: "",
          accountGroup: "",
          asset: "",
          values: { max_orders: "5", window: "1s" },
        },
        "reject",
        "reject",
      ),
    );
  });
});

describe("Limits under split host rights", () => {
  const denying = (denied: string) => ({
    can: (routeId: string) => routeId !== denied,
  });

  it("hides the duplicate order section without read access", async () => {
    const fetch = vi.fn(async () => jsonResponse({ enabled: false }));
    renderLimits("/policies", {
      auth: denying("limits.duplicate-orders.get"),
      fetch,
    });
    await act(async () => {});
    expect(fetch).not.toHaveBeenCalled();
  });

  it("shows the realm guard read-only on a filtered page without write access", async () => {
    renderLimits("/policies?account=desk", {
      auth: denying("limits.duplicate-orders.put"),
    });
    const section = await screen.findByRole("region", {
      name: "Duplicate orders",
    });
    expect(section).toHaveTextContent("Applies to all accounts.");
    expect(
      within(section).queryByRole("button", { name: "Set limit" }),
    ).toBeNull();
  });

  it("hides delete but keeps edit when limits.delete is denied", () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk-a")]));
    renderLimits("/policies", { auth: denying("limits.delete") });

    expect(
      screen.getByRole("button", { name: "Edit Rate limit" }),
    ).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "Delete Rate limit" }),
    ).not.toBeInTheDocument();
  });

  it("hides edit of a policy whose put route is denied but keeps delete", () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk-a")]));
    renderLimits("/policies", { auth: denying("limits.rate.put") });

    expect(
      screen.queryByRole("button", { name: "Edit Rate limit" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Delete Rate limit" }),
    ).toBeVisible();
  });

  it("keeps the add opener while one policy may still be added", () => {
    renderLimits("/policies", { auth: denying("limits.rate.post") });

    expect(
      screen.getAllByRole("button", { name: "Add policy" })[0],
    ).toBeVisible();
  });

  it("offers only the policies whose post route is allowed in the add dialog", async () => {
    const user = userEvent.setup();
    renderLimits("/policies", { auth: denying("limits.rate.post") });

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: /^Orders/ }));

    expect(
      within(dialog).getByRole("button", { name: /^Order size limit/ }),
    ).toBeVisible();
    expect(
      within(dialog).queryByRole("button", { name: /^Rate limit/ }),
    ).not.toBeInTheDocument();
  });

  it("offers no add opener when every policy write is denied", () => {
    const writes = [
      "limits.rate.post",
      "limits.order-size.post",
      "limits.position.post",
      "limits.spot-funds-pnl-bounds.post",
      "limits.spot-funds-unrealized-pnl-bounds.post",
      "limits.spot-funds-total-pnl-bounds.post",
    ];
    renderLimits("/policies", {
      auth: { can: (routeId: string) => !writes.includes(routeId) },
    });

    expect(
      screen.queryByRole("button", { name: "Add policy" }),
    ).not.toBeInTheDocument();
  });

  it("neither requests nor shows the list when limits.list.get is denied", async () => {
    const { useLimitsPage: useActualLimitsPage } =
      await vi.importActual<typeof UseLimitsModule>("@/api/useLimits");
    useLimitsMock.mockImplementation(useActualLimitsPage);
    const fetchPoliciesPage = vi
      .fn()
      .mockResolvedValue({ items: [], total: 0 });
    renderLimits("/policies", {
      api: { fetchPoliciesPage, deleteLimit: deleteLimitMock },
      auth: denying("limits.list.get"),
    });

    await waitFor(() => expect(useLimitsMock).toHaveBeenCalled());
    expect(fetchPoliciesPage).not.toHaveBeenCalled();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByText("No policies")).not.toBeInTheDocument();
  });

  it("does not render listed rows when limits.list.get is denied", () => {
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk-a")]));
    renderLimits("/policies", { auth: denying("limits.list.get") });

    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Edit Rate limit" }),
    ).not.toBeInTheDocument();
  });

  it("neither requests nor shows the funds mode warning when limits.spot-funds-limit-mode.get is denied", () => {
    answerFundsMode("track_only", ["desk-a"]);
    useLimitsMock.mockReturnValue(readyPage([accountRateLimit("desk-a")]));
    renderLimits("/policies", {
      auth: denying("limits.spot-funds-limit-mode.get"),
    });

    expect(useSpotFundsModeMock.mock.calls.at(-1)?.[0]).toBe(false);
    expect(
      screen.queryByText("P&L bounds block accounts without a currency"),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("table")).toBeVisible();
  });

  it("does not search accounts from the dialog when accounts.list.get is denied", async () => {
    const user = userEvent.setup();
    renderLimits("/policies", { auth: denying("accounts.list.get") });

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");
    await chooseInDialog(user, dialog, 0, "Order size limit");
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", {
        name: "Account + underlying asset",
      }),
    );
    const account = within(dialog).getByLabelText("Account");
    await user.type(account, "acc");
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 400));
    });

    expect(account).toHaveValue("acc");
    expect(fetchAccountsMock).not.toHaveBeenCalled();
  });

  it("does not search groups from the dialog when groups.list.get is denied", async () => {
    const user = userEvent.setup();
    renderLimits("/policies", {
      includeGroupsApi: true,
      auth: denying("groups.list.get"),
    });

    await user.click(screen.getAllByRole("button", { name: "Add policy" })[0]);
    const dialog = screen.getByRole("dialog");
    await chooseInDialog(
      user,
      dialog,
      0,
      "Realized profit and loss kill switch",
    );
    await user.click(within(dialog).getAllByRole("combobox")[0]);
    await user.click(
      within(dialog).getByRole("option", { name: "Account group" }),
    );
    const accountGroup = within(dialog).getByLabelText("Account group");
    await user.type(accountGroup, "desk");
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 400));
    });

    expect(accountGroup).toHaveValue("desk");
    expect(fetchGroupsMock).not.toHaveBeenCalled();
  });

  it("does not search accounts or groups when their list routes are denied", async () => {
    const user = userEvent.setup();
    renderLimits("/policies", {
      includeGroupsApi: true,
      auth: {
        can: (routeId: string) =>
          !routeId.endsWith(".list.get") || routeId === "limits.list.get",
      },
    });

    await user.type(screen.getByLabelText("Filter by account"), "desk");
    expect(screen.getByLabelText("Filter by account")).toHaveValue("desk");
    expect(fetchAccountsMock).not.toHaveBeenCalled();
    expect(fetchGroupsMock).not.toHaveBeenCalled();
  });
});

it.each(["policy=wrong", "sort=account&order=bad", "sort=bad"])(
  "blocks policies for %s until reset",
  async (query) => {
    const user = userEvent.setup();
    renderLimits("/policies?" + query);
    expect(
      await screen.findByText(/Unknown filter in this link/),
    ).toBeVisible();
    expect(lastPolicyListCall()?.[1]).toBe(false);
    await user.click(
      screen.getByRole("button", { name: /clear all filters/i }),
    );
    expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
    expect(lastPolicyListCall()?.[1]).toBe(true);
  },
);

it("link recovery clears only the policies sort", async () => {
  const user = userEvent.setup();
  renderLimits("/policies?account=x&sort=bogus");
  expect(lastPolicyListCall()?.[1]).toBe(false);
  await user.click(screen.getByRole("button", { name: "Clear sort" }));
  expect(lastPolicyListCall()?.[1]).toBe(true);
  expect(lastPolicyListCall()?.[0]?.account).toBe("x");
});

it("link recovery withholds sharing until reset", async () => {
  const user = userEvent.setup();
  renderLimits("/policies?policy=bad");
  const share = () =>
    screen.queryByRole("button", {
      name: /copy a link to the current filter set/i,
    });
  expect(share()).toBeNull();
  await user.click(screen.getByRole("button", { name: /clear all filters/i }));
  expect(share()).toBeVisible();
});

it.each([
  "account=desk&policy=rate&sort=policy&order=desc",
  "asset=BTC&policy=position",
])("reopens the Limits share link for %s", (query) => {
  reopenFilterLink(renderLimits, "/policies?" + query);
});

describe("LimitDialog position ceilings", () => {
  const row = (values: Record<string, string>): Limit => ({
    policy: "position_limit",
    mode: "reject",
    scope: "account_asset",
    account: "acc-1",
    accountGroup: "",
    asset: "AAPL",
    values,
  });
  const stored = (maxPosition: string, maxShort: string) => ({
    scope: "account_asset",
    account: "acc-1",
    asset: "AAPL",
    maxPosition,
    maxShort,
    mode: "reject",
  });
  const accepted = () => jsonResponse({ positionLimit: stored("1", "1") });
  const openRow = (values: Record<string, string>) =>
    renderLimitDialogOverFetch(row(values), accepted);
  const ceilings = [
    ["Max position", "max_position"],
    ["Max short position", "max_short"],
  ] as const;

  it.each([
    ["", "10.50"],
    ["7", "0"],
  ])("creates a limit with %j and %j", async (maxPosition, maxShort) => {
    const user = userEvent.setup();
    const { dialog, write } = renderLimitDialogOverFetch(null, accepted);
    await chooseInDialog(user, dialog, 0, "Position limit");
    await user.type(within(dialog).getByLabelText("Account"), "acc-1");
    await user.type(within(dialog).getByLabelText("Asset"), "AAPL");
    const add = within(dialog).getByRole("button", { name: "Add policy" });
    expect(add).toBeDisabled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "Enter Max position, Max short position, or both for the position limit",
    );
    if (maxPosition !== "") {
      await user.type(
        within(dialog).getByLabelText("Max position"),
        maxPosition,
      );
    }
    await user.type(
      within(dialog).getByRole("textbox", { name: "Max short position" }),
      maxShort,
    );
    await user.click(add);
    await waitFor(() =>
      expect(write()).toEqual(["POST", stored(maxPosition, maxShort)]),
    );
  });

  it("edits both ceilings", async () => {
    const user = userEvent.setup();
    const { dialog, write } = openRow({ max_position: "7", max_short: "3" });
    for (const [guide, label] of [
      ["position limit", "Max position"],
      ["short position limit", "Max short position"],
    ]) {
      expect(
        within(dialog).getByRole("link", {
          name: `Video guide on YouTube: ${guide}`,
        }).previousElementSibling,
      ).toBe(within(dialog).getByText(label));
    }
    for (const [label, value] of [
      ["Max position", "8"],
      ["Max short position", "4"],
    ]) {
      const field = within(dialog).getByRole("textbox", { name: label });
      await user.clear(field);
      await user.type(field, value);
    }
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(write()).toEqual(["PUT", stored("8", "4")]));
  });

  describe.each(ceilings)("%s", (label, kind) => {
    const other = kind === "max_position" ? "max_short" : "max_position";
    const otherLabel = ceilings.find(([, id]) => id === other)![0];
    // The body with `value` in this ceiling and "7" in the other one.
    const body = (value: string, rest = "7") =>
      kind === "max_position" ? stored(value, rest) : stored(rest, value);

    it.each(["0010.50", ".5", "5.", "+4"])(
      "sends the untouched stored %s as written beside an edited ceiling",
      async (value) => {
        const user = userEvent.setup();
        const { dialog, write } = openRow({ [kind]: value, [other]: "3" });
        expect(
          within(dialog).getByRole("textbox", { name: label }),
        ).toHaveValue(value);
        const edited = within(dialog).getByRole("textbox", {
          name: otherLabel,
        });
        await user.clear(edited);
        await user.type(edited, "7");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));
        await waitFor(() => expect(write()).toEqual(["PUT", body(value)]));
      },
    );

    it("steps a stored value in its exact decimal form down to zero", async () => {
      const user = userEvent.setup();
      const { dialog, write } = openRow({ [kind]: "0010.50", [other]: "7" });
      const field = within(dialog).getByRole("textbox", { name: label });
      await user.click(field);
      await user.keyboard("{ArrowUp}");
      expect(field).toHaveValue("15.5");
      await user.clear(field);
      await user.type(field, "0");
      await user.keyboard("{ArrowDown}");
      expect(field).toHaveValue("0");
      await user.click(within(dialog).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(write()).toEqual(["PUT", body("0")]));
    });

    it("clears on purpose and leaves the other ceiling", async () => {
      const user = userEvent.setup();
      const { dialog, write } = openRow({ [kind]: "5", [other]: "7" });
      await user.clear(within(dialog).getByRole("textbox", { name: label }));
      await user.click(within(dialog).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(write()).toEqual(["PUT", body("")]));
    });

    it("refuses to clear the only ceiling", async () => {
      const user = userEvent.setup();
      const { dialog, fetchMock } = openRow({ [kind]: "5", [other]: "" });
      await user.clear(within(dialog).getByRole("textbox", { name: label }));
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "Enter Max position, Max short position, or both",
      );
      expect(
        within(dialog).getByRole("button", { name: "Save" }),
      ).toBeDisabled();
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it.each([
      ["typed", "1e3"],
      ["typed", "1,000.5"],
      ["typed", "10,000"],
      ["typed", "-0"],
      ["typed", "-5"],
      ["typed", "1._2"],
      ["pasted", "12 shares"],
      ["pasted", " "],
      ["pasted", "\u202f"],
      ["pasted", " 20"],
      ["pasted", "20 "],
    ])("blocks Save on %s %j until corrected", async (how, text) => {
      const user = userEvent.setup();
      const { dialog, fetchMock, write } = openRow({
        [kind]: "5",
        [other]: "7",
      });
      const field = within(dialog).getByRole("textbox", { name: label });
      const save = within(dialog).getByRole("button", { name: "Save" });
      await user.clear(field);
      if (how === "typed") {
        await user.type(field, text);
      } else {
        await user.click(field);
        await user.paste(text);
      }
      expect(field).toHaveValue(text);
      expect(field).toHaveAttribute("aria-invalid", "true");
      const message = text.startsWith("-")
        ? "Enter the number without a plus or minus sign."
        : invalidNumber;
      expect(field).toHaveProperty("validationMessage", message);
      expect(within(dialog).getAllByText(message)).toHaveLength(1);
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        `Enter a number of 0 or greater for ${label}`,
      );
      expect(save).toBeDisabled();
      await user.type(field, "{Enter}");
      expect(fetchMock).not.toHaveBeenCalled();

      await user.clear(field);
      await user.type(field, "12.50");
      expect(field).not.toHaveAttribute("aria-invalid");
      expect(save).toBeEnabled();
      await user.click(save);
      await waitFor(() => expect(write()).toEqual(["PUT", body("12.50")]));
    });

    it("blocks a stored spelling the field cannot hold until retyped", async () => {
      const user = userEvent.setup();
      const { dialog, write } = openRow({ [kind]: "1_000", [other]: "7" });
      const field = within(dialog).getByRole("textbox", { name: label });
      expect(field).toHaveValue("1_000");
      expect(field).toHaveAttribute("aria-invalid", "true");
      const save = within(dialog).getByRole("button", { name: "Save" });
      expect(save).toBeDisabled();
      await user.clear(field);
      await user.type(field, "1000");
      await user.click(save);
      await waitFor(() => expect(write()).toEqual(["PUT", body("1000")]));
    });

    it("shows the server's refusal of an overflowing value", async () => {
      const user = userEvent.setup();
      const huge = "9".repeat(40);
      const { dialog, write } = renderLimitDialogOverFetch(
        row({ [kind]: "5", [other]: "7" }),
        () =>
          jsonResponse(
            {
              type: "about:blank",
              title: "Unprocessable Content",
              status: 422,
              detail: `${kind} is out of range`,
              errors: [
                {
                  code: "validation",
                  pointer: kind === "max_short" ? "/maxShort" : "/maxPosition",
                  constraint: "decimal",
                },
              ],
            },
            422,
          ),
      );
      const field = within(dialog).getByRole("textbox", { name: label });
      await user.clear(field);
      await user.type(field, huge);
      await user.click(within(dialog).getByRole("button", { name: "Save" }));
      expect(
        await within(dialog).findByText(new RegExp(`${kind} is out of range`)),
      ).toBeVisible();
      expect(write()).toEqual(["PUT", body(huge)]);
      expect(field).toHaveValue(huge);
    });
  });

  it("reports an answer without the short ceiling instead of a saved row", async () => {
    const user = userEvent.setup();
    const { maxPosition, mode, scope, account, asset } = stored("7", "");
    const { dialog } = renderLimitDialogOverFetch(
      row({ max_position: "7" }),
      () =>
        jsonResponse({
          positionLimit: { maxPosition, mode, scope, account, asset },
        }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(
      await within(dialog).findByText(/Short position ceiling is missing/),
    ).toBeVisible();
    expect(dialog).toBeInTheDocument();
  });
});

describe("LimitDialog hidden ceilings", () => {
  const pnl = (policy: string): [string, string, Partial<Limit>] => [
    policy,
    policy === "spot_funds_pnl_bounds_kill_switch"
      ? "spotFundsPnlBoundsLimit"
      : policy === "spot_funds_total_pnl_bounds_kill_switch"
        ? "spotFundsTotalPnlBoundsLimit"
        : "spotFundsUnrealizedPnlBoundsLimit",
    { scope: "global", account: "", asset: "" },
  ];
  // Each policy with optional ceilings: its response key, key fields, and both
  // ceilings with their labels and wire names.
  const policies: [
    [string, string, Partial<Limit>],
    [kind: string, label: string, wire: string][],
  ][] = [
    [
      ["order_size_limit", "orderSizeLimit", { scope: "broker", account: "" }],
      [
        ["max_quantity", "Max quantity", "maxQuantity"],
        ["max_notional", "Max notional", "maxNotional"],
      ],
    ],
    [
      ["position_limit", "positionLimit", {}],
      [
        ["max_position", "Max position", "maxPosition"],
        ["max_short", "Max short position", "maxShort"],
      ],
    ],
    ...[
      "spot_funds_pnl_bounds_kill_switch",
      "spot_funds_unrealized_pnl_bounds_kill_switch",
      "spot_funds_total_pnl_bounds_kill_switch",
    ].map((policy): (typeof policies)[number] => [
      pnl(policy),
      [
        ["lower_bound", "Lower bound", "lowerBound"],
        ["upper_bound", "Upper bound", "upperBound"],
      ],
    ]),
  ];
  const cases = policies.flatMap(([[policy, key, fields], ceilings]) =>
    ceilings.flatMap((hidden, i) =>
      [
        // The hidden lower bound stays below the upper bound the form shows.
        hidden[0] === "lower_bound" ? "-1_000" : "1_000",
        ...(policy === "position_limit" ? ["0"] : []),
      ].map(
        (value) =>
          [
            policy,
            hidden[0],
            value,
            { key, fields, hidden, shown: ceilings[1 - i] },
          ] as const,
      ),
    ),
  );

  it.each(cases)(
    "carries the stored %s %s %s the registration hides",
    async (policy, kind, value, { key, fields, hidden, shown }) => {
      const user = userEvent.setup();
      const isPnl = policy.includes("pnl");
      registerPolicy({
        id: policy,
        allowedScopes: [fields.scope ?? "account_asset"],
        kinds: getPolicyKinds(policy).filter((spec) => spec.kind !== kind),
        catalog: {
          group: isPnl ? "pnl" : "orders",
          wikiUrl: "https://openpit.dev",
          fields: [],
        },
      });
      try {
        const editing: Limit = {
          policy,
          mode: "reject",
          scope: "account_asset",
          account: "acc-1",
          accountGroup: "",
          asset: fields.scope === undefined ? "AAPL" : "",
          values: {
            ...(isPnl ? { currency: "USD" } : {}),
            [kind]: value,
            [shown[0]]: "5",
          },
          ...fields,
        };
        const { dialog, write } = renderLimitDialogOverFetch(editing, () =>
          jsonResponse({
            [key]: {
              ...editing,
              currency: "USD",
              [hidden[2]]: value,
              [shown[2]]: "6",
            },
          }),
        );
        expect(within(dialog).queryByLabelText(hidden[1])).toBeNull();
        const field = within(dialog).getByRole("textbox", { name: shown[1] });
        await user.clear(field);
        await user.type(field, "6");
        const save = within(dialog).getByRole("button", { name: "Save" });
        expect(save).toBeEnabled();
        await user.click(save);
        await waitFor(() =>
          expect(write()).toEqual([
            "PUT",
            {
              scope: editing.scope,
              account: editing.account,
              mode: "reject",
              ...(isPnl
                ? { accountGroup: "", currency: "USD" }
                : { asset: editing.asset }),
              [hidden[2]]: value,
              [shown[2]]: "6",
            },
          ]),
        );
      } finally {
        registerAppVocabulary();
      }
    },
  );

  it("still compares a hidden P&L bound with the edited one", async () => {
    const user = userEvent.setup();
    const policy = "spot_funds_pnl_bounds_kill_switch";
    registerPolicy({
      id: policy,
      allowedScopes: ["global"],
      kinds: [{ kind: "currency" }, { kind: "upper_bound" }],
      catalog: { group: "pnl", wikiUrl: "https://openpit.dev", fields: [] },
    });
    try {
      const { dialog, fetchMock } = renderLimitDialogOverFetch(
        {
          policy,
          mode: "reject",
          scope: "global",
          account: "",
          accountGroup: "",
          asset: "",
          values: { currency: "USD", lower_bound: "10", upper_bound: "20" },
        },
        () => jsonResponse({}),
      );
      const upper = within(dialog).getByLabelText("Upper bound");
      await user.clear(upper);
      await user.type(upper, "9");
      expect(
        within(dialog).getByRole("button", { name: "Save" }),
      ).toBeDisabled();
      expect(fetchMock).not.toHaveBeenCalled();
    } finally {
      registerAppVocabulary();
    }
  });

  const optionalCeilings = policies.flatMap(([[policy, , fields], ceilings]) =>
    ceilings.flatMap(([, label]) =>
      [
        "10,000",
        " ",
        " 7",
        // A P&L bound takes any number, a position ceiling takes zero.
        ...(policy === "order_size_limit" ? ["-5", "0"] : []),
        ...(policy === "position_limit" ? ["-5"] : []),
      ].map((text) => [policy, label, text, { fields, ceilings }] as const),
    ),
  );

  it.each(optionalCeilings)(
    "keeps a refused %s %s %j in its field",
    async (policy, label, text, { fields, ceilings }) => {
      const user = userEvent.setup();
      const { dialog, fetchMock } = renderLimitDialogOverFetch(
        {
          policy,
          mode: "reject",
          scope: "account_asset",
          account: "acc-1",
          accountGroup: "",
          asset: fields.scope === undefined ? "AAPL" : "",
          values: {
            ...(policy.includes("pnl") ? { currency: "USD" } : {}),
            [ceilings[0][0]]: "5",
            [ceilings[1][0]]: "10",
          },
          ...fields,
        },
        () => jsonResponse({}),
      );
      const save = within(dialog).getByRole("button", { name: "Save" });
      expect(save).toBeEnabled();
      const field = within(dialog).getByRole("textbox", { name: label });
      await user.clear(field);
      await user.click(field);
      await user.paste(text);
      expect(field).toHaveValue(text);
      expect(field).toHaveAttribute("aria-invalid", "true");
      expect(save).toBeDisabled();
      expect(fetchMock).not.toHaveBeenCalled();

      await user.clear(field);
      expect(field).toBeValid();
      await user.type(field, "7");
      expect(field).toBeValid();
      expect(save).toBeEnabled();
    },
  );
});

it.each<[string, Limit]>([
  ["rate", accountRateLimit("desk")],
  [
    "order_size",
    {
      ...accountRateLimit("desk"),
      policy: "order_size_limit",
      values: { max_quantity: "5" },
    },
  ],
  [
    "position",
    {
      ...accountRateLimit("desk"),
      policy: "position_limit",
      values: { max_position: "5" },
    },
  ],
  ["spot_funds_pnl_bounds", groupPnlLimit],
  [
    "spot_funds_unrealized_pnl_bounds",
    {
      ...groupPnlLimit,
      policy: "spot_funds_unrealized_pnl_bounds_kill_switch",
    },
  ],
  [
    "spot_funds_total_pnl_bounds",
    { ...groupPnlLimit, policy: "spot_funds_total_pnl_bounds_kill_switch" },
  ],
  ["spot_funds_limit_mode", modeLimit("enforce")],
])("reopens the copied policy row link for %s", (policy, limit) => {
  useLimitsMock.mockReturnValue(readyPage([limit]));
  const page = renderLimits();
  const url = shareLinkUrl(
    screen.getByRole("button", { name: /^Copy link \(/ }),
  );
  page.unmount();
  expect(url.pathname).toBe("/policies");
  const reopened = renderLimits(url.pathname + url.search);
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  expect(lastPolicyListCall()).toEqual([
    expect.objectContaining({ policy }),
    true,
  ]);
  reopened.unmount();
});

it("offers row links only for policies with a filter value", () => {
  const policy = "customhost_policy";
  registerPolicy({
    id: policy,
    allowedScopes: ["account"],
    kinds: [{ kind: "threshold" }],
    catalog: { group: "orders", wikiUrl: "https://openpit.dev", fields: [] },
  });
  try {
    useLimitsMock.mockReturnValue(
      readyPage([
        { ...accountRateLimit("custom-desk"), policy },
        accountRateLimit("standard-desk"),
      ]),
    );
    renderLimits();
    const share = { name: /^Copy link \(/ };
    const custom = screen.getByRole("row", { name: /custom-desk/ });
    const standard = screen.getByRole("row", { name: /standard-desk/ });
    expect(within(custom).queryByRole("button", share)).toBeNull();
    expect(within(standard).getByRole("button", share)).toBeVisible();
  } finally {
    unregisterPolicy(policy);
  }
});

it("keeps the trimmed asset when All policies clears a refused policy", async () => {
  const user = userEvent.setup();
  renderLimits("/policies?policy=bad&asset=+BTC+");
  const field = screen.getByText("Filter by policy").parentElement;
  if (!field) throw new Error("policy filter field not found");
  const policy = within(field).getByRole("combobox");
  expect(policy.textContent).toBe("");
  await user.click(policy);
  await user.click(screen.getByRole("option", { name: "All policies" }));
  expect(screen.queryByText(/Unknown filter in this link/)).toBeNull();
  expect(lastPolicyListCall()).toEqual([
    expect.objectContaining({ policy: "all", asset: "BTC" }),
    true,
  ]);
});

it("gives the policies table the whole width", () => {
  renderLimits();
  expect(screen.getByRole("main").firstElementChild).not.toHaveClass(
    "max-w-[var(--content-max)]",
  );
});
