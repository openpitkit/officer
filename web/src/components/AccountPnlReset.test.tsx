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
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  AccountPnlResetSchedule,
  AccountRealizedPnl,
  ResetAccountPnlConfirm,
} from "@/components/AccountPnlReset";
import {
  fetchResetSchedule,
  recoverResetSchedule,
  saveResetSchedule,
  resetRealizedAccountPnl,
} from "@/api/accountPnlReset";
import { accountRow, renderWithApi } from "@/test/apiClient";
import releasedResult from "@/test/releasedAccountPnlReset.json";
import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
vi.mock("@/api/accountPnlReset", () => ({
  fetchResetSchedule: vi.fn(),
  recoverResetSchedule: vi.fn(),
  saveResetSchedule: vi.fn(),
  resetRealizedAccountPnl: vi.fn(),
}));
beforeEach(async () => {
  vi.resetAllMocks();
  await i18n.changeLanguage("en");
  vi.mocked(fetchResetSchedule).mockResolvedValue({
    job: null,
    runtimeError: "",
  });
});
describe("AccountRealizedPnl", () => {
  it.each([
    ["12.50", "+12.50", "+12.5", "pos"],
    ["0.00", "0.00", "0", "flat"],
    ["100", "+100", "+100", "pos"],
    ["-0.10", "-0.10", "-0.1", "neg"],
  ])(
    "shows %s as %s, and as %s in single-account mode, in one colour",
    (pnl, shown, single, tone) => {
      const account = accountRow("main", { pnl });
      const view = renderWithApi(<AccountRealizedPnl account={account} />);
      expect(screen.getByText(shown)).toHaveClass(`text-[var(--pnl-${tone})]`);
      view.unmount();

      setAccountScope({
        accounts: false,
        account: "main",
        accountPnlReset: false,
      });
      renderWithApi(<AccountRealizedPnl account={account} />);
      expect(screen.getByText(single)).toHaveClass(`text-[var(--pnl-${tone})]`);
    },
  );
});

