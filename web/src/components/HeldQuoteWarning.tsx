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

import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { Balance, MarketDataStatus } from "@/api/types";
import { useBalancesPage } from "@/api/useBalances";
import { useMarketData } from "@/api/useMarketData";
import {
  compareDecimalStrings,
  subtractDecimalStrings,
} from "@/lib/numberStep";

/** Page size of the checked balances: the most the server returns at once. */
const CHECKED_BALANCES = 1000;

/** Whether the account owns or owes the asset. An open sell order only moves a
 *  quantity from available to held. */
function hasPosition({ available, held }: Balance): boolean {
  const offset = subtractDecimalStrings("0", held);
  return offset === null || compareDecimalStrings(available, offset) !== 0;
}

/** Pairs "asset/currency" that convert a held asset into the account currency
 *  and have no price in either direction, sorted without repeats. The engine
 *  converts by the mark alone and inverts a pair by itself. It keeps only the
 *  last quote of a pair, so a source that sends no mark takes away the mark of
 *  another one. */
function heldPairsWithoutQuote(
  balances: Balance[],
  currency: string,
  { instances }: MarketDataStatus,
): string[] {
  const quotes = instances.flatMap(({ instruments }) =>
    instruments.filter(({ quote }) => quote !== undefined),
  );
  const hasMark = (base: string, quote: string) => {
    const found = quotes.filter(
      (i) => i.baseAsset === base && i.quoteAsset === quote,
    );
    return found.length > 0 && found.every((i) => i.quote?.mark);
  };
  const withoutQuote = (row: Balance) => {
    // The engine's own answer, given for a balance with an average price.
    if (row.unrealizedPnl !== "") return false;
    if (row.unrealizedPnlHaltReason === "missing_fx") return true;
    return !hasMark(row.asset, currency) && !hasMark(currency, row.asset);
  };
  const pairs = balances
    .filter(
      (row) =>
        row.accountCurrency === currency &&
        row.asset !== currency &&
        hasPosition(row) &&
        withoutQuote(row),
    )
    .map((row) => `${row.asset}/${currency}`);
  return [...new Set(pairs)].sort();
}

/** Names the assets held now that have no quote to `currency`, on accounts in
 *  that currency. `account` or `groupCode` narrows the accounts; without
 *  either, all of them are checked. `describe` words the found pairs. */
export function HeldQuoteWarning({
  currency,
  account,
  groupCode,
  describe,
}: {
  currency: string;
  account?: string;
  groupCode?: string;
  describe: (pairs: string) => string;
}) {
  const { t } = useTranslation("policies");
  const filters = useMemo(
    () => ({ account, groupCode, limit: CHECKED_BALANCES }),
    [account, groupCode],
  );
  const { load: balances } = useBalancesPage(filters);
  const { load: marketData } = useMarketData();

  const error = balances.error ?? marketData.error;
  if (error !== null) {
    return (
      <p role="status" className="text-xs text-[var(--danger)]">
        {t("dialog.heldQuotesNotChecked", { error })}
      </p>
    );
  }
  if (balances.state !== "ready" || marketData.state !== "ready") {
    return null;
  }

  const { items, total } = balances.data;
  const pairs = heldPairsWithoutQuote(items, currency, marketData.data);
  const partly = items.length < total;
  if (pairs.length === 0 && !partly) {
    return null;
  }
  return (
    <div role="status" className="text-xs text-[var(--warn)]">
      {pairs.length > 0 && <p>{describe(pairs.join(", "))}</p>}
      {partly && (
        <p>
          {t("dialog.heldQuotesPartlyChecked", {
            checked: items.length,
            total,
          })}
        </p>
      )}
    </div>
  );
}
