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

// Smart stepping for decimal text fields: the nudge size scales with the
// value's magnitude, so prices/amounts feel fine-grained when small and coarse
// when large - fractions, then units, then fives, then larger round increments.

interface DecimalValue {
  scale: number;
  units: bigint;
}

const DECIMAL_PATTERN = /^([+-]?)(?:(\d+)(?:\.(\d*))?|\.(\d+))$/;

/** Whether an unsigned integer edit contains only ASCII digits or is empty. */
export function isUnsignedIntegerEdit(value: string): boolean {
  return /^[0-9]*$/.test(value);
}

/** Whether an optional decimal field is empty or holds a plain decimal. */
export function isDecimalString(value: string): boolean {
  return value === "" || isUnpaddedDecimalString(value);
}

/** Whether a required decimal field is syntactically valid and non-negative. */
export function isNonNegativeDecimalString(value: string): boolean {
  const decimal = isUnpaddedDecimalString(value) ? parseDecimal(value) : null;
  return decimal !== null && decimal.units >= 0n;
}

/** Whether a required decimal field is syntactically valid and strictly positive. */
export function isPositiveDecimalString(value: string): boolean {
  const decimal = parseDecimal(value);
  return decimal !== null && decimal.units > 0n;
}

/** Whether a required field holds a plain decimal with no surrounding
 *  whitespace, so the value can travel verbatim. The caller owns the sign and
 *  range rules. */
export function isUnpaddedDecimalString(value: string): boolean {
  return DECIMAL_PATTERN.test(value);
}

/** Whether an optional decimal field is empty or strictly positive. */
export function isOptionalPositiveDecimalString(value: string): boolean {
  return value.trim() === "" || isPositiveDecimalString(value);
}

/** Why a number field refuses a text, as a key of `common:filters`. */
export type NumberTextRefusal =
  "invalidNumber" | "invalidWholeNumber" | "signNotAllowed";

/** The refusal of a number field's text, or null for a text it accepts. Only
 *  an empty text is an empty value. An unsigned field refuses a minus and
 *  leaves a plus, which changes no number, to its parent. */
export function numberTextRefusal(
  value: string,
  { integerOnly, signed }: { integerOnly: boolean; signed: boolean },
): NumberTextRefusal | null {
  if (integerOnly) {
    return isUnsignedIntegerEdit(value) ? null : "invalidWholeNumber";
  }
  if (!isDecimalString(value)) {
    return "invalidNumber";
  }
  return !signed && value.startsWith("-") ? "signNotAllowed" : null;
}

/** Drop the group separators of a number printed by `formatDecimal`. Any other
 *  text is returned as it is. */
export function ungroupDecimalString(value: string): string {
  if (!/^[+-]?\d{1,3}(?:\u202f\d{3})+(?:\.\d+)?$/.test(value)) {
    return value;
  }
  return value.replace(/\u202f/g, "");
}

/** The sign and the digits on both sides of the point of a plain decimal, or
 *  null for any other text. */
export function decimalParts(
  value: string,
): { sign: string; integer: string; fraction: string } | null {
  const match = DECIMAL_PATTERN.exec(value);
  if (match === null) {
    return null;
  }
  const [, sign, integer = "", fraction = "", leadingFraction = ""] = match;
  return { sign, integer, fraction: fraction || leadingFraction };
}

function parseDecimal(value: string): DecimalValue | null {
  const parts = decimalParts(value.trim());
  if (parts === null) {
    return null;
  }

  const { sign, integer, fraction } = parts;
  const digits = `${integer || "0"}${fraction}`.replace(/^0+(?=\d)/, "");
  const magnitude = BigInt(digits === "" ? "0" : digits);
  return {
    scale: fraction.length,
    units: sign === "-" && magnitude !== 0n ? -magnitude : magnitude,
  };
}

function decimalLiteral(value: string): DecimalValue {
  const decimal = parseDecimal(value);
  if (decimal === null) {
    throw new Error(`invalid decimal literal: ${value}`);
  }
  return decimal;
}

function scaleMultiplier(scale: number): bigint {
  return 10n ** BigInt(scale);
}

function unitsAtScale(value: DecimalValue, scale: number): bigint {
  return value.units * scaleMultiplier(scale - value.scale);
}

function compareDecimals(a: DecimalValue, b: DecimalValue): number {
  const scale = Math.max(a.scale, b.scale);
  const left = unitsAtScale(a, scale);
  const right = unitsAtScale(b, scale);
  if (left < right) return -1;
  if (left > right) return 1;
  return 0;
}

export function compareDecimalStrings(a: string, b: string): number | null {
  const left = parseDecimal(a);
  const right = parseDecimal(b);
  if (left === null || right === null) {
    return null;
  }
  return compareDecimals(left, right);
}

