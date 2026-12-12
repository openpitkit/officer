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
import type { TradingConnection, TradingSnapshot } from "@/api/types";
import { allowAllAuth, AuthProvider } from "@/framework";
import i18n from "@/i18n";
import {
  AccountVenueAccess,
  AccountTradingAccessWarning,
} from "./AccountVenueAccess";

function connection(
  id: string,
  mode: TradingConnection["mode"],
  access: TradingConnection["access"],
): TradingConnection {
  return {
    id,
    mode,
    access,
    enabled: false,
    provider: "alpaca",
    label: id,
    venueIdentity: id,
    state: "stopped",
    diagnostics: [],
    secrets: {},
    instruments: [],
    feeAccount: "",
  };
}
const snapshot: TradingSnapshot = {
  providers: [],
  connections: [
    connection("paper", "paper", [
      { account: "desk", accountGroup: "", venueAccount: "", group: "" },
      { account: "", accountGroup: "group", venueAccount: "", group: "" },
    ]),
    connection("live", "live", [
      { account: "", accountGroup: "group", venueAccount: "", group: "" },
    ]),
    connection("unrelated", "live", [
      { account: "other", accountGroup: "", venueAccount: "", group: "" },
    ]),
  ],
};

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

it("deduplicates own plus inherited access and warns for disabled mixed venues", async () => {
  const onOpen = vi.fn();
  render(
    <AuthProvider value={allowAllAuth}>
      <I18nextProvider i18n={i18n}>
        <AccountVenueAccess
          account="desk"
          group="group"
          snapshot={snapshot}
          onOpen={onOpen}
        />
      </I18nextProvider>
    </AuthProvider>,
  );
  expect(screen.getByText("2")).toBeVisible();
  const warning = screen.getByRole("note");
  expect(warning).toHaveAttribute("tabindex", "0");
  expect(warning).toHaveAttribute("title", warning.getAttribute("aria-label"));
  expect(warning).toHaveAccessibleName(/both paper and live/);
  expect(
    screen.getByLabelText("Includes access inherited from the account group."),
  ).toBeVisible();
  await userEvent
    .setup()
    .click(screen.getByRole("button", { name: "Trading connection access" }));
  expect(onOpen).toHaveBeenCalledOnce();
});

it("keeps unknown access explicit and its dialog action reachable", () => {
  render(
    <AuthProvider value={allowAllAuth}>
      <I18nextProvider i18n={i18n}>
        <AccountVenueAccess
          account="desk"
          group="group"
          snapshot={null}
          onOpen={vi.fn()}
        />
      </I18nextProvider>
    </AuthProvider>,
  );
  expect(screen.getByText("-")).toBeVisible();
  expect(screen.queryByRole("note")).not.toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Trading connection access" }),
  ).toBeEnabled();
});

function renderDenying(denied: string[]) {
  render(
    <AuthProvider
      value={{ ...allowAllAuth, can: (id) => !denied.includes(id) }}
    >
      <I18nextProvider i18n={i18n}>
        <AccountVenueAccess
          account="desk"
          group="group"
          snapshot={snapshot}
          onOpen={vi.fn()}
        />
      </I18nextProvider>
    </AuthProvider>,
  );
}

it("drops the opener, keeping the count, when neither grant nor revoke is allowed", () => {
  renderDenying(["trading.access.put", "trading.access.delete"]);
  expect(screen.getByText("2")).toBeVisible();
  expect(
    screen.queryByRole("button", { name: "Trading connection access" }),
  ).not.toBeInTheDocument();
});

it("drops the opener when the grant waits for accounts.get and revoking is denied", () => {
  renderDenying(["accounts.get", "trading.access.delete"]);
  expect(
    screen.queryByRole("button", { name: "Trading connection access" }),
  ).not.toBeInTheDocument();
});

it("keeps the opener while revoking is allowed", () => {
  renderDenying(["trading.access.put"]);
  expect(
    screen.getByRole("button", { name: "Trading connection access" }),
  ).toBeVisible();
});

