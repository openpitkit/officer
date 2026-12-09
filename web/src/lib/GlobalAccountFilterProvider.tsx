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

import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

import { useAuth } from "@/framework/auth/auth-context";
import {
  readStoredPreference,
  writeStoredPreference,
} from "@/lib/browserStorage";

import { GlobalAccountFilterContext } from "./globalAccountFilter";

const STORAGE_KEY = "pit-officer-global-account-filter";

/** Owns the global pin and restarts its subtree when the auth scope changes. */
export function GlobalAccountFilterProvider({
  children,
  persist = false,
}: {
  children: ReactNode;
  /**
   * Restore and save the pin using the standalone panel's storage key.
   * Limited scopes never persist: a saved code cannot be checked against
   * their server-scoped account list.
   */
  persist?: boolean;
}) {
  const { user, hasPermission, can, visibility } = useAuth();
  const persistPin = persist && visibility.all;
  const visibilityKey = JSON.stringify([
    visibility.all,
    [...visibility.accounts].sort(),
    [...visibility.accountGroups].sort(),
  ]);
  const [selection, setSelection] = useState(() => ({
    user,
    hasPermission,
    can,
    visibilityKey,
    generation: 0,
    account: persistPin ? (readStoredPreference(STORAGE_KEY) ?? "").trim() : "",
  }));
  const { account, generation } = selection;
  if (
    selection.user !== user ||
    selection.hasPermission !== hasPermission ||
    selection.can !== can ||
    selection.visibilityKey !== visibilityKey
  ) {
    setSelection({
      user,
      hasPermission,
      can,
      visibilityKey,
      generation: generation + 1,
      account: "",
    });
  }
  const setAccount = useCallback((next: string) => {
    setSelection((current) =>
      current.account === next ? current : { ...current, account: next },
    );
  }, []);
  useEffect(() => {
    if (persistPin) {
      writeStoredPreference(STORAGE_KEY, account);
    }
  }, [account, persistPin]);

  const requireListedAccount = !visibility.all;
  const value = useMemo(
    () => ({ account, setAccount, requireListedAccount }),
    [account, setAccount, requireListedAccount],
  );
  return (
    <GlobalAccountFilterContext.Provider key={generation} value={value}>
      {children}
    </GlobalAccountFilterContext.Provider>
  );
}
