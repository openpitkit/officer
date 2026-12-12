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

import { describe, expect, it } from "vitest";

import i18n from "@/i18n";
import { setAccountScope } from "@/lib/accountScope";
import { pnlDecimals, pnlDigits, withPnlDigits } from "@/lib/pnl";
import { jsonResponse } from "@/test/apiClient";
import { createApiClient, createOfficerApi } from "@/framework";

function hideAccounts() {
  setAccountScope({ accounts: false, account: "main", accountPnlReset: false });
}

const CASES = [
  ["0.00", "0"],
  ["12.50", "12.5"],
  ["-0.10", "-0.1"],
  ["+7.0", "+7"],
  ["1.0050", "1.005"],
  ["12.5", "12.5"],
  ["100", "100"],
  ["1000", "1000"],
  // More digits than a float keeps.
  ["9007199254740993.000000000000000010", "9007199254740993.00000000000000001"],
  ["", ""],
  ["-", "-"],
  ["12.", "12."],
  ["1e10", "1e10"],
  ["1.50 USD", "1.50 USD"],
] as const;

describe("pnlDigits", () => {
  it.each(CASES)("shows %j as %j in single-account mode", (value, shown) => {
    hideAccounts();
    expect(pnlDigits(value)).toBe(shown);
  });

  it.each(CASES)("keeps %j while accounts are shown", (value) => {
    expect(pnlDigits(value)).toBe(value);
  });
});

describe("pnlDecimals", () => {
  it("always hides closing zeros in single-account mode", () => {
    const chosen = { places: 4, hideZeros: false };
    expect(pnlDecimals(chosen)).toEqual(chosen);
    hideAccounts();
    expect(pnlDecimals(chosen)).toEqual({ places: 4, hideZeros: true });
  });
});

describe("withPnlDigits", () => {
  // Through the real client, so its reason keys and these cannot drift apart.
  async function refusal(): Promise<string> {
    const asset = "AAPL";
    const reasons = [
      { account: "main", kind: "available", asset, value: "1.50" },
      { account: "main", kind: "average_entry_price", asset, value: "2.50" },
      { account: "main", kind: "realized_pnl", asset, value: "-3.50" },
      { account: "main", kind: "account_pnl", value: "-4.00" },
      { account: "main", kind: "account_pnl_halt", value: "missing_fx" },
    ];
    const api = createOfficerApi(
      createApiClient({
        baseUrl: "/api/v1",
        fetch: async () =>
          jsonResponse(
            { error: { code: "currency_change_blocked", reasons } },
            409,
          ),
        translate: (key, params) => i18n.t(key, withPnlDigits(key, params)),
      }),
    );
    const error: unknown = await api
      .setAccountCurrency("main", "USD", "reject")
      .catch((err: unknown) => err);
    return (error as Error).message.split("\n").slice(1).join("\n");
  }

  it("shortens only the P&L amounts of a refused currency change", async () => {
    hideAccounts();
    expect(await refusal()).toBe(
      [
        "Account main: available AAPL balance = 1.50.",
        "Account main: average entry price for AAPL = 2.50.",
        "Account main: realized P&L for AAPL = -3.5.",
        "Account main: accumulated P&L = -4.",
        "Account main: P&L calculation is stopped (reason: a required FX quote is unavailable).",
      ].join("\n"),
    );
  });

  it("keeps every digit while accounts are shown", async () => {
    const message = await refusal();
    expect(message).toContain("realized P&L for AAPL = -3.50.");
    expect(message).toContain("accumulated P&L = -4.00.");
  });
});
