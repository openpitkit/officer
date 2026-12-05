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

// Locale-aware rendering helpers bound to the active UI language. Use these
// instead of raw `toLocale*` / `new Date()` so dates and counts follow the
// language the operator selected, and so the formatting locale changes live
// with the switcher.
//
// Render API decimals through `formatDecimal`: narrow no-break space digit
// groups, a `.` decimal point, and unchanged digits in every locale. Never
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

/** Format a decimal for display without changing its fractional digits. */
export function formatDecimal(
  value: string,
  options?: { signed?: boolean },
): string {
  const match = /^([+-]?)([0-9]+)(?:\.([0-9]+))?$/.exec(value);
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
