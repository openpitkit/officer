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
import { formatDateTime, formatDecimal, formatTime } from "@/i18n/format";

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
});

it.each([
  ["2026-06-24T15:04:05Z", "15:04:05"],
  ["2026-06-24T00:00:00Z", "00:00:00"],
])("renders %s with a 24-hour clock and seconds", (iso, time) => {
  expect(formatDateTime(iso)).toBe(`Jun 24, 2026, ${time} UTC`);
  expect(formatTime(iso)).toBe(`${time} UTC`);
});
