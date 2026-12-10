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

import { describe, expect, it } from "vitest";
import { passwordIssues } from "./password";

describe("new password constraints", () => {
  it.each([
    ["a".repeat(10) + "1", "min_length"],
    ["a".repeat(256) + "1", "max_length"],
    [" ab12345678cd", "whitespace"],
    ["ab12345 cd67890", "whitespace"],
    ["ab12345678cd\u2003", "whitespace"],
    ["aaaaaaaaaaaa", "sequence"],
    ["abcdefghijkl", "sequence"],
    ["123456789012", "sequence"],
    ["987654321098", "sequence"],
    ["776655443322", "letter"],
    ["CorrectHorseBattery", "digit"],
    ["Door7-ANNETTE", "identity"],
    ["Door7-name@EXAMPLE.org", "identity"],
  ])("rejects %s with %s", (value, issue) => {
    expect(passwordIssues(value, ["Annette", "name@example.org"])[0]).toBe(
      issue,
    );
  });
  it.each(["a".repeat(11) + "1", "a".repeat(255) + "1", "Πρόσβαση-Γη٣"])(
    "accepts %s",
    (value) => {
      expect(passwordIssues(value)).toEqual([]);
    },
  );
});
