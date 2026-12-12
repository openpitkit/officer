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

import { errMessage, mutationErrorMessage } from "@/lib/mutationError";
import { useLinkFilters, type LinkFilters } from "@/lib/linkFilters";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent, MouseEvent, ReactNode } from "react";
import type { TFunction } from "i18next";
import { Link, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  Calculator,
  ExternalLink,
  Plus,
  GitFork,
  Info,
  KeyRound,
  ShieldCheck,
} from "lucide-react";

import {
  AUTOCOMPLETE_SUGGESTION_LIMIT,
  ApiError,
  CloneButton,
  ColumnHeader,
  AutocompleteFilterField,
  ExactIdField,
  FieldLabel,
  FilterBar,
  FilterByButton,
  FilterChip,
  IdCell,
  MoreFiltersButton,
  NumberRangeFilter,
  reportInvalidFilterControls,
  RowActions,
  Segmented,
  SortableHeader,
  ShareLinkButton,
  TimeRangeFilter,
  ViewEntityButton,
  VenueFilter,
  useCan,
  useOpenInNewTabHint,
  useOfficerApi,
  type ExecutionReportBody,
  type MissingAccountPolicy,
  type SortDirection,
  type TradesFilter,
} from "@/framework";
import type {
  AlertFailure,
  CheckResult,
  CheckReject,
  Commission,
  ExecutionBlock,
  Order,
  OrderDetail,
  OrderReview,
  ReviewMark,
  OrderEvent,
  OrderListFilters,
  OrderSide,
  RangeFilterMode,
  Source,
  SortOrder,
  Trade,
  TradingDestination,
  TradingMode,
  TradingSnapshot,
  VenueSendOutcome,
} from "@/api/types";
import { useOrdersPage } from "@/api/useOrders";
import { ruleModeLabel } from "@/framework/registries/vocabulary";
import {
  normalizeVenueFilterValue,
  VENUE_FILTER_WIDTH,
  venueConnectionLabel,
  venueFilterValueLabel,
} from "@/components/data";
import { useTrading } from "@/api/useTrading";
import { useVenueConnectionLabels } from "@/lib/useVenueConnectionLabels";
import { useTradesPage } from "@/api/useTrades";
import {
  NUMBER_FILTER_MODES,
  RANGE_MODES,
  TIME_FILTER_MODES,
  operatorOptions,
} from "@/lib/dataControlLabels";
import {
  ACTIVE_ORDER_STATUSES,
  ACTIVE_STATUS_SET,
  ALL_ORDER_STATUSES,
  FILL_ELIGIBLE_ORDER_STATUSES,
  sameStatusSet,
  TERMINAL_ORDER_STATUSES,
  type OrderStatusValue,
} from "@/lib/orderStatus";
import {
  eventTypeLabel,
  rejectLabel,
  rejectScopeLabel,
  sideLabel,
  sourceLabel,
  statusLabel,
} from "@/i18n/codeLabel";
import { formatDateTime, formatDecimal } from "@/i18n/format";
import {
  DEFAULT_SEARCH_DEBOUNCE_MS,
  useDebouncedValue,
} from "@/lib/useDebounce";
import { accountScope } from "@/lib/accountScope";
import {
  useGlobalAccountFilter,
  useGlobalAccountToggle,
} from "@/lib/globalAccountFilter";
import {
  isDecimalRangeValid,
  isDecimalString,
  isNonNegativeDecimalString,
  isUnpaddedDecimalString,
  subtractDecimalStrings,
} from "@/lib/numberStep";
import { shareUrl, textParam } from "@/lib/shareLink";
import { sortDirection } from "@/lib/sortDirection";
import { useAssetCodeSuggestions } from "@/lib/useAssetCodeSuggestions";
import { cn } from "@/lib/utils";
import {
  readStoredPreference,
  writeStoredPreference,
} from "@/lib/browserStorage";
import { OrderVerificationPanel } from "@/pages/OrderVerificationPanel";
import { Autocomplete } from "@/components/Autocomplete";
import {
  EmptyState,
  ErrorBanner,
  ErrorState,
  StaleState,
  TableSkeleton,
} from "@/components/PageStates";
import { Page } from "@/components/Page";
import { RefreshButton } from "@/components/RefreshButton";
import { SplitTime } from "@/components/SplitTime";
import { VideoGuideButton } from "@/components/video/VideoGuideButton";
import { VideoGuideNotice } from "@/components/video/VideoGuideNotice";
import {
  CsvTransferMenu,
  PageSizeSelect,
  TablePagination,
} from "@/components/TableControls";
import { Badge, type BadgeProps } from "@/components/ui/badge";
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
import { ClearableInput } from "@/components/ClearableInput";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { NumberStepper } from "@/components/ui/number-stepper";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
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

const SUBMIT_TAB_PREFERENCE = "pit-officer-orders-submit-tab";
const SUBMIT_TABS = ["immediate", "hold", "venue", "drop_copy"] as const;
type SubmitTab = (typeof SUBMIT_TABS)[number];

function isSubmitTab(value: unknown): value is SubmitTab {
  return SUBMIT_TABS.some((tab) => tab === value);
}

type Can = ReturnType<typeof useCan>;

const VENUE_MODES: TradingMode[] = ["paper", "live"];
const VENUE_SEND_ROUTES: Record<TradingMode, string> = {
  paper: "orders.send-paper.post",
  live: "orders.send-live.post",
};

/** Venue modes the host lets this caller send to. The target list read is
 *  part of every venue send: without it no destination can be chosen. */
function allowedVenueModes(can: Can): TradingMode[] {
  return can("accounts.trading-destinations.list.get")
    ? VENUE_MODES.filter((mode) => can(VENUE_SEND_ROUTES[mode]))
    : [];
}

const DIRECT_SUBMIT_ROUTES: Record<Exclude<SubmitTab, "venue">, string> = {
  immediate: "orders.submit.post",
  hold: "orders.submit.post",
  drop_copy: "orders.submit-drop-copy.post",
};

/** Submit modes whose every route the host allows, in tab order. Every mode
 *  ends by opening the new order's detail (orders.get). */
function allowedSubmitTabs(can: Can): SubmitTab[] {
  if (!can("orders.get")) {
    return [];
  }
  return SUBMIT_TABS.filter((tab) =>
    tab === "venue"
      ? allowedVenueModes(can).length > 0
      : can(DIRECT_SUBMIT_ROUTES[tab]),
  );
}

const VENUE_MODE_PREFERENCE = "pit-officer-orders-venue-mode";

const ALPACA_TIME_IN_FORCE = ["day", "gtc", "opg", "cls", "ioc", "fok"];

const IB_TIME_IN_FORCE = ["day", "gtc", "ioc"];

const ROUTE_FIELDS: Record<
  "timeInForce" | "product",
  {
    inputId: string;
    labelKey: string;
    placeholderKey: string;
    optionKeyPrefix: string;
    docsLabelKey: string;
  }
> = {
  timeInForce: {
    inputId: "so-time-in-force",
    labelKey: "addOrder.dialog.venue.timeInForce",
    placeholderKey: "addOrder.dialog.venue.chooseTimeInForce",
    optionKeyPrefix: "addOrder.dialog.venue.timeInForceOptions",
    docsLabelKey: "addOrder.dialog.venue.aboutTimeInForce",
  },
  product: {
    inputId: "so-product",
    labelKey: "addOrder.dialog.venue.product",
    placeholderKey: "addOrder.dialog.venue.chooseProduct",
    optionKeyPrefix: "addOrder.dialog.venue.productOptions",
    docsLabelKey: "addOrder.dialog.venue.aboutProducts",
  },
};

const EXECUTION_ORDER_OPTIONS = {
  routeKey: "timeInForce" as const,
  options: { limit: [], market: [] },
};

const VENUE_ORDER_OPTIONS: Record<
  string,
  {
    routeKey: "timeInForce" | "product";
    options: Record<"limit" | "market", string[]>;
    docsUrl?: string;
  }
> = {
  kraken: {
    routeKey: "timeInForce",
    options: { limit: ["GTC", "IOC"], market: [] },
    docsUrl: "https://docs.kraken.com/api/docs/rest-api/add-order/",
  },
  bitget: {
    routeKey: "timeInForce",
    options: { limit: ["GTC", "IOC", "FOK"], market: [] },
    docsUrl:
      "https://www.bitget.com/legacy-docs/classic/spot/trade/Place-Order",
  },
  test: EXECUTION_ORDER_OPTIONS,
  execution: EXECUTION_ORDER_OPTIONS,
  alpaca: {
    routeKey: "timeInForce",
    options: {
      limit: ALPACA_TIME_IN_FORCE,
      market: ALPACA_TIME_IN_FORCE,
    },
    docsUrl:
      "https://docs.alpaca.markets/us/docs/orders-at-alpaca#time-in-force",
  },
  binance: {
    routeKey: "timeInForce",
    options: {
      limit: ["GTC", "IOC", "FOK"],
      market: [],
    },
    docsUrl: "https://developers.binance.com/docs/binance-spot-api-docs/enums",
  },
  bybit: {
    routeKey: "timeInForce",
    options: {
      limit: ["GTC", "IOC", "FOK"],
      market: [],
    },
    docsUrl: "https://bybit-exchange.github.io/docs/v5/enum#timeinforce",
  },
  coinbase: {
    routeKey: "timeInForce",
    options: {
      limit: ["GTC", "IOC", "FOK"],
      market: [],
    },
    docsUrl:
      "https://docs.cdp.coinbase.com/coinbase-app/advanced-trade-apis/guides/orders",
  },
  etoro: {
    routeKey: "timeInForce",
    options: {
      limit: ["ioc"],
      market: [],
    },
    docsUrl: "https://api-portal.etoro.com/core/guides/market-orders",
  },
  ib: {
    routeKey: "timeInForce",
    options: {
      limit: IB_TIME_IN_FORCE,
      market: IB_TIME_IN_FORCE,
    },
    docsUrl: "https://www.interactivebrokers.com/docs/tws-api/doc/",
  },
  okx: {
    routeKey: "timeInForce",
    options: {
      limit: ["GTC", "IOC", "FOK"],
      market: [],
    },
    docsUrl:
      "https://www.okx.com/docs-v5/en/#order-book-trading-trade-post-place-order",
  },
  openalgo: {
    routeKey: "product",
    options: { limit: ["CNC", "MIS"], market: ["CNC", "MIS"] },
    docsUrl:
      "https://docs.openalgo.in/api-documentation/v1/orders-api/placeorder",
  },
};

type DetailBannerTone = "ok" | "warn" | "danger";

