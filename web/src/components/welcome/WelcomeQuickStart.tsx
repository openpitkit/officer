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
import {
  BookOpen,
  ChartCandlestick,
  CheckCircle2,
  Landmark,
  ListChecks,
  RadioTower,
  WalletCards,
} from "lucide-react";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import type {
  Account,
  Asset,
  AssetClass,
  Limit,
  MarketDataInstance,
} from "@/api/types";
import { sameLimitTarget } from "@/api/limitTarget";
import { Button } from "@/components/ui/button";
import { Section } from "@/components/welcome/Section";
import { ApiError, MAX_LIST_LIMIT, useOfficerApi } from "@/framework";
import { accountScope } from "@/lib/accountScope";
import { articleLink } from "@/lib/siteLinks";
import { cn } from "@/lib/utils";

const DEMO_ACCOUNT_ID = "demo-main";
const BINANCE_MARKET_DATA_LABEL = "Binance spot";
const STATIC_MARKET_DATA_LABEL = "FX (static)";
const BINANCE_PROVIDER = "binance";
const MANUAL_PROVIDER = "byo";
// Asset class the server stamps on an asset it auto-created while processing an
// order for an unknown symbol. Preset reconciliation may overwrite this
// placeholder class, so it must match the server's constant byte-for-byte.
const AUTO_CREATED_ASSET_CLASS = "auto-created";

type ActionId = "account" | "policies" | "marketData" | "binance";

interface PresetInstrument {
  baseAsset: PresetAssetCode;
  externalSymbol: string;
  manualPrice: string;
  quoteAsset: PresetAssetCode;
}

interface PresetAsset {
  assetClass: string;
  code: string;
  title: string;
}

interface PresetAssetClass {
  code: string;
  notes: string;
  title: string;
}

interface StatusMessage {
  text: string;
  tone: "ok" | "warn";
}

const DEMO_LIMITS: Limit[] = [
  {
    policy: "rate_limit",
    mode: "reject",
    scope: "account",
    account: DEMO_ACCOUNT_ID,
    accountGroup: "",
    asset: "",
    values: { max_orders: "20", window: "1m" },
  },
  {
    policy: "order_size_limit",
    mode: "reject",
    scope: "account_underlying_asset",
    account: DEMO_ACCOUNT_ID,
    accountGroup: "",
    asset: "BTC",
    values: { max_quantity: "2" },
  },
  {
    policy: "order_size_limit",
    mode: "reject",
    scope: "account_settlement_asset",
    account: DEMO_ACCOUNT_ID,
    accountGroup: "",
    asset: "USD",
    values: { max_notional: "150000" },
  },
];

const DEMO_POSITIONS = [
  { asset: "USD", balance: "100000", averageEntryPrice: "1" },
  { asset: "BTC", balance: "1", averageEntryPrice: "65000" },
  { asset: "ETH", balance: "10", averageEntryPrice: "3500" },
  { asset: "USDT", balance: "25000", averageEntryPrice: "1" },
] as const;

const STATIC_MARKET_DATA_PRESET: PresetInstrument[] = [
  {
    externalSymbol: "USDT/USD",
    baseAsset: "USDT",
    quoteAsset: "USD",
    manualPrice: "0.9988",
  },
  {
    externalSymbol: "USDC/USD",
    baseAsset: "USDC",
    quoteAsset: "USD",
    manualPrice: "0.9999",
  },
  {
    externalSymbol: "USDT/USDC",
    baseAsset: "USDT",
    quoteAsset: "USDC",
    manualPrice: "0.9989",
  },
  {
    externalSymbol: "EURI/EUR",
    baseAsset: "EURI",
    quoteAsset: "EUR",
    manualPrice: "0.9995",
  },
  {
    externalSymbol: "AEUR/EUR",
    baseAsset: "AEUR",
    quoteAsset: "EUR",
    manualPrice: "0.9992",
  },
  {
    externalSymbol: "EURI/AEUR",
    baseAsset: "EURI",
    quoteAsset: "AEUR",
    manualPrice: "1.0002",
  },
];

