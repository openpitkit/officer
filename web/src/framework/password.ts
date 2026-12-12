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

export const PASSWORD_MIN_LENGTH = 12;
export const PASSWORD_MAX_LENGTH = 256;

export function passwordHasWhitespace(value: string): boolean {
  return /\p{White_Space}/u.test(value);
}

function passwordLength(password: string): number {
  return Array.from(password).length;
}

// Match Go's simple lowercase without expansions or contextual final sigma.
function simpleLower(value: string): string {
  return Array.from(value, (char) => Array.from(char.toLowerCase())[0]).join(
    "",
  );
}

function adjacent(a: string, b: string): boolean {
  return (
    b.codePointAt(0) === (a.codePointAt(0) ?? 0) + 1 ||
    ((a === "9" || a === "z") && (b === "0" || b === "a"))
  );
}

export type PasswordIssue =
  | "min_length"
  | "max_length"
  | "whitespace"
  | "letter"
  | "digit"
  | "sequence"
  | "identity";

/** The standalone panel has no login or email. Named hosts pass both here. */
export function passwordIssues(
  value: string,
  identities: readonly string[] = [],
): PasswordIssue[] {
  const length = passwordLength(value);
  if (length < PASSWORD_MIN_LENGTH) return ["min_length"];
  if (length > PASSWORD_MAX_LENGTH) return ["max_length"];
  const issues: PasswordIssue[] = [];
  if (passwordHasWhitespace(value)) issues.push("whitespace");
  const lower = simpleLower(value);
  const chars = Array.from(lower);
  if (
    chars.every((c) => c === chars[0]) ||
    chars.every((c, i) => i === 0 || adjacent(chars[i - 1], c)) ||
    chars.every((c, i) => i === 0 || adjacent(c, chars[i - 1]))
  )
    issues.push("sequence");
  if (!/\p{Letter}/u.test(value)) issues.push("letter");
  if (!/\p{Decimal_Number}/u.test(value)) issues.push("digit");
  if (identities.some((id) => id !== "" && lower.includes(simpleLower(id))))
    issues.push("identity");
  return issues;
}