interface DetailBanner {
  text: string;
  tone: DetailBannerTone;
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function providerTitle(
  tradingSnapshot: TradingSnapshot | null,
  providerType: string,
): string {
  return (
    tradingSnapshot?.providers.find(
      (provider) => provider.type === providerType,
    )?.title ?? providerType
  );
}

function alertFailureMessage(t: TFunction<"orders">, failure: AlertFailure) {
  return t(`alertFailure.${failure.step}`, { message: failure.message });
}

function venueSendBanner(
  t: TFunction<"orders">,
  venueSend: VenueSendOutcome | undefined,
  venueTitle: string,
  modeLabel?: string,
): DetailBanner {
  if (venueSend?.status === "acknowledged") {
    return {
      tone: "ok",
      text: t("addOrder.dialog.venue.acknowledged", {
        venue: modeLabel ? `${venueTitle} · ${modeLabel}` : venueTitle,
        venueOrderId: venueSend.venueOrder?.venueOrderId,
      }),
    };
  } else if (venueSend?.status === "refused") {
    return {
      tone: "danger",
      text: t("addOrder.dialog.venue.refused", {
        venue: venueTitle,
        error: venueSend.error,
      }),
    };
  } else if (venueSend?.status === "unknown") {
    return {
      tone: "warn",
      text: t("addOrder.dialog.venue.unknown", { error: venueSend.error }),
    };
  } else {
    return {
      tone: "danger",
      text: t("addOrder.dialog.venue.preTradeRejected"),
    };
  }
}

/** Order status → badge variant. */
function statusVariant(status: string): BadgeProps["variant"] {
  switch (status) {
    case "accepted":
    case "committed":
    case "filled":
      return "ok";
    case "rejected":
    case "rolled_back":
      return "danger";
    case "partially_filled":
    case "awaiting_review":
      return "warn";
    case "submitted":
    case "cancelled":
    default:
      return "neutral";
  }
}

/** Event type → badge variant. */
function eventTypeVariant(type: string): BadgeProps["variant"] {
  switch (type) {
    case "pre_trade_rejected":
    case "rolled_back":
      return "danger";
    case "pre_trade_review":
      return "warn";
    case "pre_trade_accepted":
    case "committed":
    case "fill":
      return "ok";
    case "submitted":
    case "confirmed":
    case "commission":
    case "cancelled":
    default:
      return "neutral";
  }
}

/** Instrument label: "AAPL / USD". */
function instrument(baseAsset: string, quoteAsset: string): string {
  return `${baseAsset} / ${quoteAsset}`;
}

function commissionLabel(commissions: Commission[]): string {
  return commissions
    .filter(
      (commission) => commission.amount !== "" && commission.currency !== "",
    )
    .map(
      (commission) =>
        `${formatDecimal(commission.amount)} ${commission.currency}`,
    )
    .join(", ");
}

function tradeCommissionLabel(trade: Trade): string {
  return trade.commission === undefined
    ? ""
    : commissionLabel([trade.commission]);
}

function ordersFilterHref({
  tab,
  account,
  baseAsset,
  quoteAsset,
  order,
}: {
  tab?: "orders" | "trades";
  account?: string;
  baseAsset?: string;
  quoteAsset?: string;
  order?: string;
}): string {
  const query = new URLSearchParams();
  if (tab === "trades") {
    query.set("tab", "trades");
  }
  if (order !== undefined && order !== "") {
    query.set("order", order);
  }
  if (account !== undefined && account !== "") {
    query.set("account", account);
  }
  if (baseAsset !== undefined && baseAsset !== "") {
    query.set("baseAsset", baseAsset);
  }
  if (quoteAsset !== undefined && quoteAsset !== "") {
    query.set("quoteAsset", quoteAsset);
  }
  return shareUrl("/orders", query);
}

// ---------------------------------------------------------------------------
// Order check preview
// ---------------------------------------------------------------------------

type CheckState =
  | { phase: "idle" }
  | { phase: "checking" }
  | { phase: "done"; result: CheckResult }
  | { phase: "error"; message: string };

function CheckRejectList<Reason extends CheckReject>({
  reasons,
  tone,
  renderPrefix,
}: {
  reasons: Reason[];
  tone: "danger" | "warn";
  renderPrefix?: (reason: Reason, index: number) => ReactNode;
}) {
  if (reasons.length === 0) return null;
  return (
    <ul className="flex flex-col gap-y-1">
      {reasons.map((r, i) => {
        const label = rejectLabel(r.code);
        const details = r.details && r.details !== r.reason ? r.details : "";
        return (
          <li
            key={i}
            className={cn(
              "flex flex-wrap gap-x-2 gap-y-0.5",
              tone === "danger" ? "text-[var(--danger)]" : "text-[var(--warn)]",
            )}
          >
            {renderPrefix?.(r, i)}
            <span className="font-medium">{label}</span>
            {r.reason && <span>{r.reason}</span>}
            {details && <span>{details}</span>}
            {label !== r.code && (
              <span className="text-muted-lt text-[11px]">{r.code}</span>
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** Says what money a refused market buy had to have; empty for other refusals. */
function MarketBuyShortage({
  code,
  order,
}: {
  code: string;
  order: { side: string; amountKind: string; price: string };
}) {
  const { t } = useTranslation("orders");
  return code === "insufficient_funds" &&
    order.side === "buy" &&
    order.amountKind === "quantity" &&
    order.price === "" ? (
    <span className="text-muted-lt">{t("check.marketBuyShortage")}</span>
  ) : null;
}

function CheckPreview({
  state,
  order,
}: {
  state: CheckState;
  order: { side: string; amountKind: string; price: string };
}) {
  const { t } = useTranslation("orders");

  if (state.phase === "idle") {
    return null;
  }
  if (state.phase === "checking") {
    return (
      <div className="animate-pulse rounded-card border border-border bg-surface-2 px-3 py-2 text-xs text-muted-lt">
        {t("check.checking")}
      </div>
    );
  }
  if (state.phase === "error") {
    return (
      <div className="rounded-card border border-border bg-surface-2 px-3 py-2 text-xs text-muted-lt">
        {t("check.previewUnavailable")}
      </div>
    );
  }
  const { result } = state;
  const outcome = result.verdict;
  const presentation = {
    accept: {
      borderClass: "border-[var(--ok)] bg-[var(--ok-dim)]",
      textClass: "text-[var(--ok)]",
      headlineKey: "check.wouldPass",
    },
    review: {
      borderClass: "border-[var(--warn)] bg-[var(--warn-dim)]",
      textClass: "text-[var(--warn)]",
      headlineKey: "check.wouldReview",
    },
    reject: {
      borderClass: "border-[var(--danger)] bg-[var(--danger-dim)]",
      textClass: "text-[var(--danger)]",
      headlineKey: "check.wouldReject",
    },
  } as const;
  const { borderClass, textClass, headlineKey } = presentation[outcome];
  const wouldBlock = result.wouldBlock;
  let wouldBlockMessage = "";
  if (wouldBlock) {
    const { showsAccounts } = accountScope();
    if (wouldBlock.code === "account_blocked") {
      wouldBlockMessage = t(
        showsAccounts ? "check.accountBlocked" : "check.accountBlockedUnnamed",
        { account: wouldBlock.account },
      );
    } else if (wouldBlock.reason) {
      wouldBlockMessage = t(
        showsAccounts
          ? "check.wouldBlockReason"
          : "check.wouldBlockReasonUnnamed",
        { account: wouldBlock.account, reason: wouldBlock.reason },
      );
    } else {
      wouldBlockMessage = t(
        showsAccounts ? "check.wouldBlock" : "check.wouldBlockUnnamed",
        { account: wouldBlock.account },
      );
    }
  }

  return (
    <div
      className={[
        "rounded-card border px-3 py-2 flex flex-col gap-y-2 text-xs",
        borderClass,
      ].join(" ")}
    >
      <div className="flex items-center gap-2">
        <span className={`${textClass} font-medium`}>{t(headlineKey)}</span>
      </div>
      <CheckRejectList reasons={result.rejects} tone="danger" />
      {result.rejects.map(({ code }, i) => (
        <MarketBuyShortage key={i} code={code} order={order} />
      ))}
      {outcome === "review" && <ReviewMarkList marks={result.reviews} />}
      {result.wouldDisplayPrice !== "" && (
        <div className="text-muted-lt">
          {t("check.displayPrice", { price: result.wouldDisplayPrice })}
        </div>
      )}
      {wouldBlock && (
        <div className="text-[var(--danger)]">{wouldBlockMessage}</div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Submit Order dialog
// ---------------------------------------------------------------------------

/** Input fields that can be preseeded when cloning an order. */
interface OrderInitialValues {
  account: string;
  baseAsset: string;
  quoteAsset: string;
  side: string;
  amountKind: string;
  amountValue: string;
  price: string;
  venueConnection?: string;
  venueMode?: TradingMode;
}

function orderInitialValues(
  order: Order,
  venueConnection: string | undefined,
): OrderInitialValues {
  return {
    account: order.account,
    baseAsset: order.baseAsset,
    quoteAsset: order.quoteAsset,
    side: order.side,
    amountKind: order.amountKind,
    amountValue: order.amountValue,
    price: order.price === "0" ? "" : order.price,
    venueConnection,
  };
}

interface SubmitOrderDialogProps {
  open: boolean;
  onClose: () => void;
  onCreated: () => void;
  onOpenDetail: (externalId: string, banner?: DetailBanner) => void;
  accountSuggestions: string[];
  tradingSnapshot: TradingSnapshot | null;
  /** Pre-seed all input fields (clone path). */
  initialValues?: OrderInitialValues;
}

function SubmitOrderDialog({
  open,
  onClose,
  onCreated,
  onOpenDetail,
  accountSuggestions,
  tradingSnapshot,
  initialValues,
}: SubmitOrderDialogProps) {
  const { t } = useTranslation("orders");
  const { t: tt } = useTranslation("trading");
  const { t: tc } = useTranslation();
  const {
    checkOrder,
    submitOrder,
    fetchAccounts,
    fetchTradingDestinations,
    sendPaperOrder,
    sendLiveOrder,
  } = useOfficerApi();
  const can = useCan();
  const submitTabs = allowedSubmitTabs(can);
  const venueModes = allowedVenueModes(can);
  const canCheck = can("orders.check.post");
  const canListAccounts = can("accounts.list.get");
  const { showsAccounts } = accountScope();
  // While accounts are hidden the field is not rendered, so the default
  // account seeded here is what every request of this dialog carries.
  const initialAccount = accountScope().accountFor(
    initialValues?.account ?? "",
  );

  const [externalId, setExternalId] = useState("");
  const [account, setAccount] = useState(initialAccount);
  const [baseAsset, setBaseAsset] = useState(initialValues?.baseAsset ?? "");
  const [quoteAsset, setQuoteAsset] = useState(initialValues?.quoteAsset ?? "");
  const [side, setSide] = useState<string>(initialValues?.side ?? "");
  const [requestedAmountKind, setAmountKind] = useState<string>(
    initialValues?.amountKind ?? "",
  );
  const [amountValue, setAmountValue] = useState(
    initialValues?.amountValue ?? "",
  );
  const [price, setPrice] = useState(initialValues?.price ?? "");
  const [tab, setTab] = useState<SubmitTab | "">("");
  const [venueMode, setVenueMode] = useState<TradingMode | "">("");
  const [destinations, setDestinations] = useState<TradingDestination[]>([]);
  const [destinationsKey, setDestinationsKey] = useState("");
  const [destinationsLoading, setDestinationsLoading] = useState(false);
  const [destinationsError, setDestinationsError] = useState<string | null>(
    null,
  );
  const [selectedConnection, setSelectedConnection] = useState("");
  const [routeValue, setRouteValue] = useState("");
  const [dropCopyConfirmOpen, setDropCopyConfirmOpen] = useState(false);
  const [missingAccountConfirmOpen, setMissingAccountConfirmOpen] =
    useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [checkState, setCheckState] = useState<CheckState>({ phase: "idle" });
  const debouncedAccount = useDebouncedValue(
    account,
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  const baseAssetSuggestions = useAssetCodeSuggestions(baseAsset, open);
  const quoteAssetSuggestions = useAssetCodeSuggestions(quoteAsset, open);
  const [dialogAccountSuggestions, setDialogAccountSuggestions] = useState<
    string[]
  >([]);
  const checkAbortRef = useRef<AbortController | null>(null);
  const destinationsAbortRef = useRef<AbortController | null>(null);
  const submitAbortRef = useRef<AbortController | null>(null);
  const accountFieldRef = useRef<HTMLInputElement | null>(null);
  const baseAssetFieldRef = useRef<HTMLInputElement | null>(null);
  const firstTabRef = useRef<HTMLButtonElement | null>(null);

  const currentDestinationsKey =
    account !== "" && venueMode !== ""
      ? JSON.stringify([account, venueMode])
      : "";
  const destinationsAreCurrent =
    currentDestinationsKey !== "" && destinationsKey === currentDestinationsKey;
  const selectedDestination = destinationsAreCurrent
    ? destinations.find(
        (destination) => destination.connection === selectedConnection,
      )
    : undefined;
  const selectedDestinationIsSelectable =
    selectedDestination !== undefined &&
    selectedDestination.enabled &&
    selectedDestination.state !== "unavailable";
  // An existing quote amount must never be reinterpreted as base quantity.
  const venueAmountKind =
    requestedAmountKind === "volume" && !selectedDestination?.volumeOrders
      ? ""
      : requestedAmountKind || "quantity";
  const amountKind = tab === "venue" ? venueAmountKind : requestedAmountKind;
  // A provider named like an Object.prototype key has no venue options.
  const selectedVenueOptions =
    selectedDestination !== undefined &&
    Object.hasOwn(VENUE_ORDER_OPTIONS, selectedDestination.provider)
      ? VENUE_ORDER_OPTIONS[selectedDestination.provider]
      : undefined;
  const routeOptions =
    selectedVenueOptions?.options[price.trim() ? "limit" : "market"];
  const bitgetBuy =
    tab === "venue" &&
    selectedDestination?.provider === "bitget" &&
    side === "buy";
  const routeValid =
    (!bitgetBuy || price.trim() !== "") &&
    routeOptions !== undefined &&
    (routeOptions.length === 0 || routeOptions.includes(routeValue));
  const selectedProviderTitle = selectedDestination
    ? providerTitle(tradingSnapshot, selectedDestination.provider)
    : "";
  const selectableDestinations = destinationsAreCurrent
    ? destinations.filter(
        (destination) =>
          destination.enabled && destination.state !== "unavailable",
      )
    : [];

  useEffect(() => {
    return () => {
      destinationsAbortRef.current?.abort();
      submitAbortRef.current?.abort();
    };
  }, []);

  useEffect(() => {
    if (!showsAccounts || !canListAccounts || debouncedAccount === "") {
      return;
    }
    const controller = new AbortController();
    fetchAccounts(
      {
        code: debouncedAccount,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((accounts) => {
        if (!controller.signal.aborted) {
          setDialogAccountSuggestions(accounts.map((item) => item.code));
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setDialogAccountSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [canListAccounts, debouncedAccount, fetchAccounts, showsAccounts]);

  useEffect(() => {
    if (
      !open ||
      tab !== "venue" ||
      debouncedAccount === "" ||
      venueMode === ""
    ) {
      return;
    }
    destinationsAbortRef.current?.abort();
    const controller = new AbortController();
    destinationsAbortRef.current = controller;
    const requestKey = JSON.stringify([debouncedAccount, venueMode]);
    const clonedConnection =
      debouncedAccount === initialAccount &&
      (initialValues?.venueMode === undefined ||
        venueMode === initialValues.venueMode)
        ? initialValues?.venueConnection
        : undefined;
    // A changed account or mode invalidates the old target immediately.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setDestinationsKey(requestKey);
    setDestinations([]);
    setSelectedConnection("");
    setRouteValue("");
    setDestinationsError(null);
    setDestinationsLoading(true);
    fetchTradingDestinations(debouncedAccount, venueMode, controller.signal)
      .then((nextDestinations) => {
        if (controller.signal.aborted) {
          return;
        }
        const selectable = nextDestinations.filter(
          (destination) =>
            destination.enabled && destination.state !== "unavailable",
        );
        setDestinations(nextDestinations);
        setSelectedConnection(
          clonedConnection !== undefined
            ? nextDestinations.some(
                (destination) => destination.connection === clonedConnection,
              )
              ? clonedConnection
              : ""
            : selectable.length === 1
              ? selectable[0].connection
              : "",
        );
        setDestinationsLoading(false);
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) {
          return;
        }
        setDestinations([]);
        setDestinationsError(errMessage(err));
        setDestinationsLoading(false);
      });
    return () => {
      controller.abort();
      if (destinationsAbortRef.current === controller) {
        destinationsAbortRef.current = null;
      }
    };
  }, [
    debouncedAccount,
    fetchTradingDestinations,
    initialAccount,
    initialValues,
    open,
    tab,
    venueMode,
  ]);

  // Debounced live check: fires after the shared search interval.
  useEffect(() => {
    if (tab === "" || tab === "drop_copy" || !canCheck) {
      checkAbortRef.current?.abort();
      checkAbortRef.current = null;
      // Drop-copy still runs policies, but their rejects are intentionally not
      // an operator-facing verdict for this operation.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setCheckState({ phase: "idle" });
      return;
    }
    const accountT = account;
    const baseT = baseAsset;
    const quoteT = quoteAsset;
    const amountT = amountValue.trim();
    // Skip when required fields are absent.
    if (
      !accountT ||
      !baseT ||
      !quoteT ||
      !amountT ||
      !isDecimalString(amountT) ||
      !isDecimalString(price) ||
      !amountKind ||
      !side
    ) {
      // Reset to idle when the form is incomplete; intentional sync.
      setCheckState({ phase: "idle" });
      return;
    }
    // The previous verdict belongs to different inputs, even during debounce.
    setCheckState({ phase: "checking" });
    const timer = window.setTimeout(() => {
      checkAbortRef.current?.abort();
      const controller = new AbortController();
      checkAbortRef.current = controller;
      const body: Parameters<typeof checkOrder>[0] = {
        account: accountT,
        baseAsset: baseT,
        quoteAsset: quoteT,
        side: side as OrderSide,
        amountKind,
        amountValue: amountT,
      };
      if (price.trim()) {
        body.price = price.trim();
      }
      checkOrder(body, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted) {
            setCheckState({ phase: "done", result: res });
          }
        })
        .catch((err: unknown) => {
          if (controller.signal.aborted) {
            return;
          }
          if (err instanceof DOMException && err.name === "AbortError") {
            return;
          }
          setCheckState({ phase: "error", message: errMessage(err) });
        });
    }, DEFAULT_SEARCH_DEBOUNCE_MS);
    return () => {
      window.clearTimeout(timer);
      checkAbortRef.current?.abort();
    };
  }, [
    canCheck,
    checkOrder,
    account,
    baseAsset,
    quoteAsset,
    side,
    amountKind,
    amountValue,
    price,
    tab,
  ]);

  // Reseed from initialValues whenever the dialog opens (clone path).
  useEffect(() => {
    if (open) {
      const storedTab = readStoredPreference(SUBMIT_TAB_PREFERENCE);
      const clonedVenue = initialValues?.venueConnection !== undefined;
      const preferredTab = clonedVenue
        ? "venue"
        : isSubmitTab(storedTab)
          ? storedTab
          : "";
      // A preferred mode the host denies falls to the first permitted one.
      const restoredTab =
        preferredTab === "" || submitTabs.includes(preferredTab)
          ? preferredTab
          : submitTabs[0];
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setAccount(initialAccount);
      setBaseAsset(initialValues?.baseAsset ?? "");
      setQuoteAsset(initialValues?.quoteAsset ?? "");
      setExternalId("");
      setSide(initialValues?.side ?? "");
      setAmountKind(initialValues?.amountKind ?? "");
      setAmountValue(initialValues?.amountValue ?? "");
      setPrice(initialValues?.price ?? "");
      setTab(restoredTab);
      const storedMode = readStoredPreference(VENUE_MODE_PREFERENCE);
      const preferredMode = clonedVenue
        ? (initialValues.venueMode ?? "")
        : storedMode === "paper" || storedMode === "live"
          ? storedMode
          : "";
      // A mode the host denies is never preselected; the operator picks one
      // of the permitted modes, as when no mode was ever chosen.
      setVenueMode(
        preferredMode !== "" && !venueModes.includes(preferredMode)
          ? ""
          : preferredMode,
      );
      setDropCopyConfirmOpen(false);
      setBusy(false);
      setError(null);
      setCheckState({ phase: "idle" });
      checkAbortRef.current?.abort();
      checkAbortRef.current = null;
      submitAbortRef.current?.abort();
      submitAbortRef.current = null;
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  function reset() {
    setAccount(initialAccount);
    setBaseAsset(initialValues?.baseAsset ?? "");
    setQuoteAsset(initialValues?.quoteAsset ?? "");
    setExternalId("");
    setSide(initialValues?.side ?? "");
    setAmountKind(initialValues?.amountKind ?? "");
    setAmountValue(initialValues?.amountValue ?? "");
    setPrice(initialValues?.price ?? "");
    setDestinations([]);
    setDestinationsKey("");
    setDestinationsLoading(false);
    setDestinationsError(null);
    setSelectedConnection("");
    setRouteValue("");
    setDropCopyConfirmOpen(false);
    setMissingAccountConfirmOpen(false);
    setBusy(false);
    setError(null);
    setCheckState({ phase: "idle" });
    checkAbortRef.current?.abort();
    checkAbortRef.current = null;
    submitAbortRef.current?.abort();
    submitAbortRef.current = null;
  }

  function handleClose() {
    reset();
    onClose();
  }

  function changeAccount(value: string) {
    setAccount(value);
  }

  function changeVenueMode(mode: TradingMode) {
    setVenueMode(mode);
    writeStoredPreference(VENUE_MODE_PREFERENCE, mode);
  }

  function changeTab(next: string) {
    if (!isSubmitTab(next)) {
      throw new Error(`Unknown submit tab: ${next}`);
    }
    setTab(next);
    writeStoredPreference(SUBMIT_TAB_PREFERENCE, next);
  }

  function refreshAfterSubmitDecodeFailure(err: unknown, signal: AbortSignal) {
    if (
      !signal.aborted &&
      err instanceof ApiError &&
      err.code === "internal" &&
      err.status === undefined
    ) {
      // The API may have recorded the order before response decoding failed.
      onCreated();
    }
  }

  async function sendToSelectedVenue() {
    if (
      !account ||
      !baseAsset ||
      !quoteAsset ||
      !amountValue.trim() ||
      !isDecimalString(amountValue) ||
      !isDecimalString(price) ||
      !venueAmountKind ||
      venueMode === "" ||
      selectedDestination === undefined ||
      !selectedDestinationIsSelectable ||
      selectedVenueOptions === undefined ||
      routeOptions === undefined ||
      !routeValid
    ) {
      return;
    }
    setBusy(true);
    setError(null);
    submitAbortRef.current?.abort();
    const controller = new AbortController();
    submitAbortRef.current = controller;
    try {
      const submissionID = externalId;
      const send = venueMode === "live" ? sendLiveOrder : sendPaperOrder;
      const result = await send(
        {
          ...(submissionID ? { id: submissionID } : {}),
          account,
          baseAsset,
          quoteAsset,
          side: side as OrderSide,
          amountKind: venueAmountKind,
          amountValue: amountValue.trim(),
          ...(price.trim() ? { price: price.trim() } : {}),
          destination: {
            connection: selectedDestination.connection,
            venueAccount: selectedDestination.venueAccount,
            route:
              routeOptions.length > 0
                ? { [selectedVenueOptions.routeKey]: routeValue }
                : {},
          },
        },
        controller.signal,
      );
      if (controller.signal.aborted) {
        return;
      }
      let banner: DetailBanner;
      switch (result.verdict) {
        case "review":
          banner = {
            tone: "warn",
            text: t("addOrder.dialog.venue.awaitingReview"),
          };
          break;
        case "reject":
          banner = {
            tone: "danger",
            text: t("addOrder.dialog.venue.preTradeRejected"),
          };
          break;
        case "accept":
          banner = venueSendBanner(
            t,
            result.venueSend,
            selectedProviderTitle,
            t(`addOrder.dialog.venue.modeValues.${venueMode}`),
          );
          break;
        default:
          throw new ApiError("Missing trading decision verdict", "internal");
      }
      if (result.alertFailure) {
        banner = {
          tone: "warn",
          text: `${banner.text} ${alertFailureMessage(t, result.alertFailure)}`,
        };
      }
      onCreated();
      reset();
      onClose();
      onOpenDetail(result.id, banner);
    } catch (err) {
      refreshAfterSubmitDecodeFailure(err, controller.signal);
      setError(
        mutationErrorMessage(
          err,
          (message) => t("addOrder.dialog.venue.networkError", { message }),
          (status, code) =>
            (status >= 400 && status < 500) ||
            (status === 502 && code === "upstream"),
        ),
      );
    } finally {
      if (submitAbortRef.current === controller) {
        submitAbortRef.current = null;
      }
      setBusy(false);
    }
  }

  async function submit(missingAccount: MissingAccountPolicy = "reject") {
    if (
      !account ||
      !baseAsset ||
      !quoteAsset ||
      !amountValue.trim() ||
      !isDecimalString(amountValue)
    ) {
      setError(t("addOrder.dialog.validationError"));
      return;
    }
    if (!amountKind) {
      setError(t("addOrder.dialog.amountKindRequired"));
      return;
    }
    if (!side) {
      setError(t("addOrder.dialog.sideRequired"));
      return;
    }
    if (tab !== "immediate" && tab !== "drop_copy" && tab !== "hold") {
      setError(t("addOrder.dialog.submitModeRequired"));
      return;
    }
    if (
      !isDecimalString(price) ||
      ((tab === "drop_copy" || tab === "immediate") && price.trim() === "")
    ) {
      setError(
        t(
          tab === "drop_copy"
            ? "addOrder.dialog.dropCopyPriceRequired"
            : tab === "immediate"
              ? "addOrder.dialog.immediatePriceRequired"
              : "addOrder.dialog.validationError",
        ),
      );
      return;
    }
    setBusy(true);
    setError(null);
    submitAbortRef.current?.abort();
    const controller = new AbortController();
    submitAbortRef.current = controller;
    try {
      const submissionID = externalId;
      const commonBody = {
        account,
        baseAsset,
        quoteAsset,
        side: side as OrderSide,
        amountKind,
        amountValue: amountValue.trim(),
        ...(price.trim() ? { price: price.trim() } : {}),
      };
      const body: Parameters<typeof submitOrder>[0] = {
        ...commonBody,
        ...(submissionID ? { id: submissionID } : {}),
        mode: tab,
      };
      // Drop-copy reports a fact that already happened, so its endpoint only
      // accepts "create" for an unknown account; "reject" is a 400 there.
      const effectiveMissingAccount: MissingAccountPolicy =
        tab === "drop_copy" ? "create" : missingAccount;
      const result = await submitOrder(
        body,
        effectiveMissingAccount,
        controller.signal,
      );
      if (controller.signal.aborted) {
        return;
      }
      const alertFailure = result.approval?.alertFailure;
      const warning = alertFailure ? alertFailureMessage(t, alertFailure) : "";
      const verdict = result.approval?.verdict;
      let banner: DetailBanner | undefined;
      switch (verdict) {
        case "reject":
          banner = {
            tone: "danger",
            text: [t("addOrder.preTradeRejected"), warning]
              .filter(Boolean)
              .join(" "),
          };
          break;
        case "review":
          banner = {
            text: warning
              ? t("addOrder.addedAwaitingReviewWithWarning", { warning })
              : t("addOrder.addedAwaitingReview"),
            tone: "warn",
          };
          break;
        case "accept":
        case undefined:
          if (warning) {
            banner = { text: warning, tone: "warn" };
          }
          break;
        default:
          throw new ApiError(
            `Unexpected submit verdict ${JSON.stringify(verdict)}`,
            "internal",
          );
      }
      onCreated();
      reset();
      onClose();
      onOpenDetail(result.id, banner);
    } catch (err) {
      if (controller.signal.aborted) {
        return;
      }
      if (
        missingAccount === "reject" &&
        tab !== "drop_copy" &&
        err instanceof ApiError &&
        err.code === "account_missing"
      ) {
        setMissingAccountConfirmOpen(true);
        return;
      }
      refreshAfterSubmitDecodeFailure(err, controller.signal);
      setError(errMessage(err));
    } finally {
      if (submitAbortRef.current === controller) {
        submitAbortRef.current = null;
      }
      setBusy(false);
    }
  }

  function requestSubmit() {
    if (tab === "venue") {
      void sendToSelectedVenue();
      return;
    }
    if (tab === "drop_copy") {
      setDropCopyConfirmOpen(true);
      return;
    }
    void submit();
  }

  // Every required choice must be made before the order can be submitted; the
  // button stays disabled until then so nothing slips through without a mode.
  // Immediate books its fill at the order's own price; drop-copy needs a limit
  // price because the engine cannot value a market order that already executed.
  const priceRequired = bitgetBuy || tab === "drop_copy" || tab === "immediate";
  const commonFieldsValid =
    account !== "" &&
    baseAsset !== "" &&
    quoteAsset !== "" &&
    amountValue.trim() !== "" &&
    isDecimalString(amountValue) &&
    isDecimalString(price) &&
    (!priceRequired || price.trim() !== "") &&
    side !== "";
  const canSubmit =
    tab === "venue"
      ? commonFieldsValid &&
        venueAmountKind !== "" &&
        venueMode !== "" &&
        selectedDestinationIsSelectable &&
        routeValid
      : commonFieldsValid && amountKind !== "" && tab !== "";

  const fields = (
    <div className="flex flex-col gap-y-4">
      <div className="flex items-start justify-between gap-3">
        <p className="text-[0.6875rem] text-muted">
          {tab === "immediate"
            ? t("addOrder.dialog.submitModeImmediateHelp")
            : tab === "drop_copy"
              ? t("addOrder.dialog.submitModeDropCopyHelp")
              : tab === "venue"
                ? t("addOrder.dialog.submitModeVenueHelp")
                : t("addOrder.dialog.submitModeHoldHelp")}
        </p>
        <a
          href="/docs"
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex shrink-0 items-center gap-1 text-[0.6875rem] font-medium text-muted-lt underline-offset-2 hover:text-accent hover:underline"
        >
          {t("addOrder.dialog.openApi")}
          <ExternalLink className="h-3 w-3" />
        </a>
      </div>
      <div className="flex flex-col gap-y-1.5">
        <Label htmlFor="so-external-id">
          {t("addOrder.dialog.externalId")}
        </Label>
        <ClearableInput
          trim={true}
          id="so-external-id"
          value={externalId}
          spellCheck={false}
          placeholder={t("addOrder.dialog.externalIdPlaceholder")}
          onValueChange={(next) => setExternalId(next)}
          disabled={busy}
          onClear={() => setExternalId("")}
          clearLabel={tc("filters.clearField")}
        />
        <p className="text-[0.6875rem] text-muted">
          {t("addOrder.dialog.externalIdHint")}
        </p>
      </div>
      {showsAccounts && (
        <div className="flex flex-col gap-y-1.5">
          <Label htmlFor="so-account">{t("addOrder.dialog.account")}</Label>
          <Autocomplete
            trim={true}
            ref={accountFieldRef}
            id="so-account"
            value={account}
            onChange={changeAccount}
            suggestions={
              debouncedAccount === ""
                ? []
                : dialogAccountSuggestions.length > 0
                  ? dialogAccountSuggestions
                  : accountSuggestions
            }
            placeholder={t("addOrder.dialog.accountPlaceholder")}
            disabled={busy}
            onClear={() => changeAccount("")}
            clearLabel={tc("filters.clearField")}
          />
        </div>
      )}
      {tab === "venue" && (
        <div className="flex flex-col gap-y-4">
          <div className="flex flex-col gap-y-1.5">
            <Label className="block">{t("addOrder.dialog.venue.mode")}</Label>
            <Segmented
              options={venueModes.map((mode) => ({
                value: mode,
                label: tt(`mode.${mode}`),
              }))}
              value={venueMode}
              onChange={(value) => changeVenueMode(value as TradingMode)}
              ariaLabel={t("addOrder.dialog.venue.mode")}
              disabled={busy}
            />
          </div>

          {debouncedAccount !== "" &&
            debouncedAccount === account &&
            venueMode !== "" && (
              <div className="flex flex-col gap-y-2">
                <Label htmlFor="so-target">
                  {t("addOrder.dialog.venue.target")}
                </Label>
                {destinationsAreCurrent && destinationsLoading && (
                  <p className="text-xs text-muted-lt">
                    {t("addOrder.dialog.venue.loadingTargets")}
                  </p>
                )}
                {destinationsAreCurrent && destinationsError && (
                  <p className="text-xs text-[var(--danger)]">
                    {destinationsError}
                  </p>
                )}
                {destinationsAreCurrent &&
                  !destinationsLoading &&
                  !destinationsError &&
                  destinations.length > 0 && (
                    <Select
                      value={selectedConnection}
                      onValueChange={(value) => {
                        setSelectedConnection(value);
                        setRouteValue("");
                      }}
                      disabled={busy}
                    >
                      <SelectTrigger
                        id="so-target"
                        className="h-9 w-full text-sm"
                      >
                        <SelectValue
                          placeholder={t("addOrder.dialog.venue.chooseTarget")}
                        />
                      </SelectTrigger>
                      <SelectContent>
                        {destinations.map((destination) => {
                          const selectable =
                            destination.enabled &&
                            destination.state !== "unavailable";
                          const destinationProviderTitle = providerTitle(
                            tradingSnapshot,
                            destination.provider,
                          );
                          return (
                            <SelectItem
                              key={destination.connection}
                              value={destination.connection}
                              disabled={!selectable}
                            >
                              {destination.label} · {destinationProviderTitle}
                              {destination.venueAccount !== "" && (
                                <> · {destination.venueAccount}</>
                              )}
                              {!selectable && (
                                <>
                                  {" "}
                                  -{" "}
                                  {!destination.enabled
                                    ? t("addOrder.dialog.venue.disabled")
                                    : t("addOrder.dialog.venue.unavailable", {
                                        error: destination.error,
                                      })}
                                </>
                              )}
                              {selectable &&
                                destination.state === "degraded" && (
                                  <>
                                    {" "}
                                    -{" "}
                                    {t("addOrder.dialog.venue.degraded", {
                                      error: destination.error,
                                    })}
                                  </>
                                )}
                            </SelectItem>
                          );
                        })}
                      </SelectContent>
                    </Select>
                  )}
                {destinationsAreCurrent &&
                  !destinationsLoading &&
                  !destinationsError &&
                  selectableDestinations.length === 0 && (
                    <div className="flex flex-col gap-y-1 text-xs text-muted-lt">
                      <p>
                        {t(
                          showsAccounts
                            ? "addOrder.dialog.venue.noTargets"
                            : "addOrder.dialog.venue.noTargetsUnnamed",
                          {
                            mode: t(
                              `addOrder.dialog.venue.modeValues.${venueMode}`,
                            ),
                            account,
                          },
                        )}
                      </p>
                      <Link
                        to="/trading-connections"
                        className="font-medium text-accent underline-offset-2 hover:underline"
                      >
                        {tc("actions.setUpTradingConnection")}
                      </Link>
                    </div>
                  )}
              </div>
            )}

          {selectedDestinationIsSelectable &&
            selectedVenueOptions !== undefined &&
            routeOptions !== undefined &&
            routeOptions.length > 0 && (
              <div className="flex flex-col gap-y-1.5">
                <Label
                  htmlFor={ROUTE_FIELDS[selectedVenueOptions.routeKey].inputId}
                >
                  {t(ROUTE_FIELDS[selectedVenueOptions.routeKey].labelKey)}
                </Label>
                <Select
                  value={routeValid ? routeValue : ""}
                  onValueChange={setRouteValue}
                  required
                  disabled={busy}
                >
                  <SelectTrigger
                    id={ROUTE_FIELDS[selectedVenueOptions.routeKey].inputId}
                    className="h-9 w-full text-sm"
                  >
                    <SelectValue
                      placeholder={t(
                        ROUTE_FIELDS[selectedVenueOptions.routeKey]
                          .placeholderKey,
                      )}
                    />
                  </SelectTrigger>
                  <SelectContent>
                    {routeOptions.map((value) => (
                      <SelectItem key={value} value={value}>
                        {t(
                          `${ROUTE_FIELDS[selectedVenueOptions.routeKey].optionKeyPrefix}.${value.toLowerCase()}`,
                        )}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {selectedVenueOptions.docsUrl !== undefined && (
                  <a
                    href={selectedVenueOptions.docsUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex items-center gap-1 text-[0.6875rem] font-medium text-muted-lt underline-offset-2 hover:text-accent hover:underline"
                  >
                    {t(
                      ROUTE_FIELDS[selectedVenueOptions.routeKey].docsLabelKey,
                    )}
                    <ExternalLink className="h-3 w-3" />
                  </a>
                )}
              </div>
            )}

          {selectedDestinationIsSelectable &&
            selectedVenueOptions === undefined && (
              <p className="text-xs text-[var(--danger)]">
                {t("addOrder.dialog.venue.unsupportedProvider", {
                  provider: selectedDestination?.provider,
                })}
              </p>
            )}
        </div>
      )}
      <div className="grid grid-cols-2 gap-3">
        <div className="flex flex-col gap-y-1.5">
          <Label htmlFor="so-base">{t("addOrder.dialog.baseAsset")}</Label>
          <Autocomplete
            trim={true}
            ref={baseAssetFieldRef}
            id="so-base"
            value={baseAsset}
            onChange={setBaseAsset}
            suggestions={baseAssetSuggestions.codes}
            placeholder={t("addOrder.dialog.baseAssetPlaceholder")}
            disabled={busy}
            onClear={() => setBaseAsset("")}
            clearLabel={tc("filters.clearField")}
          />
        </div>
        <div className="flex flex-col gap-y-1.5">
          <Label htmlFor="so-quote">{t("addOrder.dialog.quoteAsset")}</Label>
          <Autocomplete
            trim={true}
            id="so-quote"
            value={quoteAsset}
            onChange={setQuoteAsset}
            suggestions={quoteAssetSuggestions.codes}
            placeholder={t("addOrder.dialog.quoteAssetPlaceholder")}
            disabled={busy}
            onClear={() => setQuoteAsset("")}
            clearLabel={tc("filters.clearField")}
          />
        </div>
      </div>
      <div className="flex flex-col gap-y-1.5">
        <Label className="block">{t("addOrder.dialog.side")}</Label>
        <Segmented
          options={[
            { value: "buy", label: t("addOrder.dialog.sideOptions.buy") },
            { value: "sell", label: t("addOrder.dialog.sideOptions.sell") },
          ]}
          value={side}
          onChange={setSide}
          ariaLabel={t("addOrder.dialog.side")}
          disabled={busy}
        />
      </div>
      <div className="flex flex-col gap-y-1.5">
        <Label htmlFor="so-amount">{t("addOrder.dialog.amount")}</Label>
        <div className="flex gap-2">
          <Segmented
            options={[
              {
                value: "quantity",
                label: t("addOrder.dialog.amountKindOptions.quantity"),
              },
              {
                value: "volume",
                label: t("addOrder.dialog.amountKindOptions.volume"),
                disabled: tab === "venue" && !selectedDestination?.volumeOrders,
              },
            ]}
            value={amountKind}
            onChange={setAmountKind}
            ariaLabel={t("addOrder.dialog.amountKind")}
            disabled={busy}
          />
          <NumberStepper
            id="so-amount"
            value={amountValue}
            onChange={setAmountValue}
            placeholder={t("addOrder.dialog.amountPlaceholder")}
            disabled={busy}
            valueType="quantity"
            className="flex-1"
            onClear={() => setAmountValue("")}
            clearLabel={tc("filters.clearField")}
          />
        </div>
        {tab === "venue" && !selectedDestination?.volumeOrders && (
          <p className="text-[0.6875rem] text-muted">
            {t(
              selectedDestination
                ? "addOrder.dialog.venue.quantityHint"
                : "addOrder.dialog.venue.volumeNeedsTarget",
            )}
          </p>
        )}
      </div>
      <div className="flex flex-col gap-y-1.5">
        <Label htmlFor="so-price">
          {t(
            tab === "drop_copy"
              ? "addOrder.dialog.limitPriceDropCopy"
              : tab === "immediate"
                ? "addOrder.dialog.limitPriceImmediate"
                : "addOrder.dialog.limitPrice",
          )}
        </Label>
        <NumberStepper
          id="so-price"
          value={price}
          onChange={setPrice}
          placeholder={t(
            priceRequired
              ? "addOrder.dialog.limitPriceDropCopyPlaceholder"
              : "addOrder.dialog.limitPricePlaceholder",
          )}
          disabled={busy}
          valueType="price"
          onClear={() => setPrice("")}
          clearLabel={tc("filters.clearField")}
        />
        {!priceRequired &&
          side === "buy" &&
          amountKind === "quantity" &&
          price === "" && (
            <p className="text-xs text-muted">
              {t("addOrder.dialog.marketBuyHint")}
            </p>
          )}
        {priceRequired && (
          <p className="text-xs text-muted">
            {t(
              tab === "drop_copy"
                ? "addOrder.dialog.limitPriceDropCopyHint"
                : bitgetBuy
                  ? "addOrder.dialog.limitPriceBitgetHint"
                  : "addOrder.dialog.limitPriceImmediateHint",
            )}
          </p>
        )}
      </div>

      {tab !== "drop_copy" && canCheck && (
        <CheckPreview state={checkState} order={{ side, price, amountKind }} />
      )}
    </div>
  );

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!v && !(tab === "venue" && busy)) handleClose();
      }}
    >
      <DialogContent
        className="max-w-3xl"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          if (tab === "") {
            firstTabRef.current?.focus();
          } else if (showsAccounts) {
            accountFieldRef.current?.focus();
          } else {
            baseAssetFieldRef.current?.focus();
          }
        }}
      >
        <DialogHeader>
          <DialogTitle>{t("addOrder.dialog.title")}</DialogTitle>
          <DialogDescription>
            {t(
              tab === "venue"
                ? "addOrder.dialog.venue.description"
                : "addOrder.dialog.description",
            )}
          </DialogDescription>
        </DialogHeader>

        <Tabs value={tab} onValueChange={changeTab} activationMode="manual">
          <div className="flex items-center justify-between gap-2">
            <TabsList aria-label={t("addOrder.dialog.submitMode")}>
              {submitTabs.includes("immediate") && (
                <TabsTrigger
                  ref={submitTabs[0] === "immediate" ? firstTabRef : undefined}
                  value="immediate"
                  disabled={busy}
                >
                  {t("addOrder.dialog.submitModeImmediate")}
                </TabsTrigger>
              )}
              {submitTabs.includes("hold") && (
                <TabsTrigger
                  ref={submitTabs[0] === "hold" ? firstTabRef : undefined}
                  value="hold"
                  disabled={busy}
                >
                  {t("addOrder.dialog.submitModeHold")}
                </TabsTrigger>
              )}
              {submitTabs.includes("venue") && (
                <TabsTrigger
                  ref={submitTabs[0] === "venue" ? firstTabRef : undefined}
                  value="venue"
                  disabled={busy}
                >
                  {t("addOrder.dialog.venue.sendToVenue")}
                </TabsTrigger>
              )}
              {submitTabs.includes("drop_copy") && (
                <TabsTrigger
                  ref={submitTabs[0] === "drop_copy" ? firstTabRef : undefined}
                  value="drop_copy"
                  disabled={busy}
                >
                  {t("addOrder.dialog.submitModeDropCopy")}
                </TabsTrigger>
              )}
            </TabsList>
            {/* Only the venue mode sends anywhere; the guide is about trying
                it on a paper account first. */}
            {tab === "venue" && <VideoGuideButton video="paperTradingFirst" />}
          </div>
          {tab === "" && (
            <p className="mt-4 text-xs text-muted">
              {t("addOrder.dialog.submitModeRequired")}
            </p>
          )}
          {submitTabs.map((value) => (
            <TabsContent key={value} value={value} className="mt-4">
              {fields}
            </TabsContent>
          ))}
        </Tabs>
        <div className="flex flex-col gap-y-4">
          {error && (
            <ErrorBanner message={error} onDismiss={() => setError(null)} />
          )}

          <DialogFooter>
            <Button
              variant="outline"
              size="sm"
              onClick={handleClose}
              disabled={busy}
            >
              {tc("actions.cancel")}
            </Button>
            <Button
              variant={
                tab === "venue" && venueMode === "live" ? "danger" : "default"
              }
              size="sm"
              onClick={requestSubmit}
              disabled={busy || !canSubmit}
            >
              {tab === "venue"
                ? t(
                    venueMode === "paper"
                      ? "addOrder.dialog.venue.submitPaper"
                      : venueMode === "live"
                        ? "addOrder.dialog.venue.submitLive"
                        : "addOrder.dialog.venue.submit",
                  )
                : busy
                  ? t("addOrder.dialog.submitBusy")
                  : tab === "drop_copy"
                    ? t("addOrder.dialog.submitDropCopy")
                    : t("addOrder.dialog.submit")}
            </Button>
          </DialogFooter>
        </div>
      </DialogContent>
      <ConfirmDialog
        open={dropCopyConfirmOpen}
        onOpenChange={setDropCopyConfirmOpen}
        title={t("addOrder.dialog.dropCopyConfirmTitle")}
        description={t("addOrder.dialog.dropCopyConfirmDescription")}
        confirmLabel={t("addOrder.dialog.submitDropCopy")}
        busy={busy}
        onConfirm={() => {
          setDropCopyConfirmOpen(false);
          void submit();
        }}
      />
      <AlertDialog
        open={missingAccountConfirmOpen}
        onOpenChange={setMissingAccountConfirmOpen}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("addOrder.dialog.missingAccountConfirmTitle")}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t("addOrder.dialog.missingAccountConfirmDescription", {
                account,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>
              {tc("actions.cancel")}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={busy}
              onClick={() => {
                setMissingAccountConfirmOpen(false);
                void submit("create");
              }}
            >
              {t("addOrder.dialog.missingAccountConfirmAction")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Execution Report dialog
// ---------------------------------------------------------------------------

/** Input fields that can be preseeded when cloning an execution report. */
interface ExecReportInitialValues {
  status?: ExecReportOrderStatus;
  quantity: string;
  price: string;
  lockPrice: string;
  commission?: Commission;
  /** Order's current remaining-open quantity. Absent for a trades-table clone
   * that carries no order detail. */
  leaves?: string;
  leavesQuantity?: string;
}

type CommissionMode = "none" | "fee" | "rebate";

const EXEC_REPORT_STATUS_OPTIONS = [
  "submitted",
  "accepted",
  "rejected",
  "committed",
  "rolled_back",
  "filled",
  "partially_filled",
  "cancelled",
] as const;

type ExecReportOrderStatus = (typeof EXEC_REPORT_STATUS_OPTIONS)[number];

/** Statuses that settle a fill through the engine and need fill fields. */
const EXEC_REPORT_FILL_STATUSES = new Set<ExecReportOrderStatus>([
  "filled",
  "partially_filled",
]);

// Only a fill status accepts a fill; every other status refuses the pair, so
// showing the fields there would build a report the API rejects.
function execReportShowsFillFields(status: ExecReportOrderStatus): boolean {
  return EXEC_REPORT_FILL_STATUSES.has(status);
}

function asExecReportOrderStatus(
  value: string | undefined,
): ExecReportOrderStatus | undefined {
  return EXEC_REPORT_STATUS_OPTIONS.includes(value as ExecReportOrderStatus)
    ? (value as ExecReportOrderStatus)
    : undefined;
}

function remainingLeavesFromHistory(
  order: Order,
  events: OrderEvent[],
): string {
  if (order.amountKind !== "quantity") {
    return "";
  }
  let remaining = order.amountValue;
  for (const event of events) {
    if (event.type !== "fill" || !event.fillQuantity) {
      continue;
    }
    const next = subtractDecimalStrings(remaining, event.fillQuantity);
    if (next === null) {
      return "";
    }
    remaining = next;
  }
  return remaining;
}

function execReportInitialValuesFromOrder(
  order: Order,
  events: OrderEvent[] = [],
): ExecReportInitialValues {
  const lockPrice = order.displayPrice;
  const leaves =
    order.leavesQuantity || remainingLeavesFromHistory(order, events);
  return {
    quantity: leaves,
    price: lockPrice,
    lockPrice,
    leaves,
  };
}

function commissionModeFor(amount: string | undefined): CommissionMode {
  if (amount === undefined || amount.trim() === "") {
    return "none";
  }
  return amount.trim().startsWith("-") ? "rebate" : "fee";
}

function commissionMagnitude(amount: string | undefined): string {
  return amount?.trim().replace(/^[+-]/, "") ?? "";
}

interface ExecReportDialogProps {
  orderExternalId: string | null;
  onClose: () => void;
  onSubmitted: (update: ExecReportSubmittedUpdate) => void;
  /** Pre-seed all input fields (clone path). */
  initialValues?: ExecReportInitialValues;
}

interface ExecReportSubmittedUpdate {
  orderExternalId: string;
}

/** Field values for a given status. Leaves is never auto-filled on status change. */
function execReportFieldsForStatus(
  status: ExecReportOrderStatus,
  initialValues: ExecReportInitialValues | undefined,
): {
  quantity: string;
  price: string;
  leavesQuantity: string;
  lockPrice: string;
} {
  // Leaves are recorded for every status, so a cloned value survives a status
  // the fill fields cannot follow.
  const leavesQuantity = initialValues?.leavesQuantity ?? "";
  if (execReportShowsFillFields(status)) {
    return {
      quantity: initialValues?.quantity ?? "",
      price: initialValues?.price ?? "",
      leavesQuantity,
      lockPrice: initialValues?.lockPrice ?? "",
    };
  }
  return { quantity: "", price: "", leavesQuantity, lockPrice: "" };
}

function ExecReportInfoButton({
  ariaLabel,
  title,
  body,
}: {
  ariaLabel: string;
  title: string;
  body: string;
}) {
  return (
    <Dialog>
      <DialogTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label={ariaLabel}
          title={ariaLabel}
          className="h-6 w-6 shrink-0"
        >
          <Info className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      </DialogTrigger>
      <DialogContent className="max-w-sm">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{body}</DialogDescription>
        </DialogHeader>
      </DialogContent>
    </Dialog>
  );
}

function ExecReportDialog({
  orderExternalId,
  onClose,
  onSubmitted,
  initialValues,
}: ExecReportDialogProps) {
  const { t } = useTranslation("orders");
  const { t: tc } = useTranslation();
  const { submitExecutionReport } = useOfficerApi();
  const { showsAccounts } = accountScope();
  const statusTriggerRef = useRef<HTMLButtonElement | null>(null);

  const initialStatus = initialValues?.status ?? "filled";
  const initialFields = execReportFieldsForStatus(initialStatus, initialValues);
  const [quantity, setQuantity] = useState(initialFields.quantity);
  const [price, setPrice] = useState(initialFields.price);
  const [leavesQuantity, setLeavesQuantity] = useState(
    initialFields.leavesQuantity,
  );
  const [lockPrice, setLockPrice] = useState(initialFields.lockPrice);
  const [commissionAmount, setCommissionAmount] = useState(
    commissionMagnitude(initialValues?.commission?.amount),
  );
  const [commissionCurrency, setCommissionCurrency] = useState(
    initialValues?.commission?.currency ?? "",
  );
  const [commissionMode, setCommissionMode] = useState<CommissionMode>(() =>
    commissionModeFor(initialValues?.commission?.amount),
  );
  const [status, setStatus] = useState<ExecReportOrderStatus>(initialStatus);
  const [force, setForce] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState(false);
  const [reportId, setReportId] = useState("");
  const [blocks, setBlocks] = useState<ExecutionBlock[]>([]);
  const commissionCurrencySuggestions = useAssetCodeSuggestions(
    commissionCurrency,
    commissionMode !== "none",
  );

  const showFillFields = execReportShowsFillFields(status);
  const requiresLeaves = showFillFields;

  function resetEconomicsFields(nextInitialValues?: ExecReportInitialValues) {
    setCommissionMode(commissionModeFor(nextInitialValues?.commission?.amount));
    setCommissionAmount(
      commissionMagnitude(nextInitialValues?.commission?.amount),
    );
    setCommissionCurrency(nextInitialValues?.commission?.currency ?? "");
  }

  function applyStatus(next: ExecReportOrderStatus) {
    const wasShowingFillFields = showFillFields;
    const nextShowsFillFields = execReportShowsFillFields(next);
    setStatus(next);
    if (wasShowingFillFields !== nextShowsFillFields) {
      const fields = nextShowsFillFields
        ? execReportFieldsForStatus(next, initialValues)
        : execReportFieldsForStatus(next, undefined);
      setQuantity(fields.quantity);
      setPrice(fields.price);
      setLockPrice(fields.lockPrice);
    }
  }

  // Reseed from initialValues whenever the dialog opens (clone path).
  useEffect(() => {
    if (orderExternalId !== null) {
      const nextStatus = initialValues?.status ?? "filled";
      const fields = execReportFieldsForStatus(nextStatus, initialValues);
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setStatus(nextStatus);
      setQuantity(fields.quantity);
      setPrice(fields.price);
      setLeavesQuantity(fields.leavesQuantity);
      setLockPrice(fields.lockPrice);
      resetEconomicsFields(initialValues);
      setForce(false);
      setBusy(false);
      setError(null);
      setDone(false);
      setReportId("");
      setBlocks([]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [orderExternalId]);

  function reset() {
    const nextStatus = initialValues?.status ?? "filled";
    const fields = execReportFieldsForStatus(nextStatus, initialValues);
    setStatus(nextStatus);
    setQuantity(fields.quantity);
    setPrice(fields.price);
    setLeavesQuantity(fields.leavesQuantity);
    setLockPrice(fields.lockPrice);
    resetEconomicsFields(initialValues);
    setForce(false);
    setBusy(false);
    setError(null);
    setDone(false);
    setReportId("");
    setBlocks([]);
  }

  function handleClose() {
    reset();
    onClose();
  }

  function calculateLeavesQuantity() {
    const result = subtractDecimalStrings(
      initialValues?.leaves ?? "",
      showFillFields ? quantity : "0",
    );
    if (result !== null) {
      setLeavesQuantity(result);
    }
  }

  const canCalculateLeaves =
    !busy &&
    (initialValues?.leaves ?? "").trim() !== "" &&
    (!showFillFields ||
      (quantity !== "" &&
        quantity === quantity.trim() &&
        isDecimalString(quantity)));
  // Check the decimal syntax here and leave the sign and value constraints to
  // the API. Execution-report values travel verbatim.
  const fillFieldsValid =
    !showFillFields ||
    (quantity === quantity.trim() &&
      price === price.trim() &&
      lockPrice === lockPrice.trim() &&
      quantity !== "" &&
      price !== "" &&
      isDecimalString(quantity) &&
      isDecimalString(price) &&
      isDecimalString(lockPrice));
  const leavesValid =
    (!requiresLeaves && leavesQuantity === "") ||
    isUnpaddedDecimalString(leavesQuantity);
  const commissionValid =
    commissionMode === "none" ||
    (commissionAmount.trim() !== "" &&
      isNonNegativeDecimalString(commissionAmount) &&
      commissionCurrency !== "");
  const canSubmit =
    orderExternalId !== null &&
    fillFieldsValid &&
    leavesValid &&
    commissionValid;

  function selectCommissionMode(next: CommissionMode) {
    setCommissionMode(next);
    if (next === "none") {
      setCommissionAmount("");
      setCommissionCurrency("");
    }
  }

  async function submit() {
    const commissionAmountValue = commissionAmount.trim();
    const commissionCurrencyValue = commissionCurrency;
    if (orderExternalId === null) {
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const body: ExecutionReportBody = { status };
      if (showFillFields) {
        body.quantity = quantity;
        body.price = price;
        if (lockPrice !== "") {
          body.lockPrice = lockPrice;
        }
      }
      if (leavesQuantity !== "") {
        body.leavesQuantity = leavesQuantity;
      }
      if (commissionMode !== "none") {
        body.commission = {
          amount:
            commissionMode === "fee"
              ? commissionAmountValue
              : `-${commissionAmountValue}`,
          currency: commissionCurrencyValue,
        };
      }
      if (force) {
        body.force = true;
      }
      const result = await submitExecutionReport(orderExternalId, body);
      setBlocks(result.blocks);
      setReportId(result.id);
      setDone(true);
      onSubmitted({ orderExternalId });
    } catch (err) {
      setError(errMessage(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open={orderExternalId !== null}
      onOpenChange={(v) => {
        if (!v) handleClose();
      }}
    >
      <DialogContent
        className="max-w-sm"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          statusTriggerRef.current?.focus();
        }}
      >
        <DialogHeader>
          <DialogTitle>{t("execReport.dialog.title")}</DialogTitle>
          <DialogDescription>
            {t("execReport.dialog.description", { orderExternalId })}
          </DialogDescription>
        </DialogHeader>

        {done ? (
          <div className="flex flex-col gap-y-3">
            <p className="text-xs text-[var(--ok)]">
              {t("execReport.dialog.accepted")}
            </p>
            <div className="rounded-card border border-border bg-surface-2 px-3 py-2 text-xs">
              <span className="text-muted-lt">
                {t("execReport.dialog.reportId")}
              </span>
              <div className="mt-0.5">
                <IdCell
                  value={reportId}
                  copyTitle={t("common:rowActions.copyId")}
                  copiedTitle={t("common:rowActions.copiedId")}
                />
              </div>
            </div>
            {blocks.length > 0 && (
              <div className="flex flex-col gap-y-1 rounded-card border border-[var(--danger)] bg-[var(--danger-dim)] px-3 py-2 text-xs">
                {blocks.map((block, i) => (
                  <div key={i} className="text-[var(--danger)]">
                    <span className="font-medium">
                      {t(
                        showsAccounts
                          ? "execReport.dialog.accountBlocked"
                          : "execReport.dialog.accountBlockedUnnamed",
                        { account: block.account },
                      )}
                    </span>{" "}
                    {rejectLabel(block.code)}
                    {block.reason && ` - ${block.reason}`}
                  </div>
                ))}
              </div>
            )}
            <DialogFooter>
              <Button size="sm" onClick={handleClose}>
                {t("execReport.dialog.done")}
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <div className="flex flex-col gap-y-4">
            <div className="flex flex-col gap-y-1.5">
              <Label htmlFor="er-status">{t("execReport.dialog.status")}</Label>
              <Select
                value={status}
                onValueChange={(next) =>
                  applyStatus(next as ExecReportOrderStatus)
                }
                disabled={busy}
              >
                <SelectTrigger
                  id="er-status"
                  className="h-8 text-xs"
                  ref={statusTriggerRef}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {EXEC_REPORT_STATUS_OPTIONS.map((option) => (
                    <SelectItem key={option} value={option}>
                      {t(`filter.status.${option}`)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-[0.6875rem] text-muted">
                {t(`execReport.dialog.statusHelp.${status}`)}
              </p>
            </div>

            {showFillFields && (
              <>
                <div className="grid grid-cols-2 gap-3">
                  <div className="flex flex-col gap-y-1.5">
                    <Label htmlFor="er-qty">
                      {t("execReport.dialog.fillQty")}
                    </Label>
                    <NumberStepper
                      id="er-qty"
                      value={quantity}
                      onChange={setQuantity}
                      placeholder={t("execReport.dialog.fillQtyPlaceholder")}
                      disabled={busy}
                      valueType="quantity"
                      onClear={() => setQuantity("")}
                      clearLabel={tc("filters.clearField")}
                      customValidity={
                        quantity === quantity.trim()
                          ? ""
                          : tc("filters.invalidNumber")
                      }
                    />
                    {quantity !== quantity.trim() && (
                      <p className="text-[0.6875rem] text-muted">
                        {tc("filters.invalidNumber")}
                      </p>
                    )}
                  </div>
                  <div className="flex flex-col gap-y-1.5">
                    <Label htmlFor="er-price">
                      {t("execReport.dialog.fillPrice")}
                    </Label>
                    <NumberStepper
                      id="er-price"
                      value={price}
                      onChange={setPrice}
                      placeholder={t("execReport.dialog.fillPricePlaceholder")}
                      disabled={busy}
                      valueType="price"
                      onClear={() => setPrice("")}
                      clearLabel={tc("filters.clearField")}
                      customValidity={
                        price === price.trim()
                          ? ""
                          : tc("filters.invalidNumber")
                      }
                    />
                    {price !== price.trim() && (
                      <p className="text-[0.6875rem] text-muted">
                        {tc("filters.invalidNumber")}
                      </p>
                    )}
                  </div>
                </div>
                <div className="flex flex-col gap-y-1.5">
                  <Label htmlFor="er-lock">
                    {t("execReport.dialog.lockPrice")}
                  </Label>
                  <NumberStepper
                    id="er-lock"
                    value={lockPrice}
                    onChange={setLockPrice}
                    placeholder={t("execReport.dialog.lockPricePlaceholder")}
                    disabled={busy}
                    valueType="price"
                    onClear={() => setLockPrice("")}
                    clearLabel={tc("filters.clearField")}
                    customValidity={
                      lockPrice === lockPrice.trim()
                        ? ""
                        : tc("filters.invalidNumber")
                    }
                  />
                  {lockPrice !== lockPrice.trim() && (
                    <p className="text-[0.6875rem] text-muted">
                      {tc("filters.invalidNumber")}
                    </p>
                  )}
                </div>
              </>
            )}

            <div className="flex flex-col gap-y-3">
              <section className="flex flex-col gap-y-3 rounded-card border border-border bg-surface-2 p-3">
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <h3 className="text-xs font-semibold text-text">
                      {t("execReport.dialog.economics.commission.title")}
                    </h3>
                    <p className="text-[0.6875rem] text-muted">
                      {t("execReport.dialog.economics.commission.summary")}
                    </p>
                  </div>
                  <ExecReportInfoButton
                    ariaLabel={t(
                      "execReport.dialog.economics.commission.infoAriaLabel",
                    )}
                    title={t(
                      "execReport.dialog.economics.commission.infoTitle",
                    )}
                    body={t("execReport.dialog.economics.commission.infoBody")}
                  />
                </div>
                <div
                  className="flex flex-wrap gap-2"
                  role="group"
                  aria-label={t("execReport.dialog.economics.commission.title")}
                >
                  {(["none", "fee", "rebate"] as const).map((mode) => (
                    <Button
                      key={mode}
                      type="button"
                      variant="outline"
                      size="sm"
                      aria-pressed={commissionMode === mode}
                      disabled={busy}
                      onClick={() => selectCommissionMode(mode)}
                      className={cn(
                        mode === "none" && "text-muted hover:text-text",
                        mode === "fee" &&
                          "border-[var(--danger)] text-[var(--danger)] hover:border-[var(--danger)] hover:bg-[var(--danger-dim)] hover:text-[var(--danger)]",
                        mode === "rebate" &&
                          "border-[var(--ok)] text-[var(--ok)] hover:border-[var(--ok)] hover:bg-[var(--ok-dim)] hover:text-[var(--ok)]",
                        commissionMode === mode &&
                          mode === "none" &&
                          "bg-surface-hover text-text",
                        commissionMode === mode &&
                          mode === "fee" &&
                          "bg-[var(--danger-dim)]",
                        commissionMode === mode &&
                          mode === "rebate" &&
                          "bg-[var(--ok-dim)]",
                      )}
                    >
                      {t(`execReport.dialog.economics.commission.mode.${mode}`)}
                    </Button>
                  ))}
                </div>
                {commissionMode !== "none" && (
                  <div className="grid grid-cols-2 items-end gap-3">
                    <div className="flex flex-col gap-y-1.5">
                      <Label htmlFor="er-commission-amount">
                        {t("execReport.dialog.commissionAmount")}
                      </Label>
                      <NumberStepper
                        id="er-commission-amount"
                        value={commissionAmount}
                        onChange={setCommissionAmount}
                        placeholder={t(
                          "execReport.dialog.commissionAmountPlaceholder",
                        )}
                        disabled={busy}
                        onClear={() => setCommissionAmount("")}
                        clearLabel={tc("filters.clearField")}
                      />
                    </div>
                    <div className="flex flex-col gap-y-1.5">
                      <Label htmlFor="er-commission-currency">
                        {t("execReport.dialog.commissionCurrency")}
                      </Label>
                      <Autocomplete
                        trim={true}
                        id="er-commission-currency"
                        value={commissionCurrency}
                        onChange={setCommissionCurrency}
                        suggestions={commissionCurrencySuggestions.codes}
                        placeholder={t(
                          "execReport.dialog.commissionCurrencyPlaceholder",
                        )}
                        disabled={busy}
                        onClear={() => setCommissionCurrency("")}
                        clearLabel={tc("filters.clearField")}
                        className="h-8 text-xs"
                      />
                    </div>
                  </div>
                )}
              </section>
            </div>

            <div className="flex flex-col gap-y-1.5">
              <Label htmlFor="er-leaves">
                {t("execReport.dialog.leavesQty")}
              </Label>
              <div className="flex gap-2">
                <NumberStepper
                  id="er-leaves"
                  value={leavesQuantity}
                  valueType="quantity"
                  onChange={setLeavesQuantity}
                  customValidity={
                    leavesQuantity === leavesQuantity.trim()
                      ? ""
                      : t("execReport.dialog.leavesInvalid")
                  }
                  placeholder={t("execReport.dialog.leavesQtyPlaceholder")}
                  disabled={busy}
                  onClear={() => setLeavesQuantity("")}
                  clearLabel={tc("filters.clearField")}
                  className="min-w-0 flex-1"
                />
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  title={t("execReport.dialog.calculateLeaves")}
                  aria-label={t("execReport.dialog.calculateLeaves")}
                  disabled={!canCalculateLeaves}
                  onClick={calculateLeavesQuantity}
                >
                  <Calculator />
                </Button>
              </div>
              {leavesQuantity !== "" && !leavesValid && (
                <p className="text-[0.6875rem] text-muted">
                  {t("execReport.dialog.leavesInvalid")}
                </p>
              )}
            </div>

            <label className="flex items-center gap-2 text-xs text-text cursor-pointer select-none">
              <input
                type="checkbox"
                checked={force}
                onChange={(e) => setForce(e.target.checked)}
                disabled={busy}
                className="accent-[var(--accent)]"
              />
              {t("execReport.dialog.force")}
            </label>

            {error && (
              <ErrorBanner message={error} onDismiss={() => setError(null)} />
            )}

            <DialogFooter>
              <Button
                variant="outline"
                size="sm"
                onClick={handleClose}
                disabled={busy}
              >
                {tc("actions.cancel")}
              </Button>
              <Button size="sm" onClick={submit} disabled={busy || !canSubmit}>
                {busy
                  ? t("execReport.dialog.submitBusy")
                  : t("execReport.dialog.submit")}
              </Button>
            </DialogFooter>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

// ---------------------------------------------------------------------------
// Order Detail dialog - header + event timeline + trades
// ---------------------------------------------------------------------------

interface OrderDetailDialogProps {
  orderExternalId: string | null;
  refreshKey: number;
  onClose: () => void;
  onExecReport: (
    orderExternalId: string,
    values?: ExecReportInitialValues,
  ) => void;
  onCloneOrder: (values: OrderInitialValues) => void;
  onCloneExecReport: (
    orderExternalId: string,
    values: ExecReportInitialValues,
  ) => void;
  /** Called after a workflow shortcut succeeds so the page refetches server
   *  state. */
  onWorkflowShortcutCompleted: (orderExternalId: string) => void;
  inFlightReviewAction: ReviewAction | null;
  onReviewDecisionStarted: (
    orderExternalId: string,
    action: ReviewAction,
  ) => void;
  onReviewDecisionCompleted: (
    orderExternalId: string,
    result?: { banner?: DetailBanner },
  ) => void;
  successBanner?: DetailBanner;
  tradingSnapshot: TradingSnapshot | null;
}

type DetailState =
  | { phase: "loading" }
  | { phase: "error"; message: string }
  | ({ phase: "ready" } & OrderDetail);

/** Whether a timeline event carries a persisted attestation the operator can
 *  reproduce and verify. A signed event has a real Ed25519 signature; an
 *  eSign-off event (alg "none") is still attested and openable. Events with no
 *  attestation carry no alg and show no key. */
function eventHasAttestation(ev: OrderEvent): boolean {
  return ev.signed || ev.alg === "none";
}

function accountBlockReason(ev: OrderEvent): string | null {
  if (ev.rejectScope !== "account") {
    return null;
  }
  const label = ev.rejectCode ? rejectLabel(ev.rejectCode) : "";
  const reason =
    label && ev.rejectReason
      ? `${label} - ${ev.rejectReason}`
      : label || ev.rejectReason;
  if (!reason) {
    return null;
  }
  const details: string[] = [];
  if (ev.rejectCode) {
    details.push(`code=${ev.rejectCode}`);
  }
  if (ev.rejectDetails) {
    details.push(ev.rejectDetails);
  }
  return details.length > 0 ? `${reason} [${details.join(", ")}]` : reason;
}

function ReviewMarkList({ marks }: { marks: ReviewMark[] }) {
  const { t } = useTranslation("orders");
  return (
    <CheckRejectList
      reasons={marks}
      tone="warn"
      renderPrefix={(mark) => (
        <>
          <span>
            {t("detail.dialog.timeline.rejectPolicy", { policy: mark.policy })}
          </span>
          <Badge variant="warn">{ruleModeLabel(t, mark.mode)}</Badge>
        </>
      )}
    />
  );
}

type ReviewAction = "confirm" | "cancel" | "force";

function OrderReviewSection({
  review,
  connectionLabel,
  action,
  error,
  onDismissError,
  onDecision,
}: {
  review: OrderReview;
  connectionLabel: string | undefined;
  action: ReviewAction | null;
  error: string | null;
  onDismissError: () => void;
  onDecision: (action: ReviewAction) => void;
}) {
  const { t } = useTranslation("orders");
  const can = useCan();
  const [cancelOpen, setCancelOpen] = useState(false);
  const [forceOpen, setForceOpen] = useState(false);
  return (
    <section
      aria-label={t("detail.dialog.review.title")}
      className="flex flex-col gap-y-3 rounded-card border border-border bg-surface-2 p-3"
    >
      <h4 className="text-xs font-bold text-text">
        {t("detail.dialog.review.title")}
      </h4>
      <ReviewMarkList marks={review.marks} />
      <dl className="grid grid-cols-2 gap-2 text-xs">
        <div>
          <dt className="text-muted-lt">{t("detail.dialog.review.funds")}</dt>
          <dd>
            {t(
              review.held
                ? "detail.dialog.review.held"
                : "detail.dialog.review.notHeld",
            )}
          </dd>
        </div>
      </dl>
      {review.lastConfirm && (
        <div className="flex flex-col gap-2 border-t border-border pt-3">
          <h5 className="text-xs font-bold">
            {t("detail.dialog.review.lastConfirm")}
          </h5>
          <p className="nums text-xs text-muted-lt">
            {formatDateTime(review.lastConfirm.at)}
          </p>
          <CheckRejectList
            reasons={review.lastConfirm.reasons}
            tone="danger"
            renderPrefix={(reason) => (
              <span>
                {t("detail.dialog.timeline.rejectPolicy", {
                  policy: reason.policy,
                })}
              </span>
            )}
          />
        </div>
      )}
      {review.destination && (
        <dl className="grid grid-cols-2 gap-2 text-xs">
          <div>
            <dt className="text-muted-lt">
              {t("detail.dialog.venue.connection")}
            </dt>
            <dd>{connectionLabel ?? review.destination.connection}</dd>
          </div>
          {review.destination.venueAccount !== "" && (
            <div>
              <dt className="text-muted-lt">
                {t("detail.dialog.venue.venueAccount")}
              </dt>
              <dd>{review.destination.venueAccount}</dd>
            </div>
          )}
        </dl>
      )}
      {error && <ErrorBanner message={error} onDismiss={onDismissError} />}
      <div className="flex gap-2">
        {can("orders.review.confirm.post") && (
          <Button
            size="sm"
            disabled={action !== null}
            onClick={() => onDecision("confirm")}
          >
            {action === "confirm"
              ? t("detail.dialog.workflow.confirmBusy")
              : review.lastConfirm
                ? t("detail.dialog.review.retry")
                : t("detail.dialog.workflow.confirm")}
          </Button>
        )}
        {can("orders.review.cancel.post") && (
          <Button
            variant="outline"
            size="sm"
            className="text-[var(--danger)] hover:border-[var(--danger)] hover:text-[var(--danger)]"
            disabled={action !== null}
            onClick={() => setCancelOpen(true)}
          >
            {action === "cancel"
              ? t("detail.dialog.workflow.cancelBusy")
              : t("detail.dialog.workflow.cancel")}
          </Button>
        )}
        {review.held && can("orders.review.force.post") && (
          <Button
            variant="outline"
            size="sm"
            className="text-[var(--danger)] hover:border-[var(--danger)] hover:text-[var(--danger)]"
            disabled={action !== null}
            onClick={() => setForceOpen(true)}
          >
            {action === "force"
              ? t("detail.dialog.review.forceBusy")
              : t("detail.dialog.review.force")}
          </Button>
        )}
        <VideoGuideButton video="orderReview" className="ml-auto" />
      </div>
      {review.held && (
        <ConfirmDialog
          open={forceOpen}
          onOpenChange={setForceOpen}
          title={t("detail.dialog.review.forceTitle")}
          description={t("detail.dialog.review.forceDescription")}
          confirmLabel={t("detail.dialog.review.force")}
          busy={action !== null}
          onConfirm={() => {
            setForceOpen(false);
            onDecision("force");
          }}
        />
      )}
      <ConfirmDialog
        open={cancelOpen}
        onOpenChange={setCancelOpen}
        title={t("detail.dialog.review.cancelTitle")}
        description={t("detail.dialog.review.cancelDescription")}
        confirmLabel={t("detail.dialog.workflow.cancel")}
        busy={action !== null}
        onConfirm={() => {
          setCancelOpen(false);
          onDecision("cancel");
        }}
      />
    </section>
  );
}

function OrderDetailDialog({
  orderExternalId,
  refreshKey,
  onClose,
  onExecReport,
  onCloneOrder,
  onCloneExecReport,
  onWorkflowShortcutCompleted,
  inFlightReviewAction,
  onReviewDecisionStarted,
  onReviewDecisionCompleted,
  successBanner,
  tradingSnapshot,
}: OrderDetailDialogProps) {
  const { t } = useTranslation("orders");
  const { t: tc } = useTranslation();
  const {
    fetchOrderDetail,
    confirmOrder,
    cancelOrder,
    confirmOrderReview,
    forceOrderReview,
    cancelOrderReview,
  } = useOfficerApi();
  const globalAccountFilter = useGlobalAccountFilter();
  const { showsAccounts } = accountScope();
  const can = useCan();
  const canClone = allowedSubmitTabs(can).length > 0;
  const canSubmitExecReport = can("orders.execution-reports.post");
  const canConfirm = can("orders.confirm.post");
  const canCancel = can("orders.cancel.post");
  // The key button opens the verification panel, which has a tab only for a
  // read the host allows.
  const canOpenVerification =
    can("orders.events.reproduction.get") || can("signing.keys.public.get");

  const [state, setState] = useState<DetailState>({ phase: "loading" });
  // The event whose per-event reproduction/verification panel is open, or null
  // when the panel is closed. Officer signs each engine-processed request 1:1
  // with the event it produced, so verification is per timeline event.
  const [verifyEventId, setVerifyEventId] = useState<string | null>(null);
  // Workflow-shortcut UI state: the in-flight action and the last error.
  const [shortcutAction, setShortcutAction] = useState<
    "confirm" | "cancel" | null
  >(null);
  const [shortcutError, setShortcutError] = useState<string | null>(null);
  const [cancelFormOpen, setCancelFormOpen] = useState(false);
  const [cancelLeavesQuantity, setCancelLeavesQuantity] = useState("");
  const [pollError, setPollError] = useState<string | null>(null);
  const [reviewAction, setReviewAction] = useState<ReviewAction | null>(null);
  const [reviewError, setReviewError] = useState<string | null>(null);
  const reviewRequest = useRef<AbortController | null>(null);

  useEffect(() => {
    if (orderExternalId === null) {
      return;
    }
    // Show the loading state before the detail fetch starts; intentional.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setState({ phase: "loading" });
    setVerifyEventId(null);
    setShortcutAction(null);
    setShortcutError(null);
    setCancelFormOpen(false);
    setCancelLeavesQuantity("");
    setPollError(null);
    setReviewAction(null);
    setReviewError(null);
    const controller = new AbortController();
    fetchOrderDetail(orderExternalId, controller.signal)
      .then((detail) => {
        if (controller.signal.aborted) {
          return;
        }
        setPollError(null);
        setState({ phase: "ready", ...detail });
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          setState({ phase: "error", message: errMessage(err) });
        }
      });
    return () => {
      controller.abort();
      reviewRequest.current?.abort();
    };
  }, [fetchOrderDetail, orderExternalId, refreshKey]);

  const pollVenueOrder =
    state.phase === "ready" &&
    state.venueOrder !== undefined &&
    ACTIVE_ORDER_STATUSES.some((status) => status === state.order.status);

  useEffect(() => {
    if (orderExternalId === null || !pollVenueOrder) {
      return;
    }
    let controller: AbortController | null = null;
    const timer = window.setInterval(() => {
      controller?.abort();
      controller = new AbortController();
      const requestController = controller;
      fetchOrderDetail(orderExternalId, requestController.signal)
        .then((detail) => {
          if (!requestController.signal.aborted) {
            setPollError(null);
            setState({ phase: "ready", ...detail });
          }
        })
        .catch((err: unknown) => {
          if (!requestController.signal.aborted) {
            setPollError(errMessage(err));
          }
        });
    }, 5000);
    return () => {
      window.clearInterval(timer);
      controller?.abort();
    };
  }, [fetchOrderDetail, orderExternalId, pollVenueOrder]);

  if (orderExternalId === null) {
    return null;
  }

  // Amount label: "100 qty" or "500 vol".
  function amountLabel(kind: string, value: string): string {
    return t(kind === "quantity" ? "amount.qty" : "amount.vol", {
      value: formatDecimal(value),
    });
  }

  // Price display: empty string or "0" → "market".
  function priceLabel(price: string): string {
    if (!price || price === "0") {
      return t("price.market");
    }
    return formatDecimal(price);
  }

  const awaitingReview =
    state.phase === "ready" && state.order.status === "awaiting_review";
  const canUseExecutionActions = state.phase === "ready" && !awaitingReview;
  // The backend owns activity validation; review orders cannot execute yet.
  const canUseWorkflowShortcut =
    state.phase === "ready" &&
    state.venueOrder === undefined &&
    FILL_ELIGIBLE_ORDER_STATUSES.some(
      (status) => status === state.order.status,
    ) &&
    state.events.some(
      (event) =>
        event.type === "pre_trade_accepted" && eventHasAttestation(event),
    );

  // Cancellation leaves are optional and recorded verbatim: an absent value is
  // the request's own shape, a supplied one must survive the report contract.
  const cancelLeavesValid =
    cancelLeavesQuantity === "" ||
    isUnpaddedDecimalString(cancelLeavesQuantity);

  const venueOrder = state.phase === "ready" ? state.venueOrder : undefined;
  const review = state.phase === "ready" ? state.review : undefined;
  const reviewConnection = review?.destination
    ? tradingSnapshot?.connections.find(
        (connection) => connection.id === review.destination?.connection,
      )
    : undefined;
  const venueConnection = venueOrder
    ? tradingSnapshot?.connections.find(
        (connection) => connection.id === venueOrder.connection,
      )
    : undefined;
  const venueTitle = venueConnection
    ? providerTitle(tradingSnapshot, venueConnection.provider)
    : "";
  const venueOrderIdState =
    state.phase === "ready" && venueOrder && !venueOrder.venueOrderId
      ? !venueOrder.sendAttempted
        ? t("detail.dialog.venue.notSentYet")
        : TERMINAL_ORDER_STATUSES.some(
              (status) => status === state.order.status,
            )
          ? t("detail.dialog.venue.notAcknowledged")
          : t("detail.dialog.venue.awaitingAcknowledgement")
      : "";
  const venueStatus =
    state.phase === "ready" && venueOrder
      ? state.order.status === "committed" ||
        state.order.status === "partially_filled"
        ? t("detail.dialog.venue.statusOpen")
        : state.order.status === "filled"
          ? t("detail.dialog.venue.statusFilled")
          : state.order.status === "cancelled"
            ? t("detail.dialog.venue.statusCancelled")
            : statusLabel(state.order.status)
      : "";
  const adjustmentsLinkAllowed =
    state.phase === "ready" &&
    (globalAccountFilter.account === "" ||
      globalAccountFilter.account === state.order.account);
  const bannerClass =
    successBanner?.tone === "danger"
      ? "border-[var(--danger)] bg-[var(--danger-dim)] text-[var(--danger)]"
      : successBanner?.tone === "warn"
        ? "border-[var(--warn)] bg-[var(--warn-dim)] text-[var(--warn)]"
        : "border-[var(--ok)] bg-[var(--ok-dim)] text-[var(--ok)]";

  async function runWorkflowShortcut(action: "confirm" | "cancel") {
    if (
      orderExternalId === null ||
      !canUseWorkflowShortcut ||
      shortcutAction !== null
    ) {
      return;
    }
    if (action === "cancel" && !cancelLeavesValid) {
      return;
    }
    setShortcutAction(action);
    setShortcutError(null);
    try {
      if (action === "confirm") {
        await confirmOrder(orderExternalId);
      } else {
        await cancelOrder(orderExternalId, {
          ...(cancelLeavesQuantity === ""
            ? {}
            : { leavesQuantity: cancelLeavesQuantity }),
        });
      }
      onWorkflowShortcutCompleted(orderExternalId);
    } catch (err) {
      setShortcutError(errMessage(err));
    } finally {
      setShortcutAction(null);
    }
  }

  async function runReviewDecision(action: ReviewAction) {
    if (
      !awaitingReview ||
      !review ||
      orderExternalId === null ||
      reviewAction !== null ||
      inFlightReviewAction !== null
    ) {
      return;
    }
    const controller = new AbortController();
    reviewRequest.current = controller;
    onReviewDecisionStarted(orderExternalId, action);
    setReviewAction(action);
    setReviewError(null);
    let banner: DetailBanner | undefined;
    let alertFailure: AlertFailure | undefined;
    try {
      try {
        if (action === "confirm" || action === "force") {
          const decide =
            action === "force" ? forceOrderReview : confirmOrderReview;
          const result = await decide(orderExternalId);
          alertFailure = result.alertFailure;
          if (
            !controller.signal.aborted &&
            result.decision.verdict === "accept"
          ) {
            if (result.venueSend) {
              if (!review.destination) {
                throw new ApiError(
                  "Review destination is missing for a trading send outcome",
                  "internal",
                );
              }
              const reviewVenueTitle = reviewConnection
                ? providerTitle(tradingSnapshot, reviewConnection.provider)
                : review.destination.connection;
              banner = venueSendBanner(
                t,
                result.venueSend,
                reviewVenueTitle,
                reviewConnection
                  ? t(
                      `addOrder.dialog.venue.modeValues.${reviewConnection.mode}`,
                    )
                  : undefined,
              );
            } else {
              if (review.destination) {
                throw new ApiError(
                  "Trading send outcome is missing for a review destination",
                  "internal",
                );
              }
              if (result.order.status === "filled") {
                banner = {
                  tone: "ok",
                  text: t("detail.dialog.review.filled"),
                };
              } else if (result.order.status === "committed") {
                banner = {
                  tone: "ok",
                  text: t("detail.dialog.review.approvedForCaller"),
                };
              } else {
                throw new ApiError(
                  `Unexpected order status ${result.order.status} after an accepted review decision`,
                  "internal",
                );
              }
            }
          }
        } else {
          const result = await cancelOrderReview(orderExternalId);
          alertFailure = result.alertFailure;
        }
      } catch (err) {
        if (!controller.signal.aborted) {
          setReviewError(
            mutationErrorMessage(
              err,
              (message) =>
                t("detail.dialog.review.uncertainOutcome", { message }),
              (status) =>
                (status >= 400 && status < 500) ||
                status === 501 ||
                status === 502 ||
                status === 503,
            ),
          );
        }
      } finally {
        if (alertFailure) {
          const warning = alertFailureMessage(t, alertFailure);
          banner = {
            tone: "warn",
            text: banner ? `${banner.text} ${warning}` : warning,
          };
        }
        onReviewDecisionCompleted(
          orderExternalId,
          controller.signal.aborted ? undefined : { banner },
        );
      }
      if (controller.signal.aborted) return;
      const detail = await fetchOrderDetail(orderExternalId, controller.signal);
      if (!controller.signal.aborted) {
        setPollError(null);
        setState({ phase: "ready", ...detail });
      }
    } catch (err) {
      if (!controller.signal.aborted) {
        setState({ phase: "error", message: errMessage(err) });
      }
    } finally {
      if (reviewRequest.current === controller) reviewRequest.current = null;
      if (!controller.signal.aborted) setReviewAction(null);
    }
  }

  return (
    <>
      <Dialog
        open
        onOpenChange={(v) => {
          if (!v) {
            setVerifyEventId(null);
            onClose();
          }
        }}
      >
        <DialogContent className="max-w-2xl">
          <DialogHeader>
            <DialogTitle className="truncate pr-8">
              {t("detail.dialog.title", { orderExternalId })}
            </DialogTitle>
            <DialogDescription>
              {state.phase === "ready" ? (
                <>
                  {instrument(state.order.baseAsset, state.order.quoteAsset)}
                  {" · "}
                  {sideLabel(state.order.side)}
                  {" · "}
                  {amountLabel(state.order.amountKind, state.order.amountValue)}
                  {" · "}
                  {priceLabel(state.order.price)}
                </>
              ) : (
                t("detail.dialog.loading")
              )}
            </DialogDescription>
          </DialogHeader>

          {successBanner && (
            <div
              className={cn(
                "rounded-card border px-3 py-2 text-xs font-medium",
                bannerClass,
              )}
            >
              {successBanner.text}
            </div>
          )}

          {state.phase === "loading" && (
            <div className="flex flex-col gap-y-2 py-4">
              {[1, 2, 3].map((i) => (
                <div
                  key={i}
                  className="h-4 w-full animate-pulse rounded bg-border"
                />
              ))}
            </div>
          )}

          {state.phase === "error" && (
            <p className="text-xs text-[var(--danger)]">{state.message}</p>
          )}

          {pollError && (
            <ErrorBanner
              message={pollError}
              onDismiss={() => setPollError(null)}
            />
          )}

          {reviewError && !awaitingReview && (
            <ErrorBanner
              message={reviewError}
              onDismiss={() => setReviewError(null)}
            />
          )}

          {state.phase === "ready" && (
            <div className="flex flex-col gap-y-5">
              {/* Order header fields */}
              <div className="grid grid-cols-3 gap-2 rounded-card border border-border bg-surface-2 p-3 text-xs">
                <div className="min-w-0">
                  <span className="text-muted-lt">{t("table.externalId")}</span>
                  <div className="mt-0.5">
                    <IdCell
                      value={state.order.id}
                      copyTitle={t("common:rowActions.copyId")}
                      copiedTitle={t("common:rowActions.copiedId")}
                    >
                      <span className="block truncate" title={state.order.id}>
                        {state.order.id}
                      </span>
                    </IdCell>
                    {state.order.dropCopy && (
                      <Badge variant="danger">{t("dropCopy.badge")}</Badge>
                    )}
                  </div>
                </div>
                {showsAccounts && (
                  <div className="min-w-0">
                    <span className="text-muted-lt">
                      {t("detail.dialog.fieldAccount")}
                    </span>
                    <div className="mt-0.5">
                      <IdCell
                        value={state.order.account}
                        copyTitle={t("common:rowActions.copyId")}
                        copiedTitle={t("common:rowActions.copiedId")}
                      >
                        <span
                          className="block truncate"
                          title={state.order.account}
                        >
                          {state.order.account}
                        </span>
                      </IdCell>
                    </div>
                  </div>
                )}
                <div>
                  <span className="text-muted-lt">
                    {t("detail.dialog.fieldStatus")}
                  </span>
                  <div className="mt-0.5">
                    <Badge variant={statusVariant(state.order.status)}>
                      {statusLabel(state.order.status)}
                    </Badge>
                  </div>
                </div>
                <div>
                  <span className="text-muted-lt">
                    {t("detail.dialog.fieldSource")}
                  </span>
                  <div className="mt-0.5">
                    <Badge>{sourceLabel(state.order.source)}</Badge>
                  </div>
                </div>
                <div className="col-span-3">
                  <span className="text-muted-lt">
                    {t("detail.dialog.fieldSubmitted")}
                  </span>
                  <div className="nums mt-0.5 text-muted-lt">
                    {formatDateTime(state.order.at)}
                  </div>
                </div>
                {state.order.displayPrice !== "" && (
                  <div className="col-span-3">
                    <span className="text-muted-lt">
                      {t("detail.dialog.fieldDisplayPrice")}
                    </span>
                    <div className="nums mt-0.5 text-text">
                      {formatDecimal(state.order.displayPrice)}
                    </div>
                  </div>
                )}
                {state.order.commissionSubtotals.length > 0 && (
                  <div className="col-span-3">
                    <span className="text-muted-lt">
                      {t("detail.dialog.fieldCommission")}
                    </span>
                    <div className="nums mt-0.5 text-text">
                      {commissionLabel(state.order.commissionSubtotals)}
                    </div>
                  </div>
                )}
              </div>

              {awaitingReview && review && (
                <OrderReviewSection
                  review={review}
                  connectionLabel={reviewConnection?.label}
                  action={reviewAction ?? inFlightReviewAction}
                  error={reviewError}
                  onDismissError={() => setReviewError(null)}
                  onDecision={(action) => void runReviewDecision(action)}
                />
              )}

              {venueOrder && (
                <div className="flex flex-col gap-y-3">
                  <p className="text-[0.6875rem] font-bold uppercase tracking-[0.07em] text-muted">
                    {t("detail.dialog.venue.sectionTitle")}
                  </p>
                  <div className="grid grid-cols-2 gap-3 rounded-card border border-border bg-surface-2 p-3 text-xs">
                    <div>
                      <span className="text-muted-lt">
                        {t("detail.dialog.venue.connection")}
                      </span>
                      <div className="mt-0.5 text-text">
                        {venueConnection?.label ?? venueOrder.connection}
                      </div>
                    </div>
                    {venueOrder.venueAccount !== "" && (
                      <div>
                        <span className="text-muted-lt">
                          {t("detail.dialog.venue.venueAccount")}
                        </span>
                        <div className="nums mt-0.5 text-text">
                          {venueOrder.venueAccount}
                        </div>
                      </div>
                    )}
                    <div>
                      <span className="text-muted-lt">
                        {t("detail.dialog.venue.venueOrderId")}
                      </span>
                      <div className="mt-0.5 text-text">
                        {venueOrder.venueOrderId ? (
                          <IdCell
                            value={venueOrder.venueOrderId}
                            copyTitle={t("common:rowActions.copyId")}
                            copiedTitle={t("common:rowActions.copiedId")}
                          />
                        ) : (
                          venueOrderIdState
                        )}
                      </div>
                    </div>
                    <div>
                      <span className="text-muted-lt">
                        {t("detail.dialog.venue.venueStatus")}
                      </span>
                      <div className="mt-0.5 text-text">{venueStatus}</div>
                    </div>
                    {venueOrder.route.timeInForce && (
                      <div>
                        <span className="text-muted-lt">
                          {t("detail.dialog.venue.timeInForce")}
                        </span>
                        <div className="nums mt-0.5 text-text">
                          {venueOrder.route.timeInForce.toUpperCase()}
                        </div>
                      </div>
                    )}
                    {venueOrder.route.product && (
                      <div>
                        <span className="text-muted-lt">
                          {t("detail.dialog.venue.product")}
                        </span>
                        <div className="nums mt-0.5 text-text">
                          {venueOrder.route.product}
                        </div>
                      </div>
                    )}
                    <div>
                      <span className="text-muted-lt">
                        {t("detail.dialog.venue.linkedAt")}
                      </span>
                      <div className="nums mt-0.5 text-text">
                        {formatDateTime(venueOrder.createdAt)}
                      </div>
                    </div>
                  </div>
                  <p className="text-xs text-muted-lt">
                    {venueConnection
                      ? t("detail.dialog.venue.fees", { venue: venueTitle })
                      : t("detail.dialog.venue.feesUnknownProvider")}
                    {adjustmentsLinkAllowed && (
                      <>
                        {" "}
                        <Link
                          to={
                            showsAccounts
                              ? `/positions?tab=history&account=${encodeURIComponent(
                                  state.order.account,
                                )}&source=system`
                              : "/positions?tab=history&source=system"
                          }
                          className="font-medium text-accent underline-offset-2 hover:underline"
                        >
                          {t("detail.dialog.venue.viewAdjustments")}
                        </Link>
                      </>
                    )}
                  </p>
                  <p className="text-xs text-muted-lt">
                    {t("detail.dialog.venue.managedByVenue")}
                  </p>
                </div>
              )}

              {/* Event timeline */}
              <div>
                <p className="mb-2 text-[0.6875rem] font-bold uppercase tracking-[0.07em] text-muted">
                  {t("detail.dialog.timeline.sectionTitle")}
                </p>
                {state.events.length === 0 ? (
                  <p className="text-xs text-muted-lt">
                    {t("detail.dialog.timeline.empty")}
                  </p>
                ) : (
                  <ol className="flex flex-col gap-y-2">
                    {state.events.map((ev) => {
                      const blockReason = accountBlockReason(ev);
                      return (
                        <li
                          key={ev.id}
                          className="flex gap-3 rounded-card border border-border bg-surface-2 p-2.5 text-xs"
                        >
                          <div className="w-32 shrink-0 sm:w-56">
                            <div className="nums text-muted-lt">
                              {formatDateTime(ev.at)}
                            </div>
                          </div>
                          <div className="flex flex-1 flex-wrap items-start gap-x-3 gap-y-1">
                            <Badge variant={eventTypeVariant(ev.type)}>
                              {eventTypeLabel(ev.type)}
                            </Badge>
                            <Badge>{sourceLabel(ev.source)}</Badge>
                            {ev.principal && (
                              <span className="text-muted-lt">
                                {t("detail.dialog.timeline.by", {
                                  principal: ev.principal,
                                })}
                              </span>
                            )}
                            {/* Fill payload */}
                            {ev.fillQuantity !== undefined && (
                              <span className="text-text">
                                {t("detail.dialog.timeline.fillQty", {
                                  qty: formatDecimal(ev.fillQuantity),
                                })}
                                {ev.fillPrice !== undefined && (
                                  <>
                                    {" "}
                                    {t("detail.dialog.timeline.fillAt", {
                                      price: formatDecimal(ev.fillPrice),
                                    })}
                                  </>
                                )}
                                {ev.fillLockPrice !== undefined && (
                                  <span className="text-muted-lt">
                                    {" "}
                                    {t("detail.dialog.timeline.fillLock", {
                                      price: formatDecimal(ev.fillLockPrice),
                                    })}
                                  </span>
                                )}
                              </span>
                            )}
                            {ev.commission !== undefined && (
                              <span className="nums text-muted-lt">
                                {t("detail.dialog.timeline.commission", {
                                  value: commissionLabel([ev.commission]),
                                })}
                              </span>
                            )}
                            {/* Reject payload */}
                            {blockReason === null &&
                              ev.rejectCode !== undefined && (
                                <>
                                  <span className="font-medium text-[var(--danger)]">
                                    {rejectLabel(ev.rejectCode)}
                                  </span>
                                  <span className="text-muted-lt">
                                    {t("detail.dialog.timeline.rejectCode", {
                                      code: ev.rejectCode,
                                    })}
                                  </span>
                                </>
                              )}
                            {blockReason === null &&
                              ev.rejectScope !== undefined && (
                                <span className="text-muted-lt">
                                  {t("detail.dialog.timeline.rejectScope", {
                                    scope: rejectScopeLabel(ev.rejectScope),
                                  })}
                                </span>
                              )}
                            {blockReason === null &&
                              ev.rejectPolicy !== undefined && (
                                <span className="text-muted-lt">
                                  {t("detail.dialog.timeline.rejectPolicy", {
                                    policy: ev.rejectPolicy,
                                  })}
                                </span>
                              )}
                            {blockReason === null &&
                              ev.rejectReason !== undefined && (
                                <span className="text-muted-lt">
                                  {ev.rejectReason}
                                </span>
                              )}
                            {blockReason === null &&
                              ev.rejectDetails !== undefined && (
                                <span className="text-muted-lt">
                                  {ev.rejectDetails}
                                </span>
                              )}
                            {ev.rejectCode !== undefined && (
                              <MarketBuyShortage
                                code={ev.rejectCode}
                                order={state.order}
                              />
                            )}
                            {blockReason !== null && (
                              <div className="w-full rounded-card border border-[var(--danger)] bg-[var(--danger-dim)] px-3 py-2 text-[var(--danger)]">
                                <span className="font-medium">
                                  {t(
                                    showsAccounts
                                      ? "detail.dialog.accountBlocked"
                                      : "detail.dialog.accountBlockedUnnamed",
                                    { account: state.order.account },
                                  )}
                                </span>
                                <> {blockReason}</>
                              </div>
                            )}
                          </div>
                          {/* Per-event attestation: open the reproduction /
                          verification panel for this event's signature. */}
                          {eventHasAttestation(ev) && canOpenVerification && (
                            <button
                              type="button"
                              className={cn(
                                "shrink-0 self-start rounded-badge p-1 text-muted-lt transition-colors duration-[180ms] hover:text-accent focus-visible:text-accent",
                                verifyEventId === ev.id && "text-accent",
                              )}
                              aria-label={
                                ev.signed
                                  ? t("detail.dialog.timeline.verifySigned")
                                  : t("detail.dialog.timeline.verifyUnsigned")
                              }
                              title={
                                ev.signed
                                  ? t("detail.dialog.timeline.verifySigned")
                                  : t("detail.dialog.timeline.verifyUnsigned")
                              }
                              onClick={() => setVerifyEventId(ev.id)}
                            >
                              <KeyRound
                                className={cn(
                                  "h-3.5 w-3.5",
                                  !ev.signed && "opacity-60",
                                )}
                              />
                            </button>
                          )}
                          {/* Re-issue the engine action this event recorded:
                          a submission clones the order, a fill clones the report. */}
                          {ev.type === "submitted" && canClone && (
                            <Button
                              variant="ghost"
                              size="sm"
                              className="shrink-0 self-start"
                              aria-label={t("clone.orderAriaLabel", {
                                orderExternalId,
                              })}
                              onClick={() => {
                                onCloneOrder(
                                  orderInitialValues(
                                    state.order,
                                    state.venueOrder?.connection,
                                  ),
                                );
                                onClose();
                              }}
                            >
                              <GitFork className="h-3.5 w-3.5" />
                            </Button>
                          )}
                          {canUseExecutionActions &&
                            canSubmitExecReport &&
                            !venueOrder &&
                            ev.type === "fill" &&
                            ev.fillQuantity !== undefined && (
                              <Button
                                variant="ghost"
                                size="sm"
                                className="shrink-0 self-start"
                                aria-label={t(
                                  "clone.execReportEventAriaLabel",
                                  { orderExternalId },
                                )}
                                onClick={() =>
                                  onCloneExecReport(orderExternalId, {
                                    status: asExecReportOrderStatus(
                                      ev.orderStatus,
                                    ),
                                    quantity: ev.fillQuantity ?? "",
                                    price: ev.fillPrice ?? "",
                                    lockPrice: ev.fillLockPrice ?? "",
                                    leavesQuantity: ev.leavesQuantity ?? "",
                                    commission: ev.commission,
                                  })
                                }
                              >
                                <GitFork className="h-3.5 w-3.5" />
                              </Button>
                            )}
                        </li>
                      );
                    })}
                  </ol>
                )}
              </div>

              {/* Trades - always shown so the order→trades grouping is clear */}
              <div>
                <p className="mb-2 text-[0.6875rem] font-bold uppercase tracking-[0.07em] text-muted">
                  {t("detail.dialog.trades.sectionTitle")}
                </p>
                {state.trades.length === 0 ? (
                  <p className="text-xs text-muted-lt">
                    {t(
                      venueOrder
                        ? "detail.dialog.trades.emptyVenue"
                        : "detail.dialog.trades.empty",
                    )}
                  </p>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow className="hover:bg-transparent">
                        <TableHead>
                          <ColumnHeader
                            description={t(
                              "table.columnDescriptions.externalId",
                            )}
                          >
                            {t("table.externalId")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead>
                          <ColumnHeader
                            description={t("table.columnDescriptions.qty")}
                          >
                            {t("table.qty")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead>
                          <ColumnHeader
                            description={t("table.columnDescriptions.price")}
                          >
                            {t("table.price")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead>
                          <ColumnHeader
                            description={t(
                              "table.columnDescriptions.lockPrice",
                            )}
                          >
                            {t("table.lockPrice")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead>
                          <ColumnHeader
                            description={t(
                              "table.columnDescriptions.commission",
                            )}
                          >
                            {t("table.commission")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead>
                          <ColumnHeader
                            description={t("table.columnDescriptions.source")}
                          >
                            {t("table.source")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead>
                          <ColumnHeader
                            description={t("table.columnDescriptions.time")}
                          >
                            {t("table.time")}
                          </ColumnHeader>
                        </TableHead>
                        <TableHead className="text-right" />
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {state.trades.map((trade) => (
                        <TableRow
                          key={trade.id}
                          className="hover:bg-transparent"
                        >
                          <TableCell className="nums max-w-64 text-xs text-muted-lt">
                            <IdCell
                              value={trade.id}
                              copyTitle={t("common:rowActions.copyId")}
                              copiedTitle={t("common:rowActions.copiedId")}
                            />
                          </TableCell>
                          <TableCell className="nums text-xs">
                            {formatDecimal(trade.quantity)}
                          </TableCell>
                          <TableCell className="nums text-xs">
                            {formatDecimal(trade.price)}
                          </TableCell>
                          <TableCell className="nums text-xs text-muted-lt">
                            {trade.lockPrice
                              ? formatDecimal(trade.lockPrice)
                              : tc("value.none")}
                          </TableCell>
                          <TableCell className="nums text-xs text-muted-lt">
                            {tradeCommissionLabel(trade) || tc("value.none")}
                          </TableCell>
                          <TableCell>
                            <Badge>{sourceLabel(trade.source)}</Badge>
                          </TableCell>
                          <TableCell className="nums whitespace-nowrap text-xs text-muted-lt">
                            {formatDateTime(trade.at)}
                          </TableCell>
                          <TableCell className="text-right">
                            {canUseExecutionActions &&
                              canSubmitExecReport &&
                              !venueOrder && (
                                <RowActions>
                                  <CloneButton
                                    title={t("clone.execReportAriaLabel", {
                                      tradeId: trade.id,
                                    })}
                                    onClick={() =>
                                      onCloneExecReport(orderExternalId, {
                                        quantity: trade.quantity,
                                        price: trade.price,
                                        lockPrice: trade.lockPrice,
                                        commission: trade.commission,
                                        leaves: state.order.leavesQuantity,
                                      })
                                    }
                                  />
                                </RowActions>
                              )}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </div>

              {canUseWorkflowShortcut && (canConfirm || canCancel) && (
                <div className="flex flex-col gap-y-3 rounded-card border border-border bg-surface-2 p-3">
                  <div>
                    <h4 className="text-xs font-bold text-text">
                      {t("detail.dialog.workflow.title")}
                    </h4>
                    <p className="mt-0.5 text-[0.6875rem] text-muted">
                      {t("detail.dialog.workflow.description")}
                    </p>
                  </div>
                  {shortcutError && (
                    <ErrorBanner
                      message={shortcutError}
                      onDismiss={() => setShortcutError(null)}
                    />
                  )}
                  <div className="flex gap-2">
                    {canConfirm && (
                      <Button
                        size="sm"
                        onClick={() => void runWorkflowShortcut("confirm")}
                        disabled={shortcutAction !== null}
                      >
                        {shortcutAction === "confirm"
                          ? t("detail.dialog.workflow.confirmBusy")
                          : t("detail.dialog.workflow.confirm")}
                      </Button>
                    )}
                    {canCancel && !cancelFormOpen && (
                      <Button
                        variant="outline"
                        size="sm"
                        className="text-[var(--danger)] hover:border-[var(--danger)] hover:text-[var(--danger)]"
                        onClick={() => setCancelFormOpen(true)}
                        disabled={shortcutAction !== null}
                      >
                        {t("detail.dialog.workflow.cancel")}
                      </Button>
                    )}
                  </div>
                  {canCancel && cancelFormOpen && (
                    <div className="flex flex-col gap-y-2 border-t border-border pt-3">
                      <div className="flex flex-col gap-y-1.5">
                        <Label htmlFor="workflow-cancel-leaves">
                          {t("execReport.dialog.leavesQty")}
                        </Label>
                        <NumberStepper
                          id="workflow-cancel-leaves"
                          value={cancelLeavesQuantity}
                          valueType="quantity"
                          onChange={setCancelLeavesQuantity}
                          customValidity={
                            cancelLeavesQuantity === cancelLeavesQuantity.trim()
                              ? ""
                              : t("execReport.dialog.leavesInvalid")
                          }
                          placeholder={t(
                            "execReport.dialog.leavesQtyPlaceholder",
                          )}
                          disabled={shortcutAction !== null}
                          onClear={() => setCancelLeavesQuantity("")}
                          clearLabel={tc("filters.clearField")}
                        />
                        {!cancelLeavesValid && (
                          <p className="text-[0.6875rem] text-muted">
                            {t("execReport.dialog.leavesInvalid")}
                          </p>
                        )}
                      </div>
                      <Button
                        variant="outline"
                        size="sm"
                        className="text-[var(--danger)] hover:border-[var(--danger)] hover:text-[var(--danger)]"
                        onClick={() => void runWorkflowShortcut("cancel")}
                        disabled={shortcutAction !== null || !cancelLeavesValid}
                      >
                        {shortcutAction === "cancel"
                          ? t("detail.dialog.workflow.cancelBusy")
                          : t("detail.dialog.workflow.cancel")}
                      </Button>
                    </div>
                  )}
                </div>
              )}

              <DialogFooter>
                {canUseExecutionActions &&
                  canSubmitExecReport &&
                  !venueOrder && (
                    <Button
                      variant="outline"
                      size="sm"
                      className="sm:mr-auto"
                      onClick={() =>
                        onExecReport(
                          orderExternalId,
                          execReportInitialValuesFromOrder(
                            state.order,
                            state.events,
                          ),
                        )
                      }
                    >
                      {t("detail.dialog.trades.submitExecReport")}
                    </Button>
                  )}
                {state.phase === "ready" && canClone && (
                  <Button
                    variant="outline"
                    size="sm"
                    aria-label={t("clone.orderAriaLabel", { orderExternalId })}
                    onClick={() => {
                      onCloneOrder(
                        orderInitialValues(
                          state.order,
                          state.venueOrder?.connection,
                        ),
                      );
                      onClose();
                    }}
                  >
                    <GitFork className="h-3.5 w-3.5" />
                    {t("clone.orderButton")}
                  </Button>
                )}
                <Button size="sm" onClick={onClose}>
                  {tc("actions.close")}
                </Button>
              </DialogFooter>
            </div>
          )}
        </DialogContent>
      </Dialog>

      <OrderVerificationPanel
        orderExternalId={
          state.phase === "ready" && verifyEventId !== null
            ? orderExternalId
            : null
        }
        eventId={verifyEventId}
        open={verifyEventId !== null}
        onOpenChange={(next) => {
          if (!next) {
            setVerifyEventId(null);
          }
        }}
      />
    </>
  );
}

// ---------------------------------------------------------------------------
// Orders table
// ---------------------------------------------------------------------------

/** A side in a table row: plain text in its buy or sell colour. */
function SideText({ side }: { side: OrderSide }) {
  return (
    <span
      className={cn(
        "text-xs font-medium",
        side === "buy" ? "text-buy" : "text-sell",
      )}
    >
      {sideLabel(side)}
    </span>
  );
}

interface OrdersTableProps {
  venueLabels?: ReadonlyMap<string, string>;
  orders: Order[];
  activeSort?: string;
  activeOrder?: SortOrder;
  onSortChange: (sort: string, order: SortDirection) => void;
  onRowClick: (order: Order) => void;
  onFilterAccount: (account: string) => void;
  onFilterInstrument: (baseAsset: string, quoteAsset: string) => void;
  onClone: (values: OrderInitialValues) => void;
}

function OrdersTable({
  venueLabels,
  orders,
  activeSort,
  activeOrder,
  onSortChange,
  onRowClick,
  onFilterAccount,
  onFilterInstrument,
  onClone,
}: OrdersTableProps) {
  const { t } = useTranslation("orders");
  const { t: tc } = useTranslation();
  const { showsAccounts } = accountScope();
  const can = useCan();
  const canOpenDetail = can("orders.get");
  const canClone = allowedSubmitTabs(can).length > 0;
  const rowRefs = useRef<Array<HTMLTableRowElement | null>>([]);
  const [selectedIndex, setSelectedIndex] = useState(0);

  const focusRow = (index: number) => {
    rowRefs.current[index]?.focus();
  };

  const onRowKeyDown = (
    event: KeyboardEvent<HTMLTableRowElement>,
    index: number,
    order: Order,
  ) => {
    if (event.key === "Enter") {
      event.preventDefault();
      if (canOpenDetail) {
        onRowClick(order);
      }
      return;
    }
    if (event.key === "ArrowDown" || event.key === "j") {
      event.preventDefault();
      const next = Math.min(index + 1, orders.length - 1);
      setSelectedIndex(next);
      focusRow(next);
      return;
    }
    if (event.key === "ArrowUp" || event.key === "k") {
      event.preventDefault();
      const next = Math.max(index - 1, 0);
      setSelectedIndex(next);
      focusRow(next);
    }
  };

  // Amount label: "100 qty" or "500 vol".
  function amountLabel(kind: string, value: string): string {
    return t(kind === "quantity" ? "amount.qty" : "amount.vol", {
      value: formatDecimal(value),
    });
  }

  // Price display: empty string or "0" → "market".
  function priceLabel(price: string): string {
    if (!price || price === "0") {
      return t("price.market");
    }
    return formatDecimal(price);
  }

  return (
    <Table>
      {/* Long column names wrap between words to leave room for every column. */}
      <TableHeader className="[&_span]:whitespace-normal [&_span]:break-keep">
        <TableRow className="hover:bg-transparent">
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.externalId")}
            >
              {t("table.externalId")}
            </ColumnHeader>
          </TableHead>
          {showsAccounts && (
            <TableHead>
              <SortableHeader
                field="account"
                label={t("table.account")}
                description={t("table.columnDescriptions.account")}
                direction={sortDirection(activeSort, activeOrder, "account")}
                onSort={onSortChange}
              />
            </TableHead>
          )}
          <TableHead>
            <SortableHeader
              field="baseAsset"
              label={t("table.instrument")}
              description={t("table.columnDescriptions.instrument")}
              direction={sortDirection(activeSort, activeOrder, "baseAsset")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead className="orders-side-cell">
            <SortableHeader
              field="side"
              label={t("table.side")}
              description={t("table.columnDescriptions.side")}
              direction={sortDirection(activeSort, activeOrder, "side")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <SortableHeader
              field="amountValue"
              label={t("table.amount")}
              description={t("table.columnDescriptions.amount")}
              direction={sortDirection(activeSort, activeOrder, "amountValue")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <SortableHeader
              field="price"
              label={t("table.price")}
              description={t("table.columnDescriptions.price")}
              direction={sortDirection(activeSort, activeOrder, "price")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.displayPrice")}
            >
              {t("table.displayPrice")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.commission")}
            >
              {t("table.commission")}
            </ColumnHeader>
          </TableHead>
          <TableHead className="w-[var(--orders-status-column-width)]">
            <SortableHeader
              field="status"
              label={t("table.status")}
              description={t("table.columnDescriptions.status")}
              direction={sortDirection(activeSort, activeOrder, "status")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <SortableHeader
              field="source"
              label={t("table.source")}
              description={t("table.columnDescriptions.source")}
              direction={sortDirection(activeSort, activeOrder, "source")}
              onSort={onSortChange}
            />
          </TableHead>
          {venueLabels && (
            <TableHead>
              <ColumnHeader description={t("table.columnDescriptions.venue")}>
                {t("table.venue")}
              </ColumnHeader>
            </TableHead>
          )}
          <TableHead>
            <SortableHeader
              field="at"
              label={t("table.time")}
              description={t("table.columnDescriptions.time")}
              direction={sortDirection(activeSort, activeOrder, "at")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead className="text-right" />
        </TableRow>
      </TableHeader>
      <TableBody>
        {orders.map((order, index) => (
          <TableRow
            key={order.id}
            tone={
              statusVariant(order.status) === "danger" ? "danger" : undefined
            }
            ref={(node) => {
              rowRefs.current[index] = node;
            }}
            tabIndex={0}
            className={cn(
              "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring",
              canOpenDetail && "cursor-pointer",
              selectedIndex === index && "ring-1 ring-inset ring-ring",
            )}
            onClick={canOpenDetail ? () => onRowClick(order) : undefined}
            onFocus={() => setSelectedIndex(index)}
            onKeyDown={(event) => onRowKeyDown(event, index, order)}
          >
            <TableCell className="max-w-44 text-muted-lt">
              <div className="flex min-w-0 items-center gap-1">
                <IdCell
                  value={order.id}
                  copyTitle={t("common:rowActions.copyId")}
                  copiedTitle={t("common:rowActions.copiedId")}
                />
                {order.signed && (
                  <span
                    className="shrink-0"
                    role="img"
                    aria-label={t("table.signedIndicator")}
                    title={t("table.signedIndicator")}
                  >
                    <KeyRound className="h-3.5 w-3.5 text-muted-lt" />
                  </span>
                )}
                {order.dropCopy && (
                  <Badge variant="danger" className="shrink-0">
                    {t("dropCopy.badge")}
                  </Badge>
                )}
              </div>
            </TableCell>
            {showsAccounts && (
              <TableCell className="nums text-xs">
                <div className="flex min-w-0 items-center gap-1">
                  <IdCell
                    value={order.account}
                    copyTitle={t("common:rowActions.copyId")}
                    copiedTitle={t("common:rowActions.copiedId")}
                  />
                  <span className="ml-auto flex shrink-0 items-center">
                    <FilterByButton
                      size={28}
                      title={tc("rowActions.filterByTitle", {
                        field: order.account,
                      })}
                      href={ordersFilterHref({ account: order.account })}
                      onClick={() => onFilterAccount(order.account)}
                    />
                  </span>
                </div>
              </TableCell>
            )}
            <TableCell className="text-xs">
              <div className="flex min-w-0 items-center gap-1">
                <span className="min-w-0 truncate">
                  {instrument(order.baseAsset, order.quoteAsset)}
                </span>
                <span className="ml-auto flex shrink-0 items-center">
                  <FilterByButton
                    size={28}
                    title={tc("rowActions.filterByTitle", {
                      field: instrument(order.baseAsset, order.quoteAsset),
                    })}
                    href={ordersFilterHref({
                      baseAsset: order.baseAsset,
                      quoteAsset: order.quoteAsset,
                    })}
                    onClick={() =>
                      onFilterInstrument(order.baseAsset, order.quoteAsset)
                    }
                  />
                </span>
              </div>
            </TableCell>
            <TableCell className="orders-side-cell">
              <SideText side={order.side} />
            </TableCell>
            <TableCell className="nums text-xs">
              {amountLabel(order.amountKind, order.amountValue)}
            </TableCell>
            <TableCell className="nums text-xs">
              {priceLabel(order.price)}
            </TableCell>
            <TableCell className="nums text-xs text-muted-lt">
              {order.displayPrice !== ""
                ? formatDecimal(order.displayPrice)
                : tc("value.none")}
            </TableCell>
            <TableCell className="nums text-xs text-muted-lt">
              {commissionLabel(order.commissionSubtotals) || tc("value.none")}
            </TableCell>
            <TableCell className="w-[var(--orders-status-column-width)]">
              <Badge variant={statusVariant(order.status)}>
                {statusLabel(order.status)}
              </Badge>
            </TableCell>
            <TableCell>
              <Badge>{sourceLabel(order.source)}</Badge>
            </TableCell>
            {venueLabels && (
              <TableCell className="whitespace-nowrap text-xs text-muted-lt">
                {order.venueConnection
                  ? venueConnectionLabel(venueLabels, order.venueConnection)
                  : tc("value.none")}
              </TableCell>
            )}
            <TableCell className="nums text-xs text-muted-lt">
              <SplitTime iso={order.at} />
            </TableCell>
            <TableCell
              className="text-right"
              onClick={(event) => event.stopPropagation()}
            >
              <RowActions>
                {canOpenDetail && (
                  <ViewEntityButton
                    title={tc("rowActions.viewTitle", {
                      entity: order.id,
                    })}
                    href={ordersFilterHref({ order: order.id })}
                    onClick={() => onRowClick(order)}
                  />
                )}
                {canClone && (
                  <CloneButton
                    title={t("clone.orderAriaLabel", {
                      orderExternalId: order.id,
                    })}
                    onClick={() =>
                      onClone(orderInitialValues(order, order.venueConnection))
                    }
                  />
                )}
              </RowActions>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

// ---------------------------------------------------------------------------
// Trades table
// ---------------------------------------------------------------------------

interface TradesTableProps {
  venueLabels?: ReadonlyMap<string, string>;
  trades: Trade[];
  activeSort?: string;
  activeOrder?: SortOrder;
  onSortChange: (sort: string, order: SortDirection) => void;
  onOrderClick: (orderExternalId: string) => void;
  onFilterAccount: (account: string) => void;
  onFilterInstrument: (baseAsset: string, quoteAsset: string) => void;
  onCloneExecReport: (
    orderExternalId: string,
    values: ExecReportInitialValues,
  ) => void;
}

function TradesTable({
  venueLabels,
  trades,
  activeSort,
  activeOrder,
  onSortChange,
  onOrderClick,
  onFilterAccount,
  onFilterInstrument,
  onCloneExecReport,
}: TradesTableProps) {
  const { t } = useTranslation("orders");
  const { t: tc } = useTranslation();
  const { showsAccounts } = accountScope();
  const openInNewTabHint = useOpenInNewTabHint();
  const can = useCan();
  const canOpenDetail = can("orders.get");
  const canSubmitExecReport = can("orders.execution-reports.post");
  const rowRefs = useRef<Array<HTMLTableRowElement | null>>([]);
  const [selectedIndex, setSelectedIndex] = useState(0);

  const focusRow = (index: number) => {
    rowRefs.current[index]?.focus();
  };

  const onRowKeyDown = (
    event: KeyboardEvent<HTMLTableRowElement>,
    index: number,
    trade: Trade,
  ) => {
    if (event.key === "Enter") {
      event.preventDefault();
      if (canOpenDetail) {
        onOrderClick(trade.order);
      }
      return;
    }
    if (event.key === "ArrowDown" || event.key === "j") {
      event.preventDefault();
      const next = Math.min(index + 1, trades.length - 1);
      setSelectedIndex(next);
      focusRow(next);
      return;
    }
    if (event.key === "ArrowUp" || event.key === "k") {
      event.preventDefault();
      const next = Math.max(index - 1, 0);
      setSelectedIndex(next);
      focusRow(next);
    }
  };

  const onOrderLinkClick = (
    event: MouseEvent<HTMLAnchorElement>,
    orderExternalId: string,
  ) => {
    if (event.metaKey || event.ctrlKey) {
      return;
    }
    event.preventDefault();
    onOrderClick(orderExternalId);
  };

  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.externalId")}
            >
              {t("table.externalId")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <ColumnHeader description={t("table.columnDescriptions.order")}>
              {t("table.order")}
            </ColumnHeader>
          </TableHead>
          {showsAccounts && (
            <TableHead>
              <SortableHeader
                field="account"
                label={t("table.account")}
                description={t("table.columnDescriptions.account")}
                direction={sortDirection(activeSort, activeOrder, "account")}
                onSort={onSortChange}
              />
            </TableHead>
          )}
          <TableHead>
            <SortableHeader
              field="baseAsset"
              label={t("table.instrument")}
              description={t("table.columnDescriptions.instrument")}
              direction={sortDirection(activeSort, activeOrder, "baseAsset")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead className="trades-side-cell">
            <SortableHeader
              field="side"
              label={t("table.side")}
              description={t("table.columnDescriptions.side")}
              direction={sortDirection(activeSort, activeOrder, "side")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <SortableHeader
              field="quantity"
              label={t("table.qty")}
              description={t("table.columnDescriptions.qty")}
              direction={sortDirection(activeSort, activeOrder, "quantity")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <SortableHeader
              field="price"
              label={t("table.price")}
              description={t("table.columnDescriptions.price")}
              direction={sortDirection(activeSort, activeOrder, "price")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <SortableHeader
              field="lockPrice"
              label={t("table.lockPrice")}
              description={t("table.columnDescriptions.lockPrice")}
              direction={sortDirection(activeSort, activeOrder, "lockPrice")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead>
            <ColumnHeader
              description={t("table.columnDescriptions.commission")}
            >
              {t("table.commission")}
            </ColumnHeader>
          </TableHead>
          <TableHead>
            <SortableHeader
              field="source"
              label={t("table.source")}
              description={t("table.columnDescriptions.source")}
              direction={sortDirection(activeSort, activeOrder, "source")}
              onSort={onSortChange}
            />
          </TableHead>
          {venueLabels && (
            <TableHead>
              <ColumnHeader description={t("table.columnDescriptions.venue")}>
                {t("table.venue")}
              </ColumnHeader>
            </TableHead>
          )}
          <TableHead>
            <SortableHeader
              field="at"
              label={t("table.time")}
              description={t("table.columnDescriptions.time")}
              direction={sortDirection(activeSort, activeOrder, "at")}
              onSort={onSortChange}
            />
          </TableHead>
          <TableHead className="text-right" />
        </TableRow>
      </TableHeader>
      <TableBody>
        {trades.map((trade, index) => (
          <TableRow
            key={trade.id}
            ref={(node) => {
              rowRefs.current[index] = node;
            }}
            tabIndex={0}
            className={cn(
              "hover:bg-transparent focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring",
              selectedIndex === index && "ring-1 ring-inset ring-ring",
            )}
            onFocus={() => setSelectedIndex(index)}
            onKeyDown={(event) => onRowKeyDown(event, index, trade)}
          >
            <TableCell className="max-w-64 text-muted-lt">
              <IdCell
                value={trade.id}
                copyTitle={t("common:rowActions.copyId")}
                copiedTitle={t("common:rowActions.copiedId")}
              />
            </TableCell>
            <TableCell className="max-w-64">
              <IdCell
                value={trade.order}
                copyTitle={t("common:rowActions.copyId")}
                copiedTitle={t("common:rowActions.copiedId")}
              >
                {canOpenDetail ? (
                  <a
                    className="nums text-xs text-accent underline-offset-2 hover:underline"
                    href={ordersFilterHref({ order: trade.order })}
                    title={`${tc("rowActions.viewTitle", {
                      entity: trade.order,
                    })}\n${openInNewTabHint}`}
                    onClick={(event) => onOrderLinkClick(event, trade.order)}
                  >
                    {trade.order}
                  </a>
                ) : undefined}
              </IdCell>
            </TableCell>
            {showsAccounts && (
              <TableCell className="nums text-xs">
                <div className="flex min-w-0 items-center gap-1">
                  <IdCell
                    value={trade.account}
                    copyTitle={t("common:rowActions.copyId")}
                    copiedTitle={t("common:rowActions.copiedId")}
                  />
                  <span className="ml-auto flex shrink-0 items-center">
                    <FilterByButton
                      size={28}
                      title={tc("rowActions.filterByTitle", {
                        field: trade.account,
                      })}
                      href={ordersFilterHref({
                        tab: "trades",
                        account: trade.account,
                      })}
                      onClick={() => onFilterAccount(trade.account)}
                    />
                  </span>
                </div>
              </TableCell>
            )}
            <TableCell className="text-xs">
              <div className="flex min-w-0 items-center gap-1">
                <IdCell
                  value={instrument(trade.baseAsset, trade.quoteAsset)}
                  copyTitle={t("common:rowActions.copyId")}
                  copiedTitle={t("common:rowActions.copiedId")}
                />
                <span className="ml-auto flex shrink-0 items-center">
                  <FilterByButton
                    size={28}
                    title={tc("rowActions.filterByTitle", {
                      field: instrument(trade.baseAsset, trade.quoteAsset),
                    })}
                    href={ordersFilterHref({
                      tab: "trades",
                      baseAsset: trade.baseAsset,
                      quoteAsset: trade.quoteAsset,
                    })}
                    onClick={() =>
                      onFilterInstrument(trade.baseAsset, trade.quoteAsset)
                    }
                  />
                </span>
              </div>
            </TableCell>
            <TableCell className="trades-side-cell">
              <SideText side={trade.side} />
            </TableCell>
            <TableCell className="nums text-xs">
              {formatDecimal(trade.quantity)}
            </TableCell>
            <TableCell className="nums text-xs">
              {formatDecimal(trade.price)}
            </TableCell>
            <TableCell className="nums text-xs text-muted-lt">
              {trade.lockPrice
                ? formatDecimal(trade.lockPrice)
                : tc("value.none")}
            </TableCell>
            <TableCell className="nums text-xs text-muted-lt">
              {tradeCommissionLabel(trade) || tc("value.none")}
            </TableCell>
            <TableCell>
              <Badge>{sourceLabel(trade.source)}</Badge>
            </TableCell>
            {venueLabels && (
              <TableCell className="whitespace-nowrap text-xs text-muted-lt">
                {trade.venueConnection
                  ? venueConnectionLabel(venueLabels, trade.venueConnection)
                  : tc("value.none")}
              </TableCell>
            )}
            <TableCell className="nums whitespace-nowrap text-xs text-muted-lt">
              {formatDateTime(trade.at)}
            </TableCell>
            <TableCell className="text-right">
              <RowActions>
                {canSubmitExecReport && (
                  <CloneButton
                    title={t("clone.execReportAriaLabel", {
                      tradeId: trade.id,
                    })}
                    onClick={() =>
                      onCloneExecReport(trade.order, {
                        quantity: trade.quantity,
                        price: trade.price,
                        lockPrice: trade.lockPrice,
                        commission: trade.commission,
                      })
                    }
                  />
                )}
              </RowActions>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

// ---------------------------------------------------------------------------
// Filter bar
// ---------------------------------------------------------------------------

const SOURCES = ["", "panel", "api", "mcp", "system"] as const;

function sharedOrderFilters(reader: LinkFilters) {
  return {
    side: reader.one("side", ["all", "buy", "sell"], "all"),
    source: reader.one("source", [...SOURCES, "_all"], ""),
  };
}

function normalizeSourceFilter(value: string): Source | undefined {
  if (value === "" || value === "_all") {
    return undefined;
  }
  return value as Source;
}

function appendShareParam(
  query: URLSearchParams,
  key: string,
  value: string | undefined,
  defaultValue = "",
) {
  if (value !== undefined && value !== "" && value !== defaultValue) {
    query.set(key, value);
  }
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) {
    return false;
  }
  const tag = target.tagName.toLowerCase();
  return (
    target.isContentEditable ||
    tag === "input" ||
    tag === "select" ||
    tag === "textarea" ||
    tag === "button"
  );
}

function dateTimeFilter(value: string): string | undefined {
  const trimmed = value.trim();
  if (trimmed === "") {
    return undefined;
  }
  const date = new Date(trimmed);
  if (Number.isNaN(date.getTime())) {
    return undefined;
  }
  return date.toISOString();
}

function addAmountRange(
  filter: OrderListFilters,
  mode: RangeFilterMode,
  min: string,
  max: string,
) {
  if (mode === "greater_than" && min !== "") {
    filter.amountMode = mode;
    filter.amountMin = min;
  } else if (
    (mode === "lt" || mode === "lte" || mode === "less_than") &&
    min !== ""
  ) {
    filter.amountMode = mode;
    filter.amountMax = min;
  } else if (mode === "between" && min !== "" && max !== "") {
    filter.amountMode = mode;
    filter.amountMin = min;
    filter.amountMax = max;
  }
}

function addPriceRange(
  filter: OrderListFilters,
  mode: RangeFilterMode,
  min: string,
  max: string,
) {
  if (mode === "greater_than" && min !== "") {
    filter.priceMode = mode;
    filter.priceMin = min;
  } else if (
    (mode === "lt" || mode === "lte" || mode === "less_than") &&
    min !== ""
  ) {
    filter.priceMode = mode;
    filter.priceMax = min;
  } else if (mode === "between" && min !== "" && max !== "") {
    filter.priceMode = mode;
    filter.priceMin = min;
    filter.priceMax = max;
  }
}

function addAtRange(
  filter: OrderListFilters,
  mode: RangeFilterMode,
  min: string | undefined,
  max: string | undefined,
) {
  if (mode === "greater_than" && min !== undefined) {
    filter.atMode = mode;
    filter.atMin = min;
  } else if (
    (mode === "lt" ||
      mode === "lte" ||
      mode === "less_than" ||
      mode === "before") &&
    min !== undefined
  ) {
    filter.atMode = mode;
    filter.atMax = min;
  } else if (mode === "between" && min !== undefined && max !== undefined) {
    filter.atMode = mode;
    filter.atMin = min;
    filter.atMax = max;
  }
}

function RangeFilterControls({
  label,
  refused,
  mode,
  min,
  max,
  inputType = "text",
  onMode,
  onMin,
  onMax,
}: {
  label: string;
  refused: boolean;
  mode: RangeFilterMode;
  min: string;
  max: string;
  inputType?: "text" | "datetime-local";
  onMode: (value: RangeFilterMode) => void;
  onMin: (value: string) => void;
  onMax: (value: string) => void;
}) {
  const { t } = useTranslation("orders");
  const { t: tc } = useTranslation("common");
  const activeMode: RangeFilterMode = mode === "all" ? "greater_than" : mode;
  const rangeOperators = [
    {
      value: "greater_than",
      label: t("filter.range.greater_than"),
      sign: ">",
    },
    { value: "less_than", label: t("filter.range.less_than"), sign: "<" },
    { value: "between", label: t("filter.range.between") },
  ];
  const firstValue = activeMode === "less_than" ? max : min;
  const secondValue = activeMode === "between" ? max : "";
  const updateMode = (next: string) => {
    const nextMode = next as RangeFilterMode;
    onMode(nextMode);
    if (nextMode === "greater_than") {
      onMax("");
    } else if (nextMode === "less_than") {
      onMin("");
    }
  };
  const updateFirst = (value: string) => {
    if (mode === "all") {
      onMode(activeMode);
    }
    if (activeMode === "less_than") {
      onMax(value);
    } else {
      onMin(value);
    }
  };
  const updateSecond = (value: string) => {
    if (mode === "all") {
      onMode(activeMode);
    }
    onMax(value);
  };
  return (
    <div className="grid gap-1">
      <FieldLabel>{label}</FieldLabel>
      {inputType === "datetime-local" ? (
        <TimeRangeFilter
          operator={activeMode}
          refused={refused && mode === "all"}
          operators={rangeOperators}
          operatorAriaLabel={label}
          from={firstValue}
          to={secondValue}
          fluid
          showPresets={false}
          clearLabel={tc("filters.clearField")}
          onOperatorChange={updateMode}
          onFromChange={updateFirst}
          onToChange={updateSecond}
        />
      ) : (
        <NumberRangeFilter
          operator={activeMode}
          refused={refused && mode === "all"}
          operators={rangeOperators}
          operatorAriaLabel={label}
          min={firstValue}
          max={secondValue}
          fluid
          clearLabel={tc("filters.clearField")}
          onOperatorChange={updateMode}
          onMinChange={updateFirst}
          onMaxChange={updateSecond}
        />
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Main page
// ---------------------------------------------------------------------------

type TabId = "orders" | "trades";

type OrderAdvancedFilterDraft = {
  venue: string;
  amountMode: RangeFilterMode;
  amountMin: string;
  amountMax: string;
  priceMode: RangeFilterMode;
  priceMin: string;
  priceMax: string;
  atMode: RangeFilterMode;
  atMin: string;
  atMax: string;
};

type TradeAdvancedFilterDraft = {
  venue: string;
  atMode: RangeFilterMode | "";
  atMin: string;
  atMax: string;
  quantityMode: RangeFilterMode | "";
  quantityMin: string;
  quantityMax: string;
  priceMode: RangeFilterMode | "";
  priceMin: string;
  priceMax: string;
  lockPriceMode: RangeFilterMode | "";
  lockPriceMin: string;
  lockPriceMax: string;
};

function rangeFilterControlsValid(
  mode: RangeFilterMode,
  min: string,
  max: string,
): boolean {
  const activeMode = mode === "all" ? "greater_than" : mode;
  const firstValue = activeMode === "less_than" ? max : min;
  const secondValue = activeMode === "between" ? max : "";
  return isDecimalRangeValid(activeMode, firstValue, secondValue);
}

/** The advanced-dialog status filter: checkboxes grouped by lifecycle phase,
 *  plus per-group quick selects and a reset. Multi-select over a status set;
 *  an empty selection means no status filter. */
function OrderStatusFilterGroup({
  selected,
  onChange,
}: {
  selected: OrderStatusValue[];
  onChange: (next: OrderStatusValue[]) => void;
}) {
  const { t } = useTranslation("orders");

  const toggle = (status: OrderStatusValue, checked: boolean) => {
    const next = new Set(selected);
    if (checked) {
      next.add(status);
    } else {
      next.delete(status);
    }
    onChange(ALL_ORDER_STATUSES.filter((value) => next.has(value)));
  };

  const renderGroup = (title: string, group: readonly OrderStatusValue[]) => {
    const nextWithoutGroup = selected.filter(
      (status) => !group.includes(status),
    );
    const nextWithGroup = ALL_ORDER_STATUSES.filter(
      (status) => selected.includes(status) || group.includes(status),
    );
    return (
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <FieldLabel>{title}</FieldLabel>
          <div className="flex flex-wrap gap-1">
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-5 px-1.5 text-[0.625rem]"
              onClick={() => onChange(nextWithGroup)}
            >
              {t("filter.status.selectAll")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-5 px-1.5 text-[0.625rem]"
              onClick={() => onChange(nextWithoutGroup)}
            >
              {t("filter.status.clearAll")}
            </Button>
          </div>
        </div>
        <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3">
          {group.map((status) => (
            <label
              key={status}
              className="flex cursor-pointer select-none items-center gap-2 text-xs text-text"
            >
              <input
                type="checkbox"
                checked={selected.includes(status)}
                onChange={(e) => toggle(status, e.target.checked)}
                className="accent-[var(--accent)]"
              />
              {t(`filter.status.${status}`)}
            </label>
          ))}
        </div>
      </div>
    );
  };

  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <FieldLabel>{t("filter.statusLabel")}</FieldLabel>
        <div className="flex flex-wrap gap-1">
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-5 px-1.5 text-[0.625rem]"
            onClick={() => onChange([...ALL_ORDER_STATUSES])}
          >
            {t("filter.status.selectAll")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-5 px-1.5 text-[0.625rem]"
            onClick={() => onChange([])}
          >
            {t("filter.status.clearAll")}
          </Button>
        </div>
      </div>
      {renderGroup(t("filter.status.groupActive"), ACTIVE_ORDER_STATUSES)}
      {renderGroup(t("filter.status.groupFinalized"), TERMINAL_ORDER_STATUSES)}
    </div>
  );
}

export function Orders() {
  const [params] = useSearchParams();
  const filters = new URLSearchParams(params);
  filters.delete("order");
  return <OrdersPage key={filters.toString()} />;
}

function OrdersPage() {
  const { t } = useTranslation("orders");
  const { t: tc } = useTranslation("common");
  const { fetchAccounts, fetchOrderDetail } = useOfficerApi();
  const filterRegionRef = useRef<HTMLDivElement | null>(null);
  const advancedFilterDialogRef = useRef<HTMLDivElement | null>(null);
  const openedTradeExternalIdRef = useRef<string | null>(null);

  const [params, setSearchParams] = useSearchParams();
  const globalAccountFilter = useGlobalAccountFilter();
  const { showsAccounts } = accountScope();
  const can = useCan();
  const tabAllowed = {
    orders: can("orders.list.get"),
    trades: can("trades.list.get"),
  };
  // With both lists denied no list view, filter or list action is shown.
  const hasListTab = tabAllowed.orders || tabAllowed.trades;
  const canGetOrder = can("orders.get");
  const canListAccounts = can("accounts.list.get");
  const canAddOrder = allowedSubmitTabs(can).length > 0;
  const tradingResult = useTrading(can("trading.list.get"));
  const tradingSnapshot =
    tradingResult.load.state === "ready" ? tradingResult.load.data : null;
  const { labels: venueLabels, connections: venueConnections } =
    useVenueConnectionLabels(tradingSnapshot);
  // A deep link from the Assets screen lands on the trades tab when asked
  // (?tab=trades) and seeds the matching base-asset filter on both tabs. A tab
  // whose list the host denies is never selected.
  const link = useLinkFilters(params, (reader) => {
    const orders = reader.forTab("orders");
    const trades = reader.forTab("trades");
    return {
      requested: reader.one("tab", ["orders", "trades"], "orders"),
      orders: {
        ...sharedOrderFilters(orders),
        statuses: orders.statuses(),
        amountMode: orders.one("amountMode", RANGE_MODES, "all"),
        price: orders.range("price", RANGE_MODES, NUMBER_FILTER_MODES, "all"),
        at: orders.range("at", RANGE_MODES, TIME_FILTER_MODES, "all"),
      },
      trades: {
        ...sharedOrderFilters(trades),
        price: trades.range("price", NUMBER_FILTER_MODES, RANGE_MODES, "eq"),
        at: trades.range("at", TIME_FILTER_MODES, RANGE_MODES, "after"),
        quantityMode: trades.one("quantityMode", NUMBER_FILTER_MODES, "eq"),
        lockPriceMode: trades.one("lockPriceMode", NUMBER_FILTER_MODES, "eq"),
      },
    };
  });
  const initialTab: TabId =
    tabAllowed.trades && (!tabAllowed.orders || link.requested === "trades")
      ? "trades"
      : "orders";
  const [selectedTab, setTab] = useState<TabId>(initialTab);
  const tab = tabAllowed[selectedTab] ? selectedTab : initialTab;
  const orderLink = link.orders;
  const tradeLink = link.trades;
  const activeLink = link.forTab(tab);
  const linkProblem = activeLink.problem;
  const initialBaseAsset = textParam(params.get("baseAsset")) ?? "";
  // While accounts are hidden the account filter stays empty, so no request,
  // export or share link from this page carries an account.
  const initialAccount = showsAccounts
    ? globalAccountFilter.account || textParam(params.get("account")) || ""
    : "";
  const initialVenue = normalizeVenueFilterValue(params.get("venue") ?? "");

  // Filter state - seeded from URL on mount
  const [orderAccount, setOrderAccount] = useState(initialAccount);
  const [orderAccountDraft, setOrderAccountDraft] = useState(initialAccount);
  const [orderSource, setOrderSource] = useState<string>(orderLink.source);
  const [orderVenue, setOrderVenue] = useState(initialVenue);
  const [orderSide, setOrderSide] = useState<"all" | OrderSide>(orderLink.side);
  // The applied status filter is a set; empty means "all statuses". The quick
  // buttons and the advanced checkbox group are shorthands over this one set.
  const [orderStatuses, setOrderStatuses] = useState<OrderStatusValue[]>(
    () => orderLink.statuses,
  );
  const [orderStatusesDraft, setOrderStatusesDraft] = useState<
    OrderStatusValue[]
  >(() => orderLink.statuses);
  const [orderBaseAsset, setOrderBaseAsset] = useState(initialBaseAsset);
  const [orderBaseAssetDraft, setOrderBaseAssetDraft] =
    useState(initialBaseAsset);
  const initialQuoteAsset = textParam(params.get("quoteAsset")) ?? "";
  const [orderQuoteAsset, setOrderQuoteAsset] = useState(initialQuoteAsset);
  const [orderQuoteAssetDraft, setOrderQuoteAssetDraft] =
    useState(initialQuoteAsset);
  const [orderAmountMode, setOrderAmountMode] = useState<RangeFilterMode>(
    orderLink.amountMode,
  );
  const [orderAmountMin, setOrderAmountMin] = useState(
    params.get("amountMin") ?? "",
  );
  const [orderAmountMax, setOrderAmountMax] = useState(
    params.get("amountMax") ?? "",
  );
  const [orderPriceMode, setOrderPriceMode] = useState<RangeFilterMode>(
    orderLink.price.mode,
  );
  const [orderPriceMin, setOrderPriceMin] = useState(orderLink.price.min);
  const [orderPriceMax, setOrderPriceMax] = useState(orderLink.price.max);
  const [orderAtMode, setOrderAtMode] = useState<RangeFilterMode>(
    orderLink.at.mode,
  );
  const [orderAtMin, setOrderAtMin] = useState(orderLink.at.min);
  const [orderAtMax, setOrderAtMax] = useState(orderLink.at.max);
  const [orderSize, setOrderSize] = usePersistentPageSize(
    "pit-officer-orders-page-size",
  );
  const [orderPage, setOrderPage] = useState(0);
  const [orderSort, setOrderSort] = useState<{
    sort?: string;
    order?: SortOrder;
  }>({ sort: "at", order: "desc" });

  const [tradeAccount, setTradeAccount] = useState(initialAccount);
  const [tradeAccountDraft, setTradeAccountDraft] = useState(initialAccount);
  const initialId = textParam(params.get("id")) ?? "";
  const [tradeExternalId, setTradeExternalId] = useState(initialId);
  const [appliedTradeExternalId, setAppliedTradeExternalId] =
    useState(initialId);
  const [tradeSource, setTradeSource] = useState<string>(tradeLink.source);
  const [tradeVenue, setTradeVenue] = useState(initialVenue);
  const [tradeSide, setTradeSide] = useState<"all" | OrderSide>(tradeLink.side);
  const [tradeBaseAsset, setTradeBaseAsset] = useState(initialBaseAsset);
  const [tradeBaseAssetDraft, setTradeBaseAssetDraft] =
    useState(initialBaseAsset);
  const [tradeQuoteAsset, setTradeQuoteAsset] = useState(initialQuoteAsset);
  const [tradeQuoteAssetDraft, setTradeQuoteAssetDraft] =
    useState(initialQuoteAsset);
  const [tradeAtMode, setTradeAtMode] = useState<RangeFilterMode>(
    tradeLink.at.mode,
  );
  const [tradeAtMin, setTradeAtMin] = useState(tradeLink.at.min);
  const [tradeAtMax, setTradeAtMax] = useState(tradeLink.at.max);
  const [tradeQuantityMode, setTradeQuantityMode] = useState<RangeFilterMode>(
    tradeLink.quantityMode,
  );
  const [tradeQuantityMin, setTradeQuantityMin] = useState(
    params.get("quantityMin") ?? "",
  );
  const [tradeQuantityMax, setTradeQuantityMax] = useState(
    params.get("quantityMax") ?? "",
  );
  const [tradePriceMode, setTradePriceMode] = useState<RangeFilterMode>(
    tradeLink.price.mode,
  );
  const [tradePriceMin, setTradePriceMin] = useState(tradeLink.price.min);
  const [tradePriceMax, setTradePriceMax] = useState(tradeLink.price.max);
  const [tradeLockPriceMode, setTradeLockPriceMode] = useState<RangeFilterMode>(
    tradeLink.lockPriceMode,
  );
  const [tradeLockPriceMin, setTradeLockPriceMin] = useState(
    params.get("lockPriceMin") ?? "",
  );
  const [tradeLockPriceMax, setTradeLockPriceMax] = useState(
    params.get("lockPriceMax") ?? "",
  );
  const [tradeSize, setTradeSize] = usePersistentPageSize(
    "pit-officer-trades-page-size",
  );
  const [tradePage, setTradePage] = useState(0);
  const [tradeSort, setTradeSort] = useState<{
    sort?: string;
    order?: SortOrder;
  }>({ sort: "at", order: "desc" });
  const [moreFiltersOpen, setMoreFiltersOpen] = useState(false);
  const [orderAdvancedDraft, setOrderAdvancedDraft] =
    useState<OrderAdvancedFilterDraft>({
      venue: orderVenue,
      amountMode: orderAmountMode,
      amountMin: orderAmountMin,
      amountMax: orderAmountMax,
      priceMode: orderPriceMode,
      priceMin: orderPriceMin,
      priceMax: orderPriceMax,
      atMode: orderAtMode,
      atMin: orderAtMin,
      atMax: orderAtMax,
    });
  const [tradeAdvancedDraft, setTradeAdvancedDraft] =
    useState<TradeAdvancedFilterDraft>({
      venue: tradeVenue,
      atMode: tradeAtMode,
      atMin: tradeAtMin,
      atMax: tradeAtMax,
      quantityMode: tradeQuantityMode,
      quantityMin: tradeQuantityMin,
      quantityMax: tradeQuantityMax,
      priceMode: tradePriceMode,
      priceMin: tradePriceMin,
      priceMax: tradePriceMax,
      lockPriceMode: tradeLockPriceMode,
      lockPriceMin: tradeLockPriceMin,
      lockPriceMax: tradeLockPriceMax,
    });
  const debouncedOrderAccountDraft = useDebouncedValue(
    orderAccountDraft,
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  const debouncedTradeAccountDraft = useDebouncedValue(
    tradeAccountDraft,
    DEFAULT_SEARCH_DEBOUNCE_MS,
  );
  // Range edits stay in the dialog draft until Apply or Clear.
  const normalizedOrderSource = normalizeSourceFilter(orderSource);
  const normalizedTradeSource = normalizeSourceFilter(tradeSource);

  function resetTradePage() {
    setTradePage(0);
  }

  useEffect(() => {
    const account = globalAccountFilter.account;
    if (account === "") {
      return;
    }
    // Mirror the external global-account store into both page-local account
    // filters so tab switches keep the global account applied.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setOrderAccount(account);
    setOrderAccountDraft(account);
    setTradeAccount(account);
    setTradeAccountDraft(account);
    setOrderPage(0);
    resetTradePage();
  }, [globalAccountFilter.account]);

  function syncAdvancedDrafts() {
    setOrderStatusesDraft(
      orderStatuses.length === 0 && !activeLink.invalid("status")
        ? [...ALL_ORDER_STATUSES]
        : orderStatuses,
    );
    setOrderAdvancedDraft({
      venue: orderVenue,
      amountMode: orderAmountMode,
      amountMin: orderAmountMin,
      amountMax: orderAmountMax,
      priceMode: orderPriceMode,
      priceMin: orderPriceMin,
      priceMax: orderPriceMax,
      atMode: orderAtMode,
      atMin: orderAtMin,
      atMax: orderAtMax,
    });
    setTradeAdvancedDraft({
      venue: tradeVenue,
      atMode: activeLink.invalid("atMode") ? "" : tradeAtMode,
      atMin: tradeAtMin,
      atMax: tradeAtMax,
      quantityMode: activeLink.invalid("quantityMode") ? "" : tradeQuantityMode,
      quantityMin: tradeQuantityMin,
      quantityMax: tradeQuantityMax,
      priceMode: activeLink.invalid("priceMode") ? "" : tradePriceMode,
      priceMin: tradePriceMin,
      priceMax: tradePriceMax,
      lockPriceMode: activeLink.invalid("lockPriceMode")
        ? ""
        : tradeLockPriceMode,
      lockPriceMin: tradeLockPriceMin,
      lockPriceMax: tradeLockPriceMax,
    });
  }

  function applyAdvancedFilters() {
    if (!reportInvalidFilterControls(advancedFilterDialogRef.current)) {
      return;
    }
    if (tab === "orders") {
      if (orderStatusesDraft.length === 0) {
        return;
      }
      const nextStatuses = normalizeOrderStatusSet(orderStatusesDraft);
      activeLink.fix("status");
      if (orderAdvancedDraft.amountMode !== orderAmountMode)
        activeLink.fix("amountMode");
      if (orderAdvancedDraft.priceMode !== orderPriceMode)
        activeLink.fix("priceMode");
      if (orderAdvancedDraft.atMode !== orderAtMode) activeLink.fix("atMode");
      setOrderStatuses(nextStatuses);
      setOrderStatusesDraft(nextStatuses);
      setOrderAmountMode(orderAdvancedDraft.amountMode);
      setOrderAmountMin(orderAdvancedDraft.amountMin);
      setOrderAmountMax(orderAdvancedDraft.amountMax);
      setOrderPriceMode(orderAdvancedDraft.priceMode);
      setOrderPriceMin(orderAdvancedDraft.priceMin);
      setOrderPriceMax(orderAdvancedDraft.priceMax);
      setOrderAtMode(orderAdvancedDraft.atMode);
      setOrderVenue(orderAdvancedDraft.venue);
      setOrderAtMin(orderAdvancedDraft.atMin);
      setOrderAtMax(orderAdvancedDraft.atMax);
      setOrderPage(0);
    } else {
      if (
        tradeAdvancedDraft.atMode !== "" ||
        ((tradeAtMin || tradeAtMax) &&
          !tradeAdvancedDraft.atMin &&
          !tradeAdvancedDraft.atMax)
      )
        activeLink.fix("atMode");
      if (
        tradeAdvancedDraft.priceMode !== "" ||
        ((tradePriceMin || tradePriceMax) &&
          !tradeAdvancedDraft.priceMin &&
          !tradeAdvancedDraft.priceMax)
      )
        activeLink.fix("priceMode");
      if (
        tradeAdvancedDraft.quantityMode !== "" ||
        ((tradeQuantityMin || tradeQuantityMax) &&
          !tradeAdvancedDraft.quantityMin &&
          !tradeAdvancedDraft.quantityMax)
      )
        activeLink.fix("quantityMode");
      if (
        tradeAdvancedDraft.lockPriceMode !== "" ||
        ((tradeLockPriceMin || tradeLockPriceMax) &&
          !tradeAdvancedDraft.lockPriceMin &&
          !tradeAdvancedDraft.lockPriceMax)
      )
        activeLink.fix("lockPriceMode");
      if (tradeAdvancedDraft.atMode !== "")
        setTradeAtMode(tradeAdvancedDraft.atMode);
      setTradeVenue(tradeAdvancedDraft.venue);
      setTradeAtMin(tradeAdvancedDraft.atMin);
      setTradeAtMax(tradeAdvancedDraft.atMax);
      if (tradeAdvancedDraft.quantityMode !== "")
        setTradeQuantityMode(tradeAdvancedDraft.quantityMode);
      setTradeQuantityMin(tradeAdvancedDraft.quantityMin);
      setTradeQuantityMax(tradeAdvancedDraft.quantityMax);
      if (tradeAdvancedDraft.priceMode !== "")
        setTradePriceMode(tradeAdvancedDraft.priceMode);
      setTradePriceMin(tradeAdvancedDraft.priceMin);
      setTradePriceMax(tradeAdvancedDraft.priceMax);
      if (tradeAdvancedDraft.lockPriceMode !== "")
        setTradeLockPriceMode(tradeAdvancedDraft.lockPriceMode);
      setTradeLockPriceMin(tradeAdvancedDraft.lockPriceMin);
      setTradeLockPriceMax(tradeAdvancedDraft.lockPriceMax);
      resetTradePage();
    }
    setMoreFiltersOpen(false);
  }

  // Quick status filters are online shorthands over the one status set: "All"
  // clears it, "Active" sets it to exactly the active-orders group. They win
  // over any advanced selection, overwriting it to match.
  const statusIsAll = orderStatuses.length === 0;
  const statusIsActive = sameStatusSet(orderStatuses, ACTIVE_STATUS_SET);
  const orderAdvancedNumericValid =
    rangeFilterControlsValid(
      orderAdvancedDraft.amountMode,
      orderAdvancedDraft.amountMin,
      orderAdvancedDraft.amountMax,
    ) &&
    rangeFilterControlsValid(
      orderAdvancedDraft.priceMode,
      orderAdvancedDraft.priceMin,
      orderAdvancedDraft.priceMax,
    );
  const tradeAdvancedNumericValid =
    isDecimalRangeValid(
      tradeAdvancedDraft.quantityMode,
      tradeAdvancedDraft.quantityMin,
      tradeAdvancedDraft.quantityMax,
    ) &&
    isDecimalRangeValid(
      tradeAdvancedDraft.priceMode,
      tradeAdvancedDraft.priceMin,
      tradeAdvancedDraft.priceMax,
    ) &&
    isDecimalRangeValid(
      tradeAdvancedDraft.lockPriceMode,
      tradeAdvancedDraft.lockPriceMin,
      tradeAdvancedDraft.lockPriceMax,
    );

  function normalizeOrderStatusSet(
    statuses: readonly OrderStatusValue[],
  ): OrderStatusValue[] {
    if (sameStatusSet(statuses, ALL_ORDER_STATUSES)) {
      return [];
    }
    if (sameStatusSet(statuses, ACTIVE_STATUS_SET)) {
      return [...ACTIVE_STATUS_SET];
    }
    return ALL_ORDER_STATUSES.filter((status) => statuses.includes(status));
  }

  function applyAllStatuses() {
    if (linkProblem) activeLink.fix("status");
    setOrderStatuses([]);
    setOrderStatusesDraft([]);
    setOrderPage(0);
  }

  function applyActiveStatuses() {
    if (linkProblem) activeLink.fix("status");
    setOrderStatuses(ACTIVE_STATUS_SET);
    setOrderStatusesDraft(ACTIVE_STATUS_SET);
    setOrderPage(0);
  }

  const orderIdentityDraftChanged =
    orderAccountDraft !== orderAccount ||
    orderBaseAssetDraft !== orderBaseAsset ||
    orderQuoteAssetDraft !== orderQuoteAsset;
  const tradeIdentityDraftChanged =
    tradeAccountDraft !== tradeAccount ||
    tradeBaseAssetDraft !== tradeBaseAsset ||
    tradeQuoteAssetDraft !== tradeQuoteAsset;

  function applyOrderIdentityFilters() {
    setOrderAccount(orderAccountDraft);
    setOrderBaseAsset(orderBaseAssetDraft);
    setOrderQuoteAsset(orderQuoteAssetDraft);
    setOrderPage(0);
  }

  function applyTradeIdentityFilters() {
    setTradeAccount(tradeAccountDraft);
    setTradeBaseAsset(tradeBaseAssetDraft);
    setTradeQuoteAsset(tradeQuoteAssetDraft);
    resetTradePage();
  }

  function applyOrderIdentityField(
    field: "account" | "baseAsset" | "quoteAsset",
    value: string,
  ) {
    if (field === "account") {
      setOrderAccountDraft(value);
      setOrderAccount(value);
    } else if (field === "baseAsset") {
      setOrderBaseAssetDraft(value);
      setOrderBaseAsset(value);
    } else {
      setOrderQuoteAssetDraft(value);
      setOrderQuoteAsset(value);
    }
    setOrderPage(0);
  }

  function applyTradeIdentityField(
    field: "account" | "baseAsset" | "quoteAsset",
    value: string,
  ) {
    if (field === "account") {
      setTradeAccountDraft(value);
      setTradeAccount(value);
    } else if (field === "baseAsset") {
      setTradeBaseAssetDraft(value);
      setTradeBaseAsset(value);
    } else {
      setTradeQuoteAssetDraft(value);
      setTradeQuoteAsset(value);
    }
    resetTradePage();
  }

  function applyOrderIdentityFiltersOnEnter(
    event: KeyboardEvent<HTMLInputElement>,
  ) {
    if (event.key === "Enter") {
      applyOrderIdentityFilters();
    }
  }

  function applyTradeIdentityFiltersOnEnter(
    event: KeyboardEvent<HTMLInputElement>,
  ) {
    if (event.key === "Enter") {
      applyTradeIdentityFilters();
    }
  }

  // Data
  const orderListFilters = useMemo<OrderListFilters>(() => {
    const filter: OrderListFilters = {
      account: orderAccount || undefined,
      source: normalizedOrderSource,
      limit: orderSize,
      offset: orderPage * orderSize,
      sort: orderSort.sort,
      order: orderSort.order,
    };
    if (orderVenue !== "") {
      filter.venue = orderVenue;
    }
    if (orderSide !== "all") {
      filter.side = orderSide;
    }
    if (orderStatuses.length > 0) {
      filter.status = orderStatuses.join(",");
    }
    if (orderBaseAsset !== "") {
      filter.baseAsset = orderBaseAsset;
    }
    if (orderQuoteAsset !== "") {
      filter.quoteAsset = orderQuoteAsset;
    }
    addAmountRange(
      filter,
      orderAmountMode,
      orderAmountMin.trim(),
      orderAmountMax.trim(),
    );
    addPriceRange(
      filter,
      orderPriceMode,
      orderPriceMin.trim(),
      orderPriceMax.trim(),
    );
    addAtRange(
      filter,
      orderAtMode,
      dateTimeFilter(orderAtMin),
      dateTimeFilter(orderAtMax),
    );
    return filter;
  }, [
    orderAmountMax,
    orderAmountMin,
    orderAtMax,
    orderAtMin,
    orderPriceMax,
    orderPriceMin,
    normalizedOrderSource,
    orderVenue,
    orderAccount,
    orderAmountMode,
    orderAtMode,
    orderBaseAsset,
    orderPage,
    orderPriceMode,
    orderQuoteAsset,
    orderSide,
    orderSize,
    orderSort.order,
    orderSort.sort,
    orderStatuses,
  ]);
  const ordersResult = useOrdersPage(
    orderListFilters,
    tabAllowed.orders && !link.forTab("orders").problem,
  );
  const tradeListFilters = useMemo<TradesFilter>(() => {
    const filter: TradesFilter = {
      id: appliedTradeExternalId || undefined,
      account: tradeAccount || undefined,
      source: normalizedTradeSource,
      limit: tradeSize,
      offset: tradePage * tradeSize,
      sort: tradeSort.sort,
      order: tradeSort.order,
    };
    if (tradeVenue !== "") {
      filter.venue = tradeVenue;
    }
    if (tradeSide !== "all") {
      filter.side = tradeSide;
    }
    if (tradeBaseAsset !== "") {
      filter.baseAsset = tradeBaseAsset;
    }
    if (tradeQuoteAsset !== "") {
      filter.quoteAsset = tradeQuoteAsset;
    }
    const tradeAtFrom = dateTimeFilter(tradeAtMin);
    const tradeAtTo = dateTimeFilter(tradeAtMax);
    if (tradeAtMode === "after" && tradeAtFrom !== undefined) {
      filter.atMode = tradeAtMode;
      filter.atMin = tradeAtFrom;
    } else if (tradeAtMode === "before" && tradeAtFrom !== undefined) {
      filter.atMode = tradeAtMode;
      filter.atMax = tradeAtFrom;
    } else if (
      tradeAtMode === "between" &&
      tradeAtFrom !== undefined &&
      tradeAtTo !== undefined
    ) {
      filter.atMode = tradeAtMode;
      filter.atMin = tradeAtFrom;
      filter.atMax = tradeAtTo;
    }
    if (tradeQuantityMode === "between") {
      if (tradeQuantityMin.trim() !== "" && tradeQuantityMax.trim() !== "") {
        filter.quantityMode = tradeQuantityMode;
        filter.quantityMin = tradeQuantityMin.trim();
        filter.quantityMax = tradeQuantityMax.trim();
      }
    } else if (tradeQuantityMin.trim() !== "") {
      filter.quantityMode = tradeQuantityMode as RangeFilterMode;
      filter.quantityMin = tradeQuantityMin.trim();
    }
    if (tradePriceMode === "between") {
      if (tradePriceMin.trim() !== "" && tradePriceMax.trim() !== "") {
        filter.priceMode = tradePriceMode;
        filter.priceMin = tradePriceMin.trim();
        filter.priceMax = tradePriceMax.trim();
      }
    } else if (tradePriceMin.trim() !== "") {
      filter.priceMode = tradePriceMode as RangeFilterMode;
      filter.priceMin = tradePriceMin.trim();
    }
    if (tradeLockPriceMode === "between") {
      if (tradeLockPriceMin.trim() !== "" && tradeLockPriceMax.trim() !== "") {
        filter.lockPriceMode = tradeLockPriceMode;
        filter.lockPriceMin = tradeLockPriceMin.trim();
        filter.lockPriceMax = tradeLockPriceMax.trim();
      }
    } else if (tradeLockPriceMin.trim() !== "") {
      filter.lockPriceMode = tradeLockPriceMode as RangeFilterMode;
      filter.lockPriceMin = tradeLockPriceMin.trim();
    }
    return filter;
  }, [
    appliedTradeExternalId,
    tradeAtMax,
    tradeAtMin,
    tradeLockPriceMax,
    tradeLockPriceMin,
    tradePriceMax,
    tradePriceMin,
    tradeQuantityMax,
    tradeQuantityMin,
    normalizedTradeSource,
    tradeVenue,
    tradeAtMode,
    tradeAccount,
    tradeBaseAsset,
    tradeLockPriceMode,
    tradePage,
    tradePriceMode,
    tradeQuantityMode,
    tradeQuoteAsset,
    tradeSide,
    tradeSize,
    tradeSort.order,
    tradeSort.sort,
  ]);
  const tradesResult = useTradesPage(
    tradeListFilters,
    tabAllowed.trades && !link.forTab("trades").problem,
  );

  const accountSuggestionQuery =
    tab === "orders" ? debouncedOrderAccountDraft : debouncedTradeAccountDraft;
  const [allAccountSuggestions, setAllAccountSuggestions] = useState<string[]>(
    [],
  );
  const visibleAccountSuggestions =
    accountSuggestionQuery === "" ? [] : allAccountSuggestions;
  const orderAccountGlobalToggle = useGlobalAccountToggle(
    orderAccountDraft,
    visibleAccountSuggestions,
    (account) => {
      setOrderAccountDraft(account);
      setOrderAccount(account);
      setOrderPage(0);
    },
  );
  const tradeAccountGlobalToggle = useGlobalAccountToggle(
    tradeAccountDraft,
    visibleAccountSuggestions,
    (account) => {
      setTradeAccountDraft(account);
      setTradeAccount(account);
      resetTradePage();
    },
  );

  useEffect(() => {
    if (accountSuggestionQuery === "" || !canListAccounts) {
      return;
    }
    const controller = new AbortController();
    fetchAccounts(
      {
        code: accountSuggestionQuery,
        codeMatch: "starts_with",
        limit: AUTOCOMPLETE_SUGGESTION_LIMIT,
        sort: "code",
      },
      controller.signal,
    )
      .then((accounts) => setAllAccountSuggestions(accounts.map((a) => a.code)))
      .catch(() => {
        if (!controller.signal.aborted) {
          setAllAccountSuggestions([]);
        }
      });
    return () => controller.abort();
  }, [accountSuggestionQuery, canListAccounts, fetchAccounts]);

  const orderBaseAssetSuggestions = useAssetCodeSuggestions(
    orderBaseAssetDraft,
    true,
  );
  const orderQuoteAssetSuggestions = useAssetCodeSuggestions(
    orderQuoteAssetDraft,
    true,
  );
  const tradeBaseAssetSuggestions = useAssetCodeSuggestions(
    tradeBaseAssetDraft,
    true,
  );
  const tradeQuoteAssetSuggestions = useAssetCodeSuggestions(
    tradeQuoteAssetDraft,
    true,
  );

  // Dialog state
  const [submitOpen, setSubmitOpen] = useState(false);
  const [submitInitialValues, setSubmitInitialValues] = useState<
    OrderInitialValues | undefined
  >(undefined);
  // The requested order opens only when the host allows reading one; a deep
  // link, a trade link or a submit then leaves the detail closed and unread.
  const linkedOrder = params.get("order");
  const [requestedDetailOrderId, setDetailOrderExternalId] = useState<
    string | null
  >(linkedOrder);
  const detailOrderExternalId = canGetOrder ? requestedDetailOrderId : null;
  const [detailRefreshKey, setDetailRefreshKey] = useState(0);
  const [inFlightReviewActions, setInFlightReviewActions] = useState<
    ReadonlyMap<string, ReviewAction>
  >(new Map());
  const currentDetailOrderExternalId = useRef(detailOrderExternalId);
  useEffect(() => {
    currentDetailOrderExternalId.current = detailOrderExternalId;
  }, [detailOrderExternalId]);
  const [detailSuccessBanner, setDetailSuccessBanner] = useState<
    DetailBanner | undefined
  >(undefined);
  useEffect(() => {
    if (linkedOrder !== null) {
      // A router navigation may target another order without remounting.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setDetailOrderExternalId(linkedOrder);
      setDetailSuccessBanner(undefined);
    }
  }, [linkedOrder]);
  const [execReportOrderExternalId, setExecReportOrderExternalId] = useState<
    string | null
  >(null);
  const [execReportInitialValues, setExecReportInitialValues] = useState<
    ExecReportInitialValues | undefined
  >(undefined);
  const [lookupId, setLookupId] = useState("");
  const [lookupBusy, setLookupBusy] = useState(false);
  const [lookupNotFoundOpen, setLookupNotFoundOpen] = useState(false);
  const [verifyEnvelopeOpen, setVerifyEnvelopeOpen] = useState(false);
  function openDetail(externalId: string) {
    setDetailSuccessBanner(undefined);
    setDetailOrderExternalId(externalId);
  }

  function openDetailWithBanner(externalId: string, banner: DetailBanner) {
    setDetailSuccessBanner(banner);
    setDetailOrderExternalId(externalId);
  }

  const closeDetail = useCallback(() => {
    setDetailOrderExternalId(null);
    setDetailSuccessBanner(undefined);
    setSearchParams(
      (current) => {
        const next = new URLSearchParams(current);
        next.delete("order");
        return next;
      },
      { replace: true },
    );
  }, [setSearchParams, setDetailSuccessBanner]);

  function openExecReport(
    externalId: string,
    values?: ExecReportInitialValues,
  ) {
    setExecReportOrderExternalId(externalId);
    setExecReportInitialValues(values);
  }

  function closeExecReport() {
    setExecReportOrderExternalId(null);
    setExecReportInitialValues(undefined);
  }

  function openCloneOrder(values: OrderInitialValues) {
    const connection = tradingSnapshot?.connections.find(
      (candidate) => candidate.id === values.venueConnection,
    );
    setSubmitInitialValues({ ...values, venueMode: connection?.mode });
    setSubmitOpen(true);
  }

  function openCloneExecReport(
    orderExternalId: string,
    values: ExecReportInitialValues,
  ) {
    closeDetail();
    setExecReportInitialValues(values);
    setExecReportOrderExternalId(orderExternalId);
  }

  const activeLoad = tab === "orders" ? ordersResult : tradesResult;
  const activeReload =
    tab === "orders" ? ordersResult.reload : tradesResult.reload;
  // Render the server's rows as-is. A mutation refetches (reload) so the table
  // reflects the engine's resulting state, never the operator's requested one.
  const orderRows =
    ordersResult.load.state === "ready" ? ordersResult.load.data.items : [];
  const tradeRows = useMemo(
    () =>
      tradesResult.load.state === "ready" ? tradesResult.load.data.items : [],
    [tradesResult.load],
  );
  // Deep-link: open the trade's order detail when the applied trade id changes.
  useEffect(() => {
    const externalId = appliedTradeExternalId;
    if (externalId === "") {
      openedTradeExternalIdRef.current = null;
      return;
    }
    if (openedTradeExternalIdRef.current === externalId) {
      return;
    }
    const trade = tradeRows.find((row) => row.id === externalId);
    if (trade === undefined) {
      return;
    }
    openedTradeExternalIdRef.current = externalId;
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setDetailSuccessBanner(undefined);
    setDetailOrderExternalId(trade.order);
  }, [appliedTradeExternalId, tradeRows]);
  const pagedOrders = orderRows;
  const pagedTrades = tradeRows;
  const hasMoreOrders =
    ordersResult.load.state === "ready" &&
    (orderPage + 1) * orderSize < ordersResult.load.data.total;
  const tradesPage =
    tradesResult.load.state === "ready" ? tradesResult.load.data : null;
  const hasMoreTrades =
    tradesPage !== null && (tradePage + 1) * tradeSize < tradesPage.total;
  const orderPager = (
    <TablePagination
      page={orderPage}
      canPrevious={orderPage > 0}
      canNext={hasMoreOrders}
      knownTotalPages={
        ordersResult.load.state === "ready"
          ? knownPageCount(ordersResult.load.data.total, orderSize)
          : undefined
      }
      onPrevious={() => setOrderPage((p) => Math.max(0, p - 1))}
      onNext={() => setOrderPage((p) => p + 1)}
      onPage={setOrderPage}
    />
  );
  const tradePager = (
    <TablePagination
      page={tradePage}
      canPrevious={tradePage > 0}
      canNext={hasMoreTrades}
      knownTotalPages={
        tradesPage !== null
          ? knownPageCount(tradesPage.total, tradeSize)
          : undefined
      }
      onPrevious={() => setTradePage((p) => Math.max(0, p - 1))}
      onNext={() => setTradePage((p) => p + 1)}
      onPage={setTradePage}
    />
  );

  // When the active tab is filtered to a single account, opening "Add order"
  // pre-fills that account; with no account filter, the form opens blank.
  const activeAccountFilter = tab === "orders" ? orderAccount : tradeAccount;
  const activeSourceFilter =
    tab === "orders" ? normalizedOrderSource : normalizedTradeSource;
  const activeExportFilters = {
    ...(activeAccountFilter ? { account: activeAccountFilter } : {}),
    ...(activeSourceFilter ? { source: activeSourceFilter } : {}),
    ...(tab === "trades" && appliedTradeExternalId
      ? { id: appliedTradeExternalId }
      : {}),
  };

  const shareHref = useMemo(() => {
    const query = new URLSearchParams();
    if (tab === "trades") {
      query.set("tab", "trades");
      appendShareParam(query, "id", appliedTradeExternalId);
      appendShareParam(query, "account", tradeAccount);
      appendShareParam(query, "source", normalizedTradeSource);
      appendShareParam(query, "venue", tradeVenue);
      appendShareParam(query, "side", tradeSide, "all");
      appendShareParam(query, "baseAsset", tradeBaseAsset);
      appendShareParam(query, "quoteAsset", tradeQuoteAsset);
      appendShareParam(query, "atMode", tradeAtMode, "after");
      appendShareParam(query, "atMin", tradeAtMin.trim());
      appendShareParam(query, "atMax", tradeAtMax.trim());
      appendShareParam(query, "quantityMode", tradeQuantityMode, "eq");
      appendShareParam(query, "quantityMin", tradeQuantityMin.trim());
      appendShareParam(query, "quantityMax", tradeQuantityMax.trim());
      appendShareParam(query, "priceMode", tradePriceMode, "eq");
      appendShareParam(query, "priceMin", tradePriceMin.trim());
      appendShareParam(query, "priceMax", tradePriceMax.trim());
      appendShareParam(query, "lockPriceMode", tradeLockPriceMode, "eq");
      appendShareParam(query, "lockPriceMin", tradeLockPriceMin.trim());
      appendShareParam(query, "lockPriceMax", tradeLockPriceMax.trim());
    } else {
      appendShareParam(query, "account", orderAccount);
      appendShareParam(query, "source", normalizedOrderSource);
      appendShareParam(query, "venue", orderVenue);
      appendShareParam(query, "side", orderSide, "all");
      appendShareParam(query, "status", orderStatuses.join(","));
      appendShareParam(query, "baseAsset", orderBaseAsset);
      appendShareParam(query, "quoteAsset", orderQuoteAsset);
      appendShareParam(query, "amountMode", orderAmountMode, "all");
      appendShareParam(query, "amountMin", orderAmountMin.trim());
      appendShareParam(query, "amountMax", orderAmountMax.trim());
      appendShareParam(query, "priceMode", orderPriceMode, "all");
      appendShareParam(query, "priceMin", orderPriceMin.trim());
      appendShareParam(query, "priceMax", orderPriceMax.trim());
      appendShareParam(query, "atMode", orderAtMode, "all");
      appendShareParam(query, "atMin", orderAtMin.trim());
      appendShareParam(query, "atMax", orderAtMax.trim());
    }
    return shareUrl("/orders", query);
  }, [
    appliedTradeExternalId,
    normalizedOrderSource,
    normalizedTradeSource,
    orderVenue,
    tradeVenue,
    orderAccount,
    orderAmountMax,
    orderAmountMin,
    orderAmountMode,
    orderAtMax,
    orderAtMin,
    orderAtMode,
    orderBaseAsset,
    orderPriceMax,
    orderPriceMin,
    orderPriceMode,
    orderQuoteAsset,
    orderSide,
    orderStatuses,
    tab,
    tradeAccount,
    tradeAtMax,
    tradeAtMin,
    tradeAtMode,
    tradeBaseAsset,
    tradeLockPriceMax,
    tradeLockPriceMin,
    tradeLockPriceMode,
    tradePriceMax,
    tradePriceMin,
    tradePriceMode,
    tradeQuantityMax,
    tradeQuantityMin,
    tradeQuantityMode,
    tradeQuoteAsset,
    tradeSide,
  ]);

  const orderRangeValue = useCallback(
    (mode: RangeFilterMode, min: string, max: string) => {
      const operator = t(`filter.range.${mode}`);
      const from = min.trim();
      const to = max.trim();
      if (mode === "between") {
        return [operator, from, to].filter(Boolean).join(" ");
      }
      if (mode === "less_than") {
        return [operator, to || from].filter(Boolean).join(" ");
      }
      return [operator, from || to].filter(Boolean).join(" ");
    },
    [t],
  );
  const numberRangeValue = useCallback(
    (mode: RangeFilterMode, min: string, max: string) => {
      const operator = tc(`operators.number.${mode}`);
      const from = min.trim();
      const to = max.trim();
      if (mode === "between") {
        return [operator, from, to].filter(Boolean).join(" ");
      }
      if (mode === "lt" || mode === "lte") {
        return [operator, to || from].filter(Boolean).join(" ");
      }
      return [operator, from || to].filter(Boolean).join(" ");
    },
    [tc],
  );
  const timeRangeValue = useCallback(
    (mode: RangeFilterMode, min: string, max: string) => {
      const operator = tc(`operators.time.${mode}`);
      const from = min.trim();
      const to = max.trim();
      if (mode === "between") {
        return [operator, from, to].filter(Boolean).join(" ");
      }
      if (mode === "before") {
        return [operator, to || from].filter(Boolean).join(" ");
      }
      return [operator, from || to].filter(Boolean).join(" ");
    },
    [tc],
  );

  function filterChipsFor(tab: TabId) {
    const entries: Array<{
      key: string;
      label: string;
      onRemove: () => void;
    }> = [];
    const add = (key: string, label: string, onRemove: () => void) => {
      entries.push({ key, label, onRemove });
    };
    const venue = tab === "orders" ? orderVenue : tradeVenue;
    if (venue !== "") {
      const optionLabel = venueFilterValueLabel(venue, {
        labels: venueLabels,
        anyLabel: tc("filters.venueAny"),
        noneLabel: tc("filters.venueNone"),
      });
      add("venue", `${tc("filters.venueLabel")}: ${optionLabel}`, () => {
        if (tab === "orders") {
          setOrderVenue("");
          setOrderPage(0);
        } else {
          setTradeVenue("");
          resetTradePage();
        }
      });
    }
    if (tab === "orders") {
      if (orderAccount !== "") {
        add("account", `${t("table.account")}: ${orderAccount}`, () => {
          if (orderAccount === globalAccountFilter.account) {
            globalAccountFilter.clear();
          }
          setOrderAccountDraft("");
          setOrderAccount("");
          setOrderPage(0);
        });
      }
      if (normalizedOrderSource !== undefined) {
        add(
          "source",
          `${t("table.source")}: ${sourceLabel(normalizedOrderSource)}`,
          () => {
            setOrderSource("");
            setOrderPage(0);
          },
        );
      }
      if (orderSide !== "all") {
        add(
          "side",
          `${t("filter.sideLabel")}: ${t(`filter.side.${orderSide}`)}`,
          () => {
            setOrderSide("all");
            setOrderPage(0);
          },
        );
      }
      if (orderStatuses.length > 0) {
        const value = statusIsActive
          ? t("filter.quickStatus.active")
          : orderStatuses
              .map((status) => t(`filter.status.${status}`))
              .join(", ");
        add("status", `${t("filter.statusLabel")}: ${value}`, () => {
          setOrderStatuses([]);
          setOrderStatusesDraft([]);
          setOrderPage(0);
        });
      }
      if (orderBaseAsset !== "") {
        add(
          "baseAsset",
          `${t("filter.baseAssetLabel")}: ${orderBaseAsset}`,
          () => {
            setOrderBaseAssetDraft("");
            setOrderBaseAsset("");
            setOrderPage(0);
          },
        );
      }
      if (orderQuoteAsset !== "") {
        add(
          "quoteAsset",
          `${t("filter.quoteAssetLabel")}: ${orderQuoteAsset}`,
          () => {
            setOrderQuoteAssetDraft("");
            setOrderQuoteAsset("");
            setOrderPage(0);
          },
        );
      }
      if (orderAmountMode !== "all") {
        add(
          "amount",
          `${t("filter.amountLabel")}: ${orderRangeValue(orderAmountMode, orderAmountMin, orderAmountMax)}`,
          () => {
            setOrderAmountMode("all");
            setOrderAmountMin("");
            setOrderAmountMax("");
            setOrderPage(0);
          },
        );
      }
      if (orderPriceMode !== "all") {
        add(
          "price",
          `${t("filter.priceLabel")}: ${orderRangeValue(orderPriceMode, orderPriceMin, orderPriceMax)}`,
          () => {
            setOrderPriceMode("all");
            setOrderPriceMin("");
            setOrderPriceMax("");
            setOrderPage(0);
          },
        );
      }
      if (orderAtMode !== "all") {
        add(
          "at",
          `${t("filter.timeLabel")}: ${orderRangeValue(orderAtMode, orderAtMin, orderAtMax)}`,
          () => {
            setOrderAtMode("all");
            setOrderAtMin("");
            setOrderAtMax("");
            setOrderPage(0);
          },
        );
      }
      return entries;
    }
    if (appliedTradeExternalId !== "") {
      add(
        "externalId",
        `${t("table.externalId")}: ${appliedTradeExternalId}`,
        () => {
          setTradeExternalId("");
          setAppliedTradeExternalId("");
          resetTradePage();
        },
      );
    }
    if (tradeAccount !== "") {
      add("account", `${t("table.account")}: ${tradeAccount}`, () => {
        if (tradeAccount === globalAccountFilter.account) {
          globalAccountFilter.clear();
        }
        setTradeAccountDraft("");
        setTradeAccount("");
        resetTradePage();
      });
    }
    if (normalizedTradeSource !== undefined) {
      add(
        "source",
        `${t("table.source")}: ${sourceLabel(normalizedTradeSource)}`,
        () => {
          setTradeSource("");
          resetTradePage();
        },
      );
    }
    if (tradeSide !== "all") {
      add(
        "side",
        `${t("filter.sideLabel")}: ${t(`filter.side.${tradeSide}`)}`,
        () => {
          setTradeSide("all");
          resetTradePage();
        },
      );
    }
    if (tradeBaseAsset !== "") {
      add(
        "baseAsset",
        `${t("filter.baseAssetLabel")}: ${tradeBaseAsset}`,
        () => {
          setTradeBaseAssetDraft("");
          setTradeBaseAsset("");
          resetTradePage();
        },
      );
    }
    if (tradeQuoteAsset !== "") {
      add(
        "quoteAsset",
        `${t("filter.quoteAssetLabel")}: ${tradeQuoteAsset}`,
        () => {
          setTradeQuoteAssetDraft("");
          setTradeQuoteAsset("");
          resetTradePage();
        },
      );
    }
    if (
      tradeAtMode !== "after" ||
      tradeAtMin.trim() !== "" ||
      tradeAtMax.trim() !== ""
    ) {
      add(
        "at",
        `${t("filter.timeLabel")}: ${timeRangeValue(tradeAtMode, tradeAtMin, tradeAtMax)}`,
        () => {
          setTradeAtMode("after");
          setTradeAtMin("");
          setTradeAtMax("");
          resetTradePage();
        },
      );
    }
    if (
      tradeQuantityMode !== "eq" ||
      tradeQuantityMin.trim() !== "" ||
      tradeQuantityMax.trim() !== ""
    ) {
      add(
        "quantity",
        `${t("table.qty")}: ${numberRangeValue(tradeQuantityMode, tradeQuantityMin, tradeQuantityMax)}`,
        () => {
          setTradeQuantityMode("eq");
          setTradeQuantityMin("");
          setTradeQuantityMax("");
          resetTradePage();
        },
      );
    }
    if (
      tradePriceMode !== "eq" ||
      tradePriceMin.trim() !== "" ||
      tradePriceMax.trim() !== ""
    ) {
      add(
        "price",
        `${t("table.price")}: ${numberRangeValue(tradePriceMode, tradePriceMin, tradePriceMax)}`,
        () => {
          setTradePriceMode("eq");
          setTradePriceMin("");
          setTradePriceMax("");
          resetTradePage();
        },
      );
    }
    if (
      tradeLockPriceMode !== "eq" ||
      tradeLockPriceMin.trim() !== "" ||
      tradeLockPriceMax.trim() !== ""
    ) {
      add(
        "lockPrice",
        `${t("table.lockPrice")}: ${numberRangeValue(tradeLockPriceMode, tradeLockPriceMin, tradeLockPriceMax)}`,
        () => {
          setTradeLockPriceMode("eq");
          setTradeLockPriceMin("");
          setTradeLockPriceMax("");
          resetTradePage();
        },
      );
    }
    return entries;
  }

  const activeFilterChips = filterChipsFor(tab);
  const visibleFilterChips =
    tab === "orders"
      ? activeFilterChips.filter(
          (entry) =>
            ["venue", "amount", "price", "at"].includes(entry.key) ||
            (entry.key === "status" && !statusIsActive),
        )
      : activeFilterChips.filter((entry) =>
          ["venue", "at", "quantity", "price", "lockPrice"].includes(entry.key),
        );
  function removeAdvanced(entry: (typeof visibleFilterChips)[number]) {
    activeLink.fix(entry.key === "status" ? "status" : entry.key + "Mode");
    entry.onRemove();
  }
  const advancedFilterCount = visibleFilterChips.length;
  const clearActiveFilters = () => {
    link.reset();
    // Inactive order operators can still have operands from the link.
    setOrderAmountMin("");
    setOrderAmountMax("");
    setOrderPriceMin("");
    setOrderPriceMax("");
    setOrderAtMin("");
    setOrderAtMax("");
    for (const list of ["orders", "trades"] as const) {
      const account = list === "orders" ? orderAccount : tradeAccount;
      for (const entry of filterChipsFor(list)) {
        if (entry.key === "account" && account === globalAccountFilter.account)
          continue;
        entry.onRemove();
      }
    }
  };

  function filterOrdersAccount(account: string) {
    setTab("orders");
    setOrderAccountDraft(account);
    setOrderAccount(account);
    setOrderPage(0);
  }

  function filterOrdersInstrument(baseAsset: string, quoteAsset: string) {
    setTab("orders");
    setOrderBaseAssetDraft(baseAsset);
    setOrderQuoteAssetDraft(quoteAsset);
    setOrderBaseAsset(baseAsset);
    setOrderQuoteAsset(quoteAsset);
    setOrderPage(0);
  }

  function filterTradesAccount(account: string) {
    setTab("trades");
    setTradeAccountDraft(account);
    setTradeAccount(account);
    resetTradePage();
  }

  function filterTradesInstrument(baseAsset: string, quoteAsset: string) {
    setTab("trades");
    setTradeBaseAssetDraft(baseAsset);
    setTradeQuoteAssetDraft(quoteAsset);
    setTradeBaseAsset(baseAsset);
    setTradeQuoteAsset(quoteAsset);
    resetTradePage();
  }

  function openAddOrder() {
    setSubmitInitialValues(
      activeAccountFilter
        ? {
            account: activeAccountFilter,
            baseAsset: "",
            quoteAsset: "",
            side: "",
            amountKind: "",
            amountValue: "",
            price: "",
          }
        : undefined,
    );
    setSubmitOpen(true);
  }

  async function openOrderById(externalId: string) {
    if (lookupBusy) {
      return;
    }
    if (!externalId) {
      return;
    }
    setLookupBusy(true);
    try {
      const detail = await fetchOrderDetail(externalId);
      setLookupNotFoundOpen(false);
      openDetail(detail.order.id);
    } catch {
      setLookupNotFoundOpen(true);
    } finally {
      setLookupBusy(false);
    }
  }

  useEffect(() => {
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented || isEditableTarget(event.target)) {
        return;
      }
      if (event.key === "/") {
        event.preventDefault();
        filterRegionRef.current
          ?.querySelector<HTMLInputElement>("input:not([disabled])")
          ?.focus();
        return;
      }
      if (event.key !== "Escape") {
        return;
      }
      if (detailOrderExternalId !== null) {
        closeDetail();
        return;
      }
      if (execReportOrderExternalId !== null) {
        setExecReportOrderExternalId(null);
        setExecReportInitialValues(undefined);
        return;
      }
      if (submitOpen) {
        setSubmitInitialValues(undefined);
        setSubmitOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    closeDetail,
    detailOrderExternalId,
    execReportOrderExternalId,
    submitOpen,
  ]);

  return (
    <Page
      wide
      title={t("title")}
      actions={
        <div className="flex items-center gap-2">
          {hasListTab && (
            <>
              <PageSizeSelect
                value={tab === "orders" ? orderSize : tradeSize}
                onChange={(value) => {
                  if (tab === "orders") {
                    setOrderSize(value);
                    setOrderPage(0);
                  } else {
                    setTradeSize(value);
                    resetTradePage();
                  }
                }}
                ariaLabel={t("filter.sizeAriaLabel")}
                rowCountLabel={(count) => t("filter.sizeRows", { count })}
              />
              <RefreshButton
                onClick={activeReload}
                busy={activeLoad.load.state === "loading"}
              />
              {!linkProblem && (
                <CsvTransferMenu
                  exports={[
                    {
                      entity: tab,
                      filters: activeExportFilters,
                      label:
                        tab === "orders"
                          ? t("businessCsv.exportOrdersCsv")
                          : t("businessCsv.exportTradesCsv"),
                    },
                  ]}
                />
              )}
            </>
          )}
          {can("signing.keys.public.get") && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => setVerifyEnvelopeOpen(true)}
            >
              <ShieldCheck className="h-3.5 w-3.5" />
              {t("panel.verifyTokenButton")}
            </Button>
          )}
          {canAddOrder && (
            <Button size="sm" onClick={openAddOrder}>
              <Plus className="h-3.5 w-3.5" />
              {t("addOrder.button")}
            </Button>
          )}
        </div>
      }
    >
      <p className="text-xs text-muted-lt">{t("subtitle")}</p>
      {tradingResult.load.state === "error" && (
        <ErrorBanner
          message={t("tradingLoadFailed", { error: tradingResult.load.error })}
        />
      )}

      {/* Tab toggle */}
      {hasListTab && (
        <Tabs
          value={tab}
          onValueChange={(value) => {
            link.fix("tab");
            setTab(value as TabId);
          }}
          className="flex flex-col gap-y-[var(--dens-row-gap)]"
        >
          <TabsList aria-label={t("title")}>
            {(["orders", "trades"] as TabId[])
              .filter((tabId) => tabAllowed[tabId])
              .map((tabId) => (
                <TabsTrigger
                  key={tabId}
                  value={tabId}
                  onClick={() => link.fix("tab")}
                >
                  {t(`tab.${tabId}`)}
                </TabsTrigger>
              ))}
          </TabsList>

          {/* Filters */}
          <div ref={filterRegionRef}>
            {linkProblem && <ErrorBanner message={linkProblem} />}
            <FilterBar
              active={!!linkProblem || activeFilterChips.length > 0}
              activeLabel={tc("filters.active")}
              onClearActive={clearActiveFilters}
              clearActiveLabel={tc("filters.clearAll")}
              chips={
                visibleFilterChips.length > 0 ? (
                  <>
                    {visibleFilterChips.map((entry) => (
                      <FilterChip
                        key={entry.key}
                        label={entry.label}
                        removeLabel={tc("filters.removeAdvanced")}
                        onRemove={() => removeAdvanced(entry)}
                      />
                    ))}
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-6 text-[0.6875rem]"
                      onClick={() => {
                        for (const entry of visibleFilterChips) {
                          removeAdvanced(entry);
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
                  <MoreFiltersButton
                    count={advancedFilterCount}
                    label={tc("filters.more")}
                    onClick={() => {
                      syncAdvancedDrafts();
                      setMoreFiltersOpen(true);
                    }}
                  />
                  <div className="flex items-end">
                    {!linkProblem && (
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
                tab === "orders" ? (
                  canGetOrder ? (
                    <ExactIdField
                      trim={true}
                      label={tc("exactLookup.label")}
                      value={lookupId}
                      placeholder={t("lookup.placeholder")}
                      openLabel={
                        lookupBusy
                          ? t("lookup.searching")
                          : tc("exactLookup.open")
                      }
                      onChange={setLookupId}
                      onOpen={(value) => void openOrderById(value)}
                      style={{ width: "100%" }}
                      width={360}
                    />
                  ) : undefined
                ) : (
                  <ExactIdField
                    trim={true}
                    label={tc("exactLookup.label")}
                    value={tradeExternalId}
                    placeholder={tc("exactLookup.placeholder", {
                      entity: tc("entities.trade"),
                    })}
                    openLabel={tc("exactLookup.open")}
                    onChange={setTradeExternalId}
                    onOpen={(value) => {
                      setAppliedTradeExternalId(value);
                      resetTradePage();
                    }}
                    style={{ width: "100%" }}
                    width={360}
                  />
                )
              }
            >
              {tab === "orders" ? (
                <>
                  {showsAccounts && (
                    <AutocompleteFilterField
                      trim={true}
                      label={t("table.account")}
                      value={orderAccountDraft}
                      placeholder={t("filter.accountPlaceholder")}
                      suggestions={visibleAccountSuggestions}
                      onChange={(value) => {
                        if (
                          orderAccount === globalAccountFilter.account &&
                          value === ""
                        ) {
                          globalAccountFilter.clear();
                        }
                        setOrderAccountDraft(value);
                      }}
                      onSuggestionSelect={(value) =>
                        applyOrderIdentityField("account", value)
                      }
                      onKeyDown={applyOrderIdentityFiltersOnEnter}
                      onClear={() => {
                        if (orderAccount === globalAccountFilter.account) {
                          globalAccountFilter.clear();
                        }
                        setOrderAccountDraft("");
                        setOrderAccount("");
                        setOrderPage(0);
                      }}
                      clearLabel={tc("filters.clearField")}
                      globalToggle={orderAccountGlobalToggle}
                    />
                  )}
                  <AutocompleteFilterField
                    trim={true}
                    label={t("filter.baseAssetLabel")}
                    value={orderBaseAssetDraft}
                    placeholder={t("filter.baseAssetPlaceholder")}
                    suggestions={orderBaseAssetSuggestions.codes}
                    onChange={setOrderBaseAssetDraft}
                    onSuggestionSelect={(value) =>
                      applyOrderIdentityField("baseAsset", value)
                    }
                    onKeyDown={applyOrderIdentityFiltersOnEnter}
                    onClear={() => {
                      setOrderBaseAssetDraft("");
                      setOrderBaseAsset("");
                      setOrderPage(0);
                    }}
                    clearLabel={tc("filters.clearField")}
                  />
                  <AutocompleteFilterField
                    trim={true}
                    label={t("filter.quoteAssetLabel")}
                    value={orderQuoteAssetDraft}
                    placeholder={t("filter.quoteAssetPlaceholder")}
                    suggestions={orderQuoteAssetSuggestions.codes}
                    onChange={setOrderQuoteAssetDraft}
                    onSuggestionSelect={(value) =>
                      applyOrderIdentityField("quoteAsset", value)
                    }
                    onKeyDown={applyOrderIdentityFiltersOnEnter}
                    onClear={() => {
                      setOrderQuoteAssetDraft("");
                      setOrderQuoteAsset("");
                      setOrderPage(0);
                    }}
                    clearLabel={tc("filters.clearField")}
                  />
                  <div className="flex items-end">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={applyOrderIdentityFilters}
                      disabled={!orderIdentityDraftChanged}
                    >
                      {tc("filters.apply")}
                    </Button>
                  </div>
                  <div className="grid gap-1">
                    <FieldLabel>{t("filter.quickStatusLabel")}</FieldLabel>
                    <Segmented
                      ariaLabel={t("filter.quickStatusLabel")}
                      value={
                        activeLink.invalid("status")
                          ? undefined
                          : statusIsAll
                            ? "all"
                            : statusIsActive
                              ? "active"
                              : ""
                      }
                      options={[
                        { value: "all", label: t("filter.quickStatus.all") },
                        {
                          value: "active",
                          label: t("filter.quickStatus.active"),
                        },
                      ]}
                      onChange={(next) => {
                        if (next === "active") {
                          applyActiveStatuses();
                        } else {
                          applyAllStatuses();
                        }
                      }}
                    />
                  </div>
                  <div className="grid gap-1">
                    <FieldLabel>{t("filter.sideLabel")}</FieldLabel>
                    <Segmented
                      ariaLabel={t("filter.sideLabel")}
                      value={activeLink.invalid("side") ? undefined : orderSide}
                      options={[
                        { value: "all", label: t("filter.side.all") },
                        { value: "buy", label: t("filter.side.buy") },
                        { value: "sell", label: t("filter.side.sell") },
                      ]}
                      onChange={(next) => {
                        if (linkProblem) activeLink.fix("side");
                        setOrderSide(next as "all" | OrderSide);
                        setOrderPage(0);
                      }}
                    />
                  </div>
                  <div className="grid gap-1">
                    <FieldLabel>{t("filter.sourceAriaLabel")}</FieldLabel>
                    <Select
                      value={
                        activeLink.invalid("source")
                          ? ""
                          : orderSource || "_all"
                      }
                      onValueChange={(value) => {
                        if (linkProblem) activeLink.fix("source");
                        setOrderSource(value === "_all" ? "" : value);
                        setOrderPage(0);
                      }}
                    >
                      <SelectTrigger
                        className="h-8 w-44 text-xs"
                        aria-label={t("filter.sourceAriaLabel")}
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="_all">
                          {t("filter.sourceAll")}
                        </SelectItem>
                        {SOURCES.filter(Boolean).map((source) => (
                          <SelectItem key={source} value={source}>
                            {sourceLabel(source)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </>
              ) : (
                <>
                  {showsAccounts && (
                    <AutocompleteFilterField
                      trim={true}
                      label={t("table.account")}
                      value={tradeAccountDraft}
                      placeholder={t("filter.accountPlaceholder")}
                      suggestions={visibleAccountSuggestions}
                      onChange={(value) => {
                        if (
                          tradeAccount === globalAccountFilter.account &&
                          value === ""
                        ) {
                          globalAccountFilter.clear();
                        }
                        setTradeAccountDraft(value);
                      }}
                      onSuggestionSelect={(value) =>
                        applyTradeIdentityField("account", value)
                      }
                      onKeyDown={applyTradeIdentityFiltersOnEnter}
                      onClear={() => {
                        if (tradeAccount === globalAccountFilter.account) {
                          globalAccountFilter.clear();
                        }
                        setTradeAccountDraft("");
                        setTradeAccount("");
                        resetTradePage();
                      }}
                      clearLabel={tc("filters.clearField")}
                      globalToggle={tradeAccountGlobalToggle}
                    />
                  )}
                  <AutocompleteFilterField
                    trim={true}
                    label={t("filter.baseAssetLabel")}
                    value={tradeBaseAssetDraft}
                    placeholder={t("filter.baseAssetPlaceholder")}
                    suggestions={tradeBaseAssetSuggestions.codes}
                    onChange={setTradeBaseAssetDraft}
                    onSuggestionSelect={(value) =>
                      applyTradeIdentityField("baseAsset", value)
                    }
                    onKeyDown={applyTradeIdentityFiltersOnEnter}
                    onClear={() => {
                      setTradeBaseAssetDraft("");
                      setTradeBaseAsset("");
                      resetTradePage();
                    }}
                    clearLabel={tc("filters.clearField")}
                  />
                  <AutocompleteFilterField
                    trim={true}
                    label={t("filter.quoteAssetLabel")}
                    value={tradeQuoteAssetDraft}
                    placeholder={t("filter.quoteAssetPlaceholder")}
                    suggestions={tradeQuoteAssetSuggestions.codes}
                    onChange={setTradeQuoteAssetDraft}
                    onSuggestionSelect={(value) =>
                      applyTradeIdentityField("quoteAsset", value)
                    }
                    onKeyDown={applyTradeIdentityFiltersOnEnter}
                    onClear={() => {
                      setTradeQuoteAssetDraft("");
                      setTradeQuoteAsset("");
                      resetTradePage();
                    }}
                    clearLabel={tc("filters.clearField")}
                  />
                  <div className="flex items-end">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={applyTradeIdentityFilters}
                      disabled={!tradeIdentityDraftChanged}
                    >
                      {tc("filters.apply")}
                    </Button>
                  </div>
                  <div className="grid gap-1">
                    <FieldLabel>{t("filter.sideLabel")}</FieldLabel>
                    <Segmented
                      ariaLabel={t("filter.sideLabel")}
                      value={activeLink.invalid("side") ? undefined : tradeSide}
                      options={[
                        { value: "all", label: t("filter.side.all") },
                        { value: "buy", label: t("filter.side.buy") },
                        { value: "sell", label: t("filter.side.sell") },
                      ]}
                      onChange={(next) => {
                        if (linkProblem) activeLink.fix("side");
                        setTradeSide(next as "all" | OrderSide);
                        resetTradePage();
                      }}
                    />
                  </div>
                  <div className="grid gap-1">
                    <FieldLabel>{t("filter.sourceAriaLabel")}</FieldLabel>
                    <Select
                      value={
                        activeLink.invalid("source")
                          ? ""
                          : tradeSource || "_all"
                      }
                      onValueChange={(value) => {
                        if (linkProblem) activeLink.fix("source");
                        setTradeSource(value === "_all" ? "" : value);
                        resetTradePage();
                      }}
                    >
                      <SelectTrigger
                        className="h-8 w-44 text-xs"
                        aria-label={t("filter.sourceAriaLabel")}
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="_all">
                          {t("filter.sourceAll")}
                        </SelectItem>
                        {SOURCES.filter(Boolean).map((source) => (
                          <SelectItem key={source} value={source}>
                            {sourceLabel(source)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </>
              )}
            </FilterBar>
          </div>

          <Dialog
            open={moreFiltersOpen}
            onOpenChange={(next) => {
              if (next) {
                syncAdvancedDrafts();
              }
              setMoreFiltersOpen(next);
            }}
          >
            <DialogContent className="max-w-2xl">
              <DialogHeader>
                <DialogTitle>{tc("filters.more")}</DialogTitle>
                <DialogDescription>
                  {t("filter.advancedDescription")}
                </DialogDescription>
              </DialogHeader>
              {tab === "orders" ? (
                <div ref={advancedFilterDialogRef} className="grid gap-3">
                  {venueLabels && (
                    <VenueFilter
                      width={VENUE_FILTER_WIDTH}
                      label={tc("filters.venueLabel")}
                      value={orderAdvancedDraft.venue}
                      connections={venueConnections}
                      allLabel={tc("filters.all")}
                      anyLabel={tc("filters.venueAny")}
                      noneLabel={tc("filters.venueNone")}
                      onChange={(venue) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          venue,
                        }))
                      }
                    />
                  )}
                  <OrderStatusFilterGroup
                    selected={orderStatusesDraft}
                    onChange={setOrderStatusesDraft}
                  />
                  <div className="mt-2 grid gap-3 border-t border-border pt-3">
                    <RangeFilterControls
                      label={t("filter.amountLabel")}
                      mode={orderAdvancedDraft.amountMode}
                      refused={activeLink.invalid("amountMode")}
                      min={orderAdvancedDraft.amountMin}
                      max={orderAdvancedDraft.amountMax}
                      onMode={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          amountMode: value,
                        }))
                      }
                      onMin={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          amountMin: value,
                        }))
                      }
                      onMax={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          amountMax: value,
                        }))
                      }
                    />
                    <RangeFilterControls
                      label={t("filter.priceLabel")}
                      mode={orderAdvancedDraft.priceMode}
                      refused={activeLink.invalid("priceMode")}
                      min={orderAdvancedDraft.priceMin}
                      max={orderAdvancedDraft.priceMax}
                      onMode={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          priceMode: value,
                        }))
                      }
                      onMin={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          priceMin: value,
                        }))
                      }
                      onMax={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          priceMax: value,
                        }))
                      }
                    />
                    <RangeFilterControls
                      label={t("filter.timeLabel")}
                      mode={orderAdvancedDraft.atMode}
                      refused={activeLink.invalid("atMode")}
                      min={orderAdvancedDraft.atMin}
                      max={orderAdvancedDraft.atMax}
                      inputType="datetime-local"
                      onMode={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          atMode: value,
                        }))
                      }
                      onMin={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          atMin: value,
                        }))
                      }
                      onMax={(value) =>
                        setOrderAdvancedDraft((current) => ({
                          ...current,
                          atMax: value,
                        }))
                      }
                    />
                  </div>
                </div>
              ) : (
                <div ref={advancedFilterDialogRef} className="grid gap-3">
                  {venueLabels && (
                    <VenueFilter
                      width={VENUE_FILTER_WIDTH}
                      label={tc("filters.venueLabel")}
                      value={tradeAdvancedDraft.venue}
                      connections={venueConnections}
                      allLabel={tc("filters.all")}
                      anyLabel={tc("filters.venueAny")}
                      noneLabel={tc("filters.venueNone")}
                      onChange={(venue) =>
                        setTradeAdvancedDraft((current) => ({
                          ...current,
                          venue,
                        }))
                      }
                    />
                  )}
                  <div className="grid gap-3">
                    <div className="grid gap-1">
                      <FieldLabel>{t("filter.timeLabel")}</FieldLabel>
                      <TimeRangeFilter
                        operator={tradeAdvancedDraft.atMode || tradeAtMode}
                        refused={tradeAdvancedDraft.atMode === ""}
                        operators={operatorOptions(t, "time")}
                        operatorAriaLabel={t("table.time")}
                        from={tradeAdvancedDraft.atMin}
                        to={tradeAdvancedDraft.atMax}
                        showPresets={false}
                        clearLabel={tc("filters.clearField")}
                        onOperatorChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            atMode: value as RangeFilterMode,
                          }))
                        }
                        onFromChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            atMin: value,
                          }))
                        }
                        onToChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            atMax: value,
                          }))
                        }
                      />
                    </div>
                    <div className="grid gap-1">
                      <FieldLabel>{t("table.qty")}</FieldLabel>
                      <NumberRangeFilter
                        operator={
                          tradeAdvancedDraft.quantityMode || tradeQuantityMode
                        }
                        refused={tradeAdvancedDraft.quantityMode === ""}
                        operators={operatorOptions(t, "number")}
                        operatorAriaLabel={t("table.qty")}
                        min={tradeAdvancedDraft.quantityMin}
                        max={tradeAdvancedDraft.quantityMax}
                        clearLabel={tc("filters.clearField")}
                        onOperatorChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            quantityMode: value as RangeFilterMode,
                          }))
                        }
                        onMinChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            quantityMin: value,
                          }))
                        }
                        onMaxChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            quantityMax: value,
                          }))
                        }
                      />
                    </div>
                    <div className="grid gap-1">
                      <FieldLabel>{t("table.price")}</FieldLabel>
                      <NumberRangeFilter
                        operator={
                          tradeAdvancedDraft.priceMode || tradePriceMode
                        }
                        refused={tradeAdvancedDraft.priceMode === ""}
                        operators={operatorOptions(t, "number")}
                        operatorAriaLabel={t("table.price")}
                        min={tradeAdvancedDraft.priceMin}
                        max={tradeAdvancedDraft.priceMax}
                        clearLabel={tc("filters.clearField")}
                        onOperatorChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            priceMode: value as RangeFilterMode,
                          }))
                        }
                        onMinChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            priceMin: value,
                          }))
                        }
                        onMaxChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            priceMax: value,
                          }))
                        }
                      />
                    </div>
                    <div className="grid gap-1">
                      <FieldLabel>{t("table.lockPrice")}</FieldLabel>
                      <NumberRangeFilter
                        operator={
                          tradeAdvancedDraft.lockPriceMode || tradeLockPriceMode
                        }
                        refused={tradeAdvancedDraft.lockPriceMode === ""}
                        operators={operatorOptions(t, "number")}
                        operatorAriaLabel={t("table.lockPrice")}
                        min={tradeAdvancedDraft.lockPriceMin}
                        max={tradeAdvancedDraft.lockPriceMax}
                        clearLabel={tc("filters.clearField")}
                        onOperatorChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            lockPriceMode: value as RangeFilterMode,
                          }))
                        }
                        onMinChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            lockPriceMin: value,
                          }))
                        }
                        onMaxChange={(value) =>
                          setTradeAdvancedDraft((current) => ({
                            ...current,
                            lockPriceMax: value,
                          }))
                        }
                      />
                    </div>
                  </div>
                </div>
              )}
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => {
                    if (tab === "orders") {
                      setOrderStatusesDraft([]);
                      setOrderAdvancedDraft({
                        venue: "",
                        amountMode: "all",
                        amountMin: "",
                        amountMax: "",
                        priceMode: "all",
                        priceMin: "",
                        priceMax: "",
                        atMode: "all",
                        atMin: "",
                        atMax: "",
                      });
                    } else {
                      setTradeAdvancedDraft({
                        venue: "",
                        atMode: "after",
                        atMin: "",
                        atMax: "",
                        quantityMode: "eq",
                        quantityMin: "",
                        quantityMax: "",
                        priceMode: "eq",
                        priceMin: "",
                        priceMax: "",
                        lockPriceMode: "eq",
                        lockPriceMin: "",
                        lockPriceMax: "",
                      });
                    }
                  }}
                >
                  {tc("filters.removeAdvanced")}
                </Button>
                <Button
                  type="button"
                  onClick={applyAdvancedFilters}
                  disabled={
                    (tab === "orders" &&
                      (orderStatusesDraft.length === 0 ||
                        !orderAdvancedNumericValid)) ||
                    (tab === "trades" && !tradeAdvancedNumericValid)
                  }
                >
                  {tc("filters.applyAdvanced")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>

          {/* Orders view */}
          {tabAllowed.orders && (
            <TabsContent
              value="orders"
              className="flex flex-col gap-y-[var(--dens-row-gap)]"
            >
              {ordersResult.load.state === "loading" && (
                <TableSkeleton
                  cols={(venueLabels ? 10 : 9) + (showsAccounts ? 1 : 0)}
                />
              )}
              <StaleState {...ordersResult} />
              {ordersResult.load.state === "error" && (
                <ErrorState
                  message={ordersResult.load.error}
                  onRetry={ordersResult.reload}
                />
              )}
              {ordersResult.load.state === "ready" &&
                (ordersResult.load.data.items.length === 0 ? (
                  <>
                    {ordersResult.load.error === null &&
                      activeFilterChips.length === 0 && (
                        <VideoGuideNotice videos={["mcp"]} />
                      )}
                    <EmptyState
                      title={t("empty.orders.title")}
                      hint={t("empty.orders.hint")}
                      action={
                        canAddOrder ? (
                          <Button size="sm" onClick={openAddOrder}>
                            <Plus className="h-3.5 w-3.5" />
                            {t("addOrder.button")}
                          </Button>
                        ) : undefined
                      }
                    />
                  </>
                ) : (
                  <>
                    {orderPager}
                    <OrdersTable
                      venueLabels={venueLabels}
                      orders={pagedOrders}
                      activeSort={orderSort.sort}
                      activeOrder={orderSort.order}
                      onSortChange={(sort, order) => {
                        setOrderSort(order === "none" ? {} : { sort, order });
                        setOrderPage(0);
                      }}
                      onRowClick={(o) => openDetail(o.id)}
                      onFilterAccount={filterOrdersAccount}
                      onFilterInstrument={filterOrdersInstrument}
                      onClone={openCloneOrder}
                    />
                    {orderPager}
                  </>
                ))}
            </TabsContent>
          )}

          {/* Trades view */}
          {tabAllowed.trades && (
            <TabsContent
              value="trades"
              className="flex flex-col gap-y-[var(--dens-row-gap)]"
            >
              {tradesResult.load.state === "loading" && (
                <TableSkeleton
                  cols={(venueLabels ? 10 : 9) + (showsAccounts ? 1 : 0)}
                />
              )}
              <StaleState {...tradesResult} />
              {tradesResult.load.state === "error" && (
                <ErrorState
                  message={tradesResult.load.error}
                  onRetry={tradesResult.reload}
                />
              )}
              {tradesResult.load.state === "ready" &&
                (tradesResult.load.data.total === 0 ? (
                  <EmptyState
                    title={t("empty.trades.title")}
                    hint={t("empty.trades.hint")}
                  />
                ) : (
                  <>
                    {tradePager}
                    <TradesTable
                      venueLabels={venueLabels}
                      trades={pagedTrades}
                      activeSort={tradeSort.sort}
                      activeOrder={tradeSort.order}
                      onSortChange={(sort, order) => {
                        setTradeSort(order === "none" ? {} : { sort, order });
                        resetTradePage();
                      }}
                      onOrderClick={openDetail}
                      onFilterAccount={filterTradesAccount}
                      onFilterInstrument={filterTradesInstrument}
                      onCloneExecReport={openCloneExecReport}
                    />
                    {tradePager}
                  </>
                ))}
            </TabsContent>
          )}
        </Tabs>
      )}

      {/* Dialogs */}
      {canAddOrder && (
        <SubmitOrderDialog
          open={submitOpen}
          onClose={() => {
            setSubmitOpen(false);
            setSubmitInitialValues(undefined);
          }}
          onCreated={ordersResult.reload}
          onOpenDetail={(id, banner) =>
            openDetailWithBanner(
              id,
              banner ?? { text: t("addOrder.added"), tone: "ok" },
            )
          }
          accountSuggestions={allAccountSuggestions}
          tradingSnapshot={tradingSnapshot}
          initialValues={submitInitialValues}
        />
      )}

      <OrderDetailDialog
        orderExternalId={detailOrderExternalId}
        refreshKey={detailRefreshKey}
        onClose={closeDetail}
        onExecReport={openExecReport}
        onCloneOrder={openCloneOrder}
        onCloneExecReport={openCloneExecReport}
        onWorkflowShortcutCompleted={() => {
          setDetailRefreshKey((value) => value + 1);
          ordersResult.reload();
        }}
        inFlightReviewAction={
          detailOrderExternalId === null
            ? null
            : (inFlightReviewActions.get(detailOrderExternalId) ?? null)
        }
        onReviewDecisionStarted={(orderExternalId, action) => {
          setInFlightReviewActions((current) =>
            new Map(current).set(orderExternalId, action),
          );
        }}
        onReviewDecisionCompleted={(orderExternalId, result) => {
          setInFlightReviewActions((current) => {
            const next = new Map(current);
            next.delete(orderExternalId);
            return next;
          });
          // undefined means the starting dialog closed and skipped its re-read;
          // the ref avoids the render closure that started the decision.
          if (currentDetailOrderExternalId.current === orderExternalId) {
            if (result) setDetailSuccessBanner(result.banner);
            else setDetailRefreshKey((value) => value + 1);
          }
          ordersResult.reload();
        }}
        successBanner={detailSuccessBanner}
        tradingSnapshot={tradingSnapshot}
      />

      <ExecReportDialog
        orderExternalId={execReportOrderExternalId}
        onClose={closeExecReport}
        onSubmitted={(update) => {
          // Reflect only server truth: refetch the table and the open detail so
          // the rendered status/leaves come from the engine, not the request.
          if (detailOrderExternalId === update.orderExternalId) {
            setDetailRefreshKey((value) => value + 1);
          }
          ordersResult.reload();
          tradesResult.reload();
        }}
        initialValues={execReportInitialValues}
      />
      <Dialog open={lookupNotFoundOpen} onOpenChange={setLookupNotFoundOpen}>
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle>{t("lookup.notFound.title")}</DialogTitle>
            <DialogDescription>
              {t("lookup.notFound.description", {
                externalId: lookupId,
              })}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button type="button" onClick={() => setLookupNotFoundOpen(false)}>
              {t("lookup.notFound.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <OrderVerificationPanel
        orderExternalId={null}
        initialMode="verify"
        open={verifyEnvelopeOpen}
        onOpenChange={setVerifyEnvelopeOpen}
      />
    </Page>
  );
}
