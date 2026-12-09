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
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ShieldX, ClipboardCheck, LockKeyhole } from "lucide-react";

import {
  isInPlacePolicy,
  isSpotFundsPnlPolicy,
} from "@/api/spotFundsPnlPolicies";
import type { Account, Limit, RuleMode } from "@/api/types";
import { barrierCount } from "@/api/useLimits";
import { validateLimit } from "@/api/validate";
import {
  getAllowedScopes,
  getPolicies,
  getPolicyCatalogEntry,
  getPolicyKinds,
  kindHint,
  policyCatalogDescription,
  policyCatalogLabel,
  policyFieldHint,
  policyFieldLabel,
  scopeHasAccount,
  scopeHasAsset,
  scopeLabel,
  type Policy,
  type Scope,
} from "@/api/vocabulary";
import {
  ApiError,
  AUTOCOMPLETE_SUGGESTION_LIMIT,
  useCan,
  useOfficerApi,
  type MissingAccountPolicy,
} from "@/framework";
import {
  RULE_MODES,
  isSpotFundsLimitMode,
  limitPolicyHasMode,
  ruleModeLabel,
} from "@/framework/registries/vocabulary";
import { limitRouteId } from "@/framework/api/officerApi";
import { ChoiceCards } from "@/components/ChoiceCards";
import { Autocomplete } from "@/components/Autocomplete";
import { CodeSuggestionFailure } from "@/components/CodeSuggestionFailure";
import { ErrorBanner } from "@/components/PageStates";
import { SpotFundsModeCards } from "@/components/SpotFundsModeCards";
import { PolicyPicker } from "@/components/PolicyPicker";
import { PolicyWikiLink } from "@/components/PolicyWikiLink";
import { PolicyVideoButton } from "@/components/PolicyVideoButton";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { accountScope } from "@/lib/accountScope";
import {
  DEFAULT_SEARCH_DEBOUNCE_MS,
  useDebouncedValue,
} from "@/lib/useDebounce";
import { useAssetCodeSuggestions } from "@/lib/useAssetCodeSuggestions";
import { cn } from "@/lib/utils";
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

// ---------------------------------------------------------------------------
// Duration picker helpers (for the rate_limit `window` field)
// ---------------------------------------------------------------------------

type DurationUnit = "ms" | "s" | "m" | "h";

interface DurationParts {
  amount: string; // numeric string as typed
  unit: DurationUnit;
}

const DURATION_UNITS: DurationUnit[] = ["ms", "s", "m", "h"];

function mergeSuggestions(...groups: string[][]): string[] {
  return Array.from(new Set(groups.flat()));
}

/** Parse a Go-duration string (e.g. "500ms", "12s", "2m", "1h") into parts.
 *  Returns null when the string is not a recognised single-unit duration. */
function parseDuration(s: string): DurationParts | null {
  const trimmed = s.trim();
  const m = /^(\d+(?:\.\d+)?)(ms|s|m|h)$/.exec(trimmed);
  if (!m) {
    return null;
  }
  return { amount: m[1], unit: m[2] as DurationUnit };
}

/** Assemble a Go-duration string from {amount, unit}. Returns empty string
 *  when amount is blank or zero. */
function assembleDuration(parts: DurationParts): string {
  const n = Number(parts.amount);
  if (!parts.amount || !Number.isFinite(n) || n <= 0) {
    return "";
  }
  return `${parts.amount}${parts.unit}`;
}

/** Validate a fully assembled Go-duration string for the window field: must be
 *  > 0 and <= 24h (86400 seconds). Returns a key in the `policies.duration`
 *  group (rendered via `t`) or null. */
function validateDurationString(s: string): string | null {
  if (!s) return "duration.required";
  const parts = parseDuration(s);
  if (!parts) return "duration.invalid";
  const n = Number(parts.amount);
  if (!Number.isFinite(n) || n <= 0) return "duration.mustBePositive";
  // Convert to ms for the 24h ceiling check.
  const toMs: Record<DurationUnit, number> = {
    ms: 1,
    s: 1000,
    m: 60_000,
    h: 3_600_000,
  };
  if (n * toMs[parts.unit] > 86_400_000) return "duration.mustNotExceed24h";
  return null;
}

// ---------------------------------------------------------------------------
// Duration picker component
// ---------------------------------------------------------------------------

