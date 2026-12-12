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

import { HistoryAuthor } from "@/components/HistoryAuthor";
import { errMessage, mutationErrorMessage } from "@/lib/mutationError";
import { useLinkFilters, type LinkFilters } from "@/lib/linkFilters";
import { ClearSortButton } from "@/components/ClearSortButton";
import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import type { TFunction } from "i18next";
import {
  ChevronDown,
  ChevronRight,
  CircleAlert,
  Coins,
  Download,
  Plus,
  RotateCcw,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";

import {
  ActionButton,
  ApiError,
  AssetCodeField,
  AutocompleteFilterField,
  AUTOCOMPLETE_SUGGESTION_LIMIT,
  CloneButton,
  ColumnHeader,
  ExactIdField,
  FieldLabel,
  FilterChip,
  FilterBar,
  FilterByButton,
  IdCell,
  MoreFiltersButton,
  MAX_LIST_LIMIT,
  NumberRangeFilter,
  OrdersButton,
  reportInvalidFilterControls,
  RowActions,
  Segmented,
  ShareLinkButton,
  SortableHeader,
  TimeRangeFilter,
  useCan,
  useOfficerApi,
  type GlobalAdjustmentsFilter,
  type MissingAccountPolicy,
  type MissingAssetPolicy,
} from "@/framework";
import { codeLabel, sourceLabel } from "@/i18n/codeLabel";
import {
  formatDate,
  formatDecimal,
  formatTime,
  shownDigits,
  type ShownDecimals,
} from "@/i18n/format";
import type {
  Adjustment,
  AdjustmentAccepted,
  AdjustmentAmount,
  AdjustmentMode,
  AdjustmentType,
  Balance,
  BalanceListFilters,
  BoundsPair,
  RangeFilterMode,
  SortOrder,
  Source,
} from "@/api/types";
import { useAdjustmentsPage } from "@/api/useAdjustments";
import { useBalancesPage } from "@/api/useBalances";
import { ADJUSTMENT_TYPES, adjustmentTypeLabel } from "@/api/vocabulary";
import { AdjustmentTypeField } from "@/components/AdjustmentTypeField";
import { Amount } from "@/components/Amount";
import { Autocomplete } from "@/components/Autocomplete";
import { CodeSuggestionFailure } from "@/components/CodeSuggestionFailure";
import { sortDirection } from "@/lib/sortDirection";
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
import { SplitTime } from "@/components/SplitTime";
import {
  CsvTransferMenu,
  DecimalsMenu,
  PageSizeSelect,
  TablePagination,
} from "@/components/TableControls";
import { useAssetConfirmation } from "@/components/useAssetConfirmation";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { NumberStepper } from "@/components/ui/number-stepper";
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
import { knownPageCount } from "@/lib/tablePagination";
import { usePersistentPageSize } from "@/lib/tablePageSize";
import { absoluteAppUrl, shareUrl, textParam } from "@/lib/shareLink";
import { ACTIVE_STATUS_QUERY } from "@/lib/orderStatus";
import {
  DEFAULT_SEARCH_DEBOUNCE_MS,
  useDebouncedFilter,
  useDebouncedValue,
} from "@/lib/useDebounce";
import { useAccountCodeSuggestions } from "@/lib/useAccountCodeSuggestions";
import { useAssetCodeSuggestions } from "@/lib/useAssetCodeSuggestions";
import { useReferencePageFeatures } from "@/lib/referencePageFeatures";
import { accountScope } from "@/lib/accountScope";
import { pnlDecimals, pnlDigits } from "@/lib/pnl";
import { useDisplayPreferences } from "@/theme/display-context";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "@/lib/globalAccountFilter";
import {
  COUNT_MODES,
  TIME_FILTER_MODES,
  UPDATED_AT_MODES,
  operatorOptions,
} from "@/lib/dataControlLabels";
import { localDateTimeFilter } from "@/lib/dateTimeFilter";
import { downloadBlob } from "@/lib/download";
import { isDecimalRangeValid, isDecimalString } from "@/lib/numberStep";
import { cn } from "@/lib/utils";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function positionsFilterHref({
  tab,
  account,
  asset,
  group,
}: {
  tab?: "positions" | "history";
  account?: string;
  asset?: string;
  group?: string;
}): string {
  const query = new URLSearchParams();
  if (tab === "history") {
    query.set("tab", "history");
  }
  if (account !== undefined && account !== "") {
    query.set("account", account);
  }
  if (asset !== undefined && asset !== "") {
    query.set("asset", asset);
  }
  if (group !== undefined && group !== "") {
    query.set("group", group);
  }
  return shareUrl("/positions", query);
}

/** Path of the Orders screen pre-filtered to this account and the active
 *  (working) order statuses, matching the Orders "Active" quick filter. While
 *  accounts are hidden the path carries no account. */
function activeOrdersPath(account: string): string {
  const query = new URLSearchParams();
  if (accountScope().showsAccounts) {
    query.set("account", account);
  }
  query.set("status", ACTIVE_STATUS_QUERY);
  return `/orders?${query.toString()}`;
}

function ordersFilterHref(account: string): string {
  const query = new URLSearchParams();
  query.set("account", account);
  return shareUrl("/orders", query);
}

/** Render a position value next to the asset it is denominated in, so a figure
 *  kept in one account's currency is never read as one in another's. An account
 *  whose currency cascade sets no tier leaves the value with no unit at all;
 *  that shows as the project's unset-currency dash rather than as a bare
 *  number, which would read as though the unit were obvious. */
function DenominatedAmount({
  value,
  currency,
  signed,
  decimals,
}: {
  value: string | undefined;
  currency: string;
  signed?: boolean;
  /** Given in a table: the digits it shows. */
  decimals?: ShownDecimals;
}) {
  const { t } = useTranslation("positions");
  if (!value || value.trim() === "") {
    return <span className="text-muted-lt">-</span>;
  }
  const unit = currency;
  return (
    <span className="inline-flex items-baseline justify-end gap-1">
      <span>{formatDecimal(value, { signed, decimals })}</span>
      {unit === "" ? (
        <span
          className="text-muted-lt"
          title={t("balances.noAccountCurrencyHint")}
        >
          -
        </span>
      ) : (
        <span className="text-muted-lt">{unit}</span>
      )}
    </span>
  );
}

function PnlHaltMarker({ text }: { text: string }) {
  return (
    <span
      className="inline-flex text-[var(--warn)]"
      title={text}
      aria-label={text}
      role="note"
      tabIndex={0}
    >
      <CircleAlert className="size-4" aria-hidden="true" />
    </span>
  );
}

/** Whether a decimal amount string represents a non-zero value. Operates on the
 *  precision string directly (no float parse): a value is zero only when every
 *  digit is 0, ignoring sign, decimal point, and surrounding whitespace. */
function isNonZeroAmount(value: string | undefined): boolean {
  if (value === undefined) {
    return false;
  }
  const trimmed = value.trim();
  if (trimmed === "") {
    return false;
  }
  return /[1-9]/.test(trimmed);
}

/** Leading characters a spreadsheet application reads as the start of a formula
 *  or DDE command. A field beginning with one of them executes when the
 *  operator opens the export, so the export neutralizes it. Mirrors the
 *  server-side businesscsv guard. */
const CSV_FORMULA_LEADERS = "=+-@\t\r";

/** A complete decimal number: the one exemption from formula quoting. A number
 *  is never a formula, and quoting it would turn every negative balance and
 *  P&L in the export into text the operator cannot sum. */
const CSV_DECIMAL = /^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$/;

function csvFieldIsFormula(text: string): boolean {
  // Leading apostrophes are the "treat as text" marker, so they are stripped
  // before the check and the prefix stacks, exactly as the server does.
  const bare = text.replace(/^'+/, "");
  if (bare === "" || !CSV_FORMULA_LEADERS.includes(bare.charAt(0))) {
    return false;
  }
  return !CSV_DECIMAL.test(bare);
}

function csvCell(value: string | number | undefined): string {
  const raw = value === undefined ? "" : String(value);
  const text = csvFieldIsFormula(raw) ? `'${raw}` : raw;
  if (/[",\n\r\t]/.test(text)) {
    return `"${text.replaceAll('"', '""')}"`;
  }
  return text;
}

function downloadCsv(filename: string, rows: string[][]): void {
  const body = rows.map((row) => row.map(csvCell).join(",")).join("\n");
  const blob = new Blob([body, "\n"], { type: "text/csv;charset=utf-8" });
  downloadBlob(blob, filename);
}

function adjustmentCsvRow(adj: Adjustment): string[] {
  const movement = adj.accepted?.shortProceeds[0];
  return [
    adj.id,
    adj.at,
    adj.account,
    adj.asset,
    adj.source,
    adj.request.type,
    adj.status,
    adj.request.balance?.mode ?? "",
    adj.request.balance?.value ?? "",
    adj.request.held?.mode ?? "",
    adj.request.held?.value ?? "",
    adj.request.incoming?.mode ?? "",
    adj.request.incoming?.value ?? "",
    adj.request.averageEntryPrice ?? "",
    adj.accepted?.balanceResult ?? "",
    adj.accepted?.heldResult ?? "",
    adj.accepted?.incomingResult ?? "",
    adj.rejected?.code ?? "",
    adj.rejected?.reason ?? "",
    adj.rejected?.details ?? "",
    adj.request.shortProceeds?.currency ?? "",
    adj.request.shortProceeds?.amount.mode ?? "",
    adj.request.shortProceeds?.amount.value ?? "",
    movement?.delta ?? "",
    movement?.result ?? "",
    adj.request.shortProceeds?.costBasis ?? "",
    movement && isCostUnknown(movement)
      ? "unknown"
      : (movement?.costBasis ?? ""),
  ];
}

function pnlClass(v: string | undefined): string {
  const value = (v ?? "").trim();
  if (value === "" || /^0+(\.0+)?$/.test(value)) {
    return "text-[var(--pnl-flat)]";
  }
  if (value.startsWith("-") || value.startsWith("−")) {
    return "text-[var(--pnl-neg)]";
  }
  return "text-[var(--pnl-pos)]";
}

interface ParsedDecimal {
  units: bigint;
  scale: number;
}

function parseDecimal(value: string): ParsedDecimal | null {
  const match = /^([+-]?)(\d+)(?:\.(\d+))?$/.exec(value);
  if (!match) {
    return null;
  }
  const sign = match[1] === "-" ? -1n : 1n;
  const integer = match[2];
  const fraction = match[3] ?? "";
  return {
    units: sign * BigInt(`${integer}${fraction}`),
    scale: fraction.length,
  };
}

function pow10(exponent: number): bigint {
  let result = 1n;
  for (let i = 0; i < exponent; i += 1) {
    result *= 10n;
  }
  return result;
}

function alignDecimal(value: ParsedDecimal, scale: number): bigint {
  return value.units * pow10(scale - value.scale);
}

function formatScaledDecimal(units: bigint, scale: number): string {
  const sign = units < 0n ? "-" : "";
  const abs = units < 0n ? -units : units;
  if (scale === 0) {
    return `${sign}${abs.toString()}`;
  }
  const padded = abs.toString().padStart(scale + 1, "0");
  const whole = padded.slice(0, -scale);
  const fraction = padded.slice(-scale);
  return `${sign}${whole}.${fraction}`;
}

function addDecimalStrings(left: string, right: string): string | null {
  const parsedLeft = parseDecimal(left);
  const parsedRight = parseDecimal(right);
  if (!parsedLeft || !parsedRight) {
    return null;
  }
  const scale = Math.max(parsedLeft.scale, parsedRight.scale);
  return formatScaledDecimal(
    alignDecimal(parsedLeft, scale) + alignDecimal(parsedRight, scale),
    scale,
  );
}

function sameStrings(left: string[], right: string[]): boolean {
  return (
    left.length === right.length &&
    left.every((value, index) => value === right[index])
  );
}

function mergeCodeSuggestions(...groups: string[][]): string[] {
  const seen = new Set<string>();
  const merged: string[] = [];
  for (const group of groups) {
    for (const value of group) {
      if (!seen.has(value)) {
        seen.add(value);
        merged.push(value);
      }
    }
  }
  return merged;
}

/** The distinct account currencies in use, offered as the units a denominated
 *  threshold can be given in. A currency no account keeps its P&L in would
 *  match no row, so the suggestions are drawn from the accounts themselves
 *  rather than from the whole asset dictionary. */
function useAccountCurrencySuggestions(enabled: boolean): string[] {
  const { fetchAccounts } = useOfficerApi();
  const can = useCan();
  const allowed = can("accounts.list.get");
  const [suggestions, setSuggestions] = useState<string[]>([]);

  useEffect(() => {
    if (!enabled || !allowed) {
      return;
    }
    const controller = new AbortController();
    void fetchAccounts(
      { limit: MAX_LIST_LIMIT, sort: "code" },
      controller.signal,
    )
      .then((accounts) => {
        const codes = new Set<string>();
        for (const account of accounts) {
          if (account.effectiveCurrency) {
            codes.add(account.effectiveCurrency);
          }
        }
        const next = [...codes].sort();
        setSuggestions((prev) => (sameStrings(prev, next) ? prev : next));
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setSuggestions((prev) => (prev.length === 0 ? prev : []));
        }
      });
    return () => controller.abort();
  }, [allowed, enabled, fetchAccounts]);

  return suggestions;
}

function isDecimal(value: string): boolean {
  return parseDecimal(value) !== null;
}

function isOptionalDecimal(value: string): boolean {
  return value === "" || isDecimal(value);
}

/** The message for a text the number field accepts and an adjustment does not,
 *  such as ".5". */
function decimalRefusal(
  t: TFunction<"positions">,
  value: string,
): string | undefined {
  return isOptionalDecimal(value) ? undefined : t("panel.invalidDecimal");
}

function hasValue(value: string | undefined): boolean {
  return (value ?? "").trim() !== "";
}

function outcomeAmountText(
  request: AdjustmentAmount | undefined,
  delta: string,
  result: string,
): string {
  if (request?.mode === "absolute") {
    return result || "-";
  }
  return `Δ${delta} → ${result}`;
}

type ProceedsMovement = AdjustmentAccepted["shortProceeds"][number];

/** The engine also leaves the cost empty when no proceeds remain. */
function isCostUnknown({ result, costBasis }: ProceedsMovement): boolean {
  return costBasis === "" && isNonZeroAmount(result);
}

/** The cost an accepted movement left. With no proceeds left there is none,
 *  which is worth a word only when the operator stated one. */
function proceedsCostText(
  t: TFunction,
  movement: ProceedsMovement,
  { shortProceeds }: Adjustment["request"],
): string | null {
  if (isCostUnknown(movement)) return t("panel.unknown");
  if (movement.costBasis !== "") return movement.costBasis;
  return shortProceeds?.costBasis === undefined
    ? null
    : t("panel.proceedsCostNotApplied", { currency: movement.currency });
}

function pnlHaltText(t: TFunction, reason: string): string | null {
  if (!reason) return null;
  switch (reason) {
    case "missing_fx":
      return t("balances.pnlHalt.missingFx");
    case "missing_account_currency":
      return t("balances.pnlHalt.missingAccountCurrency");
    case "missing_initial_pnl":
      return t("balances.pnlHalt.missingInitialPnl");
    case "missing_cost_basis":
      return t("balances.pnlHalt.missingCostBasis");
    case "arithmetic_overflow":
      return t("balances.pnlHalt.arithmeticOverflow");
    default:
      return t("balances.pnlHalt.unknown");
  }
}

/** pnlHaltText for a stop still in force: also says what to do about it. An
 *  archived account refuses adjustments, so its row gets the reason alone. */
function currentPnlHaltText(
  t: TFunction,
  { accountArchived, realizedPnlHaltReason }: Balance,
): string | null {
  if (!accountArchived) {
    if (realizedPnlHaltReason === "missing_fx") {
      return t("balances.pnlHalt.missingFxNow");
    }
    if (realizedPnlHaltReason === "missing_cost_basis") {
      return t("balances.pnlHalt.missingCostBasisNow");
    }
  }
  return pnlHaltText(t, realizedPnlHaltReason);
}

/** Why the row has no unrealized P&L and what brings it back. It is calculated
 *  anew on every read, so nothing has to be restarted. */
function unrealizedPnlHaltText(t: TFunction, row: Balance): string | null {
  const missing = row.unrealizedPnlMissingQuotes;
  switch (row.unrealizedPnlHaltReason) {
    case "missing_fx":
      return t("balances.pnlHalt.missingQuote", {
        count: missing.length,
        assets: missing.join(", "),
        currency: row.accountCurrency,
        pairs: missing
          .map((asset) => `${asset}/${row.accountCurrency}`)
          .join(", "),
      });
    case "missing_cost_basis":
      return row.accountArchived
        ? t("balances.pnlHalt.missingCostBasis")
        : t("balances.pnlHalt.missingCost");
    default:
      return pnlHaltText(t, row.unrealizedPnlHaltReason);
  }
}

type BalanceRangeKey =
  | "available"
  | "held"
  | "incoming"
  | "averageEntryPrice"
  | "realizedPnl"
  | "updatedAt";

type BalanceRangeDraft = {
  mode: RangeFilterMode;
  min: string;
  max: string;
  /** Asset the bounds are expressed in. Only meaningful for the keys in
   *  DENOMINATED_RANGE_KEYS, whose column is denominated per row rather than by
   *  the position asset, and required once such a condition is active. */
  currency: string;
};

type BalanceRangeDrafts = Record<BalanceRangeKey, BalanceRangeDraft>;

const EMPTY_BALANCE_RANGES: Record<BalanceRangeKey, BalanceRangeDraft> = {
  available: { mode: "all", min: "", max: "", currency: "" },
  held: { mode: "all", min: "", max: "", currency: "" },
  incoming: { mode: "all", min: "", max: "", currency: "" },
  averageEntryPrice: { mode: "all", min: "", max: "", currency: "" },
  realizedPnl: { mode: "all", min: "", max: "", currency: "" },
  updatedAt: { mode: "all", min: "", max: "", currency: "" },
};

const NUMERIC_RANGE_KEYS: Exclude<BalanceRangeKey, "updatedAt">[] = [
  "available",
  "held",
  "incoming",
  "averageEntryPrice",
  "realizedPnl",
];

/** Range keys whose column is denominated in the account currency rather than
 *  in the position asset. A threshold on one of these is not comparable until
 *  it names the asset it is expressed in, so the currency has no default. */
const DENOMINATED_RANGE_KEYS: BalanceRangeKey[] = [
  "averageEntryPrice",
  "realizedPnl",
];

function isDenominatedRangeKey(key: BalanceRangeKey): boolean {
  return DENOMINATED_RANGE_KEYS.includes(key);
}

/** Whether a denominated condition is missing the currency it needs. An
 *  inactive condition compares nothing and so needs no currency. */
function needsCurrency(
  denominated: boolean,
  draft: BalanceRangeDraft,
): boolean {
  return denominated && hasActiveRange(draft) && draft.currency === "";
}

/** Seed the balance range drafts from URL params so a shared link restores the
 *  full range filter set. Numeric ranges mirror the API `<key>Mode/Min/Max`
 *  params, plus `<key>Currency` for the denominated ones; the updatedAt range
 *  mirrors `updatedAtMode/updatedAfter/updatedBefore`. */
function balanceRangesFromParams(
  params: URLSearchParams,
  reader: LinkFilters,
): BalanceRangeDrafts {
  const ranges: BalanceRangeDrafts = {
    available: { ...EMPTY_BALANCE_RANGES.available },
    held: { ...EMPTY_BALANCE_RANGES.held },
    incoming: { ...EMPTY_BALANCE_RANGES.incoming },
    averageEntryPrice: { ...EMPTY_BALANCE_RANGES.averageEntryPrice },
    realizedPnl: { ...EMPTY_BALANCE_RANGES.realizedPnl },
    updatedAt: { ...EMPTY_BALANCE_RANGES.updatedAt },
  };
  // Keep operands editable for a refused mode, but ignore orphan bounds.
  function readMode(name: string, modes: readonly RangeFilterMode[]) {
    const mode = reader.one(name, modes, null);
    return reader.issues.some((issue) => issue.name === name) ? "all" : mode;
  }
  for (const key of NUMERIC_RANGE_KEYS) {
    const mode = readMode(key + "Mode", COUNT_MODES);
    if (mode !== null) {
      const draft = {
        mode,
        min: params.get(`${key}Min`) ?? "",
        max: params.get(`${key}Max`) ?? "",
        currency: textParam(params.get(`${key}Currency`)) ?? "",
      };
      ranges[key] =
        isDenominatedRangeKey(key) && needsCurrency(true, draft)
          ? { ...EMPTY_BALANCE_RANGES[key] }
          : draft;
    }
  }
  const updatedMode = readMode("updatedAtMode", UPDATED_AT_MODES);
  if (updatedMode !== null) {
    const after = params.get("updatedAfter") ?? "";
    const before = params.get("updatedBefore") ?? "";
    ranges.updatedAt = {
      mode: updatedMode,
      // A "less_than" link names its only operand updatedBefore.
      ...(updatedMode === "less_than"
        ? { min: before, max: "" }
        : { min: after, max: before }),
      currency: "",
    };
  }
  return ranges;
}

function cloneBalanceRanges(ranges: BalanceRangeDrafts): BalanceRangeDrafts {
  return {
    available: { ...ranges.available },
    held: { ...ranges.held },
    incoming: { ...ranges.incoming },
    averageEntryPrice: { ...ranges.averageEntryPrice },
    realizedPnl: { ...ranges.realizedPnl },
    updatedAt: { ...ranges.updatedAt },
  };
}

/** Serialize the active balance range drafts into a `URLSearchParams`, omitting
 *  ranges left at their default (`mode === "all"`). */
function appendBalanceRanges(
  query: URLSearchParams,
  ranges: BalanceRangeDrafts,
): void {
  for (const key of NUMERIC_RANGE_KEYS) {
    const draft = ranges[key];
    if (draft.mode === "all") {
      continue;
    }
    query.set(`${key}Mode`, draft.mode);
    if (draft.min.trim() !== "") {
      query.set(`${key}Min`, draft.min.trim());
    }
    if (draft.max.trim() !== "") {
      query.set(`${key}Max`, draft.max.trim());
    }
    if (isDenominatedRangeKey(key) && draft.currency !== "") {
      query.set(`${key}Currency`, draft.currency);
    }
  }
  const updated = ranges.updatedAt;
  if (updated.mode !== "all") {
    query.set("updatedAtMode", updated.mode);
    if (updated.min.trim() !== "") {
      query.set(
        updated.mode === "less_than" ? "updatedBefore" : "updatedAfter",
        updated.min.trim(),
      );
    }
    if (updated.max.trim() !== "") {
      query.set("updatedBefore", updated.max.trim());
    }
  }
}

function rangeValue(value: string): string {
  return value.trim();
}

/** The time condition of a history request, or nothing while an operand is
 *  missing. */
function historyAtFilter(
  mode: RangeFilterMode,
  min: string,
  max: string,
): Pick<GlobalAdjustmentsFilter, "atMode" | "atMin" | "atMax"> {
  const from = localDateTimeFilter(min);
  const to = localDateTimeFilter(max);
  if (from === "" || (mode === "between" && to === "")) {
    return {};
  }
  if (mode === "between") {
    return { atMode: mode, atMin: from, atMax: to };
  }
  return mode === "before"
    ? { atMode: mode, atMax: from }
    : { atMode: mode, atMin: from };
}

/** Translate one range draft into the API filter params. A denominated
 *  condition is dropped entirely while it names no currency: its bounds are not
 *  comparable against a per-row denominated column, so sending them would ask
 *  the server to compare across currencies. */
function addBalanceRange(
  filter: BalanceListFilters,
  key: Exclude<BalanceRangeKey, "updatedAt">,
  draft: BalanceRangeDraft,
) {
  const target = filter as Record<string, string | undefined>;
  const min = rangeValue(draft.min);
  const max = rangeValue(draft.max);
  const currency = draft.currency;
  if (draft.mode === "all") {
    return;
  }
  if (isDenominatedRangeKey(key) && currency === "") {
    return;
  }
  if (min === "" || (draft.mode === "between" && max === "")) {
    return;
  }
  target[`${key}Mode`] = draft.mode;
  if (
    draft.mode === "lt" ||
    draft.mode === "lte" ||
    draft.mode === "less_than"
  ) {
    target[`${key}Max`] = min;
  } else {
    target[`${key}Min`] = min;
    if (draft.mode === "between") {
      target[`${key}Max`] = max;
    }
  }
  if (isDenominatedRangeKey(key)) {
    target[`${key}Currency`] = currency;
  }
}

function addUpdatedAtRange(
  filter: BalanceListFilters,
  draft: BalanceRangeDraft,
) {
  const min = localDateTimeFilter(draft.min);
  const max = localDateTimeFilter(draft.max);
  if (draft.mode === "all") {
    return;
  }
  if ((draft.mode === "greater_than" || draft.mode === "after") && min !== "") {
    filter.updatedAtMode = draft.mode;
    filter.updatedAfter = min;
  } else if (
    (draft.mode === "less_than" || draft.mode === "before") &&
    min !== ""
  ) {
    filter.updatedAtMode = draft.mode;
    filter.updatedBefore = min;
  } else if (draft.mode === "between" && min !== "" && max !== "") {
    filter.updatedAtMode = draft.mode;
    filter.updatedAfter = min;
    filter.updatedBefore = max;
  }
}

/** Add every range that is complete to a list request. */
function addBalanceRanges(
  filter: BalanceListFilters,
  ranges: BalanceRangeDrafts,
) {
  for (const key of NUMERIC_RANGE_KEYS) {
    addBalanceRange(filter, key, ranges[key]);
  }
  addUpdatedAtRange(filter, ranges.updatedAt);
}

/** Summarize a range for its filter chip. A single-value mode shows `from`
 *  alone, where every range keeps its only operand. A denominated threshold
 *  shows the currency it was given in, so the chip states the same unit the
 *  comparison actually ran in. */
function rangeChipValue(
  operator: string,
  mode: RangeFilterMode,
  from: string,
  to: string,
  currency = "",
): string {
  const operands =
    mode === "between" ? [from.trim(), to.trim()] : [from.trim()];
  return [operator, ...operands, currency].filter(Boolean).join(" ");
}

function hasActiveRange(draft: BalanceRangeDraft): boolean {
  return (
    draft.mode !== "all" && (draft.min.trim() !== "" || draft.max.trim() !== "")
  );
}

/** One advanced-filter row. When the column is denominated per row rather than
 *  by the position asset, the row also carries the currency its bounds are
 *  given in: the threshold cannot be compared without it, so an active
 *  condition with no currency is reported inline and blocks Apply. */
function PositionRangeFilter({
  label,
  refused,
  draft,
  inputType = "text",
  denominated = false,
  currencySuggestions = [],
  onChange,
}: {
  label: string;
  refused: boolean;
  draft: BalanceRangeDraft;
  inputType?: "text" | "datetime-local";
  denominated?: boolean;
  currencySuggestions?: string[];
  onChange: (next: BalanceRangeDraft) => void;
}) {
  const { t } = useTranslation("positions");
  const { t: tc } = useTranslation();
  const operator =
    draft.mode === "all"
      ? inputType === "datetime-local"
        ? "after"
        : "eq"
      : draft.mode;
  // A refused bound is answered first; until it is a number the currency of the
  // threshold is not the question.
  const currencyMissing =
    needsCurrency(denominated, draft) &&
    isDecimalString(draft.min) &&
    (draft.mode !== "between" || isDecimalString(draft.max));
  const currencyFieldId = `position-filter-currency-${useId()}`;
  const currencyErrorId = `${currencyFieldId}-error`;
  return (
    <div className="grid gap-1">
      <FieldLabel>{label}</FieldLabel>
      <div
        className={cn(
          "grid gap-2",
          denominated &&
            "md:grid-cols-[minmax(0,1fr)_minmax(14rem,18rem)] md:items-start",
        )}
      >
        <div className="min-w-0">
          {inputType === "datetime-local" ? (
            <TimeRangeFilter
              operator={operator}
              refused={refused && draft.mode === "all"}
              from={draft.min}
              to={draft.max}
              fluid
              showPresets={false}
              operators={operatorOptions(tc, "time")}
              operatorAriaLabel={label}
              clearLabel={tc("filters.clearField")}
              onOperatorChange={(next) =>
                onChange({ ...draft, mode: next as RangeFilterMode })
              }
              onFromChange={(value) =>
                onChange({
                  ...draft,
                  mode:
                    draft.mode === "all"
                      ? (operator as RangeFilterMode)
                      : draft.mode,
                  min: value,
                })
              }
              onToChange={(value) =>
                onChange({
                  ...draft,
                  mode:
                    draft.mode === "all"
                      ? (operator as RangeFilterMode)
                      : draft.mode,
                  max: value,
                })
              }
            />
          ) : (
            <NumberRangeFilter
              operator={operator}
              refused={refused && draft.mode === "all"}
              min={draft.min}
              max={draft.max}
              fluid
              operators={operatorOptions(tc, "number")}
              operatorAriaLabel={label}
              clearLabel={tc("filters.clearField")}
              onOperatorChange={(next) =>
                onChange({ ...draft, mode: next as RangeFilterMode })
              }
              onMinChange={(value) =>
                onChange({
                  ...draft,
                  mode:
                    draft.mode === "all"
                      ? (operator as RangeFilterMode)
                      : draft.mode,
                  min: value,
                })
              }
              onMaxChange={(value) =>
                onChange({
                  ...draft,
                  mode:
                    draft.mode === "all"
                      ? (operator as RangeFilterMode)
                      : draft.mode,
                  max: value,
                })
              }
            />
          )}
        </div>
        {denominated && (
          <div className="flex min-w-0 items-center gap-2">
            <Label
              htmlFor={currencyFieldId}
              className="shrink-0 whitespace-nowrap text-muted-lt"
            >
              {t("filters.currency.label")}
            </Label>
            <div className="min-w-0 flex-1">
              <Autocomplete
                trim={true}
                id={currencyFieldId}
                value={draft.currency}
                spellCheck={false}
                placeholder={t("assets:createAsset.codeLabel")}
                suggestions={currencySuggestions}
                aria-invalid={currencyMissing}
                aria-errormessage={
                  currencyMissing ? currencyErrorId : undefined
                }
                aria-label={t("filters.currency.ariaLabel", { field: label })}
                className="h-8 text-xs"
                clearLabel={tc("filters.clearField")}
                onClear={() => onChange({ ...draft, currency: "" })}
                onChange={(currency) => onChange({ ...draft, currency })}
              />
            </div>
          </div>
        )}
      </div>
      {denominated && currencyMissing && (
        <p
          id={currencyErrorId}
          className="w-full text-[0.6875rem] text-[var(--danger)]"
        >
          {t("filters.currency.required")}
        </p>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Balances table - adjustment panel
// ---------------------------------------------------------------------------

/** The balance table's column count: the account column shows only while
 *  accounts are shown, the adjustment column only when adjusting is allowed. */
function balanceTableCols(canAdjust: boolean): number {
  return (accountScope().showsAccounts ? 10 : 9) + (canAdjust ? 1 : 0);
}
const DRAFT_ADJUSTMENT_KEY = "__draft__";

interface AmountDraftState {
  mode: AdjustmentMode;
  value: string;
}

interface BoundsDraftState {
  lower: string;
  upper: string;
}

function emptyAmountDraft(): AmountDraftState {
  return { mode: "absolute", value: "" };
}

function emptyBoundsDraft(): BoundsDraftState {
  return { lower: "", upper: "" };
}

function amountResult(
  current: string | undefined,
  field: AmountDraftState,
): string | null {
  if (!isDecimal(field.value)) {
    return null;
  }
  if (field.mode === "absolute") {
    return field.value;
  }
  return addDecimalStrings((current ?? "").trim() || "0", field.value);
}

function boundsHaveValue(bounds: BoundsDraftState): boolean {
  return bounds.lower !== "" || bounds.upper !== "";
}

function boundsAreValid(bounds: BoundsDraftState): boolean {
  return isOptionalDecimal(bounds.lower) && isOptionalDecimal(bounds.upper);
}

function buildBoundsDraft(bounds: BoundsDraftState): BoundsPair | undefined {
  const pair: BoundsPair = {};
  if (bounds.lower !== "") {
    pair.lower = bounds.lower;
  }
  if (bounds.upper !== "") {
    pair.upper = bounds.upper;
  }
  return pair.lower || pair.upper ? pair : undefined;
}

function AveragePriceIntentRow({
  current,
  currency,
  value,
  disabled,
  onChange,
  onSubmit,
}: {
  current: string | undefined;
  currency: string;
  value: string;
  disabled: boolean;
  onChange: (next: string) => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("positions");
  const result = isDecimal(value) ? value : null;
  const label = t("balances.columns.avgEntryPrice");

  return (
    <div className="grid gap-4 border-t border-border px-3 py-3 md:grid-cols-[minmax(8rem,1fr)_8rem_minmax(10rem,1.2fr)_minmax(8rem,1fr)] md:items-end md:has-[[aria-invalid=true]]:items-start">
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted">
          {label}
        </p>
        <p className="nums mt-1 text-sm text-text">
          <DenominatedAmount value={current} currency={currency} />
        </p>
      </div>
      <div className="flex flex-col gap-y-1">
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted md:hidden">
          {t("panel.columns.intent")}
        </p>
        <div
          className="flex h-8 items-center rounded-card border border-border bg-surface px-3 text-xs text-muted-lt"
          aria-label={t("panel.modeAriaLabel", { field: label })}
        >
          {t("dialog.mode.absolute")}
        </div>
      </div>
      <div className="flex flex-col gap-y-1">
        <Label htmlFor="adjust-average-entry-price" className="md:hidden">
          {t("panel.columns.amount")}
        </Label>
        <NumberStepper
          id="adjust-average-entry-price"
          value={value}
          valueType="price"
          spellCheck={false}
          placeholder={t("panel.noChange")}
          inputClassName="h-8 text-right text-xs"
          disabled={disabled}
          aria-label={t("dialog.fields.avgEntryPrice")}
          clearLabel={t("common:filters.clearField")}
          onClear={() => onChange("")}
          onChange={onChange}
          customValidity={decimalRefusal(t, value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              onSubmit();
            }
          }}
        />
      </div>
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted md:hidden">
          {t("panel.columns.result")}
        </p>
        <p
          className={cn(
            "nums mt-1 text-sm md:pr-3 md:text-right",
            result ? "text-text" : "text-muted-lt",
          )}
        >
          {result
            ? formatDecimal(result)
            : value === ""
              ? t("panel.noChange")
              : "-"}
        </p>
      </div>
    </div>
  );
}

function RealizedPnlIntentRow({
  current,
  currency,
  value,
  disabled,
  onChange,
  onSubmit,
}: {
  current: string | undefined;
  currency: string;
  value: string;
  disabled: boolean;
  onChange: (next: string) => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("positions");
  const result = isDecimal(value) ? value : null;
  const label = t("balances.columns.realizedPnl");

  return (
    <div className="grid gap-4 border-t border-border px-3 py-3 md:grid-cols-[minmax(8rem,1fr)_8rem_minmax(10rem,1.2fr)_minmax(8rem,1fr)] md:items-end md:has-[[aria-invalid=true]]:items-start">
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted">
          {label}
        </p>
        <p className="nums mt-1 text-sm text-text">
          <DenominatedAmount
            value={current && pnlDigits(current)}
            currency={currency}
            signed
          />
        </p>
      </div>
      <div className="flex flex-col gap-y-1">
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted md:hidden">
          {t("panel.columns.intent")}
        </p>
        <div
          className="flex h-8 items-center rounded-card border border-border bg-surface px-3 text-xs text-muted-lt"
          aria-label={t("panel.modeAriaLabel", { field: label })}
        >
          {t("dialog.mode.absolute")}
        </div>
      </div>
      <div className="flex flex-col gap-y-1">
        <Label htmlFor="adjust-realized-pnl" className="md:hidden">
          {t("panel.columns.amount")}
        </Label>
        <NumberStepper
          id="adjust-realized-pnl"
          value={value}
          min={null}
          spellCheck={false}
          placeholder={t("panel.noChange")}
          inputClassName="h-8 text-right text-xs"
          disabled={disabled}
          aria-label={t("dialog.fields.realizedPnl")}
          clearLabel={t("common:filters.clearField")}
          onClear={() => onChange("")}
          onChange={onChange}
          customValidity={decimalRefusal(t, value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              onSubmit();
            }
          }}
        />
      </div>
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted md:hidden">
          {t("panel.columns.result")}
        </p>
        <p
          className={cn(
            "nums mt-1 text-sm md:pr-3 md:text-right",
            result ? "text-text" : "text-muted-lt",
          )}
        >
          {result
            ? formatDecimal(pnlDigits(result), { signed: true })
            : value === ""
              ? t("panel.noChange")
              : "-"}
        </p>
      </div>
    </div>
  );
}

type ProceedsDraft = AmountFieldState & { currency: string; cost: string };

function proceedsDraft(
  seed?: Adjustment["request"]["shortProceeds"],
): ProceedsDraft {
  return seed
    ? {
        ...seed.amount,
        enabled: true,
        currency: seed.currency,
        cost: seed.costBasis ?? "",
      }
    : { ...emptyAmount(), currency: "", cost: "" };
}

/** Whether a cost can be stated for the chosen currency. Proceeds in the
 *  account currency cost themselves; an empty `accountCurrency` is one the
 *  editor does not know. */
function takesProceedsCost(
  { currency }: ProceedsDraft,
  accountCurrency: string,
): boolean {
  return accountCurrency === "" || currency !== accountCurrency;
}

/** The adjustment the draft asks for, or the first error in it. `atCost` marks
 *  an error of the cost field. A number field shows its own "invalidDecimal";
 *  the editors show the other errors. */
function proceedsIntent(field: ProceedsDraft, accountCurrency = "") {
  if (!field.enabled) return {};
  const cost =
    field.cost !== "" && takesProceedsCost(field, accountCurrency)
      ? { costBasis: field.cost }
      : null;
  if (cost && !isDecimal(field.cost))
    return { error: "panel.invalidDecimal" as const, atCost: true };
  if (field.value === "")
    return cost
      ? { error: "panel.proceedsAmountRequired" as const, atCost: true }
      : {};
  if (!isDecimal(field.value))
    return { error: "panel.invalidDecimal" as const };
  if (!hasValue(field.currency))
    return { error: "panel.currencyRequired" as const };
  if (cost && field.mode === "absolute" && !isNonZeroAmount(field.value))
    return { error: "panel.proceedsCostWithoutAmount" as const, atCost: true };
  return {
    pair: {
      currency: field.currency,
      amount: { mode: field.mode, value: field.value },
      ...cost,
    },
  };
}

/** The cost of the proceeds in the account currency, for both editors. */
function ProceedsCostField({
  id,
  className,
  field,
  accountCurrency = "",
  intent,
  disabled,
  onChange,
  onSubmit,
}: {
  id: string;
  className: string;
  field: ProceedsDraft;
  accountCurrency?: string;
  intent: ReturnType<typeof proceedsIntent>;
  disabled: boolean;
  onChange: (value: ProceedsDraft) => void;
  onSubmit?: () => void;
}) {
  const { t } = useTranslation("positions");
  if (!takesProceedsCost(field, accountCurrency)) return null;
  return (
    <div className={cn("flex flex-col gap-y-1.5", className)}>
      <Label htmlFor={id}>{t("panel.proceedsCost")}</Label>
      <NumberStepper
        id={id}
        value={field.cost}
        min={null}
        customValidity={decimalRefusal(t, field.cost)}
        spellCheck={false}
        inputClassName="text-xs"
        disabled={disabled}
        clearLabel={t("common:filters.clearField")}
        onClear={() => onChange({ ...field, cost: "" })}
        onChange={(cost) => onChange({ ...field, cost })}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            onSubmit?.();
          }
        }}
      />
      {intent.atCost && intent.error !== "panel.invalidDecimal" && (
        <p className="text-xs text-[var(--danger)]">{t(intent.error)}</p>
      )}
      <p className="text-[0.6875rem] text-muted">
        {t("panel.proceedsCostHint")}
      </p>
    </div>
  );
}

function ShortProceedsIntentRow({
  balance,
  asset,
  field,
  disabled,
  onChange,
  onSubmit,
  intent,
}: {
  balance?: Balance;
  asset: string;
  field: ProceedsDraft;
  disabled: boolean;
  onChange: (value: ProceedsDraft) => void;
  onSubmit: () => void;
  intent: ReturnType<typeof proceedsIntent>;
}) {
  const { t } = useTranslation("positions");
  const currency = field.currency;
  const current = balance ? (
    currency ? (
      <DenominatedAmount
        value={
          balance.shortProceeds.find((p) => p.currency === currency)?.amount ??
          "0"
        }
        currency={currency}
      />
    ) : (
      "-"
    )
  ) : (
    t("panel.unknown")
  );
  return (
    <>
      <AmountIntentRow
        id="proceeds"
        label={t("balances.columns.shortProceeds")}
        current={undefined}
        field={field}
        disabled={disabled}
        onChange={(next) => onChange({ ...field, ...next })}
        onSubmit={onSubmit}
        proceeds={{
          current,
          currency: (
            <AssetCodeField
              id="adjust-proceeds-currency"
              trim
              explicitSelection
              placeholderLabel
              label={t("panel.proceedsCurrency")}
              exclude={asset}
              disabled={disabled}
              value={field.currency}
              onChange={(currency) => onChange({ ...field, currency })}
            />
          ),
          error:
            intent.error &&
            !intent.atCost &&
            intent.error !== "panel.invalidDecimal"
              ? t(intent.error)
              : undefined,
        }}
      />
      <ProceedsCostField
        id="adjust-proceeds-cost"
        className="px-3 pb-3"
        field={field}
        accountCurrency={balance?.accountCurrency}
        intent={intent}
        disabled={disabled}
        onChange={onChange}
        onSubmit={onSubmit}
      />
    </>
  );
}

function AmountIntentRow({
  proceeds,
  id,
  label,
  current,
  field,
  disabled,
  onChange,
  onSubmit,
}: {
  id: string;
  label: string;
  current: string | undefined;
  proceeds?: {
    current: ReactNode;
    currency: ReactNode;
    error?: string;
  };
  field: AmountDraftState;
  disabled: boolean;
  onChange: (next: AmountDraftState) => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("positions");
  const result = proceeds ? null : amountResult(current, field);
  const accepted = isDecimal(field.value);
  // A right amount over a current value that cannot be read has no result.
  const invalid = proceeds ? !!proceeds.error : accepted && result === null;

  return (
    <div className="grid gap-4 border-t border-border px-3 py-3 md:grid-cols-[minmax(8rem,1fr)_8rem_minmax(10rem,1.2fr)_minmax(8rem,1fr)] md:items-end md:has-[[aria-invalid=true]]:items-start">
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted">
          {label}
          {proceeds && (
            <VideoGuideButton
              video="shortProceeds"
              size="link"
              className="ml-1 align-middle"
            />
          )}
        </p>
        <p className="nums mt-1 text-sm text-text">
          {proceeds ? proceeds.current : current ? formatDecimal(current) : "-"}
        </p>
      </div>
      <div className="flex flex-col gap-y-1">
        {proceeds?.currency}
        <Label htmlFor={`adjust-${id}-mode`} className="md:hidden">
          {t("panel.columns.intent")}
        </Label>
        <Select
          value={field.mode}
          onValueChange={(v) =>
            onChange({ ...field, mode: v as AdjustmentMode })
          }
          disabled={disabled}
        >
          <SelectTrigger
            id={`adjust-${id}-mode`}
            className="h-8 text-xs"
            aria-label={t("panel.modeAriaLabel", { field: label })}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="absolute">
              {t("dialog.mode.absolute")}
            </SelectItem>
            <SelectItem value="delta">{t("dialog.mode.delta")}</SelectItem>
          </SelectContent>
        </Select>
      </div>
      <div className="flex flex-col gap-y-1">
        <Label htmlFor={`adjust-${id}-value`} className="md:hidden">
          {t("panel.columns.amount")}
        </Label>
        <NumberStepper
          id={`adjust-${id}-value`}
          value={field.value}
          valueType="quantity"
          spellCheck={false}
          placeholder={t("panel.noChange")}
          inputClassName="h-8 text-right text-xs"
          disabled={disabled}
          aria-label={t("panel.amountAriaLabel", { field: label })}
          clearLabel={t("common:filters.clearField")}
          onClear={() => onChange({ ...field, value: "" })}
          onChange={(value) => onChange({ ...field, value })}
          customValidity={decimalRefusal(t, field.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              onSubmit();
            }
          }}
        />
      </div>
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted md:hidden">
          {t("panel.columns.result")}
        </p>
        <p
          className={cn(
            "nums mt-1 text-sm md:pr-3 md:text-right",
            invalid
              ? "text-[var(--danger)]"
              : result
                ? "text-text"
                : "text-muted-lt",
          )}
        >
          {proceeds?.error ??
            (invalid
              ? t("panel.invalidDecimalShort")
              : result
                ? formatDecimal(result)
                : field.value === ""
                  ? t("panel.noChange")
                  : "-")}
        </p>
      </div>
    </div>
  );
}

function BoundsIntentRow({
  id,
  label,
  field,
  disabled,
  onChange,
  onSubmit,
}: {
  id: string;
  label: string;
  field: BoundsDraftState;
  disabled: boolean;
  onChange: (next: BoundsDraftState) => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("positions");

  return (
    <div className="grid gap-2 border-t border-border px-3 py-3 md:grid-cols-[minmax(8rem,1fr)_minmax(8rem,1fr)_minmax(8rem,1fr)] md:items-end md:has-[[aria-invalid=true]]:items-start">
      <div>
        <p className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted">
          {label}
        </p>
      </div>
      <div className="flex flex-col gap-y-1">
        <Label htmlFor={`adjust-${id}-lower`}>{t("dialog.bounds.lower")}</Label>
        <NumberStepper
          id={`adjust-${id}-lower`}
          value={field.lower}
          min={null}
          spellCheck={false}
          placeholder={t("panel.noChange")}
          inputClassName="h-8 text-right text-xs"
          disabled={disabled}
          clearLabel={t("common:filters.clearField")}
          onClear={() => onChange({ ...field, lower: "" })}
          onChange={(lower) => onChange({ ...field, lower })}
          customValidity={decimalRefusal(t, field.lower)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              onSubmit();
            }
          }}
        />
      </div>
      <div className="flex flex-col gap-y-1">
        <Label htmlFor={`adjust-${id}-upper`}>{t("dialog.bounds.upper")}</Label>
        <NumberStepper
          id={`adjust-${id}-upper`}
          value={field.upper}
          min={null}
          spellCheck={false}
          placeholder={t("panel.noChange")}
          inputClassName="h-8 text-right text-xs"
          disabled={disabled}
          clearLabel={t("common:filters.clearField")}
          onClear={() => onChange({ ...field, upper: "" })}
          onChange={(upper) => onChange({ ...field, upper })}
          customValidity={decimalRefusal(t, field.upper)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              onSubmit();
            }
          }}
        />
      </div>
    </div>
  );
}

