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
import { afterEach, describe, expect, it } from "vitest";

import { AuthProvider } from "./AuthProvider";
import { useHasPermission, type AuthContextValue } from "./auth-context";
import { allowAllAuth } from "./defaultAuth";
import {
  DashboardWidgets,
  RegistryRowActions,
  registerRowAction,
  unregisterRowAction,
  registerWidget,
  unregisterWidget,
  type AccountVisibility,
} from "..";

function PermissionProbe() {
  const hasPermission = useHasPermission();
  return (
    <output aria-label="permission">
      {hasPermission("host.permission") ? "allowed" : "denied"}
    </output>
  );
}

describe("AuthProvider", () => {
  afterEach(() => {
    unregisterRowAction("auth-gated-action");
    unregisterRowAction("auth-open-action");
    unregisterWidget("visible-positions");
    unregisterWidget("desk-total");
  });

  it("throws when no provider is mounted", () => {
    expect(() => render(<PermissionProbe />)).toThrow(
      "useAuth must be used within an AuthProvider",
    );
  });

  it("uses the supplied auth value", () => {
    render(
      <AuthProvider value={allowAllAuth}>
        <PermissionProbe />
      </AuthProvider>,
    );

    expect(screen.getByLabelText("permission").textContent).toBe("allowed");
  });

  it("rejects partial auth props", () => {
    const deny = () => false;
    const incomplete = (
      // @ts-expect-error A predicate alone is an incomplete auth input.
      <AuthProvider hasPermission={deny}>{null}</AuthProvider>
    );
    expect(() => render(incomplete)).toThrow(
      "AuthProvider requires valid fields: user, visibility",
    );
  });

  it.each([
    [
      "user",
      {
        hasPermission: allowAllAuth.hasPermission,
        visibility: allowAllAuth.visibility,
      },
    ],
    ["visibility", { user: null, hasPermission: allowAllAuth.hasPermission }],
    ["hasPermission", { ...allowAllAuth, hasPermission: true }],
  ])("rejects an untyped value with invalid %s", (field, value) => {
    expect(() =>
      render(
        <AuthProvider value={value as unknown as AuthContextValue}>
          {null}
        </AuthProvider>,
      ),
    ).toThrow(`AuthProvider requires valid fields: ${field}`);
  });

  it("hides gated row actions with a restrictive predicate", () => {
    registerRowAction<object, object>({
      id: "auth-gated-action",
      kind: "auth-smoke",
      order: 10,
      permission: "host.permission",
      render: () => <button type="button">Gated action</button>,
    });
    registerRowAction<object, object>({
      id: "auth-open-action",
      kind: "auth-smoke",
      order: 20,
      render: () => <button type="button">Open action</button>,
    });

    render(
      <AuthProvider
        user={null}
        hasPermission={() => false}
        visibility={allowAllAuth.visibility}
      >
        <RegistryRowActions kind="auth-smoke" row={{}} ctx={{}} />
      </AuthProvider>,
    );

    expect(screen.queryByRole("button", { name: "Gated action" })).toBeNull();
    expect(screen.getByRole("button", { name: "Open action" })).not.toBeNull();
  });

  it("passes the current scope to permitted widgets and withholds desk-wide totals from a scoped user", () => {
    const accounts = [
      { code: "first", group: "east" },
      { code: "second", group: "west" },
      { code: "third", group: "south" },
    ];
    registerWidget({
      id: "visible-positions",
      order: 10,
      permission: "positions.read",
      Component: ({ visibility }: { visibility: AccountVisibility }) => (
        <output aria-label="visible accounts">
          {
            accounts.filter(
              (account) =>
                visibility.all ||
                visibility.accounts.includes(account.code) ||
                visibility.accountGroups.includes(account.group),
            ).length
          }
        </output>
      ),
    });
    registerWidget({
      id: "desk-total",
      order: 20,
      accountScope: "all",
      Component: () => (
        <output aria-label="all accounts">{accounts.length}</output>
      ),
    });
    const scope = { all: false, accounts: ["third"], accountGroups: ["east"] };
    const view = (visibility: AccountVisibility, rights: string[]) => (
      <AuthProvider
        value={{
          user: null,
          visibility,
          hasPermission: (right) => rights.includes(right),
        }}
      >
        <DashboardWidgets ids={["visible-positions", "desk-total"]} />
      </AuthProvider>
    );
    const { rerender } = render(view(scope, []));
    expect(screen.queryByLabelText("visible accounts")).toBeNull();
    expect(screen.queryByLabelText("all accounts")).toBeNull();
    rerender(view(scope, ["positions.read"]));
    expect(screen.getByLabelText("visible accounts")).toHaveTextContent("2");
    expect(screen.queryByLabelText("all accounts")).toBeNull();
    rerender(
      view({ all: true, accounts: [], accountGroups: [] }, ["positions.read"]),
    );
    expect(screen.getByLabelText("visible accounts")).toHaveTextContent("3");
    expect(screen.getByLabelText("all accounts")).toHaveTextContent("3");
  });
});
