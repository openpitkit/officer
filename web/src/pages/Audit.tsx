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

import { useLinkFilters } from "@/lib/linkFilters";
import { useEffect, useMemo, useRef, useState } from "react";
import { ListFilter } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";

import type { AuditActionGroup, AuditEntry } from "@/api/types";
import { useAuditActions, useAuditPage } from "@/api/useAudit";
import {
  EmptyState,
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { Page } from "@/components/Page";
import { RefreshButton } from "@/components/RefreshButton";
import {
  ColumnHeader,
  CopyIdButton,
  FieldLabel,
  ExactIdField,
  FilterBar,
  OnlineFilterField,
  ShareLinkButton,
  TimeRangeFilter,
  useCan,
  type AuditFilter,
} from "@/framework";
import {
  DecimalsMenu,
  PageSizeSelect,
  TablePagination,
} from "@/components/TableControls";
import { knownPageCount } from "@/lib/tablePagination";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { TIME_FILTER_MODES, operatorOptions } from "@/lib/dataControlLabels";
import { auditDetailText } from "@/i18n/auditDetail";
import { sourceLabel } from "@/i18n/codeLabel";
import { formatDateTime } from "@/i18n/format";
import { shareUrl, textParam } from "@/lib/shareLink";
import { usePersistentPageSize } from "@/lib/tablePageSize";
import { useDebouncedFilter } from "@/lib/useDebounce";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "@/lib/globalAccountFilter";
import { useAccountCodeSuggestions } from "@/lib/useAccountCodeSuggestions";
import { accountScope } from "@/lib/accountScope";
import { auditActionLabel } from "@/pages/dashboardActivity";
import { useDisplayPreferences } from "@/theme/display-context";

const SOURCES = ["panel", "api", "mcp", "system"] as const;
const EMPTY_ACTION_GROUPS: AuditActionGroup[] = [];
type ActionDefaultCategory = "control" | "all";

/** Map an audit action to a badge tone. Destructive control and unsigned
 *  submissions read as dangerous; creations and unblocks as positive. */
function actionVariant(action: string): BadgeProps["variant"] {
  switch (action) {
    case "block":
    case "delete_limit":
    case "reset_database":
    case "delete_pre_migration_backup":
    case "stop_service":
    case "submit_drop_copy_order":
      return "danger";
    case "restart_service":
      return "warn";
    case "create_account":
    case "unblock":
      return "ok";
    case "set_limit":
      return "accent";
    case "hydrate":
      return "neutral";
    default:
      return "neutral";
  }
}

function localDateTimeToApi(value: string): string | undefined {
  if (value.trim() === "") {
    return undefined;
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return undefined;
  }
  return date.toISOString();
}

function AuditTable({
  activeExternalId,
  entries,
}: {
  activeExternalId?: string;
  entries: AuditEntry[];
}) {
  const { t } = useTranslation("audit");
  const { t: tc } = useTranslation();
  const { showsAccounts } = accountScope();
  const { decimals } = useDisplayPreferences();
  const rowRefs = useRef(new Map<string, HTMLTableRowElement>());
  const exactExternalId = activeExternalId ?? "";
  useEffect(() => {
    if (exactExternalId === "") {
      return;
    }
    const row = rowRefs.current.get(exactExternalId);
    row?.scrollIntoView({ block: "center" });
    row?.focus();
  }, [exactExternalId, entries]);
  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.externalId")}
            >
              {tc("fields.externalId")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.time")}>
              {t("table.time")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.actor")}>
              {t("table.actor")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.action")}>
              {t("table.action")}
            </ColumnHeader>
          </TableHead>
          {showsAccounts && (
            <TableHead>
              <ColumnHeader description={t("table.columnDescriptions.account")}>
                {t("table.account")}
              </ColumnHeader>
            </TableHead>
          )}
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.source")}>
              {t("table.source")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.detail")}>
              {t("table.detail")}
            </ColumnHeader>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {entries.map((entry) => (
          <TableRow
            key={entry.id}
            ref={(node) => {
              if (node === null) {
                rowRefs.current.delete(entry.id);
                return;
              }
              rowRefs.current.set(entry.id, node);
            }}
            tabIndex={entry.id === exactExternalId ? 0 : -1}
            className={
              entry.id === exactExternalId
                ? "hover:bg-transparent ring-1 ring-inset ring-ring focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring"
                : "hover:bg-transparent"
            }
          >
            <TableCell className="nums whitespace-nowrap text-xs">
              <div className="flex min-w-0 items-center gap-1">
                <span className="min-w-0 truncate">{entry.id}</span>
                <span className="ml-auto flex shrink-0 items-center">
                  <CopyIdButton
                    value={entry.id}
                    size={22}
                    title={t("common:rowActions.copyId")}
                    copiedTitle={t("common:rowActions.copiedId")}
                  />
                </span>
              </div>
            </TableCell>
            <TableCell className="nums whitespace-nowrap text-xs text-muted-lt">
              {formatDateTime(entry.at)}
            </TableCell>
            <TableCell className="text-xs text-muted-lt">
              {entry.actorTitle || entry.actor || tc("value.none")}
            </TableCell>
            <TableCell>
              <Badge variant={actionVariant(entry.action)}>
                {auditActionLabel(entry.action)}
              </Badge>
            </TableCell>
            {showsAccounts && (
              <TableCell className="nums text-xs">
                {entry.account ? (
                  <div className="flex min-w-0 items-center gap-1">
                    <span className="min-w-0 truncate">
                      {entry.accountTitle || entry.account}
                    </span>
                    <span className="ml-auto flex shrink-0 items-center">
                      <CopyIdButton
                        value={entry.account}
                        size={22}
                        title={t("common:rowActions.copyId")}
                        copiedTitle={t("common:rowActions.copiedId")}
                      />
                    </span>
                  </div>
                ) : (
                  tc("value.none")
                )}
              </TableCell>
            )}
            <TableCell>
              {entry.source ? (
                <Badge>{sourceLabel(entry.source)}</Badge>
              ) : (
                <span className="text-xs text-muted-lt">
                  {tc("value.none")}
                </span>
              )}
            </TableCell>
            <TableCell className="text-xs text-text">
              {auditDetailText(entry.detail, decimals) || tc("value.none")}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

/** Grouped multiselect of audit action types. Each group header toggles its
 *  whole category; individual rows toggle one type. The menu stays open across
 *  toggles so an operator can refine the selection in one pass. */
function ActionTypeFilter({
  selected,
  onChange,
  groups,
  allActions,
  controlActions,
  loading,
}: {
  selected: Set<string>;
  onChange: (next: Set<string>) => void;
  groups: AuditActionGroup[];
  allActions: string[];
  controlActions: string[];
  loading: boolean;
}) {
  const { t } = useTranslation("audit");

  const summary = (() => {
    if (allActions.length > 0 && selected.size === allActions.length) {
      return t("filter.types.all");
    }
    if (
      controlActions.length > 0 &&
      selected.size === controlActions.length &&
      controlActions.every((a) => selected.has(a))
    ) {
      return t("filter.types.controlOnly");
    }
    return t("filter.types.count", { count: selected.size });
  })();

  const toggle = (action: string) => {
    const next = new Set(selected);
    if (next.has(action)) {
      next.delete(action);
    } else {
      next.add(action);
    }
    onChange(next);
  };

  const toggleGroup = (actions: readonly string[]) => {
    const allOn = actions.every((a) => selected.has(a));
    const next = new Set(selected);
    for (const a of actions) {
      if (allOn) {
        next.delete(a);
      } else {
        next.add(a);
      }
    }
    onChange(next);
  };

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          className="h-8 gap-1.5 text-xs"
          aria-label={t("filter.types.ariaLabel")}
          disabled={loading}
        >
          <ListFilter className="h-3.5 w-3.5" />
          {t("filter.types.label")}
          <span className="text-muted-lt">· {summary}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="start"
        className="max-h-96 w-60 overflow-y-auto"
      >
        {groups.map((group, i) => {
          const allOn = group.actions.every((a) => selected.has(a));
          return (
            <div key={group.category}>
              {i > 0 && <DropdownMenuSeparator />}
              <DropdownMenuCheckboxItem
                checked={allOn}
                onSelect={(e) => {
                  e.preventDefault();
                  toggleGroup(group.actions);
                }}
                className="font-bold uppercase tracking-[0.05em]"
              >
                {t(`filter.types.group.${group.category}`)}
              </DropdownMenuCheckboxItem>
              {group.actions.map((action) => (
                <DropdownMenuCheckboxItem
                  key={action}
                  checked={selected.has(action)}
                  onSelect={(e) => {
                    e.preventDefault();
                    toggle(action);
                  }}
                >
                  {auditActionLabel(action)}
                </DropdownMenuCheckboxItem>
              ))}
            </div>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function Audit() {
  const [params] = useSearchParams();
  return <AuditPage key={params.toString()} />;
}

function AuditPage() {
  const { t } = useTranslation("audit");
  const { t: tc } = useTranslation();
  const [params] = useSearchParams();
  const globalAccountFilter = useGlobalAccountFilter();
  const { showsAccounts } = accountScope();
  const can = useCan();
  const canList = can("audit.list.get");
  const canCatalogue = can("audit.actions.get");

  // Seed filter state from URL so dashboard activity links and per-account
  // quick-links land here pre-filtered. While accounts are hidden the account
  // and group filters stay empty, so no request or share link carries one.
  const initialId = textParam(params.get("id")) ?? "";
  const [externalId, setExternalId] = useState(initialId);
  const [appliedExternalId, setAppliedExternalId] = useState(initialId);
  const [account, setAccount] = useState(
    showsAccounts
      ? globalAccountFilter.account || textParam(params.get("account")) || ""
      : "",
  );
  const [asset, setAsset] = useState(textParam(params.get("asset")) ?? "");
  // Exact account-group code; block-details deep links land here.
  const [group, setGroup] = useState(
    showsAccounts ? (textParam(params.get("group")) ?? "") : "",
  );
  const [actor, setActor] = useState(textParam(params.get("actor")) ?? "");
  const link = useLinkFilters(params, (reader) => ({
    source: reader.one("source", SOURCES, ""),
    atMode: reader.one("atMode", TIME_FILTER_MODES, "after"),
    category: reader.one("category", ["control", "all"], "control"),
  }));
  const [source, setSource] = useState<string>(link.source);
  const [atMode, setAtMode] = useState<string>(link.atMode);
  const [atMin, setAtMin] = useState(params.get("atMin") ?? "");
  const [atMax, setAtMax] = useState(params.get("atMax") ?? "");
  const initialActions = useMemo(
    () =>
      (params.get("actions") ?? "")
        .split(",")
        .map((action) => action.trim())
        .filter((action) => action.length > 0),
    [params],
  );
  const initialActionCategory =
    initialActions.length === 0 ? link.category : "control";
  const [size, setSize] = usePersistentPageSize("pit-officer-audit-page-size");
  const [page, setPage] = useState(0);
  const [selectedActions, setSelectedActions] = useState<Set<string> | null>(
    initialActions.length > 0 || link.invalid("category")
      ? new Set(initialActions)
      : null,
  );
  const [defaultActionCategory, setDefaultActionCategory] =
    useState<ActionDefaultCategory>(initialActionCategory);
  const debouncedAccount = useDebouncedFilter(account);
  const debouncedAsset = useDebouncedFilter(asset);
  const debouncedGroup = useDebouncedFilter(group);
  const debouncedActor = useDebouncedFilter(actor);
  const requestAtMin = useDebouncedFilter(atMin);
  const requestAtMax = useDebouncedFilter(atMax);

  const resetPage = () => {
    setPage(0);
  };

  useEffect(() => {
    const nextAccount = globalAccountFilter.account;
    if (nextAccount === "") {
      return;
    }
    // Mirror the external global-account store into this page-local filter.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setAccount(nextAccount);
    resetPage();
  }, [globalAccountFilter.account]);

  // Load the action catalogue from the server; the type filter is built
  // entirely from it. It only feeds that filter, so a denied catalogue hides
  // the filter and the list goes on with the server-side category.
  const catalogue = useAuditActions(canCatalogue);
  const actionGroups =
    catalogue.load.state === "ready"
      ? catalogue.load.data
      : EMPTY_ACTION_GROUPS;
  const allActions = useMemo(
    () => actionGroups.flatMap((g) => g.actions),
    [actionGroups],
  );
  const controlActions = useMemo(
    () => actionGroups.find((g) => g.category === "control")?.actions ?? [],
    [actionGroups],
  );
  const effectiveSelectedActions = useMemo(
    () =>
      selectedActions ??
      new Set<string>(
        defaultActionCategory === "all" ? allActions : controlActions,
      ),
    [allActions, controlActions, defaultActionCategory, selectedActions],
  );
  const actionRequest = useMemo(() => {
    if (selectedActions === null) {
      return { category: defaultActionCategory, actions: undefined };
    }
    if (selectedActions.size === 0) {
      return { category: undefined, actions: [] };
    }
    if (
      allActions.length > 0 &&
      selectedActions.size === allActions.length &&
      allActions.every((action) => selectedActions.has(action))
    ) {
      return { category: "all", actions: undefined };
    }
    if (
      controlActions.length > 0 &&
      selectedActions.size === controlActions.length &&
      controlActions.every((action) => selectedActions.has(action))
    ) {
      return { category: "control", actions: undefined };
    }
    return { category: undefined, actions: Array.from(selectedActions) };
  }, [allActions, controlActions, defaultActionCategory, selectedActions]);
  const catalogueLoading = canCatalogue && catalogue.load.state === "loading";
  const catalogueReady = !canCatalogue || catalogue.load.state === "ready";
  const actionFilterActive =
    allActions.length > 0 &&
    !allActions.every((action) => effectiveSelectedActions.has(action));
  const isFiltered =
    !!appliedExternalId ||
    !!account ||
    !!asset ||
    !!group ||
    !!actor ||
    !!source ||
    atMin.trim() !== "" ||
    atMax.trim() !== "" ||
    actionFilterActive;
  const clearFilters = () => {
    link.reset();
    setExternalId("");
    setAppliedExternalId("");
    if (
      globalAccountFilter.account === "" ||
      account !== globalAccountFilter.account
    ) {
      setAccount("");
    }
    setAsset("");
    setGroup("");
    setActor("");
    setSource("");
    setAtMode("after");
    setAtMin("");
    setAtMax("");
    setSelectedActions(null);
    setDefaultActionCategory("all");
    resetPage();
  };
  const { codes: accountSuggestions } = useAccountCodeSuggestions(
    account,
    globalAccountFilter.requireListedAccount,
  );
  const accountGlobalToggle = useGlobalAccountToggle(
    account,
    accountSuggestions,
  );
  const accountGlobalLocked = accountGlobalToggle.active;
  const requestAtMode =
    atMode === "between"
      ? requestAtMin.trim() !== "" && requestAtMax.trim() !== ""
        ? atMode
        : undefined
      : atMode === "after"
        ? requestAtMin.trim() !== ""
          ? atMode
          : undefined
        : atMode === "before"
          ? requestAtMax.trim() !== ""
            ? atMode
            : undefined
          : undefined;

  const auditFilter = useMemo<AuditFilter>(
    () => ({
      id: appliedExternalId || undefined,
      account: debouncedAccount || undefined,
      asset: debouncedAsset || undefined,
      group: debouncedGroup || undefined,
      actor: debouncedActor || undefined,
      actorMatch: debouncedActor ? "contains" : undefined,
      source: source || undefined,
      category: actionRequest.category,
      actions: actionRequest.actions,
      atMode: requestAtMode,
      atMin: localDateTimeToApi(requestAtMin),
      atMax: localDateTimeToApi(requestAtMax),
      limit: size,
      offset: page * size,
    }),
    [
      actionRequest,
      appliedExternalId,
      debouncedAccount,
      debouncedActor,
      debouncedAsset,
      requestAtMax,
      requestAtMin,
      debouncedGroup,
      page,
      requestAtMode,
      size,
      source,
    ],
  );
  const { load, reload } = useAuditPage(auditFilter, canList && !link.problem);
  const auditPage = load.state === "ready" ? load.data : null;
  const pagedEntries = auditPage?.items ?? [];
  useEffect(() => {
    if (load.state !== "ready" || page === 0 || load.data.items.length > 0) {
      return;
    }
    const lastPage = Math.max(0, knownPageCount(load.data.total, size) - 1);
    const timer = window.setTimeout(() => {
      setPage(Math.min(page - 1, lastPage));
    }, 0);
    return () => window.clearTimeout(timer);
  }, [load, page, size]);

  // Encode the active filter set as a shareable deep link. Only non-default
  // params are emitted, mirroring the API param names; `actions` is included
  // only when the operator has narrowed to a custom subset.
  const shareHref = useMemo(() => {
    const query = new URLSearchParams();
    const externalIdValue = appliedExternalId;
    if (externalIdValue !== "") {
      query.set("id", externalIdValue);
    }
    if (account !== "") {
      query.set("account", account);
    }
    if (actor !== "") {
      query.set("actor", actor);
    }
    if (asset !== "") {
      query.set("asset", asset);
    }
    if (group !== "") {
      query.set("group", group);
    }
    if (source !== "") {
      query.set("source", source);
    }
    if (actionRequest.actions !== undefined) {
      query.set("actions", actionRequest.actions.join(","));
    } else if (actionRequest.category === "all") {
      query.set("category", "all");
    }
    if (atMin.trim() !== "") {
      query.set("atMode", atMode);
      query.set("atMin", atMin.trim());
    }
    if (atMax.trim() !== "") {
      query.set("atMode", atMode);
      query.set("atMax", atMax.trim());
    }
    return shareUrl("/audit", query);
  }, [
    account,
    actionRequest,
    actor,
    appliedExternalId,
    asset,
    atMax,
    atMin,
    atMode,
    group,
    source,
  ]);
  const pager = (
    <TablePagination
      page={page}
      canPrevious={page > 0}
      canNext={auditPage !== null && (page + 1) * size < auditPage.total}
      knownTotalPages={
        auditPage !== null ? knownPageCount(auditPage.total, size) : undefined
      }
      onPrevious={() => setPage((p) => Math.max(0, p - 1))}
      onNext={() => setPage((p) => p + 1)}
      onPage={setPage}
    />
  );

  return (
    <Page
      wide
      title={t("title")}
      actions={
        canList && (
          <>
            <PageSizeSelect
              value={size}
              onChange={(value) => {
                setSize(value);
                resetPage();
              }}
              ariaLabel={t("actions.pageSize.ariaLabel")}
              rowCountLabel={(count) =>
                t("actions.pageSize.rowCount", { count })
              }
            />
            <RefreshButton onClick={reload} busy={load.state === "loading"} />
          </>
        )
      }
    >
      <p className="text-xs text-muted-lt">{t("description")}</p>

      {canList && (
        <>
          {link.problem && <ErrorBanner message={link.problem} />}
          <FilterBar
            active={isFiltered || !!link.problem}
            activeLabel={tc("filters.active")}
            onClearActive={clearFilters}
            clearActiveLabel={tc("filters.clearAll")}
            trailing={
              <>
                <DecimalsMenu />
                <div className="flex items-center gap-1">
                  <VideoGuideButton video="auditTrail" className="h-8 w-8" />
                  {!link.problem && (
                    <ShareLinkButton
                      href={shareHref}
                      title={tc("rowActions.shareFilters")}
                      copiedTitle={tc("rowActions.copiedLink")}
                      size={32}
                    />
                  )}
                </div>
              </>
            }
            bottom={
              <>
                {showsAccounts && (
                  <OnlineFilterField
                    trim={true}
                    label={tc("fields.account")}
                    value={account}
                    onChange={(value) => {
                      if (accountGlobalLocked && value === "") {
                        globalAccountFilter.clear();
                      }
                      setAccount(value);
                      resetPage();
                    }}
                    onClear={() => {
                      if (accountGlobalLocked) {
                        globalAccountFilter.clear();
                      }
                      setAccount("");
                      resetPage();
                    }}
                    clearLabel={tc("filters.clearField")}
                    placeholder={t("filter.account.placeholder")}
                    loading={load.state === "loading" && account !== ""}
                    searchingLabel={tc("filters.onlineLoading", {
                      field: tc("fields.account"),
                    })}
                    globalToggle={accountGlobalToggle}
                  />
                )}
                <OnlineFilterField
                  trim={true}
                  label={tc("fields.asset")}
                  value={asset}
                  onChange={(value) => {
                    setAsset(value);
                    resetPage();
                  }}
                  onClear={() => {
                    setAsset("");
                    resetPage();
                  }}
                  clearLabel={tc("filters.clearField")}
                  placeholder={t("filter.asset.placeholder")}
                  loading={load.state === "loading" && asset !== ""}
                  searchingLabel={tc("filters.onlineLoading", {
                    field: tc("fields.asset"),
                  })}
                />
                {showsAccounts && (
                  <OnlineFilterField
                    trim={true}
                    label={tc("fields.group")}
                    value={group}
                    onChange={(value) => {
                      setGroup(value);
                      resetPage();
                    }}
                    onClear={() => {
                      setGroup("");
                      resetPage();
                    }}
                    clearLabel={tc("filters.clearField")}
                    placeholder={t("filter.group.placeholder")}
                    loading={load.state === "loading" && group !== ""}
                    searchingLabel={tc("filters.onlineLoading", {
                      field: tc("fields.group"),
                    })}
                  />
                )}
                <OnlineFilterField
                  trim={true}
                  label={t("table.actor")}
                  value={actor}
                  onChange={(value) => {
                    setActor(value);
                    resetPage();
                  }}
                  onClear={() => {
                    setActor("");
                    resetPage();
                  }}
                  clearLabel={tc("filters.clearField")}
                  placeholder={t("table.actor")}
                  loading={load.state === "loading" && actor !== ""}
                  searchingLabel={tc("filters.onlineLoading", {
                    field: t("table.actor"),
                  })}
                />
                <div className="grid gap-1.5">
                  <FieldLabel>{tc("fields.source")}</FieldLabel>
                  <Select
                    value={link.invalid("source") ? "" : source || "_all"}
                    onValueChange={(v) => {
                      link.fix("source");
                      setSource(v === "_all" ? "" : v);
                      resetPage();
                    }}
                  >
                    <SelectTrigger
                      className="h-8 w-32 text-xs"
                      aria-label={t("filter.source.ariaLabel")}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="_all">
                        {t("filter.source.all")}
                      </SelectItem>
                      {SOURCES.map((s) => (
                        <SelectItem key={s} value={s}>
                          {sourceLabel(s)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <FieldLabel>{tc("fields.time")}</FieldLabel>
                  <TimeRangeFilter
                    operator={atMode}
                    refused={link.invalid("atMode")}
                    operators={operatorOptions(tc, "time")}
                    operatorAriaLabel={tc("fields.time")}
                    from={atMode === "before" ? atMax : atMin}
                    to={atMax}
                    onOperatorChange={(value) => {
                      link.fix("atMode");
                      setAtMode(value);
                      resetPage();
                    }}
                    onFromChange={(value) => {
                      if (atMode === "before") {
                        setAtMax(value);
                      } else {
                        setAtMin(value);
                      }
                      resetPage();
                    }}
                    onToChange={(value) => {
                      setAtMax(value);
                      resetPage();
                    }}
                    clearLabel={tc("filters.clearField")}
                    showPresets={false}
                  />
                </div>
                <ExactIdField
                  trim={true}
                  label={tc("exactLookup.label")}
                  value={externalId}
                  placeholder={tc("exactLookup.placeholder", {
                    entity: tc("entities.auditEntry"),
                  })}
                  openLabel={tc("exactLookup.open")}
                  onChange={setExternalId}
                  onOpen={(value) => {
                    setAppliedExternalId(value);
                    resetPage();
                  }}
                  style={{ width: "100%" }}
                  width={360}
                />
              </>
            }
          >
            {canCatalogue && (
              <div className="grid gap-1.5">
                <ActionTypeFilter
                  selected={effectiveSelectedActions}
                  onChange={(next) => {
                    link.fix("category");
                    setSelectedActions(next);
                    resetPage();
                  }}
                  groups={actionGroups}
                  allActions={allActions}
                  controlActions={controlActions}
                  loading={catalogue.load.state !== "ready"}
                />
              </div>
            )}
          </FilterBar>

          {/* Gate the list on the catalogue so the first audit fetch carries the
          seeded control default rather than flashing an empty result. A
          denied catalogue is never waited on: the list goes on with the
          server-side category. */}
          {(catalogueLoading || load.state === "loading") && (
            <TableSkeleton cols={showsAccounts ? 7 : 6} />
          )}
          <StaleState {...catalogue} />
          <StaleState load={load} reload={reload} />
          {catalogue.load.state === "error" && (
            <ErrorState
              message={catalogue.load.error}
              onRetry={catalogue.reload}
            />
          )}
          {catalogueReady && load.state === "error" && (
            <ErrorState message={load.error} onRetry={reload} />
          )}
          {catalogueReady &&
            load.state === "ready" &&
            (pagedEntries.length === 0 ? (
              <EmptyState
                title={t("empty.title")}
                hint={
                  isFiltered ? t("empty.hint.filtered") : t("empty.hint.blank")
                }
              />
            ) : (
              <>
                {pager}
                <AuditTable
                  entries={pagedEntries}
                  activeExternalId={appliedExternalId}
                />
                {pager}
              </>
            ))}
        </>
      )}
    </Page>
  );
}