interface AdjustmentDecision {
  adjustment: Adjustment;
  account: string;
  asset: string;
  time: string;
}

type AdjustmentNotice = AdjustmentDecision | { warning: string };

interface AdjustmentSubmission {
  busy: boolean;
  setBusy: (busy: boolean) => void;
  onDone: () => void;
  onStart: () => void;
  onGone: (notice: AdjustmentNotice) => void;
}

type CreateAdjustment = ReturnType<typeof useOfficerApi>["createAdjustment"];

function useAdjustmentSubmission(
  { onStart, onGone, onDone, setBusy }: AdjustmentSubmission,
  open: boolean,
) {
  const { createAdjustment } = useOfficerApi();
  const { t } = useTranslation("positions");
  const [error, setError] = useState<string | null>(null);
  const [outcome, setOutcome] = useState<Adjustment | null>(null);
  // What this editor shows; the page takes it over once the editor does not.
  const notice = useRef<AdjustmentNotice | null>(null);
  const release = useCallback(() => {
    if (notice.current) onGone(notice.current);
    notice.current = null;
  }, [onGone]);
  // A refresh may remove the row after the response reached its editor.
  useLayoutEffect(() => {
    if (open) return release;
  }, [open, release]);

  const showError = useCallback(
    (message: string | null) => {
      if (notice.current && "warning" in notice.current) release();
      setError(message);
    },
    [release],
  );

  const reset = useCallback(() => {
    showError(null);
    notice.current = null;
    setOutcome(null);
  }, [showError]);

  async function send(
    args: Parameters<CreateAdjustment>,
    current: () => boolean,
    ask: (error: unknown) => boolean,
  ) {
    const [account, body] = args;
    const now = new Date().toISOString();
    const sent = {
      account,
      asset: body.asset,
      time: formatDate(now) + " " + formatTime(now),
    };
    reset();
    onStart();
    setBusy(true);
    try {
      const result = await createAdjustment(...args);
      if (result) {
        const expected = body.shortProceeds;
        const returned = result.request.shortProceeds;
        if (
          expected?.currency !== returned?.currency ||
          expected?.amount.mode !== returned?.amount.mode ||
          expected?.amount.value !== returned?.amount.value ||
          expected?.costBasis !== returned?.costBasis ||
          (expected &&
            (account !== result.account || body.asset !== result.request.asset))
        ) {
          throw new ApiError(t("panel.mismatch"), "internal");
        }
        const decision = { ...sent, adjustment: result };
        if (current()) {
          notice.current = decision;
          setOutcome(result);
        } else onGone(decision);
      }
    } catch (err) {
      let uncertain = false;
      const message = mutationErrorMessage(
        err,
        (message) => {
          uncertain = true;
          return t("panel.uncertain", { ...sent, message });
        },
        (status) => status >= 400 && status < 500,
      );
      if (!uncertain) {
        if (current() && !ask(err)) setError(message);
        return;
      }
      const warning = { warning: message };
      if (current()) {
        notice.current = warning;
        setError(message);
      } else onGone(warning);
    } finally {
      setBusy(false);
    }
    onDone();
  }
  return { send, reset, error, setError: showError, outcome };
}

