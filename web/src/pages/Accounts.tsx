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

import { useAssetConfirmation } from "@/components/useAssetConfirmation";
import type { MissingAssetPolicy } from "@/framework";
import { useLinkFilters, type LinkFilters } from "@/lib/linkFilters";
import { ClearSortButton } from "@/components/ClearSortButton";
import { useEffect, useMemo, useRef, useState } from "react";
import type { ComponentProps, CSSProperties } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import {
  Ban,
  CircleCheck,
  Folder,
  Globe2,
  Plus,
  Search,
  Trash2,
  Users,
} from "lucide-react";

import type {
  Account,
  AccountListFilters,
  AuditEntry,
  Group,
  GroupListFilters,
  PositionCountFilterMode,
  SortOrder,
  StatusListFilter,
  TextMatchMode,
  TradingAccessSubject,
  TradingSnapshot,
} from "@/api/types";
import { useAccountsPage } from "@/api/useAccounts";
import { AccountVenueAccess } from "@/components/AccountVenueAccess";
import { canOfferVenueAccess } from "@/components/venues";
import {
  accountPnlClass,
  AccountRealizedPnl,
  ResetAccountPnlConfirm,
} from "@/components/AccountPnlReset";
import { useGroupsPage } from "@/api/useGroups";
import {
  AccountManagementSettings,
  hasAccountSettings,
} from "@/components/AccountManagementSettings";
import type { PollingResult } from "@/api/usePolling";
import { useTrading } from "@/api/useTrading";
import { validateAccountID } from "@/api/validate";
import {
  AccountCurrencyDialog,
  BlockAccountDialog,
  currencyText,
  errMessage,
  UnblockAccountConfirm,
} from "@/components/AccountDialogs";
import { AccountStatusBadge } from "@/components/AccountState";
import { Autocomplete } from "@/components/Autocomplete";
import { CodeSuggestionFailure } from "@/components/CodeSuggestionFailure";
import { DependentsDeleteDialog } from "@/components/DependentsDeleteDialog";
import {
  EmptyState,
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { Page } from "@/components/Page";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { VideoGuideNotice } from "@/components/video/VideoGuideNotice";
import { RefreshButton } from "@/components/RefreshButton";
import { HeldQuoteWarning } from "@/components/HeldQuoteWarning";
import { StatusDot } from "@/components/StatusDot";
import {
  CsvTransferMenu,
  DecimalsMenu,
  PageSizeSelect,
  TablePagination,
} from "@/components/TableControls";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  ActionButton,
  AUTOCOMPLETE_SUGGESTION_LIMIT,
  ApiError,
  ColumnHeader,
  DeleteButton,
  EditButton,
  FieldLabel,
  FilterBar,
  FilterChip,
  FilterByButton,
  FilterOperatorSelect,
  HistoryButton,
  IdCell,
  MoreFiltersButton,
  NumberRangeFilter,
  AutocompleteFilterField,
  PoliciesButton,
  reportInvalidFilterControls,
  PositionsButton,
  RowActions,
  Segmented,
  ShareLinkButton,
  SortableHeader,
  TextFilter,
  TradingButton,
  useOfficerApi,
  VenueAccessButton,
  VenueFilter,
  VENUE_FILTER_WIDTH,
  normalizeVenueFilterValue,
  useCan,
  venueFilterValueLabel,
  type RouteId,
} from "@/framework";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { ClearableInput } from "@/components/ClearableInput";
import { ClearFieldButton } from "@/components/ClearFieldButton";
import { useDisplayPreferences } from "@/theme/display-context";
import type { DensityMode } from "@/theme/display-context";
import {
  COUNT_MODES,
  TEXT_MATCH_MODES,
  operatorOptions,
} from "@/lib/dataControlLabels";
import { isNonNegativeIntegerRangeValid } from "@/lib/numberStep";
import { knownPageCount } from "@/lib/tablePagination";
import { absoluteAppUrl, shareUrl, textParam } from "@/lib/shareLink";
import { sortDirection } from "@/lib/sortDirection";
import { auditDetailText } from "@/i18n/auditDetail";
import { codeLabel, currentPnlHaltText, sourceLabel } from "@/i18n/codeLabel";
import { formatDateTime } from "@/i18n/format";
import { accountScope } from "@/lib/accountScope";
import { usePersistentPageSize } from "@/lib/tablePageSize";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "@/lib/globalAccountFilter";
import { useDebouncedFilter } from "@/lib/useDebounce";
import { useReferencePageFeatures } from "@/lib/referencePageFeatures";
import { useAssetCodeSuggestions } from "@/lib/useAssetCodeSuggestions";
import { cn } from "@/lib/utils";
import { useVenueConnectionLabels } from "@/lib/useVenueConnectionLabels";
import { VenueAccessDialogContainer } from "@/pages/VenueAccessDialogContainer";
import { auditActionLabel } from "@/pages/dashboardActivity";

type AccountsTab = "accounts" | "groups" | "settings";
/** The tabs in the order the first allowed one is the default. */
const ACCOUNTS_TABS: AccountsTab[] = ["accounts", "groups", "settings"];

const ACCOUNT_SORT_KEYS = new Set([
  "blockReason",
  "code",
  "group",
  "positionCount",
  "status",
  "title",
  "venueAccess",
]);
const GROUP_SORT_KEYS = new Set([
  "accountCount",
  "blockReason",
  "code",
  "notes",
  "positionCount",
  "status",
  "title",
  "venueAccess",
]);

/**
 * Whether a list sort applies: a known key, and venueAccess only while its
 * column shows. Hidden, it would order the list by a key nothing on the page
 * displays or clears.
 */
function sortApplies(
  keys: Set<string>,
  sort: string | undefined,
  showVenueAccess: boolean,
): sort is string {
  return (
    sort !== undefined &&
    keys.has(sort) &&
    (sort !== "venueAccess" || showVenueAccess)
  );
}

type AdvancedListFilters = {
  /** REST venue value; empty for all rows. */
  venue: string;
  positionMode: PositionCountFilterMode;
  positionMin: string;
  positionMax: string;
  accountMode: PositionCountFilterMode;
  accountMin: string;
  accountMax: string;
  notes: string;
  notesMatch: TextMatchMode | undefined;
  blockReason: string;
  blockReasonMatch: TextMatchMode | undefined;
};

const DEFAULT_ADVANCED_FILTERS: AdvancedListFilters = {
  venue: "",
  positionMode: "all",
  positionMin: "",
  positionMax: "",
  accountMode: "all",
  accountMin: "",
  accountMax: "",
  notes: "",
  notesMatch: "contains",
  blockReason: "",
  blockReasonMatch: "contains",
};

function trimmedOrUndefined(value: string): string | undefined {
  const trimmed = value.trim();
  return trimmed === "" ? undefined : trimmed;
}

function isTextMatchMode(value: string | null): value is TextMatchMode {
  return value !== null && (TEXT_MATCH_MODES as string[]).includes(value);
}

const advancedParams = {
  position: "positionCountMode",
  account: "accountCountMode",
  notes: "notesMatch",
  blockReason: "blockReasonMatch",
} as const;

/** A mode that takes one value. The dialog edits that value in the `*Min`
 *  field for every such mode, "less than" ones included; the request maps it
 *  onto the bound the mode needs (`positionCountQuery`). */
function countModeIsSingleValue(mode: PositionCountFilterMode): boolean {
  return mode !== "all" && mode !== "between";
}

/** Read the advanced (position/account count, notes, block reason) filters from
 *  the shared params, mirroring the API param names. */
function advancedFromParams(
  params: URLSearchParams,
  link: LinkFilters,
): AdvancedListFilters {
  const positionMode = link.one("positionCountMode", COUNT_MODES, "all");
  const accountMode = link.one("accountCountMode", COUNT_MODES, "all");
  const notes = textParam(params.get("notes")) ?? "";
  const blockReason = textParam(params.get("blockReason")) ?? "";
  return {
    venue: normalizeVenueFilterValue(params.get("venue") ?? ""),
    positionMode,
    positionMin: params.get("positionCountMin") ?? "",
    positionMax: params.get("positionCountMax") ?? "",
    accountMode,
    accountMin: params.get("accountCountMin") ?? "",
    accountMax: params.get("accountCountMax") ?? "",
    notes,
    notesMatch: link.one("notesMatch", TEXT_MATCH_MODES, "contains"),
    blockReason,
    blockReasonMatch: link.one(
      "blockReasonMatch",
      TEXT_MATCH_MODES,
      "contains",
    ),
  };
}

/** Serialize the advanced filters into a `URLSearchParams`, emitting only the
 *  active fields. `entity` gates the groups-only account-count range. */
function appendAdvancedParams(
  query: URLSearchParams,
  filters: AdvancedListFilters,
  entity: "accounts" | "groups",
): void {
  if (filters.venue !== "") {
    query.set("venue", filters.venue);
  }
  const positionMin = trimmedOrUndefined(filters.positionMin);
  const positionMax = trimmedOrUndefined(filters.positionMax);
  if (
    countModeIsSingleValue(filters.positionMode) &&
    positionMin !== undefined
  ) {
    query.set("positionCountMode", filters.positionMode);
    query.set("positionCountMin", positionMin);
  } else if (
    filters.positionMode === "between" &&
    positionMin !== undefined &&
    positionMax !== undefined
  ) {
    query.set("positionCountMode", filters.positionMode);
    query.set("positionCountMin", positionMin);
    query.set("positionCountMax", positionMax);
  }
  if (entity === "groups") {
    const accountMin = trimmedOrUndefined(filters.accountMin);
    const accountMax = trimmedOrUndefined(filters.accountMax);
    if (
      countModeIsSingleValue(filters.accountMode) &&
      accountMin !== undefined
    ) {
      query.set("accountCountMode", filters.accountMode);
      query.set("accountCountMin", accountMin);
    } else if (
      filters.accountMode === "between" &&
      accountMin !== undefined &&
      accountMax !== undefined
    ) {
      query.set("accountCountMode", filters.accountMode);
      query.set("accountCountMin", accountMin);
      query.set("accountCountMax", accountMax);
    }
  }
  const notes = filters.notes || undefined;
  if (entity === "groups" && notes !== undefined) {
    query.set("notes", notes);
    if (filters.notesMatch && filters.notesMatch !== "contains") {
      query.set("notesMatch", filters.notesMatch);
    }
  }
  const blockReason = filters.blockReason || undefined;
  if (blockReason !== undefined) {
    query.set("blockReason", blockReason);
    if (filters.blockReasonMatch && filters.blockReasonMatch !== "contains") {
      query.set("blockReasonMatch", filters.blockReasonMatch);
    }
  }
}

function positionCountQuery(
  filters: AdvancedListFilters,
): Pick<
  AccountListFilters,
  "positionCountMode" | "positionCountMin" | "positionCountMax"
> {
  const min = trimmedOrUndefined(filters.positionMin);
  const max = trimmedOrUndefined(filters.positionMax);
  switch (filters.positionMode) {
    case "eq":
    case "neq":
    case "gt":
    case "gte":
    case "greater_than":
      return min === undefined
        ? {}
        : {
            positionCountMode: filters.positionMode,
            positionCountMin: min,
          };
    case "lt":
    case "lte":
    case "less_than":
      return min === undefined
        ? {}
        : {
            positionCountMode: filters.positionMode,
            positionCountMax: min,
          };
    case "between":
      return min === undefined || max === undefined
        ? {}
        : {
            positionCountMode: "between",
            positionCountMin: min,
            positionCountMax: max,
          };
    default:
      return {};
  }
}

function accountCountQuery(
  filters: AdvancedListFilters,
): Pick<
  GroupListFilters,
  "accountCountMode" | "accountCountMin" | "accountCountMax"
> {
  const min = trimmedOrUndefined(filters.accountMin);
  const max = trimmedOrUndefined(filters.accountMax);
  switch (filters.accountMode) {
    case "eq":
    case "neq":
    case "gt":
    case "gte":
    case "greater_than":
      return min === undefined
        ? {}
        : { accountCountMode: filters.accountMode, accountCountMin: min };
    case "lt":
    case "lte":
    case "less_than":
      return min === undefined
        ? {}
        : {
            accountCountMode: filters.accountMode,
            accountCountMax: min,
          };
    case "between":
      return min === undefined || max === undefined
        ? {}
        : {
            accountCountMode: "between",
            accountCountMin: min,
            accountCountMax: max,
          };
    default:
      return {};
  }
}

function matchLabelKey(mode: TextMatchMode): string {
  switch (mode) {
    case "starts_with":
      return "filters.match.startsWith";
    case "ends_with":
      return "filters.match.endsWith";
    case "exact":
      return "filters.match.exact";
    default:
      return "filters.match.contains";
  }
}

function countModeFromNumberOperator(
  operator: string,
): PositionCountFilterMode {
  switch (operator) {
    case "eq":
    case "neq":
    case "gt":
    case "gte":
    case "lt":
    case "lte":
    case "between":
      return operator;
    default:
      return "all";
  }
}

function numberOperatorFromCountMode(
  mode: PositionCountFilterMode,
): "eq" | "neq" | "gt" | "gte" | "lt" | "lte" | "between" {
  switch (mode) {
    case "greater_than":
      return "gt";
    case "less_than":
      return "lt";
    case "eq":
    case "neq":
    case "gt":
    case "gte":
    case "lt":
    case "lte":
    case "between":
      return mode;
    default:
      return "eq";
  }
}

/** A single applied advanced-filter chip, tagged by which field it clears. */
type AdvancedSummaryEntry = {
  field: "venue" | "position" | "account" | "notes" | "blockReason";
  text: string;
};

function advancedFilterSummary(
  filters: AdvancedListFilters,
  t: TFunction<"accounts">,
  venueLabels: ReadonlyMap<string, string> | undefined,
  includeNotes = true,
): AdvancedSummaryEntry[] {
  const out: AdvancedSummaryEntry[] = [];
  // An applied venue filter stays visible even with no connections left, as
  // on the order lists, so a stale deep link never filters silently.
  if (filters.venue !== "") {
    const option = venueFilterValueLabel(filters.venue, {
      labels: venueLabels,
      anyLabel: t("common:filters.venueAny"),
      noneLabel: t("common:filters.venueNone"),
    });
    out.push({
      field: "venue",
      text: `${t("common:filters.venueLabel")}: ${option}`,
    });
  }
  const min = trimmedOrUndefined(filters.positionMin);
  const max = trimmedOrUndefined(filters.positionMax);
  if (
    (filters.positionMode === "gt" ||
      filters.positionMode === "greater_than") &&
    min !== undefined
  ) {
    out.push({
      field: "position",
      text: t("filters.advanced.summary.positionGreater", { value: min }),
    });
  } else if (
    (filters.positionMode === "lt" || filters.positionMode === "less_than") &&
    min !== undefined
  ) {
    out.push({
      field: "position",
      text: t("filters.advanced.summary.positionLess", { value: min }),
    });
  } else if (
    countModeIsSingleValue(filters.positionMode) &&
    min !== undefined
  ) {
    out.push({
      field: "position",
      text: t("filters.advanced.summary.text", {
        field: t("filters.advanced.positionLabel"),
        match: t(`common:operators.number.${filters.positionMode}`),
        value: min,
      }),
    });
  } else if (
    filters.positionMode === "between" &&
    min !== undefined &&
    max !== undefined
  ) {
    out.push({
      field: "position",
      text: t("filters.advanced.summary.positionBetween", { min, max }),
    });
  }
  const accountMin = trimmedOrUndefined(filters.accountMin);
  const accountMax = trimmedOrUndefined(filters.accountMax);
  if (
    (filters.accountMode === "gt" || filters.accountMode === "greater_than") &&
    accountMin !== undefined
  ) {
    out.push({
      field: "account",
      text: t("filters.advanced.summary.accountGreater", { value: accountMin }),
    });
  } else if (
    (filters.accountMode === "lt" || filters.accountMode === "less_than") &&
    accountMin !== undefined
  ) {
    out.push({
      field: "account",
      text: t("filters.advanced.summary.accountLess", { value: accountMin }),
    });
  } else if (
    countModeIsSingleValue(filters.accountMode) &&
    accountMin !== undefined
  ) {
    out.push({
      field: "account",
      text: t("filters.advanced.summary.text", {
        field: t("filters.advanced.accountLabel"),
        match: t(`common:operators.number.${filters.accountMode}`),
        value: accountMin,
      }),
    });
  } else if (
    filters.accountMode === "between" &&
    accountMin !== undefined &&
    accountMax !== undefined
  ) {
    out.push({
      field: "account",
      text: t("filters.advanced.summary.accountBetween", {
        min: accountMin,
        max: accountMax,
      }),
    });
  }
  const notes = filters.notes || undefined;
  if (includeNotes && notes !== undefined) {
    out.push({
      field: "notes",
      text: t("filters.advanced.summary.text", {
        field: t("filters.advanced.notesShort"),
        match: filters.notesMatch && t(matchLabelKey(filters.notesMatch)),
        value: notes,
      }),
    });
  }
  const blockReason = filters.blockReason || undefined;
  if (blockReason !== undefined) {
    out.push({
      field: "blockReason",
      text: t("filters.advanced.summary.text", {
        field: t("filters.advanced.blockReasonShort"),
        match:
          filters.blockReasonMatch &&
          t(matchLabelKey(filters.blockReasonMatch)),
        value: blockReason,
      }),
    });
  }
  return out;
}

