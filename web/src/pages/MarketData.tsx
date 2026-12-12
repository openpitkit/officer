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
  settingString,
  isOptionalInt64,
  isOptionalJSONInt64,
  isPort,
  putIfFilled,
  putNumberIfFilled,
} from "@/components/venues/providerSettings";

import {
  ExternalLink,
  Plus,
  RefreshCw,
  RotateCcw,
  Send,
  Settings,
  Trash2,
  TriangleAlert,
} from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { DeleteConnectionDialog } from "@/components/venues/DeleteConnectionDialog";

import type {
  CredentialStorage,
  MarketDataInstance,
  MarketDataProvider,
  MarketDataSymbolMatch,
  MarketDataSymbolVerification,
} from "@/api/types";
import { useCredentialStorage } from "@/api/useCredentialStorage";
import { useMarketData } from "@/api/useMarketData";
import type { LoadState } from "@/api/usePolling";
import { Page } from "@/components/Page";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { VideoGuideNotice } from "@/components/video/VideoGuideNotice";
import {
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { ConnectionSettingFields } from "@/components/ConnectionSettingFields";
import { ibConnectionFields } from "@/components/connectionSettings";
import { SecretInput } from "@/components/SecretInput";
import { DecimalsMenu } from "@/components/TableControls";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  AddProviderButton,
  DeleteInstrumentDialog,
  DiagnosticPanel,
  InstrumentDraftRow,
  InstrumentsTable,
  ProviderGuideDialog,
  splitSymbolPair,
  symbolPairSource,
  SymbolSearchPanel,
  useSymbolSearch,
  useRowVerification,
  venueSymbolPair,
  VerifyResult,
  type FailedVerificationOutcome,
  type SymbolPair,
  UnsealedKeysWarning,
  VenueCardHeader,
  emptyInstrumentDraft,
  isInstrumentDraftFieldsValid,
} from "@/components/venues";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { NumberStepper } from "@/components/ui/number-stepper";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { codeLabel } from "@/i18n/codeLabel";
import {
  formatCompactDuration,
  formatDateTime,
  shownDigits,
  type ShownDecimals,
} from "@/i18n/format";
import {
  useCan,
  useOfficerApi,
  type MarketDataSymbolSearchInput,
} from "@/framework";
import {
  isDecimalString,
  isOptionalPositiveDecimalString,
} from "@/lib/numberStep";
import { articleLink } from "@/lib/siteLinks";
import { useDisplayPreferences } from "@/theme/display-context";

interface InstanceForm {
  provider: string;
  label: string;
  credentials: string;
  enabled: boolean;
}

interface SettingsForm {
  label: string;
  credentials: string;
}

type ProviderSettingsDraft = Record<string, string>;

interface InstrumentDraft {
  externalSymbol: string;
  baseAsset: string;
  quoteAsset: string;
  manualPrice: string;
  enabled: boolean;
}

interface DeleteInstrumentTarget {
  instance: MarketDataInstance;
  externalSymbol: string;
  ib: boolean;
}

const emptyInstrument: InstrumentDraft = {
  ...emptyInstrumentDraft,
  manualPrice: "",
};

function hasNonZeroDecimal(value?: string): boolean {
  const trimmed = value?.trim() ?? "";
  return trimmed !== "" && !/^0+(?:\.0+)?$/u.test(trimmed);
}

function isOptionalDecimal(value?: string): boolean {
  return isDecimalString(value ?? "");
}

function isInstrumentDraftValid(
  draft: InstrumentDraft,
  isManual: boolean,
): boolean {
  return (
    isInstrumentDraftFieldsValid(draft) &&
    (!isManual || isOptionalDecimal(draft.manualPrice))
  );
}

function isIBContractNumericValid(contract: IBContract): boolean {
  return (
    isOptionalInt64(contract.conId) &&
    isOptionalDecimal(contract.strike) &&
    isOptionalPositiveDecimalString(contract.multiplier ?? "")
  );
}

// Structured IB contract carried alongside the instrument draft. Mirrors the
// backend ibContractConfig shape persisted in the instance credentials JSON
// as the per-instrument contracts[external] override.
interface IBContract {
  symbol?: string;
  secType?: string;
  lastTradeDateOrContractMonth?: string;
  right?: string;
  multiplier?: string;
  exchange?: string;
  primaryExchange?: string;
  currency?: string;
  localSymbol?: string;
  tradingClass?: string;
  conId?: string;
  strike?: string;
  includeExpired?: boolean;
}

interface PairUsage {
  instanceExternalId: string;
  instanceLabel: string;
  providerType: string;
  externalSymbol: string;
}

type PairUsageMap = Record<string, PairUsage[]>;

// secType set surfaced in the IB contract editor.
const IB_SEC_TYPES = ["STK", "CASH", "CRYPTO", "FUT", "IND", "OPT"] as const;

// Exchange/contract defaults applied when the operator switches secType. Keys
// not present here are cleared so a prior secType's exchange never leaks.
const IB_SEC_TYPE_DEFAULTS: Record<string, Partial<IBContract>> = {
  STK: { exchange: "SMART", primaryExchange: "" },
  CASH: { exchange: "IDEALPRO" },
  CRYPTO: { exchange: "PAXOS" },
  IND: { exchange: "" },
  FUT: { exchange: "" },
  OPT: { exchange: "", right: "" },
};

function newEmptyIBContract(): IBContract {
  return {
    secType: "STK",
    exchange: "SMART",
  };
}

// Provider type whose instruments carry an operator-set manual mark price. Only
// this (bring-your-own / manual) provider exposes the price input; streaming
// providers get their marks from the source.
const MANUAL_PROVIDER = "byo";
const IB_PROVIDER = "ib";
const BINANCE_PROVIDER = "binance";
const KRAKEN_PROVIDER = "kraken";
const COINBASE_PROVIDER = "coinbase";
const ALPACA_PROVIDER = "alpaca";
const BITGET_PROVIDER = "bitget";
const OKX_PROVIDER = "okx";
const BYBIT_PROVIDER = "bybit";
const OANDA_PROVIDER = "oanda";
const FINNHUB_PROVIDER = "finnhub";
const OPENALGO_PROVIDER = "openalgo";
const MOCK_PROVIDER = "mock";

const IB_SITE_URL = "https://www.interactivebrokers.com";
const IB_DOCS_URL =
  "https://www.interactivebrokers.com/docs/tws-api/doc/md/streaming-data";
const BINANCE_DOCS_URL =
  "https://developers.binance.com/docs/binance-spot-api-docs/web-socket-streams";
const BINANCE_SYMBOLS_URL =
  "https://data-api.binance.vision/api/v3/exchangeInfo";
const BINANCE_SITE_URL = "https://www.binance.com";
const KRAKEN_SITE_URL = "https://www.kraken.com";
const KRAKEN_DOCS_URL =
  "https://docs.kraken.com/exchange/api-reference/spot-websocket-v2/ticker";
const KRAKEN_SYMBOLS_URL =
  "https://api.kraken.com/0/public/AssetPairs?assetVersion=1";
const COINBASE_SITE_URL = "https://www.coinbase.com";
const COINBASE_DOCS_URL =
  "https://docs.cdp.coinbase.com/exchange/websocket-feed/channels";
const COINBASE_SYMBOLS_URL = "https://api.exchange.coinbase.com/products";
const ALPACA_SITE_URL = "https://alpaca.markets";
const ALPACA_DOCS_URL =
  "https://docs.alpaca.markets/docs/real-time-stock-pricing-data";
const ALPACA_SYMBOLS_URL =
  "https://docs.alpaca.markets/us/docs/working-with-assets";
const ALPACA_DASHBOARD_URL =
  "https://app.alpaca.markets/user/profile#manage-accounts";
const OKX_SITE_URL = "https://www.okx.com";
const OKX_DOCS_URL =
  "https://www.okx.com/docs-v5/en/#websocket-api-public-channel-tickers-channel";
const OKX_SYMBOLS_URL =
  "https://www.okx.com/api/v5/public/instruments?instType=SPOT";
const BYBIT_SITE_URL = "https://www.bybit.com";
const BYBIT_DOCS_URL =
  "https://bybit-exchange.github.io/docs/v5/websocket/public/ticker";
const BYBIT_SYMBOLS_URL =
  "https://api.bybit.com/v5/market/instruments-info?category=spot";
const OANDA_SITE_URL = "https://www.oanda.com";
const OANDA_DOCS_URL = "https://developer.oanda.com/rest-live-v20/pricing-ep/";
const OANDA_SYMBOLS_URL =
  "https://developer.oanda.com/rest-live-v20/instrument-df/";
const OANDA_TOKEN_URL = "https://hub.oanda.com/tpa/personal_token";
const FINNHUB_SITE_URL = "https://finnhub.io";
const FINNHUB_DOCS_URL = "https://finnhub.io/docs/api/websocket-trades";
const FINNHUB_SYMBOLS_URL = "https://finnhub.io/docs/api";
const FINNHUB_DASHBOARD_URL = "https://finnhub.io/dashboard";
const OPENALGO_DOCS_URL =
  "https://docs.openalgo.in/api-documentation/v1/websockets";
const OPENALGO_SYMBOLS_URL = "https://docs.openalgo.in/symbol-format";

const MARKET_DATA_DIALOG_CONTENT_CLASS =
  "max-h-[90vh] max-w-[40rem] overflow-y-auto";

const PROVIDERS_WITH_SETTINGS = new Set([
  IB_PROVIDER,
  ALPACA_PROVIDER,
  BYBIT_PROVIDER,
  OANDA_PROVIDER,
  FINNHUB_PROVIDER,
  OPENALGO_PROVIDER,
]);

const PROVIDERS_WITH_CUSTOM_INSTRUMENT_DIALOG = new Set([IB_PROVIDER]);

const PROVIDER_ORDER = [
  IB_PROVIDER,
  BINANCE_PROVIDER,
  KRAKEN_PROVIDER,
  COINBASE_PROVIDER,
  ALPACA_PROVIDER,
  OKX_PROVIDER,
  BITGET_PROVIDER,
  BYBIT_PROVIDER,
  OANDA_PROVIDER,
  FINNHUB_PROVIDER,
  OPENALGO_PROVIDER,
  MANUAL_PROVIDER,
  MOCK_PROVIDER,
];
const FALLBACK_PROVIDERS: MarketDataProvider[] = [
  { type: IB_PROVIDER, title: "Interactive Brokers" },
  { type: BINANCE_PROVIDER, title: "Binance" },
  { type: KRAKEN_PROVIDER, title: "Kraken" },
  { type: COINBASE_PROVIDER, title: "Coinbase" },
  { type: ALPACA_PROVIDER, title: "Alpaca" },
  { type: OKX_PROVIDER, title: "OKX" },
  { type: BITGET_PROVIDER, title: "Bitget" },
  { type: BYBIT_PROVIDER, title: "Bybit" },
  { type: OANDA_PROVIDER, title: "OANDA" },
  { type: FINNHUB_PROVIDER, title: "Finnhub" },
  { type: OPENALGO_PROVIDER, title: "OpenAlgo" },
  { type: MANUAL_PROVIDER, title: "BYO" },
  { type: MOCK_PROVIDER, title: "Mock" },
];

