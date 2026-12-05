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

import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";

import { AuthProvider } from "@/framework/auth/AuthProvider";
import { allowAllAuth } from "@/framework/auth/defaultAuth";
import type {
  AccountVisibility,
  AuthContextValue,
  User,
} from "@/framework/auth/auth-context";
import { limitedAccountVisibility } from "@/test/apiClient";

import { GlobalAccountFilterProvider } from "./GlobalAccountFilterProvider";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "./globalAccountFilter";

const storageKey = "pit-officer-global-account-filter";
const initialUser = { permissions: ["accounts.read"] };
const deny = () => false;

function FilterProbe() {
  const filter = useGlobalAccountFilter();
  const [draft, setDraft] = useState("");
  const toggle = useGlobalAccountToggle(" desk-alpha ", ["desk-alpha"], () =>
    setDraft("local draft"),
  );
  return (
    <>
      <output aria-label="Pin">{filter.account}</output>
      <output aria-label="Mode">
        {filter.requireListedAccount ? "Listed only" : "Unrestricted"}
      </output>
      <output aria-label="Draft">{draft}</output>
      <button type="button" onClick={toggle.onToggle}>
        Set filter
      </button>
    </>
  );
}

function view(
  visibility: AccountVisibility,
  user: User = initialUser,
  persist = false,
  hasPermission: AuthContextValue["hasPermission"] = allowAllAuth.hasPermission,
  can: AuthContextValue["can"] = allowAllAuth.can,
) {
  return (
    <AuthProvider
      user={user}
      hasPermission={hasPermission}
      can={can}
      visibility={visibility}
    >
      <GlobalAccountFilterProvider persist={persist}>
        <FilterProbe />
      </GlobalAccountFilterProvider>
    </AuthProvider>
  );
}

describe("GlobalAccountFilterProvider", () => {
  it("uses listed-only pinning for limited visibility", () => {
    const { rerender } = render(view(allowAllAuth.visibility));

    expect(screen.getByLabelText("Mode")).toHaveTextContent("Unrestricted");
    rerender(view(limitedAccountVisibility));
    expect(screen.getByLabelText("Mode")).toHaveTextContent("Listed only");
  });

  it.each([
    ["account visibility", { ...limitedAccountVisibility, accounts: [] }],
    [
      "group visibility",
      { ...limitedAccountVisibility, accountGroups: ["desk"] },
    ],
    ["unrestricted visibility", { ...limitedAccountVisibility, all: true }],
    [
      "user identity without an id",
      limitedAccountVisibility,
      { ...initialUser },
    ],
    [
      "permission predicate identity",
      limitedAccountVisibility,
      initialUser,
      deny,
    ],
    [
      "route predicate identity",
      limitedAccountVisibility,
      initialUser,
      allowAllAuth.hasPermission,
      deny,
    ],
  ] as const)(
    "clears the pin and remounts children when %s changes",
    (_, visibility, user?, hasPermission?, can?) => {
      const { rerender } = render(view(limitedAccountVisibility));
      fireEvent.click(screen.getByRole("button", { name: "Set filter" }));
      expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-alpha");
      expect(screen.getByLabelText("Draft")).toHaveTextContent("local draft");

      rerender(view(visibility, user, false, hasPermission, can));

      expect(screen.getByLabelText("Pin")).toBeEmptyDOMElement();
      expect(screen.getByLabelText("Draft")).toBeEmptyDOMElement();
    },
  );

  it("keeps the pin and the subtree when the auth values stay equal", () => {
    const { rerender } = render(view(limitedAccountVisibility));
    fireEvent.click(screen.getByRole("button", { name: "Set filter" }));

    rerender(
      view({
        ...limitedAccountVisibility,
        accounts: ["desk-alpha"],
        accountGroups: [],
      }),
    );

    expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-alpha");
    expect(screen.getByLabelText("Draft")).toHaveTextContent("local draft");
  });

  it("restores and writes the pin when persistence is enabled", () => {
    localStorage.setItem(storageKey, "desk-stored");

    const { unmount } = render(
      view(allowAllAuth.visibility, initialUser, true),
    );
    expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-stored");
    fireEvent.click(screen.getByRole("button", { name: "Set filter" }));
    expect(localStorage.getItem(storageKey)).toBe("desk-alpha");
    expect(document.cookie).toContain(`${storageKey}=desk-alpha`);

    unmount();
    render(view(allowAllAuth.visibility, initialUser, true));
    expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-alpha");
  });

  it("does not restore or write a saved pin under limited visibility", () => {
    localStorage.setItem(storageKey, "desk-stored");
    document.cookie = `${storageKey}=cookie-stored; Path=/`;

    render(view(limitedAccountVisibility, initialUser, true));

    expect(screen.getByLabelText("Pin")).toBeEmptyDOMElement();
    fireEvent.click(screen.getByRole("button", { name: "Set filter" }));
    expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-alpha");
    expect({
      storage: localStorage.getItem(storageKey),
      cookie: document.cookie,
    }).toEqual({
      storage: "desk-stored",
      cookie: expect.stringContaining(`${storageKey}=cookie-stored`),
    });
  });

  it("does not read or write the saved pin by default", () => {
    localStorage.setItem(storageKey, "desk-stored");

    render(view(allowAllAuth.visibility));
    expect(screen.getByLabelText("Pin")).toBeEmptyDOMElement();
    fireEvent.click(screen.getByRole("button", { name: "Set filter" }));
    expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-alpha");
    expect(localStorage.getItem(storageKey)).toBe("desk-stored");
  });

  it("clears the active pin without writing storage when visibility narrows", () => {
    localStorage.setItem(storageKey, "desk-stored");
    const { rerender } = render(
      view(allowAllAuth.visibility, initialUser, true),
    );
    expect(screen.getByLabelText("Pin")).toHaveTextContent("desk-stored");

    rerender(view(limitedAccountVisibility, initialUser, true));

    expect(screen.getByLabelText("Pin")).toBeEmptyDOMElement();
    expect(localStorage.getItem(storageKey)).toBe("desk-stored");
  });
});
