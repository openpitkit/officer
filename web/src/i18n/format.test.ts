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

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import {
  formatDateTime,
  formatDecimal,
  formatTime,
  shownDigits,
} from "@/i18n/format";

beforeEach(async () => {
  vi.stubEnv("TZ", "UTC");
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.unstubAllEnvs();
  await i18n.changeLanguage("en");
});

describe("formatDecimal", () => {
  it("uses the same grouping and decimal point in every locale", async () => {
    for (const locale of ["en", "ru", "es", "pt-BR"]) {
      await i18n.changeLanguage(locale);
      expect(formatDecimal("1234.06700")).toBe("1\u202f234.06700");
    }
  });

  it("keeps all digits beyond the safe integer range", () => {
    expect(formatDecimal("9007199254740993.00001000")).toBe(
      "9\u202f007\u202f199\u202f254\u202f740\u202f993.00001000",
    );
  });

  it("preserves leading zeros in the integer part", () => {
    expect(formatDecimal("0001")).toBe("0\u202f001");
  });

  it.each([
    ["-0.50", "-0.50"],
    ["1234.00", "+1\u202f234.00"],
    ["+1234.00", "+1\u202f234.00"],
    ["0.0001", "+0.0001"],
    ["0", "0"],
    ["0.00", "0.00"],
    ["-0.00", "-0.00"],
  ])("formats signed %s as %s", (value, expected) => {
    expect(formatDecimal(value, { signed: true })).toBe(expected);
  });

  it.each(["1e3", "1.", "1234\n"])("leaves %j unchanged", (value) => {
    expect(formatDecimal(value, { signed: true })).toBe(value);
  });

  it("groups the digits a table shows", () => {
    expect(
      formatDecimal("1234567.98765", {
        decimals: { places: 2, hideZeros: false },
      }),
    ).toBe("1\u202f234\u202f567.98");
  });

  it("signs a value by all its digits, not by the shown ones", () => {
    const decimals = { places: 2, hideZeros: true };
    expect(formatDecimal("0.001", { signed: true, decimals })).toBe("+0");
    expect(formatDecimal("-0.001", { signed: true, decimals })).toBe("-0");
    expect(formatDecimal("0.000", { signed: true, decimals })).toBe("0");
  });
});

describe("shownDigits", () => {
  it.each([
    // The digits are cut, never rounded.
    ["1.23456", 4, "1.2345", "1.2345"],
    ["1.99999", 2, "1.99", "1.99"],
    ["-1.99999", 2, "-1.99", "-1.99"],
    ["1.99999", 0, "1", "1"],
    // Missing digits are zeros.
    ["1.5", 4, "1.5000", "1.5"],
    ["15", 4, "15.0000", "15"],
    ["+7", 1, "+7.0", "+7"],
    // The cut comes first, then the zeros go.
    ["1.50001", 4, "1.5000", "1.5"],
    ["0.00001", 4, "0.0000", "0"],
    ["100", 0, "100", "100"],
    // All digits.
    ["1.50000000", null, "1.50000000", "1.5"],
    ["2.000", null, "2.000", "2"],
    ["100", null, "100", "100"],
    // More digits than a float keeps.
    [
      "9007199254740993.0000000000000000000000000019",
      27,
      "9007199254740993.000000000000000000000000001",
      "9007199254740993.000000000000000000000000001",
    ],
    // Typed without digits on one side of the point.
    [".5", null, ".5", ".5"],
    [".50", null, ".50", "0.5"],
    [".5", 4, "0.5000", "0.5"],
    [".5", 0, "0", "0"],
    ["-.25", 1, "-0.2", "-0.2"],
    ["5.", null, "5.", "5."],
    ["5.", 0, "5", "5"],
    ["5.", 2, "5.00", "5"],
    // Typed with separated digits.
    ["10_000.5", null, "10_000.5", "10_000.5"],
    ["10_000.1_29", 2, "10000.12", "10000.12"],
    // Not a plain decimal.
    ["a_1", 2, "a_1", "a_1"],
    ["1._2", 2, "1._2", "1._2"],
    ["_1.2", 2, "_1.2", "_1.2"],
    [".", 2, ".", "."],
    ["-", 2, "-", "-"],
    ["", 2, "", ""],
    ["1e3", 2, "1e3", "1e3"],
    ["unknown", 2, "unknown", "unknown"],
  ])(
    "shows %j with %j digits as %j, and as %j without closing zeros",
    (value, places, withZeros, withoutZeros) => {
      expect(shownDigits(value, { places, hideZeros: false })).toBe(withZeros);
      expect(shownDigits(value, { places, hideZeros: true })).toBe(
        withoutZeros,
      );
    },
  );
});

it.each([
  ["2026-06-24T15:04:05Z", "15:04:05"],
  ["2026-06-24T00:00:00Z", "00:00:00"],
])("renders %s with a 24-hour clock and seconds", (iso, time) => {
  expect(formatDateTime(iso)).toBe(`Jun 24, 2026, ${time} UTC`);
  expect(formatTime(iso)).toBe(`${time} UTC`);
});
