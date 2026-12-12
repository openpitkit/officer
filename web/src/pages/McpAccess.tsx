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

import { ChevronDown, ChevronUp } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { McpCommand } from "@/api/types";
import { useMcpAccess } from "@/api/useMcpAccess";
import { ConnectAgent } from "@/components/ConnectAgent";
import { DetailsLink } from "@/components/DetailsLink";
import {
  FieldLabel,
  FilterBar,
  OnlineFilterField,
  Segmented,
} from "@/components/data";
import {
  EmptyState,
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { Page } from "@/components/Page";
import { RefreshButton } from "@/components/RefreshButton";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import type { VideoKey } from "@/components/video/videos";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ApiError, ColumnHeader, useCan, useOfficerApi } from "@/framework";
import {
  groupMcpCommands,
  isOperatorOnly,
  mcpCommandText,
  mcpCommandTone,
  type McpCommandGroup,
} from "@/lib/mcpCommands";
import { articleLink } from "@/lib/siteLinks";
import { cn } from "@/lib/utils";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function errMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

/**
 * The text as the search compares it: without case and without marks, so that
 * "счет" finds "счёт" and "ordenes" finds "órdenes".
 */
function searchable(text: string): string {
  return text
    .toLowerCase()
    .normalize("NFD")
    .replace(/\p{Mark}/gu, "");
}

interface CommandsFilter {
  search: string;
  state: "all" | "enabled" | "disabled";
  protection: "all" | "protected" | "notProtected";
}

const NO_FILTER: CommandsFilter = {
  search: "",
  state: "all",
  protection: "all",
};

// ---------------------------------------------------------------------------
// Protective-enable confirmation dialog
// ---------------------------------------------------------------------------

