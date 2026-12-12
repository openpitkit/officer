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

import i18n from "@/i18n";
import { decimalParts } from "@/lib/numberStep";

// Locale-aware rendering helpers bound to the active UI language. Use these
// instead of raw `toLocale*` / `new Date()` so dates and counts follow the
// language the operator selected, and so the formatting locale changes live
// with the switcher.
//
// Render API decimals through `formatDecimal`: narrow no-break space digit
// groups, a `.` decimal point, and unchanged digits in every locale. Only a
// table passes `decimals`, the operator's choice of the digits it shows. Never
// pass these precision-preserving strings through `Number`.

/** The active UI locale code, e.g. "en". */
function activeLocale(): string {
  return i18n.language || "en";
}

/** Format an ISO 8601 timestamp as a locale date (no time component). */
export function formatDate(iso: string): string {
  return new Intl.DateTimeFormat(activeLocale(), {
    dateStyle: "medium",
  }).format(new Date(iso));
}

/** Format an ISO 8601 timestamp as a locale time, including the timezone.
 *  Rendered in the operator's local zone, labeled so the zone is explicit. */
export function formatTime(iso: string): string {
  // Explicit component fields (not `timeStyle`): `Intl.DateTimeFormat` throws
  // if a style shorthand is combined with `timeZoneName`.
  return new Intl.DateTimeFormat(activeLocale(), {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
    timeZoneName: "short",
  }).format(new Date(iso));
}

/** Format an ISO 8601 timestamp as a locale date and time, including the
 *  timezone. Rendered in the operator's local zone, labeled explicitly. */
export function formatDateTime(iso: string): string {
  // Explicit component fields (not `dateStyle`/`timeStyle`):
  // `Intl.DateTimeFormat` throws if a style shorthand is combined with
  // `timeZoneName`.
  return new Intl.DateTimeFormat(activeLocale(), {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
    timeZoneName: "short",
  }).format(new Date(iso));
}

/** Format a count or derived number in the active locale. Not for API
 *  decimals - see the module note. */
export function formatNumber(
  value: number,
  opts?: Intl.NumberFormatOptions,
): string {
  return new Intl.NumberFormat(activeLocale(), opts).format(value);
}

/** The most digits an API decimal carries after the point. */
export const MAX_DECIMAL_PLACES = 28;

/** Which digits of a decimal a table shows after the point: how many of them,
 *  or null for all, and whether zeros at their end are left out. */
export interface ShownDecimals {
  places: number | null;
  hideZeros: boolean;
}

/** Every digit as received. */
export const ALL_DECIMALS: ShownDecimals = { places: null, hideZeros: false };

const DECIMAL = /^([+-]?)([0-9]+)(?:\.([0-9]+))?$/;

/** Cut or pad a decimal to the digits a table shows. Nothing is rounded, and a
 *  sign stays with a value cut to zero. A value with nothing to cut or hide
 *  while every digit is shown, and a text that is not a plain decimal, come
 *  back as they are. */
export function shownDigits(
  value: string,
  { places, hideZeros }: ShownDecimals,
): string {
  // Officer stores a typed decimal as written, `10_000.5` and `.5` included;
  // a separator is one only behind a digit.
  const parts = decimalParts(value.replace(/([0-9])_+/g, "$1"));
  if (!parts) return value;

  const { sign, integer, fraction } = parts;
  const cut =
    places === null ? fraction : fraction.slice(0, places).padEnd(places, "0");
  const shown = hideZeros ? cut.replace(/0+$/, "") : cut;
  if (places === null && shown === fraction) return value;
  return `${sign}${integer || "0"}${shown && `.${shown}`}`;
}

/** Format a decimal for display: every fractional digit as received, or the
 *  ones a table shows when `decimals` is given. */
export function formatDecimal(
  value: string,
  options?: { signed?: boolean; decimals?: ShownDecimals },
): string {
  const match = DECIMAL.exec(
    options?.decimals ? shownDigits(value, options.decimals) : value,
  );
  if (!match) return value;

  const [, explicitSign, integer, fraction] = match;
  const grouped = integer.replace(/\B(?=(?:[0-9]{3})+$)/g, "\u202f");
  const sign =
    explicitSign || (options?.signed && /[1-9]/.test(value) ? "+" : "");
  return fraction === undefined
    ? sign + grouped
    : `${sign}${grouped}.${fraction}`;
}

/** Format a fixed duration (milliseconds) compactly, choosing the largest
 *  fitting unit: `-Ns`, `-Nm`, `-Nh`, `-Nd` (floored). Returns "" for a
 *  non-positive, NaN, or undefined input. Used to show the interval between the
 *  two most recent quote updates - a fixed value, not a growing age. */
export function formatCompactDuration(ms: number | undefined): string {
  if (ms === undefined || isNaN(ms) || ms <= 0) return "";
  const s = Math.floor(ms / 1000);
  if (s < 60) return `-${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `-${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return `-${h}h`;
  const d = Math.floor(h / 24);
  return `-${d}d`;
}
