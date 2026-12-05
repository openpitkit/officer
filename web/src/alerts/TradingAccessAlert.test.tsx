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

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nextProvider } from "react-i18next";
import { beforeEach, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import type { ActionableAlert } from "./registry";
import { getAlertRenderer } from "./registry";
import { registerAlerts } from "./register";
import { mixedTradingAccess } from "./TradingAccessAlert";

const alert: ActionableAlert = {
  id: "event",
  type: "mixed_trading_access",
  at: "2026-11-16T00:00:00Z",
  source: "panel",
  payload: { account: "desk", title: "<script>Desk</script>" },
  read: false,
  actions: ["acknowledge"],
  deliveries: [],
};
beforeEach(async () => {
  await i18n.changeLanguage("en");
});
it("names the account safely and acknowledges using only the registered action", async () => {
  const resolve = vi.fn().mockResolvedValue(undefined);
  const { container } = render(
    <I18nextProvider i18n={i18n}>
      <span>{mixedTradingAccess.summary(alert, i18n.t)}</span>
      <mixedTradingAccess.Detail
        alert={alert}
        pending={false}
        resolve={resolve}
      />
    </I18nextProvider>,
  );
  expect(screen.getByText(/Paper and live access:/)).toHaveTextContent(
    "<script>Desk</script> (desk)",
  );
  expect(container.querySelector("script")).toBeNull();
  await userEvent
    .setup()
    .click(screen.getByRole("button", { name: "Acknowledge" }));
  expect(resolve).toHaveBeenCalledExactlyOnceWith("acknowledge", {});
});
it("offers no unregistered action", () => {
  render(
    <I18nextProvider i18n={i18n}>
      <mixedTradingAccess.Detail
        alert={{ ...alert, actions: [] }}
        pending={false}
        resolve={vi.fn()}
      />
    </I18nextProvider>,
  );
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
});

it("renders and acknowledges the registered live-connections alert", async () => {
  registerAlerts();
  const liveAlert = { ...alert, type: "multiple_live_connections" };
  const renderer = getAlertRenderer(liveAlert.type);
  expect(renderer).toBeDefined();
  if (!renderer) throw new Error("Missing live-connections renderer");
  const resolve = vi.fn().mockResolvedValue(undefined);
  const invalid = { ...liveAlert, payload: { account: "desk" } };
  render(
    <I18nextProvider i18n={i18n}>
      <renderer.Detail alert={liveAlert} pending={false} resolve={resolve} />
      <renderer.Detail alert={invalid} pending={false} resolve={resolve} />
    </I18nextProvider>,
  );
  expect(renderer.summary(liveAlert, i18n.t)).toBe(
    "Several live connections: <script>Desk</script> (desk)",
  );
  expect(
    screen.getByText(
      /They all share this account's balance and limits in Officer/,
    ),
  ).toHaveTextContent(
    "Account <script>Desk</script> (desk) now has access to more than one live connection.",
  );
  const invalidText =
    "The live-connections alert has an invalid account payload.";
  expect(renderer.summary(invalid, i18n.t)).toBe(invalidText);
  expect(screen.getByText(invalidText)).toBeVisible();
  await userEvent
    .setup()
    .click(screen.getByRole("button", { name: "Acknowledge" }));
  expect(resolve).toHaveBeenCalledExactlyOnceWith("acknowledge", {});
});
