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

import { createContext, useContext, useMemo, useSyncExternalStore } from "react";

import { accountScope } from "@/lib/accountScope";
import {
  readStoredPreference,
  writeStoredPreference,
} from "@/lib/browserStorage";

const STORAGE_KEY = "pit-officer-global-account-filter";

export const GlobalAccountFilterContext = createContext<{
  account: string;
  requireListedAccount: boolean;
  setAccount: (account: string) => void;
} | null>(null);

const listeners = new Set<() => void>();

let currentAccount = readStoredAccount();

function readStoredAccount(): string {
  return (readStoredPreference(STORAGE_KEY) ?? "").trim();
}

function notify(): void {
  for (const listener of listeners) {
    listener();
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function getSnapshot(): string {
  return currentAccount;
}

function getServerSnapshot(): string {
  return "";
}

export function setGlobalAccountFilter(account: string): void {
  const next = account.trim();
  if (next === currentAccount) {
    return;
  }
  currentAccount = next;
  writeStoredPreference(STORAGE_KEY, next);
  notify();
}

/**
 * The global account filter. While accounts are hidden it reports no filter
 * and keeps the stored one for when they are shown again.
 */
export function useGlobalAccountFilter() {
  const stored = useSyncExternalStore(
    subscribe,
    getSnapshot,
    getServerSnapshot,
  );
  const scoped = useContext(GlobalAccountFilterContext);
  const requireListedAccount = scoped?.requireListedAccount ?? false;
  const setAccount = scoped?.setAccount ?? setGlobalAccountFilter;
  const account = accountScope().showsAccounts ? (scoped?.account ?? stored) : "";

  return useMemo(
    () => ({
      account,
      enabled: account !== "",
      requireListedAccount,
      setAccount: (next: string) => setAccount(next.trim()),
      clear: () => setAccount(""),
    }),
    [account, setAccount, requireListedAccount],
  );
}
