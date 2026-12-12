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

import * as officer from "@openpit/officer-web";
import { cleanup, render } from "@testing-library/react";
import React from "react";
import { afterEach, expect, it, vi } from "vitest";

afterEach(() => {
  cleanup();
});

it("offers the account mode on a host page using the built package exports", async () => {
  await officer.initOfficerI18n();
  const fetch = vi.fn(async () =>
    Response.json({
      mode: "multi",
      account: "",
      features: { accounts: true, account: "", accountPnlReset: false },
      restartRequired: false,
      live: false,
    }),
  );

  function HostPage() {
    return React.createElement(officer.AccountModePanel, {
      poll: officer.useAccountMode(),
      restart: async () => {},
    });
  }

  const view = render(
    React.createElement(
      officer.ApiClientProvider,
      { config: { baseUrl: "/host/api", fetch } },
      React.createElement(
        officer.AuthProvider,
        { value: officer.allowAllAuth },
        React.createElement(HostPage),
      ),
    ),
  );

  expect(await view.findByText("Saved mode")).toBeTruthy();
  expect(view.getByRole("button", { name: "One account" })).toBeTruthy();
  expect(view.getByRole("button", { name: "Several accounts" })).toBeTruthy();
  expect(fetch).toHaveBeenCalledWith(
    "/host/api/account-mode",
    expect.any(Object),
  );
});
