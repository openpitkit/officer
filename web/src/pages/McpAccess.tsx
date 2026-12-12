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

import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { McpCommand } from "@/api/types";
import { useMcpAccess } from "@/api/useMcpAccess";
import { ConnectAgent } from "@/components/ConnectAgent";
import {
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { Page } from "@/components/Page";
import { RefreshButton } from "@/components/RefreshButton";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { Badge } from "@/components/ui/badge";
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

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function errMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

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
// Commands table
// ---------------------------------------------------------------------------

function CommandsTable({
  commands,
  requested,
  canToggle,
  onToggle,
}: {
  commands: McpCommand[];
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
      <TableBody>
        {commands.map((cmd) => (
          <TableRow key={cmd.name}>
            {canToggle && (
              <TableCell>
                <input
                  type="checkbox"
                  checked={cmd.enabled}
                  // Not `disabled`, which would drop the keyboard focus.
                  aria-disabled={requested.has(cmd.name)}
                  onChange={(e) => onToggle(cmd, e.target.checked)}
                  className="accent-[var(--accent)] h-4 w-4 cursor-pointer aria-disabled:cursor-not-allowed aria-disabled:opacity-50"
                  aria-label={t("table.enableAriaLabel", { name: cmd.name })}
                />
              </TableCell>
            )}

            <TableCell>
              <div className="flex flex-col gap-y-0.5">
                <p
                  className={
                    cmd.protective
                      ? "text-sm font-semibold text-[var(--danger)]"
                      : "text-sm font-medium text-text"
                  }
                >
                  {t("command." + cmd.name + ".title", {
                    defaultValue: cmd.title,
                  })}
                </p>
                <p className="nums text-[0.6875rem] text-muted-lt">
                  {cmd.name}
                </p>
                {!cmd.enabled && (
                  <p className="text-[0.6875rem] text-muted-lt italic">
                    {t("table.disabledNotice")}
                  </p>
                )}
              </div>
            </TableCell>

            <TableCell className="max-w-xs text-xs text-muted-lt">
              {t("command." + cmd.name + ".description", {
                defaultValue: cmd.agentDescription || t("table.noDescription"),
              })}
            </TableCell>

            <TableCell>
              <div className="flex flex-wrap gap-1">
                {cmd.protective && (
                  <Badge variant="danger">{t("flags.protected")}</Badge>
                )}
                {cmd.mutating && (
                  <Badge variant="warn">{t("flags.mutating")}</Badge>
                )}
                {!cmd.implemented && (
                  <Badge variant="neutral">{t("flags.notImplemented")}</Badge>
                )}
              </div>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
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

  const { t } = useTranslation("mcp");

  const isLoading = load.state === "loading";

  return (
    <Page
      title={t("access.title")}
      actions={canList && <RefreshButton onClick={reload} busy={isLoading} />}
    >
      <ConnectAgent />

      <p className="text-xs text-muted-lt">
        {t("access.descriptionPre")}{" "}
        <span className="font-medium text-[var(--danger)]">
          {t("access.descriptionProtected")}
        </span>{" "}
        {t("access.descriptionPost")} <span className="nums">/mcp</span>
        {t("access.descriptionEnd")}
      </p>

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
            <CommandsTable
              commands={commands}
              requested={requested}
              canToggle={canToggle}
              onToggle={handleToggle}
            />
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
