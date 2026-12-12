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

import { describe, expect, it, vi } from "vitest";

import type { McpCommand } from "@/api/types";
import i18n, { registerLocaleResources } from "@/i18n";
import { LOCALE_CODES } from "@/i18n/locales";
import {
  agentTrading,
  groupMcpCommands,
  isOperatorOnly,
  mcpCommandText,
  mcpCommandTone,
} from "@/lib/mcpCommands";
import { groups, operatorOnly } from "@/lib/mcpCommands.json";

// register_test.go holds the groups to the commands the server registers, and
// internal/integration/mcp_tighten_only_test.go holds operatorOnly to the
// commands it always refuses an agent.
const COMMANDS = Object.values(groups).flat();

function isText(value: unknown): boolean {
  return typeof value === "string" && value.trim() !== "";
}

function command(name: string, fields: Partial<McpCommand> = {}): McpCommand {
  return {
    name,
    title: `${name} from the host`,
    agentDescription: `${name} described by the host`,
    mutating: false,
    protective: false,
    implemented: true,
    enabled: true,
    ...fields,
  };
}

const names = (commands: McpCommand[]) =>
  groupMcpCommands(commands).map(({ id, commands: inGroup }) => [
    id,
    inGroup.map((cmd) => cmd.name),
  ]);

describe("groupMcpCommands", () => {
  it("keeps the panel's order whatever the list's and leaves out empty groups", () => {
    expect(
      names([
        command("send_live_order"),
        command("list_orders"),
        command("list_accounts"),
      ]),
    ).toEqual([
      ["accounts", ["list_accounts"]],
      ["orders", ["list_orders", "send_live_order"]],
    ]);
  });

  it("puts every command of ours into its own group and none into the last one", () => {
    expect(names(COMMANDS.map((name) => command(name)))).toEqual(
      Object.entries(groups),
    );
  });

  it("puts a command the panel does not know last, with the host's words", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const registered = {
      title: "Сводка по столу",
      description: "Показывает позиции стола.",
    };
    await i18n.changeLanguage("ru");
    registerLocaleResources("ru", "mcp", {
      command: {
        desk_report: registered,
        desk_quote: { title: "Котировка стола" },
      },
    });
    try {
      const hosted = command("desk_flatten");
      expect(names([hosted, command("health")])).toEqual([
        ["service", ["health"]],
        ["other", ["desk_flatten"]],
      ]);
      expect(mcpCommandText(i18n.t, command("desk_report"))).toEqual(
        registered,
      );
      expect(mcpCommandText(i18n.t, command("health")).title).toBe(
        "Работает ли Officer",
      );
      expect(warn).not.toHaveBeenCalled();

      const sent = {
        title: "desk_flatten from the host",
        description: "desk_flatten described by the host",
      };
      expect(mcpCommandText(i18n.t, hosted)).toEqual(sent);
      expect(mcpCommandText(i18n.t, hosted)).toEqual(sent);
      expect(mcpCommandText(i18n.t, command("desk_quote"))).toEqual({
        title: "Котировка стола",
        description: "desk_quote described by the host",
      });
      expect(warn.mock.calls).toEqual([
        [
          'No catalog text for MCP command "desk_flatten" (mcp:command.desk_flatten.title, mcp:command.desk_flatten.description); using what the host sent.',
        ],
        [
          'No catalog text for MCP command "desk_quote" (mcp:command.desk_quote.description); using what the host sent.',
        ],
      ]);
    } finally {
      warn.mockRestore();
      // Registering wrote into the catalog that the tests below check.
      const catalog = i18n.getResource("ru", "mcp", "command");
      delete catalog.desk_report;
      delete catalog.desk_quote;
      await i18n.changeLanguage("en");
    }
  });
});

it("reddens a dangerous command and mutes an operator-only one", () => {
  const dangerous = { mutating: true, protective: true };

  expect(isOperatorOnly(command("create_account"))).toBe(true);
  expect(isOperatorOnly(command("cancel"))).toBe(false);
  expect(mcpCommandTone(command("cancel", dangerous))).toContain("--danger");
  expect(mcpCommandTone(command("create_account", dangerous))).toBe(
    "font-medium text-muted-lt",
  );
  expect(mcpCommandTone(command("list_orders"))).toBe("font-medium text-text");
});

describe.each([
  { kind: "paper", own: "send_paper_order", other: "send_live_order" },
  { kind: "real", own: "send_live_order", other: "send_paper_order" },
] as const)("agentTrading of the $kind kind", ({ kind, own, other }) => {
  const hosted = command("desk_flatten", { mutating: true });

  it.each([
    { says: "allowed", enabled: [command(own)] },
    { says: "allowed", enabled: [command(own), hosted] },
    {
      says: "off",
      enabled: [command(other, { mutating: true }), command("desk_report")],
    },
    { says: "unknown", enabled: [command(other), hosted] },
  ])("says $says for $enabled.length commands", ({ says, enabled }) => {
    expect(agentTrading(kind, enabled)).toBe(says);
  });
});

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
    const unlabelled = [...Object.keys(groups), "other"].filter(
      (id) => !isText(i18n.getResource(locale, "mcp", `group.${id}`)),
    );

    expect(unlabelled).toEqual([]);
  });
});
