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

import { createContext, useContext, useMemo } from "react";
import { useTranslation } from "react-i18next";

import { accountScope } from "@/lib/accountScope";

export const GlobalAccountFilterContext = createContext<{
  account: string;
  requireListedAccount: boolean;
  setAccount: (account: string) => void;
} | null>(null);

function useScopedGlobalAccountFilter() {
  const scoped = useContext(GlobalAccountFilterContext);
  if (!scoped) {
    throw new Error(
      "useGlobalAccountFilter must be used within a GlobalAccountFilterProvider",
    );
  }
  const account = accountScope().showsAccounts ? scoped.account : "";
  return { ...scoped, account };
}

/**
 * The provider's global account filter. While accounts are hidden it reports
 * no filter and keeps the selection for when they are shown again.
 */
export function useGlobalAccountFilter() {
  const { account, requireListedAccount, setAccount } =
    useScopedGlobalAccountFilter();
  return useMemo(
    () => ({
      account,
      enabled: account !== "",
      requireListedAccount,
      clear: () => setAccount(""),
    }),
    [account, setAccount, requireListedAccount],
  );
}

function canPinAccount(
  account: string,
  filter: { account: string; requireListedAccount: boolean },
  suggestions: readonly string[],
): boolean {
  return (
    account !== "" &&
    (!filter.requireListedAccount ||
      account === filter.account ||
      suggestions.includes(account))
  );
}

/** Build the account field's pin toggle, enforcing the current scope. */
export function useGlobalAccountToggle(
  draft: string,
  suggestions: readonly string[],
  onPin?: (account: string) => void,
) {
  const { t } = useTranslation();
  const filter = useScopedGlobalAccountFilter();
  const account = draft.trim();
  const active = account !== "" && account === filter.account;
  const canPin = canPinAccount(account, filter, suggestions);

  return {
    active,
    disabled: !canPin,
    activeLabel: t("filters.globalAccount.active"),
    inactiveLabel: t("filters.globalAccount.inactive"),
    disabledLabel: t("filters.globalAccount.disabled"),
    onToggle: () => {
      if (!canPin) {
        return;
      }
      if (active) {
        filter.setAccount("");
        return;
      }
      filter.setAccount(account);
      onPin?.(account);
    },
  };
}