const BINANCE_MARKET_DATA_PRESET: PresetInstrument[] = [
  {
    externalSymbol: "EURUSDT",
    baseAsset: "EUR",
    quoteAsset: "USDT",
    manualPrice: "",
  },
  {
    externalSymbol: "EURUSDC",
    baseAsset: "EUR",
    quoteAsset: "USDC",
    manualPrice: "",
  },
  {
    externalSymbol: "EUREURI",
    baseAsset: "EUR",
    quoteAsset: "EURI",
    manualPrice: "",
  },
  {
    externalSymbol: "USDTUSD",
    baseAsset: "USDT",
    quoteAsset: "USD",
    manualPrice: "",
  },
  {
    externalSymbol: "USDCUSD",
    baseAsset: "USDC",
    quoteAsset: "USD",
    manualPrice: "",
  },
  {
    externalSymbol: "USDCUSDT",
    baseAsset: "USDC",
    quoteAsset: "USDT",
    manualPrice: "",
  },
  {
    externalSymbol: "EURIUSDT",
    baseAsset: "EURI",
    quoteAsset: "USDT",
    manualPrice: "",
  },
];

const WELCOME_PRESET_ASSET_CLASSES: PresetAssetClass[] = [
  {
    code: "currency",
    title: "Currencies",
    notes:
      "Government-issued cash currencies used for settlement, cash balances, and FX conversion.",
  },
  {
    code: "stablecoin",
    title: "Stablecoins",
    notes: "Tokenized cash-equivalent settlement assets used by crypto venues.",
  },
  {
    code: "crypto",
    title: "Crypto assets",
    notes:
      "Native crypto assets used for demo balances and crypto venue risk checks.",
  },
];

const WELCOME_PRESET_ASSETS = [
  { code: "USD", title: "US Dollar", assetClass: "currency" },
  { code: "EUR", title: "Euro", assetClass: "currency" },
  { code: "BTC", title: "Bitcoin", assetClass: "crypto" },
  { code: "ETH", title: "Ethereum", assetClass: "crypto" },
  { code: "USDT", title: "Tether USD", assetClass: "stablecoin" },
  { code: "USDC", title: "USD Coin", assetClass: "stablecoin" },
  { code: "EURI", title: "Eurite", assetClass: "stablecoin" },
  { code: "AEUR", title: "Anchored Coins AEUR", assetClass: "stablecoin" },
] as const satisfies readonly PresetAsset[];

type PresetAssetCode = (typeof WELCOME_PRESET_ASSETS)[number]["code"];

function instrumentAssets(instruments: PresetInstrument[]): PresetAssetCode[] {
  return instruments.flatMap(({ baseAsset, quoteAsset }) => [
    baseAsset,
    quoteAsset,
  ]);
}

function apiErrorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    return error.message;
  }
  if (error instanceof Error) {
    return error.message;
  }
  return String(error);
}

class PresetApplyError extends Error {
  readonly appliedCount: number;

  constructor(error: unknown, appliedCount: number) {
    super(apiErrorMessage(error));
    this.name = "PresetApplyError";
    this.appliedCount = appliedCount;
  }
}

function findStaticMarketDataInstance(
  instances: MarketDataInstance[],
): MarketDataInstance | undefined {
  return findMarketDataInstance(
    instances,
    MANUAL_PROVIDER,
    STATIC_MARKET_DATA_LABEL,
  );
}

function findBinanceMarketDataInstance(
  instances: MarketDataInstance[],
): MarketDataInstance | undefined {
  return findMarketDataInstance(
    instances,
    BINANCE_PROVIDER,
    BINANCE_MARKET_DATA_LABEL,
  );
}