function ProtectiveEnableDialog({
  command,
  open,
  onOpenChange,
  onConfirm,
}: {
  command: McpCommand | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation("mcp");
  const { t: tc } = useTranslation();
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle className="text-[var(--danger)]">
            {t("dialog.title")}
          </AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div className="flex flex-col gap-y-2 text-xs text-muted-lt">
              {command !== null && isOperatorOnly(command) ? (
                <p>
                  {t("dialog.body1Pre")}{" "}
                  <span className="nums font-medium text-text">
                    {command.name}
                  </span>{" "}
                  {t("dialog.operatorOnlyPost")}
                </p>
              ) : (
                <>
                  <p>
                    {t("dialog.body1Pre")}{" "}
                    <span className="nums font-medium text-text">
                      {command?.name}
                    </span>{" "}
                    {t("dialog.body1Mid")}{" "}
                    <span className="font-medium text-[var(--danger)]">
                      {t("dialog.body1Flag")}
                    </span>
                    {t("dialog.body1Post")}
                  </p>
                  <p>{t("dialog.body2")}</p>
                </>
              )}
              <p>
                {t("dialog.body3Pre")} <strong>{tc("actions.cancel")}</strong>{" "}
                {t("dialog.body3Post")}
              </p>
            </div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <VideoGuideButton video="canAgentBypass" className="sm:mr-auto" />
          <AlertDialogCancel>{tc("actions.cancel")}</AlertDialogCancel>
          <AlertDialogAction
            onClick={(e) => {
              e.preventDefault();
              onConfirm();
            }}
            className="border-[var(--danger)] bg-[var(--danger)] text-bg hover:border-[var(--danger)] hover:bg-[var(--danger)]"
          >
            {t("dialog.confirm")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// ---------------------------------------------------------------------------
// Search and filters
// ---------------------------------------------------------------------------

function CommandsFilterBar({
  filter,
  filtering,
  onChange,
  onExpandAll,
  onCollapseAll,
}: {
  filter: CommandsFilter;
  /** Whether `filter` narrows the list; its groups do not fold meanwhile. */
  filtering: boolean;
  onChange: (filter: CommandsFilter) => void;
  onExpandAll: () => void;
  onCollapseAll: () => void;
}) {
  const { t } = useTranslation("mcp");
  const { t: tc } = useTranslation();
  return (
    <FilterBar
      active={filtering}
      activeLabel={tc("filters.active")}
      onClearActive={() => onChange(NO_FILTER)}
      clearActiveLabel={tc("filters.clearAll")}
      trailing={
        <>
          <Button
            variant="outline"
            size="sm"
            disabled={filtering}
            onClick={onExpandAll}
          >
            {t("filters.expandAll")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={filtering}
            onClick={onCollapseAll}
          >
            {t("filters.collapseAll")}
          </Button>
        </>
      }
    >
      <OnlineFilterField
        trim={true}
        label={t("filters.search")}
        value={filter.search}
        placeholder={t("filters.searchPlaceholder")}
        onChange={(search) => onChange({ ...filter, search })}
        onClear={() => onChange({ ...filter, search: "" })}
        clearLabel={tc("filters.clearField")}
        width={240}
      />
      <div className="grid gap-1.5">
        <FieldLabel>{t("filters.state")}</FieldLabel>
        <Segmented
          ariaLabel={t("filters.state")}
          value={filter.state}
          options={[
            { value: "all", label: tc("filters.all") },
            { value: "enabled", label: t("filters.enabled") },
            { value: "disabled", label: t("filters.disabled") },
          ]}
          onChange={(state) => onChange({ ...filter, state })}
        />
      </div>
      <div className="grid gap-1.5">
        <FieldLabel>{t("filters.protection")}</FieldLabel>
        <Segmented
          ariaLabel={t("filters.protection")}
          value={filter.protection}
          options={[
            { value: "all", label: tc("filters.all") },
            { value: "protected", label: t("filters.protected") },
            { value: "notProtected", label: t("filters.notProtected") },
          ]}
          onChange={(protection) => onChange({ ...filter, protection })}
        />
      </div>
    </FilterBar>
  );
}

// ---------------------------------------------------------------------------
// Commands table
// ---------------------------------------------------------------------------

/** The guide beside a command's title; the other commands have none. */
const COMMAND_VIDEOS = new Map<string, VideoKey>([
  ["submit_order", "askFirst"],
  ["submit_drop_copy_order", "trackOnly"],
  ["arm_killswitch", "agentStop"],
]);

function CommandRow({
  cmd,
  writing,
  canToggle,
  onToggle,
}: {
  cmd: McpCommand;
  /** Whether the command's own write is in flight. */
  writing: boolean;
  canToggle: boolean;
  onToggle: (cmd: McpCommand, next: boolean) => void;
}) {
  const { t } = useTranslation("mcp");
  const { title, description } = mcpCommandText(t, cmd);
  const video = COMMAND_VIDEOS.get(cmd.name);
  return (
    <TableRow>
      {canToggle && (
        <TableCell>
          <input
            type="checkbox"
            checked={cmd.enabled}
            // Not `disabled`, which would drop the keyboard focus.
            aria-disabled={writing}
            onChange={(e) => onToggle(cmd, e.target.checked)}
            className="accent-[var(--accent)] h-4 w-4 cursor-pointer aria-disabled:cursor-not-allowed aria-disabled:opacity-50"
            aria-label={t("table.enableAriaLabel", { name: cmd.name })}
          />
        </TableCell>
      )}

      <TableCell>
        <div className="flex flex-col gap-y-0.5">
          <p className={cn("text-sm", mcpCommandTone(cmd))}>
            {title}
            {video !== undefined && (
              <VideoGuideButton
                video={video}
                size="link"
                className="ml-1 align-text-bottom"
              />
            )}
          </p>
          <p className="nums text-[0.6875rem] text-muted-lt">{cmd.name}</p>
          {!cmd.enabled && (
            <p className="text-[0.6875rem] text-muted-lt italic">
              {t("table.disabledNotice")}
            </p>
          )}
        </div>
      </TableCell>

      <TableCell className="max-w-xs text-xs text-muted-lt">
        {description}
      </TableCell>

      <TableCell>
        <div className="flex flex-wrap gap-1">
          {isOperatorOnly(cmd) && (
            <Badge variant="neutral">{t("flags.operatorOnly")}</Badge>
          )}
          {cmd.protective && (
            <Badge variant="danger">{t("flags.protected")}</Badge>
          )}
          {cmd.mutating && <Badge variant="warn">{t("flags.mutating")}</Badge>}
          {!cmd.implemented && (
            <Badge variant="neutral">{t("flags.notImplemented")}</Badge>
          )}
        </div>
      </TableCell>
    </TableRow>
  );
}

function CommandsTable({
  groups,
  folded,
  onFold,
  requested,
  canToggle,
  onToggle,
}: {
  groups: McpCommandGroup[];
  /** The ids of the folded groups; null when no group may fold, which shows
   *  all of them open. */
  folded: ReadonlySet<string> | null;
  /** Folds an open group and opens a folded one. */
  onFold: (id: string) => void;
  /** The commands whose write is in flight. */
  requested: ReadonlyMap<string, boolean>;
  /** Whether the host allows `mcp-access.set.put`; the toggle column is
   *  absent without it. */
  canToggle: boolean;
  onToggle: (cmd: McpCommand, next: boolean) => void;
}) {
  const { t } = useTranslation("mcp");
  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          {canToggle && (
            <TableHead className="w-8">
              <ColumnHeader description={t("table.columnDescriptions.on")}>
                {t("table.on")}
              </ColumnHeader>
            </TableHead>
          )}
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.command")}>
              {t("table.command")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.description")}
            >
              {t("table.description")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.flags")}>
              {t("table.flags")}
            </ColumnHeader>
          </TableHead>
        </TableRow>
      </TableHeader>
      {groups.map((group, index) => {
        const label = t(`group.${group.id}`);
        const open = folded === null || !folded.has(group.id);
        return (
          <TableBody
            key={group.id}
            // The table drops the rule under the last row of a body, its colour
            // included; here that rule stands between two groups.
            className={
              index < groups.length - 1
                ? "[&_tr:last-child]:border-b! [&_tr:last-child]:border-b-border!"
                : undefined
            }
          >
            <TableRow className="hover:bg-transparent">
              <TableHead
                scope="rowgroup"
                colSpan={canToggle ? 4 : 3}
                className="text-xs font-bold normal-case tracking-normal text-text"
              >
                {folded === null ? (
                  label
                ) : (
                  <Button
                    variant="ghost"
                    className="h-auto justify-start gap-2 p-0 font-bold text-inherit"
                    aria-expanded={open}
                    onClick={() => onFold(group.id)}
                  >
                    {open ? <ChevronUp /> : <ChevronDown />}
                    {label}
                  </Button>
                )}
              </TableHead>
            </TableRow>
            {open &&
              group.commands.map((cmd) => (
                <CommandRow
                  key={cmd.name}
                  cmd={cmd}
                  writing={requested.has(cmd.name)}
                  canToggle={canToggle}
                  onToggle={onToggle}
                />
              ))}
          </TableBody>
        );
      })}
    </Table>
  );
}

// ---------------------------------------------------------------------------
// Page
// ---------------------------------------------------------------------------

export function McpAccess() {
  const can = useCan();
  const canList = can("mcp-access.list.get");
  const canToggle = can("mcp-access.set.put");
  const { load, reload, publish } = useMcpAccess(canList);
  const { setMcpCommand } = useOfficerApi();

  // The values the writes in flight ask for, by command name, laid over the
  // list. The rest of the page shows only what the server holds.
  const [requested, setRequested] = useState<ReadonlyMap<string, boolean>>(
    () => new Map(),
  );
  const [error, setError] = useState<string | null>(null);

  const [folded, setFolded] = useState<ReadonlySet<string>>(() => new Set());
  const [filter, setFilter] = useState(NO_FILTER);
  // The commands toggled since the filter last changed. They pass the enabled
  // or disabled filter whatever their state, so a click never moves another
  // command's switch under the pointer.
  const [held, setHeld] = useState<ReadonlySet<string>>(() => new Set());

  // Pending protective enable confirmation.
  const [pendingProtective, setPendingProtective] = useState<McpCommand | null>(
    null,
  );

  const commands =
    load.state === "ready"
      ? load.data.map((c) => ({
          ...c,
          enabled: requested.get(c.name) ?? c.enabled,
        }))
      : null;
  const stale = load.state === "ready" && load.error !== null;

  async function doToggle(cmd: McpCommand, next: boolean) {
    setRequested((prev) => new Map(prev).set(cmd.name, next));
    setHeld((prev) => new Set(prev).add(cmd.name));
    setError(null);
    try {
      const updated = await setMcpCommand(cmd.name, next);
      publish((list) =>
        list.map((c) => (c.name === updated.name ? updated : c)),
      );
    } catch (err) {
      // The server may have kept the change: until a read succeeds, the list
      // is stale.
      const message = errMessage(err);
      setError(message);
      publish((list) => list, message);
    }
    setRequested((prev) => {
      const rest = new Map(prev);
      rest.delete(cmd.name);
      return rest;
    });
  }

  function handleToggle(cmd: McpCommand, next: boolean) {
    // One write per command at a time, so its answers cannot come out of order.
    if (requested.has(cmd.name)) {
      return;
    }
    if (next && cmd.protective) {
      setPendingProtective(cmd);
      return;
    }
    void doToggle(cmd, next);
  }

  function changeFilter(next: CommandsFilter) {
    setFilter(next);
    setHeld(new Set());
  }

  function refresh() {
    setHeld(new Set());
    reload();
  }

  function toggleFold(id: string) {
    setFolded((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) {
        next.add(id);
      }
      return next;
    });
  }

  const { t, i18n } = useTranslation("mcp");

  const isLoading = load.state === "loading";

  const filtering =
    filter.search !== "" ||
    filter.state !== "all" ||
    filter.protection !== "all";
  const query = searchable(filter.search);

  function passesFilter(cmd: McpCommand): boolean {
    // The text as the row shows it.
    const { title, description } = mcpCommandText(t, cmd);
    return (
      (filter.state === "all" ||
        held.has(cmd.name) ||
        cmd.enabled === (filter.state === "enabled")) &&
      (filter.protection === "all" ||
        cmd.protective === (filter.protection === "protected")) &&
      [title, description, cmd.name].some((text) =>
        searchable(text).includes(query),
      )
    );
  }

  const groups = groupMcpCommands((commands ?? []).filter(passesFilter));

  return (
    <Page
      title={t("access.title")}
      actions={canList && <RefreshButton onClick={refresh} busy={isLoading} />}
    >
      <ConnectAgent />

      <div className="flex items-start justify-between gap-2">
        <p className="text-xs text-muted-lt">
          {t("access.descriptionPre")}{" "}
          <span className="font-medium text-[var(--danger)]">
            {t("access.descriptionProtected")}
          </span>{" "}
          {t("access.descriptionPost")}{" "}
          <DetailsLink
            href={articleLink(i18n.language, {
              slug: "rest-and-mcp",
              section: "ai-agent",
            })}
          />
        </p>
        <VideoGuideButton video="agentPermissions" />
      </div>

      {/* In sight however far down the list the operator is. The page's
          scroller holds a sticky child below its own top padding, so the
          offset takes that padding back. */}
      {(error || stale) && (
        <div className="sticky top-[calc(var(--dens-page-pad)*-0.75)] z-10 -my-[calc(var(--dens-row-gap)*0.5)] flex flex-col gap-y-[var(--dens-row-gap)] bg-bg py-[calc(var(--dens-row-gap)*0.5)]">
          {error && (
            <ErrorBanner message={error} onDismiss={() => setError(null)} />
          )}
          <StaleState load={load} reload={reload} />
        </div>
      )}

      {canList && (
        <>
          {isLoading && <TableSkeleton cols={4} />}

          {load.state === "error" && (
            <ErrorState message={load.error} onRetry={reload} />
          )}

          {commands !== null && (
            <>
              <CommandsFilterBar
                filter={filter}
                filtering={filtering}
                onChange={changeFilter}
                onExpandAll={() => setFolded(new Set())}
                onCollapseAll={() =>
                  setFolded(new Set(groups.map((group) => group.id)))
                }
              />
              {filtering && groups.length === 0 ? (
                <EmptyState
                  title={t("filters.noMatching")}
                  hint={t("filters.noMatchingHint")}
                />
              ) : (
                <CommandsTable
                  groups={groups}
                  folded={filtering ? null : folded}
                  onFold={toggleFold}
                  requested={requested}
                  canToggle={canToggle}
                  onToggle={handleToggle}
                />
              )}
            </>
          )}
        </>
      )}

      <ProtectiveEnableDialog
        command={pendingProtective}
        open={pendingProtective !== null}
        onOpenChange={(next) => {
          if (!next) setPendingProtective(null);
        }}
        onConfirm={() => {
          if (pendingProtective) {
            void doToggle(pendingProtective, true);
          }
          setPendingProtective(null);
        }}
      />
    </Page>
  );
}
