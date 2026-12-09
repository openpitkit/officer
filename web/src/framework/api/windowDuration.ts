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

export type DurationUnit = "ms" | "s" | "m" | "h";

export interface DurationParts {
  amount: string; // numeric string as typed
  unit: DurationUnit;
}

/** Parse a Go-duration string (e.g. "500ms", "12s", "2m", "1h") into parts.
 *  Returns null when the string is not a recognised single-unit duration. */
export function parseDuration(s: string): DurationParts | null {
  const trimmed = s.trim();
  const m = /^(\d+(?:\.\d+)?)(ms|s|m|h)$/.exec(trimmed);
  if (!m) {
    return null;
  }
  return { amount: m[1], unit: m[2] as DurationUnit };
}

/** Milliseconds per unit for both window editors. */
export const milliseconds = {
  ms: 1,
  s: 1000,
  m: 60_000,
  h: 3_600_000,
} as const;

/** Use the largest single unit that represents the whole window exactly. */
export function windowMsToDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) {
    return "";
  }
  for (const unit of ["h", "m", "s"] as const) {
    if (ms % milliseconds[unit] === 0) {
      return `${ms / milliseconds[unit]}${unit}`;
    }
  }
  return `${ms}ms`;
}

/** Reject fractions of a millisecond and values outside time.Duration. */
export function durationToWindowMs(value: string): number | null {
  const parts = parseDuration(value);
  if (!parts) return null;
  const [whole, fraction = ""] = parts.amount.split(".");
  const scale = 10n ** BigInt(fraction.length);
  const scaled = BigInt(whole + fraction) * BigInt(milliseconds[parts.unit]);
  if (scaled % scale !== 0n) return null;
  const ms = scaled / scale;
  return ms > 0n && ms <= 9223372036854n ? Number(ms) : null;
}