function findMarketDataInstance(
  instances: MarketDataInstance[],
  provider: string,
  label: string,
): MarketDataInstance | undefined {
  return instances.find(
    (instance) => instance.provider === provider && instance.label === label,
  );
}

function shouldReconcilePresetAsset(
  asset: Asset,
  preset: PresetAsset,
): boolean {
  return (
    asset.assetClass === "" ||
    asset.assetClass === AUTO_CREATED_ASSET_CLASS ||
    asset.assetClass === preset.assetClass
  );
}

function shouldUpdatePresetAssetClass(
  assetClass: AssetClass,
  preset: PresetAssetClass,
): boolean {
  return assetClass.title !== preset.title || assetClass.notes !== preset.notes;
}

function shouldUpdatePresetAsset(asset: Asset, preset: PresetAsset): boolean {
  return asset.title !== preset.title || asset.assetClass !== preset.assetClass;
}

function ActionButton({
  action,
  busy,
  children,
  onClick,
}: {
  action: ActionId;
  busy: ActionId | null;
  children: ReactNode;
  onClick: () => void;
}) {
  return (
    <Button
      type="button"
      variant={busy === action ? "default" : "outline"}
      onClick={onClick}
      disabled={busy !== null}
      className="justify-start"
    >
      {busy === action ? (
        <RadioTower className="animate-pulse" />
      ) : (
        <CheckCircle2 />
      )}
      {children}
    </Button>
  );
}

/**
 * The one-click starting points: demo positions, or a demo account when
 * accounts are shown, a barrier preset, and the Binance or static market-data
 * preset, each beside a link to the page that owns it, then the outcome of the
 * last action with how far a failed one got. While accounts are hidden, the
 * demo and the barriers go onto the operator's only account.
 */
