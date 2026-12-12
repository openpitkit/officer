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

/** The assets a balance row needs a quote for: its own while the account owns
 *  or owes it, and the currencies of the proceeds while it owes it. An open
 *  sell order only moves a quantity from available to held. */
function quotedAssets(
  { asset, available, held, shortProceeds }: Balance,
  currency: string,
): string[] {
  const offset = subtractDecimalStrings("0", held);
  const side =
    offset === null ? null : compareDecimalStrings(available, offset);
  if (side === 0) return [];
  // A side that cannot be read proves no short.
  const proceeds = side === -1 ? shortProceeds.map((p) => p.currency) : [];
  return [asset, ...proceeds].filter((code) => code !== currency);
}

/** Whether the server named the missing quotes of the row itself. */
function isAnswered(row: Balance): boolean {
  return row.unrealizedPnlHaltReason === "missing_fx";
}

/** A check that an asset has no price against `currency` in either direction.
 *  The engine converts by the mark alone and inverts a pair by itself. It keeps
 *  only the last quote of a pair, so a source that sends no mark takes away the
 *  mark of another one. */
function withoutQuote(
  { instances }: MarketDataStatus,
  currency: string,
): (asset: string) => boolean {
  const quotes = instances.flatMap(({ instruments }) =>
    instruments.filter(({ quote }) => quote !== undefined),
  );
  const hasMark = (base: string, quote: string) => {
    const found = quotes.filter(
      (i) => i.baseAsset === base && i.quoteAsset === quote,
    );
    return found.length > 0 && found.every((i) => i.quote?.mark);
  };
  return (asset) => !hasMark(asset, currency) && !hasMark(currency, asset);
}

/** Names the assets and the currencies of short proceeds held now that have no
 *  quote to `currency`, on accounts in that currency. `account` or `groupCode`
 *  narrows the accounts; without either, all of them are checked. `describe`
 *  words the found pairs. */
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

  if (balances.error !== null) {
    return (
      <p role="status" className="text-xs text-[var(--danger)]">
        {t("dialog.heldQuotesNotChecked", { error: balances.error })}
      </p>
    );
  }
  if (balances.state !== "ready") {
    return null;
  }

  const { items, total } = balances.data;
  const unvalued = items.filter(
    (row) => row.accountCurrency === currency && row.unrealizedPnl === "",
  );
  const named = unvalued
    .filter(isAnswered)
    .flatMap((row) => row.unrealizedPnlMissingQuotes);
  const unanswered = unvalued
    .filter((row) => !isAnswered(row))
    .flatMap((row) => quotedAssets(row, currency));
  const found =
    marketData.state === "ready" && marketData.error === null
      ? unanswered.filter(withoutQuote(marketData.data, currency))
      : [];
  const pairs = [...new Set([...named, ...found])]
    .map((asset) => `${asset}/${currency}`)
    .sort();
  const error = unanswered.length > 0 ? marketData.error : null;
  const partly = items.length < total;
  if (pairs.length === 0 && error === null && !partly) {
    return null;
  }
  return (
    <div role="status" className="text-xs text-[var(--warn)]">
      {pairs.length > 0 && <p>{describe(pairs.join(", "))}</p>}
      {error !== null && (
        <p className="text-[var(--danger)]">
          {t("dialog.heldQuotesNotChecked", { error })}
        </p>
      )}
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