describe("account P&L force reset", () => {
  it("keeps a refused run count as typed and saves only a positive safe one", async () => {
    vi.mocked(fetchResetSchedule).mockResolvedValue({
      runtimeError: "",
      job: {
        id: "saved",
        state: "ready",
        revision: 1,
        completedRuns: 0,
        spec: {
          schedule: { time: "09:00", timezone: "UTC" },
          termination: { mode: "count", maxRuns: 2 },
        },
        next: { at: "2030-01-01T09:00:00Z" },
      },
    });
    renderWithApi(<AccountPnlResetSchedule />);
    const input = await screen.findByLabelText(
      "Total successful runs, including the first",
    );
    const user = userEvent.setup();
    const wholeNumber = "Enter a whole number, such as 10: digits only.";
    const positive = "Enter a positive whole number of successful runs.";
    for (const [value, message] of [
      ["-1", wholeNumber],
      ["1.5", wholeNumber],
      ["1,5", wholeNumber],
      ["1e2", wholeNumber],
      [" 3", wholeNumber],
      ["01", positive],
    ]) {
      fireEvent.change(input, { target: { value } });
      expect(input).toHaveValue(value);
      expect(input).toHaveAccessibleDescription(message);
      expect(
        within(input.parentElement!.parentElement!).getAllByText(message),
      ).toHaveLength(1);
      await user.click(screen.getByRole("button", { name: "Save" }));
      expect(saveResetSchedule).not.toHaveBeenCalled();
    }
    for (const value of ["0", "9007199254740992", ""]) {
      fireEvent.change(input, { target: { value } });
      expect(input).toBeValid();
      await user.click(screen.getByRole("button", { name: "Save" }));
      expect(await screen.findByText(positive)).toBeVisible();
      expect(saveResetSchedule).not.toHaveBeenCalled();
    }
    vi.mocked(saveResetSchedule).mockResolvedValue({
      job: null,
      runtimeError: "",
    });
    fireEvent.change(input, { target: { value: "0" } });
    await user.click(input);
    await user.keyboard("{ArrowUp}");
    expect(input).toHaveValue("1");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(saveResetSchedule).toHaveBeenCalledWith(
        expect.anything(),
        expect.objectContaining({ termination: { mode: "count", maxRuns: 1 } }),
      ),
    );
  });
  it("disables paused fields and edits the end datetime explicitly in UTC", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchResetSchedule).mockResolvedValue({
      runtimeError: "",
      job: {
        id: "existing",
        state: "paused",
        revision: 12,
        completedRuns: 2,
        spec: {
          schedule: { time: "09:00", timezone: "Asia/Tokyo" },
          termination: { mode: "until", until: "2030-01-01T00:00:00Z" },
        },
        next: { at: "2029-12-31T00:00:00Z" },
      },
    });
    vi.mocked(saveResetSchedule).mockResolvedValue({
      job: null,
      runtimeError: "",
    });
    renderWithApi(<AccountPnlResetSchedule />);
    const field = await screen.findByLabelText("End date and time (UTC)");
    expect(field).toHaveAttribute("type", "datetime-local");
    expect(field).toBeDisabled();
    expect(screen.getByLabelText("Daily reset time")).toBeDisabled();
    expect(screen.getByLabelText("Time zone")).toBeDisabled();
    expect(screen.getByLabelText("Repetition ends")).toBeDisabled();
    await user.click(
      screen.getByRole("checkbox", { name: "Enable daily reset" }),
    );
    fireEvent.change(field, { target: { value: "" } });
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(
      await screen.findByText("Select a valid end date and time in UTC."),
    ).toBeVisible();
    expect(saveResetSchedule).not.toHaveBeenCalled();
    fireEvent.change(field, { target: { value: "2030-01-01T00:00" } });
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(saveResetSchedule).toHaveBeenCalledWith(expect.anything(), {
        enabled: true,
        time: "09:00",
        timezone: "Asia/Tokyo",
        termination: { mode: "until", until: "2030-01-01T00:00:00.000Z" },
        revision: 12,
      }),
    );
  });
  it("requires confirmation for a halted account and preserves failure for review", async () => {
    const user = userEvent.setup();
    const onDone = vi.fn();
    const onClose = vi.fn();
    vi.mocked(resetRealizedAccountPnl)
      .mockRejectedValueOnce(new Error("store unavailable"))
      .mockResolvedValueOnce();
    renderWithApi(
      <ResetAccountPnlConfirm
        account={accountRow("halted", {
          pnl: "",
          pnlHaltReason: "missing_fx",
          blocked: true,
        })}
        onDone={onDone}
        onClose={onClose}
      />,
    );
    expect(screen.getByRole("alertdialog")).toHaveTextContent(
      "Reset realized P&L for halted?",
    );
    expect(screen.getByRole("alertdialog")).toHaveTextContent(
      "Accounts already blocked stay blocked",
    );
    expect(resetRealizedAccountPnl).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Reset to 0" }));
    expect(await screen.findByText("store unavailable")).toBeVisible();
    expect(onDone).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Reset to 0" }));
    await waitFor(() => expect(onDone).toHaveBeenCalledOnce());
    expect(resetRealizedAccountPnl).toHaveBeenLastCalledWith(
      expect.anything(),
      "halted",
    );
  });
  it("leaves new daily time and timezone empty and saves one explicit rule", async () => {
    const user = userEvent.setup();
    vi.mocked(saveResetSchedule).mockResolvedValue({
      job: null,
      runtimeError: "",
    });
    renderWithApi(<AccountPnlResetSchedule />);
    expect(
      await screen.findByText("Not configured", { exact: false }),
    ).toBeVisible();
    const time = await screen.findByLabelText("Daily reset time");
    expect(time).toHaveValue("");
    expect(time).toHaveAttribute("type", "time");
    expect(
      screen.getByRole("checkbox", { name: "Enable daily reset" }),
    ).not.toBeChecked();
    expect(time).toBeDisabled();
    expect(screen.getByLabelText("Time zone")).toBeDisabled();
    await user.click(
      screen.getByRole("checkbox", { name: "Enable daily reset" }),
    );
    expect(screen.getByLabelText("Time zone")).toHaveTextContent(
      "Select a time zone from the list.",
    );
    fireEvent.change(time, { target: { value: "09:30" } });
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(saveResetSchedule).not.toHaveBeenCalled();
    await user.click(screen.getByLabelText("Time zone"));
    await user.type(screen.getByRole("searchbox"), "Europe/London");
    await user.click(
      screen.getByRole("menuitemradio", { name: "Europe/London" }),
    );
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(saveResetSchedule).toHaveBeenCalledWith(expect.anything(), {
        enabled: true,
        time: "09:30",
        timezone: "Europe/London",
        termination: { mode: "forever" },
        revision: 0,
      }),
    );
  });
  it.each(["ready", "paused", "completed"])(
    "reads the checkbox from the saved %s schedule",
    async (state) => {
      vi.mocked(fetchResetSchedule).mockResolvedValue({
        runtimeError: "",
        job: {
          id: "saved",
          state,
          revision: 4,
          completedRuns: 0,
          spec: {
            schedule: { time: "09:00", timezone: "Europe/London" },
            termination: { mode: "forever" },
          },
          next: { at: "2030-01-01T09:00:00Z" },
        },
      });
      renderWithApi(<AccountPnlResetSchedule />);
      const checkbox = await screen.findByRole("checkbox", {
        name: "Enable daily reset",
      });
      if (state === "ready") {
        expect(checkbox).toBeChecked();
        expect(screen.getByLabelText("Time zone")).toBeEnabled();
      } else {
        expect(checkbox).not.toBeChecked();
        expect(screen.getByLabelText("Time zone")).toBeDisabled();
      }
      expect(screen.getByLabelText("Time zone")).toHaveTextContent(
        "Europe/London",
      );
    },
  );
  it("never silently retries an interrupted occurrence", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchResetSchedule).mockResolvedValue({
      runtimeError: "",
      job: {
        id: "one-job",
        revision: 8,
        state: "interrupted",
        completedRuns: 2,
        spec: {
          schedule: { time: "09:00", timezone: "UTC" },
          termination: { mode: "count", maxRuns: 100 },
        },
        next: { at: "2030-01-01T09:00:00Z" },
        error: "effects uncertain",
        last: {
          finishedAt: "2030-01-01T09:01:00Z",
          outcome: "interrupted",
          error: "effects uncertain",
          result: {
            skippedReason: "",
            selected: 10000,
            applied: 8860,
            alreadyRecorded: 140,
            failed: 1000,
            durationMs: 600,
          },
        },
      },
    });
    vi.mocked(recoverResetSchedule).mockResolvedValue({
      job: null,
      runtimeError: "",
    });
    renderWithApi(<AccountPnlResetSchedule />);
    expect(
      (await screen.findAllByText("Interrupted", { exact: false }))[0],
    ).toBeVisible();
    expect(
      screen.getByText(
        "Realized P&L reset on 8860 of 10000 accounts in 600 ms. Already recorded 140. Failed 1000.",
      ),
    ).toBeVisible();
    expect(recoverResetSchedule).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Retry occurrence" }));
    await waitFor(() =>
      expect(recoverResetSchedule).toHaveBeenCalledWith(
        expect.anything(),
        8,
        "retry",
      ),
    );
  });
});