function DurationPicker({
  id,
  value,
  onChange,
}: {
  id: string;
  value: string; // Go-duration string (may be empty)
  onChange: (goStr: string) => void;
}) {
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation();
  const initial = parseDuration(value) ?? {
    amount: "",
    unit: "s" as DurationUnit,
  };
  const [parts, setParts] = useState<DurationParts>(initial);

  // Sync inward when the value changes externally (dialog reopen).
  useEffect(() => {
    const parsed = parseDuration(value);
    if (parsed) {
      // Intentional inward sync from the external Go-duration string.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setParts(parsed);
    } else if (!value) {
      setParts({ amount: "", unit: "s" });
    }
  }, [value]);

  const update = (next: DurationParts) => {
    setParts(next);
    onChange(assembleDuration(next));
  };

  const durationError = parts.amount
    ? validateDurationString(assembleDuration(parts))
    : null;

  return (
    <div className="flex flex-col gap-y-1.5">
      <div className="flex gap-2">
        <NumberStepper
          id={id}
          min="1"
          value={parts.amount}
          spellCheck={false}
          className="w-28"
          placeholder={t("duration.amountPlaceholder")}
          onChange={(amount) => update({ ...parts, amount })}
          onClear={() => update({ ...parts, amount: "" })}
          clearLabel={tc("filters.clearField")}
        />
        <Select
          value={parts.unit}
          onValueChange={(v) => update({ ...parts, unit: v as DurationUnit })}
        >
          <SelectTrigger className="flex-1">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {DURATION_UNITS.map((v) => (
              <SelectItem key={v} value={v}>
                {t(`duration.unit.${v}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      {durationError && (
        <p className="text-[0.6875rem] text-[var(--danger)]">
          {t(durationError)}
        </p>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------

interface FormState {
  mode: RuleMode | null;
  policy: Policy;
  scope: Scope;
  account: string;
  accountGroup: string;
  asset: string;
  values: Record<string, string>;
}

function emptyForm(initialAccount = ""): FormState {
  return {
    mode: "reject",
    policy: "rate_limit",
    scope: "broker",
    account: initialAccount,
    accountGroup: "",
    asset: "",
    values: {},
  };
}

function fromLimit(limit: Limit): FormState {
  return {
    mode: limit.mode,
    policy: limit.policy as Policy,
    scope: limit.scope as Scope,
    account: limit.account,
    accountGroup: limit.accountGroup,
    asset: limit.asset,
    values: { ...limit.values },
  };
}

/** The scopes the dialog offers for `policy`: while accounts are hidden, none
 *  with the account-group axis, since the server refuses any named group. */
function offeredScopes(policy: Policy): Scope[] {
  const allowed = getAllowedScopes(policy);
  return accountScope().showsAccounts
    ? allowed
    : allowed.filter((scope) => scope !== "account_group");
}

function applicableKinds(
  policy: Policy,
  scope: Scope,
  kinds: ReturnType<typeof getPolicyKinds>,
): ReturnType<typeof getPolicyKinds> {
  if (policy !== "order_size_limit") {
    return kinds;
  }
  if (scope === "underlying_asset" || scope === "account_underlying_asset") {
    return kinds.filter(({ kind }) => kind === "max_quantity");
  }
  if (scope === "settlement_asset" || scope === "account_settlement_asset") {
    return kinds.filter(({ kind }) => kind === "max_notional");
  }
  return kinds;
}

function errMessage(err: unknown): string {
  if (err instanceof ApiError) {
    return err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

/** Whether the host allows the route a policy is written through; a policy no
 *  route serves is not writable. */
// eslint-disable-next-line react-refresh/only-export-components -- Shared helper.
export function canWriteLimit(
  can: ReturnType<typeof useCan>,
  policy: string,
  method: "post" | "put",
): boolean {
  const routeId = limitRouteId(policy, method);
  return routeId !== undefined && can(routeId);
}

/** Whether the host allows at least one policy to be added; the add opener and
 *  the policy picker offer the same set. */
// eslint-disable-next-line react-refresh/only-export-components -- Shared helper.
export function canAddAnyPolicy(can: ReturnType<typeof useCan>): boolean {
  return getPolicies().some((policy) => canWriteLimit(can, policy, "post"));
}

/**
 * Create/edit dialog for one policy barrier. When `editing` is set the policy,
 * scope, account, and asset are locked (they form the barrier's identity) and
 * only the values are editable; otherwise all fields are editable. Validation
 * mirrors the cross-layer contract before the request is sent. Value fields are
 * labeled with human words from the policy catalog.
 * The rule mode is also locked on edit because it is part of the key.
 */
export function LimitDialog({
  open,
  editing,
  initialAccount = "",
  assetSuggestions = [],
  accountSuggestions = [],
  accountGroupSuggestions = [],
  policyCounts = {},
  orderSizeCounts,
  onOpenChange,
  onSaved,
}: {
  open: boolean;
  editing: Limit | null;
  initialAccount?: string;
  assetSuggestions?: string[];
  accountSuggestions?: string[];
  accountGroupSuggestions?: string[];
  policyCounts?: Partial<Record<Policy, number>>;
  orderSizeCounts: Record<RuleMode, number | undefined>;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("policies");
  const { t: tv } = useTranslation("validation");
  const { t: tc } = useTranslation();
  const officerApi = useOfficerApi();
  const { fetchAccounts, addLimit, putLimit } = officerApi;
  const fetchGroups =
    "fetchGroups" in officerApi ? officerApi.fetchGroups : undefined;
  const can = useCan();
  const canListAccounts = can("accounts.list.get");
  const canListGroups = can("groups.list.get");
  const { showsAccounts } = accountScope();
  // While accounts are hidden the field is not rendered, so the default
  // account seeded here is what every account-axis barrier carries.
  const seededAccount = accountScope().accountFor(initialAccount);
  const [form, setForm] = useState<FormState>(() => emptyForm(seededAccount));
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [choosingPolicy, setChoosingPolicy] = useState(editing === null);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [missingAccountConfirmOpen, setMissingAccountConfirmOpen] =
    useState(false);
  const [dialogAccountSuggestions, setDialogAccountSuggestions] = useState<
    Account[]
  >([]);
  const [dialogAccountGroupSuggestions, setDialogAccountGroupSuggestions] =
    useState<string[]>([]);

  const isEdit = editing !== null;
  const isSpotFundsPnl = isSpotFundsPnlPolicy(form.policy);
  const isAccountPnl = isSpotFundsPnl && form.scope === "account";
  const pnlAccount = isAccountPnl
    ? dialogAccountSuggestions.find(
        (account) => account.code === form.account.trim(),
      )
    : undefined;
  const isSpotFundsMode = form.policy === "spot_funds_limit_mode";
  const currencySuggestionResult = useAssetCodeSuggestions(
    form.values.currency ?? "",
    open && isSpotFundsPnl && !pnlAccount,
  );
  const dialogAssetSuggestionResult = useAssetCodeSuggestions(
    form.asset,
    open && !isEdit && !isSpotFundsPnl && scopeHasAsset(form.scope),
  );
  const hasAccountGroupAxis = isSpotFundsPnl && form.scope === "account_group";
  const accountSearch = useDebouncedValue(
    form.account.trim(),
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  const accountGroupSearch = useDebouncedValue(
    form.accountGroup.trim(),
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );

  // Reset the form whenever the dialog opens, seeding from the edited barrier.
  useEffect(() => {
    if (open) {
      // Reseed the form from the edited barrier each time the dialog opens.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setForm(editing ? fromLimit(editing) : emptyForm(seededAccount));
      setChoosingPolicy(editing === null);
      setError(null);
      setBusy(false);
      setConfirmOpen(false);
      setMissingAccountConfirmOpen(false);
      setDialogAccountSuggestions([]);
    }
  }, [open, editing, seededAccount]);

  useEffect(() => {
    if (
      !open ||
      !canListAccounts ||
      (!isAccountPnl && (isEdit || !showsAccounts)) ||
      !scopeHasAccount(form.scope) ||
      accountSearch === ""
    ) {
      return;
    }
    const controller = new AbortController();
    void fetchAccounts(
      {
        code: accountSearch,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((accounts) => {
        if (!controller.signal.aborted) {
          setDialogAccountSuggestions(accounts);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setDialogAccountSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [
    accountSearch,
    canListAccounts,
    fetchAccounts,
    form.scope,
    isAccountPnl,
    isEdit,
    open,
    showsAccounts,
  ]);

  useEffect(() => {
    if (
      !open ||
      isEdit ||
      !canListGroups ||
      !hasAccountGroupAxis ||
      accountGroupSearch === "" ||
      typeof fetchGroups !== "function"
    ) {
      return;
    }
    const controller = new AbortController();
    void fetchGroups(
      {
        code: accountGroupSearch,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((groups) => {
        if (!controller.signal.aborted) {
          setDialogAccountGroupSuggestions(groups.map((group) => group.code));
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setDialogAccountGroupSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [
    accountGroupSearch,
    canListGroups,
    fetchGroups,
    hasAccountGroupAxis,
    isEdit,
    open,
  ]);

  const allowedScopes = offeredScopes(form.policy);
  const showsAccountField = showsAccounts && scopeHasAccount(form.scope);
  const kinds = getPolicyKinds(form.policy);
  const visibleKinds = applicableKinds(form.policy, form.scope, kinds);

  // Pull the catalog entry for the current policy for descriptions + human labels.
  const catalogEntry = getPolicyCatalogEntry(form.policy);
  const searchableAccountSuggestions = useMemo(
    () =>
      mergeSuggestions(
        dialogAccountSuggestions.map((account) => account.code),
        accountSuggestions,
      ),
    [accountSuggestions, dialogAccountSuggestions],
  );
  const searchableAssetSuggestions = useMemo(
    () => mergeSuggestions(dialogAssetSuggestionResult.codes, assetSuggestions),
    [assetSuggestions, dialogAssetSuggestionResult.codes],
  );
  const searchableAccountGroupSuggestions = useMemo(
    () =>
      mergeSuggestions(dialogAccountGroupSuggestions, accountGroupSuggestions),
    [accountGroupSuggestions, dialogAccountGroupSuggestions],
  );

  const candidate = useMemo<Limit>(() => {
    const values: Record<string, string> = {};
    for (const { kind } of visibleKinds) {
      const v = form.values[kind];
      if (v !== undefined && v.trim().length > 0) {
        values[kind] = v.trim();
      }
    }
    if (pnlAccount) {
      if (pnlAccount.effectiveCurrency) {
        values.currency = pnlAccount.effectiveCurrency;
      } else {
        delete values.currency;
      }
    }
    return {
      policy: form.policy,
      mode: form.mode,
      scope: form.scope,
      account: scopeHasAccount(form.scope) ? form.account.trim() : "",
      accountGroup: hasAccountGroupAxis ? form.accountGroup.trim() : "",
      asset:
        !isSpotFundsPnl && scopeHasAsset(form.scope) ? form.asset.trim() : "",
      values,
    };
  }, [form, hasAccountGroupAxis, isSpotFundsPnl, pnlAccount, visibleKinds]);

  const validation = validateLimit(candidate);
  const policyCount = barrierCount(form, policyCounts, orderSizeCounts);
  const requiresEngineRebuild =
    !isEdit &&
    !isInPlacePolicy(form.policy) &&
    policyCount !== undefined &&
    policyCount === 0;

  const setPolicy = (policy: Policy) => {
    // Switching policy resets scope to the first allowed one and clears values,
    // since the kind set differs per policy.
    setForm((prev) => ({
      ...prev,
      policy,
      mode: limitPolicyHasMode(policy) ? "reject" : null,
      scope: offeredScopes(policy)[0] ?? "",
      values: {},
    }));
  };

  const setScope = (scope: Scope) => {
    setForm((prev) => ({ ...prev, scope }));
  };

  const setValue = (kind: string, value: string) => {
    setForm((prev) => ({
      ...prev,
      values: { ...prev.values, [kind]: value },
    }));
  };

  const requestSubmit = () => {
    if (validation) {
      setError(tv(validation.key, validation.values));
      return;
    }
    if (requiresEngineRebuild) {
      setConfirmOpen(true);
      return;
    }
    void submit();
  };

  const registration = useAssetConfirmation();
  const [accountRetry, setAccountRetry] = useState<(() => void) | null>(null);
  const submit = async (
    missingAccount: MissingAccountPolicy = "reject",
    missingAsset: MissingAssetPolicy = "reject",
  ) => {
    if (validation) {
      setError(tv(validation.key, validation.values));
      setConfirmOpen(false);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const saveLimit = isEdit ? putLimit : addLimit;
      await saveLimit(candidate, missingAccount, missingAsset);
      setConfirmOpen(false);
      setMissingAccountConfirmOpen(false);
      onOpenChange(false);
      onSaved();
    } catch (err) {
      if (
        missingAsset === "reject" &&
        registration.ask(
          err,
          candidate.asset,
          () => void submit(missingAccount, "create"),
        )
      ) {
        setConfirmOpen(false);
        setMissingAccountConfirmOpen(false);
        setBusy(false);
        return;
      }
      if (
        missingAccount === "reject" &&
        err instanceof ApiError &&
        err.code === "account_missing"
      ) {
        setConfirmOpen(false);
        setAccountRetry(() => () => void submit("create", missingAsset));
        setMissingAccountConfirmOpen(true);
        setBusy(false);
        return;
      }
      setError(errMessage(err));
      setBusy(false);
    }
  };

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent
          className={cn(
            "max-h-[90vh] overflow-y-auto",
            choosingPolicy ? "max-w-3xl" : "max-w-2xl",
          )}
        >
          <DialogHeader>
            <DialogTitle>
              {isEdit ? t("dialog.editTitle") : t("dialog.addTitle")}
            </DialogTitle>
            {choosingPolicy ? (
              <DialogDescription>{t("picker.description")}</DialogDescription>
            ) : (
              catalogEntry && (
                <DialogDescription>
                  {policyCatalogDescription(t, catalogEntry.id)}
                </DialogDescription>
              )
            )}
          </DialogHeader>

          {choosingPolicy ? (
            <PolicyPicker
              allowed={(policy) => canWriteLimit(can, policy, "post")}
              onSelect={(policy) => {
                setPolicy(policy);
                setChoosingPolicy(false);
              }}
            />
          ) : (
            <>
              <div className="flex flex-col gap-y-4">
                {isSpotFundsPnl && (
                  <p className="text-xs text-muted-lt">
                    {form.policy === "spot_funds_pnl_bounds_kill_switch"
                      ? t("dialog.fxFailSafeNote")
                      : t("dialog.positionFailSafeNote")}
                  </p>
                )}

                <div className="grid grid-cols-2 gap-3">
                  <div className="col-span-2 flex flex-col gap-y-1.5">
                    <Label>{t("dialog.policy")}</Label>
                    <div className="flex items-start justify-between gap-3">
                      <div className="flex min-w-0 flex-col gap-1">
                        <p className="text-sm font-semibold">
                          {policyCatalogLabel(t, form.policy)}
                        </p>
                        {catalogEntry && (
                          <PolicyWikiLink entry={catalogEntry} />
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        {!isEdit && (
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => setChoosingPolicy(true)}
                          >
                            {t("picker.changePolicy")}
                          </Button>
                        )}
                        <PolicyVideoButton policy={form.policy} />
                      </div>
                    </div>
                  </div>

                  <div className="flex flex-col gap-y-1.5">
                    <Label>{t("dialog.scope")}</Label>
                    <Select
                      value={form.scope}
                      onValueChange={setScope}
                      disabled={isEdit}
                    >
                      <SelectTrigger>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {allowedScopes.map((s) => (
                          <SelectItem key={s} value={s}>
                            {scopeLabel(tc, s)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </div>

                {(showsAccountField ||
                  hasAccountGroupAxis ||
                  scopeHasAsset(form.scope)) && (
                  <div
                    className={cn("grid gap-3", showsAccounts && "grid-cols-2")}
                  >
                    {showsAccountField && (
                      <div className="flex flex-col gap-y-1.5">
                        <Label htmlFor="limit-account">
                          {t("dialog.account")}
                        </Label>
                        <Autocomplete
                          id="limit-account"
                          value={form.account}
                          spellCheck={false}
                          placeholder={t("accounts:createAccount.codeLabel")}
                          disabled={isEdit}
                          suggestions={searchableAccountSuggestions}
                          onChange={(v) =>
                            setForm((prev) => ({ ...prev, account: v }))
                          }
                          onSuggestionSelect={(account) =>
                            setForm((prev) => ({ ...prev, account }))
                          }
                          onClear={() =>
                            setForm((prev) => ({ ...prev, account: "" }))
                          }
                          clearLabel={tc("filters.clearField")}
                        />
                      </div>
                    )}
                    {hasAccountGroupAxis && (
                      <div className="flex flex-col gap-y-1.5">
                        <Label htmlFor="limit-account-group">
                          {t("dialog.accountGroup")}
                        </Label>
                        <Autocomplete
                          id="limit-account-group"
                          value={form.accountGroup}
                          spellCheck={false}
                          placeholder={t("accounts:createGroup.codeLabel")}
                          disabled={isEdit}
                          suggestions={searchableAccountGroupSuggestions}
                          onChange={(v) =>
                            setForm((prev) => ({ ...prev, accountGroup: v }))
                          }
                          onClear={() =>
                            setForm((prev) => ({ ...prev, accountGroup: "" }))
                          }
                          clearLabel={tc("filters.clearField")}
                        />
                      </div>
                    )}
                    {!isSpotFundsPnl && scopeHasAsset(form.scope) && (
                      <div className="flex flex-col gap-y-1.5">
                        <Label htmlFor="limit-asset">{t("dialog.asset")}</Label>
                        <Autocomplete
                          id="limit-asset"
                          value={form.asset}
                          spellCheck={false}
                          placeholder={t("assets:createAsset.codeLabel")}
                          disabled={isEdit}
                          suggestions={searchableAssetSuggestions}
                          onChange={(v) =>
                            setForm((prev) => ({ ...prev, asset: v }))
                          }
                          onClear={() =>
                            setForm((prev) => ({ ...prev, asset: "" }))
                          }
                          clearLabel={tc("filters.clearField")}
                        />
                        <CodeSuggestionFailure
                          kind="asset"
                          failed={dialogAssetSuggestionResult.failed}
                        />
                      </div>
                    )}
                  </div>
                )}

                {limitPolicyHasMode(form.policy) && (
                  <div className="flex flex-col gap-y-1.5">
                    <div className="flex items-center justify-between gap-2">
                      <Label>{t("ruleMode.label")}</Label>
                      <VideoGuideButton video="orderReview" />
                    </div>
                    <ChoiceCards
                      label={t("ruleMode.label")}
                      options={RULE_MODES.map((mode) => ({
                        value: mode,
                        title: ruleModeLabel(t, mode),
                        description: t(`ruleMode.descriptions.${mode}`),
                        icon:
                          mode === "reject"
                            ? ShieldX
                            : mode === "review_without_hold"
                              ? ClipboardCheck
                              : LockKeyhole,
                      }))}
                      value={form.mode}
                      onChange={(mode) =>
                        setForm((prev) => ({ ...prev, mode }))
                      }
                      disabled={isEdit || busy}
                    />
                  </div>
                )}

                <div className="flex flex-col gap-y-3 rounded-card border border-border p-3">
                  <p className="text-[0.6875rem] uppercase tracking-[0.07em] text-muted">
                    {t("dialog.values")}
                  </p>
                  {visibleKinds.map(({ kind }) => {
                    // Human label/hint come from the policy catalog (domain ns), keyed
                    // by policy id + field key; the field-label helper shows the
                    // mnemonic key and reports it, and the hint falls back to the
                    // kind hint, so unknown fields still render.
                    const fieldLabel = policyFieldLabel(t, form.policy, kind);
                    const catalogHint = policyFieldHint(t, form.policy, kind);
                    const fieldHint =
                      catalogHint || kindHint(t, form.policy, kind);
                    const isDuration = kind === "window";
                    const isCurrency = kind === "currency";
                    const isMode = kind === "mode";
                    const chosenMode = form.values[kind];
                    const currencyValidationError =
                      isCurrency &&
                      (validation?.key === "limit.pnlCurrencyRequired" ||
                        validation?.key.startsWith("asset."));
                    return (
                      <div key={kind} className="flex flex-col gap-y-1.5">
                        <Label htmlFor={isMode ? undefined : `kind-${kind}`}>
                          {fieldLabel}
                        </Label>
                        {isMode ? (
                          <>
                            <SpotFundsModeCards
                              label={fieldLabel}
                              value={
                                isSpotFundsLimitMode(chosenMode)
                                  ? chosenMode
                                  : null
                              }
                              onChange={(mode) => setValue(kind, mode)}
                              disabled={busy}
                            />
                            <p className="text-[0.6875rem] text-muted">
                              {fieldHint}
                            </p>
                          </>
                        ) : isDuration ? (
                          <DurationPicker
                            id={`kind-${kind}`}
                            value={form.values[kind] ?? ""}
                            onChange={(v) => setValue(kind, v)}
                          />
                        ) : isCurrency ? (
                          <>
                            <Autocomplete
                              id={`kind-${kind}`}
                              value={
                                pnlAccount
                                  ? (candidate.values[kind] ?? "")
                                  : (form.values[kind] ?? "")
                              }
                              onChange={(value) => setValue(kind, value)}
                              suggestions={
                                pnlAccount ? [] : currencySuggestionResult.codes
                              }
                              disabled={busy || pnlAccount !== undefined}
                              aria-describedby="kind-currency-hint"
                              placeholder={
                                pnlAccount
                                  ? undefined
                                  : t("assets:createAsset.codeLabel")
                              }
                              spellCheck={false}
                              aria-invalid={
                                currencyValidationError || undefined
                              }
                              aria-errormessage={
                                currencyValidationError
                                  ? "kind-currency-error"
                                  : undefined
                              }
                              onClear={
                                pnlAccount
                                  ? undefined
                                  : () => setValue(kind, "")
                              }
                              clearLabel={tc("filters.clearField")}
                            />
                            <CodeSuggestionFailure
                              kind="asset"
                              failed={currencySuggestionResult.failed}
                            />
                            <p
                              id="kind-currency-hint"
                              className="text-[0.6875rem] text-muted"
                            >
                              {pnlAccount
                                ? t(
                                    pnlAccount.effectiveCurrency
                                      ? "dialog.accountCurrencyHint"
                                      : "dialog.accountCurrencyMissingHint",
                                  )
                                : fieldHint}
                            </p>
                          </>
                        ) : (
                          <>
                            <NumberStepper
                              id={`kind-${kind}`}
                              value={form.values[kind] ?? ""}
                              spellCheck={false}
                              min={
                                kind === "max_orders" || kind === "max_position"
                                  ? "0"
                                  : null
                              }
                              integerOnly={kind === "max_orders"}
                              valueType={
                                kind === "max_quantity" ? "quantity" : undefined
                              }
                              onChange={(value) => setValue(kind, value)}
                              onClear={() => setValue(kind, "")}
                              clearLabel={tc("filters.clearField")}
                            />
                            <p className="text-[0.6875rem] text-muted">
                              {fieldHint}
                            </p>
                          </>
                        )}
                      </div>
                    );
                  })}
                  <p className="text-[0.6875rem] text-muted">
                    {form.policy === "rate_limit"
                      ? t("dialog.rateLimitFootnote")
                      : isSpotFundsPnl
                        ? t(
                            pnlAccount
                              ? "dialog.pnlAccountBoundsFootnote"
                              : "dialog.pnlBoundsFootnote",
                          )
                        : isSpotFundsMode
                          ? t("dialog.modeFootnote")
                          : t("dialog.atLeastOneFootnote")}
                  </p>
                </div>

                {validation && (
                  <p
                    id="kind-currency-error"
                    role="alert"
                    className="text-[0.6875rem] text-[var(--danger)]"
                  >
                    {pnlAccount &&
                    validation.key === "limit.pnlCurrencyRequired"
                      ? t("dialog.accountCurrencyMissingHint")
                      : tv(validation.key, validation.values)}
                  </p>
                )}
                {error && !confirmOpen && (
                  <ErrorBanner
                    message={error}
                    onDismiss={() => setError(null)}
                  />
                )}
              </div>

              <DialogFooter>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => onOpenChange(false)}
                  disabled={busy}
                >
                  {tc("actions.cancel")}
                </Button>
                <Button
                  size="sm"
                  onClick={requestSubmit}
                  disabled={busy || validation !== null}
                >
                  {isEdit ? t("dialog.save") : t("dialog.addTitle")}
                </Button>
              </DialogFooter>
            </>
          )}
        </DialogContent>
      </Dialog>
      {registration.dialog}
      <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("restartConfirm.title")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("restartConfirm.description")}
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
            >
              {t("restartConfirm.confirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <AlertDialog
        open={missingAccountConfirmOpen}
        onOpenChange={setMissingAccountConfirmOpen}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("missingAccountConfirm.title")}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("missingAccountConfirm.description", {
                account: candidate.account,
              })}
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
                accountRetry?.();
              }}
              disabled={busy}
            >
              {t("missingAccountConfirm.confirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