it("does not classify an account dialog until group membership is known", () => {
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <AccountTradingAccessWarning
        subject={{ account: "desk" }}
        group={null}
        snapshot={snapshot}
      />
    </I18nextProvider>,
  );
  expect(screen.queryByRole("note")).not.toBeInTheDocument();
  rerender(
    <I18nextProvider i18n={i18n}>
      <AccountTradingAccessWarning
        subject={{ account: "desk" }}
        group="group"
        snapshot={snapshot}
      />
    </I18nextProvider>,
  );
  expect(screen.getByRole("note")).toHaveAccessibleName(/both paper and live/);
});

it.each([
  { surface: "account cell", groupSubject: false },
  { surface: "account dialog", groupSubject: false },
  { surface: "group dialog", groupSubject: true },
])(
  "shows the live connections note in the $surface",
  ({ surface, groupSubject }) => {
    const secondLive = connection("second-live", "live", [
      { account: "desk", accountGroup: "", venueAccount: "", group: "" },
      { account: "", accountGroup: "group", venueAccount: "", group: "" },
    ]);
    const show = (current: TradingSnapshot) => (
      <AuthProvider value={allowAllAuth}>
        <I18nextProvider i18n={i18n}>
          {surface === "account cell" ? (
            <AccountVenueAccess
              account="desk"
              group="group"
              snapshot={current}
              onOpen={vi.fn()}
            />
          ) : (
            <AccountTradingAccessWarning
              subject={
                groupSubject ? { accountGroup: "group" } : { account: "desk" }
              }
              group={groupSubject ? null : "group"}
              snapshot={current}
            />
          )}
        </I18nextProvider>
      </AuthProvider>
    );
    const groupMixedText =
      "This group's grants give each member account access to both paper and live venue accounts, including through disabled connections. Check the destination mode before sending orders.";
    const groupMultipleLiveText =
      "This group's grants give each member account access to more than one live connection. Those connections share that account's balance and limits in Officer.";
    const mixed = groupSubject
      ? groupMixedText
      : /This account has access to both paper and live/;
    const multipleLive = groupSubject
      ? groupMultipleLiveText
      : /This account has access to more than one live connection/;
    const { rerender } = render(show(snapshot));
    expect(screen.getByRole("note")).toHaveAccessibleName(mixed);
    expect(
      screen.queryByRole("note", { name: multipleLive }),
    ).not.toBeInTheDocument();
    rerender(
      show({ ...snapshot, connections: [...snapshot.connections, secondLive] }),
    );
    const mixedNote = screen.getByRole("note", { name: mixed });
    const multipleLiveNote = screen.getByRole("note", { name: multipleLive });
    expect(mixedNote).toBeVisible();
    expect(multipleLiveNote).toBeVisible();
    expect(mixedNote).toHaveAttribute(
      "title",
      mixedNote.getAttribute("aria-label"),
    );
    expect(multipleLiveNote).toHaveAttribute(
      "title",
      multipleLiveNote.getAttribute("aria-label"),
    );
    if (surface === "account cell") {
      expect(mixedNote.querySelector("svg")).toHaveClass("lucide-circle-alert");
      expect(multipleLiveNote.querySelector("svg")).toHaveClass("lucide-info");
      expect(mixedNote).toHaveClass("text-[var(--warn)]");
      expect(multipleLiveNote).not.toHaveClass("text-[var(--warn)]");
    }
    if (groupSubject) {
      expect(screen.getByText(groupMixedText)).toBeVisible();
      expect(screen.getByText(groupMultipleLiveText)).toBeVisible();
    }
    rerender(
      show({
        ...snapshot,
        connections: [
          ...snapshot.connections.filter((row) => row.mode === "live"),
          secondLive,
        ],
      }),
    );
    expect(screen.getByRole("note")).toHaveAccessibleName(multipleLive);
  },
);