const PROVIDER_LINKS: Record<
  string,
  { siteUrl?: string; docsUrl?: string; symbolsUrl?: string }
> = {
  [IB_PROVIDER]: { siteUrl: IB_SITE_URL, docsUrl: IB_DOCS_URL },
  [BINANCE_PROVIDER]: {
    siteUrl: BINANCE_SITE_URL,
    docsUrl: BINANCE_DOCS_URL,
    symbolsUrl: BINANCE_SYMBOLS_URL,
  },
  [KRAKEN_PROVIDER]: {
    siteUrl: KRAKEN_SITE_URL,
    docsUrl: KRAKEN_DOCS_URL,
    symbolsUrl: KRAKEN_SYMBOLS_URL,
  },
  [COINBASE_PROVIDER]: {
    siteUrl: COINBASE_SITE_URL,
    docsUrl: COINBASE_DOCS_URL,
    symbolsUrl: COINBASE_SYMBOLS_URL,
  },
  [ALPACA_PROVIDER]: {
    siteUrl: ALPACA_SITE_URL,
    docsUrl: ALPACA_DOCS_URL,
    symbolsUrl: ALPACA_SYMBOLS_URL,
  },
  [BITGET_PROVIDER]: {
    siteUrl: "https://www.bitget.com",
    symbolsUrl: "https://api.bitget.com/api/v2/spot/public/symbols",
    docsUrl:
      "https://www.bitget.com/legacy-docs/classic/spot/websocket/public/Tickers-Channel",
  },
  [OKX_PROVIDER]: {
    siteUrl: OKX_SITE_URL,
    docsUrl: OKX_DOCS_URL,
    symbolsUrl: OKX_SYMBOLS_URL,
  },
  [BYBIT_PROVIDER]: {
    siteUrl: BYBIT_SITE_URL,
    docsUrl: BYBIT_DOCS_URL,
    symbolsUrl: BYBIT_SYMBOLS_URL,
  },
  [OANDA_PROVIDER]: {
    siteUrl: OANDA_SITE_URL,
    docsUrl: OANDA_DOCS_URL,
    symbolsUrl: OANDA_SYMBOLS_URL,
  },
  [FINNHUB_PROVIDER]: {
    siteUrl: FINNHUB_SITE_URL,
    docsUrl: FINNHUB_DOCS_URL,
    symbolsUrl: FINNHUB_SYMBOLS_URL,
  },
  [OPENALGO_PROVIDER]: {
    docsUrl: OPENALGO_DOCS_URL,
    symbolsUrl: OPENALGO_SYMBOLS_URL,
  },
};

function providerHasSettings(type: string): boolean {
  return PROVIDERS_WITH_SETTINGS.has(type);
}

function providerUsesCustomInstrumentDialog(type: string): boolean {
  return PROVIDERS_WITH_CUSTOM_INSTRUMENT_DIALOG.has(type);
}

function ibMarketDataTypeString(
  settings: Record<string, unknown> | undefined,
): string {
  const value = settings?.marketDataType;
  if (typeof value === "number") {
    if (value === 1) return "live";
    if (value === 2) return "frozen";
    if (value === 3) return "delayed";
    if (value === 4) return "delayed-frozen";
  }
  return settingString(settings, "marketDataType", "live");
}

function initialSettingsDraft(
  type: string,
  instance?: MarketDataInstance,
): ProviderSettingsDraft {
  const settings = instance?.settings;
  if (type === IB_PROVIDER) {
    return {
      host: settingString(settings, "host", "127.0.0.1"),
      port: settingString(settings, "port", "7496"),
      clientId: settingString(settings, "clientId"),
      marketDataType: ibMarketDataTypeString(settings),
    };
  }
  if (type === ALPACA_PROVIDER) {
    return { apiKey: "", apiSecret: "" };
  }
  if (type === BYBIT_PROVIDER) {
    return { category: settingString(settings, "category", "spot") };
  }
  if (type === OANDA_PROVIDER) {
    return {
      token: "",
      accountID: settingString(settings, "accountID"),
      environment: settingString(settings, "environment", "practice"),
    };
  }
  if (type === FINNHUB_PROVIDER) {
    return { token: "" };
  }
  if (type === OPENALGO_PROVIDER) {
    return {
      url: settingString(settings, "url").trim(),
      wsUrl: settingString(settings, "wsUrl").trim(),
      apiKey: "",
    };
  }
  return {};
}

function hasSecret(
  instance: MarketDataInstance | undefined,
  key: string,
): boolean {
  return instance?.secrets?.[key] === true;
}

function providerSettingsReady(
  type: string,
  draft: ProviderSettingsDraft,
  instance?: MarketDataInstance,
): boolean {
  if (type === IB_PROVIDER) {
    return (
      draft.host !== "" &&
      isPort(draft.port) &&
      isOptionalJSONInt64(draft.clientId)
    );
  }
  if (type === ALPACA_PROVIDER) {
    return (
      (draft.apiKey !== "" || hasSecret(instance, "apiKey")) &&
      (draft.apiSecret !== "" || hasSecret(instance, "apiSecret"))
    );
  }
  if (type === OANDA_PROVIDER) {
    return (
      (draft.token !== "" || hasSecret(instance, "token")) &&
      draft.accountID !== ""
    );
  }
  if (type === FINNHUB_PROVIDER) {
    return draft.token !== "" || hasSecret(instance, "token");
  }
  if (type === OPENALGO_PROVIDER) {
    return (
      Boolean(draft.url) &&
      Boolean(draft.wsUrl) &&
      (Boolean(draft.apiKey) ||
        (hasSecret(instance, "apiKey") &&
          typeof instance?.settings?.url === "string" &&
          typeof instance.settings.wsUrl === "string" &&
          draft.url === instance.settings.url.trim() &&
          draft.wsUrl === instance.settings.wsUrl.trim()))
    );
  }
  return true;
}

// Reads the persisted per-instrument contracts map from instance settings.
// The map round-trips as a raw nested object through the client normalizer.
function readIBContractsFromInstance(
  instance?: MarketDataInstance,
): Record<string, IBContract> {
  const raw = instance?.settings?.contracts;
  if (raw && typeof raw === "object" && !Array.isArray(raw)) {
    return { ...(raw as Record<string, IBContract>) };
  }
  return {};
}

function buildProviderCredentials(
  type: string,
  draft: ProviderSettingsDraft,
  extra?: { contracts?: Record<string, IBContract> },
): string {
  const body: Record<string, unknown> = {};
  if (type === IB_PROVIDER) {
    putIfFilled(body, "host", draft.host);
    putNumberIfFilled(body, "port", draft.port);
    putNumberIfFilled(body, "clientId", draft.clientId);
    putIfFilled(body, "marketDataType", draft.marketDataType);
    if (extra?.contracts) {
      body.contracts = extra.contracts;
    }
  } else if (type === ALPACA_PROVIDER) {
    putIfFilled(body, "apiKey", draft.apiKey);
    putIfFilled(body, "apiSecret", draft.apiSecret);
  } else if (type === BYBIT_PROVIDER) {
    putIfFilled(body, "category", draft.category);
  } else if (type === OANDA_PROVIDER) {
    putIfFilled(body, "token", draft.token);
    putIfFilled(body, "accountID", draft.accountID);
    putIfFilled(body, "environment", draft.environment);
  } else if (type === FINNHUB_PROVIDER) {
    putIfFilled(body, "token", draft.token);
  } else if (type === OPENALGO_PROVIDER) {
    putIfFilled(body, "url", draft.url);
    putIfFilled(body, "wsUrl", draft.wsUrl);
    putIfFilled(body, "apiKey", draft.apiKey);
  }
  if (Object.keys(body).length === 0) {
    return "";
  }
  return JSON.stringify(body);
}

function providerDocsUrl(type: string): string {
  return PROVIDER_LINKS[type]?.docsUrl ?? "";
}

function providerSymbolsUrl(type: string): string {
  return PROVIDER_LINKS[type]?.symbolsUrl ?? "";
}

function providerSiteUrl(type: string): string {
  return PROVIDER_LINKS[type]?.siteUrl ?? "";
}

function sortProviders(providers: MarketDataProvider[]): MarketDataProvider[] {
  return [...providers].sort((a, b) => {
    const ai = PROVIDER_ORDER.indexOf(a.type);
    const bi = PROVIDER_ORDER.indexOf(b.type);
    const aOrder = ai === -1 ? PROVIDER_ORDER.length : ai;
    const bOrder = bi === -1 ? PROVIDER_ORDER.length : bi;
    return aOrder - bOrder || a.title.localeCompare(b.title);
  });
}

function providerTitle(instance: MarketDataInstance): string {
  return instance.label || instance.id;
}

function instrumentPairKey(baseAsset: string, quoteAsset: string): string {
  const base = baseAsset.toUpperCase();
  const quote = quoteAsset.toUpperCase();
  return base && quote ? `${base}/${quote}` : "";
}

function buildPairUsageMap(instances: MarketDataInstance[]): PairUsageMap {
  const map: PairUsageMap = {};
  for (const instance of instances) {
    for (const instrument of instance.instruments) {
      const key = instrumentPairKey(
        instrument.baseAsset,
        instrument.quoteAsset,
      );
      if (!key) {
        continue;
      }
      map[key] ??= [];
      map[key].push({
        instanceExternalId: instance.id,
        instanceLabel: providerTitle(instance),
        providerType: instance.provider,
        externalSymbol: instrument.externalSymbol,
      });
    }
  }
  return map;
}

function pairUsages(
  map: PairUsageMap,
  baseAsset: string,
  quoteAsset: string,
  exclude?: { instanceExternalId: string; externalSymbol: string },
): PairUsage[] {
  const usages = map[instrumentPairKey(baseAsset, quoteAsset)] ?? [];
  if (!exclude) {
    return usages;
  }
  return usages.filter(
    (usage) =>
      usage.instanceExternalId !== exclude.instanceExternalId ||
      usage.externalSymbol !== exclude.externalSymbol,
  );
}

function bestPriceLabel(
  quote: MarketDataInstance["instruments"][number]["quote"],
): string {
  if (!quote) return "";
  return quote.mark || quote.bid || quote.ask;
}

function syntheticPriceLabel(
  quote: MarketDataInstance["instruments"][number]["quote"],
  inverseQuote: MarketDataInstance["instruments"][number]["inverseQuote"],
  decimals: ShownDecimals,
): string {
  if (!quote || !inverseQuote) return "";
  const pairs = [
    [quote.mark, inverseQuote.mark],
    [quote.bid, inverseQuote.ask],
    [quote.ask, inverseQuote.bid],
  ];
  for (const [received, inverse] of pairs) {
    if (received && inverse) {
      return `${shownDigits(received, decimals)} -> ${shownDigits(inverse, decimals)}`;
    }
  }
  return "";
}

