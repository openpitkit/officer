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

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import { Detail, summary } from "./AccountBlockedAlert";
import type { ActionableAlert } from "./registry";

const alert: ActionableAlert = {
  id: "alert-1",
  type: "account_blocked",
  at: "2026-12-23T00:00:00Z",
  source: "system",
  payload: {
    account: "desk/1",
    reason: "pnl kill switch triggered",
    policy: "spot_funds_pnl_bounds_kill_switch",
    code: "pnl_kill_switch_triggered",
    details: "<b>realized pnl -120, lower bound -100</b>",
  },
  read: false,
  actions: ["close"],
  deliveries: [],
};

function Location() {
  const location = useLocation();
  return <output>{location.pathname + location.search}</output>;
}

function show(shown: ActionableAlert, resolve = vi.fn(), pending = false) {
  return render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter>
        <span>{summary(shown, i18n.t)}</span>
        <Detail alert={shown} pending={pending} resolve={resolve} />
        <Location />
      </MemoryRouter>
    </I18nextProvider>,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

it("names the account, the loss and the limit as text, and opens the account", async () => {
  const resolve = vi.fn().mockResolvedValue(undefined);
  const { container } = show(alert, resolve);
  expect(screen.getByText("Account blocked: desk/1")).toBeInTheDocument();
  expect(screen.getByText("pnl kill switch triggered")).toBeInTheDocument();
  expect(
    screen.getByText("<b>realized pnl -120, lower bound -100</b>"),
  ).toBeInTheDocument();
  expect(container.querySelector("b")).toBeNull();
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Go to account" }));
  expect(screen.getByRole("status")).toHaveTextContent(
    "/accounts?code=desk%2F1&codeMatch=exact",
  );
  expect(resolve).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Close" }));
  expect(resolve).toHaveBeenCalledExactlyOnceWith("close", {});
});

it("shows a manual block without a reason and offers no close the caller lacks", () => {
  show({
    ...alert,
    payload: { account: "desk/1", reason: "" },
    actions: [],
  });
  expect(screen.getByText("No reason recorded.")).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Close" }),
  ).not.toBeInTheDocument();
});

it("disables close while pending", () => {
  show(alert, vi.fn(), true);
  expect(screen.getByRole("button", { name: "Close" })).toBeDisabled();
});

it.each([
  null,
  {},
  { account: "desk/1" },
  { account: "", reason: "stop" },
  { account: "desk/1", reason: "stop", details: 7 },
])("rejects malformed payload %j without offering actions", (payload) => {
  show({ ...alert, payload });
  expect(
    screen.getAllByText("The blocked account alert has an invalid payload."),
  ).toHaveLength(2);
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
});