function AdjustmentPanel({
  balance,
  initialAccount,
  initialAsset,
  accountSuggestions,
  assetSuggestions,
  lockIdentity,
  submission,
  onClose,
}: {
  balance?: Balance;
  initialAccount: string;
  initialAsset: string;
  accountSuggestions: string[];
  assetSuggestions: string[];
  lockIdentity: boolean;
  submission: AdjustmentSubmission;
  onClose: () => void;
}) {
  const { t } = useTranslation("positions");
  const { t: tc } = useTranslation();
  const { busy } = submission;
  const { send, reset, error, setError, outcome } = useAdjustmentSubmission(
    submission,
    true,
  );
  const panelRef = useRef<HTMLDivElement>(null);
  const focusInsideRef = useRef(false);
  useEffect(() => {
    const previousFocus = document.activeElement;
    panelRef.current?.focus();
    return () => {
      if (
        focusInsideRef.current &&
        previousFocus instanceof HTMLElement &&
        previousFocus.isConnected
      ) {
        previousFocus.focus();
      }
    };
  }, []);
  const { showsAccounts } = accountScope();
  // While accounts are hidden the field is not rendered, so the default
  // account seeded here is what every request of this panel carries.
  const [account, setAccount] = useState(
    accountScope().accountFor(initialAccount),
  );
  const [asset, setAsset] = useState(initialAsset);
  const [type, setType] = useState<AdjustmentType | "">("");
  const [available, setAvailable] =
    useState<AmountDraftState>(emptyAmountDraft);
  const [held, setHeld] = useState<AmountDraftState>(emptyAmountDraft);
  const [incoming, setIncoming] = useState<AmountDraftState>(emptyAmountDraft);
  const [avgPrice, setAvgPrice] = useState("");
  const [realizedPnl, setRealizedPnl] = useState("");
  const [proceeds, setProceeds] = useState(() => ({
    ...proceedsDraft(),
    enabled: true,
  }));
  const intent = proceedsIntent(proceeds, balance?.accountCurrency);
  const [balanceBounds, setBalanceBounds] =
    useState<BoundsDraftState>(emptyBoundsDraft);
  const [heldBounds, setHeldBounds] =
    useState<BoundsDraftState>(emptyBoundsDraft);
  const [incomingBounds, setIncomingBounds] =
    useState<BoundsDraftState>(emptyBoundsDraft);
  const [boundsOpen, setBoundsOpen] = useState(false);

  const localAccountSuggestionResult = useAccountCodeSuggestions(
    account,
    !lockIdentity && showsAccounts,
  );
  const localAssetSuggestionResult = useAssetCodeSuggestions(
    asset,
    !lockIdentity,
  );
  const mergedAccountSuggestions = useMemo(
    () =>
      mergeCodeSuggestions(
        accountSuggestions,
        localAccountSuggestionResult.codes,
      ),
    [accountSuggestions, localAccountSuggestionResult.codes],
  );
  const mergedAssetSuggestions = useMemo(
    () =>
      mergeCodeSuggestions(assetSuggestions, localAssetSuggestionResult.codes),
    [assetSuggestions, localAssetSuggestionResult.codes],
  );

  const trimAccount = account;
  const trimAsset = asset;
  const amountFields = [
    { current: balance?.available, field: available },
    { current: balance?.held, field: held },
    { current: balance?.incoming, field: incoming },
  ];
  const hasAmountChange = amountFields.some(({ field }) => field.value !== "");
  const averageEntryPriceAllowed =
    avgPrice === "" ||
    realizedPnl !== "" ||
    balance !== undefined ||
    !!intent.pair ||
    amountFields.some(({ current, field }) => {
      const result = amountResult(current, field);
      const parsed = result === null ? null : parseDecimal(result);
      return parsed !== null && parsed.units !== 0n;
    });
  const amountFieldsValid = amountFields.every(({ current, field }) => {
    if (field.value === "") {
      return true;
    }
    return amountResult(current, field) !== null;
  });
  const avgPriceValid = isOptionalDecimal(avgPrice);
  const realizedPnlValid = isOptionalDecimal(realizedPnl);
  const allBoundsValid =
    boundsAreValid(balanceBounds) &&
    boundsAreValid(heldBounds) &&
    boundsAreValid(incomingBounds);
  const hasBoundsChange =
    boundsHaveValue(balanceBounds) ||
    boundsHaveValue(heldBounds) ||
    boundsHaveValue(incomingBounds);
  const boundsChangeCount = [balanceBounds, heldBounds, incomingBounds].filter(
    boundsHaveValue,
  ).length;
  const hasChanges =
    hasAmountChange ||
    !!intent.pair ||
    avgPrice !== "" ||
    realizedPnl !== "" ||
    hasBoundsChange;
  const hasFilledField =
    (!lockIdentity &&
      ((showsAccounts && hasValue(account)) || hasValue(asset))) ||
    type !== "" ||
    hasValue(proceeds.currency) ||
    proceeds.value !== "" ||
    proceeds.cost !== "" ||
    proceeds.mode !== "absolute" ||
    hasChanges;
  const canSubmit =
    trimAccount !== "" &&
    trimAsset !== "" &&
    hasChanges &&
    !intent.error &&
    averageEntryPriceAllowed &&
    amountFieldsValid &&
    avgPriceValid &&
    realizedPnlValid &&
    allBoundsValid &&
    !busy;

  const resetAllFields = () => {
    if (!lockIdentity) {
      setAccount(accountScope().accountFor(""));
      setAsset("");
    }
    setType("");
    setAvailable(emptyAmountDraft());
    setHeld(emptyAmountDraft());
    setIncoming(emptyAmountDraft());
    setProceeds({ ...proceedsDraft(), enabled: true });
    setAvgPrice("");
    setRealizedPnl("");
    setBalanceBounds(emptyBoundsDraft());
    setHeldBounds(emptyBoundsDraft());
    setIncomingBounds(emptyBoundsDraft());
    reset();
  };

  const registration = useAssetConfirmation(
    JSON.stringify([
      lockIdentity,
      available,
      account,
      asset,
      type,
      held,
      incoming,
      proceeds,
      avgPrice,
      realizedPnl,
      balanceBounds,
      heldBounds,
      incomingBounds,
    ]),
  );
  const submit = async (
    missingAccount: MissingAccountPolicy = "reject",
    missingAsset: MissingAssetPolicy = "reject",
  ) => {
    if (busy || intent.error) return;
    if (!trimAccount) {
      setError(t("dialog.error.accountRequired"));
      return;
    }
    if (!trimAsset) {
      setError(t("dialog.error.assetRequired"));
      return;
    }
    if (type === "") {
      setError(t("dialog.error.typeRequired"));
      return;
    }
    if (!hasChanges) {
      setError(t("panel.noChangesError"));
      return;
    }
    if (
      !amountFieldsValid ||
      !avgPriceValid ||
      !realizedPnlValid ||
      !allBoundsValid
    ) {
      // The field, the closed bounds or the result column shows this refusal.
      setError(null);
      return;
    }
    if (!averageEntryPriceAllowed) {
      setError(t("panel.positionAmountRequired"));
      return;
    }
    const body: Parameters<CreateAdjustment>[1] = {
      type,
      asset: trimAsset,
    };
    if (available.value !== "") {
      body.balance = { mode: available.mode, value: available.value };
    }
    if (held.value !== "") {
      body.held = { mode: held.mode, value: held.value };
    }
    if (incoming.value !== "") {
      body.incoming = { mode: incoming.mode, value: incoming.value };
    }
    if (avgPrice !== "") {
      body.averageEntryPrice = avgPrice;
    }
    if (realizedPnl !== "") {
      body.realizedPnl = realizedPnl;
    }
    const bb = buildBoundsDraft(balanceBounds);
    if (bb) {
      body.balanceBounds = bb;
    }
    const hb = buildBoundsDraft(heldBounds);
    if (hb) {
      body.heldBounds = hb;
    }
    const ib = buildBoundsDraft(incomingBounds);
    if (ib) {
      body.incomingBounds = ib;
    }
    if (intent.pair) body.shortProceeds = intent.pair;
    await send(
      [trimAccount, body, missingAccount, missingAsset],
      registration.begin(),
      (err) =>
        registration.askWrite(
          err,
          lockIdentity ? "" : trimAccount,
          trimAsset,
          missingAccount,
          missingAsset,
          submit,
          "positions",
        ),
    );
  };

  // Fields stay editable after a submit so the operator can tweak the same
  // values and submit again; the outcome banner reflects the latest result.
  const disabled = busy;

  return (
    <>
      <div
        ref={panelRef}
        tabIndex={-1}
        role="region"
        aria-label={t("panel.title")}
        className="flex flex-col gap-y-4 border-l-2 border-l-accent bg-surface-2 px-4 py-4"
        onFocusCapture={() => {
          focusInsideRef.current = true;
        }}
        onBlurCapture={(event) => {
          const nextFocus = event.relatedTarget;
          if (
            !(nextFocus instanceof Node) ||
            !event.currentTarget.contains(nextFocus)
          ) {
            focusInsideRef.current = false;
          }
        }}
        onKeyDown={(event) => {
          if (event.key !== "Escape") {
            return;
          }
          const target = event.target;
          if (
            target instanceof HTMLElement &&
            target.getAttribute("role") === "combobox" &&
            target.getAttribute("aria-expanded") === "true"
          ) {
            return;
          }
          onClose();
        }}
      >
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <SlidersHorizontal className="h-3.5 w-3.5 text-accent" />
              <p className="text-sm font-bold text-text">{t("panel.title")}</p>
            </div>
          </div>
          <Button
            variant="ghost"
            size="sm"
            onClick={onClose}
            aria-label={tc("actions.close")}
          >
            <X className="h-3.5 w-3.5" />
          </Button>
        </div>

        <div className={cn("grid gap-3", showsAccounts && "md:grid-cols-2")}>
          {showsAccounts && (
            <div className="flex flex-col gap-y-1.5">
              <Label htmlFor="adjust-panel-account">
                {t("dialog.fields.account")}
              </Label>
              <Autocomplete
                trim={true}
                id="adjust-panel-account"
                value={account}
                spellCheck={false}
                placeholder={t("accounts:createAccount.codeLabel")}
                suggestions={mergedAccountSuggestions}
                disabled={disabled || lockIdentity}
                onChange={setAccount}
                onClear={() => setAccount("")}
                clearLabel={t("common:filters.clearField")}
              />
            </div>
          )}
          <div className="flex flex-col gap-y-1.5">
            <Label htmlFor="adjust-panel-asset">
              {t("dialog.fields.asset")}
            </Label>
            <Autocomplete
              trim={true}
              id="adjust-panel-asset"
              value={asset}
              spellCheck={false}
              placeholder={t("assets:createAsset.codeLabel")}
              suggestions={mergedAssetSuggestions}
              disabled={disabled || lockIdentity}
              onChange={setAsset}
              onClear={() => setAsset("")}
              clearLabel={t("common:filters.clearField")}
            />
            <CodeSuggestionFailure
              kind="asset"
              failed={localAssetSuggestionResult.failed}
            />
          </div>
        </div>

        <AdjustmentTypeField
          value={type}
          onChange={setType}
          disabled={disabled}
        />

        <div className="border border-border bg-bg">
          <div className="grid grid-cols-[minmax(8rem,1fr)_8rem_minmax(10rem,1.2fr)_minmax(8rem,1fr)] gap-4 px-3 py-2 text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted max-md:hidden">
            <span>{t("panel.columns.current")}</span>
            <span>{t("panel.columns.intent")}</span>
            <span>{t("panel.columns.amount")}</span>
            <span className="text-right">{t("panel.columns.result")}</span>
          </div>
          <AmountIntentRow
            id="available"
            label={t("balances.columns.available")}
            current={balance?.available}
            field={available}
            disabled={disabled}
            onChange={setAvailable}
            onSubmit={() => void submit()}
          />
          <AmountIntentRow
            id="held"
            label={t("balances.columns.held")}
            current={balance?.held}
            field={held}
            disabled={disabled}
            onChange={setHeld}
            onSubmit={() => void submit()}
          />
          <AmountIntentRow
            id="incoming"
            label={t("balances.columns.incoming")}
            current={balance?.incoming}
            field={incoming}
            disabled={disabled}
            onChange={setIncoming}
            onSubmit={() => void submit()}
          />
          <AveragePriceIntentRow
            current={balance?.averageEntryPrice}
            currency={balance?.accountCurrency ?? ""}
            value={avgPrice}
            disabled={disabled}
            onChange={setAvgPrice}
            onSubmit={() => void submit()}
          />
          <RealizedPnlIntentRow
            current={balance?.realizedPnl}
            currency={balance?.accountCurrency ?? ""}
            value={realizedPnl}
            disabled={disabled}
            onChange={setRealizedPnl}
            onSubmit={() => void submit()}
          />
          <ShortProceedsIntentRow
            balance={balance}
            asset={asset}
            field={proceeds}
            intent={intent}
            disabled={disabled}
            onChange={setProceeds}
            onSubmit={() => void submit()}
          />
        </div>

        <div className="border border-border bg-bg">
          <button
            type="button"
            className="flex w-full items-center justify-between gap-3 px-3 py-2 text-left transition-colors hover:bg-surface-hover"
            aria-expanded={boundsOpen}
            aria-controls="adjust-bounds-panel"
            onClick={() => setBoundsOpen((open) => !open)}
          >
            <span className="flex items-center gap-2">
              {boundsOpen ? (
                <ChevronDown className="h-3.5 w-3.5 text-muted-lt" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5 text-muted-lt" />
              )}
              <span className="text-[0.625rem] font-bold uppercase tracking-[0.07em] text-muted">
                {t("dialog.bounds.sectionLabel")}
              </span>
            </span>
            <Badge
              variant={
                allBoundsValid
                  ? boundsChangeCount > 0
                    ? "accent"
                    : "neutral"
                  : "danger"
              }
            >
              {allBoundsValid
                ? boundsChangeCount > 0
                  ? `${boundsChangeCount}/3`
                  : t("panel.noChange")
                : t("panel.invalidDecimalShort")}
            </Badge>
          </button>
          {boundsOpen && (
            <div id="adjust-bounds-panel">
              <BoundsIntentRow
                id="balance-bounds"
                label={t("dialog.bounds.balanceLabel")}
                field={balanceBounds}
                disabled={disabled}
                onChange={setBalanceBounds}
                onSubmit={() => void submit()}
              />
              <BoundsIntentRow
                id="held-bounds"
                label={t("dialog.bounds.heldLabel")}
                field={heldBounds}
                disabled={disabled}
                onChange={setHeldBounds}
                onSubmit={() => void submit()}
              />
              <BoundsIntentRow
                id="incoming-bounds"
                label={t("dialog.bounds.incomingLabel")}
                field={incomingBounds}
                disabled={disabled}
                onChange={setIncomingBounds}
                onSubmit={() => void submit()}
              />
            </div>
          )}
        </div>

        {outcome && <AdjustOutcomeView adjustment={outcome} />}
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}

        <div className="flex flex-wrap justify-end gap-2 border-t border-border pt-3">
          <Button variant="outline" size="sm" onClick={onClose} disabled={busy}>
            {outcome
              ? t("dialog.footer.close")
              : t("actions.cancel", { ns: "common" })}
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={resetAllFields}
            disabled={busy || !hasFilledField}
          >
            <RotateCcw className="h-3.5 w-3.5" />
            {t("panel.resetAll")}
          </Button>
          <Button size="sm" onClick={() => void submit()} disabled={!canSubmit}>
            {busy ? t("panel.saving") : t("panel.submit")}
          </Button>
        </div>
      </div>
      {registration.dialog}
    </>
  );
}