/** Reset one advanced-filter field group back to its default. */
function clearAdvancedField(
  filters: AdvancedListFilters,
  field: AdvancedSummaryEntry["field"],
): AdvancedListFilters {
  switch (field) {
    case "venue":
      return { ...filters, venue: DEFAULT_ADVANCED_FILTERS.venue };
    case "position":
      return {
        ...filters,
        positionMode: DEFAULT_ADVANCED_FILTERS.positionMode,
        positionMin: DEFAULT_ADVANCED_FILTERS.positionMin,
        positionMax: DEFAULT_ADVANCED_FILTERS.positionMax,
      };
    case "account":
      return {
        ...filters,
        accountMode: DEFAULT_ADVANCED_FILTERS.accountMode,
        accountMin: DEFAULT_ADVANCED_FILTERS.accountMin,
        accountMax: DEFAULT_ADVANCED_FILTERS.accountMax,
      };
    case "notes":
      return {
        ...filters,
        notes: DEFAULT_ADVANCED_FILTERS.notes,
        notesMatch: DEFAULT_ADVANCED_FILTERS.notesMatch,
      };
    case "blockReason":
      return {
        ...filters,
        blockReason: DEFAULT_ADVANCED_FILTERS.blockReason,
        blockReasonMatch: DEFAULT_ADVANCED_FILTERS.blockReasonMatch,
      };
  }
}

