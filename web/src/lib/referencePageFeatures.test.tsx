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

import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";

import { AuthProvider } from "@/framework/auth/AuthProvider";
import { allowAllAuth } from "@/framework/auth/defaultAuth";
import { registerRoute, unregisterRoute } from "@/framework/registries/routes";
import { limitedAccountVisibility } from "@/test/apiClient";

import {
  openReferencePageFeatures,
  ReferencePageContext,
  useReferencePageFeatures,
} from "./referencePageFeatures";

const rules = {
  ...openReferencePageFeatures,
  trading: { permission: "groups.read" },
  settings: { anyPermission: ["classes.read", "assets.read"] },
  resetPnl: { anyPermission: ["accounts.write", "assets.write"] },
  csv: false,
  forceDelete: { accountScope: "all" },
} as const;

const rights = ["assets.read", "orders.read"];

function Wrapper({ children }: { children: ReactNode }) {
  return (
    <AuthProvider
      user={null}
      hasPermission={(right) => rights.includes(right)}
      can={allowAllAuth.can}
      visibility={limitedAccountVisibility}
    >
      <ReferencePageContext.Provider value={rules}>
        {children}
      </ReferencePageContext.Provider>
    </AuthProvider>
  );
}

afterEach(() => {
  unregisterRoute("reference-test-orders");
  unregisterRoute("reference-test-audit");
});

describe("reference page rules", () => {
  it("requires a reference rules provider", () => {
    expect(() =>
      renderHook(useReferencePageFeatures, {
        wrapper: ({ children }) => (
          <AuthProvider value={allowAllAuth}>{children}</AuthProvider>
        ),
      }),
    ).toThrow(
      "useReferencePageFeatures must be used within a ReferencePageContext.Provider",
    );
  });
  it("offers every feature by default", () => {
    const { result } = renderHook(useReferencePageFeatures, {
      wrapper: ({ children }) => (
        <AuthProvider value={allowAllAuth}>
          <ReferencePageContext.Provider value={openReferencePageFeatures}>
            {children}
          </ReferencePageContext.Provider>
        </AuthProvider>
      ),
    });

    expect(result.current).toEqual({
      forceDelete: true,
      trading: true,
      csv: true,
      settings: true,
      maintenanceNotices: true,
      resetPnl: true,
      forceExecutionReport: true,
      apiDocs: true,
      submitModePreference: true,
      mcpGuide: true,
      hasPage: expect.any(Function) as unknown,
    });
  });
  it.each([
    ["trading", false],
    ["settings", true],
    ["resetPnl", false],
    ["csv", false],
    ["forceDelete", false],
  ] as const)("evaluates the %s rule as %s", (feature, allowed) => {
    const { result } = renderHook(useReferencePageFeatures, {
      wrapper: Wrapper,
    });

    expect(result.current[feature]).toBe(allowed);
  });

  it.each([
    ["reference-test-orders", true],
    ["reference-test-audit", false],
    ["reference-test-unknown", false],
  ] as const)("checks route %s and returns %s", (id, allowed) => {
    registerRoute({
      id: "reference-test-orders",
      path: "/reference-test-orders",
      order: 1,
      anyPermission: ["orders.write", "orders.read"],
    });
    registerRoute({
      id: "reference-test-audit",
      path: "/reference-test-audit",
      order: 2,
      permission: "audit.read",
    });

    const { result } = renderHook(useReferencePageFeatures, {
      wrapper: Wrapper,
    });

    expect(result.current.hasPage(id)).toBe(allowed);
  });
});