function BalanceEditRow({
  balance,
  expanded,
  onToggle,
  onClose,
  onShowHistory,
  onFilterAccount,
  onFilterAsset,
  accountSuggestions,
  assetSuggestions,
  submission,
}: {
  balance: Balance;
  expanded: boolean;
  onToggle: () => void;
  onClose: () => void;
  onShowHistory: (account: string, asset: string) => void;
  onFilterAccount: (account: string) => void;
  onFilterAsset: (asset: string) => void;
  accountSuggestions: string[];
  assetSuggestions: string[];
  submission: AdjustmentSubmission;
}) {
  const { t } = useTranslation("positions");
  const { t: tc } = useTranslation("common");
  const navigate = useNavigate();
  const can = useCan();
  const canAdjust = can("accounts.adjustments.apply.post");
  const canShowHistory = can("adjustments.list.get");
  const hasOrdersPage = useReferencePageFeatures().hasPage("orders");
  const canShowActiveOrders = hasOrdersPage && can("orders.list.get");
  const { showsAccounts } = accountScope();
  const b = balance;
  const haltText = currentPnlHaltText(t, b);
  const unrealizedHaltText = unrealizedPnlHaltText(t, b);
  const { decimals } = useDisplayPreferences();
  const openOrders = () =>
    navigate(`/orders?account=${encodeURIComponent(b.account)}`);
  const activeOrders = activeOrdersPath(b.account);
  const openActiveOrders = () => navigate(activeOrders);
  const activeOrdersTitle = t(
    showsAccounts
      ? "balances.activeOrdersTitle"
      : "balances.activeOrdersTitleUnnamed",
    { account: b.account },
  );
  return (
    <>
      {/* Clicking the row body opens this position's adjustment history,
          pre-filtered by account + asset. The adjust control below stops
          propagation so it stays a distinct, explicit action. */}
      <TableRow
        className={cn(
          canShowHistory && "cursor-pointer",
          expanded && "bg-accent-dim",
        )}
        onClick={
          canShowHistory ? () => onShowHistory(b.account, b.asset) : undefined
        }
      >
        {showsAccounts && (
          <TableCell className="nums text-xs">
            <div className="flex min-w-0 items-center gap-1">
              <IdCell
                value={b.account}
                copyTitle={t("common:rowActions.copyId")}
                copiedTitle={t("common:rowActions.copiedId")}
              />
              <span className="ml-auto flex shrink-0 items-center gap-1">
                <FilterByButton
                  size={28}
                  title={tc("rowActions.filterByTitle", { field: b.account })}
                  href={positionsFilterHref({ account: b.account })}
                  onClick={() => onFilterAccount(b.account)}
                />
                {hasOrdersPage && (
                  <OrdersButton
                    size={28}
                    title={t("balances.ordersTitle", { account: b.account })}
                    href={ordersFilterHref(b.account)}
                    onClick={openOrders}
                  />
                )}
              </span>
            </div>
          </TableCell>
        )}
        <TableCell className="nums text-xs">
          <div className="flex min-w-0 items-center gap-1">
            <span className="min-w-0 truncate">{b.asset}</span>
            <span className="ml-auto flex shrink-0 items-center">
              <FilterByButton
                size={28}
                title={tc("rowActions.filterByTitle", { field: b.asset })}
                href={positionsFilterHref({ asset: b.asset })}
                onClick={() => onFilterAsset(b.asset)}
              />
            </span>
          </div>
        </TableCell>
        <TableCell
          className={cn("nums text-right text-xs", pnlClass(b.realizedPnl))}
        >
          {/* A halted P&L holds no current number, so none is shown and there
              is nothing to denominate; otherwise the figure carries the
              account currency it is expressed in. */}
          {haltText ? (
            <PnlHaltMarker text={haltText} />
          ) : (
            <DenominatedAmount
              value={b.realizedPnl}
              currency={b.accountCurrency}
              signed
              decimals={pnlDecimals(decimals)}
            />
          )}
        </TableCell>
        <TableCell
          className={cn("nums text-right text-xs", pnlClass(b.unrealizedPnl))}
        >
          {unrealizedHaltText ? (
            <PnlHaltMarker text={unrealizedHaltText} />
          ) : (
            <DenominatedAmount
              value={b.unrealizedPnl}
              currency={b.accountCurrency}
              signed
              decimals={pnlDecimals(decimals)}
            />
          )}
        </TableCell>
        <TableCell className="nums text-right text-xs">
          {b.shortProceeds.length === 0
            ? "-"
            : b.shortProceeds.map((p) => (
                <div key={p.currency}>
                  <DenominatedAmount
                    currency={p.currency}
                    value={p.amount}
                    decimals={decimals}
                  />
                  {/* Proceeds in the account currency cost themselves. */}
                  {p.currency !== b.accountCurrency && (
                    <div className="text-muted-lt">
                      {t("balances.proceedsCost")}{" "}
                      {p.costBasis === "" ? (
                        t("panel.unknown")
                      ) : (
                        <DenominatedAmount
                          currency={b.accountCurrency}
                          value={p.costBasis}
                          decimals={decimals}
                        />
                      )}
                    </div>
                  )}
                </div>
              ))}
        </TableCell>
        <TableCell className="nums text-right text-xs">
          {formatDecimal(b.available, { decimals })}
        </TableCell>
        <TableCell className="nums text-right text-xs">
          <div className="flex items-center justify-end gap-1">
            <span className="min-w-0 truncate">
              {formatDecimal(b.held, { decimals })}
            </span>
            {canShowActiveOrders && isNonZeroAmount(b.held) && (
              <span className="shrink-0">
                <OrdersButton
                  size={22}
                  title={activeOrdersTitle}
                  href={absoluteAppUrl(activeOrders)}
                  onClick={openActiveOrders}
                />
              </span>
            )}
          </div>
        </TableCell>
        <TableCell className="nums text-right text-xs">
          <div className="flex items-center justify-end gap-1">
            <span className="min-w-0 truncate">
              {formatDecimal(b.incoming, { decimals })}
            </span>
            {canShowActiveOrders && isNonZeroAmount(b.incoming) && (
              <span className="shrink-0">
                <OrdersButton
                  size={22}
                  title={activeOrdersTitle}
                  href={absoluteAppUrl(activeOrders)}
                  onClick={openActiveOrders}
                />
              </span>
            )}
          </div>
        </TableCell>
        <TableCell className="nums text-right text-xs">
          <DenominatedAmount
            value={b.averageEntryPrice}
            currency={b.accountCurrency}
            decimals={decimals}
          />
        </TableCell>
        <TableCell className="text-xs text-muted-lt">
          <SplitTime iso={b.updatedAt} />
        </TableCell>
        {canAdjust && (
          <TableCell className="text-right">
            <RowActions align="flex-end">
              <ActionButton
                icon="edit"
                title={t(
                  showsAccounts
                    ? "panel.openAriaLabel"
                    : "panel.openAriaLabelUnnamed",
                  { account: b.account, asset: b.asset },
                )}
                active={expanded}
                onClick={() => {
                  onToggle();
                }}
              />
            </RowActions>
          </TableCell>
        )}
      </TableRow>
      {expanded && canAdjust && (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={balanceTableCols(canAdjust)} className="p-0">
            <AdjustmentPanel
              balance={b}
              initialAccount={b.account}
              initialAsset={b.asset}
              accountSuggestions={accountSuggestions}
              assetSuggestions={assetSuggestions}
              lockIdentity
              submission={submission}
              onClose={onClose}
            />
          </TableCell>
        </TableRow>
      )}
    </>
  );
}

/** A draft row to seed a balance for an account/asset not yet listed. */
function BalanceDraftRow({
  defaultAccount,
  defaultAsset,
  expanded,
  accountSuggestions,
  assetSuggestions,
  onToggle,
  onClose,
  submission,
}: {
  defaultAccount: string;
  defaultAsset: string;
  expanded: boolean;
  accountSuggestions: string[];
  assetSuggestions: string[];
  onToggle: () => void;
  onClose: () => void;
  submission: AdjustmentSubmission;
}) {
  const { t } = useTranslation("positions");
  const can = useCan();

  if (!can("accounts.adjustments.apply.post")) {
    return null;
  }

  return (
    <>
      <TableRow
        className={cn("hover:bg-transparent", expanded && "bg-accent-dim")}
      >
        <TableCell
          className="text-xs italic text-muted-lt"
          colSpan={balanceTableCols(true) - 1}
        >
          {t("inline.newPosition")}
        </TableCell>
        <TableCell className="text-right">
          <RowActions align="flex-end">
            <ActionButton
              icon="edit"
              title={t("panel.openDraftAriaLabel")}
              active={expanded}
              onClick={onToggle}
            />
          </RowActions>
        </TableCell>
      </TableRow>
      {expanded && (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={balanceTableCols(true)} className="p-0">
            <AdjustmentPanel
              initialAccount={defaultAccount}
              initialAsset={defaultAsset}
              accountSuggestions={accountSuggestions}
              assetSuggestions={assetSuggestions}
              lockIdentity={false}
              submission={submission}
              onClose={onClose}
            />
          </TableCell>
        </TableRow>
      )}
    </>
  );
}

