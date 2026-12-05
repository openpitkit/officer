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
import { MemoryRouter } from "react-router-dom";
import { afterEach, expect, it, vi } from "vitest";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  delete document.documentElement.dataset.density;
  delete document.documentElement.dataset.tradeStyle;
});

async function mountAssets(auth) {
  vi.stubGlobal("matchMedia", () => ({
    matches: false,
    addEventListener() {},
    removeEventListener() {},
  }));
  await officer.initOfficerI18n();
  officer.registerOfficerDefaults();
  officer.setAccountScope({
    accounts: true,
    account: "",
    accountPnlReset: false,
  });
  officer.setPanelSession("token");
  const assets = officer.getRoutes().find(({ id }) => id === "assets");
  expect(assets?.Component).toBeTypeOf("function");
  const fetch = vi.fn(async () =>
    Response.json({ error: { code: "not_implemented" } }, { status: 501 }),
  );

  const view = render(
    React.createElement(
      MemoryRouter,
      { initialEntries: ["/assets"] },
      React.createElement(
        officer.ThemeProvider,
        null,
        React.createElement(
          officer.DisplayPreferencesProvider,
          {
            defaultDensity: "terminal",
            defaultTradeStyle: "ladder",
            densityStorageKey: "host-test-density",
            tradeStyleStorageKey: "host-test-trade-style",
          },
          React.createElement(
            officer.SidebarProvider,
            null,
            React.createElement(
              officer.ApiClientProvider,
              { config: { baseUrl: "/host/api", fetch } },
              React.createElement(
                officer.AuthProvider,
                { value: auth },
                React.createElement(
                  officer.ReferencePageContext.Provider,
                  { value: officer.openReferencePageFeatures },
                  React.createElement(assets.Component),
                ),
              ),
            ),
          ),
        ),
      ),
    ),
  );
  return { view, fetch };
}

it("renders the built asset page with the public display provider", async () => {
  const { view, fetch } = await mountAssets(officer.allowAllAuth);

  expect(await view.findByRole("heading", { name: "Assets" })).toBeTruthy();
  expect(document.documentElement.dataset.density).toBe("terminal");
  expect(document.documentElement.dataset.tradeStyle).toBe("ladder");
  await view.findAllByText("The requested operation is not implemented.");
  expect(fetch).toHaveBeenCalled();
});

it("omits the assets tab and never requests assets when the host denies assets.list.get", async () => {
  const { view, fetch } = await mountAssets({
    ...officer.allowAllAuth,
    can: (id) => id !== "assets.list.get",
  });

  expect(await view.findByRole("button", { name: "Classes" })).toBeTruthy();
  expect(view.queryByRole("button", { name: "Assets" })).toBeNull();
  await vi.waitFor(() => expect(fetch).toHaveBeenCalled());
  const paths = fetch.mock.calls.map(
    ([url]) => new URL(url, "http://host").pathname,
  );
  expect(paths).toContain("/host/api/asset-classes");
  expect(paths).not.toContain("/host/api/assets");
});