function displayedPriceLabel(
  instrument: MarketDataInstance["instruments"][number],
  decimals: ShownDecimals,
): string {
  const received = shownDigits(bestPriceLabel(instrument.quote), decimals);
  if (!received || !instrument.syntheticInverse) return received;
  return (
    syntheticPriceLabel(instrument.quote, instrument.inverseQuote, decimals) ||
    received
  );
}

// Derivative detail line for a resolved FUT/OPT contract: "<expiry> <strike><right>".
// Empty for non-derivatives or when no derivative field resolved.
function ibDerivativeSuffix(match: MarketDataSymbolMatch): string {
  if (match.secType !== "FUT" && match.secType !== "OPT") {
    return "";
  }
  const parts: string[] = [];
  if (match.lastTradeDateOrContractMonth) {
    parts.push(match.lastTradeDateOrContractMonth);
  }
  if (hasNonZeroDecimal(match.strike)) {
    parts.push(`${match.strike}${match.right ?? ""}`);
  } else if (match.right) {
    parts.push(match.right);
  }
  return parts.join(" ");
}

// resolvedInstrumentPair is the shared venue pair. An IB-style contract
// currency names the quote ahead of it, and a separated search query stands in
// for a quote neither states.
function resolvedInstrumentPair(
  match: MarketDataSymbolMatch,
  query: string,
): SymbolPair {
  const pair = venueSymbolPair(match);
  return {
    base: pair.base,
    quote: match.currency || pair.quote || splitSymbolPair(query)?.quote || "",
  };
}

function resolvedVenueLabel(match: MarketDataSymbolMatch): string {
  if (
    match.exchange &&
    match.primaryExchange &&
    match.exchange !== match.primaryExchange
  ) {
    return `${match.exchange}/${match.primaryExchange}`;
  }
  return match.exchange || match.primaryExchange || "";
}

function resolvedSymbolMetadata(match: MarketDataSymbolMatch): string {
  const parts = [
    match.secType,
    resolvedVenueLabel(match),
    match.currency,
    ibDerivativeSuffix(match),
  ].filter((part): part is string => Boolean(part));
  return parts.join(" · ");
}

function ibContractVenueLabel(contract: IBContract): string {
  if (
    contract.exchange &&
    contract.primaryExchange &&
    contract.exchange !== contract.primaryExchange
  ) {
    return `${contract.exchange}/${contract.primaryExchange}`;
  }
  return contract.exchange || contract.primaryExchange || "";
}

function ibContractDerivativeSuffix(contract: IBContract): string {
  if (contract.secType !== "FUT" && contract.secType !== "OPT") {
    return "";
  }
  const parts: string[] = [];
  if (contract.lastTradeDateOrContractMonth) {
    parts.push(contract.lastTradeDateOrContractMonth);
  }
  if (hasNonZeroDecimal(contract.strike)) {
    parts.push(`${contract.strike}${contract.right ?? ""}`);
  } else if (contract.right) {
    parts.push(contract.right);
  }
  return parts.join(" ");
}

function ibContractMetadata(contract: IBContract): string {
  const parts = [
    contract.secType,
    ibContractVenueLabel(contract),
    contract.currency,
    ibContractDerivativeSuffix(contract),
    contract.conId ? `conId ${contract.conId}` : "",
    contract.localSymbol ? `local ${contract.localSymbol}` : "",
    contract.tradingClass ? `class ${contract.tradingClass}` : "",
  ].filter(Boolean);
  return parts.join(" · ");
}

// finnhubSymbolVenue surfaces the price source encoded in an exchange-qualified
// Finnhub symbol ("BINANCE:ETHUSDT" -> "BINANCE"). Bare equity tickers carry no
// venue prefix and report nothing.
function finnhubSymbolVenue(symbol: string): string {
  const colon = symbol.indexOf(":");
  return colon > 0 ? symbol.slice(0, colon).trim() : "";
}

function instrumentMetadata(
  instance: MarketDataInstance,
  externalSymbol: string,
): string {
  if (instance.provider === IB_PROVIDER) {
    const contract =
      readIBContractsFromInstance(instance)[externalSymbol] ?? {};
    return ibContractMetadata(contract);
  }
  if (instance.provider === FINNHUB_PROVIDER) {
    return finnhubSymbolVenue(externalSymbol);
  }
  return "";
}

// instrumentDisplaySymbol is the bold ticker shown for an instrument. For an
// exchange-qualified Finnhub symbol it drops the venue prefix
// ("BINANCE:ETHUSDT" -> "ETHUSDT") so the pair reads cleanly; the venue moves to
// the grey metadata line. Other providers show the external symbol verbatim.
function instrumentDisplaySymbol(
  instance: MarketDataInstance,
  externalSymbol: string,
): string {
  if (instance.provider === FINNHUB_PROVIDER) {
    return symbolPairSource(externalSymbol);
  }
  return externalSymbol;
}

function resolvedSymbolSearchText(match: MarketDataSymbolMatch): string {
  return [
    match.symbol,
    match.name,
    match.secType,
    match.exchange,
    match.primaryExchange,
    match.currency,
    ibDerivativeSuffix(match),
  ]
    .filter((part): part is string => Boolean(part))
    .join(" ")
    .toLowerCase();
}

// Builds the patch for a secType switch: the new secType and its matching
// exchange/contract defaults, with the previous secType's conditional keys
// cleared (set to undefined) so they never leak across types. Callers merge
// this patch into the current contract.
// eslint-disable-next-line react-refresh/only-export-components
export function ibSecTypePatch(
  secType: string,
  currentCurrency?: string,
): Partial<IBContract> {
  return {
    secType,
    exchange: undefined,
    primaryExchange: undefined,
    lastTradeDateOrContractMonth: undefined,
    strike: undefined,
    right: undefined,
    ...(IB_SEC_TYPE_DEFAULTS[secType] ?? {}),
    currency: currentCurrency,
  };
}

// The set of conditional fields each secType reveals.
// eslint-disable-next-line react-refresh/only-export-components
export function ibSecTypeFields(secType: string | undefined): {
  primaryExchange: boolean;
  exchange: boolean;
  lastTradeDate: boolean;
  strike: boolean;
  right: boolean;
} {
  return {
    primaryExchange: secType === "STK",
    exchange:
      secType === "STK" ||
      secType === "CASH" ||
      secType === "CRYPTO" ||
      secType === "IND" ||
      secType === "FUT" ||
      secType === "OPT",
    lastTradeDate: secType === "FUT" || secType === "OPT",
    strike: secType === "OPT",
    right: secType === "OPT",
  };
}

