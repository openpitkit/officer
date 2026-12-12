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
import { ClearSortButton } from "@/components/ClearSortButton";
import {
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useState,
} from "react";
import type { KeyboardEvent } from "react";
import type { TFunction } from "i18next";
import { ExternalLink, Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";

import type {
  Account,
  Limit,
  PolicyFilter,
  PolicyListFilters,
  RuleMode,
  SortOrder,
} from "@/api/types";
import { DECIMAL_POLICY_FIELDS } from "@/api/builtInPolicies";
import { barrierCount, useLimitsPage } from "@/api/useLimits";
import { limitTarget, limitTargetKey } from "@/api/limitTarget";
import { useSpotFundsLimitMode } from "@/api/spotFundsLimitMode";
import {
  isRuleMode,
  limitPolicyHasMode,
  ruleModeLabel,
} from "@/framework/registries/vocabulary";
import { isInPlacePolicy } from "@/api/spotFundsPnlPolicies";
import {
  getPolicyCatalogEntry,
  policyCatalogDescription,
  policyLabel,
  scopeLabel,
  type Policy,
} from "@/api/vocabulary";
import {
  EmptyState,
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { Page } from "@/components/Page";
import { VideoGuideNotice } from "@/components/video/VideoGuideNotice";
import { DuplicateOrderGuard } from "@/components/DuplicateOrderGuard";
import { SpotFundsCurrencyWarning } from "@/components/SpotFundsCurrencyWarning";
import { RefreshButton } from "@/components/RefreshButton";
import {
  DecimalsMenu,
  PageSizeSelect,
  TablePagination,
} from "@/components/TableControls";
import { ValueChips } from "@/components/ValueChips";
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
  ApiError,
  AutocompleteFilterField,
  ColumnHeader,
  DeleteButton,
  EditButton,
  FieldLabel,
  FilterBar,
  FilterByButton,
  IdCell,
  AUTOCOMPLETE_SUGGESTION_LIMIT,
  MAX_LIST_LIMIT,
  RowActions,
  ShareLinkButton,
  SortableHeader,
  useCan,
  useOfficerApi,
} from "@/framework";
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
import { shownDigits, type ShownDecimals } from "@/i18n/format";
import { accountScope } from "@/lib/accountScope";
import { absoluteAppUrl, textParam } from "@/lib/shareLink";
import { sortDirection } from "@/lib/sortDirection";
import { knownPageCount } from "@/lib/tablePagination";
import { usePersistentPageSize } from "@/lib/tablePageSize";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "@/lib/globalAccountFilter";
import { useAssetCodeSuggestions } from "@/lib/useAssetCodeSuggestions";
import {
  LimitDialog,
  canAddAnyPolicy,
  canWriteLimit,
} from "@/pages/LimitDialog";
import { useDisplayPreferences } from "@/theme/display-context";

const ALL = "all";
const SCOPE_COLUMN_CLASS = "w-[var(--policies-scope-column-width)]";

// Wire policy-filter value -> the catalog kind id it selects, for labels and
// the description strip. The wire param is the short form; the catalog keys on
// the full kind id.
const POLICY_FILTER_KIND: Record<Exclude<PolicyFilter, "all">, string> = {
  rate: "rate_limit",
  order_size: "order_size_limit",
  position: "position_limit",
  spot_funds_pnl_bounds: "spot_funds_pnl_bounds_kill_switch",
  spot_funds_unrealized_pnl_bounds:
    "spot_funds_unrealized_pnl_bounds_kill_switch",
  spot_funds_total_pnl_bounds: "spot_funds_total_pnl_bounds_kill_switch",
  spot_funds_limit_mode: "spot_funds_limit_mode",
};

const POLICY_FILTERS: Exclude<PolicyFilter, "all">[] = [
  "rate",
  "order_size",
  "position",
  "spot_funds_pnl_bounds",
  "spot_funds_unrealized_pnl_bounds",
  "spot_funds_total_pnl_bounds",
  "spot_funds_limit_mode",
];

const LIMIT_SORT_KEYS = new Set([
  "policy",
  "scope",
  "account",
  "accountGroup",
  "asset",
  "maxOrders",
  "maxQuantity",
  "maxNotional",
  "maxPosition",
  "lowerBound",
  "upperBound",
]);

function errMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

function usePolicyCount(
  enabled: boolean,
  policy: Exclude<PolicyFilter, "all">,
  mode?: RuleMode,
) {
  const filters = useMemo<PolicyListFilters>(
    () => ({
      policy,
      ...(mode === undefined ? {} : { mode }),
      limit: 1,
      offset: 0,
    }),
    [policy, mode],
  );
  return useLimitsPage(filters, enabled);
}

// Policy description strip shown near the filter when a single policy is selected.
function PolicyDescription({ policy }: { policy: PolicyFilter }) {
  const { t } = useTranslation("policies");
  if (policy === ALL) {
    return null;
  }
  const entry = getPolicyCatalogEntry(POLICY_FILTER_KIND[policy]);
  if (!entry) {
    return null;
  }
  return (
    <p className="text-xs text-muted-lt">
      {policyCatalogDescription(t, entry.id)}{" "}
      <a
        href={entry.wikiUrl}
        target="_blank"
        rel="noreferrer"
        className="inline-flex items-center gap-0.5 text-accent hover:underline"
      >
        {t("wikiDetails")}
        <ExternalLink className="h-3 w-3" />
      </a>
    </p>
  );
}

/** Path of the policies screen filtered to this barrier's target; while
 *  accounts are hidden it carries neither the account nor the group. */
function policyRowHref(limit: Limit): string | null {
  const policy = POLICY_FILTERS.find(
    (filter) => POLICY_FILTER_KIND[filter] === limit.policy,
  );
  if (policy === undefined) return null;
  const query = new URLSearchParams();
  if (accountScope().showsAccounts) {
    if (limit.account !== "") {
      query.set("account", limit.account);
    }
    if (limit.accountGroup !== "") {
      query.set("accountGroup", limit.accountGroup);
    }
  }
  query.set("policy", policy);
  return `/policies?${query.toString()}`;
}

function requireRuleMode(mode: Limit["mode"]): RuleMode {
  if (!isRuleMode(mode)) {
    throw new Error("Missing or unknown limit rule mode");
  }
  return mode;
}

/** The values a row's chips show: rule and funds limit mode chips read as
 *  localized names, decimals with the digits a table shows, and every other
 *  kind as stored. */
function chipValues(
  limit: Limit,
  t: TFunction,
  decimals: ShownDecimals,
): Record<string, string> {
  const values = Object.fromEntries(
    Object.entries(limit.values).map(([kind, value]) => [
      kind,
      DECIMAL_POLICY_FIELDS.has(kind) ? shownDigits(value, decimals) : value,
    ]),
  );
  if (limitPolicyHasMode(limit.policy)) {
    return {
      ...values,
      mode: ruleModeLabel(t, requireRuleMode(limit.mode)),
    };
  }
  if (limit.policy !== "spot_funds_limit_mode") {
    return values;
  }
  return {
    ...values,
    mode: t(`spotFundsMode.modes.${limit.values.mode}.title`),
  };
}

function DeleteConfirm({
  target,
  open,
  requiresEngineRebuild,
  onOpenChange,
  onDone,
}: {
  target: Limit | null;
  open: boolean;
  requiresEngineRebuild: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation();
  const { deleteLimit } = useOfficerApi();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // While accounts are hidden the description names no account or group.
  const accountFragment = !accountScope().showsAccounts
    ? ""
    : target?.account
      ? t("delete.accountFragment", { account: target.account })
      : target?.accountGroup
        ? t("delete.accountGroupFragment", {
            accountGroup: target.accountGroup,
          })
        : "";

  const submit = async () => {
    if (!target) {
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await deleteLimit(limitTarget(target));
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
          <AlertDialogTitle>{t("delete.title")}</AlertDialogTitle>
          <AlertDialogDescription>
            <span className="block">
              {t("delete.description", {
                policy: target ? policyLabel(tc, target.policy) : "",
                scope: target ? scopeLabel(tc, target.scope) : "",
                account: accountFragment,
                mode:
                  target && limitPolicyHasMode(target.policy)
                    ? t("delete.modeFragment", {
                        mode: ruleModeLabel(t, requireRuleMode(target.mode)),
                      })
                    : "",
                asset: target?.asset
                  ? t("delete.assetFragment", { asset: target.asset })
                  : "",
              })}
            </span>
            {requiresEngineRebuild && (
              <span className="mt-2 block">
                {t("restartConfirm.description")}
              </span>
            )}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>
            {tc("actions.cancel")}
          </AlertDialogCancel>
          <AlertDialogAction
            onClick={(e) => {
              e.preventDefault();
              void submit();
            }}
            disabled={busy}
            className="bg-[var(--danger)] hover:opacity-90"
          >
            {tc("actions.delete")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function PoliciesTable({
  limits,
  activeSort,
  activeOrder,
  onSortChange,
  onFilterAccount,
  onFilterAsset,
  onEdit,
  onDelete,
}: {
  limits: Limit[];
  activeSort?: string;
  activeOrder?: SortOrder;
  onSortChange: (sort?: string, order?: SortOrder) => void;
  onFilterAccount: (account: string) => void;
  onFilterAsset: (asset: string) => void;
  onEdit: (limit: Limit) => void;
  onDelete: (limit: Limit) => void;
}) {
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation();
  const can = useCan();
  const canDelete = can("limits.delete");
  const { showsAccounts } = accountScope();
  const { decimals } = useDisplayPreferences();
  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead>
            <SortableHeader
              field="policy"
              label={t("table.policy")}
              description={t("table.columnDescriptions.policy")}
              direction={sortDirection(activeSort, activeOrder, "policy")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead className={SCOPE_COLUMN_CLASS}>
            <SortableHeader
              field="scope"
              label={t("table.scope")}
              description={t("table.columnDescriptions.scope")}
              direction={sortDirection(activeSort, activeOrder, "scope")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          {showsAccounts && (
            <TableHead>
              <SortableHeader
                field="account"
                label={t("table.account")}
                description={t("table.columnDescriptions.account")}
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
              label={t("table.asset")}
              description={t("table.columnDescriptions.asset")}
              direction={sortDirection(activeSort, activeOrder, "asset")}
              onSort={(field, next) =>
                onSortChange(
                  next === "none" ? undefined : field,
                  next === "none" ? undefined : next,
                )
              }
            />
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.values")}>
              {t("table.values")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="text-right">
            <ColumnHeader
              align="right"
              description={t("table.columnDescriptions.actions")}
            >
              {t("table.actions")}
            </ColumnHeader>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {limits.map((limit) => {
          const accountAxis = limit.account || limit.accountGroup;
          const assetAxis = limit.asset;
          const isAccountFilterable = limit.account.length > 0;
          const isAssetFilterable = limit.asset.length > 0;
          // The server refuses any named group while accounts are hidden, so
          // a group barrier is read-only then.
          const readOnly = !showsAccounts && limit.scope === "account_group";
          const rowHref = readOnly ? null : policyRowHref(limit);
          return (
            <TableRow
              key={limitTargetKey(limit)}
              className="hover:bg-transparent"
            >
              <TableCell>
                <Badge variant="accent">{policyLabel(tc, limit.policy)}</Badge>
              </TableCell>
              <TableCell
                className={`${SCOPE_COLUMN_CLASS} text-xs text-muted-lt`}
              >
                {scopeLabel(tc, limit.scope)}
              </TableCell>
              {showsAccounts && (
                <TableCell className="nums text-xs">
                  {accountAxis ? (
                    <div className="flex min-w-0 items-center gap-1">
                      <IdCell
                        value={accountAxis}
                        copyTitle={tc("rowActions.copyId")}
                        copiedTitle={tc("rowActions.copiedId")}
                      />
                      {isAccountFilterable && (
                        <span className="ml-auto flex shrink-0 items-center">
                          <FilterByButton
                            size={28}
                            title={tc("rowActions.filterByTitle", {
                              field: limit.account,
                            })}
                            href={absoluteAppUrl(
                              `/policies?account=${encodeURIComponent(limit.account)}`,
                            )}
                            onClick={() => onFilterAccount(limit.account)}
                          />
                        </span>
                      )}
                    </div>
                  ) : (
                    tc("value.none")
                  )}
                </TableCell>
              )}
              <TableCell className="nums text-xs">
                {assetAxis ? (
                  <div className="flex min-w-0 items-center gap-1">
                    <span className="min-w-0 truncate">{assetAxis}</span>
                    {isAssetFilterable && (
                      <span className="ml-auto flex shrink-0 items-center">
                        <FilterByButton
                          size={28}
                          title={tc("rowActions.filterByTitle", {
                            field: limit.asset,
                          })}
                          href={absoluteAppUrl(
                            `/policies?asset=${encodeURIComponent(limit.asset)}`,
                          )}
                          onClick={() => onFilterAsset(limit.asset)}
                        />
                      </span>
                    )}
                  </div>
                ) : (
                  tc("value.none")
                )}
              </TableCell>
              <TableCell>
                <ValueChips values={chipValues(limit, t, decimals)} />
              </TableCell>
              <TableCell className="text-right">
                {!readOnly && (
                  <RowActions>
                    {rowHref !== null && (
                      <ShareLinkButton
                        href={absoluteAppUrl(rowHref)}
                        title={tc("rowActions.shareTitle", {
                          entity: policyLabel(tc, limit.policy),
                        })}
                        copiedTitle={tc("rowActions.copiedLink")}
                      />
                    )}
                    {canWriteLimit(can, limit.policy, "put") && (
                      <EditButton
                        title={tc("rowActions.editTitle", {
                          entity: policyLabel(tc, limit.policy),
                        })}
                        onClick={() => onEdit(limit)}
                      />
                    )}
                    {limit.policy !== "spot_funds_limit_mode" && canDelete && (
                      <DeleteButton
                        title={tc("rowActions.deleteTitle", {
                          entity: policyLabel(tc, limit.policy),
                        })}
                        onClick={() => onDelete(limit)}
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

export function Limits() {
  const [params] = useSearchParams();
  return <LimitsPage key={params.toString()} />;
}

function LimitsPage() {
  const can = useCan();
  const canList = can("limits.list.get");
  const canReadMode = can("limits.spot-funds-limit-mode.get");
  const canListAccounts = can("accounts.list.get");
  const canListGroups = can("groups.list.get");
  const canAdd = canAddAnyPolicy(can);
  const spotFundsMode = useSpotFundsLimitMode(canReadMode);
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation();
  const officerApi = useOfficerApi();
  const { fetchAccounts } = officerApi;
  const fetchGroups =
    "fetchGroups" in officerApi ? officerApi.fetchGroups : undefined;
  const [searchParams] = useSearchParams();
  const globalAccountFilter = useGlobalAccountFilter();
  const { showsAccounts } = accountScope();
  // While accounts are hidden the account and group filters stay empty, so no
  // request, share link or suggestion fetch from this page carries either.
  const initialAccount = showsAccounts
    ? globalAccountFilter.account ||
      textParam(searchParams.get("account")) ||
      ""
    : "";
  const initialAccountGroup = showsAccounts
    ? (textParam(searchParams.get("accountGroup")) ?? "")
    : "";
  const initialAsset = textParam(searchParams.get("asset")) ?? "";
  const link = useLinkFilters(searchParams, (reader) => ({
    policy: reader.one("policy", [ALL, ...POLICY_FILTERS], ALL),
    sort: reader.sort(LIMIT_SORT_KEYS),
  }));

  const [accountFilter, setAccountFilter] = useState(initialAccount);
  const [accountGroupFilter, setAccountGroupFilter] =
    useState(initialAccountGroup);
  const [assetFilter, setAssetFilter] = useState(initialAsset);
  const [accountDraft, setAccountDraft] = useState(initialAccount);
  const [assetDraft, setAssetDraft] = useState(initialAsset);
  const [policyFilter, setPolicyFilter] = useState<PolicyFilter>(
    () => link.policy,
  );
  const [sort, setSort] = useState<{ sort?: string; order?: SortOrder }>(
    () => link.sort,
  );
  const [page, setPage] = useState(0);
  const [size, setSize] = usePersistentPageSize(
    "pit-officer-policies-page-size",
  );

  const deferredAccountDraft = useDeferredValue(accountDraft);
  const accountGlobalLocked =
    globalAccountFilter.account !== "" &&
    accountFilter === globalAccountFilter.account;
  const hasActiveFilters =
    accountFilter !== "" ||
    accountGroupFilter !== "" ||
    assetFilter !== "" ||
    policyFilter !== ALL;
  const clearFilters = () => {
    link.reset();
    if (!accountGlobalLocked) {
      setAccountDraft("");
      setAccountFilter("");
    }
    setAccountGroupFilter("");
    setAssetDraft("");
    setAssetFilter("");
    setPolicyFilter(ALL);
    setPage(0);
  };
  useEffect(() => {
    const nextAccount = globalAccountFilter.account;
    if (nextAccount === "") {
      return;
    }
    // Mirror the external global-account store into this page-local filter.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setAccountDraft(nextAccount);
    setAccountFilter(nextAccount);
    setPage(0);
  }, [globalAccountFilter.account]);

  const filters = useMemo<PolicyListFilters>(() => {
    const next: PolicyListFilters = {
      account: accountFilter || undefined,
      accountGroup: accountGroupFilter || undefined,
      asset: assetFilter || undefined,
      policy: policyFilter,
      sort: sort.sort,
      order: sort.order,
      limit: size,
      offset: page * size,
    };
    return next;
  }, [
    accountFilter,
    accountGroupFilter,
    assetFilter,
    page,
    policyFilter,
    size,
    sort.order,
    sort.sort,
  ]);
  const { load, reload } = useLimitsPage(filters, canList && !link.problem);
  const rateCount = usePolicyCount(canList, "rate");
  const orderSizeRejectCount = usePolicyCount(canList, "order_size", "reject");
  const orderSizeReviewCount = usePolicyCount(
    canList,
    "order_size",
    "review_without_hold",
  );
  const orderSizeHeldReviewCount = usePolicyCount(
    canList,
    "order_size",
    "review_with_hold",
  );
  const spotFundsPnlBoundsCount = usePolicyCount(
    canList,
    "spot_funds_pnl_bounds",
  );
  const spotFundsUnrealizedPnlBoundsCount = usePolicyCount(
    canList,
    "spot_funds_unrealized_pnl_bounds",
  );
  const spotFundsTotalPnlBoundsCount = usePolicyCount(
    canList,
    "spot_funds_total_pnl_bounds",
  );
  const policyCounts = useMemo(() => {
    const next: Partial<Record<Policy, number>> = {};
    if (rateCount.load.state === "ready") {
      next[POLICY_FILTER_KIND.rate] = rateCount.load.data.total;
    }
    if (spotFundsPnlBoundsCount.load.state === "ready") {
      next[POLICY_FILTER_KIND.spot_funds_pnl_bounds] =
        spotFundsPnlBoundsCount.load.data.total;
    }
    if (spotFundsUnrealizedPnlBoundsCount.load.state === "ready") {
      next[POLICY_FILTER_KIND.spot_funds_unrealized_pnl_bounds] =
        spotFundsUnrealizedPnlBoundsCount.load.data.total;
    }
    if (spotFundsTotalPnlBoundsCount.load.state === "ready") {
      next[POLICY_FILTER_KIND.spot_funds_total_pnl_bounds] =
        spotFundsTotalPnlBoundsCount.load.data.total;
    }
    return next;
  }, [
    rateCount.load,
    spotFundsPnlBoundsCount.load,
    spotFundsUnrealizedPnlBoundsCount.load,
    spotFundsTotalPnlBoundsCount.load,
  ]);
  const orderSizeCounts: Record<RuleMode, number | undefined> = {
    reject:
      orderSizeRejectCount.load.state === "ready"
        ? orderSizeRejectCount.load.data.total
        : undefined,
    review_without_hold:
      orderSizeReviewCount.load.state === "ready"
        ? orderSizeReviewCount.load.data.total
        : undefined,
    review_with_hold:
      orderSizeHeldReviewCount.load.state === "ready"
        ? orderSizeHeldReviewCount.load.data.total
        : undefined,
  };

  const reloadPolicyCounts = useCallback(() => {
    rateCount.reload();
    orderSizeRejectCount.reload();
    orderSizeReviewCount.reload();
    orderSizeHeldReviewCount.reload();
    spotFundsPnlBoundsCount.reload();
    spotFundsUnrealizedPnlBoundsCount.reload();
    spotFundsTotalPnlBoundsCount.reload();
  }, [
    orderSizeRejectCount,
    orderSizeReviewCount,
    orderSizeHeldReviewCount,
    rateCount,
    spotFundsPnlBoundsCount,
    spotFundsUnrealizedPnlBoundsCount,
    spotFundsTotalPnlBoundsCount,
  ]);
  // The without-currency warning depends on the mode row and on the P&L
  // bounds, so a put or delete from this page refreshes it with the lists.
  const reloadWarning = spotFundsMode.reload;
  const reloadLimits = useCallback(() => {
    reload();
    reloadPolicyCounts();
    reloadWarning();
  }, [reload, reloadPolicyCounts, reloadWarning]);

  const [accountSuggestions, setAccountSuggestions] = useState<Account[]>([]);
  const [accountGroupSuggestions, setAccountGroupSuggestions] = useState<
    string[]
  >([]);
  const visibleAccountSuggestions =
    deferredAccountDraft === ""
      ? []
      : accountSuggestions.map((account) => account.code);
  const accountGlobalToggle = useGlobalAccountToggle(
    accountDraft,
    visibleAccountSuggestions,
    (account) => {
      setAccountDraft(account);
      setAccountFilter(account);
      setPage(0);
    },
  );
  const assetSuggestions = useAssetCodeSuggestions(assetDraft, true);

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
      .then(setAccountSuggestions)
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setAccountSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [canListAccounts, deferredAccountDraft, fetchAccounts]);

  useEffect(() => {
    if (!showsAccounts || !canListGroups || typeof fetchGroups !== "function") {
      return;
    }
    const controller = new AbortController();
    void fetchGroups({ limit: MAX_LIST_LIMIT, sort: "code" }, controller.signal)
      .then((groups) => {
        const groupCodes = groups
          .map((group) => group.code)
          .filter((code) => code !== "");
        setAccountGroupSuggestions(groupCodes);
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          console.error(err);
          setAccountGroupSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [canListGroups, fetchGroups, showsAccounts]);

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<Limit | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Limit | null>(null);
  const deletePolicyCount =
    deleteTarget === null
      ? undefined
      : barrierCount(deleteTarget, policyCounts, orderSizeCounts);

  const rows = load.state === "ready" ? load.data.items : [];
  const total = load.state === "ready" ? load.data.total : 0;
  const hasMore = (page + 1) * size < total;
  const shownFrom = total === 0 ? 0 : page * size + 1;
  const shownTo = Math.min((page + 1) * size, total);
  const pager = (
    <TablePagination
      page={page}
      canPrevious={page > 0}
      canNext={hasMore}
      knownTotalPages={knownPageCount(total, size)}
      onPrevious={() => setPage((p) => Math.max(0, p - 1))}
      onNext={() => setPage((p) => p + 1)}
      onPage={setPage}
    />
  );

  const onSortChange = (nextSort?: string, nextOrder?: SortOrder) => {
    link.fix("sort", "order");
    setSort({ sort: nextSort, order: nextOrder });
    setPage(0);
  };

  const identityDraftChanged =
    accountDraft !== accountFilter || assetDraft !== assetFilter;
  const applyIdentityFilters = () => {
    setAccountFilter(accountDraft);
    setAssetFilter(assetDraft);
    setPage(0);
  };
  const applyIdentityField = (field: "account" | "asset", value: string) => {
    if (field === "account") {
      setAccountDraft(value);
      setAccountFilter(value);
    } else {
      setAssetDraft(value);
      setAssetFilter(value);
    }
    setPage(0);
  };
  const applyIdentityFiltersOnEnter = (
    event: KeyboardEvent<HTMLInputElement>,
  ) => {
    if (event.key === "Enter") {
      applyIdentityFilters();
    }
  };

  const openAdd = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (limit: Limit) => {
    setEditing(limit);
    setDialogOpen(true);
  };
  const shareHref = useMemo(() => {
    const query = new URLSearchParams();
    const account = accountFilter;
    const accountGroup = accountGroupFilter;
    const asset = assetFilter;
    if (account !== "") {
      query.set("account", account);
    }
    if (accountGroup !== "") {
      query.set("accountGroup", accountGroup);
    }
    if (asset !== "") {
      query.set("asset", asset);
    }
    if (policyFilter !== ALL) {
      query.set("policy", policyFilter);
    }
    if (sort.sort !== undefined) {
      query.set("sort", sort.sort);
      if (sort.order !== undefined) {
        query.set("order", sort.order);
      }
    }
    const text = query.toString();
    return absoluteAppUrl(`/policies${text === "" ? "" : `?${text}`}`);
  }, [
    accountFilter,
    accountGroupFilter,
    assetFilter,
    policyFilter,
    sort.order,
    sort.sort,
  ]);
  return (
    <Page
      wide
      title={t("title")}
      actions={
        <>
          <PageSizeSelect
            value={size}
            onChange={(value) => {
              setSize(value);
              setPage(0);
            }}
            ariaLabel={t("pagination.pageSize.ariaLabel")}
            rowCountLabel={(count) =>
              t("pagination.pageSize.rowCount", { count })
            }
          />
          {canList && (
            <RefreshButton onClick={reload} busy={load.state === "loading"} />
          )}
          {canAdd && (
            <Button size="sm" onClick={openAdd}>
              <Plus className="h-3.5 w-3.5" />
              {t("addPolicy")}
            </Button>
          )}
        </>
      }
    >
      <p className="text-xs text-muted-lt">{t("intro")}</p>

      {can("limits.duplicate-orders.get") && <DuplicateOrderGuard />}
      {canReadMode && <SpotFundsCurrencyWarning poll={spotFundsMode} />}

      {link.problem && <ErrorBanner message={link.problem} />}
      <ClearSortButton link={link} />
      <FilterBar
        active={hasActiveFilters || !!link.problem}
        activeLabel={tc("filters.active")}
        onClearActive={clearFilters}
        clearActiveLabel={tc("filters.clearAll")}
        trailing={
          <>
            <DecimalsMenu />
            <div className="flex items-end">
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
      >
        {showsAccounts && (
          <AutocompleteFilterField
            trim={true}
            label={t("filter.account")}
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
              setPage(0);
            }}
            clearLabel={tc("filters.clearField")}
            globalToggle={accountGlobalToggle}
          />
        )}
        <AutocompleteFilterField
          trim={true}
          label={t("filter.asset")}
          value={assetDraft}
          placeholder={t("assets:createAsset.codeLabel")}
          suggestions={assetSuggestions.codes}
          onChange={setAssetDraft}
          onSuggestionSelect={(value) => applyIdentityField("asset", value)}
          onKeyDown={applyIdentityFiltersOnEnter}
          onClear={() => {
            setAssetDraft("");
            setAssetFilter("");
            setPage(0);
          }}
          clearLabel={tc("filters.clearField")}
        />
        <div className="flex items-end">
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={applyIdentityFilters}
            disabled={!identityDraftChanged}
          >
            {tc("filters.apply")}
          </Button>
        </div>
        <div className="grid gap-1">
          <FieldLabel>{t("filter.policy")}</FieldLabel>
          <Select
            value={link.invalid("policy") ? "" : policyFilter}
            onValueChange={(value) => {
              link.fix("policy");
              setPolicyFilter(value as PolicyFilter);
              setPage(0);
            }}
          >
            <SelectTrigger className="h-8 w-52 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL}>{t("filter.allPolicies")}</SelectItem>
              {POLICY_FILTERS.map((policy) => (
                <SelectItem key={policy} value={policy}>
                  {policyLabel(tc, POLICY_FILTER_KIND[policy])}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      </FilterBar>

      <PolicyDescription policy={policyFilter} />

      {canList && (
        <>
          {load.state === "loading" && (
            <TableSkeleton cols={showsAccounts ? 6 : 5} />
          )}
          <StaleState load={load} reload={reload} />
          {load.state === "error" && (
            <ErrorState message={load.error} onRetry={reload} />
          )}
          {load.state === "ready" &&
            load.error === null &&
            !hasActiveFilters &&
            (total === 0 ||
              (total === 1 &&
                rows.length === 1 &&
                rows[0].policy === "spot_funds_limit_mode")) && (
              <VideoGuideNotice videos={["size", "rate", "pnl"]} />
            )}
          {load.state === "ready" &&
            (total === 0 ? (
              <EmptyState
                title={
                  hasActiveFilters
                    ? t("empty.noMatching")
                    : t("empty.noPolicies")
                }
                hint={
                  hasActiveFilters
                    ? t(
                        showsAccounts
                          ? "empty.noMatchingHint"
                          : "empty.noMatchingHintUnnamed",
                      )
                    : t("empty.noPoliciesHint")
                }
                action={
                  hasActiveFilters || !canAdd ? undefined : (
                    <Button size="sm" onClick={openAdd}>
                      <Plus className="h-3.5 w-3.5" />
                      {t("addPolicy")}
                    </Button>
                  )
                }
              />
            ) : (
              <>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs text-muted-lt">
                    {t("pagination.summary", {
                      from: shownFrom,
                      to: shownTo,
                      total,
                    })}
                  </span>
                  {pager}
                </div>
                <PoliciesTable
                  limits={rows}
                  activeSort={sort.sort}
                  activeOrder={sort.order}
                  onSortChange={onSortChange}
                  onFilterAccount={(account) => {
                    setAccountDraft(account);
                    setAccountFilter(account);
                    setPage(0);
                  }}
                  onFilterAsset={(asset) => {
                    setAssetDraft(asset);
                    setAssetFilter(asset);
                    setPage(0);
                  }}
                  onEdit={openEdit}
                  onDelete={setDeleteTarget}
                />
                {pager}
              </>
            ))}
        </>
      )}

      <LimitDialog
        open={dialogOpen}
        editing={editing}
        initialAccount={initialAccount}
        assetSuggestions={assetSuggestions.codes}
        accountSuggestions={accountSuggestions.map((account) => account.code)}
        accountGroupSuggestions={accountGroupSuggestions}
        policyCounts={policyCounts}
        orderSizeCounts={orderSizeCounts}
        onOpenChange={setDialogOpen}
        onSaved={reloadLimits}
      />
      <DeleteConfirm
        target={deleteTarget}
        open={deleteTarget !== null}
        requiresEngineRebuild={
          deleteTarget !== null &&
          !isInPlacePolicy(deleteTarget.policy) &&
          deletePolicyCount !== undefined &&
          deletePolicyCount <= 1
        }
        onOpenChange={(next) => {
          if (!next) {
            setDeleteTarget(null);
          }
        }}
        onDone={reloadLimits}
      />
    </Page>
  );
}
