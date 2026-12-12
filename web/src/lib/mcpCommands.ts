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

import i18n, { type TFunction } from "i18next";

import type { McpCommand } from "@/api/types";
import { warnMissingOnce } from "@/i18n/codeLabel";
import { groups, operatorOnly } from "@/lib/mcpCommands.json";

/** The group of the commands the panel does not know. */
const OTHER_GROUP = "other";

/** The one command through which an agent sends an order to a venue account of
 *  each kind. */
const ORDER_COMMANDS = {
  paper: "send_paper_order",
  real: "send_live_order",
} as const;

const KNOWN = new Set(Object.values(groups).flat());
const OPERATOR_ONLY = new Set(operatorOnly);

/** Commands on one subject; `mcp:group.<id>` is the label. */
export interface McpCommandGroup {
  id: string;
  commands: McpCommand[];
}

/**
 * Splits commands into the panel's groups, in the panel's order, leaving out
 * the empty ones.
 *
 * Fallback: a command the panel does not know, one a host added, goes to the
 * last group, "Other commands", so that no command is hidden. `mcpCommandText`
 * gives it the host's title and description.
 */
export function groupMcpCommands(commands: McpCommand[]): McpCommandGroup[] {
  const byName = new Map(commands.map((cmd) => [cmd.name, cmd]));
  return [
    ...Object.entries(groups).map(([id, names]) => ({
      id,
      commands: names.flatMap((name) => byName.get(name) ?? []),
    })),
    {
      id: OTHER_GROUP,
      commands: commands.filter((cmd) => !KNOWN.has(cmd.name)),
    },
  ].filter((group) => group.commands.length > 0);
}

/** Whether Officer refuses the command to an agent even when it is enabled. */
export function isOperatorOnly(cmd: McpCommand): boolean {
  return OPERATOR_ONLY.has(cmd.name);
}

/**
 * The command's phrase and description in the panel's language. A command the
 * panel knows has no default: a missing text shows as its catalog key.
 *
 * Fallback: for a command the panel does not know, a text missing from the
 * catalog, where a host may register its own, is the one the host sent, a dash
 * for an empty description. A command that lacks either text is reported once
 * with `console.warn`.
 */
export function mcpCommandText(
  t: TFunction,
  cmd: McpCommand,
): { title: string; description: string } {
  const titleKey = `mcp:command.${cmd.name}.title`;
  const descriptionKey = `mcp:command.${cmd.name}.description`;
  if (KNOWN.has(cmd.name)) {
    return { title: t(titleKey), description: t(descriptionKey) };
  }
  const missing = [titleKey, descriptionKey].filter((key) => !i18n.exists(key));
  if (missing.length > 0) {
    warnMissingOnce(
      `mcp:command.${cmd.name}`,
      `No catalog text for MCP command "${cmd.name}" (${missing.join(", ")}); using what the host sent.`,
    );
  }
  return {
    title: t(titleKey, { defaultValue: cmd.title }),
    description: t(descriptionKey, {
      defaultValue: cmd.agentDescription || t("mcp:table.noDescription"),
    }),
  };
}

/** Weight and colour of a command's phrase: only a dangerous one is red. */
export function mcpCommandTone(cmd: McpCommand): string {
  if (isOperatorOnly(cmd)) return "font-medium text-muted-lt";
  if (cmd.protective) return "font-semibold text-[var(--danger)]";
  return "font-medium text-text";
}

/**
 * Whether an agent may send orders to venue accounts of this kind, given its
 * enabled commands. "unknown" while a command the panel does not know may
 * change data: a host's own command may send such orders.
 */
export function agentTrading(
  kind: keyof typeof ORDER_COMMANDS,
  enabled: McpCommand[],
): "allowed" | "off" | "unknown" {
  if (enabled.some((cmd) => cmd.name === ORDER_COMMANDS[kind])) {
    return "allowed";
  }
  return enabled.some((cmd) => cmd.mutating && !KNOWN.has(cmd.name))
    ? "unknown"
    : "off";
}
