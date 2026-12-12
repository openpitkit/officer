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

import { act, renderHook } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { AuthProvider } from "@/framework/auth/AuthProvider";
import { allowAllAuth } from "@/framework/auth/defaultAuth";
import { GlobalAccountFilterProvider } from "@/lib/GlobalAccountFilterProvider";
import { setAccountScope } from "@/lib/accountScope";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "@/lib/globalAccountFilter";
import { limitedAccountVisibility } from "@/test/apiClient";

function Wrapper({
  children,
  visibility = allowAllAuth.visibility,
}: {
  children: ReactNode;
  visibility?: typeof allowAllAuth.visibility;
}) {
  return createElement(AuthProvider, {
    value: { ...allowAllAuth, visibility },
    children: createElement(GlobalAccountFilterProvider, { children }),
  });
}

function useFilterAndToggle(
  draft: string,
  suggestions: readonly string[] = [],
) {
  return {
    filter: useGlobalAccountFilter(),
    toggle: useGlobalAccountToggle(draft, suggestions),
  };
}

describe("useGlobalAccountFilter", () => {
  it("throws without a global account filter provider", () => {
    expect(() => renderHook(useGlobalAccountFilter)).toThrow(
      "useGlobalAccountFilter must be used within a GlobalAccountFilterProvider",
    );
  });

  it("keeps an independent pin per mounted provider", () => {
    const first = renderHook(() => useFilterAndToggle(" acc-7 "), {
      wrapper: Wrapper,
    });
    const second = renderHook(useGlobalAccountFilter, { wrapper: Wrapper });

    act(() => first.result.current.toggle.onToggle());
    expect(first.result.current.filter.account).toBe("acc-7");
    expect(first.result.current.filter.enabled).toBe(true);
    expect(second.result.current.account).toBe("");
  });

  it("hides the pin in single-account mode and retains the selection", () => {
    const { rerender, result } = renderHook(() => useFilterAndToggle("acc-7"), {
      wrapper: Wrapper,
    });
    act(() => result.current.toggle.onToggle());

    setAccountScope({
      accounts: false,
      account: "main",
      accountPnlReset: false,
    });
    rerender();
    expect(result.current.filter.account).toBe("");
    expect(result.current.filter.enabled).toBe(false);

    setAccountScope({ accounts: true, account: "", accountPnlReset: false });
    rerender();
    expect(result.current.filter.account).toBe("acc-7");
    expect(result.current.filter.enabled).toBe(true);
  });
});

describe("useGlobalAccountToggle", () => {
  it("blocks an unlisted draft even when onToggle is called directly", () => {
    const { result } = renderHook(
      () => useFilterAndToggle("unlisted", ["listed"]),
      {
        wrapper: ({ children }) =>
          createElement(Wrapper, {
            children,
            visibility: limitedAccountVisibility,
          }),
      },
    );

    expect(result.current.toggle.disabled).toBe(true);
    act(() => result.current.toggle.onToggle());
    expect(result.current.filter.account).toBe("");
  });

  it("pins a listed draft and can clear the current pin after suggestions disappear", () => {
    const { result, rerender } = renderHook(
      (suggestions) => useFilterAndToggle(" desk-alpha ", suggestions),
      {
        initialProps: ["desk-alpha"],
        wrapper: ({ children }) =>
          createElement(Wrapper, {
            children,
            visibility: limitedAccountVisibility,
          }),
      },
    );

    expect(result.current.toggle.disabled).toBe(false);
    act(() => result.current.toggle.onToggle());
    expect(result.current.filter.account).toBe("desk-alpha");
    rerender([]);
    expect(result.current.toggle.active).toBe(true);
    expect(result.current.toggle.disabled).toBe(false);
    act(() => result.current.toggle.onToggle());
    expect(result.current.filter.account).toBe("");
  });

  it("pins a free-form code but rejects a blank draft in the standalone scope", () => {
    const { result, rerender } = renderHook(
      (draft) => useFilterAndToggle(draft),
      {
        initialProps: " free-form ",
        wrapper: Wrapper,
      },
    );

    expect(result.current.toggle.disabled).toBe(false);
    act(() => result.current.toggle.onToggle());
    expect(result.current.filter.account).toBe("free-form");
    rerender(" ");
    expect(result.current.toggle.disabled).toBe(true);
    act(() => result.current.toggle.onToggle());
    expect(result.current.filter.account).toBe("free-form");
  });
});