function BalancesTable({
  balances,
  empty,
  activeSort,
  activeOrder,
  defaultDraftAccount,
  defaultDraftAsset,
  draftOpenRequest,
  accountSuggestions,
  assetSuggestions,
  onSortChange,
  submission,
  onShowHistory,
  onFilterAccount,
  onFilterAsset,
}: {
  balances: Balance[];
  /**
   * The empty state, given while no balance matches: it stands in place of the
   * table until the draft row is opened, so the two never show together.
   */
  empty?: ReactNode;
  activeSort?: string;
  activeOrder?: SortOrder;
  defaultDraftAccount: string;
  defaultDraftAsset: string;
  draftOpenRequest: number;
  accountSuggestions: string[];
  assetSuggestions: string[];
  onSortChange: (sort?: string, order?: SortOrder) => void;
  submission: AdjustmentSubmission;
  onShowHistory: (account: string, asset: string) => void;
  onFilterAccount: (account: string) => void;
  onFilterAsset: (asset: string) => void;
}) {
  const { t } = useTranslation("positions");
  const { showsAccounts } = accountScope();
  const canAdjust = useCan()("accounts.adjustments.apply.post");
  const [openKey, setOpenKey] = useState<string | null>(null);

  useEffect(() => {
    if (draftOpenRequest > 0) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setOpenKey(DRAFT_ADJUSTMENT_KEY);
    }
  }, [draftOpenRequest]);

  if (empty !== undefined && openKey !== DRAFT_ADJUSTMENT_KEY) {
    return empty;
  }

  return (
    <Table>
      {/* Long column names wrap between words to leave room for every column. */}
      <TableHeader className="[&_span]:whitespace-normal [&_span]:break-keep">
        <TableRow className="hover:bg-transparent">
          {showsAccounts && (
            <TableHead>
              <SortableHeader
                field="account"
                label={t("balances.columns.account")}
                description={t("balances.columnDescriptions.account")}
                direction={sortDirection(activeSort, activeOrder, "account")}
                onSort={(field, next) =>
                  onSortChange(
                    next === "none" ? undefined : field,
                    next === "none" ? undefined : next,
                  )
                }
              />
            </TableHead>
          )}
          <TableHead>
            <SortableHeader
              field="asset"
              label={t("balances.columns.asset")}
              description={t("balances.columnDescriptions.asset")}
              direction={sortDirection(activeSort, activeOrder, "asset")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead className="text-right">
            <ColumnHeader
              align="right"
              description={t("balances.columnDescriptions.realizedPnl")}
            >
              {t("balances.columns.realizedPnl")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="text-right">
            <ColumnHeader
              align="right"
              description={t("balances.columnDescriptions.unrealizedPnl")}
            >
              {t("common:fields.unrealizedPnl")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="text-right">
            <ColumnHeader
              align="right"
              description={t("balances.columnDescriptions.shortProceeds")}
            >
              {t("balances.columns.shortProceeds")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="text-right">
            <SortableHeader
              field="available"
              label={t("balances.columns.available")}
              description={t("balances.columnDescriptions.available")}
              direction={sortDirection(activeSort, activeOrder, "available")}
              align="right"
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead className="text-right">
            <SortableHeader
              field="held"
              label={t("balances.columns.held")}
              description={t("balances.columnDescriptions.held")}
              direction={sortDirection(activeSort, activeOrder, "held")}
              align="right"
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead className="text-right">
            <SortableHeader
              field="incoming"
              label={t("balances.columns.incoming")}
              description={t("balances.columnDescriptions.incoming")}
              direction={sortDirection(activeSort, activeOrder, "incoming")}
              align="right"
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead className="text-right">
            <ColumnHeader
              align="right"
              description={t("balances.columnDescriptions.avgEntryPrice")}
            >
              {t("balances.columns.avgEntryPrice")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <SortableHeader
              field="updatedAt"
              label={t("balances.columns.updated")}
              description={t("balances.columnDescriptions.updated")}
              direction={sortDirection(activeSort, activeOrder, "updatedAt")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          {canAdjust && (
            <TableHead className="text-right">
              <ColumnHeader
                align="right"
                description={t("balances.columnDescriptions.adjust")}
              >
                {t("balances.columns.adjust")}
              </ColumnHeader>
            </TableHead>
          )}
        </TableRow>
      </TableHeader>
      <TableBody>
        <BalanceDraftRow
          defaultAccount={defaultDraftAccount}
          defaultAsset={defaultDraftAsset}
          expanded={openKey === DRAFT_ADJUSTMENT_KEY}
          accountSuggestions={accountSuggestions}
          assetSuggestions={assetSuggestions}
          onToggle={() =>
            setOpenKey((current) =>
              current === DRAFT_ADJUSTMENT_KEY ? null : DRAFT_ADJUSTMENT_KEY,
            )
          }
          onClose={() => setOpenKey(null)}
          submission={submission}
        />
        {balances.map((b) => (
          <BalanceEditRow
            key={`${b.account}|${b.asset}`}
            balance={b}
            expanded={openKey === `${b.account}|${b.asset}`}
            onToggle={() =>
              setOpenKey((current) =>
                current === `${b.account}|${b.asset}`
                  ? null
                  : `${b.account}|${b.asset}`,
              )
            }
            onClose={() => setOpenKey(null)}
            onShowHistory={onShowHistory}
            onFilterAccount={onFilterAccount}
            onFilterAsset={onFilterAsset}
            accountSuggestions={accountSuggestions}
            assetSuggestions={assetSuggestions}
            submission={submission}
          />
        ))}
      </TableBody>
    </Table>
  );
}

// ---------------------------------------------------------------------------
// Adjustment outcome display (used in dialog after submit)
// ---------------------------------------------------------------------------

interface AdjustOutcome {
  adjustment: Adjustment;
}

function AdjustOutcomeView({ adjustment }: AdjustOutcome) {
  const { t } = useTranslation("positions");
  const { accepted, rejected } = adjustment;
  if (rejected) {
    return (
      <div className="rounded-card border border-[var(--danger)] bg-[var(--danger-dim)] p-3 text-xs text-[var(--danger)]">
        <p className="font-medium">{t("dialog.outcome.rejectedTitle")}</p>
        <p className="mt-1 text-[var(--danger)]">{rejected.reason}</p>
        {rejected.details && <p>{rejected.details}</p>}
      </div>
    );
  }
  if (accepted) {
    const haltText = pnlHaltText(t, accepted.realizedPnlHaltReason ?? "");
    const rows: {
      label: string;
      request: AdjustmentAmount | undefined;
      delta: string;
      result: string;
    }[] = [];
    for (const movement of accepted.shortProceeds) {
      rows.push({
        label: t("balances.columns.shortProceeds") + " " + movement.currency,
        request: undefined,
        delta: movement.delta,
        result: movement.result,
      });
      const cost = proceedsCostText(t, movement, adjustment.request);
      if (cost !== null) {
        rows.push({
          label: t("panel.proceedsCost"),
          request: { mode: "absolute", value: "" },
          delta: "",
          result: cost,
        });
      }
    }
    if (accepted.balanceDelta || accepted.balanceResult) {
      rows.push({
        label: t("dialog.outcome.fieldBalance"),
        request: adjustment.request.balance,
        delta: accepted.balanceDelta,
        result: accepted.balanceResult,
      });
    }
    if (accepted.heldDelta || accepted.heldResult) {
      rows.push({
        label: t("dialog.outcome.fieldHeld"),
        request: adjustment.request.held,
        delta: accepted.heldDelta,
        result: accepted.heldResult,
      });
    }
    if (accepted.incomingDelta || accepted.incomingResult) {
      rows.push({
        label: t("dialog.outcome.fieldIncoming"),
        request: adjustment.request.incoming,
        delta: accepted.incomingDelta,
        result: accepted.incomingResult,
      });
    }
    if (accepted.realizedPnlResult) {
      const realizedPnl = accepted.realizedPnlResult;
      rows.push({
        label: t("dialog.outcome.fieldRealizedPnl"),
        request: {
          mode: "absolute",
          value: adjustment.request.realizedPnl ?? "",
        },
        delta: realizedPnl.delta,
        result: pnlDigits(realizedPnl.result),
      });
    }
    return (
      <div
        className={cn(
          "rounded-card border p-3 text-xs",
          haltText
            ? "border-[var(--warn)] bg-[var(--warn-dim)]"
            : "border-[var(--ok)] bg-[var(--ok-dim)]",
        )}
      >
        <p
          className={cn(
            "font-medium",
            haltText ? "text-[var(--warn)]" : "text-[var(--ok)]",
          )}
        >
          {t("dialog.outcome.acceptedTitle")}
        </p>
        {rows.length > 0 && (
          <div className="mt-2 flex flex-col gap-y-1">
            {rows.map((r) => (
              <div key={r.label} className="flex gap-2">
                <span className="w-28 text-muted">{r.label}</span>
                <span className="nums text-text">
                  {outcomeAmountText(r.request, r.delta, r.result)}
                </span>
              </div>
            ))}
          </div>
        )}
        {haltText && (
          <p
            className="mt-2 text-[var(--warn)]"
            aria-label={haltText}
            role="note"
          >
            {haltText}
          </p>
        )}
      </div>
    );
  }
  return null;
}

// ---------------------------------------------------------------------------
// Amount field row - mode toggle + value input
// ---------------------------------------------------------------------------

interface AmountFieldState {
  enabled: boolean;
  mode: AdjustmentMode;
  value: string;
}

function AmountField({
  children,
  id,
  label,
  field,
  onChange,
}: {
  id: string;
  label: string;
  field: AmountFieldState;
  children?: ReactNode;
  onChange: (next: AmountFieldState) => void;
}) {
  const { t } = useTranslation("positions");
  return (
    <div className="flex flex-col gap-y-1.5">
      <div className="flex items-center gap-2">
        <input
          type="checkbox"
          id={`chk-${id}`}
          checked={field.enabled}
          onChange={(e) => onChange({ ...field, enabled: e.target.checked })}
          className="h-3.5 w-3.5 cursor-pointer accent-[var(--accent)]"
        />
        <Label htmlFor={`chk-${id}`} className="cursor-pointer capitalize">
          {label}
        </Label>
      </div>
      {field.enabled && (
        <div className="ml-5 flex flex-wrap items-start gap-2">
          {children && <div className="w-full">{children}</div>}
          <Select
            value={field.mode}
            onValueChange={(v) =>
              onChange({ ...field, mode: v as AdjustmentMode })
            }
          >
            <SelectTrigger className="h-7 w-24 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="absolute">
                {t("dialog.mode.absolute")}
              </SelectItem>
              <SelectItem value="delta">{t("dialog.mode.delta")}</SelectItem>
            </SelectContent>
          </Select>
          <NumberStepper
            aria-label={t("panel.amountAriaLabel", { field: label })}
            value={field.value}
            valueType="quantity"
            spellCheck={false}
            className="flex-1"
            inputClassName="h-7 text-xs"
            onChange={(value) => onChange({ ...field, value })}
            customValidity={decimalRefusal(t, field.value)}
            onClear={() => onChange({ ...field, value: "" })}
            clearLabel={t("common:filters.clearField")}
          />
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Bounds field row - optional lower / upper
// ---------------------------------------------------------------------------

interface BoundsFieldState {
  enabled: boolean;
  lower: string;
  upper: string;
}

function BoundsField({
  id,
  label,
  field,
  onChange,
}: {
  id: string;
  label: string;
  field: BoundsFieldState;
  onChange: (next: BoundsFieldState) => void;
}) {
  const { t } = useTranslation("positions");
  return (
    <div className="flex flex-col gap-y-1.5">
      <div className="flex items-center gap-2">
        <input
          type="checkbox"
          id={`chkb-${id}`}
          checked={field.enabled}
          onChange={(e) => onChange({ ...field, enabled: e.target.checked })}
          className="h-3.5 w-3.5 cursor-pointer accent-[var(--accent)]"
        />
        <Label htmlFor={`chkb-${id}`} className="cursor-pointer capitalize">
          {label}
        </Label>
      </div>
      {field.enabled && (
        <div className="ml-5 grid grid-cols-2 gap-2">
          <div className="flex flex-col gap-y-1">
            <Label className="text-[0.6875rem] text-muted">
              {t("dialog.bounds.lower")}
            </Label>
            <NumberStepper
              value={field.lower}
              min={null}
              spellCheck={false}
              inputClassName="h-7 text-xs"
              onChange={(lower) => onChange({ ...field, lower })}
              customValidity={decimalRefusal(t, field.lower)}
              onClear={() => onChange({ ...field, lower: "" })}
              clearLabel={t("common:filters.clearField")}
            />
          </div>
          <div className="flex flex-col gap-y-1">
            <Label className="text-[0.6875rem] text-muted">
              {t("dialog.bounds.upper")}
            </Label>
            <NumberStepper
              value={field.upper}
              min={null}
              spellCheck={false}
              inputClassName="h-7 text-xs"
              onChange={(upper) => onChange({ ...field, upper })}
              customValidity={decimalRefusal(t, field.upper)}
              onClear={() => onChange({ ...field, upper: "" })}
              clearLabel={t("common:filters.clearField")}
            />
          </div>
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Adjust dialog
// ---------------------------------------------------------------------------

function emptyAmount(): AmountFieldState {
  return { enabled: false, mode: "absolute", value: "" };
}

function emptyBounds(): BoundsFieldState {
  return { enabled: false, lower: "", upper: "" };
}

interface AdjustDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initialAccount: string;
  initialAsset: string;
  /** Type to preseed from a clone; empty leaves the choice to the operator. */
  initialType: AdjustmentType | "";
  /** Balance amount to preseed from a row (empty leaves the field disabled). */
  initialBalanceMode: AdjustmentMode;
  initialBalanceValue: string;
  /** Full-clone prefill for held, incoming, avgPrice, and bounds. */
  initialHeldMode?: AdjustmentMode;
  initialHeldValue?: string;
  initialIncomingMode?: AdjustmentMode;
  initialIncomingValue?: string;
  initialAvgPrice?: string;
  initialRealizedPnl?: string;
  initialShortProceeds?: Adjustment["request"]["shortProceeds"];
  initialBalanceBoundsLower?: string;
  initialBalanceBoundsUpper?: string;
  initialHeldBoundsLower?: string;
  initialHeldBoundsUpper?: string;
  initialIncomingBoundsLower?: string;
  initialIncomingBoundsUpper?: string;
  assetSuggestions: string[];
  accountSuggestions: string[];
  submission: AdjustmentSubmission;
}

function AdjustDialog({
  open,
  onOpenChange,
  initialAccount,
  initialAsset,
  initialType,
  initialBalanceMode,
  initialBalanceValue,
  initialHeldMode,
  initialHeldValue,
  initialIncomingMode,
  initialIncomingValue,
  initialAvgPrice,
  initialRealizedPnl,
  initialShortProceeds,
  initialBalanceBoundsLower,
  initialBalanceBoundsUpper,
  initialHeldBoundsLower,
  initialHeldBoundsUpper,
  initialIncomingBoundsLower,
  initialIncomingBoundsUpper,
  assetSuggestions,
  accountSuggestions,
  submission,
}: AdjustDialogProps) {
  // A preseeded amount (e.g. from an inline row or clone) opens the field
  // already enabled so the operator only adjusts what they need.
  const seedAmount = (
    mode: AdjustmentMode | undefined,
    value: string | undefined,
  ): AmountFieldState =>
    value ? { enabled: true, mode: mode ?? "absolute", value } : emptyAmount();

  const seedBounds = (
    lower: string | undefined,
    upper: string | undefined,
  ): BoundsFieldState =>
    lower || upper
      ? { enabled: true, lower: lower ?? "", upper: upper ?? "" }
      : emptyBounds();

  const { showsAccounts } = accountScope();
  // While accounts are hidden the field is not rendered, so the default
  // account seeded here is what every request of this dialog carries.
  const seededAccount = accountScope().accountFor(initialAccount);
  const [account, setAccount] = useState(seededAccount);
  const [asset, setAsset] = useState(initialAsset);
  const [type, setType] = useState<AdjustmentType | "">(initialType);
  const [avgPrice, setAvgPrice] = useState(initialAvgPrice ?? "");
  const [realizedPnl, setRealizedPnl] = useState(initialRealizedPnl ?? "");
  const [proceeds, setProceeds] = useState(() =>
    proceedsDraft(initialShortProceeds),
  );
  const intent = proceedsIntent(proceeds);
  const [balance, setBalance] = useState<AmountFieldState>(() =>
    seedAmount(initialBalanceMode, initialBalanceValue),
  );
  const [held, setHeld] = useState<AmountFieldState>(() =>
    seedAmount(initialHeldMode, initialHeldValue),
  );
  const [incoming, setIncoming] = useState<AmountFieldState>(() =>
    seedAmount(initialIncomingMode, initialIncomingValue),
  );
  const [balanceBounds, setBalanceBounds] = useState<BoundsFieldState>(() =>
    seedBounds(initialBalanceBoundsLower, initialBalanceBoundsUpper),
  );
  const [heldBounds, setHeldBounds] = useState<BoundsFieldState>(() =>
    seedBounds(initialHeldBoundsLower, initialHeldBoundsUpper),
  );
  const [incomingBounds, setIncomingBounds] = useState<BoundsFieldState>(() =>
    seedBounds(initialIncomingBoundsLower, initialIncomingBoundsUpper),
  );

  const localAccountSuggestionResult = useAccountCodeSuggestions(
    account,
    open && showsAccounts,
  );
  const { busy } = submission;
  const { send, reset, error, setError, outcome } = useAdjustmentSubmission(
    submission,
    open,
  );
  const localAssetSuggestionResult = useAssetCodeSuggestions(asset, open);
  const mergedAccountSuggestions = useMemo(
    () =>
      mergeCodeSuggestions(
        accountSuggestions,
        localAccountSuggestionResult.codes,
      ),
    [accountSuggestions, localAccountSuggestionResult.codes],
  );
  const mergedAssetSuggestions = useMemo(
    () =>
      mergeCodeSuggestions(assetSuggestions, localAssetSuggestionResult.codes),
    [assetSuggestions, localAssetSuggestionResult.codes],
  );

  // Reseed whenever the dialog opens.
  useEffect(() => {
    if (open) {
      // Reset all form fields from props each time the dialog opens.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setAccount(seededAccount);
      setAsset(initialAsset);
      setType(initialType);
      setAvgPrice(initialAvgPrice ?? "");
      setRealizedPnl(initialRealizedPnl ?? "");
      setProceeds(proceedsDraft(initialShortProceeds));
      setBalance(seedAmount(initialBalanceMode, initialBalanceValue));
      setHeld(seedAmount(initialHeldMode, initialHeldValue));
      setIncoming(seedAmount(initialIncomingMode, initialIncomingValue));
      setBalanceBounds(
        seedBounds(initialBalanceBoundsLower, initialBalanceBoundsUpper),
      );
      setHeldBounds(seedBounds(initialHeldBoundsLower, initialHeldBoundsUpper));
      setIncomingBounds(
        seedBounds(initialIncomingBoundsLower, initialIncomingBoundsUpper),
      );
      reset();
    }
  }, [
    open,
    seededAccount,
    initialAsset,
    initialType,
    initialBalanceMode,
    initialBalanceValue,
    initialHeldMode,
    initialHeldValue,
    initialIncomingMode,
    initialIncomingValue,
    initialAvgPrice,
    initialRealizedPnl,
    reset,
    initialShortProceeds,
    initialBalanceBoundsLower,
    initialBalanceBoundsUpper,
    initialHeldBoundsLower,
    initialHeldBoundsUpper,
    initialIncomingBoundsLower,
    initialIncomingBoundsUpper,
  ]);

  function buildBounds(f: BoundsFieldState): BoundsPair | undefined {
    return f.enabled ? buildBoundsDraft(f) : undefined;
  }

  const { t } = useTranslation("positions");
  const hasModalAdjustmentChange =
    !!intent.pair ||
    avgPrice !== "" ||
    (balance.enabled && balance.value !== "") ||
    (held.enabled && held.value !== "") ||
    (incoming.enabled && incoming.value !== "") ||
    (balanceBounds.enabled && boundsHaveValue(balanceBounds)) ||
    (heldBounds.enabled && boundsHaveValue(heldBounds)) ||
    (incomingBounds.enabled && boundsHaveValue(incomingBounds));
  const hasModalChanges = hasModalAdjustmentChange || realizedPnl !== "";
  const amountFieldValid = (field: AmountFieldState) =>
    !field.enabled || isOptionalDecimal(field.value);
  const boundsFieldValid = (field: BoundsFieldState) =>
    !field.enabled || boundsAreValid(field);
  const modalFieldsValid =
    !intent.error &&
    isOptionalDecimal(avgPrice) &&
    isOptionalDecimal(realizedPnl) &&
    amountFieldValid(balance) &&
    amountFieldValid(held) &&
    amountFieldValid(incoming) &&
    boundsFieldValid(balanceBounds) &&
    boundsFieldValid(heldBounds) &&
    boundsFieldValid(incomingBounds);

  const resetAllFields = () => {
    setAccount(accountScope().accountFor(""));
    setAsset("");
    setType("");
    setAvgPrice("");
    setRealizedPnl("");
    setBalance(emptyAmount());
    setHeld(emptyAmount());
    setIncoming(emptyAmount());
    setProceeds(proceedsDraft());
    setBalanceBounds(emptyBounds());
    setHeldBounds(emptyBounds());
    setIncomingBounds(emptyBounds());
    reset();
  };

  const registration = useAssetConfirmation(
    JSON.stringify([
      open,
      balance,
      account,
      asset,
      type,
      held,
      incoming,
      proceeds,
      avgPrice,
      realizedPnl,
      balanceBounds,
      heldBounds,
      incomingBounds,
    ]),
  );
  const submit = async (
    missingAccount: MissingAccountPolicy = "reject",
    missingAsset: MissingAssetPolicy = "reject",
  ) => {
    const trimAccount = account;
    const trimAsset = asset;
    if (busy || !modalFieldsValid) return;
    if (!trimAccount) {
      setError(t("dialog.error.accountRequired"));
      return;
    }
    if (!trimAsset) {
      setError(t("dialog.error.assetRequired"));
      return;
    }
    if (type === "") {
      setError(t("dialog.error.typeRequired"));
      return;
    }
    if (!hasModalChanges) {
      setError(t("panel.noChangesError"));
      return;
    }
    const body: Parameters<CreateAdjustment>[1] = {
      type,
      asset: trimAsset,
    };
    if (avgPrice !== "") {
      body.averageEntryPrice = avgPrice;
    }
    if (balance.enabled && balance.value !== "") {
      body.balance = { mode: balance.mode, value: balance.value };
    }
    if (held.enabled && held.value !== "") {
      body.held = { mode: held.mode, value: held.value };
    }
    if (incoming.enabled && incoming.value !== "") {
      body.incoming = { mode: incoming.mode, value: incoming.value };
    }
    if (realizedPnl !== "") {
      body.realizedPnl = realizedPnl;
    }
    const bb = buildBounds(balanceBounds);
    if (bb) {
      body.balanceBounds = bb;
    }
    const hb = buildBounds(heldBounds);
    if (hb) {
      body.heldBounds = hb;
    }
    const ib = buildBounds(incomingBounds);
    if (ib) {
      body.incomingBounds = ib;
    }
    if (intent.pair) body.shortProceeds = intent.pair;
    await send(
      [trimAccount, body, missingAccount, missingAsset],
      registration.begin(),
      (err) =>
        registration.askWrite(
          err,
          trimAccount,
          trimAsset,
          missingAccount,
          missingAsset,
          submit,
          "positions",
        ),
    );
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("dialog.title")}</DialogTitle>
            <DialogDescription>{t("dialog.description")}</DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-y-4">
            {/* Account + asset */}
            <div className={cn("grid gap-3", showsAccounts && "grid-cols-2")}>
              {showsAccounts && (
                <div className="flex flex-col gap-y-1.5">
                  <Label htmlFor="adj-account">
                    {t("dialog.fields.account")}
                  </Label>
                  <Autocomplete
                    trim={true}
                    id="adj-account"
                    value={account}
                    spellCheck={false}
                    placeholder={t("accounts:createAccount.codeLabel")}
                    suggestions={mergedAccountSuggestions}
                    onChange={setAccount}
                    disabled={busy}
                    onClear={() => setAccount("")}
                    clearLabel={t("common:filters.clearField")}
                  />
                </div>
              )}
              <div className="flex flex-col gap-y-1.5">
                <Label htmlFor="adj-asset">{t("dialog.fields.asset")}</Label>
                <Autocomplete
                  trim={true}
                  id="adj-asset"
                  value={asset}
                  spellCheck={false}
                  placeholder={t("assets:createAsset.codeLabel")}
                  suggestions={mergedAssetSuggestions}
                  onChange={setAsset}
                  disabled={busy}
                  onClear={() => setAsset("")}
                  clearLabel={t("common:filters.clearField")}
                />
                <CodeSuggestionFailure
                  kind="asset"
                  failed={localAssetSuggestionResult.failed}
                />
              </div>
            </div>

            <AdjustmentTypeField
              value={type}
              onChange={setType}
              disabled={busy}
            />

            <div className="flex flex-col gap-y-1.5">
              <Label htmlFor="adj-realized-pnl">
                {t("dialog.fields.realizedPnl")}
              </Label>
              <NumberStepper
                id="adj-realized-pnl"
                value={realizedPnl}
                min={null}
                spellCheck={false}
                placeholder={t("dialog.fields.realizedPnlPlaceholder")}
                inputClassName="text-xs"
                disabled={busy}
                onChange={setRealizedPnl}
                customValidity={decimalRefusal(t, realizedPnl)}
                onClear={() => setRealizedPnl("")}
                clearLabel={t("common:filters.clearField")}
              />
            </div>

            {/* Average entry price */}
            <div className="flex flex-col gap-y-1.5">
              <Label htmlFor="adj-aep">
                {t("dialog.fields.avgEntryPrice")}
              </Label>
              <NumberStepper
                id="adj-aep"
                value={avgPrice}
                valueType="price"
                spellCheck={false}
                inputClassName="text-xs"
                disabled={busy}
                onChange={setAvgPrice}
                customValidity={decimalRefusal(t, avgPrice)}
                onClear={() => setAvgPrice("")}
                clearLabel={t("common:filters.clearField")}
              />
              <p className="text-[0.6875rem] text-muted">
                {t("dialog.fields.avgEntryPriceHint")}
              </p>
            </div>

            {/* Amount fields */}
            <fieldset
              disabled={busy}
              className="flex flex-col gap-y-3 rounded-card border border-border p-3"
            >
              <p className="text-[0.6875rem] uppercase tracking-[0.07em] text-muted">
                {t("dialog.amounts.sectionLabel")}
              </p>
              <AmountField
                id="balance"
                label={t("dialog.amounts.balance")}
                field={balance}
                onChange={setBalance}
              />
              <AmountField
                id="held"
                label={t("dialog.amounts.held")}
                field={held}
                onChange={setHeld}
              />
              <AmountField
                id="incoming"
                label={t("dialog.amounts.incoming")}
                field={incoming}
                onChange={setIncoming}
              />
              <AmountField
                id="proceeds"
                label={t("balances.columns.shortProceeds")}
                field={proceeds}
                onChange={(field) => setProceeds({ ...proceeds, ...field })}
              >
                <AssetCodeField
                  id="dialog-proceeds-currency"
                  trim
                  explicitSelection
                  placeholderLabel
                  label={t("panel.proceedsCurrency")}
                  exclude={asset}
                  disabled={busy}
                  value={proceeds.currency}
                  onChange={(currency) =>
                    setProceeds({ ...proceeds, currency })
                  }
                />
              </AmountField>
              {intent.error &&
                !intent.atCost &&
                intent.error !== "panel.invalidDecimal" && (
                  <p className="text-xs text-[var(--danger)]">
                    {t(intent.error)}
                  </p>
                )}
              {proceeds.enabled && (
                <ProceedsCostField
                  id="dialog-proceeds-cost"
                  className="ml-5"
                  field={proceeds}
                  intent={intent}
                  disabled={busy}
                  onChange={setProceeds}
                />
              )}
            </fieldset>

            {/* Bounds fields */}
            <fieldset
              disabled={busy}
              className="flex flex-col gap-y-3 rounded-card border border-border p-3"
            >
              <p className="text-[0.6875rem] uppercase tracking-[0.07em] text-muted">
                {t("dialog.bounds.sectionLabel")}
              </p>
              <BoundsField
                id="balance"
                label={t("dialog.bounds.balanceLabel")}
                field={balanceBounds}
                onChange={setBalanceBounds}
              />
              <BoundsField
                id="held"
                label={t("dialog.bounds.heldLabel")}
                field={heldBounds}
                onChange={setHeldBounds}
              />
              <BoundsField
                id="incoming"
                label={t("dialog.bounds.incomingLabel")}
                field={incomingBounds}
                onChange={setIncomingBounds}
              />
            </fieldset>

            {/* Outcome */}
            {outcome && <AdjustOutcomeView adjustment={outcome} />}

            {error && (
              <ErrorBanner message={error} onDismiss={() => setError(null)} />
            )}
          </div>

          <DialogFooter>
            <Button
              variant="outline"
              size="sm"
              onClick={() => onOpenChange(false)}
              disabled={busy}
            >
              {outcome
                ? t("dialog.footer.close")
                : t("actions.cancel", { ns: "common" })}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={resetAllFields}
              disabled={busy}
            >
              {t("actions.clearAll", { ns: "common" })}
            </Button>
            <Button
              size="sm"
              onClick={() => void submit()}
              disabled={busy || !hasModalChanges || !modalFieldsValid}
            >
              {t("dialog.footer.submit")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {registration.dialog}
    </>
  );
}

// ---------------------------------------------------------------------------
// Adjustment history row - inline outcome
// ---------------------------------------------------------------------------

/** The parts of a history cell, one after another on a wrapping line. */
function HistoryParts({ parts }: { parts: ReactNode[] }) {
  if (parts.length === 0) return "-";
  return parts.map((part, index) => (
    <Fragment key={index}>
      {index > 0 && " · "}
      {part}
    </Fragment>
  ));
}

function HistoryRowOutcome({ adj }: { adj: Adjustment }) {
  const { t } = useTranslation("positions");
  const { decimals } = useDisplayPreferences();
  const shown = (value: string) => shownDigits(value, decimals);
  const { accepted, rejected } = adj;
  if (rejected) {
    return (
      <span className="text-[var(--danger)]">
        {rejected.reason || "-"}
        {rejected.details && <span className="block">{rejected.details}</span>}
      </span>
    );
  }
  if (accepted) {
    const haltText = pnlHaltText(t, accepted.realizedPnlHaltReason ?? "");
    const parts: ReactNode[] = accepted.shortProceeds.flatMap((p) => {
      const cost = proceedsCostText(t, p, adj.request);
      return [
        <Amount key={p.currency}>
          {p.currency}{" "}
          {outcomeAmountText(undefined, shown(p.delta), shown(p.result))}
        </Amount>,
        ...(cost === null ? [] : [t("panel.proceedsCost") + " " + shown(cost)]),
      ];
    });
    if (accepted.balanceDelta || accepted.balanceResult) {
      parts.push(
        `${t("dialog.outcome.fieldBalance")} ${outcomeAmountText(
          adj.request.balance,
          shown(accepted.balanceDelta),
          shown(accepted.balanceResult),
        )}`,
      );
    }
    if (accepted.heldDelta || accepted.heldResult) {
      parts.push(
        `${t("dialog.outcome.fieldHeld")} ${outcomeAmountText(
          adj.request.held,
          shown(accepted.heldDelta),
          shown(accepted.heldResult),
        )}`,
      );
    }
    if (accepted.incomingDelta || accepted.incomingResult) {
      parts.push(
        `${t("dialog.outcome.fieldIncoming")} ${outcomeAmountText(
          adj.request.incoming,
          shown(accepted.incomingDelta),
          shown(accepted.incomingResult),
        )}`,
      );
    }
    if (accepted.realizedPnlResult) {
      const realizedPnl = accepted.realizedPnlResult;
      parts.push(
        `${t("dialog.outcome.fieldRealizedPnl")} ${outcomeAmountText(
          { mode: "absolute", value: adj.request.realizedPnl ?? "" },
          realizedPnl.delta,
          shownDigits(realizedPnl.result, pnlDecimals(decimals)),
        )}`,
      );
    }
    if (haltText) {
      parts.push(haltText);
    }
    return (
      <span className={haltText ? "text-[var(--warn)]" : "nums text-text"}>
        <HistoryParts parts={parts} />
      </span>
    );
  }
  return <span className="text-muted-lt">-</span>;
}

function HistoryRow({
  adj,
  onClone,
  onFilterAccount,
  onFilterAsset,
}: {
  adj: Adjustment;
  onClone: (adj: Adjustment) => void;
  onFilterAccount: (account: string) => void;
  onFilterAsset: (asset: string) => void;
}) {
  const { t } = useTranslation("positions");
  const { t: tc } = useTranslation();
  const canAdjust = useCan()("accounts.adjustments.apply.post");
  const { showsAccounts } = accountScope();
  const isRejected = !!adj.rejected;
  const isAccepted = !!adj.accepted && !isRejected;
  const hasPnlHalt = !!adj.accepted?.realizedPnlHaltReason;
  const { decimals } = useDisplayPreferences();
  const shown = (value: string) => shownDigits(value, decimals);

  const req = adj.request;
  const reqParts: ReactNode[] = [];
  if (req.balance) {
    reqParts.push(
      req.balance.mode === "delta"
        ? t("history.request.balanceDelta", { value: shown(req.balance.value) })
        : t("history.request.balanceAbsolute", {
            value: shown(req.balance.value),
          }),
    );
  }
  if (req.held) {
    reqParts.push(
      req.held.mode === "delta"
        ? t("history.request.heldDelta", { value: shown(req.held.value) })
        : t("history.request.heldAbsolute", { value: shown(req.held.value) }),
    );
  }
  if (req.incoming) {
    reqParts.push(
      req.incoming.mode === "delta"
        ? t("history.request.incomingDelta", {
            value: shown(req.incoming.value),
          })
        : t("history.request.incomingAbsolute", {
            value: shown(req.incoming.value),
          }),
    );
  }
  if (req.averageEntryPrice) {
    reqParts.push(
      t("history.request.avgPrice", { value: shown(req.averageEntryPrice) }),
    );
  }
  if (req.shortProceeds) {
    const { currency, amount, costBasis } = req.shortProceeds;
    reqParts.push(
      <>
        {t("balances.columns.shortProceeds")}{" "}
        <Amount>
          {currency} {t(`dialog.mode.${amount.mode}`)} {shown(amount.value)}
        </Amount>
      </>,
    );
    if (costBasis !== undefined) {
      reqParts.push(t("panel.proceedsCost") + " " + shown(costBasis));
    }
  }
  if (req.realizedPnl) {
    reqParts.push(
      t("history.request.realizedPnl", {
        value: shownDigits(req.realizedPnl, pnlDecimals(decimals)),
      }),
    );
  }

  return (
    <TableRow className="hover:bg-transparent">
      <TableCell className="text-xs text-muted-lt">
        <SplitTime iso={adj.at} />
      </TableCell>
      {showsAccounts && (
        <TableCell className="nums text-xs">
          <div className="flex min-w-0 items-center gap-1">
            <IdCell
              value={adj.account}
              copyTitle={t("common:rowActions.copyId")}
              copiedTitle={t("common:rowActions.copiedId")}
            />
            <span className="ml-auto flex shrink-0 items-center">
              <FilterByButton
                size={28}
                title={tc("rowActions.filterByTitle", { field: adj.account })}
                href={positionsFilterHref({
                  tab: "history",
                  account: adj.account,
                })}
                onClick={() => onFilterAccount(adj.account)}
              />
            </span>
          </div>
        </TableCell>
      )}
      <TableCell className="nums text-xs">
        <div className="flex min-w-0 items-center gap-1">
          <span className="min-w-0 truncate">{adj.asset}</span>
          <span className="ml-auto flex shrink-0 items-center">
            <FilterByButton
              size={28}
              title={tc("rowActions.filterByTitle", { field: adj.asset })}
              href={positionsFilterHref({ tab: "history", asset: adj.asset })}
              onClick={() => onFilterAsset(adj.asset)}
            />
          </span>
        </div>
      </TableCell>
      <TableCell className="w-[var(--positions-source-column-width)]">
        <Badge variant="neutral" className="text-[0.6875rem]">
          {sourceLabel(adj.source)}
        </Badge>
        <HistoryAuthor record={adj} />
      </TableCell>
      <TableCell className="text-xs">
        {adjustmentTypeLabel(t, adj.request.type)}
      </TableCell>
      <TableCell className="nums text-xs text-muted-lt">
        <HistoryParts parts={reqParts} />
      </TableCell>
      <TableCell className="w-[var(--positions-status-column-width)]">
        {isRejected ? (
          <Badge variant="danger">{t("history.status.rejected")}</Badge>
        ) : isAccepted ? (
          <Badge variant={hasPnlHalt ? "warn" : "ok"}>
            {t("history.status.accepted")}
          </Badge>
        ) : (
          <Badge variant="neutral">{codeLabel(null, adj.status)}</Badge>
        )}
      </TableCell>
      <TableCell className="text-xs">
        <HistoryRowOutcome adj={adj} />
      </TableCell>
      <TableCell className="text-muted-lt">
        <IdCell
          value={adj.id}
          copyTitle={t("common:rowActions.copyId")}
          copiedTitle={t("common:rowActions.copiedId")}
        />
      </TableCell>
      <TableCell className="text-right">
        <RowActions align="flex-end">
          {canAdjust && (
            <CloneButton
              title={tc("rowActions.cloneTitle", { entity: adj.id })}
              onClick={() => onClone(adj)}
            />
          )}
        </RowActions>
      </TableCell>
    </TableRow>
  );
}

// ---------------------------------------------------------------------------
// Main page
// ---------------------------------------------------------------------------

const SOURCES: Source[] = ["panel", "api", "mcp", "system"];
type PositionsTab = "positions" | "history";

const BALANCE_SORT_KEYS = new Set([
  "account",
  "asset",
  "available",
  "held",
  "incoming",
  "updatedAt",
]);
const HISTORY_SORT_KEYS = new Set([
  "account",
  "asset",
  "at",
  "principal",
  "source",
  "status",
  "type",
]);

export function Positions() {
  const [params] = useSearchParams();
  return <PositionsPage key={params.toString()} />;
}

function PositionsPage() {
  const { t } = useTranslation("positions");
  const { t: tc } = useTranslation("common");
  const { fetchAccounts, fetchAdjustmentsPage, fetchGroups } = useOfficerApi();
  const can = useCan();
  const canBalances = can("balances.list.get");
  const features = useReferencePageFeatures();
  const canHistory = can("adjustments.list.get");
  const canAdjust = can("accounts.adjustments.apply.post");
  const canListAccounts = can("accounts.list.get");
  const canListGroups = can("groups.list.get");
  const [searchParams] = useSearchParams();
  const globalAccountFilter = useGlobalAccountFilter();
  const { showsAccounts } = accountScope();
  // While accounts are hidden the account and group filters stay empty, so no
  // request, export or share link from this page carries either.
  const initialAccount = showsAccounts
    ? globalAccountFilter.account ||
      textParam(searchParams.get("account")) ||
      ""
    : "";
  const initialGroup = showsAccounts
    ? (textParam(searchParams.get("group")) ?? "")
    : "";
  const initialAsset = textParam(searchParams.get("asset")) ?? "";
  const link = useLinkFilters(searchParams, (reader) => {
    const requested = reader.one("tab", ["positions", "history"], "positions");
    const history = canHistory && (!canBalances || requested === "history");
    const balances = reader.forTab("positions");
    const adjustments = reader.forTab("history");
    return {
      history,
      sort: history
        ? adjustments.sort(HISTORY_SORT_KEYS, { sort: "at", order: "desc" })
        : balances.sort(BALANCE_SORT_KEYS, { sort: "account", order: "asc" }),
      ranges: balanceRangesFromParams(searchParams, balances),
      type: adjustments.adjustmentType(),
      source: adjustments.one("source", [...SOURCES, "all"], "all"),
      status: adjustments.one("status", ["accepted", "rejected", "all"], "all"),
      atMode: adjustments.one("atMode", TIME_FILTER_MODES, "after"),
    };
  });
  const initialTab: PositionsTab = link.history ? "history" : "positions";
  const balanceLink = link.forTab("positions");
  const history = link.forTab("history");
  const balanceProblem = balanceLink.problem;
  const historyProblem = history.problem;

  const tabAllowed: Record<PositionsTab, boolean> = {
    positions: canBalances,
    history: canHistory,
  };
  const [selectedTab, setTab] = useState<PositionsTab>(initialTab);
  // A tab whose list the host denies is not shown; the page falls to the
  // other one.
  const tab: PositionsTab = tabAllowed[selectedTab]
    ? selectedTab
    : selectedTab === "positions"
      ? "history"
      : "positions";
  const [accountFilter, setAccountFilter] = useState(initialAccount);
  const [groupFilter, setGroupFilter] = useState(initialGroup);
  const [assetFilter, setAssetFilter] = useState(initialAsset);
  const [accountDraft, setAccountDraft] = useState(initialAccount);
  const [groupDraft, setGroupDraft] = useState(initialGroup);
  const [assetDraft, setAssetDraft] = useState(initialAsset);
  const [sourceFilter, setSourceFilter] = useState<Source | "__all__">(
    link.source === "all" ? "__all__" : link.source,
  );
  // The history type as the link or the Type control states it, "" for every
  // type. Only a known type narrows the history; any other value is reported
  // instead of being read as every type.
  const [typeParam, setTypeParam] = useState(link.type);
  const typeFilter = ADJUSTMENT_TYPES.find((type) => type === typeParam);
  const unknownTypeParam = typeParam !== "" && typeFilter === undefined;
  const initialId = textParam(searchParams.get("id")) ?? "";
  const [historyExternalId, setHistoryExternalId] = useState(initialId);
  const [appliedHistoryExternalId, setAppliedHistoryExternalId] =
    useState(initialId);
  const [historyStatusFilter, setHistoryStatusFilter] = useState<
    Adjustment["status"] | "__all__"
  >(link.status === "all" ? "__all__" : link.status);
  const [historyAtMode, setHistoryAtMode] = useState<RangeFilterMode>(
    link.atMode,
  );
  const [historyAtMin, setHistoryAtMin] = useState(
    searchParams.get("atMin") ?? "",
  );
  const [historyAtMax, setHistoryAtMax] = useState(
    searchParams.get("atMax") ?? "",
  );
  const [draftOpenRequest, setDraftOpenRequest] = useState(0);
  const [balancePage, setBalancePage] = useState(0);
  const [historyPage, setHistoryPage] = useState(0);
  const [balanceSize, setBalanceSize] = usePersistentPageSize(
    "pit-officer-positions-page-size",
  );
  const [historySize, setHistorySize] = usePersistentPageSize(
    "pit-officer-position-history-page-size",
  );
  const [balanceSort, setBalanceSort] = useState<{
    sort?: string;
    order?: SortOrder;
  }>(() =>
    initialTab === "positions" ? link.sort : { sort: "account", order: "asc" },
  );
  const [historySort, setHistorySort] = useState<{
    sort?: string;
    order?: SortOrder;
  }>(() =>
    initialTab === "history" ? link.sort : { sort: "at", order: "desc" },
  );
  const [balanceRanges, setBalanceRanges] = useState(() => link.ranges);
  const [balanceRangeDrafts, setBalanceRangeDrafts] = useState(
    () => link.ranges,
  );
  const advancedFilterDialogRef = useRef<HTMLDivElement | null>(null);
  const [moreFiltersOpen, setMoreFiltersOpen] = useState(false);
  const [historyExportBusy, setHistoryExportBusy] = useState(false);
  const [historyExportError, setHistoryExportError] = useState<string | null>(
    null,
  );
  const historyExport = useRef<AbortController | null>(null);
  // The account filter provider remounts this page on a caller or rights change.
  useLayoutEffect(() => {
    return () => historyExport.current?.abort();
  }, []);

  function sortHistory(field: string, next: SortOrder | "none") {
    if (link.history) link.fix("sort", "order");
    setHistorySort(next === "none" ? {} : { sort: field, order: next });
    setHistoryPage(0);
  }

  const resetHistoryPage = () => {
    setHistoryPage(0);
  };

  useEffect(() => {
    const account = globalAccountFilter.account;
    if (account === "") {
      return;
    }
    // Mirror the external global-account store into this page-local filter.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setAccountDraft(account);
    setAccountFilter(account);
    setBalancePage(0);
    resetHistoryPage();
  }, [globalAccountFilter.account]);

  const [adjustOpen, setAdjustOpen] = useState(false);
  const [adjustAccount, setAdjustAccount] = useState("");
  const [adjustAsset, setAdjustAsset] = useState("");
  const [adjustType, setAdjustType] = useState<AdjustmentType | "">("");
  const [adjustBalanceMode, setAdjustBalanceMode] =
    useState<AdjustmentMode>("absolute");
  const [adjustBalanceValue, setAdjustBalanceValue] = useState("");
  // Extended clone-prefill props (undefined = leave empty / disabled).
  const [adjustHeldMode, setAdjustHeldMode] = useState<
    AdjustmentMode | undefined
  >(undefined);
  const [adjustHeldValue, setAdjustHeldValue] = useState<string | undefined>(
    undefined,
  );
  const [adjustIncomingMode, setAdjustIncomingMode] = useState<
    AdjustmentMode | undefined
  >(undefined);
  const [adjustIncomingValue, setAdjustIncomingValue] = useState<
    string | undefined
  >(undefined);
  const [adjustAvgPrice, setAdjustAvgPrice] = useState<string | undefined>(
    undefined,
  );
  const [adjustProceeds, setAdjustProceeds] =
    useState<Adjustment["request"]["shortProceeds"]>();
  const [adjustRealizedPnl, setAdjustRealizedPnl] = useState<
    string | undefined
  >(undefined);
  const [adjustBalanceBoundsLower, setAdjustBalanceBoundsLower] = useState<
    string | undefined
  >(undefined);
  const [adjustBalanceBoundsUpper, setAdjustBalanceBoundsUpper] = useState<
    string | undefined
  >(undefined);
  const [adjustHeldBoundsLower, setAdjustHeldBoundsLower] = useState<
    string | undefined
  >(undefined);
  const [adjustHeldBoundsUpper, setAdjustHeldBoundsUpper] = useState<
    string | undefined
  >(undefined);
  const [adjustIncomingBoundsLower, setAdjustIncomingBoundsLower] = useState<
    string | undefined
  >(undefined);
  const [adjustIncomingBoundsUpper, setAdjustIncomingBoundsUpper] = useState<
    string | undefined
  >(undefined);

  const deferredAccountDraft = useDebouncedValue(
    accountDraft,
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  const deferredGroupDraft = useDebouncedValue(
    groupDraft,
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  const deferredAccount = accountFilter;
  const deferredGroup = groupFilter;
  const deferredAsset = assetFilter;
  // A blocked list has no previous query to keep during the debounce.
  const delayedRanges = useDebouncedValue(
    balanceProblem ? null : balanceRanges,
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  const requestBalanceRanges =
    delayedRanges === null ? balanceRanges : delayedRanges;
  const debouncedHistoryAtMin = useDebouncedFilter(historyAtMin);
  const debouncedHistoryAtMax = useDebouncedFilter(historyAtMax);

  const balanceListFilters = useMemo<BalanceListFilters>(() => {
    const filter: BalanceListFilters = {
      account: deferredAccount || undefined,
      asset: deferredAsset || undefined,
      groupCode: deferredGroup || undefined,
      limit: balanceSize,
      offset: balancePage * balanceSize,
      sort: balanceSort.sort,
      order: balanceSort.order,
    };
    addBalanceRanges(filter, requestBalanceRanges);
    return filter;
  }, [
    balancePage,
    balanceSize,
    balanceSort.order,
    balanceSort.sort,
    requestBalanceRanges,
    deferredAccount,
    deferredAsset,
    deferredGroup,
  ]);
  const balancesLoad = useBalancesPage(
    balanceListFilters,
    canBalances && !balanceProblem,
  );
  const balancesUnfiltered =
    balanceListFilters.account === undefined &&
    balanceListFilters.groupCode === undefined &&
    balanceListFilters.asset === undefined &&
    balanceListFilters.availableMode === undefined &&
    balanceListFilters.heldMode === undefined &&
    balanceListFilters.incomingMode === undefined &&
    balanceListFilters.averageEntryPriceMode === undefined &&
    balanceListFilters.realizedPnlMode === undefined &&
    balanceListFilters.updatedAtMode === undefined;

  const deferredSource = sourceFilter === "__all__" ? undefined : sourceFilter;
  const historyBaseFilters: GlobalAdjustmentsFilter = {
    id: appliedHistoryExternalId || undefined,
    account: deferredAccount || undefined,
    asset: deferredAsset || undefined,
    source: deferredSource,
    type: typeFilter,
    status: historyStatusFilter === "__all__" ? undefined : historyStatusFilter,
    sort: historySort.sort,
    order: historySort.order,
  };
  const historyFilters: GlobalAdjustmentsFilter = {
    ...historyBaseFilters,
    ...historyAtFilter(
      historyAtMode,
      debouncedHistoryAtMin,
      debouncedHistoryAtMax,
    ),
    limit: historySize,
    offset: historyPage * historySize,
  };
  const adjustmentsLoad = useAdjustmentsPage(
    historyFilters,
    canHistory && !historyProblem && !unknownTypeParam,
  );
  const historyUnfiltered =
    historyFilters.id === undefined &&
    historyFilters.account === undefined &&
    historyFilters.asset === undefined &&
    historyFilters.source === undefined &&
    historyFilters.type === undefined &&
    historyFilters.status === undefined &&
    historyFilters.atMode === undefined;

  const [accountSuggestions, setAccountSuggestions] = useState<string[]>([]);
  const [groupSuggestions, setGroupSuggestions] = useState<string[]>([]);
  const assetSuggestions = useAssetCodeSuggestions(assetDraft, true);
  const accountCurrencySuggestions =
    useAccountCurrencySuggestions(moreFiltersOpen);
  const visibleAccountSuggestions =
    deferredAccountDraft === "" ? [] : accountSuggestions;
  const visibleGroupSuggestions =
    deferredGroupDraft === "" ? [] : groupSuggestions;

  useEffect(() => {
    const query = deferredAccountDraft;
    if (query === "" || !canListAccounts) {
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
      .then((accounts) => {
        const next = accounts.map((account) => account.code);
        setAccountSuggestions((prev) =>
          sameStrings(prev, next) ? prev : next,
        );
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setAccountSuggestions((prev) => (prev.length === 0 ? prev : []));
        }
      });
    return () => controller.abort();
  }, [canListAccounts, deferredAccountDraft, fetchAccounts]);

  useEffect(() => {
    const query = deferredGroupDraft;
    if (query === "" || !canListGroups) {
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
      .then((groups) => {
        const next = groups.map((group) => group.code);
        setGroupSuggestions((prev) => (sameStrings(prev, next) ? prev : next));
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setGroupSuggestions((prev) => (prev.length === 0 ? prev : []));
        }
      });
    return () => controller.abort();
  }, [canListGroups, deferredGroupDraft, fetchGroups]);

  const openNewAdjust = () => {
    setDraftOpenRequest((current) => current + 1);
  };

  // Clone an adjustment record - open dialog prefilled with all request fields.
  const openCloneAdjust = (adj: Adjustment) => {
    const req = adj.request;
    setAdjustAccount(adj.account);
    setAdjustAsset(adj.asset);
    setAdjustType(req.type);
    setAdjustBalanceMode(req.balance?.mode ?? "absolute");
    setAdjustBalanceValue(req.balance?.value ?? "");
    setAdjustHeldMode(req.held?.mode);
    setAdjustHeldValue(req.held?.value);
    setAdjustIncomingMode(req.incoming?.mode);
    setAdjustIncomingValue(req.incoming?.value);
    setAdjustAvgPrice(req.averageEntryPrice);
    setAdjustRealizedPnl(req.realizedPnl);
    setAdjustProceeds(req.shortProceeds);
    setAdjustBalanceBoundsLower(req.balanceBounds?.lower);
    setAdjustBalanceBoundsUpper(req.balanceBounds?.upper);
    setAdjustHeldBoundsLower(req.heldBounds?.lower);
    setAdjustHeldBoundsUpper(req.heldBounds?.upper);
    setAdjustIncomingBoundsLower(req.incomingBounds?.lower);
    setAdjustIncomingBoundsUpper(req.incomingBounds?.upper);
    setAdjustOpen(true);
  };

  // A row can unmount and reopen before its write completes.
  const [adjusting, setAdjusting] = useState(false);
  const [decision, setDecision] = useState<AdjustmentDecision | null>(null);
  const nextWarning = useRef(0);
  const [warnings, setWarnings] = useState<{ id: number; message: string }[]>(
    [],
  );
  const onGone = useCallback((notice: AdjustmentNotice) => {
    if ("warning" in notice) {
      const warning = { id: nextWarning.current++, message: notice.warning };
      setWarnings((current) => [...current, warning]);
    } else setDecision(notice);
  }, []);
  const submission = {
    onStart: () => setDecision(null),
    onGone,
    busy: adjusting,
    setBusy: setAdjusting,
    onDone: () => {
      balancesLoad.reload();
      adjustmentsLoad.reload();
    },
  };
  // Open this position's adjustment history, pre-filtered by account + asset
  // (by asset alone while accounts are hidden). The asset filter is applied
  // client-side on the history list, so no new server parameter is introduced.
  const showAccountAssetHistory = (account: string, asset: string) => {
    if (showsAccounts) {
      setAccountFilter(account);
      setAccountDraft(account);
    }
    setAssetFilter(asset);
    setAssetDraft(asset);
    resetHistoryPage();
    setTab("history");
  };
  const filterHistoryAccount = (account: string) => {
    setAccountFilter(account);
    setAccountDraft(account);
    resetHistoryPage();
    setTab("history");
  };
  const filterHistoryAsset = (asset: string) => {
    setAssetFilter(asset);
    setAssetDraft(asset);
    resetHistoryPage();
    setTab("history");
  };
  const reloadActive = () => {
    if (tab === "positions") {
      balancesLoad.reload();
      return;
    }
    adjustmentsLoad.reload();
  };
  const updateBalanceRange = (
    key: BalanceRangeKey,
    next: BalanceRangeDraft,
  ) => {
    balanceLink.fix(key + "Mode");
    setBalanceRanges((current) => ({ ...current, [key]: next }));
    setBalancePage(0);
  };
  const updateBalanceRangeDraft = (
    key: BalanceRangeKey,
    next: BalanceRangeDraft,
  ) => {
    setBalanceRangeDrafts((current) => ({ ...current, [key]: next }));
  };
  const openAdvancedFilters = () => {
    setBalanceRangeDrafts(cloneBalanceRanges(balanceRanges));
    setMoreFiltersOpen(true);
  };
  const applyAdvancedFilters = () => {
    if (!reportInvalidFilterControls(advancedFilterDialogRef.current)) {
      return;
    }
    for (const key of Object.keys(balanceRangeDrafts) as BalanceRangeKey[]) {
      // Removing all drafts also discards refused modes with no operands.
      if (
        balanceRangeDrafts[key] === EMPTY_BALANCE_RANGES[key] ||
        balanceRanges[key].mode !== balanceRangeDrafts[key].mode
      )
        balanceLink.fix(key + "Mode");
    }
    setBalanceRanges(cloneBalanceRanges(balanceRangeDrafts));
    setBalancePage(0);
    setMoreFiltersOpen(false);
  };
  const advancedNumericFiltersValid = NUMERIC_RANGE_KEYS.every((key) => {
    const draft = balanceRangeDrafts[key];
    const operator = draft.mode === "all" ? "eq" : draft.mode;
    return (
      isDecimalRangeValid(operator, draft.min, draft.max) &&
      !needsCurrency(isDenominatedRangeKey(key), draft)
    );
  });
  const filterDraftChanged =
    accountDraft !== accountFilter ||
    groupDraft !== groupFilter ||
    assetDraft !== assetFilter;
  const accountGlobalLocked =
    globalAccountFilter.account !== "" &&
    accountFilter === globalAccountFilter.account;
  const accountGlobalToggle = useGlobalAccountToggle(
    accountDraft,
    visibleAccountSuggestions,
    (account) => {
      setAccountDraft(account);
      setAccountFilter(account);
      setBalancePage(0);
      resetHistoryPage();
    },
  );
  const applyIdentityFilters = () => {
    const nextAccount = accountDraft;
    const nextGroup = groupDraft;
    const nextAsset = assetDraft;
    setAccountFilter(nextAccount);
    setGroupFilter(nextGroup);
    setAssetFilter(nextAsset);
    setBalancePage(0);
    resetHistoryPage();
  };
  const applyIdentityField = (
    field: "account" | "group" | "asset",
    value: string,
  ) => {
    if (field === "account") {
      setAccountDraft(value);
      setAccountFilter(value);
      resetHistoryPage();
    } else if (field === "group") {
      setGroupDraft(value);
      setGroupFilter(value);
    } else {
      setAssetDraft(value);
      setAssetFilter(value);
      resetHistoryPage();
    }
    setBalancePage(0);
  };
  const applyIdentityFiltersOnEnter = (
    event: KeyboardEvent<HTMLInputElement>,
  ) => {
    if (event.key === "Enter") {
      applyIdentityFilters();
    }
  };
  const exportHistory = async () => {
    if (historyExport.current) return;
    const controller = new AbortController();
    historyExport.current = controller;
    const { signal } = controller;
    setHistoryExportBusy(true);
    setHistoryExportError(null);
    try {
      const filters = {
        ...historyBaseFilters,
        ...historyAtFilter(historyAtMode, historyAtMin, historyAtMax),
      };
      const ids = new Set<string>();
      const rows: string[][] = [];
      let total: number | undefined;
      do {
        const page = await fetchAdjustmentsPage(
          { ...filters, limit: MAX_LIST_LIMIT, offset: rows.length },
          signal,
        );
        if (signal.aborted) return;
        if (
          (total !== undefined && page.total !== total) ||
          (page.items.length === 0 && rows.length < page.total) ||
          rows.length + page.items.length > page.total
        ) {
          throw new Error(t("actions.historyExportIncomplete"));
        }
        total = page.total;
        for (const item of page.items) {
          if (ids.has(item.id)) {
            throw new Error(t("actions.historyExportIncomplete"));
          }
          ids.add(item.id);
          rows.push(adjustmentCsvRow(item));
        }
      } while (rows.length < total);
      if (signal.aborted) return;
      downloadCsv("position-adjustment-history.csv", [
        [
          "id",
          "at",
          "account",
          "asset",
          "source",
          "type",
          "status",
          "balance_mode",
          "balance_value",
          "held_mode",
          "held_value",
          "incoming_mode",
          "incoming_value",
          "average_entry_price",
          "balance_result",
          "held_result",
          "incoming_result",
          "rejected_code",
          "rejected_reason",
          "rejected_details",
          "short_proceeds_currency",
          "short_proceeds_mode",
          "short_proceeds_value",
          "short_proceeds_delta",
          "short_proceeds_result",
          "short_proceeds_cost",
          "short_proceeds_cost_result",
        ],
        ...rows,
      ]);
    } catch (err) {
      if (!signal.aborted) {
        setHistoryExportError(errMessage(err));
      }
    } finally {
      historyExport.current = null;
      if (!signal.aborted) setHistoryExportBusy(false);
    }
  };
  const positionCsvFilters = {
    account: accountFilter || undefined,
    asset: assetFilter || undefined,
    groupCode: groupFilter || undefined,
  };

  // Encode the active filter set (both tabs) as a shareable deep link. Only
  // non-default params are emitted, mirroring the API param names.
  const shareHref = useMemo(() => {
    const query = new URLSearchParams();
    if (tab === "history") {
      query.set("tab", "history");
    }
    if (appliedHistoryExternalId !== "") {
      query.set("id", appliedHistoryExternalId);
    }
    if (accountFilter !== "") {
      query.set("account", accountFilter);
    }
    if (groupFilter !== "") {
      query.set("group", groupFilter);
    }
    if (assetFilter !== "") {
      query.set("asset", assetFilter);
    }
    appendBalanceRanges(query, balanceRanges);
    if (sourceFilter !== "__all__") {
      query.set("source", sourceFilter);
    }
    if (typeParam !== "") {
      query.set("type", typeParam);
    }
    if (historyStatusFilter !== "__all__") {
      query.set("status", historyStatusFilter);
    }
    if (historyAtMin.trim() !== "") {
      query.set("atMode", historyAtMode);
      query.set("atMin", historyAtMin.trim());
    }
    if (historyAtMax.trim() !== "") {
      query.set("atMode", historyAtMode);
      query.set("atMax", historyAtMax.trim());
    }
    const activeSort = tab === "history" ? historySort : balanceSort;
    if (activeSort.sort !== undefined) {
      query.set("sort", activeSort.sort);
      if (activeSort.order !== undefined) {
        query.set("order", activeSort.order);
      }
    }
    return shareUrl("/positions", query);
  }, [
    accountFilter,
    appliedHistoryExternalId,
    assetFilter,
    balanceRanges,
    groupFilter,
    historyAtMax,
    historyAtMin,
    historyAtMode,
    historySort,
    historyStatusFilter,
    balanceSort,
    sourceFilter,
    tab,
    typeParam,
  ]);
  const balances =
    balancesLoad.load.state === "ready" ? balancesLoad.load.data.items : [];
  const pagedBalances = balances;
  const hasMoreBalances =
    balancesLoad.load.state === "ready" &&
    (balancePage + 1) * balanceSize < balancesLoad.load.data.total;
  const balancePager = (
    <TablePagination
      page={balancePage}
      canPrevious={balancePage > 0}
      canNext={hasMoreBalances}
      knownTotalPages={
        balancesLoad.load.state === "ready"
          ? knownPageCount(balancesLoad.load.data.total, balanceSize)
          : undefined
      }
      onPrevious={() => setBalancePage((p) => Math.max(0, p - 1))}
      onNext={() => setBalancePage((p) => p + 1)}
      onPage={setBalancePage}
    />
  );
  const adjustmentsPage =
    adjustmentsLoad.load.state === "ready" ? adjustmentsLoad.load.data : null;
  const pagedAdjustments = adjustmentsPage?.items ?? [];
  const historyPager = (
    <TablePagination
      page={historyPage}
      canPrevious={historyPage > 0}
      canNext={
        adjustmentsPage !== null &&
        (historyPage + 1) * historySize < adjustmentsPage.total
      }
      knownTotalPages={
        adjustmentsPage !== null
          ? knownPageCount(adjustmentsPage.total, historySize)
          : undefined
      }
      onPrevious={() => setHistoryPage((p) => Math.max(0, p - 1))}
      onNext={() => setHistoryPage((p) => p + 1)}
      onPage={setHistoryPage}
    />
  );
  const balanceRangeLabels: Record<BalanceRangeKey, string> = {
    available: t("balances.columns.available"),
    held: t("balances.columns.held"),
    incoming: t("balances.columns.incoming"),
    averageEntryPrice: t("balances.columns.avgEntryPrice"),
    realizedPnl: t("balances.columns.realizedPnl"),
    updatedAt: t("balances.columns.updated"),
  };
  const balanceRangeOperatorLabel = (
    key: BalanceRangeKey,
    mode: RangeFilterMode,
  ) => {
    if (mode === "greater_than" || mode === "less_than") {
      return t(`filters.range.${mode}`);
    }
    if (key === "updatedAt") {
      return tc(`operators.time.${mode}`);
    }
    return tc(`operators.number.${mode}`);
  };
  // A range that is not sent has no chip, so both of these reset it directly.
  // The page is left to the caller: it holds while the request does.
  const clearBalanceRanges = () => {
    balanceLink.fix(...Object.keys(balanceRanges).map((key) => key + "Mode"));
    setBalanceRanges(EMPTY_BALANCE_RANGES);
  };
  const clearHistoryAt = () => {
    history.fix("atMode");
    setHistoryAtMode("after");
    setHistoryAtMin("");
    setHistoryAtMax("");
  };
  function filterChipsFor(view: PositionsTab | "all") {
    const includeHistory = view !== "positions";
    // The requests follow the ranges with a delay, the chips at once.
    const sentRanges: BalanceListFilters = {};
    addBalanceRanges(sentRanges, balanceRanges);
    const sentHistoryAt = historyAtFilter(
      historyAtMode,
      historyAtMin,
      historyAtMax,
    );
    return [
      includeHistory && appliedHistoryExternalId !== ""
        ? {
            key: "externalId",
            label: t("history.columns.externalId"),
            value: appliedHistoryExternalId,
            clear: () => {
              setHistoryExternalId("");
              setAppliedHistoryExternalId("");
              resetHistoryPage();
            },
          }
        : null,
      view !== "history" && groupFilter !== ""
        ? {
            key: "group",
            label: t("filters.byGroup"),
            value: groupFilter,
            clear: () => {
              setGroupDraft("");
              setGroupFilter("");
              setBalancePage(0);
            },
          }
        : null,
      accountFilter !== ""
        ? {
            key: "account",
            label: t("filters.byAccount"),
            value: accountFilter,
            clear: () => {
              setAccountDraft("");
              setAccountFilter("");
              setBalancePage(0);
              resetHistoryPage();
            },
          }
        : null,
      assetFilter !== ""
        ? {
            key: "asset",
            label: t("filters.byAsset"),
            value: assetFilter,
            clear: () => {
              setAssetDraft("");
              setAssetFilter("");
              setBalancePage(0);
              resetHistoryPage();
            },
          }
        : null,
      includeHistory && sourceFilter !== "__all__"
        ? {
            key: "source",
            label: t("history.sourceLabel"),
            value: sourceLabel(sourceFilter),
            clear: () => {
              setSourceFilter("__all__");
              resetHistoryPage();
            },
          }
        : null,
      includeHistory && typeParam !== ""
        ? {
            key: "type",
            label: t("history.typeLabel"),
            value:
              typeFilter === undefined
                ? typeParam
                : adjustmentTypeLabel(t, typeFilter),
            clear: () => {
              setTypeParam("");
              resetHistoryPage();
            },
          }
        : null,
      includeHistory && historyStatusFilter !== "__all__"
        ? {
            key: "status",
            label: t("history.columns.status"),
            value: t(`history.status.${historyStatusFilter}`),
            clear: () => {
              setHistoryStatusFilter("__all__");
              resetHistoryPage();
            },
          }
        : null,
      includeHistory && sentHistoryAt.atMode !== undefined
        ? {
            key: "historyAt",
            label: t("history.columns.time"),
            value: rangeChipValue(
              tc(`operators.time.${historyAtMode}`),
              historyAtMode,
              historyAtMin,
              historyAtMax,
            ),
            clear: () => {
              clearHistoryAt();
              resetHistoryPage();
            },
          }
        : null,
      ...(view !== "history"
        ? (Object.keys(balanceRanges) as BalanceRangeKey[])
            .filter((key) => sentRanges[`${key}Mode`] !== undefined)
            .map((key) => {
              const draft = balanceRanges[key];
              return {
                key,
                label: balanceRangeLabels[key],
                value: rangeChipValue(
                  balanceRangeOperatorLabel(key, draft.mode),
                  draft.mode,
                  draft.min,
                  draft.max,
                  isDenominatedRangeKey(key) ? draft.currency : "",
                ),
                clear: () =>
                  updateBalanceRange(key, {
                    mode: "all",
                    min: "",
                    max: "",
                    currency: "",
                  }),
              };
            })
        : []),
    ].filter(
      (
        entry,
      ): entry is {
        key: string;
        label: string;
        value: string;
        clear: () => void;
      } => entry !== null,
    );
  }
  const activeFilterChips = filterChipsFor(tab);
  const visibleFilterChips =
    tab === "positions"
      ? activeFilterChips.filter((entry) =>
          [
            "available",
            "held",
            "incoming",
            "averageEntryPrice",
            "realizedPnl",
            "updatedAt",
          ].includes(entry.key),
        )
      : [];
  const advancedFilterCount = visibleFilterChips.length;
  const clearActiveFilters = () => {
    link.reset();
    clearBalanceRanges();
    clearHistoryAt();
    for (const entry of filterChipsFor("all")) {
      if (entry.key === "account" && accountGlobalLocked) {
        continue;
      }
      entry.clear();
    }
  };

  return (
    <Page
      wide
      title={t("title")}
      actions={
        <>
          <PageSizeSelect
            value={tab === "positions" ? balanceSize : historySize}
            onChange={(value) => {
              if (tab === "positions") {
                setBalanceSize(value);
                setBalancePage(0);
              } else {
                setHistorySize(value);
                resetHistoryPage();
              }
            }}
            ariaLabel={t("pagination.pageSize.ariaLabel")}
            rowCountLabel={(count) =>
              t("pagination.pageSize.rowCount", { count })
            }
          />
          <RefreshButton
            onClick={reloadActive}
            busy={
              tab === "positions"
                ? balancesLoad.load.state === "loading"
                : adjustmentsLoad.load.state === "loading"
            }
          />
          {tab === "positions"
            ? canBalances && (
                <>
                  {!balanceProblem && (
                    <CsvTransferMenu
                      exports={[
                        {
                          entity: "positions",
                          filters: positionCsvFilters,
                          label: t("actions.exportCsv"),
                        },
                      ]}
                    />
                  )}
                  {canAdjust && (
                    <Button size="sm" onClick={openNewAdjust}>
                      <Plus className="h-3.5 w-3.5" />
                      {t("actions.adjust")}
                    </Button>
                  )}
                </>
              )
            : canHistory &&
              features.csv && (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => void exportHistory()}
                  disabled={
                    historyExportBusy || unknownTypeParam || !!historyProblem
                  }
                >
                  <Download className="h-3.5 w-3.5" />
                  {historyExportBusy
                    ? t("actions.historyExporting")
                    : t("actions.exportHistoryCsv")}
                </Button>
              )}
        </>
      }
    >
      {warnings.map(({ id, message }) => (
        <ErrorBanner
          key={id}
          message={message}
          onDismiss={() =>
            setWarnings((current) => current.filter((item) => item.id !== id))
          }
        />
      ))}
      {decision && (
        <div className="flex items-start gap-2">
          <div>
            <p className="mb-1 text-xs text-muted-lt">
              {decision.account} / {decision.asset} · {decision.time}
            </p>
            <AdjustOutcomeView adjustment={decision.adjustment} />
          </div>
          <Button
            variant="ghost"
            size="sm"
            aria-label={tc("actions.close")}
            onClick={() => setDecision(null)}
          >
            <X className="h-4 w-4" />
          </Button>
        </div>
      )}
      {link.problem && <ErrorBanner message={link.problem} />}
      {unknownTypeParam && (
        <ErrorBanner message={t("history.unknownType", { type: typeParam })} />
      )}
      <ClearSortButton link={link.forTab(tab)} />
      <FilterBar
        active={
          !!link.problem || unknownTypeParam || activeFilterChips.length > 0
        }
        activeLabel={tc("filters.active")}
        onClearActive={clearActiveFilters}
        clearActiveLabel={tc("filters.clearAll")}
        chips={
          visibleFilterChips.length > 0 ? (
            <>
              {visibleFilterChips.map((entry) => (
                <FilterChip
                  key={entry.key}
                  label={`${entry.label}: ${entry.value}`}
                  removeLabel={tc("filters.removeAdvanced")}
                  onRemove={entry.clear}
                />
              ))}
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-6 text-[0.6875rem]"
                onClick={() => {
                  clearBalanceRanges();
                  setBalancePage(0);
                }}
              >
                {tc("filters.removeAllAdvanced")}
              </Button>
            </>
          ) : undefined
        }
        trailing={
          <>
            {tab === "positions" && (
              <MoreFiltersButton
                count={advancedFilterCount}
                label={tc("filters.more")}
                onClick={openAdvancedFilters}
              />
            )}
            <DecimalsMenu />
            <div className="flex items-end">
              {!link.problem && !unknownTypeParam && (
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
          tab === "history" ? (
            <ExactIdField
              trim={true}
              label={t("common:exactLookup.label")}
              value={historyExternalId}
              placeholder={t("common:exactLookup.placeholder", {
                entity: t("history.columns.externalId"),
              })}
              openLabel={t("common:exactLookup.open")}
              width={360}
              style={{ width: "100%" }}
              onChange={setHistoryExternalId}
              onOpen={(value) => {
                setAppliedHistoryExternalId(value);
                resetHistoryPage();
              }}
            />
          ) : undefined
        }
      >
        {tab === "positions" && showsAccounts && (
          <AutocompleteFilterField
            trim={true}
            label={t("filters.byGroup")}
            value={groupDraft}
            placeholder={t("accounts:createGroup.codeLabel")}
            suggestions={visibleGroupSuggestions}
            onChange={setGroupDraft}
            onSuggestionSelect={(value) => applyIdentityField("group", value)}
            onKeyDown={applyIdentityFiltersOnEnter}
            onClear={() => {
              setGroupDraft("");
              setGroupFilter("");
              setBalancePage(0);
            }}
            clearLabel={t("common:filters.clearField")}
          />
        )}
        {showsAccounts && (
          <AutocompleteFilterField
            trim={true}
            label={t("filters.byAccount")}
            value={accountDraft}
            placeholder={t("accounts:createAccount.codeLabel")}
            suggestions={visibleAccountSuggestions}
            onChange={(value) => {
              if (accountGlobalLocked && value === "") {
                globalAccountFilter.clear();
              }
              setAccountDraft(value);
            }}
            onSuggestionSelect={(value) => applyIdentityField("account", value)}
            onKeyDown={applyIdentityFiltersOnEnter}
            onClear={() => {
              if (accountGlobalLocked) {
                globalAccountFilter.clear();
              }
              setAccountDraft("");
              setAccountFilter("");
              setBalancePage(0);
              resetHistoryPage();
            }}
            clearLabel={t("common:filters.clearField")}
            globalToggle={accountGlobalToggle}
          />
        )}
        <AutocompleteFilterField
          trim={true}
          label={t("filters.byAsset")}
          value={assetDraft}
          placeholder={t("assets:createAsset.codeLabel")}
          suggestions={assetSuggestions.codes}
          width={160}
          onChange={setAssetDraft}
          onSuggestionSelect={(value) => applyIdentityField("asset", value)}
          onKeyDown={applyIdentityFiltersOnEnter}
          onClear={() => {
            setAssetDraft("");
            setAssetFilter("");
            setBalancePage(0);
            resetHistoryPage();
          }}
          clearLabel={t("common:filters.clearField")}
        />
        <div className="flex items-end">
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={applyIdentityFilters}
            disabled={!filterDraftChanged}
          >
            {tc("filters.apply")}
          </Button>
        </div>
        {tab === "history" && (
          <>
            <div className="grid gap-1">
              <FieldLabel>{t("history.sourceLabel")}</FieldLabel>
              <Segmented
                ariaLabel={t("history.sourceLabel")}
                value={history.invalid("source") ? undefined : sourceFilter}
                options={[
                  { value: "__all__", label: t("history.sourceAll") },
                  ...SOURCES.map((source) => ({
                    value: source,
                    label: sourceLabel(source),
                  })),
                ]}
                onChange={(value) => {
                  history.fix("source");
                  setSourceFilter(value as Source | "__all__");
                  resetHistoryPage();
                }}
              />
            </div>
            <div className="grid gap-1">
              <FieldLabel>{t("history.typeLabel")}</FieldLabel>
              <Segmented
                ariaLabel={t("history.typeLabel")}
                value={
                  history.invalid("type")
                    ? undefined
                    : typeParam === ""
                      ? "__all__"
                      : typeFilter
                }
                options={[
                  { value: "__all__", label: t("history.sourceAll") },
                  ...ADJUSTMENT_TYPES.map((type) => ({
                    value: type,
                    label: adjustmentTypeLabel(t, type),
                  })),
                ]}
                onChange={(value) => {
                  history.fix("type");
                  setTypeParam(value === "__all__" ? "" : value);
                  resetHistoryPage();
                }}
              />
            </div>
            <div className="grid gap-1">
              <FieldLabel>{t("history.columns.status")}</FieldLabel>
              <Segmented
                ariaLabel={t("history.columns.status")}
                value={
                  history.invalid("status") ? undefined : historyStatusFilter
                }
                options={[
                  { value: "__all__", label: t("history.sourceAll") },
                  { value: "accepted", label: t("history.status.accepted") },
                  { value: "rejected", label: t("history.status.rejected") },
                ]}
                onChange={(value) => {
                  history.fix("status");
                  setHistoryStatusFilter(
                    value as Adjustment["status"] | "__all__",
                  );
                  resetHistoryPage();
                }}
              />
            </div>
            <div className="grid gap-1">
              <FieldLabel>{t("history.columns.time")}</FieldLabel>
              <TimeRangeFilter
                operator={historyAtMode}
                refused={history.invalid("atMode")}
                from={historyAtMin}
                to={historyAtMax}
                showPresets={false}
                operators={operatorOptions(tc, "time")}
                onOperatorChange={(value) => {
                  history.fix("atMode");
                  setHistoryAtMode(value as RangeFilterMode);
                  resetHistoryPage();
                }}
                onFromChange={(value) => {
                  setHistoryAtMin(value);
                  resetHistoryPage();
                }}
                onToChange={(value) => {
                  setHistoryAtMax(value);
                  resetHistoryPage();
                }}
                clearLabel={tc("filters.clearField")}
              />
            </div>
          </>
        )}
      </FilterBar>

      {tab === "positions" && (
        <Dialog
          open={moreFiltersOpen}
          onOpenChange={(next) => {
            if (next) {
              setBalanceRangeDrafts(cloneBalanceRanges(balanceRanges));
            }
            setMoreFiltersOpen(next);
          }}
        >
          <DialogContent className="max-w-2xl">
            <DialogHeader>
              <DialogTitle>{tc("filters.more")}</DialogTitle>
              <DialogDescription>
                {t("filters.advancedDescription")}
              </DialogDescription>
            </DialogHeader>
            <div ref={advancedFilterDialogRef} className="grid gap-3">
              <PositionRangeFilter
                label={t("balances.columns.available")}
                draft={balanceRangeDrafts.available}
                refused={balanceLink.invalid("availableMode")}
                onChange={(next) => updateBalanceRangeDraft("available", next)}
              />
              <PositionRangeFilter
                label={t("balances.columns.held")}
                draft={balanceRangeDrafts.held}
                refused={balanceLink.invalid("heldMode")}
                onChange={(next) => updateBalanceRangeDraft("held", next)}
              />
              <PositionRangeFilter
                label={t("balances.columns.incoming")}
                draft={balanceRangeDrafts.incoming}
                refused={balanceLink.invalid("incomingMode")}
                onChange={(next) => updateBalanceRangeDraft("incoming", next)}
              />
              <PositionRangeFilter
                label={t("balances.columns.avgEntryPrice")}
                draft={balanceRangeDrafts.averageEntryPrice}
                refused={balanceLink.invalid("averageEntryPriceMode")}
                denominated
                currencySuggestions={accountCurrencySuggestions}
                onChange={(next) =>
                  updateBalanceRangeDraft("averageEntryPrice", next)
                }
              />
              <PositionRangeFilter
                label={t("balances.columns.realizedPnl")}
                draft={balanceRangeDrafts.realizedPnl}
                refused={balanceLink.invalid("realizedPnlMode")}
                denominated
                currencySuggestions={accountCurrencySuggestions}
                onChange={(next) =>
                  updateBalanceRangeDraft("realizedPnl", next)
                }
              />
              <PositionRangeFilter
                label={t("balances.columns.updated")}
                draft={balanceRangeDrafts.updatedAt}
                refused={balanceLink.invalid("updatedAtMode")}
                inputType="datetime-local"
                onChange={(next) => updateBalanceRangeDraft("updatedAt", next)}
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setBalanceRangeDrafts(EMPTY_BALANCE_RANGES);
                }}
              >
                {tc("filters.removeAdvanced")}
              </Button>
              <Button
                type="button"
                onClick={applyAdvancedFilters}
                disabled={!advancedNumericFiltersValid}
              >
                {tc("filters.applyAdvanced")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}

      {(canBalances || canHistory) && (
        <div className="flex w-fit gap-1 rounded-card border border-border bg-surface-2 p-1">
          {(["positions", "history"] as PositionsTab[])
            .filter((tabId) => tabAllowed[tabId])
            .map((tabId) => (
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

      {tab === "positions" && canBalances && (
        <>
          <div className="flex items-center gap-2">
            <Coins className="h-3.5 w-3.5 text-muted" />
            <p className="text-[0.6875rem] uppercase tracking-[0.07em] text-muted">
              {t("balances.sectionLabel")}
            </p>
          </div>

          {balancesLoad.load.state === "loading" && (
            <TableSkeleton cols={balanceTableCols(canAdjust)} />
          )}
          <StaleState {...balancesLoad} />
          {balancesLoad.load.state === "error" && (
            <ErrorState
              message={balancesLoad.load.error}
              onRetry={balancesLoad.reload}
            />
          )}
          {balancesLoad.load.state === "ready" && (
            <>
              {balancesLoad.load.error === null &&
                balancesLoad.load.data.total === 0 &&
                balancesUnfiltered && (
                  <VideoGuideNotice videos={["whyBalances", "balances"]} />
                )}
              {balancesLoad.load.data.total > 0 && balancePager}
              <BalancesTable
                balances={pagedBalances}
                empty={
                  balancesLoad.load.data.total === 0 ? (
                    <EmptyState
                      title={
                        balancesUnfiltered
                          ? t("balances.empty.title")
                          : t("balances.empty.noMatching")
                      }
                      hint={
                        balancesUnfiltered
                          ? t("balances.empty.hint")
                          : t("balances.empty.noMatchingHint")
                      }
                      action={
                        balancesUnfiltered && canAdjust ? (
                          <Button size="sm" onClick={openNewAdjust}>
                            <Plus className="h-3.5 w-3.5" />
                            {t("actions.adjust")}
                          </Button>
                        ) : undefined
                      }
                    />
                  ) : undefined
                }
                activeSort={balanceSort.sort}
                activeOrder={balanceSort.order}
                defaultDraftAccount={accountFilter}
                defaultDraftAsset={assetFilter}
                draftOpenRequest={draftOpenRequest}
                accountSuggestions={accountSuggestions}
                assetSuggestions={assetSuggestions.codes}
                onSortChange={(sort, order) => {
                  if (!link.history) link.fix("sort", "order");
                  setBalanceSort({ sort, order });
                  setBalancePage(0);
                }}
                submission={submission}
                onShowHistory={showAccountAssetHistory}
                onFilterAccount={(account) => {
                  setAccountFilter(account);
                  setBalancePage(0);
                }}
                onFilterAsset={(asset) => {
                  setAssetFilter(asset);
                  setBalancePage(0);
                }}
              />
              {balancesLoad.load.data.total > 0 && balancePager}
            </>
          )}
        </>
      )}

      {tab === "history" && canHistory && (
        <>
          <p className="text-[0.6875rem] uppercase tracking-[0.07em] text-muted">
            {t("history.sectionLabel")}
          </p>

          {historyExportError && <ErrorBanner message={historyExportError} />}
          {!unknownTypeParam &&
            !historyProblem &&
            adjustmentsLoad.load.state === "loading" && (
              <TableSkeleton cols={showsAccounts ? 10 : 9} />
            )}
          {!unknownTypeParam && !historyProblem && (
            <StaleState {...adjustmentsLoad} />
          )}
          {!unknownTypeParam &&
            !historyProblem &&
            adjustmentsLoad.load.state === "error" && (
              <ErrorState
                message={adjustmentsLoad.load.error}
                onRetry={adjustmentsLoad.reload}
              />
            )}
          {!unknownTypeParam &&
            !historyProblem &&
            adjustmentsLoad.load.state === "ready" &&
            adjustmentsLoad.load.error === null &&
            adjustmentsLoad.load.data.total === 0 &&
            historyUnfiltered && <VideoGuideNotice videos={["balances"]} />}
          {!unknownTypeParam &&
            !historyProblem &&
            adjustmentsLoad.load.state === "ready" &&
            (adjustmentsLoad.load.data.total === 0 ? (
              <EmptyState
                title={t("history.empty.title")}
                hint={t("history.empty.hint")}
              />
            ) : (
              <>
                {historyPager}
                <Table>
                  <TableHeader>
                    <TableRow className="hover:bg-transparent">
                      <TableHead>
                        <SortableHeader
                          field="at"
                          label={t("history.columns.time")}
                          description={t("history.columnDescriptions.time")}
                          direction={sortDirection(
                            historySort.sort,
                            historySort.order,
                            "at",
                          )}
                          onSort={sortHistory}
                        />
                      </TableHead>
                      {showsAccounts && (
                        <TableHead>
                          <SortableHeader
                            field="account"
                            label={t("history.columns.account")}
                            description={t(
                              "history.columnDescriptions.account",
                            )}
                            direction={sortDirection(
                              historySort.sort,
                              historySort.order,
                              "account",
                            )}
                            onSort={sortHistory}
                          />
                        </TableHead>
                      )}
                      <TableHead>
                        <SortableHeader
                          field="asset"
                          label={t("history.columns.asset")}
                          description={t("history.columnDescriptions.asset")}
                          direction={sortDirection(
                            historySort.sort,
                            historySort.order,
                            "asset",
                          )}
                          onSort={sortHistory}
                        />
                      </TableHead>
                      <TableHead className="w-[var(--positions-source-column-width)]">
                        <SortableHeader
                          field="source"
                          label={t("history.columns.source")}
                          description={t("history.columnDescriptions.source")}
                          direction={sortDirection(
                            historySort.sort,
                            historySort.order,
                            "source",
                          )}
                          onSort={sortHistory}
                        />
                      </TableHead>
                      <TableHead>
                        <SortableHeader
                          field="type"
                          label={t("history.columns.type")}
                          description={t("history.columnDescriptions.type")}
                          direction={sortDirection(
                            historySort.sort,
                            historySort.order,
                            "type",
                          )}
                          onSort={sortHistory}
                        />
                      </TableHead>
                      <TableHead>
                        <ColumnHeader
                          description={t("history.columnDescriptions.request")}
                        >
                          {t("history.columns.request")}
                        </ColumnHeader>
                      </TableHead>
                      <TableHead className="w-[var(--positions-status-column-width)]">
                        <SortableHeader
                          field="status"
                          label={t("history.columns.status")}
                          description={t("history.columnDescriptions.status")}
                          direction={sortDirection(
                            historySort.sort,
                            historySort.order,
                            "status",
                          )}
                          onSort={sortHistory}
                        />
                      </TableHead>
                      <TableHead>
                        <ColumnHeader
                          description={t("history.columnDescriptions.outcome")}
                        >
                          {t("history.columns.outcome")}
                        </ColumnHeader>
                      </TableHead>
                      <TableHead>
                        <ColumnHeader
                          description={t(
                            "history.columnDescriptions.externalId",
                          )}
                        >
                          {t("history.columns.externalId")}
                        </ColumnHeader>
                      </TableHead>
                      <TableHead className="text-right" />
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {pagedAdjustments.map((adj) => (
                      <HistoryRow
                        key={adj.id}
                        adj={adj}
                        onClone={openCloneAdjust}
                        onFilterAccount={filterHistoryAccount}
                        onFilterAsset={filterHistoryAsset}
                      />
                    ))}
                  </TableBody>
                </Table>
                {historyPager}
              </>
            ))}
        </>
      )}

      <AdjustDialog
        open={adjustOpen}
        onOpenChange={setAdjustOpen}
        initialAccount={adjustAccount}
        initialAsset={adjustAsset}
        initialType={adjustType}
        initialBalanceMode={adjustBalanceMode}
        initialBalanceValue={adjustBalanceValue}
        initialHeldMode={adjustHeldMode}
        initialHeldValue={adjustHeldValue}
        initialIncomingMode={adjustIncomingMode}
        initialIncomingValue={adjustIncomingValue}
        initialAvgPrice={adjustAvgPrice}
        initialRealizedPnl={adjustRealizedPnl}
        initialShortProceeds={adjustProceeds}
        initialBalanceBoundsLower={adjustBalanceBoundsLower}
        initialBalanceBoundsUpper={adjustBalanceBoundsUpper}
        initialHeldBoundsLower={adjustHeldBoundsLower}
        initialHeldBoundsUpper={adjustHeldBoundsUpper}
        initialIncomingBoundsLower={adjustIncomingBoundsLower}
        initialIncomingBoundsUpper={adjustIncomingBoundsUpper}
        assetSuggestions={assetSuggestions.codes}
        accountSuggestions={accountSuggestions}
        submission={submission}
      />
    </Page>
  );
}
