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

import i18n from "@/i18n";
import { LOCALE_CODES } from "@/i18n/locales";
import { groups, operatorOnly } from "@/lib/mcpCommands.json";

// register_test.go holds the groups to the commands the server registers, and
// internal/integration/mcp_tighten_only_test.go holds operatorOnly to the
// commands it always refuses an agent.
const COMMANDS = Object.values(groups).flat();

function isText(value: unknown): boolean {
  return typeof value === "string" && value.trim() !== "";
}

it("marks only grouped commands operator only", () => {
  const ungrouped = operatorOnly.filter((name) => !COMMANDS.includes(name));

  expect(ungrouped).toEqual([]);
});

describe.each(LOCALE_CODES)("the %s MCP command catalog", (locale) => {
  const catalog = i18n.getResource(locale, "mcp", "command") as Record<
    string,
    { title?: unknown; description?: unknown }
  >;

  it("names and describes every grouped command", () => {
    const incomplete = COMMANDS.filter(
      (name) =>
        !isText(catalog[name]?.title) || !isText(catalog[name]?.description),
    );

    expect(incomplete).toEqual([]);
  });

  it("holds no command outside the groups", () => {
    const ungrouped = Object.keys(catalog).filter(
      (name) => !COMMANDS.includes(name),
    );

    expect(ungrouped).toEqual([]);
  });

  it("labels every group", () => {
    const unlabelled = Object.keys(groups).filter(
      (id) => !isText(i18n.getResource(locale, "mcp", `group.${id}`)),
    );

    expect(unlabelled).toEqual([]);
  });
});