function ListFilters({
  problem,
  entity,
  code,
  codeMatch,
  codeMatchRefused,
  codeSuggestions,
  codeLoading,
  groupSearch,
  groupSuggestions,
  groupLoading,
  groupActive,
  status,
  advancedSummary,
  shareHref,
  onClearAll,
  onCode,
  onCodeMatch,
  onGroupSearch,
  onStatus,
  onClearAdvanced,
  onOpenAdvanced,
  accountGlobalToggle,
}: {
  problem: string;
  entity: "accounts" | "groups";
  code: string;
  codeMatch: TextMatchMode;
  codeMatchRefused: boolean;
  codeSuggestions?: string[];
  codeLoading?: boolean;
  groupSearch?: string;
  groupSuggestions?: string[];
  groupLoading?: boolean;
  groupActive?: boolean;
  status: StatusListFilter | undefined;
  advancedSummary: AdvancedSummaryEntry[];
  shareHref?: string;
  onClearAll: () => void;
  onCode: (value: string) => void;
  onCodeMatch: (value: TextMatchMode) => void;
  onGroupSearch?: (value: string) => void;
  onStatus: (value: StatusListFilter) => void;
  onClearAdvanced: (field: AdvancedSummaryEntry["field"]) => void;
  onOpenAdvanced: () => void;
  accountGlobalToggle?: ComponentProps<
    typeof AutocompleteFilterField
  >["globalToggle"];
}) {
  const { t } = useTranslation("accounts");
  const { t: tc } = useTranslation("common");
  const maskHelp = t("filters.maskHelp");
  const accountGroupFilter =
    entity === "accounts" &&
    groupSearch !== undefined &&
    onGroupSearch !== undefined;
  const active =
    problem !== "" ||
    code !== "" ||
    (groupActive ?? (groupSearch ?? "") !== "") ||
    status !== "all" ||
    advancedSummary.length > 0;
  const statusOptions = [
    { value: "all", label: t("filters.status.all") },
    { value: "active", label: t("filters.status.active") },
    { value: "blocked", label: t("filters.status.blocked") },
  ];
  return (
    <FilterBar
      active={active}
      activeLabel={tc("filters.active")}
      onClearActive={onClearAll}
      clearActiveLabel={tc("filters.clearAll")}
      chips={
        advancedSummary.length > 0 ? (
          <>
            {advancedSummary.map((entry) => (
              <FilterChip
                key={entry.field}
                label={entry.text}
                removeLabel={tc("filters.removeAdvanced")}
                onRemove={() => onClearAdvanced(entry.field)}
              />
            ))}
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-6 text-[0.6875rem]"
              onClick={() => {
                for (const entry of advancedSummary) {
                  onClearAdvanced(entry.field);
                }
              }}
            >
              {tc("filters.removeAllAdvanced")}
            </Button>
          </>
        ) : undefined
      }
      trailing={
        <>
          <div className="grid gap-1.5">
            <FieldLabel>{t("filters.status.ariaLabel")}</FieldLabel>
            <Segmented
              ariaLabel={t("filters.status.ariaLabel")}
              value={status}
              options={statusOptions}
              onChange={(value) => onStatus(value as StatusListFilter)}
            />
          </div>
          <MoreFiltersButton
            count={advancedSummary.length}
            label={t("filters.advanced.trigger")}
            onClick={onOpenAdvanced}
          />
          {entity === "accounts" && <DecimalsMenu />}
          <div className="flex items-end">
            {shareHref !== undefined && (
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
    >
      {accountGroupFilter && (
        <AutocompleteFilterField
          trim={true}
          label={t("accounts.filters.groupLabel")}
          value={groupSearch}
          placeholder={t("accounts.filters.groupPlaceholder")}
          suggestions={groupSuggestions}
          loading={groupLoading}
          searchingLabel={tc("filters.onlineLoading", {
            field: t("accounts.filters.groupLabel"),
          })}
          onChange={onGroupSearch}
          onClear={() => onGroupSearch("")}
          clearLabel={tc("filters.clearField")}
          width={180}
        />
      )}
      <div className="grid gap-1.5">
        <FieldLabel>{t(`${entity}.filters.codeLabel`)}</FieldLabel>
        <div className="flex items-center gap-2">
          <AutocompleteFilterField
            trim={true}
            value={code}
            placeholder={t(`${entity}.filters.codePlaceholder`)}
            title={maskHelp}
            ariaLabel={t(`${entity}.filters.codeLabel`)}
            suggestions={codeSuggestions}
            loading={codeLoading}
            searchingLabel={tc("filters.onlineLoading", {
              field: t(`${entity}.filters.codeLabel`),
            })}
            width={220}
            onChange={onCode}
            onClear={() => onCode("")}
            clearLabel={tc("filters.clearField")}
            globalToggle={
              entity === "accounts" ? accountGlobalToggle : undefined
            }
          />
          <FilterOperatorSelect
            value={codeMatch}
            refused={codeMatchRefused}
            options={operatorOptions(t, "text")}
            ariaLabel={
              entity === "groups"
                ? `${tc("fields.group")} ${tc("filters.operator")}`
                : `${tc("fields.account")} ${tc("filters.operator")}`
            }
            onChange={(value) => {
              if (isTextMatchMode(value)) {
                onCodeMatch(value);
              }
            }}
            width={140}
          />
        </div>
      </div>
    </FilterBar>
  );
}

function AdvancedFilterDialog({
  entity,
  open,
  draft,
  invalid,
  venueConnections,
  onDraftChange,
  onApply,
  onCancel,
}: {
  entity: "accounts" | "groups";
  open: boolean;
  draft: AdvancedListFilters;
  invalid: (name: string) => boolean;
  /** Trading connections for the venue field; undefined hides the field. */
  venueConnections: { id: string; label: string }[] | undefined;
  onDraftChange: (next: AdvancedListFilters) => void;
  onApply: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation("accounts");
  const formRef = useRef<HTMLFormElement | null>(null);
  const update = <K extends keyof AdvancedListFilters>(
    key: K,
    value: AdvancedListFilters[K],
  ) => onDraftChange({ ...draft, [key]: value });
  const updateText = (field: "notes" | "blockReason", value: string) => {
    if (value === "" && draft[advancedParams[field]] === undefined) {
      onDraftChange(clearAdvancedField(draft, field));
    } else {
      update(field, value);
    }
  };
  const updatePositionCount = (
    patch: Partial<
      Pick<AdvancedListFilters, "positionMode" | "positionMin" | "positionMax">
    >,
  ) =>
    onDraftChange({
      ...draft,
      positionMode:
        draft.positionMode === "all" && patch.positionMode === undefined
          ? "eq"
          : draft.positionMode,
      ...patch,
    });
  const updateAccountCount = (
    patch: Partial<
      Pick<AdvancedListFilters, "accountMode" | "accountMin" | "accountMax">
    >,
  ) =>
    onDraftChange({
      ...draft,
      accountMode:
        draft.accountMode === "all" && patch.accountMode === undefined
          ? "eq"
          : draft.accountMode,
      ...patch,
    });
  const positionRangeValid = isNonNegativeIntegerRangeValid(
    numberOperatorFromCountMode(draft.positionMode),
    draft.positionMin,
    draft.positionMax,
  );
  const accountRangeValid =
    entity === "accounts" ||
    isNonNegativeIntegerRangeValid(
      numberOperatorFromCountMode(draft.accountMode),
      draft.accountMin,
      draft.accountMax,
    );
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onCancel();
      }}
    >
      <DialogContent>
        <form
          ref={formRef}
          className="grid gap-4"
          onSubmit={(event) => {
            event.preventDefault();
            if (!reportInvalidFilterControls(formRef.current)) {
              return;
            }
            onApply();
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("filters.advanced.title")}</DialogTitle>
            <DialogDescription>
              {t(`${entity}.filters.advancedDescription`)}
            </DialogDescription>
            <p className="text-[0.6875rem] text-muted-lt">
              {t("filters.maskHelp")}
            </p>
          </DialogHeader>

          {venueConnections !== undefined && (
            <VenueFilter
              width={VENUE_FILTER_WIDTH}
              label={t("common:filters.venueLabel")}
              value={draft.venue}
              connections={venueConnections}
              allLabel={t("common:filters.all")}
              anyLabel={t("common:filters.venueAny")}
              noneLabel={t("common:filters.venueNone")}
              onChange={(value) => update("venue", value)}
            />
          )}

          <div className="grid gap-2">
            <Label>{t("filters.advanced.positionLabel")}</Label>
            <div className="flex items-center gap-2">
              <NumberRangeFilter
                integerOnly
                fluid
                operator={numberOperatorFromCountMode(draft.positionMode)}
                refused={
                  draft.positionMode === "all" &&
                  invalid(advancedParams.position)
                }
                operators={operatorOptions(t, "number")}
                operatorAriaLabel={t("filters.advanced.positionLabel")}
                min={draft.positionMin}
                max={draft.positionMax}
                onOperatorChange={(value) =>
                  update("positionMode", countModeFromNumberOperator(value))
                }
                onMinChange={(value) =>
                  updatePositionCount({ positionMin: value })
                }
                onMaxChange={(value) =>
                  updatePositionCount({ positionMax: value })
                }
              />
            </div>
          </div>

          {entity === "groups" && (
            <div className="grid gap-2">
              <Label>{t("filters.advanced.accountLabel")}</Label>
              <div className="flex items-center gap-2">
                <NumberRangeFilter
                  integerOnly
                  fluid
                  operator={numberOperatorFromCountMode(draft.accountMode)}
                  refused={
                    draft.accountMode === "all" &&
                    invalid(advancedParams.account)
                  }
                  operators={operatorOptions(t, "number")}
                  operatorAriaLabel={t("filters.advanced.accountLabel")}
                  min={draft.accountMin}
                  max={draft.accountMax}
                  onOperatorChange={(value) =>
                    update("accountMode", countModeFromNumberOperator(value))
                  }
                  onMinChange={(value) =>
                    updateAccountCount({ accountMin: value })
                  }
                  onMaxChange={(value) =>
                    updateAccountCount({ accountMax: value })
                  }
                />
              </div>
            </div>
          )}

          {entity === "groups" && (
            <label className="grid gap-2">
              <Label asChild>
                <span>{t("filters.advanced.notesLabel")}</span>
              </Label>
              <TextFilter
                trim={true}
                fluid
                value={draft.notes}
                operator={draft.notesMatch}
                refused={draft.notesMatch === undefined}
                operators={operatorOptions(t, "text")}
                placeholder={t(`${entity}.filters.notesPlaceholder`)}
                onValueChange={(value) => updateText("notes", value)}
                onClear={() => updateText("notes", "")}
                clearLabel={t("common:filters.clearField")}
                onOperatorChange={(value) => {
                  if (isTextMatchMode(value)) {
                    update("notesMatch", value);
                  }
                }}
              />
            </label>
          )}

          <label className="grid gap-2">
            <Label asChild>
              <span>{t("filters.advanced.blockReasonLabel")}</span>
            </Label>
            <TextFilter
              trim={true}
              fluid
              value={draft.blockReason}
              operator={draft.blockReasonMatch}
              refused={draft.blockReasonMatch === undefined}
              operators={operatorOptions(t, "text")}
              placeholder={t(`${entity}.filters.blockReasonPlaceholder`)}
              onValueChange={(value) => updateText("blockReason", value)}
              onClear={() => updateText("blockReason", "")}
              clearLabel={t("common:filters.clearField")}
              onOperatorChange={(value) => {
                if (isTextMatchMode(value)) {
                  update("blockReasonMatch", value);
                }
              }}
            />
          </label>

          <DialogFooter>
            <Button type="button" variant="outline" onClick={onCancel}>
              {t("filters.advanced.cancel")}
            </Button>
            <Button
              type="submit"
              disabled={!positionRangeValid || !accountRangeValid}
            >
              <Search className="h-3.5 w-3.5" />
              {t("common:filters.applyAdvanced")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Create account dialog
// ---------------------------------------------------------------------------

export function CreateAccountDialog({
  groupSuggestions,
  onCreated,
}: {
  groupSuggestions: string[];
  onCreated: () => void;
}) {
  const { t } = useTranslation("validation");
  const { t: ta } = useTranslation("accounts");
  const can = useCan();
  const { createAccount, setAccountGroup } = useOfficerApi();
  const [open, setOpen] = useState(false);
  const [code, setCode] = useState("");
  const [group, setGroup] = useState("");
  const [currency, setCurrency] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const assetSuggestionResult = useAssetCodeSuggestions(currency, open);

  const validation = code.length > 0 ? validateAccountID(code) : null;

  const reset = () => {
    setCode("");
    setGroup("");
    setCurrency("");
    setError(null);
    setBusy(false);
  };

  const registration = useAssetConfirmation();
  const submit = async (missingAsset: MissingAssetPolicy = "reject") => {
    const v = validateAccountID(code);
    if (v) {
      setError(t(v.key, v.values));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await createAccount(code, "", currency, missingAsset);
      if (group.length > 0) {
        // The account was just created above, so it is guaranteed to exist.
        await setAccountGroup(code, group, "reject");
      }
      setOpen(false);
      reset();
      onCreated();
    } catch (err) {
      if (
        missingAsset !== "reject" ||
        !registration.ask(err, currency, () => void submit("create"))
      )
        setError(errMessage(err));
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) reset();
      }}
    >
      <Button size="sm" onClick={() => setOpen(true)}>
        <Plus className="h-3.5 w-3.5" />
        {ta("createAccount.trigger")}
      </Button>
      {registration.dialog}
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{ta("createAccount.title")}</DialogTitle>
          <DialogDescription>
            {ta("createAccount.description")}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-y-4">
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="account-code">
              {ta("createAccount.codeLabel")}
            </Label>
            <ClearableInput
              trim={true}
              id="account-code"
              value={code}
              autoFocus
              spellCheck={false}
              onValueChange={(next) => setCode(next)}
              onClear={() => setCode("")}
              clearLabel={ta("filters.clearField")}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !validation) {
                  void submit();
                }
              }}
            />
            <p className="text-[0.6875rem] text-muted">
              {ta("createAccount.codeHint")}
            </p>
            {validation && (
              <p className="text-[0.6875rem] text-[var(--danger)]">
                {t(validation.key, validation.values)}
              </p>
            )}
          </div>
          {can("accounts.group.put") && (
            <div className="flex flex-col gap-y-2">
              <Label htmlFor="create-account-group">
                {ta("createAccount.groupLabel")}
              </Label>
              <div className="flex items-center gap-2">
                <div className="min-w-0 flex-1">
                  <Autocomplete
                    trim={true}
                    id="create-account-group"
                    value={group}
                    onChange={setGroup}
                    suggestions={groupSuggestions}
                    placeholder={ta("createGroup.codeLabel")}
                    spellCheck={false}
                    onClear={() => setGroup("")}
                    clearLabel={ta("filters.clearField")}
                  />
                </div>
                <VideoGuideButton video="groups" size="field" />
              </div>
              <p className="text-[0.6875rem] text-muted">
                {ta("createAccount.groupHint")}
              </p>
            </div>
          )}
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="create-account-currency">
              {ta("createAccount.currencyLabel")}
            </Label>
            <Autocomplete
              trim={true}
              id="create-account-currency"
              value={currency}
              onChange={setCurrency}
              suggestions={assetSuggestionResult.codes}
              disabled={busy}
              placeholder={ta("assets:createAsset.codeLabel")}
              spellCheck={false}
              onClear={() => setCurrency("")}
              clearLabel={ta("filters.clearField")}
            />
            <p className="text-[0.6875rem] text-muted">
              {ta("createAccount.currencyHint")}
            </p>
            <CodeSuggestionFailure
              kind="asset"
              failed={assetSuggestionResult.failed}
            />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => setOpen(false)}
            disabled={busy}
          >
            {ta("createAccount.cancel")}
          </Button>
          <Button
            size="sm"
            onClick={() => void submit()}
            disabled={busy || code.length === 0 || validation !== null}
          >
            {ta("createAccount.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Create group dialog
// ---------------------------------------------------------------------------

// The API spends this code on addressing the realm default group in a path
// position (PUT /groups/-/default/currency), so the backend refuses it as a
// group id. Rejecting it here explains why instead of showing a bare 400.
const RESERVED_GROUP_CODE = "-";

function CreateGroupDialog({ onCreated }: { onCreated: () => void }) {
  const { t } = useTranslation("accounts");
  const { createGroup } = useOfficerApi();
  const [open, setOpen] = useState(false);
  const [code, setCode] = useState("");
  const [title, setTitle] = useState("");
  const [currency, setCurrency] = useState("");
  const [notes, setNotes] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const assetSuggestionResult = useAssetCodeSuggestions(currency, open);

  const titleTrimmed = title;
  const codeReserved = code === RESERVED_GROUP_CODE;

  const reset = () => {
    setCode("");
    setTitle("");
    setCurrency("");
    setNotes("");
    setError(null);
    setBusy(false);
  };

  const registration = useAssetConfirmation();
  const submit = async (missingAsset: MissingAssetPolicy = "reject") => {
    if (code.length === 0 || codeReserved) return;
    setBusy(true);
    setError(null);
    try {
      await createGroup(code, titleTrimmed, notes, currency, missingAsset);
      setOpen(false);
      reset();
      onCreated();
    } catch (err) {
      if (
        missingAsset !== "reject" ||
        !registration.ask(err, currency, () => void submit("create"))
      )
        setError(errMessage(err));
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) reset();
      }}
    >
      <Button size="sm" variant="outline" onClick={() => setOpen(true)}>
        <Plus className="h-3.5 w-3.5" />
        {t("createGroup.trigger")}
      </Button>
      {registration.dialog}
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("createGroup.title")}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-y-4">
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="group-code">{t("createGroup.codeLabel")}</Label>
            <Input
              trim={true}
              id="group-code"
              value={code}
              autoFocus
              spellCheck={false}
              onValueChange={(next) => setCode(next)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && code.length > 0) {
                  void submit();
                }
              }}
            />
            {codeReserved && (
              <p className="text-[0.6875rem] text-[var(--danger)]">
                {t("reservedGroupCode")}
              </p>
            )}
          </div>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="group-title">{t("createGroup.titleLabel")}</Label>
            <Input
              trim={true}
              id="group-title"
              value={title}
              spellCheck={false}
              placeholder={t("createGroup.titlePlaceholder")}
              onValueChange={(next) => setTitle(next)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && code.length > 0) {
                  void submit();
                }
              }}
            />
          </div>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="create-group-currency">
              {t("createGroup.currencyLabel")}
            </Label>
            <Autocomplete
              trim={true}
              id="create-group-currency"
              value={currency}
              onChange={setCurrency}
              suggestions={assetSuggestionResult.codes}
              disabled={busy}
              placeholder={t("assets:createAsset.codeLabel")}
              spellCheck={false}
              onClear={() => setCurrency("")}
              clearLabel={t("filters.clearField")}
            />
            <p className="text-[0.6875rem] text-muted">
              {t("createGroup.currencyHint")}
            </p>
            <CodeSuggestionFailure
              kind="asset"
              failed={assetSuggestionResult.failed}
            />
          </div>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="group-notes">{t("createGroup.notesLabel")}</Label>
            <Textarea
              trim={true}
              id="group-notes"
              value={notes}
              placeholder={t("createGroup.notesPlaceholder")}
              onValueChange={(next) => setNotes(next)}
            />
            <p className="text-[0.6875rem] text-muted">
              {t("createGroup.notesHint")}
            </p>
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <VideoGuideButton video="groups" className="sm:mr-auto" />
          <Button
            variant="outline"
            size="sm"
            onClick={() => setOpen(false)}
            disabled={busy}
          >
            {t("createGroup.cancel")}
          </Button>
          <Button
            size="sm"
            onClick={() => void submit()}
            disabled={busy || code.length === 0 || codeReserved}
          >
            {t("createGroup.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Block / unblock group dialogs
// ---------------------------------------------------------------------------

function BlockGroupDialog({
  group,
  open,
  onOpenChange,
  onDone,
}: {
  group: Group | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Group) => void;
}) {
  const { t } = useTranslation("accounts");
  const { blockGroup } = useOfficerApi();
  const [reason, setReason] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const trimmed = reason;

  const submit = async () => {
    if (!group || trimmed.length === 0) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await blockGroup(group.code, trimmed);
      onOpenChange(false);
      setReason("");
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        onOpenChange(next);
        if (!next) {
          setReason("");
          setError(null);
        }
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("blockGroup.titlePrefix")}{" "}
            <span className="nums text-accent">{group?.code}</span>
          </DialogTitle>
        </DialogHeader>
        <p className="text-xs text-muted-lt">{t("blockGroup.description")}</p>
        <div className="flex flex-col gap-y-2">
          <Label htmlFor="block-group-reason">
            {t("blockGroup.reasonLabel")}
          </Label>
          <Textarea
            trim={true}
            id="block-group-reason"
            value={reason}
            autoFocus
            placeholder={t("blockGroup.reasonPlaceholder")}
            onValueChange={(next) => setReason(next)}
          />
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <VideoGuideButton video="stop" className="sm:mr-auto" />
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("blockGroup.cancel")}
          </Button>
          <Button
            size="sm"
            onClick={() => void submit()}
            disabled={busy || trimmed.length === 0}
          >
            <Ban className="h-3.5 w-3.5" />
            {t("blockGroup.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function UnblockGroupConfirm({
  group,
  open,
  onOpenChange,
  onDone,
}: {
  group: Group | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Group) => void;
}) {
  const { t } = useTranslation("accounts");
  const { unblockGroup } = useOfficerApi();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    if (!group) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await unblockGroup(group.code);
      onOpenChange(false);
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("unblockGroup.title")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("unblockGroup.descriptionPrefix")}{" "}
            <span className="nums text-accent">{group?.code}</span>{" "}
            {t("unblockGroup.descriptionSuffix")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>
            {t("unblockGroup.cancel")}
          </AlertDialogCancel>
          <AlertDialogAction
            onClick={(e) => {
              e.preventDefault();
              void submit();
            }}
            disabled={busy}
          >
            {t("unblockGroup.submit")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// ---------------------------------------------------------------------------
// Delete group confirm
// ---------------------------------------------------------------------------

/** Whether the trading snapshot a delete warning is read from is known: a
 *  line while it loads, the error when its first load failed, the stale
 *  notice when a refresh failed. Unknown connections are not no connections:
 *  the warning shows only with the snapshot, stale or not. */
function TradingSnapshotState({
  trading,
}: {
  trading: PollingResult<TradingSnapshot>;
}) {
  const features = useReferencePageFeatures();
  const canTrading = useCan()("trading.list.get");
  const { t } = useTranslation("accounts");
  const { load } = trading;
  if (!features.trading || !canTrading) return null;
  if (load.state === "loading") {
    return <p className="text-xs text-muted">{t("tradingCheck.checking")}</p>;
  }
  if (load.state === "error") {
    return (
      <ErrorBanner message={t("tradingCheck.failed", { error: load.error })} />
    );
  }
  return <StaleState load={load} reload={trading.reload} />;
}

function DeleteGroupConfirm({
  group,
  trading,
  open,
  onOpenChange,
  onDone,
}: {
  group: Group | null;
  trading: PollingResult<TradingSnapshot>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("accounts");
  const { deleteGroup } = useOfficerApi();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const { load: tradingLoad } = trading;
  // Deleting the group cascades its grants away. Null while the snapshot is
  // not ready: an unknown count is not zero.
  const grantedConnections =
    tradingLoad.state === "ready" && group !== null
      ? tradingLoad.data.connections.filter((connection) =>
          connection.access.some((grant) => grant.accountGroup === group.code),
        ).length
      : null;

  const submit = async () => {
    if (!group) return;
    setBusy(true);
    setError(null);
    try {
      await deleteGroup(group.code);
      onOpenChange(false);
      onDone();
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("deleteGroup.title")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("deleteGroup.descriptionPrefix")}{" "}
            <span className="nums text-accent">{group?.code}</span>{" "}
            {t("deleteGroup.descriptionSuffix")}
          </AlertDialogDescription>
          <TradingSnapshotState trading={trading} />
          {grantedConnections !== null && grantedConnections > 0 && (
            <p className="text-xs text-[var(--danger)]">
              {t("deleteGroup.tradingWarning", { count: grantedConnections })}
            </p>
          )}
        </AlertDialogHeader>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>
            {t("deleteGroup.cancel")}
          </AlertDialogCancel>
          <AlertDialogAction
            onClick={(e) => {
              e.preventDefault();
              void submit();
            }}
            disabled={busy}
            className="border-[var(--danger)] bg-[var(--danger)] text-bg hover:border-[var(--danger)] hover:bg-[var(--danger)]"
          >
            <Trash2 className="h-3.5 w-3.5" />
            {t("deleteGroup.submit")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// ---------------------------------------------------------------------------
// Delete account confirm
// ---------------------------------------------------------------------------

export function DeleteAccountConfirm({
  account,
  trading,
  open,
  onOpenChange,
  onDone,
}: {
  account: Account | null;
  trading: PollingResult<TradingSnapshot>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("accounts");
  const features = useReferencePageFeatures();
  const { deleteAccount } = useOfficerApi();
  if (account === null) return null;

  return (
    <DependentsDeleteDialog
      open={open}
      onOpenChange={onOpenChange}
      onDone={onDone}
      title={t("deleteAccount.title")}
      description={
        <>
          {t("deleteAccount.descriptionPrefix")}{" "}
          <span className="nums text-accent">{account.code}</span>{" "}
          {t("deleteAccount.descriptionSuffix")}
        </>
      }
      header={
        <>
          <TradingSnapshotState trading={trading} />
          {trading.load.state === "ready" &&
            trading.load.data.connections.length > 0 && (
              <p className="text-xs text-[var(--danger)]">
                {t("deleteAccount.tradingWarning")}
              </p>
            )}
        </>
      }
      cancelLabel={t("deleteAccount.cancel")}
      submitLabel={t("deleteAccount.submit")}
      forceSubmitLabel={t("deleteAccount.forceSubmit")}
      dependentsTitle={t("deleteAccount.dependentsTitle")}
      dependentLabel={(kind) =>
        codeLabel(`accounts:deleteAccount.dependentKinds.${kind}`, kind)
      }
      allowForce={features.forceDelete}
      onDelete={(force) => deleteAccount(account.code, force)}
    />
  );
}

// ---------------------------------------------------------------------------
// Edit account metadata dialog
// ---------------------------------------------------------------------------

export function EditAccountMetadataDialog({
  account,
  open,
  onOpenChange,
  onDone,
}: {
  account: Account | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Account) => void;
}) {
  const { t } = useTranslation("accounts");
  const { t: tv } = useTranslation("validation");
  const { updateAccount } = useOfficerApi();
  const [code, setCode] = useState("");
  const [title, setTitle] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) {
      /* eslint-disable react-hooks/set-state-in-effect */
      setCode(account?.code ?? "");
      setTitle(account?.title ?? "");
      /* eslint-enable react-hooks/set-state-in-effect */
    }
  }, [open, account]);

  const titleTrimmed = title;
  const validation = code.length > 0 ? validateAccountID(code) : null;

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setCode("");
      setTitle("");
      setError(null);
    }
    onOpenChange(next);
  };

  const submit = async () => {
    if (!account || code.length === 0 || validation !== null) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await updateAccount(account.code, code, titleTrimmed);
      onOpenChange(false);
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("editAccount.titlePrefix")}{" "}
            <span className="nums text-accent">{account?.code}</span>
          </DialogTitle>
          <DialogDescription>{t("editAccount.description")}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-y-4">
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="account-edit-code">
              {t("editAccount.codeLabel")}
            </Label>
            <ClearableInput
              trim={true}
              id="account-edit-code"
              value={code}
              autoFocus
              spellCheck={false}
              onValueChange={(next) => setCode(next)}
              onClear={() => setCode("")}
              clearLabel={t("filters.clearField")}
              disabled={busy}
            />
            {validation && (
              <p className="text-[0.6875rem] text-[var(--danger)]">
                {tv(validation.key, validation.values)}
              </p>
            )}
          </div>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="account-edit-title">
              {t("editAccount.titleLabel")}
            </Label>
            <ClearableInput
              trim={true}
              id="account-edit-title"
              value={title}
              spellCheck={false}
              onValueChange={(next) => setTitle(next)}
              onClear={() => setTitle("")}
              clearLabel={t("filters.clearField")}
              disabled={busy}
            />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("editAccount.cancel")}
          </Button>
          <Button
            size="sm"
            onClick={() => void submit()}
            disabled={busy || code.length === 0 || validation !== null}
          >
            {t("editAccount.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Edit group metadata dialog
// ---------------------------------------------------------------------------

function EditGroupMetadataDialog({
  group,
  open,
  onOpenChange,
  onDone,
}: {
  group: Group | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Group) => void;
}) {
  const { t } = useTranslation("accounts");
  const { updateGroup } = useOfficerApi();
  const [code, setCode] = useState("");
  const [title, setTitle] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) {
      /* eslint-disable react-hooks/set-state-in-effect */
      setCode(group?.code ?? "");
      setTitle(group?.title ?? "");
      /* eslint-enable react-hooks/set-state-in-effect */
    }
  }, [open, group]);

  const titleTrimmed = title;

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setCode("");
      setTitle("");
      setError(null);
    }
    onOpenChange(next);
  };

  const submit = async () => {
    if (!group || code.length === 0) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await updateGroup(group.code, code, titleTrimmed);
      onOpenChange(false);
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("editGroup.titlePrefix")}{" "}
            <span className="nums text-accent">{group?.code}</span>
          </DialogTitle>
          <DialogDescription>{t("editGroup.description")}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-y-4">
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="group-edit-code">{t("editGroup.codeLabel")}</Label>
            <ClearableInput
              trim={true}
              id="group-edit-code"
              value={code}
              autoFocus
              spellCheck={false}
              onValueChange={(next) => setCode(next)}
              onClear={() => setCode("")}
              clearLabel={t("filters.clearField")}
              disabled={busy}
            />
          </div>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="group-edit-title">
              {t("editGroup.titleLabel")}
            </Label>
            <ClearableInput
              trim={true}
              id="group-edit-title"
              value={title}
              spellCheck={false}
              onValueChange={(next) => setTitle(next)}
              onClear={() => setTitle("")}
              clearLabel={t("filters.clearField")}
              disabled={busy}
            />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("editGroup.cancel")}
          </Button>
          <Button
            size="sm"
            onClick={() => void submit()}
            disabled={busy || code.length === 0}
          >
            {t("editGroup.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Edit group notes dialog
// ---------------------------------------------------------------------------

function EditGroupNotesDialog({
  group,
  open,
  onOpenChange,
  onDone,
}: {
  group: Group | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Group) => void;
}) {
  const { t } = useTranslation("accounts");
  const { setGroupNotes } = useOfficerApi();
  const [notes, setNotes] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    // Reseed the notes field from the edited group when the dialog opens.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    if (open) setNotes(group?.notes ?? "");
  }, [open, group]);

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setNotes("");
      setError(null);
    }
    onOpenChange(next);
  };

  const submit = async () => {
    if (!group) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await setGroupNotes(group.code, notes);
      onOpenChange(false);
      setNotes("");
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("editGroupNotes.titlePrefix")}{" "}
            <span className="nums text-accent">{group?.code}</span>
          </DialogTitle>
        </DialogHeader>
        <p className="text-xs text-muted-lt">
          {t("editGroupNotes.description")}
        </p>
        <div className="flex flex-col gap-y-2">
          <Label htmlFor="group-notes-edit">
            {t("editGroupNotes.notesLabel")}
          </Label>
          <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_2rem]">
            <Textarea
              trim={true}
              id="group-notes-edit"
              value={notes}
              autoFocus
              rows={4}
              onValueChange={(next) => setNotes(next)}
            />
            <ClearFieldButton
              label={t("filters.clearField")}
              onClick={() => setNotes("")}
              disabled={busy || notes.length === 0}
            />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("editGroupNotes.cancel")}
          </Button>
          <Button size="sm" onClick={() => void submit()} disabled={busy}>
            {t("editGroupNotes.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Assign group dialog (for accounts)
// ---------------------------------------------------------------------------

export function AssignGroupDialog({
  account,
  groupSuggestions,
  open,
  onOpenChange,
  onDone,
}: {
  account: Account | null;
  groupSuggestions: string[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Account) => void;
}) {
  const { t } = useTranslation("accounts");
  const { setAccountGroup, createGroup } = useOfficerApi();
  const canCreateGroup = useCan()("groups.create.post");
  const [group, setGroup] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (open) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setGroup(account?.group ?? "");
    }
  }, [open, account]);

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setGroup("");
      setError(null);
    }
    onOpenChange(next);
  };

  const submit = async () => {
    if (!account) return;
    const trimmed = group;
    if (trimmed === RESERVED_GROUP_CODE) {
      setError(t("reservedGroupCode"));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      // Assigning to a group the engine doesn't know yet creates it on the fly,
      // so the operator never has to pre-register a group before using it. A
      // caller who may not create groups assigns to existing ones only: the
      // server rejects an unknown group and the error is shown below.
      if (
        canCreateGroup &&
        trimmed.length > 0 &&
        !groupSuggestions.includes(trimmed)
      ) {
        try {
          await createGroup(trimmed, "", "", "", "reject");
        } catch (err) {
          // The group may already exist outside the loaded suggestions, which
          // the assignment below handles. Every other failure is real and must
          // reach the operator instead of being swallowed here.
          if (!(err instanceof ApiError) || err.code !== "conflict") {
            throw err;
          }
        }
      }
      const updated = await setAccountGroup(account.code, trimmed, "reject");
      onOpenChange(false);
      setGroup("");
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("assignGroup.titlePrefix")}{" "}
            <span className="nums text-accent">{account?.code}</span>
          </DialogTitle>
        </DialogHeader>
        <p className="text-xs text-muted-lt">{t("assignGroup.description")}</p>
        <div className="flex flex-col gap-y-2">
          <Label htmlFor="assign-group">{t("assignGroup.groupLabel")}</Label>
          <div className="flex items-center gap-2">
            <div className="min-w-0 flex-1">
              <Autocomplete
                trim={true}
                id="assign-group"
                value={group}
                onChange={setGroup}
                suggestions={groupSuggestions}
                placeholder={t("createGroup.codeLabel")}
                autoFocus
                spellCheck={false}
                disabled={busy}
                onClear={() => setGroup("")}
                clearLabel={t("filters.clearField")}
              />
            </div>
            <VideoGuideButton video="groups" size="field" />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("assignGroup.cancel")}
          </Button>
          <Button size="sm" onClick={() => void submit()} disabled={busy}>
            <Folder className="h-3.5 w-3.5" />
            {group.length > 0
              ? t("assignGroup.assign")
              : t("assignGroup.clear")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function GroupCurrencyDialog({
  group,
  open,
  onOpenChange,
  onDone,
}: {
  group: Group;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("accounts");
  const { setDefaultGroupCurrency, setGroupCurrency } = useOfficerApi();
  const [currency, setCurrency] = useState(group.currency ?? "");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const assetSuggestionResult = useAssetCodeSuggestions(currency, open);
  const hasOpenPositions = (group.positionCount ?? 0) > 0;

  const registration = useAssetConfirmation();
  const submit = async (missingAsset: MissingAssetPolicy = "reject") => {
    setBusy(true);
    setError(null);
    try {
      if (group.code === DEFAULT_GROUP_CODE) {
        await setDefaultGroupCurrency(currency, missingAsset);
      } else {
        await setGroupCurrency(group.code, currency, missingAsset);
      }
      onDone();
    } catch (err) {
      if (
        missingAsset !== "reject" ||
        !registration.ask(err, currency, () => void submit("create"))
      )
        setError(errMessage(err));
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {registration.dialog}
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("editGroupCurrency.title")}</DialogTitle>
          <DialogDescription>
            {group.code === DEFAULT_GROUP_CODE
              ? t("editGroupCurrency.defaultDescription")
              : t("editGroupCurrency.description", { group: group.code })}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-y-4">
          {hasOpenPositions && (
            <p className="text-xs text-[var(--warn)]">
              {t("editGroupCurrency.blockedHint")}
            </p>
          )}
          <p className="text-xs text-[var(--warn)]">
            {t("editGroupCurrency.pnlResetHint")}
          </p>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="group-currency">
              {t("editGroupCurrency.currencyLabel")}
            </Label>
            <Autocomplete
              trim={true}
              id="group-currency"
              value={currency}
              onChange={setCurrency}
              suggestions={assetSuggestionResult.codes}
              disabled={busy}
              placeholder={t("assets:createAsset.codeLabel")}
              spellCheck={false}
              onClear={() => setCurrency("")}
              clearLabel={t("filters.clearField")}
            />
            <CodeSuggestionFailure
              kind="asset"
              failed={assetSuggestionResult.failed}
            />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("editGroupCurrency.cancel")}
          </Button>
          <Button size="sm" onClick={() => void submit()} disabled={busy}>
            {t("editGroupCurrency.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Edit account notes dialog
// ---------------------------------------------------------------------------

export function EditAccountNotesDialog({
  account,
  open,
  onOpenChange,
  onDone,
}: {
  account: Account | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: (updated: Account) => void;
}) {
  const { t } = useTranslation("accounts");
  const { setAccountNotes } = useOfficerApi();
  const [notes, setNotes] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    // Reseed the notes field from the edited account when the dialog opens.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    if (open) setNotes(account?.notes ?? "");
  }, [open, account]);

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setNotes("");
      setError(null);
    }
    onOpenChange(next);
  };

  const submit = async () => {
    if (!account) return;
    setBusy(true);
    setError(null);
    try {
      const updated = await setAccountNotes(account.code, notes);
      onOpenChange(false);
      setNotes("");
      onDone(updated);
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {t("editAccountNotes.titlePrefix")}{" "}
            <span className="nums text-accent">{account?.code}</span>
          </DialogTitle>
        </DialogHeader>
        <p className="text-xs text-muted-lt">
          {t("editAccountNotes.description")}
        </p>
        <div className="flex flex-col gap-y-2">
          <Label htmlFor="account-notes">
            {t("editAccountNotes.notesLabel")}
          </Label>
          <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_2rem]">
            <Textarea
              trim={true}
              id="account-notes"
              value={notes}
              autoFocus
              rows={4}
              onValueChange={(next) => setNotes(next)}
            />
            <ClearFieldButton
              label={t("filters.clearField")}
              onClick={() => setNotes("")}
              disabled={busy || notes.length === 0}
            />
          </div>
        </div>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <DialogFooter>
          <Button
            variant="outline"
            size="sm"
            onClick={() => onOpenChange(false)}
            disabled={busy}
          >
            {t("editAccountNotes.cancel")}
          </Button>
          <Button size="sm" onClick={() => void submit()} disabled={busy}>
            {t("editAccountNotes.submit")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Block details dialog
// ---------------------------------------------------------------------------

type BlockedDetailsTarget =
  | { kind: "account"; account: Account }
  | { kind: "group"; group: Group };

function blockedDetailsCode(target: BlockedDetailsTarget): string {
  return target.kind === "account" ? target.account.code : target.group.code;
}

function blockedDetailsReason(target: BlockedDetailsTarget): string {
  return target.kind === "account"
    ? target.account.blockReason
    : target.group.blockReason;
}

// The unblock addresses the target's own tier only. An account blocked solely
// through its group holds no block of its own, so there is nothing here to
// lift and the operator must unblock the group instead.
function unblockableTarget(target: BlockedDetailsTarget): boolean {
  return target.kind === "group" || target.account.accountBlocked;
}

// A group-sourced block is recorded in the group's rows, so a group target and
// an account blocked through its group both address the audit by the group
// handle; an account filter would select rows this block never wrote.
function blockedDetailsAuditGroup(
  target: BlockedDetailsTarget | null,
): string | null {
  if (target === null) return null;
  if (target.kind === "group") return target.group.code;
  return target.account.blockSource === "group" ? target.account.group : null;
}

export function BlockedDetailsDialog({
  target,
  current,
  open,
  onOpenChange,
  onUnblock,
}: {
  target: BlockedDetailsTarget | null;
  /** The target account as it is now, when the page still reads it. */
  current?: Account;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUnblock: (target: BlockedDetailsTarget) => void;
}) {
  const { t } = useTranslation("accounts");
  const features = useReferencePageFeatures();
  const can = useCan();
  const canAudit = can("audit.list.get");
  const { fetchAudit } = useOfficerApi();
  const navigate = useNavigate();
  const [entries, setEntries] = useState<AuditEntry[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!canAudit || !open || target === null) {
      return;
    }

    let cancelled = false;
    const code = blockedDetailsCode(target);

    const load = async () => {
      setBusy(true);
      setError(null);
      try {
        let next: AuditEntry[] = [];
        if (target.kind === "account") {
          const { account } = target;
          if (account.blockSource === "group") {
            // The block was never written on this account, so its own rows
            // cannot carry it; the group's rows are its only true record.
            next = await fetchAudit({
              group: account.group,
              actions: ["block_group"],
              limit: 3,
            });
          } else {
            next = await fetchAudit({
              account: code,
              actions: ["block"],
              limit: 1,
            });
            if (next.length === 0) {
              next = await fetchAudit({ account: code, limit: 3 });
            }
          }
        } else {
          // A group's rows are selected by the structured group handle. The
          // free-form detail text is not a handle: one group code can appear
          // inside another's detail, so matching it can show a different
          // group's block as this group's.
          next = await fetchAudit({
            group: code,
            actions: ["block_group"],
            limit: 3,
          });
          if (next.length === 0) {
            next = await fetchAudit({ group: code, limit: 3 });
          }
        }
        // No realm-wide fallback: rows that belong to another target are not
        // this block's record, and presenting them as one misattributes it.
        if (!cancelled) {
          setEntries(next.slice(0, 3));
        }
      } catch (err) {
        if (!cancelled) {
          setError(errMessage(err));
        }
      } finally {
        if (!cancelled) {
          setBusy(false);
        }
      }
    };

    void load();

    return () => {
      cancelled = true;
    };
  }, [canAudit, fetchAudit, open, target]);

  const changeOpen = (next: boolean) => {
    if (!next) {
      setEntries([]);
      setError(null);
      setBusy(false);
    }
    onOpenChange(next);
  };

  const targetAccount = target?.kind === "account" ? target.account : null;
  // The P&L may start again while the details are open.
  const pnlAccount = targetAccount && (current ?? targetAccount);
  const haltText = pnlAccount ? currentPnlHaltText(t, pnlAccount) : null;
  // A bound on unrealized P&L blocks the account without stopping its own P&L.
  const namesMissingQuotes =
    (pnlAccount?.pnlHaltReason === "missing_fx" ||
      targetAccount?.blockSource === "account") &&
    can("balances.list.get") &&
    can("market-data.list.get");
  const auditGroup = blockedDetailsAuditGroup(target);
  const auditAccount = target === null ? "" : blockedDetailsCode(target);
  const auditPath =
    auditGroup !== null
      ? `/audit?group=${encodeURIComponent(auditGroup)}&actions=block_group`
      : `/audit?account=${encodeURIComponent(auditAccount)}&actions=block`;

  return (
    <Dialog open={open} onOpenChange={changeOpen}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {target?.kind === "account"
              ? t("blockDetails.accountTitle")
              : t("blockDetails.groupTitle")}{" "}
            <span className="nums text-accent">
              {target === null ? "" : blockedDetailsCode(target)}
            </span>
          </DialogTitle>
          <DialogDescription>{t("blockDetails.description")}</DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-y-4">
          {/* "none" means the backend named no tier - against a build that
              predates blockSource every value degrades to it - so the section
              is dropped rather than claiming a tier it does not know. */}
          {targetAccount !== null && targetAccount.blockSource !== "none" && (
            <section className="flex flex-col gap-y-2">
              <p className="text-[0.6875rem] font-bold uppercase tracking-[0.07em] text-muted">
                {t("blockDetails.source")}
              </p>
              <p className="text-xs text-text">
                {targetAccount.blockSource === "group"
                  ? t("blockDetails.sourceGroup", {
                      group: targetAccount.group,
                    })
                  : t("blockDetails.sourceAccount")}
              </p>
              {targetAccount.blockSource === "account" &&
                targetAccount.groupBlocked && (
                  <p className="text-xs text-muted-lt">
                    {t("blockDetails.alsoGroupBlocked", {
                      group: targetAccount.group,
                    })}
                  </p>
                )}
            </section>
          )}

          <section className="flex flex-col gap-y-2">
            <p className="text-[0.6875rem] font-bold uppercase tracking-[0.07em] text-muted">
              {t("blockDetails.reason")}
            </p>
            <p className="max-h-40 overflow-auto whitespace-pre-wrap rounded-card border border-border bg-surface-2 p-3 text-xs text-text">
              {target === null
                ? ""
                : blockedDetailsReason(target) || t("blockDetails.noReason")}
            </p>
            {haltText !== null && (
              <div className="flex items-start justify-between gap-2">
                <p className="text-xs text-text">{haltText}</p>
                {/* The guide is about a missing quote, not the other stops. */}
                {pnlAccount?.pnlHaltReason === "missing_fx" && (
                  <VideoGuideButton video="missingQuote" />
                )}
              </div>
            )}
            {namesMissingQuotes && pnlAccount?.effectiveCurrency && (
              <HeldQuoteWarning
                currency={pnlAccount.effectiveCurrency}
                account={pnlAccount.code}
                describe={(pairs) => t("blockDetails.missingQuotes", { pairs })}
              />
            )}
          </section>

          {canAudit && (
            <section className="flex flex-col gap-y-2">
              <p className="text-[0.6875rem] font-bold uppercase tracking-[0.07em] text-muted">
                {t("blockDetails.audit")}
              </p>
              {busy ? (
                <p className="text-xs text-muted-lt">
                  {t("blockDetails.auditLoading")}
                </p>
              ) : error !== null ? (
                <ErrorBanner message={error} onDismiss={() => setError(null)} />
              ) : entries.length === 0 ? (
                <p className="text-xs text-muted-lt">
                  {t("blockDetails.noAudit")}
                </p>
              ) : (
                <div className="flex flex-col gap-y-2">
                  {entries.map((entry) => (
                    <div
                      key={entry.id}
                      className="rounded-card border border-border bg-surface-2 p-3 text-xs"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="nums text-muted-lt">
                          {formatDateTime(entry.at)}
                        </span>
                        <Badge variant="danger">
                          {auditActionLabel(entry.action)}
                        </Badge>
                        {entry.source && (
                          <Badge variant="neutral">
                            {sourceLabel(entry.source)}
                          </Badge>
                        )}
                      </div>
                      <p className="mt-2 text-text">
                        {auditDetailText(entry.detail) ||
                          t("blockDetails.noAuditDetail")}
                      </p>
                      {(entry.actorTitle || entry.actor) && (
                        <p className="mt-1 text-muted-lt">
                          {t("blockDetails.actor")}{" "}
                          {entry.actorTitle || entry.actor}
                        </p>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </section>
          )}
        </div>

        {/* No unblock is offered for a block this account does not hold, so
            the page has to say where the block actually lives. */}
        {targetAccount !== null && targetAccount.blockSource === "group" && (
          <p className="text-xs text-[var(--warn)]">
            {t("blockDetails.unblockGroupBlocked", {
              group: targetAccount.group,
            })}
          </p>
        )}

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={() => changeOpen(false)}>
            {t("blockDetails.close")}
          </Button>
          {features.hasPage("audit") && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                changeOpen(false);
                navigate(auditPath);
              }}
            >
              {t("blockDetails.openAudit")}
            </Button>
          )}
          {target !== null &&
            unblockableTarget(target) &&
            can(
              target.kind === "account"
                ? "accounts.unblock.post"
                : "groups.unblock.post",
            ) && (
              <Button
                size="sm"
                onClick={() => {
                  onUnblock(target);
                }}
              >
                <CircleCheck className="h-3.5 w-3.5" />
                {t("blockDetails.unblock")}
              </Button>
            )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Groups panel
// ---------------------------------------------------------------------------

// Sentinel code used internally to represent the "Default group" row.
const DEFAULT_GROUP_CODE = "";
const STATUS_COLUMN_CLASS = "accounts-status-cell w-px whitespace-nowrap";
const VENUE_ACCESS_COLUMN_CLASS = "w-[6rem]";

/** A list row's venue access as yes or no; a dash when the row carries none. */
function VenueAccessText({ access }: { access: boolean | undefined }) {
  const { t: tc } = useTranslation("common");
  if (access === undefined) {
    return <span className="text-xs text-muted-lt">{tc("value.none")}</span>;
  }
  return (
    <span className={cn("text-xs", access ? "text-text" : "text-muted-lt")}>
      {access ? tc("value.yes") : tc("value.no")}
    </span>
  );
}

// Notes wrap to a few lines when the density mode leaves vertical room, and
// stay single-line (truncated) in the terminal/dense mode.
const NOTES_CLAMP_LINES: Record<DensityMode, number> = {
  comfortable: 3,
  compact: 2,
  terminal: 1,
};

function NotesText({ text }: { text: string }) {
  const { density } = useDisplayPreferences();
  const lines = NOTES_CLAMP_LINES[density];
  if (lines <= 1) {
    return <span className="truncate">{text}</span>;
  }
  const style: CSSProperties = {
    display: "-webkit-box",
    WebkitLineClamp: lines,
    WebkitBoxOrient: "vertical",
    overflow: "hidden",
  };
  return (
    <span className="min-w-0" style={style}>
      {text}
    </span>
  );
}

type GroupRow =
  | {
      kind: "default";
      group: Group;
      memberCount: number;
      positionCount: number;
    }
  | { kind: "real"; group: Group; memberCount: number; positionCount: number };
type RealGroupRow = Extract<GroupRow, { kind: "real" }>;

function groupDisplayTitle(group: Group): string {
  return group.title;
}

function groupDisplayName(group: Group): string {
  return group.title !== "" ? group.title : group.code;
}

function CurrencyCell({
  currency,
  title,
  origin,
  originTitle,
  editTitle,
  noneLabel,
  editRoute,
  onEdit,
}: {
  currency: string;
  title: string;
  origin?: string;
  originTitle?: string;
  editTitle: string;
  noneLabel?: string;
  /** The route the edit calls; the button shows only when it is allowed. */
  editRoute: RouteId;
  onEdit?: () => void;
}) {
  const can = useCan();
  return (
    <div className="flex min-w-0 items-center gap-1" title={title}>
      <span
        className={cn(
          "nums min-w-0 truncate text-xs",
          currency === "" ? "italic text-muted" : "text-muted-lt",
        )}
        aria-label={currency === "" ? noneLabel : undefined}
      >
        {currencyText(currency)}
      </span>
      {origin && origin !== "account" && (
        <span className="inline-flex shrink-0" title={originTitle}>
          <AccountCurrencyOriginIcon origin={origin} />
        </span>
      )}
      {onEdit && can(editRoute) && (
        <EditButton
          size={28}
          style={{ marginLeft: "auto" }}
          onClick={onEdit}
          title={editTitle}
        />
      )}
    </div>
  );
}

function AccountCurrencyOriginIcon({ origin }: { origin?: string }) {
  if (origin === "group") {
    return (
      <Users aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted" />
    );
  }
  if (origin === "default") {
    return (
      <Globe2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted" />
    );
  }
  return null;
}

function GroupsPanel({
  groupRows,
  selectedGroupCode,
  activeSort,
  activeOrder,
  onSelect,
  onSortChange,
  onEdit,
  onEditCurrency,
  onEditNotes,
  onBlock,
  onUnblock,
  onShowBlockDetails,
  onVenueAccess,
  onDelete,
  showVenueAccess,
}: {
  groupRows: GroupRow[];
  selectedGroupCode: string | null;
  activeSort?: string;
  activeOrder?: SortOrder;
  /** Shows the venue access column; true once a trading connection exists. */
  showVenueAccess: boolean;
  onSelect: (code: string | null) => void;
  onSortChange: (sort?: string, order?: SortOrder) => void;
  onEdit: (group: Group) => void;
  onEditCurrency: (group: Group) => void;
  onEditNotes: (group: Group) => void;
  onBlock: (group: Group) => void;
  onUnblock: (group: Group) => void;
  onShowBlockDetails: (group: Group) => void;
  onVenueAccess: (group: Group) => void;
  onDelete: (group: Group) => void;
}) {
  const features = useReferencePageFeatures();
  const can = useCan();
  const { t } = useTranslation("accounts");
  const { t: tc } = useTranslation("common");
  return (
    <Table className={showVenueAccess ? "min-w-[63rem]" : "min-w-[58rem]"}>
      <colgroup>
        <col className="w-[14rem]" />
        <col className="w-[5rem]" />
        <col className="w-[2.5rem]" />
        <col className="w-[7rem]" />
        {showVenueAccess && <col className={VENUE_ACCESS_COLUMN_CLASS} />}
        <col className={STATUS_COLUMN_CLASS} />
        <col />
        <col className="w-[10.75rem]" />
      </colgroup>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead className="w-[14rem]">
            <SortableHeader
              field="code"
              label={t("groups.columns.group")}
              description={t("groups.columnDescriptions.group")}
              direction={sortDirection(activeSort, activeOrder, "code")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead className="w-[5rem]">
            <ColumnHeader description={t("groups.columnDescriptions.accounts")}>
              {t("groups.columns.accounts")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[2.5rem]">
            <ColumnHeader
              description={t("groups.columnDescriptions.positions")}
            >
              {t("groups.columns.positions")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[7rem]">
            <ColumnHeader description={t("groups.columnDescriptions.currency")}>
              {t("groups.columns.currency")}
            </ColumnHeader>
          </TableHead>
          {showVenueAccess && (
            <TableHead className={VENUE_ACCESS_COLUMN_CLASS}>
              <SortableHeader
                field="venueAccess"
                label={t("groups.columns.venueAccess")}
                description={t("groups.columnDescriptions.venueAccess")}
                direction={sortDirection(
                  activeSort,
                  activeOrder,
                  "venueAccess",
                )}
                onSort={(field, next) =>
                  onSortChange(
                    next === "none" ? undefined : field,
                    next === "none" ? undefined : next,
                  )
                }
              />
            </TableHead>
          )}
          <TableHead className={STATUS_COLUMN_CLASS}>
            <SortableHeader
              field="status"
              label={t("groups.columns.status")}
              description={t("groups.columnDescriptions.status")}
              direction={sortDirection(activeSort, activeOrder, "status")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("groups.columnDescriptions.notes")}>
              {t("groups.columns.notes")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[10.75rem] text-right">
            <ColumnHeader
              align="right"
              description={t("groups.columnDescriptions.actions")}
            >
              {t("groups.columns.actions")}
            </ColumnHeader>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {groupRows.map((row) => {
          const code =
            row.kind === "default" ? DEFAULT_GROUP_CODE : row.group.code;
          const isSelected = selectedGroupCode === code;
          const isBlocked = row.kind === "real" && row.group.blocked;
          const title = row.kind === "real" ? groupDisplayTitle(row.group) : "";
          return (
            <TableRow
              key={code === DEFAULT_GROUP_CODE ? "__default__" : code}
              tone={isBlocked ? "danger" : undefined}
              className={isSelected ? "ring-1 ring-inset ring-ring" : undefined}
            >
              <TableCell className="w-[14rem] font-medium">
                {row.kind === "default" ? (
                  <span className="text-muted-lt italic">
                    {t("groups.defaultGroup")}
                  </span>
                ) : (
                  <div className="flex items-start gap-1">
                    <span className="flex min-w-0 flex-col">
                      {title !== "" && (
                        <span className="nums truncate">{title}</span>
                      )}
                      {title !== "" && (
                        <IdCell
                          value={row.group.code}
                          copyTitle={tc("rowActions.copyIdTitle", {
                            entity: row.group.code,
                          })}
                          copiedTitle={tc("rowActions.copiedId")}
                          gap={4}
                        >
                          <span className="text-[0.6875rem] text-muted-lt">
                            {row.group.code}
                          </span>
                        </IdCell>
                      )}
                      {title === "" && (
                        <IdCell
                          value={row.group.code}
                          copyTitle={tc("rowActions.copyIdTitle", {
                            entity: row.group.code,
                          })}
                          copiedTitle={tc("rowActions.copiedId")}
                          gap={4}
                        />
                      )}
                    </span>
                    <span className="ml-auto flex shrink-0 items-center">
                      {can("groups.update.put") && (
                        <EditButton
                          size={28}
                          onClick={() => onEdit(row.group)}
                          title={t("groups.actions.editTitle")}
                        />
                      )}
                    </span>
                  </div>
                )}
              </TableCell>

              <TableCell className="w-[5rem] text-xs text-muted-lt">
                {row.memberCount}
              </TableCell>

              <TableCell className="w-[2.5rem] text-xs text-muted-lt">
                <span className="nums">{row.positionCount}</span>
              </TableCell>

              <TableCell className="w-[7rem]">
                <CurrencyCell
                  currency={row.group.currency ?? ""}
                  title={t("groups.currencyCell.title")}
                  editTitle={t("groups.actions.editCurrencyTitle")}
                  editRoute={
                    row.kind === "default"
                      ? "groups.default.currency.put"
                      : "groups.currency.put"
                  }
                  onEdit={() => onEditCurrency(row.group)}
                />
              </TableCell>

              {showVenueAccess && (
                <TableCell className={VENUE_ACCESS_COLUMN_CLASS}>
                  <VenueAccessText access={row.group.venueAccess} />
                </TableCell>
              )}

              <TableCell
                className={STATUS_COLUMN_CLASS}
                title={
                  row.kind === "real"
                    ? row.group.blockReason || undefined
                    : undefined
                }
              >
                <div className="flex items-center gap-1">
                  {row.kind === "real" && row.group.blocked ? (
                    <Badge variant="danger" className="shrink-0">
                      <StatusDot tone="danger" />
                      {t("groups.status.blocked")}
                    </Badge>
                  ) : (
                    <Badge variant="ok" className="shrink-0">
                      <StatusDot tone="ok" />
                      {t("groups.status.active")}
                    </Badge>
                  )}
                  {row.kind === "real" && (
                    <div className="accounts-status-action-area">
                      {row.group.blocked && (
                        <ActionButton
                          icon="view"
                          size={28}
                          title={t("groups.actions.viewBlockDetails")}
                          onClick={() => onShowBlockDetails(row.group)}
                        />
                      )}
                      {can(
                        row.group.blocked
                          ? "groups.unblock.post"
                          : "groups.block.post",
                      ) && (
                        <ActionButton
                          icon={row.group.blocked ? "check" : "block"}
                          size={28}
                          title={
                            row.group.blocked
                              ? t("groups.actions.unblock")
                              : t("groups.actions.block")
                          }
                          onClick={() => {
                            if (row.group.blocked) {
                              onUnblock(row.group);
                            } else {
                              onBlock(row.group);
                            }
                          }}
                          danger={!row.group.blocked}
                        />
                      )}
                    </div>
                  )}
                </div>
              </TableCell>

              <TableCell
                className="text-xs text-muted-lt"
                title={
                  row.kind === "real" ? row.group.notes || undefined : undefined
                }
              >
                {row.kind === "real" ? (
                  <div className="flex min-w-0 items-start gap-1">
                    <NotesText text={row.group.notes || "-"} />
                    {can("groups.notes.put") && (
                      <EditButton
                        size={28}
                        style={{ marginLeft: "auto" }}
                        onClick={() => onEditNotes(row.group)}
                        title={t("groups.actions.editNotesTitle")}
                      />
                    )}
                  </div>
                ) : (
                  <span className="italic">{t("groups.defaultGroupNote")}</span>
                )}
              </TableCell>

              <TableCell className="w-[10.75rem] text-right">
                {row.kind === "default" ? (
                  <RowActions>
                    {can("accounts.list.get") && (
                      <FilterByButton
                        title={tc("rowActions.filterByTitle", {
                          field: t("groups.defaultGroup"),
                        })}
                        href={absoluteAppUrl("/accounts?group=")}
                        onClick={() => onSelect(DEFAULT_GROUP_CODE)}
                      />
                    )}
                    {can("accounts.list.get") && (
                      <ShareLinkButton
                        href={absoluteAppUrl("/accounts?group=")}
                        title={tc("rowActions.shareTitle", {
                          entity: t("groups.defaultGroup"),
                        })}
                        copiedTitle={tc("rowActions.copiedLink")}
                      />
                    )}
                  </RowActions>
                ) : (
                  <RowActions>
                    {can("accounts.list.get") && (
                      <FilterByButton
                        title={tc("rowActions.filterByTitle", {
                          field: row.group.code,
                        })}
                        href={absoluteAppUrl(
                          `/accounts?group=${encodeURIComponent(row.group.code)}`,
                        )}
                        onClick={() => onSelect(code)}
                      />
                    )}
                    {can("accounts.list.get") && (
                      <ShareLinkButton
                        href={absoluteAppUrl(
                          `/accounts?group=${encodeURIComponent(row.group.code)}`,
                        )}
                        title={tc("rowActions.shareTitle", {
                          entity: row.group.code,
                        })}
                        copiedTitle={tc("rowActions.copiedLink")}
                      />
                    )}
                    {features.trading &&
                      can("trading.list.get") &&
                      canOfferVenueAccess("group", can) && (
                        <VenueAccessButton
                          title={t("venueAccessTitle")}
                          onClick={() => onVenueAccess(row.group)}
                        />
                      )}
                    {can("groups.delete") && (
                      <DeleteButton
                        title={tc("rowActions.deleteTitle", {
                          entity: row.group.code,
                        })}
                        onClick={() => onDelete(row.group)}
                      />
                    )}
                  </RowActions>
                )}
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}

// ---------------------------------------------------------------------------
// Accounts table
// ---------------------------------------------------------------------------

export function AccountsTable({
  accounts,
  activeSort,
  activeOrder,
  selectedGroupCode,
  groupsByCode,
  onSortChange,
  onEditAccount,
  onResetPnl,
  onAssignGroup,
  onEditCurrency,
  onEditNotes,
  onBlock,
  onUnblock,
  onShowBlockDetails,
  onOpenPositions,
  onOpenTrading,
  onOpenPolicies,
  onOpenHistory,
  onFilterGroup,
  onVenueAccess,
  onDelete,
  showVenueAccess,
  trading,
}: {
  accounts: Account[];
  activeSort?: string;
  activeOrder?: SortOrder;
  /** Shows the venue access column; true once a trading connection exists. */
  showVenueAccess: boolean;
  trading: PollingResult<TradingSnapshot>;
  selectedGroupCode: string | null;
  groupsByCode: Map<string, Group>;
  onSortChange?: (sort?: string, order?: SortOrder) => void;
  onEditAccount: (account: Account) => void;
  onResetPnl?: (account: Account) => void;
  onAssignGroup: (account: Account) => void;
  onEditCurrency: (account: Account) => void;
  onEditNotes: (account: Account) => void;
  onBlock: (account: Account) => void;
  onUnblock: (account: Account) => void;
  onShowBlockDetails: (account: Account) => void;
  onOpenPositions: (account: Account) => void;
  onOpenTrading: (account: Account) => void;
  onOpenPolicies: (account: Account) => void;
  onOpenHistory: (account: Account) => void;
  onFilterGroup: (group: string) => void;
  onVenueAccess: (account: Account) => void;
  onDelete: (account: Account) => void;
}) {
  const { t } = useTranslation("accounts");
  const features = useReferencePageFeatures();
  const can = useCan();
  const showTrading = features.trading && can("trading.list.get");
  const { t: tc } = useTranslation("common");
  const { decimals } = useDisplayPreferences();
  const managementUnavailable = !accountScope().showsAccounts;
  const managementTitle = (title: string) =>
    managementUnavailable
      ? `${title}: ${t("accounts.actions.managementUnavailable")}`
      : title;
  const header = (field: string, label: string, description: string) =>
    onSortChange !== undefined &&
    (field !== "venueAccess" || showVenueAccess) ? (
      <SortableHeader
        field={field}
        label={label}
        description={description}
        direction={sortDirection(activeSort, activeOrder, field)}
        onSort={(key, next) =>
          onSortChange(
            next === "none" ? undefined : key,
            next === "none" ? undefined : next,
          )
        }
      />
    ) : (
      <ColumnHeader description={description}>{label}</ColumnHeader>
    );
  const currencyOriginTitle = (account: Account): string | undefined => {
    if (account.currencyOrigin !== "group") {
      return account.currencyOrigin
        ? t(`accounts.currencyCell.origins.${account.currencyOrigin}`)
        : undefined;
    }
    const group = groupsByCode.get(account.group);
    return t("accounts.currencyCell.origins.groupNamed", {
      group: group ? groupDisplayName(group) : account.group,
    });
  };

  return (
    // Page content is capped at 72rem. Just under that viewport width the
    // comfortable density's extra page padding and a classic scrollbar take
    // about 25px more, so the venue column's floor sits 2rem below the cap.
    // The columns' own minimum widths can still exceed it.
    <Table className={showVenueAccess ? "min-w-[70rem]" : "min-w-[68rem]"}>
      <colgroup>
        <col className="w-[13rem]" />
        <col className="w-[9rem]" />
        <col className="w-[7rem]" />
        <col className="w-[6rem]" />
        <col className="w-[5rem]" />
        {showTrading && <col className={VENUE_ACCESS_COLUMN_CLASS} />}
        <col className={STATUS_COLUMN_CLASS} />
        <col />
        <col className="w-[10.75rem]" />
      </colgroup>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead className="w-[13rem]">
            {header(
              "code",
              t("accounts.columns.account"),
              t("accounts.columnDescriptions.account"),
            )}
          </TableHead>
          <TableHead className="w-[9rem]">
            {header(
              "group",
              t("accounts.columns.group"),
              t("accounts.columnDescriptions.group"),
            )}
          </TableHead>
          <TableHead className="w-[7rem]">
            <ColumnHeader
              description={t("accounts.columnDescriptions.currency")}
            >
              {t("accounts.columns.currency")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[6rem] text-right">
            <ColumnHeader
              align="right"
              description={t("accounts.columnDescriptions.pnl")}
            >
              {t("accounts.columns.pnl")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[5rem]">
            {header(
              "positionCount",
              t("accounts.columns.positions"),
              t("accounts.columnDescriptions.positions"),
            )}
          </TableHead>
          {showTrading && (
            <TableHead className={VENUE_ACCESS_COLUMN_CLASS}>
              {header(
                "venueAccess",
                t("accounts.columns.venueAccess"),
                t("accounts.columnDescriptions.venueAccess"),
              )}
            </TableHead>
          )}
          <TableHead className={STATUS_COLUMN_CLASS}>
            {header(
              "status",
              t("accounts.columns.status"),
              t("accounts.columnDescriptions.status"),
            )}
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("accounts.columnDescriptions.notes")}>
              {t("accounts.columns.notes")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[10.75rem] text-right">
            <ColumnHeader
              align="right"
              description={t("accounts.columnDescriptions.actions")}
            >
              {t("accounts.columns.actions")}
            </ColumnHeader>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {accounts.map((account) => {
          const title = account.title;
          const active = account.status === "active";
          return (
            <TableRow
              key={account.code}
              tone={account.blocked ? "danger" : undefined}
            >
              <TableCell className="w-[13rem] font-medium">
                <div className="flex items-start gap-1">
                  <span className="flex min-w-0 flex-col">
                    <span className="nums truncate">{title}</span>
                    {title !== account.code && (
                      <IdCell
                        value={account.code}
                        copyTitle={tc("rowActions.copyIdTitle", {
                          entity: account.code,
                        })}
                        copiedTitle={tc("rowActions.copiedId")}
                        gap={4}
                      >
                        <span className="text-[0.6875rem] text-muted-lt">
                          {account.code}
                        </span>
                      </IdCell>
                    )}
                    {title === account.code && (
                      <IdCell
                        value={account.code}
                        copyTitle={tc("rowActions.copyIdTitle", {
                          entity: account.code,
                        })}
                        copiedTitle={tc("rowActions.copiedId")}
                        gap={4}
                      />
                    )}
                  </span>
                  <span className="ml-auto flex shrink-0 items-center">
                    {active && can("accounts.update.put") && (
                      <EditButton
                        size={28}
                        onClick={() => onEditAccount(account)}
                        disabled={managementUnavailable}
                        title={managementTitle(t("accounts.actions.editTitle"))}
                      />
                    )}
                  </span>
                </div>
              </TableCell>

              <TableCell className="w-[9rem]">
                <div className="flex min-w-0 items-center gap-1">
                  <span
                    className={cn(
                      "nums min-w-0 truncate text-xs",
                      selectedGroupCode === account.group
                        ? "text-accent"
                        : "text-muted-lt",
                    )}
                  >
                    {account.group ? (
                      account.group
                    ) : (
                      <span className="italic">
                        {t("accounts.groupCell.noGroup")}
                      </span>
                    )}
                  </span>
                  <span className="ml-auto flex shrink-0 items-center">
                    {accountScope().showsAccounts &&
                      account.group &&
                      selectedGroupCode !== account.group && (
                        <FilterByButton
                          size={28}
                          title={tc("rowActions.filterByTitle", {
                            field: account.group,
                          })}
                          href={absoluteAppUrl(
                            `/accounts?group=${encodeURIComponent(account.group)}`,
                          )}
                          onClick={() => onFilterGroup(account.group)}
                        />
                      )}
                    {active && can("accounts.group.put") && (
                      <EditButton
                        size={28}
                        onClick={() => onAssignGroup(account)}
                        disabled={managementUnavailable}
                        title={managementTitle(
                          t("accounts.groupCell.editTitle"),
                        )}
                      />
                    )}
                  </span>
                </div>
              </TableCell>

              <TableCell className="w-[7rem]">
                <CurrencyCell
                  currency={account.effectiveCurrency ?? ""}
                  title={t("accounts.currencyCell.title")}
                  origin={account.currencyOrigin}
                  originTitle={currencyOriginTitle(account)}
                  editTitle={t("accounts.actions.editCurrencyTitle")}
                  editRoute="accounts.currency.put"
                  noneLabel={t("accounts.currencyCell.none")}
                  onEdit={active ? () => onEditCurrency(account) : undefined}
                />
              </TableCell>

              <TableCell
                className={cn(
                  "w-[6rem] nums text-right text-xs",
                  accountPnlClass(account.pnl),
                )}
              >
                <AccountRealizedPnl
                  account={account}
                  decimals={decimals}
                  onReset={
                    active && onResetPnl ? () => onResetPnl(account) : undefined
                  }
                />
              </TableCell>

              <TableCell className="w-[5rem] text-xs text-muted-lt">
                <div className="flex items-center gap-1">
                  <span className="nums">{account.positionCount ?? 0}</span>
                  <span className="ml-auto flex shrink-0">
                    {features.hasPage("positions") && (
                      <PositionsButton
                        title={t("accounts.links.positions")}
                        href={absoluteAppUrl(
                          `/positions?account=${encodeURIComponent(account.code)}`,
                        )}
                        onClick={() => onOpenPositions(account)}
                      />
                    )}
                  </span>
                </div>
              </TableCell>

              {showTrading && (
                <TableCell className={VENUE_ACCESS_COLUMN_CLASS}>
                  <AccountVenueAccess
                    account={account.code}
                    group={account.group}
                    snapshot={
                      trading.load.state === "ready" ? trading.load.data : null
                    }
                    onOpen={() => onVenueAccess(account)}
                  />
                </TableCell>
              )}

              <TableCell
                className={STATUS_COLUMN_CLASS}
                title={account.blockReason || undefined}
              >
                <div className="flex items-center gap-1">
                  <AccountStatusBadge
                    status={account.status}
                    blocked={account.blocked}
                  />
                  <div className="accounts-status-action-area">
                    {account.blocked && (
                      <ActionButton
                        icon="view"
                        size={28}
                        onClick={() => onShowBlockDetails(account)}
                        title={t("accounts.actions.viewBlockDetails")}
                      />
                    )}
                    {/* The tiers are independent, so the action follows
                          the account's own block: an account held down only
                          by its group still needs a Block of its own. */}
                    {can(
                      account.accountBlocked
                        ? "accounts.unblock.post"
                        : "accounts.block.post",
                    ) &&
                      (account.accountBlocked ? (
                        <ActionButton
                          icon="check"
                          size={28}
                          onClick={() => onUnblock(account)}
                          title={t("accounts.actions.unblock")}
                        />
                      ) : (
                        <ActionButton
                          icon="block"
                          size={28}
                          onClick={() => onBlock(account)}
                          title={t("accounts.actions.block")}
                          danger
                        />
                      ))}
                  </div>
                </div>
              </TableCell>

              <TableCell
                className="text-xs text-muted-lt"
                title={account.notes || undefined}
              >
                <div className="flex min-w-0 items-start gap-1">
                  <NotesText text={account.notes || "-"} />
                  {can("accounts.notes.put") && (
                    <EditButton
                      size={28}
                      style={{ marginLeft: "auto" }}
                      onClick={() => onEditNotes(account)}
                      title={t("accounts.actions.editNotesTitle")}
                    />
                  )}
                </div>
              </TableCell>

              <TableCell className="w-[10.75rem] text-right">
                <RowActions>
                  {features.hasPage("orders") && (
                    <TradingButton
                      title={t("accounts.links.trading")}
                      href={absoluteAppUrl(
                        `/trading?account=${encodeURIComponent(account.code)}`,
                      )}
                      onClick={() => onOpenTrading(account)}
                    />
                  )}
                  {features.hasPage("policies") && (
                    <PoliciesButton
                      title={t("accounts.links.policies")}
                      href={absoluteAppUrl(
                        `/policies?account=${encodeURIComponent(account.code)}`,
                      )}
                      onClick={() => onOpenPolicies(account)}
                    />
                  )}
                  {features.hasPage("audit") && (
                    <HistoryButton
                      title={t("accounts.links.audit")}
                      href={absoluteAppUrl(
                        `/audit?account=${encodeURIComponent(account.code)}`,
                      )}
                      onClick={() => onOpenHistory(account)}
                    />
                  )}
                  {can("accounts.delete") && (
                    <DeleteButton
                      disabled={managementUnavailable}
                      title={managementTitle(
                        tc("rowActions.deleteTitle", {
                          entity: account.code,
                        }),
                      )}
                      onClick={() => onDelete(account)}
                    />
                  )}
                </RowActions>
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}

// ---------------------------------------------------------------------------
// Page
// ---------------------------------------------------------------------------

export function Accounts() {
  const [params] = useSearchParams();
  return <AccountsPage key={params.toString()} />;
}

function AccountsPage() {
  const features = useReferencePageFeatures();
  const can = useCan();
  const tabAllowed = {
    accounts: can("accounts.list.get"),
    groups: can("groups.list.get"),
    settings: features.settings && hasAccountSettings(can),
  };
  const allowedTabs = ACCOUNTS_TABS.filter((tabId) => tabAllowed[tabId]);
  const { t } = useTranslation("accounts");
  const { fetchAccounts, fetchGroups } = useOfficerApi();
  const resetSupported = features.resetPnl && accountScope().accountPnlReset;
  const [resetTarget, setResetTarget] = useState<Account | null>(null);
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const globalAccountFilter = useGlobalAccountFilter();
  // One trading snapshot for the venue column and filter field, the delete
  // warnings and the access dialog. Both venue controls show only once a
  // trading connection exists.
  const trading = useTrading(features.trading && can("trading.list.get"));
  const { labels: venueLabels, connections: venueConnections } =
    useVenueConnectionLabels(
      trading.load.state === "ready" ? trading.load.data : null,
    );
  const showVenueAccess = venueLabels !== undefined;
  // A shared deep link seeds the initial filter set for the active tab (defaults
  // to accounts); the operator owns it thereafter.
  // With no allowed tab there is none: no list is shown or requested.
  const link = useLinkFilters(searchParams, (reader) => {
    const requested = reader.one("tab", ACCOUNTS_TABS, null);
    const tab =
      requested !== null && requested !== "settings" && tabAllowed[requested]
        ? requested
        : (allowedTabs[0] ?? null);
    return {
      tab,
      status: reader.one("status", ["active", "blocked", "all"], "all"),
      codeMatch: reader.one("codeMatch", TEXT_MATCH_MODES, "contains"),
      sort: reader.sort(tab === "groups" ? GROUP_SORT_KEYS : ACCOUNT_SORT_KEYS),
      advanced: advancedFromParams(searchParams, reader),
    };
  });
  function fixAdvanced(
    current: AdvancedListFilters,
    next: AdvancedListFilters,
  ) {
    if (current.positionMode !== next.positionMode)
      link.fix(advancedParams.position);
    if (current.accountMode !== next.accountMode)
      link.fix(advancedParams.account);
    if (
      current.notesMatch !== next.notesMatch ||
      (current.notes && !next.notes)
    )
      link.fix(advancedParams.notes);
    if (
      current.blockReasonMatch !== next.blockReasonMatch ||
      (current.blockReason && !next.blockReason)
    )
      link.fix(advancedParams.blockReason);
  }
  const initialTab = link.tab;
  const seedAccounts = initialTab === "accounts";
  const seedGroups = initialTab === "groups";
  // The legacy `?group=<code>` link seeds the exact-group filter on the accounts
  // tab, matching the "filter by group" action.
  const [selectedGroupCode, setSelectedGroupCode] = useState<string | null>(
    () => (seedAccounts ? textParam(searchParams.get("group")) : null),
  );
  const [accountCode, setAccountCode] = useState(
    seedAccounts
      ? globalAccountFilter.account || textParam(searchParams.get("code")) || ""
      : "",
  );
  const [accountCodeMatch, setAccountCodeMatch] = useState<TextMatchMode>(() =>
    seedAccounts ? link.codeMatch : "contains",
  );
  const [accountStatus, setAccountStatus] = useState<StatusListFilter>(() =>
    seedAccounts ? link.status : "all",
  );
  const [accountSort, setAccountSort] = useState<{
    sort?: string;
    order?: SortOrder;
  }>(() => (seedAccounts ? link.sort : {}));
  const initialAdvanced: AdvancedListFilters = {
    ...link.advanced,
    notesMatch: link.invalid("notesMatch")
      ? undefined
      : link.advanced.notesMatch,
    blockReasonMatch: link.invalid("blockReasonMatch")
      ? undefined
      : link.advanced.blockReasonMatch,
  };
  const initialAccountAdvanced = seedAccounts
    ? initialAdvanced
    : DEFAULT_ADVANCED_FILTERS;
  const [accountAdvancedDraft, setAccountAdvancedDraft] =
    useState<AdvancedListFilters>(initialAccountAdvanced);
  const [accountAdvanced, setAccountAdvanced] = useState<AdvancedListFilters>(
    initialAccountAdvanced,
  );
  const [accountAdvancedOpen, setAccountAdvancedOpen] = useState(false);
  const [accountGroupSearch, setAccountGroupSearch] = useState("");
  const accountGroupSearchRef = useRef(accountGroupSearch);
  const [groupCode, setGroupCode] = useState(
    seedGroups ? (textParam(searchParams.get("code")) ?? "") : "",
  );
  const [groupCodeMatch, setGroupCodeMatch] = useState<TextMatchMode>(() =>
    seedGroups ? link.codeMatch : "contains",
  );
  const [groupStatus, setGroupStatus] = useState<StatusListFilter>(() =>
    seedGroups ? link.status : "all",
  );
  const [groupSort, setGroupSort] = useState<{
    sort?: string;
    order?: SortOrder;
  }>(() => (seedGroups ? link.sort : {}));
  const initialGroupAdvanced = seedGroups
    ? initialAdvanced
    : DEFAULT_ADVANCED_FILTERS;
  const [groupAdvancedDraft, setGroupAdvancedDraft] =
    useState<AdvancedListFilters>(initialGroupAdvanced);
  const [groupAdvanced, setGroupAdvanced] =
    useState<AdvancedListFilters>(initialGroupAdvanced);
  const [groupAdvancedOpen, setGroupAdvancedOpen] = useState(false);
  const debouncedAccountCode = useDebouncedFilter(accountCode);
  const debouncedAccountGroupSearch = useDebouncedFilter(accountGroupSearch);
  const debouncedGroupCode = useDebouncedFilter(groupCode);
  const [accountCodeSuggestions, setAccountCodeSuggestions] = useState<
    string[]
  >([]);
  const [accountGroupSuggestions, setAccountGroupSuggestions] = useState<
    string[]
  >([]);
  const [groupCodeSuggestions, setGroupCodeSuggestions] = useState<string[]>(
    [],
  );
  const visibleAccountCodeSuggestions =
    debouncedAccountCode === "" ? [] : accountCodeSuggestions;
  const visibleAccountGroupSuggestions =
    debouncedAccountGroupSearch === "" ? [] : accountGroupSuggestions;
  const visibleGroupCodeSuggestions =
    debouncedGroupCode === "" ? [] : groupCodeSuggestions;

  useEffect(() => {
    const query = debouncedAccountCode;
    if (!tabAllowed.accounts || query === "") {
      return;
    }
    const controller = new AbortController();
    void fetchAccounts(
      {
        code: query,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((items) =>
        setAccountCodeSuggestions(items.map((account) => account.code)),
      )
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setAccountCodeSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [tabAllowed.accounts, debouncedAccountCode, fetchAccounts]);

  useEffect(() => {
    const query = debouncedAccountGroupSearch;
    if (!tabAllowed.groups || query === "") {
      return;
    }
    const controller = new AbortController();
    void fetchGroups(
      {
        code: query,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((items) => {
        const suggestions = items
          .map((group) => group.code)
          .filter((code) => code !== DEFAULT_GROUP_CODE);
        setAccountGroupSuggestions(suggestions);
        const exact = accountGroupSearchRef.current;
        if (exact !== "" && suggestions.includes(exact)) {
          setSelectedGroupCode(exact);
        }
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setAccountGroupSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [tabAllowed.groups, debouncedAccountGroupSearch, fetchGroups]);

  useEffect(() => {
    const query = debouncedGroupCode;
    if (!tabAllowed.groups || query === "") {
      return;
    }
    const controller = new AbortController();
    void fetchGroups(
      {
        code: query,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((items) =>
        setGroupCodeSuggestions(
          items
            .map((group) => group.code)
            .filter((code) => code !== DEFAULT_GROUP_CODE),
        ),
      )
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setGroupCodeSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [tabAllowed.groups, debouncedGroupCode, fetchGroups]);

  const accountFilters = useMemo<AccountListFilters>(() => {
    const blockReason = accountAdvanced.blockReason || undefined;
    const filters: AccountListFilters = {
      code: debouncedAccountCode || undefined,
      codeMatch: accountCodeMatch,
      status: accountStatus,
      ...positionCountQuery(accountAdvanced),
    };
    if (blockReason !== undefined) {
      filters.blockReason = blockReason;
      if (accountAdvanced.blockReasonMatch)
        filters.blockReasonMatch = accountAdvanced.blockReasonMatch;
    }
    if (selectedGroupCode !== null) {
      filters.group = selectedGroupCode;
    }
    if (accountAdvanced.venue !== "") {
      filters.venue = accountAdvanced.venue;
    }
    return filters;
  }, [
    accountAdvanced,
    accountCodeMatch,
    accountStatus,
    debouncedAccountCode,
    selectedGroupCode,
  ]);
  const groupFilters = useMemo<GroupListFilters>(() => {
    const notes = groupAdvanced.notes || undefined;
    const blockReason = groupAdvanced.blockReason || undefined;
    const filters: GroupListFilters = {
      code: debouncedGroupCode || undefined,
      codeMatch: groupCodeMatch,
      status: groupStatus,
      ...positionCountQuery(groupAdvanced),
      ...accountCountQuery(groupAdvanced),
    };
    if (notes !== undefined) {
      filters.notes = notes;
      if (groupAdvanced.notesMatch)
        filters.notesMatch = groupAdvanced.notesMatch;
    }
    if (blockReason !== undefined) {
      filters.blockReason = blockReason;
      if (groupAdvanced.blockReasonMatch)
        filters.blockReasonMatch = groupAdvanced.blockReasonMatch;
    }
    if (groupAdvanced.venue !== "") {
      filters.venue = groupAdvanced.venue;
    }
    return filters;
  }, [debouncedGroupCode, groupAdvanced, groupCodeMatch, groupStatus]);
  // The group is kept apart so an empty group alone keeps its own hint.
  const accountsUnfilteredButGroup =
    accountFilters.code === undefined &&
    accountFilters.status === "all" &&
    accountFilters.positionCountMode === undefined &&
    accountFilters.blockReason === undefined &&
    accountFilters.venue === undefined;
  const accountsUnfiltered =
    accountsUnfilteredButGroup && accountFilters.group === undefined;
  const groupsUnfiltered =
    groupFilters.code === undefined &&
    groupFilters.status === "all" &&
    groupFilters.positionCountMode === undefined &&
    groupFilters.accountCountMode === undefined &&
    groupFilters.notes === undefined &&
    groupFilters.blockReason === undefined &&
    groupFilters.venue === undefined;
  const [accountPage, setAccountPage] = useState(0);
  const [accountSize, setAccountSize] = usePersistentPageSize(
    "pit-officer-accounts-page-size",
  );
  const [groupPage, setGroupPage] = useState(0);
  const [groupSize, setGroupSize] = usePersistentPageSize(
    "pit-officer-groups-page-size",
  );
  const accountGlobalToggle = useGlobalAccountToggle(
    accountCode,
    visibleAccountCodeSuggestions,
    (account) => {
      setAccountCode(account);
      setAccountPage(0);
    },
  );
  const accountGlobalLocked = accountGlobalToggle.active;

  useEffect(() => {
    const nextAccount = globalAccountFilter.account;
    if (nextAccount === "") {
      return;
    }
    // This page keeps filter draft state locally; the external global-account
    // store is the source we intentionally mirror when it changes.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setAccountCode(nextAccount);
    setAccountPage(0);
  }, [globalAccountFilter.account]);
  const accountListFilters = useMemo<AccountListFilters>(
    () => ({
      ...accountFilters,
      sort: sortApplies(ACCOUNT_SORT_KEYS, accountSort.sort, showVenueAccess)
        ? accountSort.sort
        : undefined,
      order: sortApplies(ACCOUNT_SORT_KEYS, accountSort.sort, showVenueAccess)
        ? accountSort.order
        : undefined,
      limit: accountSize,
      offset: accountPage * accountSize,
    }),
    [
      accountFilters,
      accountPage,
      accountSize,
      accountSort.order,
      accountSort.sort,
      showVenueAccess,
    ],
  );
  const groupListFilters = useMemo<GroupListFilters>(
    () => ({
      ...groupFilters,
      sort: sortApplies(GROUP_SORT_KEYS, groupSort.sort, showVenueAccess)
        ? groupSort.sort
        : undefined,
      order: sortApplies(GROUP_SORT_KEYS, groupSort.sort, showVenueAccess)
        ? groupSort.order
        : undefined,
      limit: groupSize,
      offset: groupPage * groupSize,
    }),
    [
      groupFilters,
      groupPage,
      groupSize,
      groupSort.order,
      groupSort.sort,
      showVenueAccess,
    ],
  );
  const accountsEnabled =
    tabAllowed.accounts && !(seedAccounts && link.problem);
  const groupsEnabled = tabAllowed.groups && !(seedGroups && link.problem);
  const { load: accountsLoad, reload: reloadAccounts } = useAccountsPage(
    accountListFilters,
    accountsEnabled,
  );
  const { load: groupsLoad, reload: reloadGroups } = useGroupsPage(
    groupListFilters,
    groupsEnabled,
  );
  const accountFilterKey = useMemo(
    () => JSON.stringify(accountListFilters),
    [accountListFilters],
  );
  const groupFilterKey = useMemo(
    () => JSON.stringify(groupListFilters),
    [groupListFilters],
  );
  const accountAdvancedSummary = useMemo(
    () => advancedFilterSummary(accountAdvanced, t, venueLabels, false),
    [accountAdvanced, t, venueLabels],
  );
  const groupAdvancedSummary = useMemo(
    () => advancedFilterSummary(groupAdvanced, t, venueLabels),
    [groupAdvanced, t, venueLabels],
  );

  // Encode each tab's active filter set as a shareable deep link. Only
  // non-default params are emitted, mirroring the API param names; the active
  // tab's link is the one surfaced in the filter bar.
  const accountShareHref = useMemo(() => {
    const query = new URLSearchParams();
    if (accountCode !== "") {
      query.set("code", accountCode);
      if (accountCodeMatch !== "contains") {
        query.set("codeMatch", accountCodeMatch);
      }
    }
    if (accountStatus !== "all") {
      query.set("status", accountStatus);
    }
    if (selectedGroupCode !== null) {
      query.set("group", selectedGroupCode);
    }
    appendAdvancedParams(query, accountAdvanced, "accounts");
    if (sortApplies(ACCOUNT_SORT_KEYS, accountSort.sort, showVenueAccess)) {
      query.set("sort", accountSort.sort);
      if (accountSort.order !== undefined) {
        query.set("order", accountSort.order);
      }
    }
    return shareUrl("/accounts", query);
  }, [
    accountAdvanced,
    accountCode,
    accountCodeMatch,
    accountSort.order,
    accountSort.sort,
    accountStatus,
    selectedGroupCode,
    showVenueAccess,
  ]);
  const clearGroupFilters = () => {
    if (seedGroups) link.reset();
    setGroupCode("");
    setGroupCodeMatch("contains");
    setGroupStatus("all");
    setGroupAdvanced(DEFAULT_ADVANCED_FILTERS);
    setGroupAdvancedDraft(DEFAULT_ADVANCED_FILTERS);
    setGroupPage(0);
  };
  const clearAccountFilters = () => {
    if (seedAccounts) link.reset();
    if (!accountGlobalLocked) {
      setAccountCode("");
      setAccountCodeMatch("contains");
    }
    setAccountStatus("all");
    setSelectedGroupCode(null);
    accountGroupSearchRef.current = "";
    setAccountGroupSearch("");
    setAccountAdvanced(DEFAULT_ADVANCED_FILTERS);
    setAccountAdvancedDraft(DEFAULT_ADVANCED_FILTERS);
    setAccountPage(0);
  };
  const groupShareHref = useMemo(() => {
    const query = new URLSearchParams();
    query.set("tab", "groups");
    if (groupCode !== "") {
      query.set("code", groupCode);
      if (groupCodeMatch !== "contains") {
        query.set("codeMatch", groupCodeMatch);
      }
    }
    if (groupStatus !== "all") {
      query.set("status", groupStatus);
    }
    appendAdvancedParams(query, groupAdvanced, "groups");
    if (sortApplies(GROUP_SORT_KEYS, groupSort.sort, showVenueAccess)) {
      query.set("sort", groupSort.sort);
      if (groupSort.order !== undefined) {
        query.set("order", groupSort.order);
      }
    }
    return shareUrl("/accounts", query);
  }, [
    groupAdvanced,
    groupCode,
    groupCodeMatch,
    groupSort.order,
    groupSort.sort,
    groupStatus,
    showVenueAccess,
  ]);

  // Local snapshots so individual rows update immediately from server responses.
  const [localAccounts, setLocalAccounts] = useState<{
    key: string;
    data: Account[];
  } | null>(null);
  const [localGroups, setLocalGroups] = useState<{
    key: string;
    data: Group[];
  } | null>(null);

  const accounts =
    localAccounts?.key === accountFilterKey
      ? localAccounts.data
      : accountsLoad.state === "ready"
        ? accountsLoad.data.items
        : null;
  const groups =
    localGroups?.key === groupFilterKey
      ? localGroups.data
      : groupsLoad.state === "ready"
        ? groupsLoad.data.items
        : null;

  const groupSuggestions: string[] =
    groups?.map((g) => g.code).filter((code) => code !== DEFAULT_GROUP_CODE) ??
    [];

  // Which group row is highlighted; null = show all accounts.
  const [selectedTab, setTab] = useState<AccountsTab | null>(initialTab);
  const tab =
    selectedTab !== null && tabAllowed[selectedTab] ? selectedTab : initialTab;

  // Account dialog targets.
  const [editAccountTarget, setEditAccountTarget] = useState<Account | null>(
    null,
  );
  const [blockNotice, setBlockNotice] = useState<string | null>(null);
  const [blockAccountTarget, setBlockAccountTarget] = useState<Account | null>(
    null,
  );
  const [unblockAccountTarget, setUnblockAccountTarget] =
    useState<Account | null>(null);
  const [groupTarget, setGroupTarget] = useState<Account | null>(null);
  const [currencyAccountTarget, setCurrencyAccountTarget] =
    useState<Account | null>(null);
  const [notesAccountTarget, setNotesAccountTarget] = useState<Account | null>(
    null,
  );
  const [deleteAccountTarget, setDeleteAccountTarget] =
    useState<Account | null>(null);
  const [blockedDetailsTarget, setBlockedDetailsTarget] =
    useState<BlockedDetailsTarget | null>(null);

  // Group dialog targets.
  const [editGroupTarget, setEditGroupTarget] = useState<Group | null>(null);
  const [groupCurrencyTarget, setGroupCurrencyTarget] = useState<Group | null>(
    null,
  );
  const [groupNotesTarget, setGroupNotesTarget] = useState<Group | null>(null);
  const [blockGroupTarget, setBlockGroupTarget] = useState<Group | null>(null);
  const [unblockGroupTarget, setUnblockGroupTarget] = useState<Group | null>(
    null,
  );
  const [deleteGroupTarget, setDeleteGroupTarget] = useState<Group | null>(
    null,
  );

  // Identity only: the dialog polls an account's current group itself.
  const [venueAccessTarget, setVenueAccessTarget] =
    useState<TradingAccessSubject | null>(null);

  function removeAccount(code: string) {
    setLocalAccounts((prev) => {
      const base =
        prev?.key === accountFilterKey
          ? prev.data
          : accountsLoad.state === "ready"
            ? accountsLoad.data.items
            : [];
      return {
        key: accountFilterKey,
        data: base.filter((a) => a.code !== code),
      };
    });
  }

  // Build group rows from the backend list only: Default first when returned,
  // then real persisted groups sorted by code.
  const defaultRows: GroupRow[] = (groups ?? [])
    .filter((g) => g.code === DEFAULT_GROUP_CODE)
    .map((g) => ({
      kind: "default" as const,
      group: g,
      memberCount: g.accountCount ?? 0,
      positionCount: g.positionCount ?? 0,
    }));
  const recordRows: RealGroupRow[] = (groups ?? [])
    .filter((g) => g.code !== DEFAULT_GROUP_CODE)
    .map((g) => ({
      kind: "real" as const,
      group: g,
      memberCount: g.accountCount ?? 0,
      positionCount: g.positionCount ?? 0,
    }));

  // Server returns real groups already sorted + paged; preserve that order.
  const allRealRows = recordRows;
  const groupRows: GroupRow[] = [...defaultRows, ...allRealRows];

  const pagedAccounts = accounts;
  const groupsByCode = new Map(
    (groups ?? []).map((group) => [group.code, group]),
  );
  const visibleAccountCount =
    accountsLoad.state === "ready" ? accountsLoad.data.total : 0;
  // Server already paged the real groups (Default pinned first on page 0);
  // render the returned rows directly. `total` counts real groups only.
  const groupsTotal = groupsLoad.state === "ready" ? groupsLoad.data.total : 0;
  const pagedGroups = groupRows;
  const hasMoreAccounts =
    accountsLoad.state === "ready" &&
    (accountPage + 1) * accountSize < accountsLoad.data.total;
  const hasMoreGroups = (groupPage + 1) * groupSize < groupsTotal;
  const accountPager = (
    <TablePagination
      page={accountPage}
      canPrevious={accountPage > 0}
      canNext={hasMoreAccounts}
      knownTotalPages={
        accountsLoad.state === "ready"
          ? knownPageCount(accountsLoad.data.total, accountSize)
          : undefined
      }
      onPrevious={() => setAccountPage((p) => Math.max(0, p - 1))}
      onNext={() => setAccountPage((p) => p + 1)}
      onPage={setAccountPage}
    />
  );
  const groupPager = (
    <TablePagination
      page={groupPage}
      canPrevious={groupPage > 0}
      canNext={hasMoreGroups}
      knownTotalPages={knownPageCount(groupsTotal, groupSize)}
      onPrevious={() => setGroupPage((p) => Math.max(0, p - 1))}
      onNext={() => setGroupPage((p) => p + 1)}
      onPage={setGroupPage}
    />
  );

  const reloadAll = () => {
    setLocalAccounts(null);
    setLocalGroups(null);
    reloadAccounts();
    reloadGroups();
  };
  const accountCsvFilters =
    selectedGroupCode === null ? undefined : { groupCode: selectedGroupCode };
  const isLoading =
    (accountsEnabled && accountsLoad.state === "loading") ||
    (groupsEnabled && groupsLoad.state === "loading");
  const accountLoadError =
    accountsLoad.state === "error" ? accountsLoad.error : null;
  const groupLoadError = groupsLoad.state === "error" ? groupsLoad.error : null;

  return (
    <Page
      wide
      title={t("page.title")}
      actions={
        tab === null || tab === "settings" ? undefined : (
          <>
            <PageSizeSelect
              value={tab === "accounts" ? accountSize : groupSize}
              onChange={(value) => {
                if (tab === "accounts") {
                  setAccountSize(value);
                  setAccountPage(0);
                } else {
                  setGroupSize(value);
                  setGroupPage(0);
                }
              }}
              ariaLabel={t("pagination.pageSize.ariaLabel")}
              rowCountLabel={(count) =>
                t("pagination.pageSize.rowCount", { count })
              }
            />
            <RefreshButton onClick={reloadAll} busy={isLoading} />
            {features.csv && (
              <CsvTransferMenu
                exports={[
                  {
                    entity: "account_groups",
                    label: t("businessCsv.exportGroupsCsv"),
                  },
                  {
                    entity: "accounts",
                    filters: accountCsvFilters,
                    label: t("businessCsv.exportAccountsCsv"),
                  },
                ]}
              />
            )}
            {can("groups.create.post") && tabAllowed.groups && (
              <CreateGroupDialog
                onCreated={() => {
                  setLocalGroups(null);
                  reloadGroups();
                }}
              />
            )}
            {can("accounts.create.post") && tabAllowed.accounts && (
              <CreateAccountDialog
                groupSuggestions={groupSuggestions}
                onCreated={() => {
                  setLocalAccounts(null);
                  reloadAccounts();
                }}
              />
            )}
          </>
        )
      }
    >
      <p className="text-xs text-muted-lt">{t("page.description")}</p>
      <ResetAccountPnlConfirm
        account={resetTarget}
        onClose={() => setResetTarget(null)}
        onDone={reloadAll}
      />
      {/* Without the snapshot the venue column and field are hidden; say why
          rather than look like an install with no trading connections. */}
      {trading.load.state === "error" && (
        <ErrorBanner
          message={t("tradingCheck.failed", { error: trading.load.error })}
        />
      )}
      <StaleState load={trading.load} reload={trading.reload} />
      {blockNotice !== null && (
        <p role="status" className="text-xs text-text">
          {blockNotice}
        </p>
      )}

      {allowedTabs.length > 0 && (
        <div className="flex w-fit gap-1 rounded-card border border-border bg-surface-2 p-1">
          {allowedTabs.map((tabId) => (
            <button
              key={tabId}
              type="button"
              onClick={() => {
                link.fix("tab");
                setTab(tabId);
              }}
              className={[
                "rounded-badge px-3 py-1 text-xs font-medium transition-colors duration-[180ms]",
                tab === tabId
                  ? "bg-accent-dim text-accent"
                  : "text-muted-lt hover:bg-surface-hover hover:text-text",
              ].join(" ")}
            >
              {t(`tabs.${tabId}`)}
            </button>
          ))}
        </div>
      )}

      {tab === "settings" && <AccountManagementSettings />}

      {/* Groups panel */}
      {tab === "groups" && (
        <div className="flex flex-col gap-y-1">
          <p className="text-xs font-medium text-muted">
            {t("groups.heading")}
          </p>
          {seedGroups && link.problem && <ErrorBanner message={link.problem} />}
          {seedGroups && <ClearSortButton link={link} />}
          <ListFilters
            problem={seedGroups ? link.problem : ""}
            entity="groups"
            code={groupCode}
            codeMatch={groupCodeMatch}
            codeMatchRefused={seedGroups && link.invalid("codeMatch")}
            codeSuggestions={visibleGroupCodeSuggestions}
            codeLoading={groupsLoad.state === "loading" && groupCode !== ""}
            status={
              seedGroups && link.invalid("status") ? undefined : groupStatus
            }
            advancedSummary={groupAdvancedSummary}
            shareHref={seedGroups && link.problem ? undefined : groupShareHref}
            onClearAll={clearGroupFilters}
            onCode={(value) => {
              setGroupCode(value);
              setGroupPage(0);
            }}
            onCodeMatch={(value) => {
              if (seedGroups) link.fix("codeMatch");
              setGroupCodeMatch(value);
              setGroupPage(0);
            }}
            onStatus={(value) => {
              if (seedGroups) link.fix("status");
              setGroupStatus(value);
              setGroupPage(0);
            }}
            onClearAdvanced={(field) => {
              if (seedGroups && field !== "venue")
                link.fix(advancedParams[field]);
              setGroupAdvanced((prev) => clearAdvancedField(prev, field));
              setGroupAdvancedDraft((prev) => clearAdvancedField(prev, field));
              setGroupPage(0);
            }}
            onOpenAdvanced={() => setGroupAdvancedOpen(true)}
          />
          <StaleState load={groupsLoad} reload={reloadAll} />
          {groupLoadError !== null && groups === null ? (
            <ErrorState message={groupLoadError} onRetry={reloadAll} />
          ) : groups === null ? (
            <TableSkeleton cols={showVenueAccess ? 7 : 6} />
          ) : (
            <>
              {groupPager}
              {groupsLoad.state === "ready" &&
                groupsLoad.error === null &&
                groupsTotal === 0 &&
                groupsUnfiltered && <VideoGuideNotice videos={["groups"]} />}
              <GroupsPanel
                groupRows={pagedGroups}
                selectedGroupCode={selectedGroupCode}
                activeSort={groupSort.sort}
                activeOrder={groupSort.order}
                showVenueAccess={showVenueAccess}
                onSelect={(code) => {
                  setSelectedGroupCode(code);
                  accountGroupSearchRef.current = "";
                  setAccountGroupSearch("");
                  setAccountPage(0);
                  setTab("accounts");
                }}
                onSortChange={(sort, order) => {
                  if (seedGroups) link.fix("sort", "order");
                  setGroupSort({ sort, order });
                  setGroupPage(0);
                }}
                onEdit={setEditGroupTarget}
                onEditCurrency={setGroupCurrencyTarget}
                onEditNotes={setGroupNotesTarget}
                onBlock={setBlockGroupTarget}
                onUnblock={setUnblockGroupTarget}
                onShowBlockDetails={(group) =>
                  setBlockedDetailsTarget({ kind: "group", group })
                }
                onVenueAccess={(group) =>
                  setVenueAccessTarget({ accountGroup: group.code })
                }
                onDelete={setDeleteGroupTarget}
              />
              {groupPager}
            </>
          )}
        </div>
      )}

      {/* Accounts panel */}
      {tab === "accounts" && (
        <div className="flex flex-col gap-y-1">
          <p className="text-xs font-medium text-muted">
            {t("accounts.heading")}
          </p>
          {seedAccounts && link.problem && (
            <ErrorBanner message={link.problem} />
          )}
          {seedAccounts && <ClearSortButton link={link} />}
          <ListFilters
            problem={seedAccounts ? link.problem : ""}
            entity="accounts"
            code={accountCode}
            codeMatch={accountCodeMatch}
            codeMatchRefused={seedAccounts && link.invalid("codeMatch")}
            codeSuggestions={visibleAccountCodeSuggestions}
            codeLoading={accountsLoad.state === "loading" && accountCode !== ""}
            groupSearch={
              !tabAllowed.groups
                ? undefined
                : selectedGroupCode !== null
                  ? selectedGroupCode
                  : accountGroupSearch
            }
            groupSuggestions={visibleAccountGroupSuggestions}
            groupLoading={
              groupsLoad.state === "loading" && accountGroupSearch !== ""
            }
            groupActive={selectedGroupCode !== null}
            status={
              seedAccounts && link.invalid("status") ? undefined : accountStatus
            }
            advancedSummary={accountAdvancedSummary}
            shareHref={
              seedAccounts && link.problem ? undefined : accountShareHref
            }
            onClearAll={clearAccountFilters}
            onCode={(value) => {
              if (accountGlobalLocked && value === "") {
                globalAccountFilter.clear();
              }
              setAccountCode(value);
              setAccountPage(0);
            }}
            onCodeMatch={(value) => {
              if (seedAccounts) link.fix("codeMatch");
              setAccountCodeMatch(value);
              setAccountPage(0);
            }}
            onGroupSearch={(value) => {
              setSelectedGroupCode(
                value !== "" &&
                  value !== DEFAULT_GROUP_CODE &&
                  accountGroupSuggestions.includes(value)
                  ? value
                  : null,
              );
              accountGroupSearchRef.current = value;
              setAccountGroupSearch(value);
              setAccountPage(0);
            }}
            onStatus={(value) => {
              if (seedAccounts) link.fix("status");
              setAccountStatus(value);
              setAccountPage(0);
            }}
            onClearAdvanced={(field) => {
              if (seedAccounts && field !== "venue")
                link.fix(advancedParams[field]);
              setAccountAdvanced((prev) => clearAdvancedField(prev, field));
              setAccountAdvancedDraft((prev) =>
                clearAdvancedField(prev, field),
              );
              setAccountPage(0);
            }}
            onOpenAdvanced={() => setAccountAdvancedOpen(true)}
            accountGlobalToggle={accountGlobalToggle}
          />
          <StaleState load={accountsLoad} reload={reloadAll} />
          {accountsLoad.state === "ready" &&
            accountsLoad.error === null &&
            visibleAccountCount === 0 &&
            accountsUnfiltered && <VideoGuideNotice videos={["stop"]} />}
          {accountLoadError !== null && accounts === null ? (
            <ErrorState message={accountLoadError} onRetry={reloadAll} />
          ) : pagedAccounts === null ? (
            <TableSkeleton cols={showVenueAccess ? 7 : 6} />
          ) : visibleAccountCount === 0 ? (
            <EmptyState
              title={
                accountsUnfiltered
                  ? t("accounts.empty.title")
                  : t("accounts.empty.noMatching")
              }
              hint={
                accountsUnfiltered
                  ? t("accounts.empty.hintEmpty")
                  : accountsUnfilteredButGroup
                    ? t("accounts.empty.hintFiltered")
                    : t("accounts.empty.noMatchingHint")
              }
              action={
                can("accounts.create.post") && accountsUnfiltered ? (
                  <CreateAccountDialog
                    groupSuggestions={groupSuggestions}
                    onCreated={() => {
                      setLocalAccounts(null);
                      reloadAccounts();
                    }}
                  />
                ) : undefined
              }
            />
          ) : (
            <>
              {accountPager}
              <AccountsTable
                accounts={pagedAccounts}
                activeSort={accountSort.sort}
                activeOrder={accountSort.order}
                showVenueAccess={showVenueAccess}
                trading={trading}
                selectedGroupCode={selectedGroupCode}
                groupsByCode={groupsByCode}
                onSortChange={(sort, order) => {
                  if (seedAccounts) link.fix("sort", "order");
                  setAccountSort({ sort, order });
                  setAccountPage(0);
                }}
                onEditAccount={setEditAccountTarget}
                onResetPnl={resetSupported ? setResetTarget : undefined}
                onAssignGroup={setGroupTarget}
                onEditCurrency={setCurrencyAccountTarget}
                onEditNotes={setNotesAccountTarget}
                onBlock={setBlockAccountTarget}
                onUnblock={setUnblockAccountTarget}
                onShowBlockDetails={(account) =>
                  setBlockedDetailsTarget({ kind: "account", account })
                }
                onOpenPositions={(account) =>
                  navigate(
                    `/positions?account=${encodeURIComponent(account.code)}`,
                  )
                }
                onOpenTrading={(account) =>
                  navigate(
                    `/trading?account=${encodeURIComponent(account.code)}`,
                  )
                }
                onOpenPolicies={(account) =>
                  navigate(
                    `/policies?account=${encodeURIComponent(account.code)}`,
                  )
                }
                onOpenHistory={(account) =>
                  navigate(`/audit?account=${encodeURIComponent(account.code)}`)
                }
                onFilterGroup={(group) => {
                  setSelectedGroupCode(group);
                  accountGroupSearchRef.current = "";
                  setAccountGroupSearch("");
                  setAccountPage(0);
                }}
                onVenueAccess={(account) =>
                  setVenueAccessTarget({ account: account.code })
                }
                onDelete={setDeleteAccountTarget}
              />
              {accountPager}
            </>
          )}
        </div>
      )}

      <AdvancedFilterDialog
        entity="accounts"
        open={accountAdvancedOpen}
        draft={accountAdvancedDraft}
        invalid={(name) => seedAccounts && link.invalid(name)}
        venueConnections={showVenueAccess ? venueConnections : undefined}
        onDraftChange={setAccountAdvancedDraft}
        onCancel={() => setAccountAdvancedOpen(false)}
        onApply={() => {
          if (seedAccounts) {
            // The Accounts dialog has no group-only controls to edit.
            link.fix(advancedParams.notes, advancedParams.account);
            fixAdvanced(accountAdvanced, accountAdvancedDraft);
          }
          setAccountAdvanced(accountAdvancedDraft);
          setAccountPage(0);
          setAccountAdvancedOpen(false);
        }}
      />
      <AdvancedFilterDialog
        entity="groups"
        open={groupAdvancedOpen}
        draft={groupAdvancedDraft}
        invalid={(name) => seedGroups && link.invalid(name)}
        venueConnections={showVenueAccess ? venueConnections : undefined}
        onDraftChange={setGroupAdvancedDraft}
        onCancel={() => setGroupAdvancedOpen(false)}
        onApply={() => {
          if (seedGroups) fixAdvanced(groupAdvanced, groupAdvancedDraft);
          setGroupAdvanced(groupAdvancedDraft);
          setGroupPage(0);
          setGroupAdvancedOpen(false);
        }}
      />

      {/* Account dialogs */}
      <EditAccountMetadataDialog
        account={editAccountTarget}
        open={editAccountTarget !== null}
        onOpenChange={(next) => {
          if (!next) setEditAccountTarget(null);
        }}
        onDone={() => {
          setEditAccountTarget(null);
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      <BlockAccountDialog
        account={blockAccountTarget}
        open={blockAccountTarget !== null}
        onOpenChange={(next) => {
          if (!next) setBlockAccountTarget(null);
        }}
        onDone={(updated) => {
          setBlockNotice(t("blockAccount.applied", { account: updated.code }));
          setBlockAccountTarget(null);
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      <UnblockAccountConfirm
        account={unblockAccountTarget}
        open={unblockAccountTarget !== null}
        onOpenChange={(next) => {
          if (!next) setUnblockAccountTarget(null);
        }}
        onDone={() => {
          const unblocked = unblockAccountTarget;
          setBlockNotice(null);
          setUnblockAccountTarget(null);
          if (unblocked !== null) {
            setBlockedDetailsTarget((current) =>
              current?.kind === "account" &&
              current.account.code === unblocked.code
                ? null
                : current,
            );
          }
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      <AssignGroupDialog
        account={groupTarget}
        groupSuggestions={groupSuggestions}
        open={groupTarget !== null}
        onOpenChange={(next) => {
          if (!next) setGroupTarget(null);
        }}
        onDone={() => {
          setGroupTarget(null);
          setLocalAccounts(null);
          setLocalGroups(null);
          reloadAccounts();
          reloadGroups();
        }}
      />
      {currencyAccountTarget !== null && (
        <AccountCurrencyDialog
          key={currencyAccountTarget.code}
          account={currencyAccountTarget}
          open
          onOpenChange={(next) => {
            if (!next) setCurrencyAccountTarget(null);
          }}
          onDone={() => {
            setCurrencyAccountTarget(null);
            setLocalAccounts(null);
            reloadAccounts();
          }}
        />
      )}
      <EditAccountNotesDialog
        account={notesAccountTarget}
        open={notesAccountTarget !== null}
        onOpenChange={(next) => {
          if (!next) setNotesAccountTarget(null);
        }}
        onDone={() => {
          setNotesAccountTarget(null);
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      <DeleteAccountConfirm
        account={deleteAccountTarget}
        trading={trading}
        open={deleteAccountTarget !== null}
        onOpenChange={(next) => {
          if (!next) setDeleteAccountTarget(null);
        }}
        onDone={() => {
          if (deleteAccountTarget !== null) {
            removeAccount(deleteAccountTarget.code);
          }
          setDeleteAccountTarget(null);
        }}
      />
      <BlockedDetailsDialog
        target={blockedDetailsTarget}
        current={accounts?.find(
          (account) =>
            blockedDetailsTarget?.kind === "account" &&
            account.code === blockedDetailsTarget.account.code,
        )}
        open={blockedDetailsTarget !== null}
        onOpenChange={(next) => {
          if (!next) setBlockedDetailsTarget(null);
        }}
        onUnblock={(target) => {
          if (target.kind === "account") {
            setUnblockAccountTarget(target.account);
          } else {
            setUnblockGroupTarget(target.group);
          }
        }}
      />
      {/* Group dialogs */}
      <EditGroupMetadataDialog
        group={editGroupTarget}
        open={editGroupTarget !== null}
        onOpenChange={(next) => {
          if (!next) setEditGroupTarget(null);
        }}
        onDone={(updated) => {
          if (
            editGroupTarget !== null &&
            selectedGroupCode === editGroupTarget.code
          ) {
            setSelectedGroupCode(updated.code);
            setAccountPage(0);
          }
          setEditGroupTarget(null);
          setLocalGroups(null);
          reloadGroups();
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      {groupCurrencyTarget !== null && (
        <GroupCurrencyDialog
          key={groupCurrencyTarget.code}
          group={groupCurrencyTarget}
          open
          onOpenChange={(next) => {
            if (!next) setGroupCurrencyTarget(null);
          }}
          onDone={() => {
            setGroupCurrencyTarget(null);
            setLocalGroups(null);
            setLocalAccounts(null);
            reloadGroups();
            reloadAccounts();
          }}
        />
      )}
      <EditGroupNotesDialog
        group={groupNotesTarget}
        open={groupNotesTarget !== null}
        onOpenChange={(next) => {
          if (!next) setGroupNotesTarget(null);
        }}
        onDone={() => {
          setGroupNotesTarget(null);
          setLocalGroups(null);
          reloadGroups();
        }}
      />
      <BlockGroupDialog
        group={blockGroupTarget}
        open={blockGroupTarget !== null}
        onOpenChange={(next) => {
          if (!next) setBlockGroupTarget(null);
        }}
        onDone={() => {
          setBlockGroupTarget(null);
          setLocalGroups(null);
          reloadGroups();
          // A group block changes the effective block of every member account,
          // so the accounts tab must not keep showing them as tradable.
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      <UnblockGroupConfirm
        group={unblockGroupTarget}
        open={unblockGroupTarget !== null}
        onOpenChange={(next) => {
          if (!next) setUnblockGroupTarget(null);
        }}
        onDone={() => {
          const unblocked = unblockGroupTarget;
          setUnblockGroupTarget(null);
          if (unblocked !== null) {
            setBlockedDetailsTarget((current) =>
              current?.kind === "group" && current.group.code === unblocked.code
                ? null
                : current,
            );
          }
          setLocalGroups(null);
          reloadGroups();
          setLocalAccounts(null);
          reloadAccounts();
        }}
      />
      <DeleteGroupConfirm
        group={deleteGroupTarget}
        trading={trading}
        open={deleteGroupTarget !== null}
        onOpenChange={(next) => {
          if (!next) setDeleteGroupTarget(null);
        }}
        onDone={() => {
          setDeleteGroupTarget(null);
          // If the deleted group was selected, clear the filter.
          if (
            deleteGroupTarget !== null &&
            selectedGroupCode === deleteGroupTarget.code
          ) {
            setSelectedGroupCode(null);
            setAccountPage(0);
          }
          setLocalGroups(null);
          reloadGroups();
          setLocalAccounts(null);
          reloadAccounts();
          // The group's grants went with it.
          trading.reload();
        }}
      />
      {venueAccessTarget !== null && (
        <VenueAccessDialogContainer
          subject={venueAccessTarget}
          trading={trading}
          onClose={() => {
            setVenueAccessTarget(null);
            // A changed grant moves the venue access flag of this account or
            // group and, for a group, of every member account.
            reloadAll();
          }}
        />
      )}
    </Page>
  );
}
