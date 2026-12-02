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

import { createContext } from "react";

// ruleid: panel-open-auth-composition
import { allowAllAuth as openAuth } from "@/framework";
// ruleid: panel-open-reference-composition
import { openReferencePageFeatures as openRules } from "@/framework";
// ok: panel-open-auth-composition, panel-open-reference-composition
import { AuthProvider, ReferencePageContext as ReferenceProvider } from "@/framework";

// ruleid: panel-auth-context-null-default
export const AuthContext = createContext<AuthValue | null>(openAuth);
// ruleid: panel-auth-context-null-default
export const GlobalAccountFilterContext = createContext({ account: "" });
// ruleid: panel-auth-context-null-default
export const ReferencePageContext = createContext(openRules);

function requiredProviders() {
  // ok: panel-auth-context-null-default
  const AuthContext = createContext<AuthValue | null>(null);
  // ok: panel-auth-context-null-default
  const GlobalAccountFilterContext = createContext<{ account: string } | null>(null);
  // ok: panel-auth-context-null-default
  const ReferencePageContext = createContext(null);
  return { AuthContext, GlobalAccountFilterContext, ReferencePageContext };
}

// ok: panel-auth-context-null-default
const UnrelatedContext = createContext("loading");

function accountVisibility(
  auth: HostAuth,
  accounts: string[],
  accountGroups: string[],
) {
  // ruleid: panel-unrestricted-visibility-literal
  const visibility = auth.visibility ?? {
    all: true,
    accounts: [],
    accountGroups: [],
  };
  // ruleid: panel-unrestricted-visibility-literal
  const reordered = {
    accountGroups: ["east"],
    description: "all",
    accounts: ["cash"],
    all: true,
  };
  // ruleid: panel-unrestricted-visibility-literal
  const shorthand = { accountGroups, all: true, accounts };
  // ruleid: panel-unrestricted-visibility-literal
  const quoted = { "all": true, "accounts": [], "accountGroups": [] };
  // ok: panel-unrestricted-visibility-literal
  const scoped = { all: false, accounts: [], accountGroups: [] };
  // ok: panel-unrestricted-visibility-literal
  const other = { all: true, accounts: [], groups: [] };
  const allow = true;
  // ok: panel-unrestricted-visibility-literal
  const computed = { all: allow, accounts, accountGroups };
  return { visibility, reordered, shorthand, quoted, scoped, other, computed };
}