// Shared IB contract editor: a secType selector plus the conditional fields
// that secType reveals. `idPrefix` keeps input ids unique when several editors
// render on the same page (per-instance instrument editor + settings dialog).
function IBContractFields({
  contract,
  busy,
  idPrefix,
  onChange,
}: {
  contract: IBContract;
  busy: boolean;
  idPrefix: string;
  onChange: (patch: Partial<IBContract>) => void;
}) {
  const { t } = useTranslation("marketData");
  const fields = ibSecTypeFields(contract.secType);
  const currencyMissing = !contract.currency;
  const currencyErrorID = `${idPrefix}-currency-error`;
  return (
    <div className="grid gap-3 md:grid-cols-2">
      <div className="flex flex-col gap-y-2">
        <Label>{t("settings.secType")}</Label>
        <Select
          value={contract.secType ?? "STK"}
          onValueChange={(value) =>
            onChange(ibSecTypePatch(value, contract.currency))
          }
          disabled={busy}
        >
          <SelectTrigger aria-label={t("settings.secType")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {IB_SEC_TYPES.map((secType) => (
              <SelectItem key={secType} value={secType}>
                {t(`settings.secTypes.${secType}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <div className="flex flex-col gap-y-2">
        <Label htmlFor={`${idPrefix}-currency`}>{t("settings.currency")}</Label>
        <Input
          trim={true}
          id={`${idPrefix}-currency`}
          value={contract.currency ?? ""}
          required
          aria-describedby={currencyMissing ? currencyErrorID : undefined}
          aria-invalid={currencyMissing}
          onValueChange={(next) => onChange({ currency: next })}
          disabled={busy}
        />
        {currencyMissing && (
          <p id={currencyErrorID} className="text-xs text-[var(--danger)]">
            {t("instrumentDialog.currencyRequired")}
          </p>
        )}
      </div>
      {fields.exchange && (
        <div className="flex flex-col gap-y-2">
          <Label htmlFor={`${idPrefix}-exchange`}>
            {t("settings.exchange")}
          </Label>
          <Input
            trim={true}
            id={`${idPrefix}-exchange`}
            value={contract.exchange ?? ""}
            onValueChange={(next) => onChange({ exchange: next })}
            disabled={busy}
          />
        </div>
      )}
      {fields.primaryExchange && (
        <div className="flex flex-col gap-y-2">
          <Label htmlFor={`${idPrefix}-primary-exchange`}>
            {t("settings.primaryExchange")}
          </Label>
          <Input
            trim={true}
            id={`${idPrefix}-primary-exchange`}
            value={contract.primaryExchange ?? ""}
            onValueChange={(next) => onChange({ primaryExchange: next })}
            disabled={busy}
          />
        </div>
      )}
      {fields.lastTradeDate && (
        <div className="flex flex-col gap-y-2">
          <Label htmlFor={`${idPrefix}-last-trade-date`}>
            {t("settings.lastTradeDate")}
          </Label>
          <Input
            trim={true}
            id={`${idPrefix}-last-trade-date`}
            value={contract.lastTradeDateOrContractMonth ?? ""}
            onValueChange={(next) =>
              onChange({ lastTradeDateOrContractMonth: next })
            }
            disabled={busy}
          />
        </div>
      )}
      {fields.strike && (
        <div className="flex flex-col gap-y-2">
          <Label htmlFor={`${idPrefix}-strike`}>{t("settings.strike")}</Label>
          <NumberStepper
            id={`${idPrefix}-strike`}
            value={contract.strike ?? ""}
            valueType="price"
            onChange={(value) => {
              onChange({ strike: value === "" ? undefined : value });
            }}
            onClear={() => onChange({ strike: undefined })}
            disabled={busy}
          />
        </div>
      )}
      {fields.right && (
        <div className="flex flex-col gap-y-2">
          <Label>{t("settings.right")}</Label>
          <Select
            value={contract.right ?? ""}
            onValueChange={(value) => onChange({ right: value })}
            disabled={busy}
          >
            <SelectTrigger aria-label={t("settings.right")}>
              <SelectValue placeholder={t("settings.right")} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="C">{t("settings.rights.C")}</SelectItem>
              <SelectItem value="P">{t("settings.rights.P")}</SelectItem>
            </SelectContent>
          </Select>
        </div>
      )}
    </div>
  );
}

function IBContractIdentityFields({
  contract,
  busy,
  idPrefix,
  onChange,
}: {
  contract: IBContract;
  busy: boolean;
  idPrefix: string;
  onChange: (patch: Partial<IBContract>) => void;
}) {
  const { t } = useTranslation("marketData");
  return (
    <div className="grid gap-3 md:grid-cols-3">
      <div className="flex flex-col gap-y-2">
        <Label htmlFor={`${idPrefix}-symbol`}>
          {t("settings.contractSymbol")}
        </Label>
        <Input
          trim={true}
          id={`${idPrefix}-symbol`}
          value={contract.symbol ?? ""}
          onValueChange={(next) => onChange({ symbol: next })}
          disabled={busy}
        />
      </div>
      <div className="flex flex-col gap-y-2">
        <Label htmlFor={`${idPrefix}-con-id`}>{t("settings.conId")}</Label>
        <NumberStepper
          id={`${idPrefix}-con-id`}
          integerOnly
          value={contract.conId ?? ""}
          onChange={(value) =>
            onChange({ conId: value === "" ? undefined : value })
          }
          disabled={busy}
        />
      </div>
      <div className="flex flex-col gap-y-2">
        <Label htmlFor={`${idPrefix}-local-symbol`}>
          {t("settings.localSymbol")}
        </Label>
        <Input
          trim={true}
          id={`${idPrefix}-local-symbol`}
          value={contract.localSymbol ?? ""}
          onValueChange={(next) => onChange({ localSymbol: next })}
          disabled={busy}
        />
      </div>
      <div className="flex flex-col gap-y-2">
        <Label htmlFor={`${idPrefix}-trading-class`}>
          {t("settings.tradingClass")}
        </Label>
        <Input
          trim={true}
          id={`${idPrefix}-trading-class`}
          value={contract.tradingClass ?? ""}
          onValueChange={(next) => onChange({ tradingClass: next })}
          disabled={busy}
        />
      </div>
      <div className="flex flex-col gap-y-2">
        <Label htmlFor={`${idPrefix}-multiplier`}>
          {t("settings.multiplier")}
        </Label>
        <Input
          trim={true}
          id={`${idPrefix}-multiplier`}
          value={contract.multiplier ?? ""}
          onValueChange={(next) => onChange({ multiplier: next })}
          disabled={busy}
        />
      </div>
      <label className="flex items-center gap-2 pt-7 text-sm text-text">
        <input
          type="checkbox"
          checked={contract.includeExpired ?? false}
          onChange={(e) => onChange({ includeExpired: e.target.checked })}
          disabled={busy}
          className="h-4 w-4 accent-[var(--accent)]"
        />
        {t("settings.includeExpired")}
      </label>
    </div>
  );
}

function IBContractEditor({
  contract,
  busy,
  idPrefix,
  onChange,
}: {
  contract: IBContract;
  busy: boolean;
  idPrefix: string;
  onChange: (patch: Partial<IBContract>) => void;
}) {
  return (
    <div className="flex flex-col gap-y-3">
      <IBContractFields
        contract={contract}
        busy={busy}
        idPrefix={idPrefix}
        onChange={onChange}
      />
      <IBContractIdentityFields
        contract={contract}
        busy={busy}
        idPrefix={`${idPrefix}-identity`}
        onChange={onChange}
      />
    </div>
  );
}

function ProviderSettingsFields({
  providerType,
  draft,
  instance,
  credentialStorage,
  busy,
  onChange,
}: {
  providerType: string;
  draft: ProviderSettingsDraft;
  instance?: MarketDataInstance;
  credentialStorage: LoadState<CredentialStorage>;
  busy: boolean;
  onChange: (patch: ProviderSettingsDraft) => void;
}) {
  const { t } = useTranslation("marketData");
  const set = (key: string, value: string) => onChange({ [key]: value });
  const storedPlaceholder = (key: string) =>
    hasSecret(instance, key) ? t("venues:settings.keepStoredSecret") : "";
  if (providerType === IB_PROVIDER) {
    return (
      <div className="flex flex-col gap-y-4">
        <ConnectionSettingFields
          id="md-settings"
          fields={ibConnectionFields}
          draft={draft}
          busy={busy}
          onChange={onChange}
        >
          <div className="flex flex-col gap-y-2">
            <Label>{t("settings.marketDataType")}</Label>
            <Select
              value={draft.marketDataType ?? "live"}
              onValueChange={(value) => set("marketDataType", value)}
              disabled={busy}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="live">
                  {t("settings.marketData.live")}
                </SelectItem>
                <SelectItem value="frozen">
                  {t("settings.marketData.frozen")}
                </SelectItem>
                <SelectItem value="delayed">
                  {t("settings.marketData.delayed")}
                </SelectItem>
                <SelectItem value="delayed-frozen">
                  {t("settings.marketData.delayedFrozen")}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        </ConnectionSettingFields>
      </div>
    );
  }
  if (providerType === ALPACA_PROVIDER) {
    return (
      <div className="flex flex-col gap-y-3">
        <UnsealedKeysWarning storage={credentialStorage} />
        <Button asChild variant="outline" size="sm" className="w-fit">
          <a
            href={ALPACA_DASHBOARD_URL}
            target="_blank"
            rel="noopener noreferrer"
          >
            <ExternalLink className="h-3 w-3" />
            {t("settings.getApiKeys")}
          </a>
        </Button>
        <div className="grid gap-3 md:grid-cols-2">
          <SecretInput
            trim={true}
            id="md-settings-api-key"
            label={t("venues:settings.apiKey")}
            value={draft.apiKey ?? ""}
            placeholder={storedPlaceholder("apiKey")}
            disabled={busy}
            onChange={(value) => set("apiKey", value)}
          />
          <SecretInput
            trim={true}
            id="md-settings-api-secret"
            label={t("venues:settings.apiSecret")}
            value={draft.apiSecret ?? ""}
            placeholder={storedPlaceholder("apiSecret")}
            disabled={busy}
            onChange={(value) => set("apiSecret", value)}
          />
        </div>
      </div>
    );
  }
  if (providerType === BYBIT_PROVIDER) {
    return (
      <div className="flex flex-col gap-y-2">
        <Label>{t("settings.category")}</Label>
        <Select
          value={draft.category ?? "spot"}
          onValueChange={(value) => set("category", value)}
          disabled={busy}
        >
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="spot">
              {t("settings.categories.spot")}
            </SelectItem>
            <SelectItem value="linear">
              {t("settings.categories.linear")}
            </SelectItem>
            <SelectItem value="inverse">
              {t("settings.categories.inverse")}
            </SelectItem>
            <SelectItem value="option">
              {t("settings.categories.option")}
            </SelectItem>
          </SelectContent>
        </Select>
      </div>
    );
  }
  if (providerType === OANDA_PROVIDER) {
    return (
      <div className="flex flex-col gap-y-3">
        <UnsealedKeysWarning storage={credentialStorage} />
        <Button asChild variant="outline" size="sm" className="w-fit">
          <a href={OANDA_TOKEN_URL} target="_blank" rel="noopener noreferrer">
            <ExternalLink className="h-3 w-3" />
            {t("settings.getApiToken")}
          </a>
        </Button>
        <div className="grid gap-3 md:grid-cols-2">
          <SecretInput
            trim={true}
            id="md-settings-token"
            label={t("settings.token")}
            value={draft.token ?? ""}
            placeholder={storedPlaceholder("token")}
            disabled={busy}
            onChange={(value) => set("token", value)}
          />
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="md-settings-account-id">
              {t("settings.accountID")}
            </Label>
            <Input
              trim={true}
              id="md-settings-account-id"
              value={draft.accountID ?? ""}
              onValueChange={(next) => set("accountID", next)}
              disabled={busy}
            />
          </div>
          <div className="flex flex-col gap-y-2">
            <Label>{t("settings.environment")}</Label>
            <Select
              value={draft.environment ?? "practice"}
              onValueChange={(value) => set("environment", value)}
              disabled={busy}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="practice">
                  {t("settings.environments.practice")}
                </SelectItem>
                <SelectItem value="live">
                  {t("settings.environments.live")}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>
      </div>
    );
  }
  if (providerType === OPENALGO_PROVIDER) {
    return (
      <div className="flex flex-col gap-y-3">
        <UnsealedKeysWarning storage={credentialStorage} />
        <div className="grid gap-3 md:grid-cols-2">
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="md-settings-openalgo-url">
              {t("trading:settings.openalgo.url")}
            </Label>
            <Input
              trim={true}
              id="md-settings-openalgo-url"
              value={draft.url}
              onValueChange={(next) => set("url", next)}
              disabled={busy}
            />
          </div>
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="md-settings-openalgo-ws-url">
              {t("trading:settings.openalgo.wsUrl")}
            </Label>
            <Input
              trim={true}
              id="md-settings-openalgo-ws-url"
              value={draft.wsUrl}
              onValueChange={(next) => set("wsUrl", next)}
              disabled={busy}
            />
          </div>
          <SecretInput
            trim={true}
            id="md-settings-openalgo-api-key"
            label={t("venues:settings.apiKey")}
            value={draft.apiKey}
            placeholder={storedPlaceholder("apiKey")}
            disabled={busy}
            onChange={(value) => set("apiKey", value)}
          />
        </div>
      </div>
    );
  }
  if (providerType === FINNHUB_PROVIDER) {
    return (
      <div className="flex flex-col gap-y-3">
        <UnsealedKeysWarning storage={credentialStorage} />
        <Button asChild variant="outline" size="sm" className="w-fit">
          <a
            href={FINNHUB_DASHBOARD_URL}
            target="_blank"
            rel="noopener noreferrer"
          >
            <ExternalLink className="h-3 w-3" />
            {t("settings.getApiToken")}
          </a>
        </Button>
        <SecretInput
          trim={true}
          id="md-settings-finnhub-token"
          label={t("settings.token")}
          value={draft.token ?? ""}
          placeholder={storedPlaceholder("token")}
          disabled={busy}
          onChange={(value) => set("token", value)}
        />
      </div>
    );
  }
  return null;
}

function StateToggleField({
  id,
  enabled,
  busy,
  onToggle,
}: {
  id: string;
  enabled: boolean;
  busy: boolean;
  onToggle: () => void;
}) {
  const { t } = useTranslation("marketData");
  return (
    <div className="flex flex-col gap-y-2">
      <Label htmlFor={id}>{t("venues:table.state")}</Label>
      <Button
        id={id}
        type="button"
        variant={enabled ? "default" : "outline"}
        className="h-[var(--dens-field-h)] w-full justify-center px-[var(--dens-field-px)] text-[length:var(--dens-field-fz)]"
        onClick={onToggle}
        disabled={busy}
      >
        {enabled ? t("venues:state.enabled") : t("venues:state.disabled")}
      </Button>
    </div>
  );
}

export function CreateInstanceDialog({
  provider,
  existingLabels,
  credentialStorage,
  busy,
  onOpenChange,
  onCreate,
}: {
  provider: MarketDataProvider | null;
  existingLabels: string[];
  credentialStorage: LoadState<CredentialStorage>;
  busy: boolean;
  onOpenChange: (open: boolean) => void;
  onCreate: (form: InstanceForm) => Promise<boolean>;
}) {
  const { t } = useTranslation("marketData");
  const providerLabel = provider
    ? t(`providers.${provider.type}.title`, { defaultValue: provider.title })
    : "";
  const [draft, setDraft] = useState({
    label: providerLabel,
    enabled: true,
  });
  const [settingsDraft, setSettingsDraft] = useState<ProviderSettingsDraft>(
    provider ? initialSettingsDraft(provider.type) : {},
  );
  const normalizedLabel = draft.label;
  const labelTaken =
    normalizedLabel !== "" &&
    existingLabels.some(
      (label) => label.trim().toLowerCase() === normalizedLabel.toLowerCase(),
    );

  const open = provider !== null;
  const close = () => {
    onOpenChange(false);
  };
  const submit = async () => {
    if (!provider) {
      return;
    }
    if (
      normalizedLabel === "" ||
      labelTaken ||
      !providerSettingsReady(provider.type, settingsDraft)
    ) {
      return;
    }
    const ok = await onCreate({
      provider: provider.type,
      label: normalizedLabel,
      credentials: buildProviderCredentials(provider.type, settingsDraft),
      enabled: draft.enabled,
    });
    if (ok) {
      close();
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (next) {
          onOpenChange(true);
        } else {
          close();
        }
      }}
    >
      <DialogContent
        className={
          provider?.type === IB_PROVIDER
            ? MARKET_DATA_DIALOG_CONTENT_CLASS
            : undefined
        }
      >
        <DialogHeader>
          <DialogTitle>
            {provider
              ? t("create.title", {
                  provider: t(`providers.${provider.type}.title`, {
                    defaultValue: provider.title,
                  }),
                })
              : t("actions.addInstance")}
          </DialogTitle>
          <DialogDescription>
            {provider
              ? t(`providers.${provider.type}.createHint`, {
                  defaultValue: t("create.defaultHint"),
                })
              : t("create.defaultHint")}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-y-4">
          <div className="flex flex-col gap-y-2">
            <Label htmlFor="md-create-label">
              {t("venues:settings.label")}
            </Label>
            <Input
              trim={true}
              id="md-create-label"
              value={draft.label}
              autoFocus
              onValueChange={(next) =>
                setDraft((prev) => ({ ...prev, label: next }))
              }
              disabled={busy}
            />
            {labelTaken && (
              <p className="text-xs text-[var(--danger)]">
                {t("create.duplicateLabel")}
              </p>
            )}
          </div>
          <StateToggleField
            id="md-create-enabled"
            enabled={draft.enabled}
            busy={busy}
            onToggle={() =>
              setDraft((prev) => ({ ...prev, enabled: !prev.enabled }))
            }
          />
          {provider && providerHasSettings(provider.type) && (
            <div className="flex flex-col gap-y-3">
              <p className="text-xs font-medium uppercase tracking-wide text-muted">
                {t("settings.title")}
              </p>
              <ProviderSettingsFields
                providerType={provider.type}
                draft={settingsDraft}
                credentialStorage={credentialStorage}
                busy={busy}
                onChange={(patch) =>
                  setSettingsDraft((prev) => ({ ...prev, ...patch }))
                }
              />
            </div>
          )}
        </div>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={close}
            disabled={busy}
          >
            {t("common:actions.cancel")}
          </Button>
          <Button
            type="button"
            onClick={() => {
              void submit();
            }}
            disabled={
              busy ||
              normalizedLabel === "" ||
              labelTaken ||
              (provider
                ? !providerSettingsReady(provider.type, settingsDraft)
                : false)
            }
          >
            <Plus />
            {t("common:actions.create")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function resolvedMatchKey(match: MarketDataSymbolMatch): string {
  return [
    match.symbol,
    match.secType,
    match.exchange ?? "",
    match.primaryExchange ?? "",
    match.currency ?? "",
    match.conId ?? "",
    match.lastTradeDateOrContractMonth ?? "",
    match.strike ?? "",
    match.right ?? "",
    match.localSymbol ?? "",
    match.tradingClass ?? "",
  ].join("|");
}

// Verification verdict or a transport-failure sentinel for an inline outcome.
type VerifyOutcome = MarketDataSymbolVerification | FailedVerificationOutcome;

function PairUsageWarning({ usages }: { usages: PairUsage[] }) {
  const { t } = useTranslation("marketData");
  if (usages.length === 0) {
    return null;
  }
  const feeds = usages
    .map(
      (usage) =>
        `${usage.instanceLabel} (${codeLabel(`marketData:providers.${usage.providerType}.title`, usage.providerType)}: ${usage.externalSymbol})`,
    )
    .join(", ");
  const title = t("instrument.pairAlreadyUsed", { feeds });
  return (
    <span title={title} aria-label={title} className="inline-flex">
      <TriangleAlert className="h-4 w-4 shrink-0 text-[var(--warn)]" />
    </span>
  );
}

export function InstanceSettingsDialog({
  instance,
  busy,
  existingLabels,
  credentialStorage,
  onOpenChange,
  onSave,
}: {
  instance: MarketDataInstance | null;
  busy: boolean;
  existingLabels: string[];
  credentialStorage: LoadState<CredentialStorage>;
  onOpenChange: (open: boolean) => void;
  onSave: (
    instance: MarketDataInstance,
    form: SettingsForm,
  ) => Promise<boolean>;
}) {
  const { t } = useTranslation("marketData");
  const [draft, setDraft] = useState({
    label: instance?.label ?? "",
  });
  const [settingsDraft, setSettingsDraft] = useState<ProviderSettingsDraft>(
    instance ? initialSettingsDraft(instance.provider, instance) : {},
  );
  const normalizedLabel = draft.label;
  const labelTaken =
    normalizedLabel !== "" &&
    existingLabels.some(
      (label) =>
        label.trim().toLowerCase() === normalizedLabel.toLowerCase() &&
        label.trim().toLowerCase() !== instance?.label.trim().toLowerCase(),
    );

  const close = () => onOpenChange(false);
  const submit = async () => {
    if (
      !instance ||
      normalizedLabel === "" ||
      labelTaken ||
      !providerSettingsReady(instance.provider, settingsDraft, instance)
    ) {
      return;
    }
    const ok = await onSave(instance, {
      label: normalizedLabel,
      credentials: buildProviderCredentials(instance.provider, settingsDraft),
    });
    if (ok) {
      close();
    }
  };

  return (
    <Dialog
      open={instance !== null}
      onOpenChange={(next) => {
        if (!next) {
          close();
        }
      }}
    >
      <DialogContent
        className={
          instance?.provider === IB_PROVIDER
            ? MARKET_DATA_DIALOG_CONTENT_CLASS
            : undefined
        }
      >
        <DialogHeader>
          <DialogTitle>{t("settings.editTitle")}</DialogTitle>
          <DialogDescription>
            {t("settings.editDescription")}
            {instance?.provider === OPENALGO_PROVIDER &&
              ` ${t("trading:settings.openalgo.addressKeyHint")}`}
          </DialogDescription>
        </DialogHeader>
        {instance && (
          <div className="flex flex-col gap-y-4">
            <div className="flex flex-col gap-y-2">
              <Label htmlFor="md-edit-label">
                {t("venues:settings.label")}
              </Label>
              <Input
                trim={true}
                id="md-edit-label"
                value={draft.label}
                autoFocus
                onValueChange={(next) =>
                  setDraft((prev) => ({ ...prev, label: next }))
                }
                disabled={busy}
              />
              {labelTaken && (
                <p className="text-xs text-[var(--danger)]">
                  {t("create.duplicateLabel")}
                </p>
              )}
            </div>
            {providerHasSettings(instance.provider) && (
              <div className="flex flex-col gap-y-3">
                <p className="text-xs font-medium uppercase tracking-wide text-muted">
                  {t("settings.title")}
                </p>
                <ProviderSettingsFields
                  providerType={instance.provider}
                  draft={settingsDraft}
                  instance={instance}
                  credentialStorage={credentialStorage}
                  busy={busy}
                  onChange={(patch) =>
                    setSettingsDraft((prev) => ({ ...prev, ...patch }))
                  }
                />
              </div>
            )}
          </div>
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={close}
            disabled={busy}
          >
            {t("common:actions.cancel")}
          </Button>
          <Button
            type="button"
            onClick={() => {
              void submit();
            }}
            disabled={
              busy ||
              !instance ||
              normalizedLabel === "" ||
              labelTaken ||
              !providerSettingsReady(instance.provider, settingsDraft, instance)
            }
          >
            {t("common:actions.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function InstanceCard({
  instance,
  expanded,
  onToggle,
  pairUsageMap,
  busy,
  onEditSettings,
  onVerifySymbol,
  onSearchSymbols,
  onToggleInstance,
  onDeleteInstance,
  onUpsertInstrument,
  onUpsertIBInstrument,
  onToggleInstrument,
  onDeleteInstrument,
  onDeleteIBInstrument,
  onRestart,
}: {
  instance: MarketDataInstance;
  expanded: boolean;
  onToggle: () => void;
  pairUsageMap: PairUsageMap;
  busy: boolean;
  onEditSettings: (instance: MarketDataInstance) => void;
  onVerifySymbol: (
    instance: MarketDataInstance,
    externalSymbol: string,
  ) => Promise<MarketDataSymbolVerification | null>;
  onSearchSymbols: (
    instance: MarketDataInstance,
    input: MarketDataSymbolSearchInput,
  ) => Promise<MarketDataSymbolMatch[] | null>;
  onToggleInstance: (instance: MarketDataInstance) => void;
  onDeleteInstance: (instance: MarketDataInstance) => void;
  onUpsertInstrument: (
    instance: MarketDataInstance,
    draft: InstrumentDraft,
    options?: { reload?: boolean },
  ) => Promise<boolean>;
  onUpsertIBInstrument: (
    instance: MarketDataInstance,
    draft: InstrumentDraft,
    contract: IBContract,
  ) => Promise<boolean>;
  onToggleInstrument: (
    instance: MarketDataInstance,
    externalSymbol: string,
    enabled: boolean,
  ) => void;
  onDeleteInstrument: (
    instance: MarketDataInstance,
    externalSymbol: string,
  ) => void;
  onDeleteIBInstrument: (
    instance: MarketDataInstance,
    externalSymbol: string,
  ) => void;
  onRestart: () => void;
}) {
  const { t } = useTranslation("marketData");
  const [draft, setDraft] = useState<InstrumentDraft>(emptyInstrument);
  const [draftVerify, setDraftVerify] = useState<VerifyOutcome | null>(null);
  const [draftVerifying, setDraftVerifying] = useState(false);
  const {
    outcomes: rowVerify,
    isVerifying,
    verifyRow,
  } = useRowVerification((symbol) => onVerifySymbol(instance, symbol));
  const [manualDrafts, setManualDrafts] = useState<Record<string, string>>({});
  // IB-only structured contract for the draft instrument plus the live-search
  // state. Both are presentation-only and reset after a successful add.
  const [contractDraft, setContractDraft] =
    useState<IBContract>(newEmptyIBContract);
  const {
    query: resolveQuery,
    results: resolveResults,
    filterQuery: resolveFilterQuery,
    searching: resolving,
    searched: resolved,
    onQueryChange: handleResolveQueryChange,
    onFilterChange: setResolveFilterQuery,
    onSearch: runResolve,
  } = useSymbolSearch((query) => onSearchSymbols(instance, { query }));
  const [instrumentDialogOpen, setInstrumentDialogOpen] = useState(false);
  const { decimals } = useDisplayPreferences();

  const can = useCan();
  // Some providers cannot verify symbols, so their verify controls are hidden.
  const canVerify =
    instance.verifiesSymbols && can("market-data.verify-symbol.post");

  // Only the manual (bring-your-own) provider exposes the operator-set mark; for
  // streaming providers the price comes from the source, so the input and column
  // are hidden.
  const isManual = instance.provider === MANUAL_PROVIDER;
  // IB instruments carry a structured contract editor alongside the plain
  // feed-scoped resolver.
  const isIB = instance.provider === IB_PROVIDER;
  const usesInstrumentDialog = providerUsesCustomInstrumentDialog(
    instance.provider,
  );
  const canUpsert = can("market-data.instruments.upsert.put");
  // An IB instrument is written, then its contract is written into the
  // instance settings: both routes are called on that path.
  const canWriteIBContract = !isIB || can("market-data.instances.settings.put");
  const canAddInstrument = canUpsert && canWriteIBContract;
  const canDeleteInstrument = can("market-data.instruments.delete");
  const canRemoveInstrument = canDeleteInstrument && canWriteIBContract;
  // A picked match only fills the add form, so searching needs the add form.
  const canSearch =
    instance.searchesSymbols &&
    canAddInstrument &&
    can("market-data.search-symbols.post");
  const siteUrl = providerSiteUrl(instance.provider);
  const docsUrl =
    instance.references?.docsUrl || providerDocsUrl(instance.provider);
  const symbolsUrl =
    instance.references?.symbolsUrl || providerSymbolsUrl(instance.provider);
  const draftPairUsages = pairUsages(
    pairUsageMap,
    draft.baseAsset,
    draft.quoteAsset,
  );
  const instrumentDraftValid = isInstrumentDraftValid(draft, isManual);
  const ibContractNumericValid = isIBContractNumericValid(contractDraft);
  const ibContractValid = ibContractNumericValid && !!contractDraft.currency;

  const resetDraft = () => {
    setDraft(emptyInstrument);
    setDraftVerify(null);
    setContractDraft(newEmptyIBContract());
    handleResolveQueryChange("");
  };

  const closeInstrumentDialog = () => {
    setInstrumentDialogOpen(false);
    resetDraft();
  };

  const submitInstrument = async () => {
    if (!instrumentDraftValid) {
      return;
    }
    if (await onUpsertInstrument(instance, draft)) {
      setDraft(emptyInstrument);
      setDraftVerify(null);
    }
  };

  // IB add: hand the draft and the structured contract to the page handler,
  // which persists the instrument first and then PUTs the full contracts map.
  const submitIBInstrument = async () => {
    if (!instrumentDraftValid || !ibContractValid) {
      return;
    }
    const symbol = contractDraft.symbol || draft.externalSymbol;
    const contract: IBContract = { ...contractDraft, symbol };
    if (await onUpsertIBInstrument(instance, draft, contract)) {
      resetDraft();
      setInstrumentDialogOpen(false);
    }
  };

  const pickResolvedMatch = (match: MarketDataSymbolMatch) => {
    const pair = resolvedInstrumentPair(match, resolveQuery);
    setDraft((d) => ({
      ...d,
      externalSymbol: match.symbol,
      baseAsset: pair.base,
      quoteAsset: pair.quote,
    }));
    setContractDraft({
      symbol: match.symbol,
      secType: match.secType || undefined,
      exchange: match.exchange || undefined,
      primaryExchange: match.primaryExchange || undefined,
      currency: match.currency || undefined,
      conId: match.conId,
      lastTradeDateOrContractMonth: match.lastTradeDateOrContractMonth,
      strike: match.strike,
      right: match.right || undefined,
      multiplier: match.multiplier || undefined,
      localSymbol: match.localSymbol || undefined,
      tradingClass: match.tradingClass || undefined,
    });
    setDraftVerify(null);
  };

  const verifyDraft = async () => {
    setDraftVerifying(true);
    setDraftVerify(null);
    try {
      // A null return means the call failed (the page handler already surfaced
      // the detail in the banner); keep an inline failed marker so the draft row
      // still reacts.
      const result = await onVerifySymbol(instance, draft.externalSymbol);
      setDraftVerify(result ?? { failed: true });
    } finally {
      setDraftVerifying(false);
    }
  };

  const manualPriceValue = (externalSymbol: string, fallback: string): string =>
    manualDrafts[externalSymbol] ?? fallback;

  const setManualPriceDraft = (externalSymbol: string, manualPrice: string) => {
    setManualDrafts((prev) => ({ ...prev, [externalSymbol]: manualPrice }));
  };

  const submitManualPrice = async (
    instrument: MarketDataInstance["instruments"][number],
  ) => {
    const manualPrice = manualPriceValue(
      instrument.externalSymbol,
      instrument.manualPrice,
    );
    if (!isOptionalDecimal(manualPrice)) {
      return;
    }
    const ok = await onUpsertInstrument(
      instance,
      {
        externalSymbol: instrument.externalSymbol,
        baseAsset: instrument.baseAsset,
        quoteAsset: instrument.quoteAsset,
        manualPrice,
        enabled: instrument.enabled,
      },
      { reload: false },
    );
    if (ok) {
      setManualDrafts((prev) => {
        const next = { ...prev };
        delete next[instrument.externalSymbol];
        return next;
      });
    }
  };

  return (
    <Card>
      <VenueCardHeader
        providerType={instance.provider}
        title={providerTitle(instance)}
        disclosure={{
          expanded,
          controls: `feed-${instance.id}-body`,
          onToggle,
        }}
        description={t(`providers.${instance.provider}.description`, {
          defaultValue: "",
        })}
        badges={
          <>
            <Badge variant="neutral">{instance.provider}</Badge>
            <Badge variant={instance.enabled ? "ok" : "neutral"}>
              {instance.enabled
                ? t("venues:state.enabled")
                : t("venues:state.disabled")}
            </Badge>
            {instance.state === "ok" && (
              <Badge variant="ok">{t("state.live")}</Badge>
            )}
            {instance.state === "pending" && (
              <Badge variant="warn">{t("state.notApplied")}</Badge>
            )}
            {instance.state === "error" && (
              <Badge variant="danger">{t("state.error")}</Badge>
            )}
          </>
        }
        error={
          instance.state === "error" && instance.error
            ? t("instanceError", { message: instance.error })
            : undefined
        }
        links={{ siteUrl, docsUrl, symbolsUrl }}
        actions={
          <>
            {can("market-data.instances.enabled.put") && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => onToggleInstance(instance)}
                disabled={busy}
              >
                {instance.enabled
                  ? t("venues:actions.disable")
                  : t("venues:actions.enable")}
              </Button>
            )}
            {providerHasSettings(instance.provider) &&
              can("market-data.instances.settings.put") && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={t("common:actions.editSettings")}
                  title={t("common:actions.editSettings")}
                  onClick={() => onEditSettings(instance)}
                  disabled={busy}
                >
                  <Settings />
                </Button>
              )}
            {can("market-data.instances.delete") && (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t("actions.deleteInstance")}
                onClick={() => onDeleteInstance(instance)}
                disabled={busy}
              >
                <Trash2 />
              </Button>
            )}
          </>
        }
      />
      <CardContent
        id={`feed-${instance.id}-body`}
        hidden={!expanded}
        className={expanded ? "flex flex-col gap-y-4" : "hidden"}
      >
        {!usesInstrumentDialog && canSearch && (
          <SymbolSearchPanel
            id={`md-resolve-${instance.id}`}
            busy={busy}
            searching={resolving}
            searched={resolved}
            query={resolveQuery}
            results={resolveResults}
            filterQuery={resolveFilterQuery}
            onQueryChange={handleResolveQueryChange}
            onFilterChange={setResolveFilterQuery}
            onSearch={() => {
              void runResolve();
            }}
            onPick={pickResolvedMatch}
            label={t("resolve.label")}
            placeholder={t("resolve.placeholder")}
            noResultsText={t("resolve.noResults")}
            getKey={resolvedMatchKey}
            getLabel={(match) => symbolPairSource(match.symbol)}
            getMetadata={resolvedSymbolMetadata}
            getName={(match) => match.name}
            getSearchText={resolvedSymbolSearchText}
          />
        )}
        {!canAddInstrument ? null : usesInstrumentDialog ? (
          <div className="flex justify-end">
            <Button
              type="button"
              onClick={() => setInstrumentDialogOpen(true)}
              disabled={busy}
            >
              <Plus />
              {t("venues:actions.addInstrument")}
            </Button>
          </div>
        ) : (
          <InstrumentDraftRow
            draft={draft}
            onDraftChange={(patch) => {
              setDraft((d) => ({ ...d, ...patch }));
              if ("externalSymbol" in patch) setDraftVerify(null);
            }}
            busy={busy}
            valid={instrumentDraftValid}
            onSubmit={() => {
              void (isIB ? submitIBInstrument() : submitInstrument());
            }}
            verify={
              canVerify
                ? {
                    verifying: draftVerifying,
                    onVerify: () => {
                      void verifyDraft();
                    },
                  }
                : undefined
            }
            enabled={{
              value: draft.enabled,
              onToggle: () => setDraft((d) => ({ ...d, enabled: !d.enabled })),
            }}
            quoteAdornment={<PairUsageWarning usages={draftPairUsages} />}
            extraField={
              isManual ? (
                <NumberStepper
                  value={draft.manualPrice}
                  valueType="price"
                  onChange={(value) =>
                    setDraft((d) => ({ ...d, manualPrice: value }))
                  }
                  onClear={() => setDraft((d) => ({ ...d, manualPrice: "" }))}
                  placeholder={t("instrument.manualPrice")}
                  disabled={busy}
                />
              ) : undefined
            }
          />
        )}

        {isIB && canAddInstrument && (
          <Dialog
            open={instrumentDialogOpen}
            onOpenChange={(next) => {
              if (next) {
                setInstrumentDialogOpen(true);
              } else if (!busy) {
                closeInstrumentDialog();
              }
            }}
          >
            <DialogContent className={MARKET_DATA_DIALOG_CONTENT_CLASS}>
              <DialogHeader>
                <DialogTitle>{t("instrumentDialog.ibTitle")}</DialogTitle>
                <DialogDescription>
                  {t("instrumentDialog.ibDescription")}
                </DialogDescription>
              </DialogHeader>
              <div className="flex flex-col gap-y-4">
                {canSearch && (
                  <SymbolSearchPanel
                    id={`md-resolve-dialog-${instance.id}`}
                    busy={busy}
                    searching={resolving}
                    searched={resolved}
                    query={resolveQuery}
                    results={resolveResults}
                    filterQuery={resolveFilterQuery}
                    onQueryChange={handleResolveQueryChange}
                    onFilterChange={setResolveFilterQuery}
                    onSearch={() => {
                      void runResolve();
                    }}
                    onPick={pickResolvedMatch}
                    label={t("resolve.label")}
                    placeholder={t("resolve.placeholder")}
                    noResultsText={t("resolve.noResults")}
                    getKey={resolvedMatchKey}
                    getLabel={(match) => symbolPairSource(match.symbol)}
                    getMetadata={resolvedSymbolMetadata}
                    getName={(match) => match.name}
                    getSearchText={resolvedSymbolSearchText}
                  />
                )}
                <div className="grid items-end gap-3 md:grid-cols-[1fr_0.7fr_0.7fr_0.5fr]">
                  <div className="flex flex-col gap-y-2">
                    <Label htmlFor={`md-add-${instance.id}-external`}>
                      {t("venues:instrument.externalSymbol")}
                    </Label>
                    <Input
                      trim={true}
                      id={`md-add-${instance.id}-external`}
                      value={draft.externalSymbol}
                      onValueChange={(next) => {
                        const externalSymbol = next;
                        setDraft((d) => ({ ...d, externalSymbol }));
                        setDraftVerify(null);
                      }}
                      disabled={busy}
                    />
                  </div>
                  <div className="flex flex-col gap-y-2">
                    <Label htmlFor={`md-add-${instance.id}-base`}>
                      {t("venues:instrument.baseAsset")}
                    </Label>
                    <Input
                      trim={true}
                      id={`md-add-${instance.id}-base`}
                      value={draft.baseAsset}
                      onValueChange={(next) =>
                        setDraft((d) => ({ ...d, baseAsset: next }))
                      }
                      disabled={busy}
                    />
                  </div>
                  <div className="flex flex-col gap-y-2">
                    <div className="flex items-center gap-2">
                      <Label htmlFor={`md-add-${instance.id}-quote`}>
                        {t("venues:instrument.quoteAsset")}
                      </Label>
                      <PairUsageWarning usages={draftPairUsages} />
                    </div>
                    <Input
                      trim={true}
                      id={`md-add-${instance.id}-quote`}
                      value={draft.quoteAsset}
                      onValueChange={(next) =>
                        setDraft((d) => ({ ...d, quoteAsset: next }))
                      }
                      disabled={busy}
                    />
                  </div>
                  <StateToggleField
                    id={`md-add-${instance.id}-enabled`}
                    enabled={draft.enabled}
                    busy={busy}
                    onToggle={() =>
                      setDraft((d) => ({ ...d, enabled: !d.enabled }))
                    }
                  />
                </div>
                <div className="flex flex-col gap-y-3 rounded-card border border-border bg-bg/50 p-3">
                  <p className="text-xs font-medium uppercase tracking-wide text-muted">
                    {t("instrumentDialog.contract")}
                  </p>
                  <IBContractEditor
                    contract={contractDraft}
                    busy={busy}
                    idPrefix={`md-ib-add-${instance.id}`}
                    onChange={(patch) =>
                      setContractDraft((prev) => ({ ...prev, ...patch }))
                    }
                  />
                </div>
              </div>
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  onClick={closeInstrumentDialog}
                  disabled={busy}
                >
                  {t("common:actions.cancel")}
                </Button>
                <Button
                  type="button"
                  onClick={() => {
                    void submitIBInstrument();
                  }}
                  disabled={busy || !instrumentDraftValid || !ibContractValid}
                >
                  <Plus />
                  {t("venues:actions.addInstrument")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        )}

        {draftVerify && (
          <div className="-mt-2">
            <VerifyResult
              result={draftVerify}
              unavailableLabel={t("verify.unavailable")}
            />
          </div>
        )}

        <InstrumentsTable
          instruments={instance.instruments}
          busy={busy}
          displaySymbol={(instrument) =>
            instrumentDisplaySymbol(instance, instrument.externalSymbol)
          }
          metadata={(instrument) =>
            instrumentMetadata(instance, instrument.externalSymbol)
          }
          pairAdornment={(instrument) => (
            <PairUsageWarning
              usages={pairUsages(
                pairUsageMap,
                instrument.baseAsset,
                instrument.quoteAsset,
                {
                  instanceExternalId: instance.id,
                  externalSymbol: instrument.externalSymbol,
                },
              )}
            />
          )}
          extraColumns={[
            ...(isManual
              ? [
                  {
                    id: "manualPrice",
                    header: t("table.manualPrice"),
                    renderCell: (
                      instrument: MarketDataInstance["instruments"][number],
                    ) =>
                      canUpsert ? (
                        <div className="flex min-w-40 gap-2">
                          <NumberStepper
                            value={manualPriceValue(
                              instrument.externalSymbol,
                              instrument.manualPrice,
                            )}
                            valueType="price"
                            aria-label={t("instrument.manualPriceFor", {
                              symbol: instrument.externalSymbol,
                            })}
                            onChange={(value) =>
                              setManualPriceDraft(
                                instrument.externalSymbol,
                                value,
                              )
                            }
                            onClear={() =>
                              setManualPriceDraft(instrument.externalSymbol, "")
                            }
                            disabled={busy}
                            className="min-w-0 flex-1"
                            inputClassName="nums h-8"
                          />
                          <Button
                            type="button"
                            variant="outline"
                            size="icon"
                            aria-label={t("actions.sendPrice")}
                            title={t("actions.sendPrice")}
                            disabled={
                              busy ||
                              !isOptionalDecimal(
                                manualPriceValue(
                                  instrument.externalSymbol,
                                  instrument.manualPrice,
                                ),
                              )
                            }
                            onClick={() => {
                              void submitManualPrice(instrument);
                            }}
                          >
                            <Send />
                          </Button>
                        </div>
                      ) : (
                        <span className="nums text-text">
                          {shownDigits(instrument.manualPrice, decimals) || "-"}
                        </span>
                      ),
                  },
                ]
              : []),
            {
              id: "price",
              header: t("table.price"),
              cellClassName: "nums text-text",
              renderCell: (instrument) =>
                displayedPriceLabel(instrument, decimals) || "-",
            },
            {
              id: "asOf",
              header: t("table.asOf"),
              cellClassName: "nums text-muted",
              renderCell: (instrument) => (
                <>
                  {instrument.quote ? (
                    <span>
                      {formatDateTime(instrument.quote.asOf)}{" "}
                      {instrument.updateIntervalMs ? (
                        <span
                          className="text-xs"
                          title={t("table.updateIntervalTooltip")}
                        >
                          {formatCompactDuration(instrument.updateIntervalMs)}
                        </span>
                      ) : null}
                    </span>
                  ) : (
                    "-"
                  )}
                </>
              ),
            },
          ]}
          parentEnabled={instance.enabled}
          parentDisabledLabel={t("state.feedDisabled")}
          stateAdornment={(instrument) => (
            <>
              {instance.enabled && instrument.stale && !isManual && (
                <Badge variant="warn" title={t("state.staleTooltip")}>
                  {t("state.stale")}
                </Badge>
              )}
              <VerifyResult
                result={rowVerify[instrument.externalSymbol] ?? null}
                unavailableLabel={t("verify.unavailable")}
              />
            </>
          )}
          onToggle={
            can("market-data.instruments.enabled.put")
              ? (instrument) =>
                  onToggleInstrument(
                    instance,
                    instrument.externalSymbol,
                    !instrument.enabled,
                  )
              : undefined
          }
          onVerify={
            canVerify
              ? (instrument) => {
                  void verifyRow(instrument.externalSymbol);
                }
              : undefined
          }
          isVerifying={isVerifying}
          onDelete={
            canRemoveInstrument
              ? (instrument) =>
                  isIB
                    ? onDeleteIBInstrument(instance, instrument.externalSymbol)
                    : onDeleteInstrument(instance, instrument.externalSymbol)
              : undefined
          }
        />

        <DiagnosticPanel
          items={instance.diagnostics}
          references={instance.references}
          busy={busy}
          onRestart={can("market-data.restart.post") ? onRestart : undefined}
          onRemoveInstrument={
            canDeleteInstrument
              ? (externalSymbol) => onDeleteInstrument(instance, externalSymbol)
              : undefined
          }
        />
      </CardContent>
    </Card>
  );
}

function DeleteInstanceDialog({
  target,
  busy,
  onOpenChange,
  onSubmit,
}: {
  target: MarketDataInstance | null;
  busy: boolean;
  onOpenChange: (open: boolean) => void;
  onSubmit: () => void;
}) {
  const { t } = useTranslation("marketData");
  return (
    <DeleteConnectionDialog
      open={target !== null}
      title={t("deleteInstance.title")}
      description={t("deleteInstance.description", {
        label: target ? providerTitle(target) : "",
      })}
      busy={busy}
      onOpenChange={onOpenChange}
      onSubmit={onSubmit}
    />
  );
}

/** Market-data control-plane page. */
export function MarketData() {
  const [expandedInstanceId, setExpandedInstanceId] = useState<string | null>(
    null,
  );
  const { t, i18n } = useTranslation("marketData");
  const { t: tc } = useTranslation();
  const can = useCan();
  const canList = can("market-data.list.get");
  // The add dialog takes its provider catalogue and taken labels from the
  // list, so adding a source needs that read too.
  const canCreate = canList && can("market-data.instances.create.post");
  const canRestart = can("market-data.restart.post");
  const { load, reload } = useMarketData(canList);
  const { load: credentialStorage } = useCredentialStorage(
    can("credential-storage.get"),
  );
  const {
    createMarketDataInstance,
    deleteMarketDataInstance,
    deleteMarketDataInstrument,
    restartMarketData,
    searchMarketDataSymbols,
    setMarketDataInstanceEnabled,
    setMarketDataInstrumentEnabled,
    upsertMarketDataInstrument,
    updateMarketDataInstanceSettings,
    verifyMarketDataSymbol,
  } = useOfficerApi();
  const [busy, setBusy] = useState(false);
  const [mutationError, setMutationError] = useState("");
  const [selectedProvider, setSelectedProvider] =
    useState<MarketDataProvider | null>(null);
  const [settingsInstance, setSettingsInstance] =
    useState<MarketDataInstance | null>(null);
  const [guideOpen, setGuideOpen] = useState(false);
  const [deleteInstanceTarget, setDeleteInstanceTarget] =
    useState<MarketDataInstance | null>(null);
  const [deleteInstrumentTarget, setDeleteInstrumentTarget] =
    useState<DeleteInstrumentTarget | null>(null);

  const providers = load.state === "ready" ? load.data.providers : [];
  const providerOptions = sortProviders(
    providers.length > 0 ? providers : FALLBACK_PROVIDERS,
  );
  const existingLabels =
    load.state === "ready"
      ? load.data.instances.map((instance) => instance.label)
      : [];
  const pairUsageMap =
    load.state === "ready" ? buildPairUsageMap(load.data.instances) : {};

  const registration = useAssetConfirmation();
  const saveInstrument = (id: string, draft: InstrumentDraft) =>
    registration.instrument(draft, (policy) =>
      upsertMarketDataInstrument(id, draft, policy),
    );

  const run = async (
    fn: () => Promise<void | boolean>,
    options: { reload?: boolean } = {},
  ): Promise<boolean> => {
    setBusy(true);
    setMutationError("");
    try {
      if ((await fn()) === false) return false;
      if (options.reload !== false) {
        reload();
      }
      return true;
    } catch (err) {
      setMutationError(err instanceof Error ? err.message : String(err));
      return false;
    } finally {
      setBusy(false);
    }
  };

  const createInstance = (form: InstanceForm) =>
    run(async () => {
      await createMarketDataInstance(form);
    });

  const updateInstanceSettings = (
    instance: MarketDataInstance,
    form: SettingsForm,
  ) =>
    run(async () => {
      await updateMarketDataInstanceSettings(instance.id, form);
    });

  const restart = () =>
    run(async () => {
      await restartMarketData();
    });

  // Verify is non-mutating: it neither toggles page busy nor reloads, so the
  // operator can keep editing. A transport/catalogue failure surfaces in the
  // shared error banner and yields no result.
  const verifySymbol = async (
    instance: MarketDataInstance,
    externalSymbol: string,
  ): Promise<MarketDataSymbolVerification | null> => {
    setMutationError("");
    try {
      return await verifyMarketDataSymbol(instance.id, externalSymbol);
    } catch (err) {
      setMutationError(err instanceof Error ? err.message : String(err));
      return null;
    }
  };

  // Search is non-mutating like verify: no busy toggle, no reload. A null result
  // signals a failure already surfaced in the banner; an empty array is a valid
  // "no matches" outcome.
  const searchSymbols = async (
    instance: MarketDataInstance,
    input: MarketDataSymbolSearchInput,
  ): Promise<MarketDataSymbolMatch[] | null> => {
    setMutationError("");
    try {
      const result = await searchMarketDataSymbols(instance.id, input);
      return result.supported ? result.matches : [];
    } catch (err) {
      setMutationError(err instanceof Error ? err.message : String(err));
      return null;
    }
  };

  // IB add: persist the instrument first, then PUT settings carrying the FULL
  // contracts map (existing entries plus the new one). The server merges
  // credentials with a top-level shallow merge, so a partial contracts object
  // would silently drop every other instrument's contract. Existing scalar
  // settings are read back so they are not blanked. Both calls share one run().
  const upsertIBInstrument = (
    instance: MarketDataInstance,
    draft: InstrumentDraft,
    contract: IBContract,
  ) =>
    run(async () => {
      const externalSymbol = draft.externalSymbol;
      const saved = await saveInstrument(instance.id, {
        externalSymbol,
        baseAsset: draft.baseAsset,
        quoteAsset: draft.quoteAsset,
        manualPrice: "",
        enabled: draft.enabled,
      });
      if (!saved) return false;
      const contracts = {
        ...readIBContractsFromInstance(instance),
        [externalSymbol]: contract,
      };
      await updateMarketDataInstanceSettings(instance.id, {
        label: instance.label,
        credentials: buildProviderCredentials(
          IB_PROVIDER,
          initialSettingsDraft(IB_PROVIDER, instance),
          { contracts },
        ),
      });
    });

  const submitDeleteInstance = async () => {
    if (!deleteInstanceTarget) return;
    setBusy(true);
    setMutationError("");
    try {
      await deleteMarketDataInstance(deleteInstanceTarget.id);
      setDeleteInstanceTarget(null);
      reload();
    } catch (err) {
      setMutationError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const submitDeleteInstrument = () =>
    run(async () => {
      if (!deleteInstrumentTarget) return;
      if (deleteInstrumentTarget.ib) {
        await deleteMarketDataInstrument(
          deleteInstrumentTarget.instance.id,
          deleteInstrumentTarget.externalSymbol,
        );
        const contracts = readIBContractsFromInstance(
          deleteInstrumentTarget.instance,
        );
        delete contracts[deleteInstrumentTarget.externalSymbol];
        await updateMarketDataInstanceSettings(
          deleteInstrumentTarget.instance.id,
          {
            label: deleteInstrumentTarget.instance.label,
            credentials: buildProviderCredentials(
              IB_PROVIDER,
              initialSettingsDraft(
                IB_PROVIDER,
                deleteInstrumentTarget.instance,
              ),
              { contracts },
            ),
          },
        );
      } else {
        await deleteMarketDataInstrument(
          deleteInstrumentTarget.instance.id,
          deleteInstrumentTarget.externalSymbol,
        );
      }
      setDeleteInstrumentTarget(null);
    });

  // With no source yet the plaque carries the guides; the icon beside Add
  // source takes over once a source exists.
  const guidePlaque =
    load.state === "ready" &&
    load.error === null &&
    load.data.instances.length === 0;

  return (
    <Page
      title={t("title")}
      actions={
        <>
          {canRestart && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={restart}
              disabled={busy}
            >
              <RotateCcw />
              {tc("actions.restartFeeds")}
            </Button>
          )}
          {canList && (
            <Button type="button" variant="ghost" size="sm" onClick={reload}>
              <RefreshCw />
              {tc("actions.refresh")}
            </Button>
          )}
        </>
      }
    >
      {registration.dialog}
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex min-w-0 grow basis-136 items-center gap-2">
          <div className="min-w-0 flex-1">
            {canCreate && (
              <AddProviderButton
                label={t("providers.addSource")}
                providerTypes={providerOptions.map((provider) => provider.type)}
                onClick={() => setGuideOpen(true)}
              />
            )}
          </div>
          {!guidePlaque && <VideoGuideButton video="prices" />}
        </div>
        {load.state === "ready" && load.data.instances.length > 0 && (
          <div className="ml-auto">
            <DecimalsMenu />
          </div>
        )}
      </div>
      <ProviderGuideDialog
        open={guideOpen}
        title={t("instances.title")}
        description={t("providers.guideTitle")}
        detailsHref={articleLink(i18n.language, {
          slug: "prices",
          section: "where-from",
        })}
        providers={providerOptions.map((provider) => ({
          type: provider.type,
          title: t(`providers.${provider.type}.title`, {
            defaultValue: provider.title,
          }),
          description: t(`providers.${provider.type}.description`, {
            defaultValue: "",
          }),
          siteUrl: providerSiteUrl(provider.type),
          docsUrl: providerDocsUrl(provider.type),
          symbolsUrl: providerSymbolsUrl(provider.type),
        }))}
        onSelect={(entry) => {
          const provider = providerOptions.find(
            (provider) => provider.type === entry.type,
          );
          if (!provider) {
            throw new Error(`Unknown market-data provider: ${entry.type}`);
          }
          setGuideOpen(false);
          setSelectedProvider(provider);
        }}
        onOpenChange={setGuideOpen}
      />
      <CreateInstanceDialog
        key={selectedProvider?.type ?? "create-none"}
        provider={selectedProvider}
        existingLabels={existingLabels}
        credentialStorage={credentialStorage}
        busy={busy}
        onOpenChange={(open) => {
          if (!open) {
            setSelectedProvider(null);
          }
        }}
        onCreate={createInstance}
      />
      <InstanceSettingsDialog
        key={settingsInstance?.id ?? "settings-none"}
        instance={settingsInstance}
        busy={busy}
        existingLabels={existingLabels}
        credentialStorage={credentialStorage}
        onOpenChange={(open) => {
          if (!open) {
            setSettingsInstance(null);
          }
        }}
        onSave={updateInstanceSettings}
      />

      {mutationError && <ErrorBanner message={mutationError} />}

      {canList && load.state === "loading" && (
        <TableSkeleton rows={3} cols={5} />
      )}
      <StaleState load={load} reload={reload} />
      {load.state === "error" && (
        <ErrorState message={load.error} onRetry={reload} />
      )}
      {load.state === "ready" && (
        <div className="flex flex-col gap-y-4">
          {guidePlaque && <VideoGuideNotice videos={["whyPrices", "prices"]} />}
          {load.data.instances.length === 0 && (
            <Card>
              <CardContent className="py-8 text-center text-sm text-muted">
                {t("emptyInstances")}
              </CardContent>
            </Card>
          )}
          {load.data.instances.map((instance) => (
            <InstanceCard
              key={instance.id}
              instance={instance}
              expanded={instance.id === expandedInstanceId}
              onToggle={() =>
                setExpandedInstanceId((current) =>
                  current === instance.id ? null : instance.id,
                )
              }
              pairUsageMap={pairUsageMap}
              busy={busy}
              onEditSettings={setSettingsInstance}
              onVerifySymbol={verifySymbol}
              onSearchSymbols={searchSymbols}
              onToggleInstance={(target) =>
                run(() =>
                  setMarketDataInstanceEnabled(target.id, !target.enabled),
                )
              }
              onDeleteInstance={(target) => {
                setDeleteInstanceTarget(target);
              }}
              onUpsertInstrument={(target, draft, options) =>
                run(() => saveInstrument(target.id, draft), options)
              }
              onUpsertIBInstrument={upsertIBInstrument}
              onToggleInstrument={(target, externalSymbol, enabled) =>
                run(() =>
                  setMarketDataInstrumentEnabled(
                    target.id,
                    externalSymbol,
                    enabled,
                  ),
                )
              }
              onDeleteInstrument={(target, externalSymbol) =>
                setDeleteInstrumentTarget({
                  instance: target,
                  externalSymbol,
                  ib: false,
                })
              }
              onDeleteIBInstrument={(target, externalSymbol) =>
                setDeleteInstrumentTarget({
                  instance: target,
                  externalSymbol,
                  ib: true,
                })
              }
              onRestart={restart}
            />
          ))}
          <DeleteInstanceDialog
            target={deleteInstanceTarget}
            busy={busy}
            onOpenChange={(open) => {
              if (!open) {
                setDeleteInstanceTarget(null);
              }
            }}
            onSubmit={() => {
              void submitDeleteInstance();
            }}
          />
          <DeleteInstrumentDialog
            open={deleteInstrumentTarget !== null}
            description={t("deleteInstrument.description", {
              symbol: deleteInstrumentTarget?.externalSymbol ?? "",
            })}
            busy={busy}
            onOpenChange={(open) => {
              if (!open) setDeleteInstrumentTarget(null);
            }}
            onSubmit={() => {
              void submitDeleteInstrument();
            }}
          />
        </div>
      )}
    </Page>
  );
}