/** Whether every visible field in a decimal range control is valid. */
export function isDecimalRangeValid(
  operator: string,
  min: string,
  max: string,
): boolean {
  if (!isDecimalString(min)) {
    return false;
  }
  if (operator !== "between") {
    return true;
  }
  if (!isDecimalString(max)) {
    return false;
  }
  const minEmpty = min === "";
  const maxEmpty = max === "";
  if (minEmpty || maxEmpty) {
    return minEmpty && maxEmpty;
  }
  return compareDecimalStrings(min, max) !== 1;
}

/** Whether every visible field in a non-negative integer range is valid. */
export function isNonNegativeIntegerRangeValid(
  operator: string,
  min: string,
  max: string,
): boolean {
  if (!isUnsignedIntegerEdit(min)) {
    return false;
  }
  if (operator !== "between") {
    return true;
  }
  if (!isUnsignedIntegerEdit(max)) {
    return false;
  }
  const minEmpty = min === "";
  const maxEmpty = max === "";
  if (minEmpty || maxEmpty) {
    return minEmpty && maxEmpty;
  }
  return BigInt(min) <= BigInt(max);
}

function absDecimal(value: DecimalValue): DecimalValue {
  return {
    scale: value.scale,
    units: value.units < 0n ? -value.units : value.units,
  };
}

function addDecimals(a: DecimalValue, b: DecimalValue): DecimalValue {
  const scale = Math.max(a.scale, b.scale);
  return {
    scale,
    units: unitsAtScale(a, scale) + unitsAtScale(b, scale),
  };
}

function negateDecimal(value: DecimalValue): DecimalValue {
  return {
    scale: value.scale,
    units: -value.units,
  };
}

function formatDecimal(value: DecimalValue): string {
  const negative = value.units < 0n;
  const magnitude = negative ? -value.units : value.units;
  if (value.scale === 0) {
    return `${negative ? "-" : ""}${magnitude.toString()}`;
  }

  const padded = magnitude.toString().padStart(value.scale + 1, "0");
  const intPart = padded.slice(0, -value.scale);
  const fracPart = padded.slice(-value.scale).replace(/0+$/, "");
  const formatted = fracPart === "" ? intPart : `${intPart}.${fracPart}`;
  return `${negative ? "-" : ""}${formatted}`;
}

export function subtractDecimalStrings(a: string, b: string): string | null {
  const left = parseDecimal(a);
  const right = parseDecimal(b);
  if (left === null || right === null) {
    return null;
  }
  const result = addDecimals(left, negateDecimal(right));
  return formatDecimal(result);
}

const STEP_BANDS = [
  { threshold: decimalLiteral("1"), step: "0.1" },
  { threshold: decimalLiteral("10"), step: "1" },
  { threshold: decimalLiteral("100"), step: "5" },
  { threshold: decimalLiteral("1000"), step: "10" },
  { threshold: decimalLiteral("10000"), step: "50" },
  { threshold: decimalLiteral("100000"), step: "100" },
  { threshold: decimalLiteral("1000000"), step: "500" },
] as const;

/**
 * Pick the nudge step for a decimal string, scaled to its magnitude. The step
 * is recomputed from the current value on every nudge, so crossing a band
 * changes the granularity automatically.
 */
export function smartStep(value: string): string {
  const current = parseDecimal(value.trim() === "" ? "0" : value);
  if (current === null) {
    return "0.1";
  }

  const magnitude = absDecimal(current);
  for (const band of STEP_BANDS) {
    if (compareDecimals(magnitude, band.threshold) < 0) {
      return band.step;
    }
  }
  return "1000";
}

export interface StepOptions {
  /** Restrict values and step sizes to unsigned whole numbers. */
  integerOnly?: boolean;
  /** Lower clamp; defaults to 0. Use null for signed values. */
  min?: string | null;
}

/**
 * Nudge a decimal string by one smart step in `direction`. Empty input is
 * treated as 0; the result is clamped to `min` (default 0, null disables the
 * clamp) and returned as a trimmed decimal string. Unparsable input is returned
 * unchanged.
 */
export function stepValue(
  value: string,
  direction: 1 | -1,
  options: StepOptions = {},
): string {
  const trimmed = value.trim();
  if (
    options.integerOnly &&
    (!/^\d*$/.test(value) ||
      (options.min !== null && !/^\d+$/.test(options.min ?? "0")))
  ) {
    return value;
  }
  const current = parseDecimal(trimmed === "" ? "0" : trimmed);
  const min =
    options.min === null && !options.integerOnly
      ? null
      : parseDecimal(options.min ?? "0");
  if (current === null || (options.min !== null && min === null)) {
    return value;
  }

  const smart = decimalLiteral(smartStep(trimmed));
  const step =
    options.integerOnly && compareDecimals(smart, decimalLiteral("1")) < 0
      ? decimalLiteral("1")
      : smart;
  const next = addDecimals(
    current,
    direction === 1 ? step : negateDecimal(step),
  );
  return min !== null && compareDecimals(next, min) < 0
    ? formatDecimal(min)
    : formatDecimal(next);
}