describe("account P&L reset schedule split rights", () => {
  it("neither requests nor renders the schedule when its read is denied", async () => {
    renderWithApi(<AccountPnlResetSchedule />, {
      auth: { can: (id) => id !== "account-pnl-reset-schedule.get" },
    });

    expect(screen.queryByText("Daily P&L reset")).toBeNull();
    expect(fetchResetSchedule).not.toHaveBeenCalled();
  });

  it("shows the schedule status without Save when its save is denied", async () => {
    renderWithApi(<AccountPnlResetSchedule />, {
      auth: { can: (id) => id !== "account-pnl-reset-schedule.put" },
    });

    expect(await screen.findByText(/^Status:/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(
      screen.getByRole("link", {
        name: "Video guide on YouTube: counting losses per day",
      }).previousElementSibling,
    ).toBe(screen.getByRole("heading", { name: "Daily P&L reset" }));
  });
});

it("keeps the editor readable with the released result", async () => {
  const { decodeResetSchedule } = await vi.importActual<
    typeof import("@/api/accountPnlReset")
  >("@/api/accountPnlReset");
  vi.mocked(fetchResetSchedule).mockResolvedValue(
    decodeResetSchedule({
      runtimeError: "",
      job: {
        id: "daily",
        state: "ready",
        revision: 1,
        completedRuns: 0,
        spec: {
          schedule: { time: "09:00", timezone: "UTC" },
          termination: { mode: "forever" },
        },
        next: { at: "2030-01-01T09:00:00Z" },
        last: {
          finishedAt: "2029-12-31T09:00:00Z",
          outcome: "failed",
          result: releasedResult,
        },
      },
    }),
  );
  renderWithApi(<AccountPnlResetSchedule />);
  expect(
    await screen.findByText("2 accounts selected · Failed: 1"),
  ).toBeInTheDocument();
  expect(screen.queryByText(/Already recorded/)).not.toBeInTheDocument();
  expect(screen.queryByText(/in \d+ ms/)).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Save" })).toBeInTheDocument();
});