export function WelcomeQuickStart() {
  const { t, i18n } = useTranslation();
  const {
    createAsset,
    createAssetClass,
    createAccount,
    createAdjustment,
    createMarketDataInstance,
    fetchAccounts,
    fetchAssetClasses,
    fetchAssets,
    fetchMarketData,
    fetchPoliciesPage,
    putLimit,
    restartMarketData,
    setAccountCurrency,
    setAccountNotes,
    setMarketDataInstanceEnabled,
    updateAsset,
    updateAssetClass,
    upsertMarketDataInstrument,
  } = useOfficerApi();
  const { showsAccounts, account: defaultAccount, accountFor } = accountScope();
  const demoActionLabel = showsAccounts
    ? t("welcome.actions.demoAccount")
    : t("welcome.actions.demoPositions");
  const [busy, setBusy] = useState<ActionId | null>(null);
  const [status, setStatus] = useState<StatusMessage | null>(null);

  const registration = useAssetConfirmation();
  const runAction = async (
    action: ActionId,
    label: string,
    fn: () => Promise<number | null>,
  ) => {
    setBusy(action);
    setStatus(null);
    try {
      const count = await fn();
      if (count === null) return;
      setStatus({
        tone: "ok",
        text: t("welcome.status.applied", { count, label }),
      });
    } catch (error) {
      const partialCount =
        error instanceof PresetApplyError ? error.appliedCount : 0;
      setStatus({
        tone: "warn",
        text:
          partialCount > 0
            ? t("welcome.status.partialFailed", {
                count: partialCount,
                label,
                message: apiErrorMessage(error),
              })
            : t("welcome.status.failed", {
                label,
                message: apiErrorMessage(error),
              }),
      });
    } finally {
      setBusy(null);
    }
  };

  // While accounts are hidden, the demo acts on the operator's only account,
  // which may be live: it writes only while that account holds no positions, and
  // it does not create or describe an account of its own. In either mode it
  // refuses to reset a realized P&L with its currency edit.
  const ensureDemoAccount = async () => {
    const demoAccount = accountFor(DEMO_ACCOUNT_ID);
    let applied = 0;
    try {
      // The code filter matches titles too, so the page is not cut to one row.
      const target = (
        await fetchAccounts({ code: demoAccount, codeMatch: "exact" })
      ).find((account) => account.code === demoAccount);
      if (!showsAccounts) {
        requireNoPositions(demoAccount, target);
      }
      if (target !== undefined) {
        requireNoPnlReset(target);
      }
      await ensureWelcomePresetAssets(
        DEMO_POSITIONS.map(({ asset }) => asset),
        () => {
          applied += 1;
        },
      );
      if (target === undefined) {
        await createAccount(DEMO_ACCOUNT_ID, "", "USD", "reject");
        applied += 1;
      }
      await setAccountCurrency(demoAccount, "USD", "reject");
      applied += 1;
      if (showsAccounts) {
        await setAccountNotes(demoAccount, t("welcome.presets.accountNote"));
        applied += 1;
      }
      for (const position of DEMO_POSITIONS) {
        await createAdjustment(
          demoAccount,
          {
            // The starting positions fund an account that holds none yet.
            type: "deposit",
            asset: position.asset,
            balance: { mode: "absolute", value: position.balance },
            averageEntryPrice: position.averageEntryPrice,
          },
          "reject",
          "reject",
        );
        applied += 1;
      }
      return applied;
    } catch (error) {
      throw new PresetApplyError(error, applied);
    }
  };

  // Like the positions demo, the barriers go onto the operator's only account
  // while accounts are hidden only when it has none of them yet.
  const applyPolicyPreset = async () => {
    const limits = DEMO_LIMITS.map((limit) => ({
      ...limit,
      account: accountFor(limit.account),
    }));
    let applied = 0;
    try {
      if (!showsAccounts) {
        await requireNoDemoBarriers(defaultAccount, limits);
      }
      const codes = new Set(limits.map((limit) => limit.asset).filter(Boolean));
      const missing: string[] = [];
      for (const code of codes) {
        const matches = await fetchAssets({
          code,
          codeMatch: "exact",
          limit: 1,
        });
        if (!matches.some((asset) => asset.code === code)) missing.push(code);
      }
      if (missing.length && !(await registration.confirm(missing))) return null;
      for (const limit of limits) {
        await putLimit(
          limit,
          "create",
          missing.includes(limit.asset) ? "create" : "reject",
        );
        applied += 1;
      }
      return applied;
    } catch (error) {
      throw new PresetApplyError(error, applied);
    }
  };

  const requireNoPositions = (account: string, row: Account | undefined) => {
    if (row === undefined) {
      throw new Error(t("welcome.status.accountMissing", { account }));
    }
    if (row.positionCount === undefined) {
      throw new Error(`account ${account}: list row has no positionCount`);
    }
    if (row.positionCount > 0) {
      throw new Error(t("welcome.status.accountHoldsPositions", { account }));
    }
  };

  const requireNoPnlReset = (row: Account) => {
    if (
      row.effectiveCurrency !== "USD" &&
      (row.pnlHaltReason !== "" || /[1-9]/.test(row.pnl ?? ""))
    ) {
      throw new Error(
        t("welcome.status.accountHoldsPnl", { account: row.code }),
      );
    }
  };

  const requireNoDemoBarriers = async (account: string, limits: Limit[]) => {
    const page = await fetchPoliciesPage({ account, limit: MAX_LIST_LIMIT });
    if (page.total > page.items.length) {
      throw new Error(t("welcome.status.barriersUnread", { account }));
    }
    const exists = limits.some((limit) =>
      page.items.some((row) => sameLimitTarget(row, limit)),
    );
    if (exists) {
      throw new Error(t("welcome.status.barriersExist", { account }));
    }
  };

  // Reconcile the preset asset classes and assets, reporting each applied step
  // through `onApplied` as it lands. The callback (not a return value) is what
  // preserves partial progress: a mid-loop failure still leaves the caller's
  // running count incremented for every step that already succeeded, so
  // PresetApplyError does not undercount.
  //
  // The max-size reads below are an implicit "fetch all existing" so the
  // presets can be matched against the current catalog; a deployment with more
  // than MAX_LIST_LIMIT asset classes or assets would truncate the list and
  // could cause a preset to be recreated as a duplicate. Acceptable for the
  // first-run welcome flow, which targets fresh installs.
  const ensureWelcomePresetAssets = async (
    codes: PresetAssetCode[],
    onApplied: () => void,
  ) => {
    const existingAssets = await fetchAssets({ limit: MAX_LIST_LIMIT });
    const assets = WELCOME_PRESET_ASSETS.filter(({ code }) =>
      codes.includes(code),
    )
      .map((preset) => ({
        preset,
        existing: existingAssets.find(({ code }) => code === preset.code),
      }))
      .filter(
        ({ preset, existing }) =>
          existing === undefined ||
          shouldReconcilePresetAsset(existing, preset),
      );
    const existingClasses = await fetchAssetClasses({ limit: MAX_LIST_LIMIT });
    for (const preset of WELCOME_PRESET_ASSET_CLASSES) {
      if (!assets.some(({ preset: asset }) => asset.assetClass === preset.code))
        continue;
      const existing = existingClasses.find(
        (assetClass) => assetClass.code === preset.code,
      );
      if (existing === undefined) {
        await createAssetClass(preset.code, preset.title, preset.notes);
        onApplied();
      } else if (shouldUpdatePresetAssetClass(existing, preset)) {
        await updateAssetClass(
          existing.code,
          preset.code,
          preset.title,
          preset.notes,
        );
        onApplied();
      }
    }

    for (const { preset, existing } of assets) {
      if (existing === undefined) {
        await createAsset(preset.code, preset.title, preset.assetClass);
        onApplied();
      } else if (shouldUpdatePresetAsset(existing, preset)) {
        await updateAsset(
          existing.code,
          preset.code,
          preset.title,
          preset.assetClass,
        );
        onApplied();
      }
    }
  };

  const applyMarketDataPreset = async () => {
    let applied = 0;
    try {
      const status = await fetchMarketData();
      let instance = findStaticMarketDataInstance(status.instances);
      if (instance === undefined) {
        instance = await createMarketDataInstance({
          provider: MANUAL_PROVIDER,
          label: STATIC_MARKET_DATA_LABEL,
          credentials: "",
          enabled: true,
        });
        applied += 1;
      }
      if (instance === undefined) {
        throw new Error(t("welcome.status.marketDataInstanceMissing"));
      }
      if (!instance.enabled) {
        await setMarketDataInstanceEnabled(instance.id, true);
        applied += 1;
      }
      await ensureWelcomePresetAssets(
        instrumentAssets(STATIC_MARKET_DATA_PRESET),
        () => {
          applied += 1;
        },
      );
      for (const instrument of STATIC_MARKET_DATA_PRESET) {
        await upsertMarketDataInstrument(
          instance.id,
          {
            ...instrument,
            enabled: true,
          },
          "reject",
        );
        applied += 1;
      }
      await restartMarketData();
      return applied;
    } catch (error) {
      throw new PresetApplyError(error, applied);
    }
  };

  const applyBinancePreset = async () => {
    let applied = 0;
    try {
      const status = await fetchMarketData();
      let instance = findBinanceMarketDataInstance(status.instances);
      if (instance === undefined) {
        instance = await createMarketDataInstance({
          provider: BINANCE_PROVIDER,
          label: BINANCE_MARKET_DATA_LABEL,
          credentials: "",
          enabled: true,
        });
        applied += 1;
      }
      if (instance === undefined) {
        throw new Error(t("welcome.status.binanceInstanceMissing"));
      }
      if (!instance.enabled) {
        await setMarketDataInstanceEnabled(instance.id, true);
        applied += 1;
      }
      await ensureWelcomePresetAssets(
        instrumentAssets(BINANCE_MARKET_DATA_PRESET),
        () => {
          applied += 1;
        },
      );
      for (const instrument of BINANCE_MARKET_DATA_PRESET) {
        await upsertMarketDataInstrument(
          instance.id,
          {
            ...instrument,
            enabled: true,
          },
          "reject",
        );
        applied += 1;
      }
      await restartMarketData();
      return applied;
    } catch (error) {
      throw new PresetApplyError(error, applied);
    }
  };

  return (
    <>
      {registration.dialog}
      <Section
        icon={WalletCards}
        label={t("welcome.sections.preTrade")}
        detailsHref={articleLink(i18n.language, {
          slug: "balances",
          section: "own-record",
        })}
      >
        <p>
          {showsAccounts
            ? t("welcome.preTrade.copy")
            : t("welcome.preTrade.copyUnnamed")}
        </p>
        <div className="mt-3 flex flex-wrap gap-2">
          <ActionButton
            action="account"
            busy={busy}
            onClick={() => {
              void runAction("account", demoActionLabel, ensureDemoAccount);
            }}
          >
            {demoActionLabel}
          </ActionButton>
          <ActionButton
            action="policies"
            busy={busy}
            onClick={() => {
              void runAction(
                "policies",
                t("welcome.actions.policyPreset"),
                applyPolicyPreset,
              );
            }}
          >
            {t("welcome.actions.policyPreset")}
          </ActionButton>
          <Button asChild variant="ghost">
            <Link to="/accounts">
              <Landmark />
              {showsAccounts
                ? t("welcome.actions.openAccounts")
                : t("welcome.actions.openAccount")}
            </Link>
          </Button>
          <Button asChild variant="ghost">
            <Link to="/policies">
              <ListChecks />
              {t("welcome.actions.openPolicies")}
            </Link>
          </Button>
        </div>
      </Section>

      <Section
        icon={ChartCandlestick}
        label={t("welcome.sections.marketData")}
        detailsHref={articleLink(i18n.language, {
          slug: "prices",
          section: "what-for",
        })}
      >
        <p>{t("welcome.marketData.copy")}</p>
        <div className="mt-3 flex flex-wrap gap-2">
          <ActionButton
            action="binance"
            busy={busy}
            onClick={() => {
              void runAction(
                "binance",
                t("welcome.actions.binancePreset"),
                applyBinancePreset,
              );
            }}
          >
            {t("welcome.actions.binancePreset")}
          </ActionButton>
          <span className="flex h-[var(--dens-button-h)] items-center px-1 text-xs font-bold uppercase tracking-[0.07em] text-muted">
            {t("welcome.actions.or")}
          </span>
          <ActionButton
            action="marketData"
            busy={busy}
            onClick={() => {
              void runAction(
                "marketData",
                t("welcome.actions.marketDataPreset"),
                applyMarketDataPreset,
              );
            }}
          >
            {t("welcome.actions.marketDataPreset")}
          </ActionButton>
          <Button asChild variant="ghost">
            <Link to="/market-data">
              <RadioTower />
              {t("welcome.actions.openMarketData")}
            </Link>
          </Button>
        </div>
      </Section>

      <Section
        icon={BookOpen}
        label={t("welcome.sections.optional")}
        detailsHref={articleLink(i18n.language, {
          slug: "drop-copy",
          section: "start-and-correct",
        })}
      >
        <p>{t("welcome.optional.copy")}</p>
      </Section>

      {status && (
        <div
          className={cn(
            "rounded-card border px-3 py-2 text-xs",
            status.tone === "ok"
              ? "border-[var(--ok)] bg-[var(--ok-dim)] text-[var(--ok)]"
              : "border-[var(--warn)] bg-[var(--warn-dim)] text-[var(--warn)]",
          )}
        >
          {status.text}
        </div>
      )}
    </>
  );
}
