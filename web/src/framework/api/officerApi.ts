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

import { windowMsToDuration } from "./windowDuration";
import { ApiError, type ApiClient } from "./createApiClient";
import type {
  AlertFailure,
  Account,
  AccountListFilters,
  AccountLimits,
  Adjustment,
  Asset,
  AdjustmentAccepted,
  AdjustmentAmount,
  AdjustmentRejected,
  AdjustmentRequest,
  AdjustmentType,
  SignedApproval,
  AssetClass,
  AssetClassListFilters,
  AssetListFilters,
  AuditActionGroup,
  AuditDetail,
  AuditEntry,
  Balance,
  BalanceListFilters,
  BackupArchive,
  BackupRestoreSummary,
  BackupScope,
  BoundsPair,
  BusinessCsvDelimiter,
  BusinessCsvEntity,
  BusinessCsvExportFilters,
  CheckReject,
  CheckResult,
  ConfirmOrderReviewResponse,
  Commission,
  FrameworkCredentialStorage,
  EngineHealth,
  ExecutionBlock,
  ExecutionOutcome,
  ExecutionReportResult,
  Group,
  GroupListFilters,
  Health,
  Limit,
  LimitTarget,
  TradingMode,
  TestExecutionPolicy,
  TestExecutionPolicyState,
  TestExecutionRule,
  TradingConnectionState,
  TradingProvider,
  TradingInstrument,
  TradingAccessGrant,
  TradingAccessSubject,
  TradingConnection,
  TradingSnapshot,
  TradingConnectionCheck,
  TradingSymbolVerification,
  TradingSymbolMatch,
  TradingSymbolSearch,
  TradingDestination,
  VenueOrder,
  VenueSendOutcome,
  VenueSendResult,
  OrderDetail,
  OrderReview,
  ReviewMark,
  Diagnostic,
  DiagnosticAction,
  MarketDataInstrument,
  MarketDataInstance,
  MarketDataProvider,
  MarketDataQuote,
  MarketDataReferences,
  MarketDataStatus,
  MarketDataSymbolMatch,
  MarketDataSymbolSearch,
  MarketDataSymbolVerification,
  McpCommand,
  NodeHealth,
  SignedApprovalResponse,
  AttestationResult,
  EventAttestation,
  SubmitMode,
  EventReproduction,
  EventReproductionESign,
  EventReproductionRequest,
  EventReproductionResponse,
  Order,
  OrderEvent,
  OrderListFilters,
  OrderMutationResponse,
  OrderSizeLimit,
  PositionLimit,
  PublicKeyMaterial,
  PageRequest,
  PagedResult,
  Policy,
  PolicyListFilters,
  PolicyPositionValues,
  PreMigrationBackup,
  RateLimit,
  RangeFilterMode,
  SigningKey,
  SigningKeyFormat,
  SigningKeysStatus,
  SigningKeyResult,
  Overview,
  RestoreMode,
  ServiceInfo,
  ServiceLogs,
  Source,
  SortOrder,
  SpotFundsPnlBoundsLimit,
  Status,
  StoreHealth,
  TextMatchMode,
  Trade,
} from "../../api/types";
import {
  SPOT_FUNDS_PNL_POLICIES,
  SPOT_FUNDS_PNL_POLICY_IDS,
  isSpotFundsPnlPolicy,
} from "../../api/spotFundsPnlPolicies";
import {
  ADJUSTMENT_TYPES,
  isReviewMarkMode,
  isRuleMode,
  isSpotFundsLimitMode,
  limitPolicyHasMode,
  SPOT_FUNDS_LIMIT_MODES,
  type RuleMode,
  type SpotFundsLimitMode,
} from "../registries/vocabulary";
import { isRfc3339Time } from "./rfc3339";

type Json = Record<string, unknown>;

/**
 * Choice for an account-naming request whose account code does not exist yet:
 * `"create"` creates it with default settings (no group, no currency) and
 * proceeds; `"reject"` fails the request instead. Required whenever the
 * request names a non-empty account code; ignored otherwise.
 */
export type MissingAccountPolicy = "create" | "reject";

/** Registration choice for writes naming an asset. */
export type MissingAssetPolicy = "create" | "reject";

function assetQuery(code: string, policy: MissingAssetPolicy): string {
  return code ? `?missingAsset=${policy}` : "";
}

function missingAccountQuery(missingAccount: MissingAccountPolicy): string {
  return `missingAccount=${missingAccount}`;
}

function isObject(v: unknown): v is Json {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/**
 * Read a property trying several candidate keys. The Go handler may emit keys
 * as PascalCase, camelCase, or snake_case depending on its JSON tags;
 * tolerating all three keeps the dashboard robust against the exact handler
 * implementation.
 */
function pick(obj: Json, ...keys: string[]): unknown {
  for (const key of keys) {
    if (key in obj) {
      return obj[key];
    }
  }
  return undefined;
}

function asString(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function requireStringField(
  obj: Json,
  label: string,
  ...keys: string[]
): string {
  const value = pick(obj, ...keys);
  if (typeof value !== "string") {
    throw new ApiError(`${label} is missing from the API response`, "internal");
  }
  return value;
}

function parseGoDurationSeconds(value: string): number | null {
  const text = value.trim();
  if (text.length === 0 || text === "0") {
    return null;
  }
  const unit: Record<string, number> = {
    ns: 1e-9,
    us: 1e-6,
    "\u00b5s": 1e-6,
    ms: 1e-3,
    s: 1,
    m: 60,
    h: 3600,
  };
  const re = /(\d+(?:\.\d+)?)(ns|us|\u00b5s|ms|s|m|h)/g;
  let total = 0;
  let consumed = 0;
  let match: RegExpExecArray | null;
  while ((match = re.exec(text)) !== null) {
    consumed += match[0].length;
    total += parseFloat(match[1]) * unit[match[2]];
  }
  if (consumed !== text.length || total <= 0) {
    return null;
  }
  return total;
}

function requireBooleanField(obj: Json, name: string): boolean {
  const value = obj[name];
  if (typeof value !== "boolean") {
    throw new ApiError(
      `Invalid or missing ${name} in the API response`,
      "internal",
    );
  }
  return value;
}

function asInt(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function asSource(v: unknown): Source {
  switch (v) {
    case "panel":
    case "api":
    case "mcp":
    case "system":
      return v;
    default:
      throw new ApiError(
        "Invalid record source in the API response",
        "internal",
      );
  }
}

function accountBlockState(o: Json) {
  const { blocked, accountBlocked, groupBlocked, blockSource } = o;
  if (
    typeof blocked !== "boolean" ||
    typeof accountBlocked !== "boolean" ||
    typeof groupBlocked !== "boolean" ||
    (blockSource !== "account" &&
      blockSource !== "group" &&
      blockSource !== "none") ||
    blocked !== (accountBlocked || groupBlocked) ||
    (blockSource === "account") !== accountBlocked ||
    (blockSource === "none") !== !blocked
  ) {
    throw new ApiError(
      "Invalid account block state in the API response",
      "internal",
    );
  }
  return { blocked, accountBlocked, groupBlocked, blockSource } as const;
}

function normalizeEngine(v: unknown): EngineHealth {
  const o = isObject(v) ? v : {};
  return {
    version: asString(pick(o, "version", "Version")),
    buildProfile: asString(
      pick(o, "buildProfile", "BuildProfile", "build_profile"),
    ),
    running: requireBooleanField(o, "running"),
  };
}

function normalizeStore(v: unknown): StoreHealth {
  const o = isObject(v) ? v : {};
  return {
    path: asString(pick(o, "path", "Path")),
    schemaVersion: asInt(
      pick(o, "schemaVersion", "SchemaVersion", "schema_version"),
    ),
    reachable: requireBooleanField(o, "reachable"),
  };
}

function normalizeNode(v: unknown): NodeHealth {
  const o = isObject(v) ? v : {};
  return {
    engine: normalizeEngine(pick(o, "engine", "Engine")),
    store: normalizeStore(pick(o, "store", "Store")),
  };
}

function normalizeStatus(v: unknown): Status {
  const o = isObject(v) ? v : {};
  return {
    node: normalizeNode(pick(o, "node", "Node")),
    healthy: requireBooleanField(o, "healthy"),
  };
}

function normalizeAccount(v: unknown): Account {
  const o = isObject(v) ? v : {};
  const code = asString(pick(o, "code", "Code", "id", "Id", "ID"));
  const title = asString(pick(o, "title", "Title"));
  const status = pick(o, "status", "Status");
  if (status !== "active" && status !== "archived") {
    throw new ApiError(
      "Invalid account status in the API response",
      "internal",
    );
  }
  const cascadeValue = pick(o, "currencyCascade", "CurrencyCascade");
  const cascade = isObject(cascadeValue) ? cascadeValue : {};
  return {
    status,
    code,
    title,
    currency: asString(pick(o, "currency", "Currency")),
    effectiveCurrency: asString(
      pick(o, "effectiveCurrency", "EffectiveCurrency", "effective_currency"),
    ),
    currencyOrigin: asString(
      pick(o, "currencyOrigin", "CurrencyOrigin", "currency_origin"),
    ),
    currencyCascade: {
      account: asString(pick(cascade, "account", "Account")),
      group: asString(pick(cascade, "group", "Group")),
      default: asString(pick(cascade, "default", "Default")),
    },
    ...accountBlockState(o),
    blockReason: requireStringField(o, "blockReason", "blockReason"),
    accountBlockReason: requireStringField(
      o,
      "accountBlockReason",
      "accountBlockReason",
    ),
    groupBlockReason: requireStringField(
      o,
      "groupBlockReason",
      "groupBlockReason",
    ),
    group: asString(pick(o, "group", "Group")),
    notes: asString(pick(o, "notes", "Notes")),
    pnl: asString(pick(o, "pnl", "Pnl")),
    pnlHaltReason: asString(
      pick(o, "pnlHaltReason", "PnlHaltReason", "pnl_halt_reason"),
    ),
    ...listVenueAccess(o, "account"),
  };
}

/**
 * The list-only venueAccess flag: absent outside list rows, and a present
 * non-boolean is a contract violation rather than a missing flag.
 */
function listVenueAccess(
  o: Record<string, unknown>,
  entity: "account" | "group",
): { venueAccess?: boolean } {
  if (!("venueAccess" in o)) {
    return {};
  }
  if (typeof o.venueAccess !== "boolean") {
    throw new ApiError(
      `Invalid ${entity} venueAccess in the API response`,
      "internal",
    );
  }
  return { venueAccess: o.venueAccess };
}

function normalizeGroup(v: unknown): Group {
  const o = isObject(v) ? v : {};
  const code = asString(pick(o, "code", "Code", "id", "Id", "ID"));
  const title = asString(pick(o, "title", "Title"));
  return {
    code,
    title,
    currency: asString(pick(o, "currency", "Currency")),
    notes: asString(pick(o, "notes", "Notes")),
    blocked: requireBooleanField(o, "blocked"),
    blockReason: requireStringField(o, "blockReason", "blockReason"),
    ...listVenueAccess(o, "group"),
  };
}

function readCount(
  record: unknown,
  name: "positionCount" | "accountCount" | "total",
): number {
  const count = isObject(record) ? record[name] : undefined;
  if (typeof count !== "number" || !Number.isSafeInteger(count) || count < 0) {
    throw new ApiError(
      `Invalid or missing ${name} in the API response`,
      "internal",
    );
  }
  return count;
}

function normalizeAccountRow(v: unknown): Account {
  if (!isObject(v)) {
    throw new ApiError("Expected an account list row", "internal");
  }
  const account = normalizeAccount(v);
  account.positionCount = readCount(v, "positionCount");
  account.venueAccess = requireBooleanField(v, "venueAccess");
  return account;
}

function normalizeGroupRow(v: unknown): Group {
  if (!isObject(v)) {
    throw new ApiError("Expected a group list row", "internal");
  }
  const group = normalizeGroup(v);
  group.accountCount = readCount(v, "accountCount");
  group.positionCount = readCount(v, "positionCount");
  group.venueAccess = requireBooleanField(v, "venueAccess");
  return group;
}

/** The assets a balance row has no quote for: named by the `missing_fx` halt
 *  and by nothing else. */
function missingQuotes(row: Json, haltReason: string): string[] {
  const named = row.unrealizedPnlMissingQuotes;
  if (haltReason !== "missing_fx" && named === undefined) return [];
  if (
    haltReason !== "missing_fx" ||
    !Array.isArray(named) ||
    named.length === 0 ||
    !named.every((asset) => typeof asset === "string" && asset !== "")
  ) {
    throw new ApiError("Inconsistent unrealizedPnlMissingQuotes", "internal");
  }
  return named;
}

function normalizeBalance(v: unknown): Balance {
  if (!isObject(v) || !Array.isArray(v.shortProceeds)) {
    throw new ApiError("Expected a shortProceeds array", "internal");
  }
  const o = v;
  const seen = new Set<string>();
  const shortProceeds = v.shortProceeds.map((item: unknown) => {
    if (!isObject(item)) {
      throw new ApiError("Invalid shortProceeds entry", "internal");
    }
    const currency = requireStringField(item, "Proceeds currency", "currency");
    const amount = requireStringField(item, "Proceeds amount", "amount");
    if (currency === "" || seen.has(currency) || amount === "") {
      throw new ApiError("Invalid proceeds currency or amount", "internal");
    }
    seen.add(currency);
    const costBasis = requireStringField(item, "Proceeds cost", "costBasis");
    return { currency, amount, costBasis };
  });
  const unrealizedPnlHaltReason = asString(o.unrealizedPnlHaltReason);
  return {
    shortProceeds,
    account: asString(pick(o, "account", "Account")),
    asset: asString(pick(o, "asset", "Asset")),
    available: asString(pick(o, "available", "Available")),
    held: asString(pick(o, "held", "Held")),
    incoming: asString(pick(o, "incoming", "Incoming")),
    averageEntryPrice: asString(
      pick(o, "averageEntryPrice", "AverageEntryPrice", "average_entry_price"),
    ),
    realizedPnl: asString(
      pick(o, "realizedPnl", "RealizedPnl", "realized_pnl"),
    ),
    realizedPnlHaltReason: asString(
      pick(
        o,
        "realizedPnlHaltReason",
        "RealizedPnlHaltReason",
        "realized_pnl_halt_reason",
      ),
    ),
    unrealizedPnl: asString(o.unrealizedPnl),
    unrealizedPnlHaltReason,
    unrealizedPnlMissingQuotes: missingQuotes(o, unrealizedPnlHaltReason),
    accountCurrency: asString(
      pick(o, "accountCurrency", "AccountCurrency", "account_currency"),
    ),
    accountArchived: requireBooleanField(o, "accountArchived"),
    updatedAt: asString(pick(o, "updatedAt", "UpdatedAt", "updated_at")),
  };
}

function normalizeAdjustmentAmount(v: unknown): AdjustmentAmount | undefined {
  if (!isObject(v)) {
    return undefined;
  }
  return {
    mode: asString(pick(v, "mode", "Mode")) as AdjustmentAmount["mode"],
    value: asString(pick(v, "value", "Value")),
  };
}

function normalizeBoundsPair(v: unknown): BoundsPair | undefined {
  if (!isObject(v)) {
    return undefined;
  }
  const lower = pick(v, "lower", "Lower");
  const upper = pick(v, "upper", "Upper");
  const result: BoundsPair = {};
  if (lower !== undefined) {
    result.lower = asString(lower);
  }
  if (upper !== undefined) {
    result.upper = asString(upper);
  }
  return result;
}

function normalizeAdjustmentType(v: unknown): AdjustmentType {
  const type = ADJUSTMENT_TYPES.find((candidate) => candidate === v);
  if (type === undefined) {
    throw new ApiError(
      "Invalid or missing adjustment type in the API response",
      "internal",
    );
  }
  return type;
}

function proceedsText(item: Json, key: string): string {
  const value = requireStringField(item, "shortProceeds." + key, key);
  if (value === "")
    throw new ApiError("Empty shortProceeds " + key, "internal");
  return value;
}

function normalizeAdjustmentRequest(v: unknown): AdjustmentRequest {
  const o = isObject(v) ? v : {};
  const req: AdjustmentRequest = {
    type: normalizeAdjustmentType(o.type),
    asset: asString(pick(o, "asset", "Asset")),
  };
  if ("shortProceeds" in o) {
    const p = o.shortProceeds;
    if (
      !isObject(p) ||
      !isObject(p.amount) ||
      (p.amount.mode !== "absolute" && p.amount.mode !== "delta")
    ) {
      throw new ApiError("Invalid shortProceeds adjustment", "internal");
    }
    req.shortProceeds = {
      currency: proceedsText(p, "currency"),
      amount: { mode: p.amount.mode, value: proceedsText(p.amount, "value") },
    };
    if ("costBasis" in p) {
      req.shortProceeds.costBasis = proceedsText(p, "costBasis");
    }
  }
  const id = pick(o, "id", "Id", "ID");
  if (id !== undefined) {
    req.id = asString(id);
  }
  const balance = normalizeAdjustmentAmount(pick(o, "balance", "Balance"));
  if (balance) {
    req.balance = balance;
  }
  const held = normalizeAdjustmentAmount(pick(o, "held", "Held"));
  if (held) {
    req.held = held;
  }
  const incoming = normalizeAdjustmentAmount(pick(o, "incoming", "Incoming"));
  if (incoming) {
    req.incoming = incoming;
  }
  const balanceBounds = normalizeBoundsPair(
    pick(o, "balanceBounds", "BalanceBounds", "balance_bounds"),
  );
  if (balanceBounds) {
    req.balanceBounds = balanceBounds;
  }
  const heldBounds = normalizeBoundsPair(
    pick(o, "heldBounds", "HeldBounds", "held_bounds"),
  );
  if (heldBounds) {
    req.heldBounds = heldBounds;
  }
  const incomingBounds = normalizeBoundsPair(
    pick(o, "incomingBounds", "IncomingBounds", "incoming_bounds"),
  );
  if (incomingBounds) {
    req.incomingBounds = incomingBounds;
  }
  const aep = pick(
    o,
    "averageEntryPrice",
    "AverageEntryPrice",
    "average_entry_price",
  );
  if (aep !== undefined) {
    req.averageEntryPrice = asString(aep);
  }
  const realizedPnl = pick(o, "realizedPnl", "RealizedPnl", "realized_pnl");
  if (realizedPnl !== undefined) {
    req.realizedPnl = asString(realizedPnl);
  }
  return req;
}

function normalizeAdjustmentAccepted(
  v: unknown,
): AdjustmentAccepted | undefined {
  if (v === undefined) return undefined;
  if (!isObject(v)) {
    throw new ApiError("Invalid accepted adjustment outcome", "internal");
  }
  if (!Array.isArray(v.shortProceeds) || v.shortProceeds.length > 1) {
    throw new ApiError("Invalid shortProceeds result array", "internal");
  }
  const shortProceeds = v.shortProceeds.map((p: unknown) => {
    if (!isObject(p))
      throw new ApiError("Invalid shortProceeds result", "internal");
    return {
      currency: proceedsText(p, "currency"),
      delta: proceedsText(p, "delta"),
      result: proceedsText(p, "result"),
      costBasis: requireStringField(p, "shortProceeds.costBasis", "costBasis"),
    };
  });
  const pnl = v.realizedPnlResult;
  if (!isObject(pnl)) {
    throw new ApiError(
      "Invalid realized P&L result in the API response",
      "internal",
    );
  }
  const delta = requireStringField(pnl, "delta", "delta");
  const result = requireStringField(pnl, "result", "result");
  return {
    ...balanceChanges(v),
    shortProceeds,
    realizedPnlResult:
      delta === "" && result === "" ? undefined : { delta, result },
  };
}

function normalizeAdjustmentRejected(
  v: unknown,
): AdjustmentRejected | undefined {
  if (v === undefined) return undefined;
  if (!isObject(v)) {
    throw new ApiError("Invalid rejected adjustment outcome", "internal");
  }
  return {
    code: requireStringField(v, "Adjustment code", "code"),
    scope: asString(v.scope),
    policy: asString(v.policy),
    reason: requireStringField(v, "Adjustment reason", "reason"),
    details:
      "details" in v
        ? requireStringField(v, "Adjustment details", "details")
        : "",
  };
}

function normalizeAdjustment(v: unknown): Adjustment {
  if (!isObject(v)) {
    throw new ApiError("Invalid adjustment in the API response", "internal");
  }
  const request = normalizeAdjustmentRequest(v.request);
  const { status, outcome } = v;
  if (
    !isObject(outcome) ||
    (status !== "accepted" && status !== "rejected") ||
    (status === "accepted"
      ? outcome.accepted === undefined || outcome.rejected !== undefined
      : outcome.rejected === undefined || outcome.accepted !== undefined)
  ) {
    throw new ApiError(
      "Inconsistent adjustment outcome in the API response",
      "internal",
    );
  }
  const accepted = normalizeAdjustmentAccepted(outcome.accepted);
  // The movement of the named currency is reported even when nothing moved.
  if (
    accepted &&
    accepted.shortProceeds[0]?.currency !== request.shortProceeds?.currency
  ) {
    throw new ApiError("Inconsistent shortProceeds outcome", "internal");
  }
  return {
    id: requireStringField(v, "id", "id"),
    account: requireStringField(v, "account", "account"),
    at: requireStringField(v, "at", "at"),
    principal: asString(v.principal) || undefined,
    principalTitle: asString(v.principalTitle) || undefined,
    source: asSource(v.source),
    asset: request.asset,
    status,
    request,
    accepted,
    rejected: normalizeAdjustmentRejected(outcome.rejected),
  };
}

function normalizeOrder(v: unknown): Order {
  const o = isObject(v) ? v : {};
  const venueConnection = asString(o.venueConnection) || undefined;
  const rawDisplayPrice = pick(
    o,
    "displayPrice",
    "DisplayPrice",
    "display_price",
  );
  const amountValue = asString(
    pick(o, "amountValue", "AmountValue", "amount_value"),
  );
  const leavesQuantity = requireStringField(
    o,
    "leavesQuantity",
    "leavesQuantity",
    "LeavesQuantity",
    "leaves_quantity",
  );
  const amountKind = pick(o, "amountKind", "AmountKind", "amount_kind");
  if (amountKind !== "quantity" && amountKind !== "volume") {
    throw new ApiError(
      "Invalid order amount kind in the API response",
      "internal",
    );
  }
  return {
    id: asString(pick(o, "id", "Id", "ID")),
    account: asString(pick(o, "account", "Account")),
    at: asString(pick(o, "at", "At")),
    principal: asString(pick(o, "principal", "Principal")) || undefined,
    principalTitle: asString(o.principalTitle) || undefined,
    ...(venueConnection ? { venueConnection } : {}),
    source: asSource(pick(o, "source", "Source")),
    baseAsset: asString(pick(o, "baseAsset", "BaseAsset", "base_asset")),
    quoteAsset: asString(pick(o, "quoteAsset", "QuoteAsset", "quote_asset")),
    side: asString(pick(o, "side", "Side")) as Order["side"],
    amountKind,
    amountValue,
    commissionSubtotals: normalizeArray(
      pick(
        o,
        "commissionSubtotals",
        "CommissionSubtotals",
        "commission_subtotals",
      ),
      normalizeCommission,
    ),
    leavesQuantity,
    price: asString(pick(o, "price", "Price")),
    status: asString(pick(o, "status", "Status")),
    displayPrice: asString(rawDisplayPrice),
    dropCopy: requireBooleanField(o, "dropCopy"),
    signed: requireBooleanField(o, "signed"),
  };
}

function normalizeOrderEvent(v: unknown): OrderEvent {
  const o = isObject(v) ? v : {};
  const event: OrderEvent = {
    id: asString(pick(o, "id", "Id", "ID")),
    order: asString(pick(o, "order", "Order")),
    at: asString(pick(o, "at", "At")),
    type: asString(pick(o, "type", "Type")),
    source: asSource(pick(o, "source", "Source")),
    principal: asString(pick(o, "principal", "Principal")) || undefined,
    principalTitle: asString(o.principalTitle) || undefined,
    signed: requireBooleanField(o, "signed"),
  };
  const alg = pick(o, "alg", "Alg");
  if (typeof alg === "string" && alg.length > 0) {
    event.alg = alg;
  }
  const rejectCode = pick(o, "rejectCode", "RejectCode", "reject_code");
  if (rejectCode !== undefined) {
    event.rejectCode = asString(rejectCode);
  }
  const rejectScope = pick(o, "rejectScope", "RejectScope", "reject_scope");
  if (rejectScope !== undefined) {
    event.rejectScope = asString(rejectScope);
  }
  const rejectPolicy = pick(o, "rejectPolicy", "RejectPolicy", "reject_policy");
  if (rejectPolicy !== undefined) {
    event.rejectPolicy = asString(rejectPolicy);
  }
  const rejectReason = pick(o, "rejectReason", "RejectReason", "reject_reason");
  if (rejectReason !== undefined) {
    event.rejectReason = asString(rejectReason);
  }
  const rejectDetails = pick(
    o,
    "rejectDetails",
    "RejectDetails",
    "reject_details",
  );
  if (rejectDetails !== undefined) {
    event.rejectDetails = asString(rejectDetails);
  }
  const fillQuantity = pick(o, "fillQuantity", "FillQuantity", "fill_quantity");
  if (fillQuantity !== undefined) {
    event.fillQuantity = asString(fillQuantity);
  }
  const fillPrice = pick(o, "fillPrice", "FillPrice", "fill_price");
  if (fillPrice !== undefined) {
    event.fillPrice = asString(fillPrice);
  }
  const fillLockPrice = pick(
    o,
    "fillLockPrice",
    "FillLockPrice",
    "fill_lock_price",
  );
  if (fillLockPrice !== undefined) {
    event.fillLockPrice = asString(fillLockPrice);
  }
  const leavesQuantity = pick(
    o,
    "leavesQuantity",
    "LeavesQuantity",
    "leaves_quantity",
  );
  if (leavesQuantity !== undefined) {
    event.leavesQuantity = asString(leavesQuantity);
  }
  const orderStatus = pick(o, "orderStatus", "OrderStatus", "order_status");
  if (orderStatus !== undefined) {
    event.orderStatus = asString(orderStatus);
  }
  const executionReport = normalizeExecutionReportRequestRecord(
    pick(o, "executionReport", "ExecutionReport", "execution_report"),
  );
  if (executionReport !== undefined) {
    event.executionReport = executionReport;
  }
  event.commission = normalizeCommissionOptional(
    pick(o, "commission", "Commission"),
  );
  return event;
}

function normalizeExecutionReportRequestRecord(
  v: unknown,
): OrderEvent["executionReport"] {
  if (!isObject(v)) {
    return undefined;
  }
  return {
    id: asString(pick(v, "id", "Id", "ID")),
    baseAsset: asString(pick(v, "baseAsset", "BaseAsset", "base_asset")),
    quoteAsset: asString(pick(v, "quoteAsset", "QuoteAsset", "quote_asset")),
    fillQuantity: asString(
      pick(v, "fillQuantity", "FillQuantity", "fill_quantity"),
    ),
    fillPrice: asString(pick(v, "fillPrice", "FillPrice", "fill_price")),
    leavesQuantity: asString(
      pick(v, "leavesQuantity", "LeavesQuantity", "leaves_quantity"),
    ),
    lockPrice: asString(pick(v, "lockPrice", "LockPrice", "lock_price")),
    commission:
      normalizeCommissionOptional(pick(v, "commission", "Commission")) ?? null,
    order: asString(pick(v, "order", "Order")),
    account: asString(pick(v, "account", "Account")),
    side: asString(pick(v, "side", "Side")),
    orderStatus: asString(
      pick(v, "orderStatus", "OrderStatus", "order_status"),
    ),
    force: requireBooleanField(v, "force"),
  };
}

function normalizeTrade(v: unknown): Trade {
  const o = isObject(v) ? v : {};
  const venueConnection = asString(o.venueConnection) || undefined;
  return {
    id: asString(pick(o, "id")),
    order: asString(pick(o, "order", "Order")),
    account: asString(pick(o, "account", "Account")),
    at: asString(pick(o, "at", "At")),
    principal: asString(pick(o, "principal", "Principal")) || undefined,
    principalTitle: asString(o.principalTitle) || undefined,
    ...(venueConnection ? { venueConnection } : {}),
    source: asSource(pick(o, "source", "Source")),
    baseAsset: asString(pick(o, "baseAsset", "BaseAsset", "base_asset")),
    quoteAsset: asString(pick(o, "quoteAsset", "QuoteAsset", "quote_asset")),
    side: asString(pick(o, "side", "Side")) as Trade["side"],
    quantity: asString(pick(o, "quantity", "Quantity")),
    price: asString(pick(o, "price", "Price")),
    lockPrice: asString(pick(o, "lockPrice", "LockPrice", "lock_price")),
    commission: normalizeCommissionOptional(
      pick(o, "commission", "Commission"),
    ),
  };
}

function normalizeCommission(v: unknown): Commission {
  const o = isObject(v) ? v : {};
  return {
    amount: asString(pick(o, "amount", "Amount")),
    currency: asString(pick(o, "currency", "Currency")),
  };
}

function normalizeCommissionOptional(v: unknown): Commission | undefined {
  if (!isObject(v)) {
    return undefined;
  }
  const commission = normalizeCommission(v);
  return commission.amount !== "" && commission.currency !== ""
    ? commission
    : undefined;
}

function normalizeValues(v: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (isObject(v)) {
    for (const [key, raw] of Object.entries(v)) {
      out[key] = asString(raw);
    }
  }
  return out;
}

function normalizeLimit(v: unknown): Limit {
  const o = isObject(v) ? v : {};
  const policy = asString(pick(o, "policy", "Policy"));
  return {
    policy,
    mode: requireLimitMode(o, policy),
    scope: asString(pick(o, "scope", "Scope")),
    account: asString(pick(o, "account", "Account")),
    accountGroup: asString(pick(o, "accountGroup", "AccountGroup")),
    asset: asString(pick(o, "asset", "Asset")),
    values: normalizeValues(pick(o, "values", "Values")),
  };
}

function normalizeRateLimit(v: unknown): RateLimit {
  const o = isObject(v) ? v : {};
  return {
    mode: requireRuleMode(o),
    scope: asString(pick(o, "scope", "Scope")),
    account: asString(pick(o, "account", "Account")),
    asset: asString(pick(o, "asset", "Asset")),
    windowMs: asInt(pick(o, "windowMs", "WindowMs", "window_ms")),
    maxOrders: asInt(pick(o, "maxOrders", "MaxOrders", "max_orders")),
  };
}

function normalizeOrderSizeLimit(v: unknown): OrderSizeLimit {
  const o = isObject(v) ? v : {};
  return {
    mode: requireRuleMode(o),
    scope: asString(pick(o, "scope", "Scope")),
    account: asString(pick(o, "account", "Account")),
    asset: asString(pick(o, "asset", "Asset")),
    maxQuantity: asString(
      pick(o, "maxQuantity", "MaxQuantity", "max_quantity"),
    ),
    maxNotional: asString(
      pick(o, "maxNotional", "MaxNotional", "max_notional"),
    ),
  };
}

function normalizeSpotFundsPnlBoundsLimit(v: unknown): SpotFundsPnlBoundsLimit {
  const o = isObject(v) ? v : {};
  return {
    mode: requireRuleMode(o),
    scope: asString(pick(o, "scope", "Scope")),
    account: asString(pick(o, "account", "Account")),
    accountGroup: asString(pick(o, "accountGroup", "AccountGroup")),
    currency: requireStringField(
      o,
      "P&L bounds currency",
      "currency",
      "Currency",
    ),
    lowerBound: asString(pick(o, "lowerBound", "LowerBound", "lower_bound")),
    upperBound: asString(pick(o, "upperBound", "UpperBound", "upper_bound")),
  };
}

/** Both ceilings of a position barrier; the server sends an unset one empty
 *  and never leaves both unset. */
function requirePositionCeilings(v: Json): PolicyPositionValues {
  const maxPosition = requireStringField(v, "Position ceiling", "maxPosition");
  const maxShort = requireStringField(v, "Short position ceiling", "maxShort");
  if (maxPosition === "" && maxShort === "") {
    throw new ApiError(
      "Position limit has neither ceiling in the API response",
      "internal",
    );
  }
  return { maxPosition, maxShort };
}

/** The form fields of both position ceilings. */
function positionValues(v: PolicyPositionValues): Limit["values"] {
  return { max_position: v.maxPosition, max_short: v.maxShort };
}

function normalizePositionLimit(v: unknown): PositionLimit {
  if (!isObject(v)) {
    throw new ApiError(
      "Position limit is missing from the API response",
      "internal",
    );
  }
  return {
    mode: requireRuleMode(v),
    scope: requireStringField(v, "Position limit scope", "scope"),
    account: requireStringField(v, "Position limit account", "account"),
    asset: requireStringField(v, "Position limit asset", "asset"),
    ...requirePositionCeilings(v),
  };
}

function normalizeAccountLimits(v: unknown): AccountLimits {
  const o = isObject(v) ? v : {};
  const positionLimits = pick(o, "positionLimits");
  if (!Array.isArray(positionLimits)) {
    throw new ApiError(
      "Position limits array is invalid or missing from the API response",
      "internal",
    );
  }
  return {
    rateLimits: normalizeArray(
      pick(o, "rateLimits", "RateLimits", "rate_limits"),
      normalizeRateLimit,
    ),
    orderSizeLimits: normalizeArray(
      pick(o, "orderSizeLimits", "OrderSizeLimits", "order_size_limits"),
      normalizeOrderSizeLimit,
    ),
    positionLimits: positionLimits.map(normalizePositionLimit),
    spotFundsPnlBoundsLimits: normalizeArray(
      pick(
        o,
        "spotFundsPnlBoundsLimits",
        "SpotFundsPnlBoundsLimits",
        "spot_funds_pnl_bounds_limits",
      ),
      normalizeSpotFundsPnlBoundsLimit,
    ),
    spotFundsUnrealizedPnlBoundsLimits: normalizeArray(
      pick(o, "spotFundsUnrealizedPnlBoundsLimits"),
      normalizeSpotFundsPnlBoundsLimit,
    ),
    spotFundsTotalPnlBoundsLimits: normalizeArray(
      pick(o, "spotFundsTotalPnlBoundsLimits"),
      normalizeSpotFundsPnlBoundsLimit,
    ),
  };
}

function flattenAccountLimits(v: AccountLimits): Limit[] {
  return [
    ...v.rateLimits.map((limit) => ({
      policy: "rate_limit",
      mode: limit.mode,
      scope: limit.scope,
      account: limit.account,
      accountGroup: "",
      asset: limit.asset,
      values: {
        max_orders: String(limit.maxOrders),
        window: windowMsToDuration(limit.windowMs),
      },
    })),
    ...v.orderSizeLimits.map((limit) => ({
      policy: "order_size_limit",
      mode: limit.mode,
      scope: limit.scope,
      account: limit.account,
      accountGroup: "",
      asset: limit.asset,
      values: {
        max_quantity: limit.maxQuantity,
        max_notional: limit.maxNotional,
      },
    })),
    ...v.positionLimits.map((limit) => ({
      policy: "position_limit",
      mode: limit.mode,
      scope: limit.scope,
      account: limit.account,
      accountGroup: "",
      asset: limit.asset,
      values: positionValues(limit),
    })),
    ...SPOT_FUNDS_PNL_POLICY_IDS.flatMap((policy) =>
      v[SPOT_FUNDS_PNL_POLICIES[policy].listKey].map((limit) => ({
        policy,
        mode: limit.mode,
        scope: limit.scope,
        account: limit.account,
        accountGroup: limit.accountGroup,
        asset: "",
        values: {
          currency: limit.currency,
          lower_bound: limit.lowerBound,
          upper_bound: limit.upperBound,
        },
      })),
    ),
  ];
}

function normalizeLimitCollection(v: unknown): Limit[] {
  if (Array.isArray(v)) {
    return v.map(normalizeLimit);
  }
  return flattenAccountLimits(normalizeAccountLimits(v));
}

function normalizePolicyKind(v: unknown): Policy["kind"] {
  switch (v) {
    case "rate_limit":
    case "order_size_limit":
    case "position_limit":
    case "spot_funds_pnl_bounds_kill_switch":
    case "spot_funds_unrealized_pnl_bounds_kill_switch":
    case "spot_funds_total_pnl_bounds_kill_switch":
    case "spot_funds_limit_mode":
      return v;
    default:
      throw new ApiError(
        `Policy kind ${JSON.stringify(v)} in the API response is unknown`,
        "internal",
      );
  }
}

/** Read the mode of a spot_funds_limit_mode value; a missing or unknown mode
 *  is a malformed response, never a default. */
function requireSpotFundsLimitMode(obj: Json): SpotFundsLimitMode {
  const mode = requireStringField(obj, "Spot Funds limit mode", "mode", "Mode");
  if (!isSpotFundsLimitMode(mode)) {
    throw new ApiError(
      `Spot Funds limit mode "${mode}" in the API response is unknown`,
      "internal",
    );
  }
  return mode;
}

/** A missing or unknown rule mode means a malformed response. */
function requireRuleMode(obj: Json): RuleMode {
  const mode = pick(obj, "mode", "Mode");
  if (!isRuleMode(mode)) {
    throw new ApiError(
      "Limit rule mode field in the API response is missing or unknown",
      "internal",
    );
  }
  return mode;
}

/** The rule-mode axis is null for policies whose key does not include it. */
function requireLimitMode(obj: Json, policy: string): RuleMode | null {
  if (limitPolicyHasMode(policy)) return requireRuleMode(obj);
  if (pick(obj, "mode", "Mode") !== null) {
    throw new ApiError(
      `Limit mode field for ${policy} in the API response must be null`,
      "internal",
    );
  }
  return null;
}

/** Normalize one policyDTO from the unified GET /limits list. */
function normalizePolicy(v: unknown): Policy {
  const o = isObject(v) ? v : {};
  const kind = normalizePolicyKind(pick(o, "kind", "Kind"));
  const values = isObject(pick(o, "values", "Values"))
    ? (pick(o, "values", "Values") as Json)
    : {};
  const policy: Policy = {
    kind,
    mode: requireLimitMode(o, kind),
    scope: asString(pick(o, "scope", "Scope")),
    account: asString(pick(o, "account", "Account")),
    accountGroup: asString(pick(o, "accountGroup", "AccountGroup")),
    asset: asString(pick(o, "asset", "Asset")),
    values: {},
  };
  const rate = pick(values, "rate", "Rate");
  if (isObject(rate)) {
    policy.values.rate = {
      windowMs: asInt(pick(rate, "windowMs", "WindowMs", "window_ms")),
      maxOrders: asInt(pick(rate, "maxOrders", "MaxOrders", "max_orders")),
    };
  }
  const orderSize = pick(values, "orderSize", "OrderSize", "order_size");
  if (isObject(orderSize)) {
    policy.values.orderSize = {
      maxQuantity: asString(
        pick(orderSize, "maxQuantity", "MaxQuantity", "max_quantity"),
      ),
      maxNotional: asString(
        pick(orderSize, "maxNotional", "MaxNotional", "max_notional"),
      ),
    };
  }
  const position = pick(values, "position");
  if (isObject(position)) {
    policy.values.position = requirePositionCeilings(position);
  }
  const spotFundsPnlBounds = pick(
    values,
    "spotFundsPnlBounds",
    "SpotFundsPnlBounds",
    "spot_funds_pnl_bounds",
  );
  if (isObject(spotFundsPnlBounds)) {
    policy.values.spotFundsPnlBounds = {
      currency: requireStringField(
        spotFundsPnlBounds,
        "P&L bounds currency",
        "currency",
        "Currency",
      ),
      lowerBound: asString(
        pick(spotFundsPnlBounds, "lowerBound", "LowerBound", "lower_bound"),
      ),
      upperBound: asString(
        pick(spotFundsPnlBounds, "upperBound", "UpperBound", "upper_bound"),
      ),
    };
  }
  const spotFundsLimitMode = pick(
    values,
    "spotFundsLimitMode",
    "SpotFundsLimitMode",
    "spot_funds_limit_mode",
  );
  if (isObject(spotFundsLimitMode)) {
    policy.values.spotFundsLimitMode = {
      mode: requireSpotFundsLimitMode(spotFundsLimitMode),
    };
  }
  return policy;
}

/** Flatten a typed policy row into the UI's flat policy/value `Limit` model so
 *  the policy table, value chips, and the edit/delete dialogs keep one shape
 *  across the list endpoint and the account-detail endpoint. */
function policyToLimit(policy: Policy): Limit {
  const base = {
    mode: policy.mode,
    policy: policy.kind,
    scope: policy.scope,
    account: policy.account,
    accountGroup: policy.accountGroup,
    asset: policy.asset,
  };
  switch (policy.kind) {
    case "rate_limit": {
      const rate = policy.values.rate;
      return {
        ...base,
        values: {
          max_orders: String(rate?.maxOrders ?? 0),
          window: windowMsToDuration(rate?.windowMs ?? 0),
        },
      };
    }
    case "order_size_limit": {
      const orderSize = policy.values.orderSize;
      return {
        ...base,
        values: {
          max_quantity: orderSize?.maxQuantity ?? "",
          max_notional: orderSize?.maxNotional ?? "",
        },
      };
    }
    case "position_limit": {
      const position = policy.values.position;
      if (position === undefined) {
        throw new ApiError(
          "Position limit is missing from the API response",
          "internal",
        );
      }
      return { ...base, values: positionValues(position) };
    }
    case "spot_funds_pnl_bounds_kill_switch":
    case "spot_funds_unrealized_pnl_bounds_kill_switch":
    case "spot_funds_total_pnl_bounds_kill_switch": {
      const pnlBounds = policy.values.spotFundsPnlBounds;
      if (pnlBounds === undefined) {
        throw new ApiError(
          "P&L bounds are missing from the API response",
          "internal",
        );
      }
      return {
        ...base,
        asset: "",
        values: {
          currency: pnlBounds.currency,
          lower_bound: pnlBounds.lowerBound,
          upper_bound: pnlBounds.upperBound,
        },
      };
    }
    case "spot_funds_limit_mode": {
      const modeValues = policy.values.spotFundsLimitMode;
      if (modeValues === undefined) {
        throw new ApiError(
          "Spot Funds limit mode is missing from the API response",
          "internal",
        );
      }
      return { ...base, values: { mode: modeValues.mode } };
    }
  }
}

function limitWindowMs(limit: Limit): number {
  const seconds = parseGoDurationSeconds(limit.values.window ?? "");
  const ms = seconds === null ? NaN : seconds * 1_000;
  if (!Number.isFinite(ms) || ms <= 0 || !Number.isInteger(ms)) {
    throw new ApiError(
      "rate limit window must resolve to whole milliseconds",
      "validation",
      400,
    );
  }
  return ms;
}

function limitMaxOrders(limit: Limit): number {
  const raw = limit.values.max_orders ?? "";
  const value = Number(raw);
  if (!Number.isFinite(value) || value <= 0 || !Number.isInteger(value)) {
    throw new ApiError(
      "rate limit max_orders must be an integer greater than 0",
      "validation",
      400,
    );
  }
  return value;
}

function limitSpotFundsMode(limit: Limit): SpotFundsLimitMode {
  const mode = limit.values.mode;
  if (!isSpotFundsLimitMode(mode)) {
    throw new ApiError(
      `Spot Funds limit mode must be one of: ${SPOT_FUNDS_LIMIT_MODES.join(", ")}`,
      "validation",
      400,
    );
  }
  return mode;
}

/** The path segment under /limits that serves a policy, shared by the request
 *  path and the route id so the two cannot diverge; undefined for a policy no
 *  route serves. */
function limitPathSegment(policy: string): string | undefined {
  if (isSpotFundsPnlPolicy(policy)) {
    return SPOT_FUNDS_PNL_POLICIES[policy].path;
  }
  switch (policy) {
    case "spot_funds_limit_mode":
      return "spot-funds-limit-mode";
    case "rate_limit":
      return "rate";
    case "order_size_limit":
      return "order-size";
    case "position_limit":
      return "position";
    default:
      return undefined;
  }
}

/** The route id of the limit write a policy is saved through: the id of
 *  POST (add) or PUT (put) /limits/{segment}. Undefined where no route exists:
 *  the Spot Funds limit mode has no add route (addLimit rejects it) and a
 *  policy this client does not know has none either. */
export function limitRouteId(
  policy: string,
  method: "post" | "put",
): string | undefined {
  const segment = limitPathSegment(policy);
  if (
    segment === undefined ||
    (policy === "spot_funds_limit_mode" && method === "post")
  ) {
    return undefined;
  }
  return `limits.${segment}.${method}`;
}

function limitEndpointBody(
  client: ApiClient,
  limit: Limit,
  missingAccount: MissingAccountPolicy,
  missingAsset: MissingAssetPolicy,
): { path: string; body: unknown } {
  if (limitPolicyHasMode(limit.policy) && !isRuleMode(limit.mode)) {
    throw new ApiError(
      "Limit rule mode is missing or unknown",
      "validation",
      400,
    );
  }
  const params = [];
  // Only an account-carrying scope names an account the backend could need to
  // create or reject; a broker/asset/group scope must not send the parameter
  // at all, since the backend ignores it there.
  if (limit.account.trim() !== "")
    params.push(missingAccountQuery(missingAccount));
  if (limit.asset && !isSpotFundsPnlPolicy(limit.policy))
    params.push(`missingAsset=${missingAsset}`);
  const query = params.length ? `?${params.join("&")}` : "";
  const segment = limitPathSegment(limit.policy);
  if (segment === undefined) {
    throw new ApiError(`unknown policy ${limit.policy}`, "validation", 400);
  }
  if (isSpotFundsPnlPolicy(limit.policy)) {
    return {
      path: `${client.baseUrl}/limits/${segment}${query}`,
      body: {
        scope: limit.scope,
        account: limit.account,
        accountGroup: limit.accountGroup,
        mode: limit.mode,
        currency: limit.values.currency,
        lowerBound: limit.values.lower_bound ?? "",
        upperBound: limit.values.upper_bound ?? "",
      },
    };
  }
  switch (limit.policy) {
    case "spot_funds_limit_mode":
      // A global Officer policy: no account axis, so never a missingAccount
      // query, whatever the caller passed.
      return {
        path: `${client.baseUrl}/limits/${segment}`,
        body: { scope: limit.scope, mode: limitSpotFundsMode(limit) },
      };
    case "rate_limit":
      return {
        path: `${client.baseUrl}/limits/${segment}${query}`,
        body: {
          scope: limit.scope,
          account: limit.account,
          asset: limit.asset,
          windowMs: limitWindowMs(limit),
          maxOrders: limitMaxOrders(limit),
          mode: limit.mode,
        },
      };
    case "order_size_limit":
      return {
        path: `${client.baseUrl}/limits/${segment}${query}`,
        body: {
          scope: limit.scope,
          account: limit.account,
          asset: limit.asset,
          maxQuantity: limit.values.max_quantity ?? "",
          maxNotional: limit.values.max_notional ?? "",
          mode: limit.mode,
        },
      };
    case "position_limit":
      return {
        path: `${client.baseUrl}/limits/${segment}${query}`,
        body: {
          scope: limit.scope,
          account: limit.account,
          asset: limit.asset,
          maxPosition: limit.values.max_position ?? "",
          maxShort: limit.values.max_short ?? "",
          mode: limit.mode,
        },
      };
    default:
      throw new ApiError(`unknown policy ${limit.policy}`, "validation", 400);
  }
}

function singleFlattenedLimit(policy: string, limits: AccountLimits): Limit {
  const flattened = flattenAccountLimits(limits);
  const first = flattened[0];
  if (first === undefined) {
    throw new ApiError(`empty ${policy} limit response`, "internal", 500);
  }
  return first;
}

function emptyAccountLimits(): AccountLimits {
  return {
    rateLimits: [],
    orderSizeLimits: [],
    positionLimits: [],
    spotFundsPnlBoundsLimits: [],
    spotFundsUnrealizedPnlBoundsLimits: [],
    spotFundsTotalPnlBoundsLimits: [],
  };
}

function normalizePutLimitResponse(policy: string, v: unknown): Limit {
  const o = isObject(v) ? v : {};
  if (isSpotFundsPnlPolicy(policy)) {
    const wire = SPOT_FUNDS_PNL_POLICIES[policy];
    const putKey =
      policy === "spot_funds_pnl_bounds_kill_switch"
        ? pick(o, wire.putKey, "SpotFundsPnlBoundsLimit")
        : pick(o, wire.putKey);
    return singleFlattenedLimit(policy, {
      ...emptyAccountLimits(),
      [wire.listKey]: [normalizeSpotFundsPnlBoundsLimit(putKey)],
    });
  }
  switch (policy) {
    case "rate_limit":
      return singleFlattenedLimit(policy, {
        ...emptyAccountLimits(),
        rateLimits: [normalizeRateLimit(pick(o, "rateLimit", "RateLimit"))],
      });
    case "order_size_limit":
      return singleFlattenedLimit(policy, {
        ...emptyAccountLimits(),
        orderSizeLimits: [
          normalizeOrderSizeLimit(pick(o, "orderSizeLimit", "OrderSizeLimit")),
        ],
      });
    case "position_limit":
      return singleFlattenedLimit(policy, {
        ...emptyAccountLimits(),
        positionLimits: [normalizePositionLimit(pick(o, "positionLimit"))],
      });
    case "spot_funds_limit_mode": {
      const body = pick(o, "spotFundsLimitMode", "SpotFundsLimitMode");
      if (!isObject(body)) {
        throw new ApiError(
          "Spot Funds limit mode is missing from the API response",
          "internal",
        );
      }
      return policyToLimit({
        kind: policy,
        mode: null,
        scope: requireStringField(
          body,
          "Spot Funds limit mode scope",
          "scope",
          "Scope",
        ),
        account: "",
        accountGroup: "",
        asset: "",
        values: {
          spotFundsLimitMode: { mode: requireSpotFundsLimitMode(body) },
        },
      });
    }
    default:
      return normalizeLimit(pick(o, "limit", "Limit"));
  }
}

function normalizeAudit(v: unknown): AuditEntry {
  const o = isObject(v) ? v : {};
  return {
    id: asString(pick(o, "id", "Id", "ID")),
    at: asString(pick(o, "at", "At")),
    actor: asString(pick(o, "actor", "Actor")),
    actorTitle: asString(pick(o, "actorTitle", "ActorTitle", "actor_title")),
    action: asString(pick(o, "action", "Action")),
    account: asString(pick(o, "account", "Account")),
    accountTitle: asString(
      pick(o, "accountTitle", "AccountTitle", "account_title"),
    ),
    group: asString(pick(o, "group", "Group")),
    detail: normalizeAuditDetail(o, "detail"),
    source: asSource(pick(o, "source", "Source")),
  };
}

/** Fold the wire `<prefix>`, `<prefix>Code`, `<prefix>Params` and
 *  `<prefix>Fields` of an audit row or an activity entry into one detail. */
function normalizeAuditDetail(o: Json, prefix: string): AuditDetail {
  return {
    text: asString(pick(o, prefix)),
    code: asString(pick(o, `${prefix}Code`)),
    params: normalizeValues(pick(o, `${prefix}Params`)),
    fields: normalizeArray(pick(o, `${prefix}Fields`), (v) => {
      const f = isObject(v) ? v : {};
      return {
        name: asString(pick(f, "name")),
        value: asString(pick(f, "value")),
      };
    }),
  };
}

function normalizeOverview(v: unknown): Overview {
  const o = isObject(v) ? v : {};
  const counts = isObject(pick(o, "counts", "Counts"))
    ? (pick(o, "counts", "Counts") as Json)
    : {};
  const rawActivity = pick(o, "activity", "Activity");
  const activity = Array.isArray(rawActivity)
    ? rawActivity.map((a: unknown) => {
        const ao = isObject(a) ? a : {};
        return {
          source: asSource(pick(ao, "source", "Source")),
          at: asString(pick(ao, "at", "At")),
          kind: asString(pick(ao, "kind", "Kind")),
          ref: asString(pick(ao, "ref", "Ref")),
          summary: normalizeAuditDetail(ao, "summary"),
        };
      })
    : [];
  const accountsTotal = asInt(pick(counts, "accounts", "Accounts"));
  const groupsTotal = asInt(pick(counts, "groups", "Groups"));
  const accountsActiveRaw = pick(counts, "accountsActive", "AccountsActive");
  const groupsActiveRaw = pick(counts, "groupsActive", "GroupsActive");
  return {
    counts: {
      accounts: accountsTotal,
      accountsActive:
        typeof accountsActiveRaw === "number"
          ? asInt(accountsActiveRaw)
          : accountsTotal,
      groups: groupsTotal,
      groupsActive:
        typeof groupsActiveRaw === "number"
          ? asInt(groupsActiveRaw)
          : groupsTotal,
      limits: asInt(pick(counts, "limits", "Limits")),
      ordersActive: asInt(
        pick(counts, "ordersActive", "OrdersActive", "orders_active"),
      ),
      ordersToday: asInt(
        pick(counts, "ordersToday", "OrdersToday", "orders_today"),
      ),
      ordersTotal: asInt(
        pick(counts, "ordersTotal", "OrdersTotal", "orders_total"),
      ),
    },
    activity,
  };
}

function normalizeTradingMode(v: unknown): TradingMode {
  if (v === "paper" || v === "live") {
    return v;
  }
  throw new ApiError("Invalid trading mode in the API response", "internal");
}

function normalizeTradingConnectionState(v: unknown): TradingConnectionState {
  if (
    v === "connecting" ||
    v === "running" ||
    v === "degraded" ||
    v === "unavailable" ||
    v === "stopped"
  ) {
    return v;
  }
  throw new ApiError(
    "Invalid trading connection state in the API response",
    "internal",
  );
}

function normalizeCapability(v: unknown, name: string): boolean {
  if (typeof v === "boolean") return v;
  throw new ApiError(
    `Invalid or missing ${name} capability in the API response`,
    "internal",
  );
}

function normalizeTradingProvider(v: unknown): TradingProvider {
  const o = isObject(v) ? v : {};
  if (typeof o.unlinkedFees !== "boolean") {
    throw new ApiError(
      "Invalid or missing trading provider unlinkedFees in the API response",
      "internal",
    );
  }
  if (typeof o.liveOnly !== "boolean") {
    throw new ApiError(
      "Invalid or missing trading provider liveOnly in the API response",
      "internal",
    );
  }
  return {
    volumeOrders: normalizeCapability(o.volumeOrders, "volumeOrders"),
    executionPolicy: normalizeCapability(o.executionPolicy, "executionPolicy"),
    type: asString(o.type),
    title: asString(o.title),
    venueAccounts: requireBooleanField(o, "venueAccounts"),
    verifiesSymbols: requireBooleanField(o, "verifiesSymbols"),
    searchesSymbols: requireBooleanField(o, "searchesSymbols"),
    unlinkedFees: o.unlinkedFees,
    liveOnly: o.liveOnly,
  };
}

function normalizeTradingInstrument(v: unknown): TradingInstrument {
  const o = isObject(v) ? v : {};
  return {
    externalSymbol: asString(o.externalSymbol),
    baseAsset: asString(o.baseAsset),
    quoteAsset: asString(o.quoteAsset),
    enabled: requireBooleanField(o, "enabled"),
  };
}

function normalizeTradingAccessGrant(v: unknown): TradingAccessGrant {
  const o = isObject(v) ? v : {};
  // Every field is required: a missing one would silently change the grantee
  // or its membership.
  return {
    account: requireStringField(o, "Trading access account", "account"),
    accountGroup: requireStringField(
      o,
      "Trading access accountGroup",
      "accountGroup",
    ),
    venueAccount: requireStringField(
      o,
      "Trading access venueAccount",
      "venueAccount",
    ),
    group: requireStringField(o, "Trading access group", "group"),
  };
}

function normalizeTradingConnection(v: unknown): TradingConnection {
  const o = isObject(v) ? v : {};
  if (!Array.isArray(o.instruments)) {
    throw new ApiError(
      "Invalid or missing trading connection instruments in the API response",
      "internal",
    );
  }
  if (!Array.isArray(o.access)) {
    throw new ApiError(
      "Invalid or missing trading connection access in the API response",
      "internal",
    );
  }
  if (!Array.isArray(o.diagnostics)) {
    throw new ApiError(
      "Invalid or missing trading connection diagnostics in the API response",
      "internal",
    );
  }
  const secrets: Record<string, boolean> = {};
  if (isObject(o.secrets)) {
    for (const [key, value] of Object.entries(o.secrets)) {
      secrets[key] = value === true;
    }
  }
  const connection: TradingConnection = {
    id: asString(o.id),
    provider: asString(o.provider),
    label: asString(o.label),
    mode: normalizeTradingMode(o.mode),
    enabled: requireBooleanField(o, "enabled"),
    venueIdentity: asString(o.venueIdentity),
    state: normalizeTradingConnectionState(o.state),
    diagnostics: o.diagnostics.map(normalizeDiagnostic),
    secrets,
    instruments: o.instruments.map(normalizeTradingInstrument),
    access: o.access.map(normalizeTradingAccessGrant),
    feeAccount: requireStringField(
      o,
      "Trading connection feeAccount",
      "feeAccount",
    ),
  };
  if (o.executionPolicy !== undefined) {
    connection.executionPolicy = normalizeCapability(
      o.executionPolicy,
      "executionPolicy",
    );
  }
  if (o.error !== undefined) {
    connection.error = asString(o.error);
  }
  const settings = pick(o, "settings", "Settings");
  if (isObject(settings)) {
    connection.settings = settings;
  }
  return connection;
}

function normalizeTradingSnapshot(v: unknown): TradingSnapshot {
  if (!isObject(v) || !isObject(v.trading)) {
    throw new ApiError(
      "Trading snapshot is missing from the API response",
      "internal",
    );
  }
  const o = v.trading;
  if (!Array.isArray(o.providers)) {
    throw new ApiError(
      "Invalid or missing trading providers in the API response",
      "internal",
    );
  }
  if (!Array.isArray(o.connections)) {
    throw new ApiError(
      "Invalid or missing trading connections in the API response",
      "internal",
    );
  }
  return {
    providers: o.providers.map(normalizeTradingProvider),
    connections: o.connections.map(normalizeTradingConnection),
  };
}

function normalizeTestExecutionRule(v: unknown): TestExecutionRule {
  const invalid = () =>
    new ApiError("Invalid execution rule in the API response", "internal");
  if (!isObject(v) || !isObject(v.mask)) throw invalid();
  if (
    v.mode !== "execute" &&
    v.mode !== "split" &&
    v.mode !== "reject_even" &&
    v.mode !== "rest"
  ) {
    throw invalid();
  }
  const rule: TestExecutionRule = {
    mask: {
      baseAsset: requireStringField(
        v.mask,
        "Execution rule baseAsset",
        "baseAsset",
      ),
      quoteAsset: requireStringField(
        v.mask,
        "Execution rule quoteAsset",
        "quoteAsset",
      ),
    },
    mode: v.mode,
  };
  if (v.mode === "rest") {
    if (!isObject(v.wait)) throw invalid();
    if (v.wait.kind === "infinite") {
      if (
        v.priceVariant !== undefined ||
        v.commissionPercent !== undefined ||
        v.wait.seconds !== undefined
      ) {
        throw invalid();
      }
      rule.wait = { kind: "infinite" };
    } else if (
      v.wait.kind === "finite" &&
      typeof v.wait.seconds === "number" &&
      Number.isSafeInteger(v.wait.seconds)
    ) {
      rule.wait = { kind: "finite", seconds: v.wait.seconds };
    } else {
      throw invalid();
    }
  } else if (v.wait !== undefined) {
    throw invalid();
  }
  if (v.mode !== "rest" || rule.wait?.kind !== "infinite") {
    if (
      v.priceVariant !== "normal" &&
      v.priceVariant !== "best" &&
      v.priceVariant !== "worst"
    ) {
      throw invalid();
    }
    rule.priceVariant = v.priceVariant;
  }
  if (v.commissionPercent !== undefined) {
    if (typeof v.commissionPercent !== "string" || v.commissionPercent === "") {
      throw invalid();
    }
    rule.commissionPercent = v.commissionPercent;
  }
  if (v.mode === "split") {
    if (v.fills !== 2 && v.fills !== 3) throw invalid();
    rule.fills = v.fills;
  } else if (v.fills !== undefined) {
    throw invalid();
  }
  return rule;
}

function normalizeTestExecutionPolicyState(
  v: unknown,
): TestExecutionPolicyState {
  if (!isObject(v) || !Array.isArray(v.rules)) {
    throw new ApiError(
      "Invalid execution policy in the API response",
      "internal",
    );
  }
  return {
    connection: requireStringField(
      v,
      "Execution policy connection",
      "connection",
    ),
    revision: requireStringField(v, "Execution policy revision", "revision"),
    rules: v.rules.map(normalizeTestExecutionRule),
  };
}

function normalizeTradingConnectionCheck(v: unknown): TradingConnectionCheck {
  const o = isObject(v) ? v : {};
  return {
    venueIdentity: asString(o.venueIdentity),
    venueStatus: asString(o.venueStatus),
  };
}

function normalizeTradingSymbolVerification(
  v: unknown,
): TradingSymbolVerification {
  const o = isObject(v) ? v : {};
  const result: TradingSymbolVerification = {
    supported: requireBooleanField(o, "supported"),
    exists: requireBooleanField(o, "exists"),
    tradable: requireBooleanField(o, "tradable"),
  };
  if (o.details !== undefined) {
    result.details = asString(o.details);
  }
  return result;
}

function normalizeTradingSymbolMatch(v: unknown): TradingSymbolMatch {
  const o = isObject(v) ? v : {};
  const match: TradingSymbolMatch = {
    symbol: asString(o.symbol),
    tradable: requireBooleanField(o, "tradable"),
  };
  if (o.name !== undefined) {
    match.name = asString(o.name);
  }
  if (o.class !== undefined) {
    match.class = asString(o.class);
  }
  if (o.exchange !== undefined) {
    match.exchange = asString(o.exchange);
  }
  if (o.baseAsset !== undefined) {
    match.baseAsset = asString(o.baseAsset);
  }
  if (o.quoteAsset !== undefined) {
    match.quoteAsset = asString(o.quoteAsset);
  }
  return match;
}

function normalizeTradingSymbolSearch(v: unknown): TradingSymbolSearch {
  const o = isObject(v) ? v : {};
  return {
    supported: requireBooleanField(o, "supported"),
    matches: normalizeArray(o.matches, normalizeTradingSymbolMatch),
  };
}

function normalizeTradingDestination(v: unknown): TradingDestination {
  const o = isObject(v) ? v : {};
  const destination: TradingDestination = {
    volumeOrders: normalizeCapability(o.volumeOrders, "volumeOrders"),
    connection: asString(o.connection),
    label: asString(o.label),
    provider: asString(o.provider),
    mode: normalizeTradingMode(o.mode),
    enabled: requireBooleanField(o, "enabled"),
    venueAccount: asString(o.venueAccount),
    state: normalizeTradingConnectionState(o.state),
  };
  if (o.error !== undefined) {
    destination.error = asString(o.error);
  }
  return destination;
}

function normalizeVenueOrder(v: unknown): VenueOrder {
  const o = isObject(v) ? v : {};
  if (!isObject(o.route)) {
    throw new ApiError(
      "Venue order route is missing from the API response",
      "internal",
    );
  }
  const route: Record<string, string> = {};
  for (const [key, value] of Object.entries(o.route)) {
    if (typeof value !== "string") {
      throw new ApiError(
        "Invalid venue order route field in the API response",
        "internal",
      );
    }
    route[key] = value;
  }
  if (typeof o.sendAttempted !== "boolean") {
    throw new ApiError(
      "Invalid or missing venue order sendAttempted in the API response",
      "internal",
    );
  }
  const order: VenueOrder = {
    connection: asString(o.connection),
    venueAccount: asString(o.venueAccount),
    route,
    clientOrderId: asString(o.clientOrderId),
    sendAttempted: o.sendAttempted,
    createdAt: asString(o.createdAt),
  };
  if (o.venueOrderId !== undefined) {
    order.venueOrderId = asString(o.venueOrderId);
  }
  return order;
}

function normalizeVenueSendOutcome(v: unknown): VenueSendOutcome {
  const o = isObject(v) ? v : {};
  const status = o.status;
  if (
    status !== "acknowledged" &&
    status !== "refused" &&
    status !== "unknown"
  ) {
    throw new ApiError(
      "Invalid venue send status in the API response",
      "internal",
    );
  }
  const outcome: VenueSendOutcome = { status };
  if (o.error !== undefined) {
    outcome.error = asString(o.error);
  }
  if (o.venueOrder !== undefined) {
    outcome.venueOrder = normalizeVenueOrder(o.venueOrder);
  }
  return outcome;
}

function normalizeMarketDataProvider(v: unknown): MarketDataProvider {
  const o = isObject(v) ? v : {};
  return {
    type: asString(pick(o, "type", "Type")),
    title: asString(pick(o, "title", "Title")),
  };
}

function normalizeMarketDataQuote(v: unknown): MarketDataQuote | undefined {
  if (!isObject(v)) {
    return undefined;
  }
  return {
    asOf: asString(pick(v, "asOf", "AsOf", "as_of")),
    receivedAt: asString(pick(v, "receivedAt", "ReceivedAt", "received_at")),
    mark: asString(pick(v, "mark", "Mark")),
    bid: asString(pick(v, "bid", "Bid")),
    ask: asString(pick(v, "ask", "Ask")),
  };
}

function normalizeMarketDataInstrument(v: unknown): MarketDataInstrument {
  const o = isObject(v) ? v : {};
  const quote = normalizeMarketDataQuote(pick(o, "quote", "Quote"));
  const instrument: MarketDataInstrument = {
    instanceId: asString(pick(o, "instanceId", "InstanceID", "instance_id")),
    externalSymbol: asString(
      pick(o, "externalSymbol", "ExternalSymbol", "external_symbol"),
    ),
    baseAsset: asString(pick(o, "baseAsset", "BaseAsset", "base_asset")),
    quoteAsset: asString(pick(o, "quoteAsset", "QuoteAsset", "quote_asset")),
    manualPrice: asString(
      pick(o, "manualPrice", "ManualPrice", "manual_price"),
    ),
    enabled: requireBooleanField(o, "enabled"),
    syntheticInverse: requireBooleanField(o, "syntheticInverse"),
    stale: requireBooleanField(o, "stale"),
  };
  // Omitted (omitempty) on the wire when unknown; keep it undefined then so the
  // UI can tell "no interval yet" from a real zero.
  const intervalMs = asInt(
    pick(o, "updateIntervalMs", "UpdateIntervalMs", "update_interval_ms"),
  );
  if (intervalMs > 0) {
    instrument.updateIntervalMs = intervalMs;
  }
  if (quote) {
    instrument.quote = quote;
  }
  const inverseQuote = normalizeMarketDataQuote(
    pick(o, "inverseQuote", "InverseQuote", "inverse_quote"),
  );
  if (inverseQuote) {
    instrument.inverseQuote = inverseQuote;
  }
  return instrument;
}

function diagnosticText(obj: Json, key: string): string {
  const value = requireStringField(obj, "Diagnostic " + key, key);
  if (!value.trim()) {
    throw new ApiError("Empty diagnostic " + key, "internal");
  }
  return value;
}

function normalizeDiagnosticAction(v: unknown): DiagnosticAction {
  if (!isObject(v)) {
    throw new ApiError("Invalid diagnostic action", "internal");
  }
  const action: DiagnosticAction = { type: diagnosticText(v, "type") };
  if ("target" in v) action.target = diagnosticText(v, "target");
  return action;
}

function normalizeDiagnostic(v: unknown): Diagnostic {
  if (!isObject(v) || ("actions" in v && !Array.isArray(v.actions))) {
    throw new ApiError("Invalid diagnostic in the API response", "internal");
  }
  const level = diagnosticText(v, "level");
  if (level !== "info" && level !== "warn" && level !== "error") {
    throw new ApiError(
      "Invalid diagnostic level in the API response",
      "internal",
    );
  }
  const diag: Diagnostic = {
    level,
    code: diagnosticText(v, "code"),
    kind: diagnosticText(v, "kind"),
    title: diagnosticText(v, "title"),
    detail: diagnosticText(v, "detail"),
    actions: normalizeArray(v.actions, normalizeDiagnosticAction),
    at: diagnosticText(v, "at"),
  };
  if ("remediation" in v) diag.remediation = diagnosticText(v, "remediation");
  if ("instrument" in v) diag.instrument = diagnosticText(v, "instrument");
  return diag;
}

function normalizeMarketDataReferences(
  v: unknown,
): MarketDataReferences | undefined {
  if (!isObject(v)) {
    return undefined;
  }
  const docsUrl = pick(v, "docsUrl", "DocsUrl", "docs_url");
  const symbolsUrl = pick(v, "symbolsUrl", "SymbolsUrl", "symbols_url");
  if (docsUrl === undefined && symbolsUrl === undefined) {
    return undefined;
  }
  const refs: MarketDataReferences = {};
  if (typeof docsUrl === "string" && docsUrl.length > 0) {
    refs.docsUrl = docsUrl;
  }
  if (typeof symbolsUrl === "string" && symbolsUrl.length > 0) {
    refs.symbolsUrl = symbolsUrl;
  }
  return refs;
}

function normalizeMarketDataInstance(v: unknown): MarketDataInstance {
  const o = isObject(v) ? v : {};
  const instance: MarketDataInstance = {
    id: asString(pick(o, "id", "ID")),
    provider: asString(pick(o, "provider", "Provider", "type", "Type")),
    label: asString(pick(o, "label", "Label")),
    enabled: requireBooleanField(o, "enabled"),
    state: asString(pick(o, "state", "State")),
    verifiesSymbols: requireBooleanField(o, "verifiesSymbols"),
    searchesSymbols: requireBooleanField(o, "searchesSymbols"),
    instruments: normalizeArray(
      pick(o, "instruments", "Instruments"),
      normalizeMarketDataInstrument,
    ),
    diagnostics: normalizeArray(
      pick(o, "diagnostics", "Diagnostics"),
      normalizeDiagnostic,
    ),
  };
  const settings = pick(o, "settings", "Settings");
  if (isObject(settings)) {
    instance.settings = settings;
  }
  const secrets = pick(o, "secrets", "Secrets");
  if (isObject(secrets)) {
    const normalized: Record<string, boolean> = {};
    for (const [key, value] of Object.entries(secrets)) {
      normalized[key] = value === true;
    }
    instance.secrets = normalized;
  }
  const err = pick(o, "error", "Error");
  if (err !== undefined) {
    instance.error = asString(err);
  }
  const refs = normalizeMarketDataReferences(
    pick(o, "references", "References"),
  );
  if (refs !== undefined) {
    instance.references = refs;
  }
  return instance;
}

function normalizeMarketDataStatus(v: unknown): MarketDataStatus {
  const o = isObject(v) ? v : {};
  return {
    providers: normalizeArray(
      pick(o, "providers", "Providers"),
      normalizeMarketDataProvider,
    ),
    instances: normalizeArray(
      pick(o, "instances", "Instances"),
      normalizeMarketDataInstance,
    ),
    freshnessSeconds: asInt(
      pick(o, "freshnessSeconds", "FreshnessSeconds", "freshness_seconds"),
    ),
    restartRequired: requireBooleanField(o, "restartRequired"),
  };
}

function normalizeMarketDataSymbolVerification(
  v: unknown,
): MarketDataSymbolVerification {
  const o = isObject(v) ? v : {};
  const result: MarketDataSymbolVerification = {
    supported: requireBooleanField(o, "supported"),
    exists: requireBooleanField(o, "exists"),
  };
  const suggestion = pick(o, "suggestion", "Suggestion");
  if (typeof suggestion === "string" && suggestion.length > 0) {
    result.suggestion = suggestion;
  }
  const details = pick(o, "details", "Details");
  if (typeof details === "string" && details.length > 0) {
    result.details = details;
  }
  return result;
}

function normalizeMarketDataSymbolMatch(v: unknown): MarketDataSymbolMatch {
  const o = isObject(v) ? v : {};
  const match: MarketDataSymbolMatch = {
    symbol: asString(pick(o, "symbol", "Symbol")),
    secType: asString(pick(o, "secType", "SecType", "sec_type")),
  };
  const name = pick(o, "name", "Name");
  if (typeof name === "string" && name.length > 0) {
    match.name = name;
  }
  const baseAsset = pick(o, "baseAsset", "BaseAsset");
  if (typeof baseAsset === "string" && baseAsset.length > 0) {
    match.baseAsset = baseAsset;
  }
  const quoteAsset = pick(o, "quoteAsset", "QuoteAsset");
  if (typeof quoteAsset === "string" && quoteAsset.length > 0) {
    match.quoteAsset = quoteAsset;
  }
  const exchange = pick(o, "exchange", "Exchange");
  if (typeof exchange === "string" && exchange.length > 0) {
    match.exchange = exchange;
  }
  const primaryExchange = pick(
    o,
    "primaryExchange",
    "PrimaryExchange",
    "primary_exchange",
  );
  if (typeof primaryExchange === "string" && primaryExchange.length > 0) {
    match.primaryExchange = primaryExchange;
  }
  const currency = pick(o, "currency", "Currency");
  if (typeof currency === "string" && currency.length > 0) {
    match.currency = currency;
  }
  const conId = pick(o, "conId", "ConId", "ConID", "con_id");
  if (typeof conId === "string" && conId.trim() !== "") {
    match.conId = conId.trim();
  } else if (typeof conId === "number" && Number.isFinite(conId)) {
    match.conId = String(conId);
  }
  const expiry = pick(
    o,
    "lastTradeDateOrContractMonth",
    "LastTradeDateOrContractMonth",
    "last_trade_date_or_contract_month",
  );
  if (typeof expiry === "string" && expiry.length > 0) {
    match.lastTradeDateOrContractMonth = expiry;
  }
  const strike = pick(o, "strike", "Strike");
  if (typeof strike === "string" && strike.trim() !== "") {
    match.strike = strike.trim();
  }
  // A numeric strike is intentionally ignored: financial decimals must never
  // be represented as JS numbers (lossless string is the only safe wire
  // format). The backend always sends strike as a decimal string, so a number
  // here would be an unexpected wire-format bug - omit rather than coerce.
  const right = pick(o, "right", "Right");
  if (typeof right === "string" && right.length > 0) {
    match.right = right;
  }
  const multiplier = pick(o, "multiplier", "Multiplier");
  if (typeof multiplier === "string" && multiplier.length > 0) {
    match.multiplier = multiplier;
  }
  const localSymbol = pick(o, "localSymbol", "LocalSymbol", "local_symbol");
  if (typeof localSymbol === "string" && localSymbol.length > 0) {
    match.localSymbol = localSymbol;
  }
  const tradingClass = pick(o, "tradingClass", "TradingClass", "trading_class");
  if (typeof tradingClass === "string" && tradingClass.length > 0) {
    match.tradingClass = tradingClass;
  }
  return match;
}

function normalizeMarketDataSymbolSearch(v: unknown): MarketDataSymbolSearch {
  const o = isObject(v) ? v : {};
  return {
    supported: requireBooleanField(o, "supported"),
    matches: normalizeArray(
      pick(o, "matches", "Matches"),
      normalizeMarketDataSymbolMatch,
    ),
  };
}

function normalizeServiceInfo(v: unknown): ServiceInfo {
  const o = isObject(v) ? v : {};
  const db = isObject(pick(o, "database", "Database"))
    ? (pick(o, "database", "Database") as Json)
    : {};
  const info: ServiceInfo = {
    name: asString(pick(o, "name", "Name")),
    engineVersion: asString(
      pick(o, "engineVersion", "EngineVersion", "engine_version"),
    ),
    engineBuildProfile: asString(
      pick(
        o,
        "engineBuildProfile",
        "EngineBuildProfile",
        "engine_build_profile",
      ),
    ),
    release: requireBooleanField(o, "release"),
    database: {
      path: asString(pick(db, "path", "Path")),
      reachable: requireBooleanField(db, "reachable"),
    },
  };
  // Tolerate the optional SDK-provided precise dirty-sources flag when present.
  const rawClean = pick(o, "buildClean", "BuildClean", "build_clean");
  if (typeof rawClean === "boolean") {
    info.buildClean = rawClean;
  }
  return info;
}

/** Decode the framework's credential storage flags. */
export function normalizeCredentialStorage(
  v: unknown,
): FrameworkCredentialStorage {
  if (!isObject(v)) {
    throw new ApiError(
      "Credential storage is missing from the API response",
      "internal",
    );
  }
  const invalid = (field: keyof FrameworkCredentialStorage) =>
    new ApiError(
      `Invalid or missing credential storage ${field} in the API response`,
      "internal",
    );
  const flag = (
    field:
      | "credentialsSealed"
      | "plaintextTradingKeys"
      | "plaintextMarketDataKeys",
  ): boolean => {
    const value = v[field];
    if (typeof value !== "boolean") {
      throw invalid(field);
    }
    return value;
  };
  return {
    credentialsSealed: flag("credentialsSealed"),
    plaintextTradingKeys: flag("plaintextTradingKeys"),
    plaintextMarketDataKeys: flag("plaintextMarketDataKeys"),
  };
}

function normalizeServiceLogs(v: unknown): ServiceLogs {
  const o = isObject(v) ? v : {};
  const rawLines = pick(o, "lines", "Lines");
  const lines = Array.isArray(rawLines) ? rawLines.map((x) => asString(x)) : [];
  const rawCount = pick(o, "count", "Count");
  // Trust the server count when present; otherwise fall back to the line total.
  const count = typeof rawCount === "number" ? asInt(rawCount) : lines.length;
  return { lines, count };
}

function normalizeBackupSummary(v: unknown): BackupRestoreSummary {
  if (!isObject(v)) {
    throw new ApiError(
      "The service encountered an internal error.",
      "internal",
    );
  }
  const o = v;
  const applied = pick(o, "applied", "Applied");
  const skipped = pick(o, "skipped", "Skipped");
  const restartRequired = pick(
    o,
    "restartRequired",
    "RestartRequired",
    "restart_required",
  );
  const marketDataCredentialsUnavailable = pick(
    o,
    "marketDataCredentialsUnavailable",
    "MarketDataCredentialsUnavailable",
    "market_data_credentials_unavailable",
  );
  const tradingCredentialsUnavailable = pick(
    o,
    "tradingCredentialsUnavailable",
    "TradingCredentialsUnavailable",
    "trading_credentials_unavailable",
  );
  const tradingDisabledNonRelease = pick(
    o,
    "tradingDisabledNonRelease",
    "TradingDisabledNonRelease",
    "trading_disabled_non_release",
  );
  if (
    !isObject(applied) ||
    !isObject(skipped) ||
    typeof restartRequired !== "boolean" ||
    (marketDataCredentialsUnavailable !== undefined &&
      (!Array.isArray(marketDataCredentialsUnavailable) ||
        !marketDataCredentialsUnavailable.every(
          (instance) => typeof instance === "string",
        ))) ||
    (tradingCredentialsUnavailable !== undefined &&
      (!Array.isArray(tradingCredentialsUnavailable) ||
        !tradingCredentialsUnavailable.every(
          (connection) => typeof connection === "string",
        ))) ||
    (tradingDisabledNonRelease !== undefined &&
      (!Array.isArray(tradingDisabledNonRelease) ||
        !tradingDisabledNonRelease.every(
          (connection) => typeof connection === "string",
        )))
  ) {
    throw new ApiError(
      "The service encountered an internal error.",
      "internal",
    );
  }
  return {
    applied: applied as BackupRestoreSummary["applied"],
    skipped: skipped as BackupRestoreSummary["skipped"],
    marketDataCredentialsUnavailable: marketDataCredentialsUnavailable as
      | string[]
      | undefined,
    tradingCredentialsUnavailable: tradingCredentialsUnavailable as
      | string[]
      | undefined,
    tradingDisabledNonRelease: tradingDisabledNonRelease as
      | string[]
      | undefined,
    restartRequired,
  };
}

function normalizeArray<T>(v: unknown, one: (x: unknown) => T): T[] {
  return Array.isArray(v) ? v.map(one) : [];
}

function encode(id: string): string {
  return encodeURIComponent(id);
}

// --- Status / health ---

/** Fetch and normalize the deployment status from GET /status. */
async function fetchStatus(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<Status> {
  return normalizeStatus(
    await client.request(`${client.baseUrl}/status`, { signal }),
  );
}

/** Fetch the liveness signal from GET /health. */
async function fetchHealth(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<Health> {
  const v = await client.request(`${client.baseUrl}/health`, { signal });
  const o = isObject(v) ? v : {};
  return { ok: requireBooleanField(o, "ok") };
}

// --- Overview / Dashboard ---

/** GET /overview. */
async function fetchOverview(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<Overview> {
  const d = new Date();
  d.setHours(0, 0, 0, 0);
  const since = d.toISOString();
  return normalizeOverview(
    await client.request(
      `${client.baseUrl}/overview?since=${encodeURIComponent(since)}`,
      { signal },
    ),
  );
}

// --- Trading connections ---

/** GET /trading. */
async function fetchTrading(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<TradingSnapshot> {
  const v = await client.request(`${client.baseUrl}/trading`, { signal });
  return normalizeTradingSnapshot(v);
}

async function createTradingConnection(
  client: ApiClient,
  body: {
    id?: string;
    provider: string;
    label: string;
    mode: TradingMode;
    credentials: Record<string, string | number>;
    enabled: boolean;
    nonReleaseConfirmed?: boolean;
  },
): Promise<TradingConnection> {
  const v = await client.request(`${client.baseUrl}/trading/connections`, {
    method: "POST",
    body,
  });
  const o = isObject(v) ? v : {};
  return normalizeTradingConnection(o.connection);
}

/** Empty label and credential fields keep their stored values. */
async function updateTradingConnectionSettings(
  client: ApiClient,
  id: string,
  body: {
    label?: string;
    credentials?: Record<string, string | number>;
  },
): Promise<TradingSnapshot> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/settings`,
    { method: "PUT", body },
  );
  return normalizeTradingSnapshot(v);
}

async function fetchTestExecutionPolicy(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<TestExecutionPolicyState> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/test-policy`,
    { signal },
  );
  return normalizeTestExecutionPolicyState(v);
}

async function updateTestExecutionPolicy(
  client: ApiClient,
  id: string,
  policy: TestExecutionPolicy,
): Promise<TestExecutionPolicyState> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/test-policy`,
    { method: "PUT", body: policy },
  );
  return normalizeTestExecutionPolicyState(v);
}

async function setTradingConnectionEnabled(
  client: ApiClient,
  id: string,
  enabled: boolean,
  nonReleaseConfirmed?: boolean,
): Promise<boolean> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/enabled`,
    {
      method: "PUT",
      body:
        nonReleaseConfirmed === undefined
          ? { enabled }
          : { enabled, nonReleaseConfirmed },
    },
  );
  const o = isObject(v) ? v : {};
  if (typeof o.enabled !== "boolean") {
    throw new ApiError(
      "Invalid or missing trading connection enabled in the API response",
      "internal",
    );
  }
  return o.enabled;
}

async function checkTradingConnection(
  client: ApiClient,
  id: string,
): Promise<TradingConnectionCheck> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/check`,
    { method: "POST" },
  );
  const o = isObject(v) ? v : {};
  return normalizeTradingConnectionCheck(o.check);
}

async function upsertTradingInstrument(
  client: ApiClient,
  id: string,
  body: TradingInstrument,
  missingAsset: MissingAssetPolicy,
): Promise<TradingSnapshot> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/instruments?missingAsset=${missingAsset}`,
    { method: "PUT", body },
  );
  return normalizeTradingSnapshot(v);
}

async function deleteTradingInstrument(
  client: ApiClient,
  id: string,
  externalSymbol: string,
): Promise<void> {
  const params = new URLSearchParams({ externalSymbol });
  await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/instruments?${params.toString()}`,
    { method: "DELETE" },
  );
}

async function deleteTradingConnection(
  client: ApiClient,
  id: string,
): Promise<void> {
  await client.request(`${client.baseUrl}/trading/connections/${encode(id)}`, {
    method: "DELETE",
  });
}

async function verifyTradingSymbol(
  client: ApiClient,
  id: string,
  externalSymbol: string,
): Promise<TradingSymbolVerification> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/verify-symbol`,
    { method: "POST", body: { externalSymbol } },
  );
  const o = isObject(v) ? v : {};
  return normalizeTradingSymbolVerification(o.verification);
}

async function searchTradingSymbols(
  client: ApiClient,
  id: string,
  input: { query: string },
): Promise<TradingSymbolSearch> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/search-symbols`,
    { method: "POST", body: input },
  );
  return normalizeTradingSymbolSearch(v);
}

/** The subject's one wire key; no other field of the argument is sent. */
function tradingAccessSubjectField(
  subject: TradingAccessSubject,
): Record<string, string> {
  return subject.account !== undefined
    ? { account: subject.account }
    : { accountGroup: subject.accountGroup };
}

async function grantTradingAccess(
  client: ApiClient,
  id: string,
  body: TradingAccessSubject & { venueAccount?: string },
): Promise<TradingSnapshot> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/access`,
    {
      method: "PUT",
      body: {
        ...tradingAccessSubjectField(body),
        venueAccount: body.venueAccount,
      },
    },
  );
  return normalizeTradingSnapshot(v);
}

async function revokeTradingAccess(
  client: ApiClient,
  id: string,
  subject: TradingAccessSubject,
): Promise<void> {
  const params = new URLSearchParams(tradingAccessSubjectField(subject));
  await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/access?${params.toString()}`,
    { method: "DELETE" },
  );
}

async function setTradingFeeAccount(
  client: ApiClient,
  id: string,
  account: string,
): Promise<TradingSnapshot> {
  const v = await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/fee-account`,
    { method: "PUT", body: { account } },
  );
  return normalizeTradingSnapshot(v);
}

async function clearTradingFeeAccount(
  client: ApiClient,
  id: string,
): Promise<void> {
  await client.request(
    `${client.baseUrl}/trading/connections/${encode(id)}/fee-account`,
    { method: "DELETE" },
  );
}

/** Includes disabled connection/account pairs. */
async function fetchTradingDestinations(
  client: ApiClient,
  code: string,
  mode?: TradingMode,
  signal?: AbortSignal,
): Promise<TradingDestination[]> {
  const params = new URLSearchParams();
  if (mode !== undefined) {
    params.set("mode", mode);
  }
  const query = params.size > 0 ? `?${params.toString()}` : "";
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(code)}/trading-destinations${query}`,
    { signal },
  );
  const o = isObject(v) ? v : {};
  return normalizeArray(o.destinations, normalizeTradingDestination);
}

// --- Market data ---

/** GET /market-data. */
async function fetchMarketData(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<MarketDataStatus> {
  const v = await client.request(`${client.baseUrl}/market-data`, { signal });
  const o = isObject(v) ? v : {};
  return normalizeMarketDataStatus(pick(o, "marketData", "MarketData"));
}

/** POST /market-data/instances. */
async function createMarketDataInstance(
  client: ApiClient,
  body: {
    id?: string;
    provider: string;
    label: string;
    credentials?: string;
    enabled: boolean;
  },
): Promise<MarketDataInstance> {
  const v = await client.request(`${client.baseUrl}/market-data/instances`, {
    method: "POST",
    body,
  });
  const o = isObject(v) ? v : {};
  return normalizeMarketDataInstance(pick(o, "instance", "Instance"));
}

/** PUT /market-data/instances/{id}/settings. */
async function updateMarketDataInstanceSettings(
  client: ApiClient,
  id: string,
  body: {
    label: string;
    credentials: string;
  },
): Promise<MarketDataStatus> {
  const v = await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/settings`,
    {
      method: "PUT",
      body,
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeMarketDataStatus(pick(o, "marketData", "MarketData"));
}

/** PUT /market-data/instances/{id}/enabled. */
async function setMarketDataInstanceEnabled(
  client: ApiClient,
  id: string,
  enabled: boolean,
): Promise<void> {
  await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/enabled`,
    {
      method: "PUT",
      body: { enabled },
    },
  );
}

/** DELETE /market-data/instances/{id}. */
async function deleteMarketDataInstance(
  client: ApiClient,
  id: string,
): Promise<void> {
  await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}`,
    {
      method: "DELETE",
    },
  );
}

/** PUT /market-data/instances/{id}/instruments. */
async function upsertMarketDataInstrument(
  client: ApiClient,
  id: string,
  body: {
    externalSymbol: string;
    baseAsset: string;
    quoteAsset: string;
    manualPrice: string;
    enabled: boolean;
  },
  missingAsset: MissingAssetPolicy,
): Promise<MarketDataStatus> {
  const v = await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/instruments?missingAsset=${missingAsset}`,
    { method: "PUT", body },
  );
  const o = isObject(v) ? v : {};
  return normalizeMarketDataStatus(pick(o, "marketData", "MarketData"));
}

/** PUT /market-data/instances/{id}/instruments/enabled. */
async function setMarketDataInstrumentEnabled(
  client: ApiClient,
  id: string,
  externalSymbol: string,
  enabled: boolean,
): Promise<void> {
  await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/instruments/enabled`,
    { method: "PUT", body: { externalSymbol, enabled } },
  );
}

/** DELETE /market-data/instances/{id}/instruments?externalSymbol=. */
async function deleteMarketDataInstrument(
  client: ApiClient,
  id: string,
  externalSymbol: string,
): Promise<void> {
  const params = new URLSearchParams({ externalSymbol });
  await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/instruments?${params.toString()}`,
    { method: "DELETE" },
  );
}

/** POST /market-data/restart - stop and restart all feed subscriptions. */
async function restartMarketData(client: ApiClient): Promise<MarketDataStatus> {
  const v = await client.request(`${client.baseUrl}/market-data/restart`, {
    method: "POST",
  });
  const o = isObject(v) ? v : {};
  return normalizeMarketDataStatus(pick(o, "marketData", "MarketData"));
}

/** POST /market-data/instances/{id}/verify-symbol - stateless symbol check.
 *  Never disturbs live feeds; supported=false when the provider can't verify. */
async function verifyMarketDataSymbol(
  client: ApiClient,
  id: string,
  externalSymbol: string,
): Promise<MarketDataSymbolVerification> {
  const v = await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/verify-symbol`,
    { method: "POST", body: { externalSymbol } },
  );
  const o = isObject(v) ? v : {};
  return normalizeMarketDataSymbolVerification(
    pick(o, "verification", "Verification"),
  );
}

/** Resolve inputs for a symbol search: the typed symbol plus the contract
 *  criteria (secType/exchange/currency and, for derivatives, expiry/strike/
 *  right) the backend feeds to reqContractDetails. */
export interface MarketDataSymbolSearchInput {
  query: string;
  secType?: string;
  exchange?: string;
  currency?: string;
  lastTradeDateOrContractMonth?: string;
  strike?: string;
  right?: string;
}

/** POST /market-data/instances/{id}/search-symbols - stateless contract
 *  resolve. Never disturbs live feeds; supported=false when the provider can't
 *  search. The secType/exchange/currency criteria scope the resolve so crypto,
 *  forex, and futures resolve to an exact contract. */
async function searchMarketDataSymbols(
  client: ApiClient,
  id: string,
  input: MarketDataSymbolSearchInput,
): Promise<MarketDataSymbolSearch> {
  const body: Record<string, string> = { query: input.query };
  const putStr = (key: string, value: string | undefined) => {
    if (value !== undefined && value.trim() !== "") {
      body[key] = value.trim();
    }
  };
  putStr("secType", input.secType);
  putStr("exchange", input.exchange);
  putStr("currency", input.currency);
  putStr("lastTradeDateOrContractMonth", input.lastTradeDateOrContractMonth);
  putStr("right", input.right);
  putStr("strike", input.strike);
  const v = await client.request(
    `${client.baseUrl}/market-data/instances/${encode(id)}/search-symbols`,
    { method: "POST", body },
  );
  const o = isObject(v) ? v : {};
  const wrapped = pick(o, "search", "Search");
  return normalizeMarketDataSymbolSearch(wrapped === undefined ? o : wrapped);
}

// --- Service info ---

/** GET /service. */
async function fetchServiceInfo(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<ServiceInfo> {
  return normalizeServiceInfo(
    await client.request(`${client.baseUrl}/service`, { signal }),
  );
}

/** GET /credential-storage. */
async function fetchCredentialStorage(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<FrameworkCredentialStorage> {
  return normalizeCredentialStorage(
    await client.request(`${client.baseUrl}/credential-storage`, { signal }),
  );
}

/** GET /service/logs - the captured log tail, oldest line first. */
async function fetchServiceLogs(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<ServiceLogs> {
  return normalizeServiceLogs(
    await client.request(`${client.baseUrl}/service/logs`, { signal }),
  );
}

/** POST /service/restart - request service process restart. */
async function restartService(client: ApiClient): Promise<void> {
  await client.request(`${client.baseUrl}/service/restart`, { method: "POST" });
}

/** POST /service/stop - request graceful process shutdown. */
async function stopService(client: ApiClient): Promise<void> {
  await client.request(`${client.baseUrl}/service/stop`, { method: "POST" });
}

function businessCsvFilters(
  filters?: BusinessCsvExportFilters,
): BusinessCsvExportFilters {
  if (!filters) {
    return {};
  }
  const out: BusinessCsvExportFilters = {};
  if (filters.groupCode !== undefined) {
    out.groupCode = filters.groupCode;
  }
  if (filters.account) {
    out.account = filters.account;
  }
  if (filters.asset) {
    out.asset = filters.asset;
  }
  if (filters.source) {
    out.source = filters.source;
  }
  return out;
}

/** POST /business-csv/export - returns a business CSV or ZIP blob. */
async function exportBusinessCsv(
  client: ApiClient,
  input: {
    entity: BusinessCsvEntity;
    delimiter: BusinessCsvDelimiter;
    filters?: BusinessCsvExportFilters;
    signal?: AbortSignal;
    zip?: boolean;
  },
): Promise<{ blob: Blob; filename: string }> {
  return client.requestBlob(`${client.baseUrl}/business-csv/export`, {
    method: "POST",
    body: {
      entity: input.entity,
      delimiter: input.delimiter,
      zip: input.zip ?? false,
      filters: businessCsvFilters(input.filters),
    },
    signal: input.signal,
    accept: input.zip ? "application/zip" : "text/csv",
    fallbackFilename: `pit-officer-${input.entity}.${input.zip ? "zip" : "csv"}`,
  });
}

/** POST /backup/export - returns a portable backup archive and filename. */
async function exportBackup(
  client: ApiClient,
  scope: BackupScope,
  signal?: AbortSignal,
  zip?: boolean,
): Promise<{ blob: Blob; filename: string }> {
  const body: { scope: BackupScope; zip?: boolean } = { scope };
  if (zip) {
    body.zip = true;
  }
  return client.requestBlob(`${client.baseUrl}/backup/export`, {
    method: "POST",
    body,
    signal,
    accept: zip ? "application/zip" : "application/json",
    fallbackFilename: zip
      ? "pit-officer-backup.zip"
      : "pit-officer-backup.json",
  });
}

/** POST /backup/restore - imports a portable backup archive. */
async function restoreBackup(
  client: ApiClient,
  input: {
    archive?: BackupArchive;
    archiveFile?: {
      base64: string;
      filename: string;
    };
    scope: BackupScope;
    mode: RestoreMode;
    signal?: AbortSignal;
  },
): Promise<BackupRestoreSummary> {
  const body: Record<string, unknown> = {
    scope: input.scope,
    mode: input.mode,
  };
  if (input.archive !== undefined) {
    body.archive = input.archive;
  }
  if (input.archiveFile !== undefined) {
    body.archiveFile = input.archiveFile.base64;
    body.archiveFilename = input.archiveFile.filename;
  }
  const v = await client.request(`${client.baseUrl}/backup/restore`, {
    method: "POST",
    body,
    signal: input.signal,
  });
  if (!isObject(v)) {
    throw new ApiError("Invalid backup restore response.", "internal");
  }
  const o = v;
  return normalizeBackupSummary(pick(o, "summary", "Summary"));
}

/** POST /database/reset - recreates the database from scratch. */
async function resetDatabase(client: ApiClient): Promise<void> {
  await client.request(`${client.baseUrl}/database/reset`, {
    method: "POST",
    body: { confirm: true },
  });
}

function decodePreMigrationBackup(value: unknown): PreMigrationBackup {
  if (
    !isObject(value) ||
    typeof value.name !== "string" ||
    value.name === "" ||
    !isRfc3339Time(value.createdAt) ||
    typeof value.sizeBytes !== "number" ||
    !Number.isSafeInteger(value.sizeBytes) ||
    value.sizeBytes < 0
  ) {
    throw new ApiError(
      "Invalid pre-migration backup in the API response",
      "internal",
    );
  }
  return {
    name: value.name,
    createdAt: value.createdAt,
    sizeBytes: value.sizeBytes,
  };
}

/** GET /database/pre-migration-backups - raw copies, newest first. */
async function listPreMigrationBackups(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<PreMigrationBackup[]> {
  const value = await client.request(
    `${client.baseUrl}/database/pre-migration-backups`,
    { signal },
  );
  if (!isObject(value) || !Array.isArray(value.backups)) {
    throw new ApiError(
      "Invalid or missing pre-migration backups in the API response",
      "internal",
    );
  }
  return value.backups.map(decodePreMigrationBackup);
}

/** POST /database/pre-migration-backups/{name}/download - the raw copy. */
async function downloadPreMigrationBackup(
  client: ApiClient,
  name: string,
): Promise<{ blob: Blob; filename: string }> {
  return client.requestBlob(
    `${client.baseUrl}/database/pre-migration-backups/${encode(name)}/download`,
    {
      method: "POST",
      accept: "application/octet-stream",
      fallbackFilename: name,
    },
  );
}

/** DELETE /database/pre-migration-backups/{name}. */
async function deletePreMigrationBackup(
  client: ApiClient,
  name: string,
): Promise<void> {
  await client.request(
    `${client.baseUrl}/database/pre-migration-backups/${encode(name)}`,
    { method: "DELETE" },
  );
}

/** Same-origin URL for the full-buffer log download, used as an anchor href so
 *  the browser downloads it under the route's shared middleware. */
// --- Accounts ---

function signalFromListArg<T>(
  input?: T | AbortSignal,
  signal?: AbortSignal,
): AbortSignal | undefined {
  return input instanceof AbortSignal ? input : signal;
}

function listFiltersFromArg<T>(input?: T | AbortSignal): T | undefined {
  return input instanceof AbortSignal ? undefined : input;
}

function appendListFilter(
  params: URLSearchParams,
  key: string,
  value: number | string | undefined,
  defaultValue?: string,
) {
  const text = value === undefined ? undefined : String(value);
  if (text !== undefined && text !== "" && text !== defaultValue) {
    params.set(key, text);
  }
}

function accountListQuery(filters?: AccountListFilters): string {
  if (filters === undefined) return "";
  const params = new URLSearchParams();
  appendListFilter(params, "code", filters.code);
  appendListFilter(params, "codeMatch", filters.codeMatch, "contains");
  appendListFilter(params, "status", filters.status, "all");
  appendListFilter(
    params,
    "positionCountMode",
    filters.positionCountMode,
    "all",
  );
  appendListFilter(params, "positionCountMin", filters.positionCountMin);
  appendListFilter(params, "positionCountMax", filters.positionCountMax);
  appendListFilter(params, "blockReason", filters.blockReason);
  appendListFilter(
    params,
    "blockReasonMatch",
    filters.blockReasonMatch,
    "contains",
  );
  if (filters.group !== undefined) {
    params.set("group", filters.group);
  }
  appendListFilter(params, "venue", filters.venue);
  appendListFilter(params, "sort", filters.sort);
  appendListFilter(params, "order", filters.order);
  appendListFilter(params, "limit", filters.limit);
  appendListFilter(params, "offset", filters.offset);
  const query = params.toString();
  return query === "" ? "" : `?${query}`;
}

function groupListQuery(filters?: GroupListFilters): string {
  if (filters === undefined) return "";
  const params = new URLSearchParams();
  appendListFilter(params, "code", filters.code);
  appendListFilter(params, "codeMatch", filters.codeMatch, "contains");
  appendListFilter(params, "status", filters.status, "all");
  appendListFilter(
    params,
    "positionCountMode",
    filters.positionCountMode,
    "all",
  );
  appendListFilter(params, "positionCountMin", filters.positionCountMin);
  appendListFilter(params, "positionCountMax", filters.positionCountMax);
  appendListFilter(params, "accountCountMode", filters.accountCountMode, "all");
  appendListFilter(params, "accountCountMin", filters.accountCountMin);
  appendListFilter(params, "accountCountMax", filters.accountCountMax);
  appendListFilter(params, "notes", filters.notes);
  appendListFilter(params, "notesMatch", filters.notesMatch, "contains");
  appendListFilter(params, "blockReason", filters.blockReason);
  appendListFilter(
    params,
    "blockReasonMatch",
    filters.blockReasonMatch,
    "contains",
  );
  appendListFilter(params, "venue", filters.venue);
  appendListFilter(params, "sort", filters.sort);
  appendListFilter(params, "order", filters.order);
  appendListFilter(params, "limit", filters.limit);
  appendListFilter(params, "offset", filters.offset);
  const query = params.toString();
  return query === "" ? "" : `?${query}`;
}

function policyListQuery(filters?: PolicyListFilters): string {
  if (filters === undefined) return "";
  const params = new URLSearchParams();
  appendListFilter(params, "account", filters.account);
  appendListFilter(params, "accountGroup", filters.accountGroup);
  appendListFilter(params, "asset", filters.asset);
  appendListFilter(params, "policy", filters.policy, "all");
  appendListFilter(params, "mode", filters.mode);
  appendListFilter(params, "sort", filters.sort);
  appendListFilter(params, "order", filters.order);
  appendListFilter(params, "limit", filters.limit);
  appendListFilter(params, "offset", filters.offset);
  const query = params.toString();
  return query === "" ? "" : `?${query}`;
}

/** GET /accounts with server-side total. */
async function fetchAccountsPage(
  client: ApiClient,
  input?: AccountListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<PagedResult<Account>> {
  const filters = listFiltersFromArg(input);
  const v = await client.request(
    `${client.baseUrl}/accounts${accountListQuery(filters)}`,
    {
      signal: signalFromListArg(input, signal),
    },
  );
  const o = isObject(v) ? v : {};
  return {
    items: normalizeArray(pick(o, "accounts", "Accounts"), normalizeAccountRow),
    total: asInt(pick(o, "total", "Total")),
  };
}

/** GET /accounts. */
async function fetchAccounts(
  client: ApiClient,
  input?: AccountListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<Account[]> {
  return (await fetchAccountsPage(client, input, signal)).items;
}

/** POST /accounts. */
async function createAccount(
  client: ApiClient,
  code: string,
  title: string,
  currency: string,
  missingAsset: MissingAssetPolicy,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts${assetQuery(currency, missingAsset)}`,
    {
      method: "POST",
      body: { code, title, currency },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

/** PUT /accounts/{code}. Returns the updated account. */
async function updateAccount(
  client: ApiClient,
  oldCode: string,
  code: string,
  title: string,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(oldCode)}`,
    {
      method: "PUT",
      body: { code, title },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

/** DELETE /accounts/{code}. Returns 204; throws ApiError on failure. */
async function deleteAccount(
  client: ApiClient,
  code: string,
  force = false,
): Promise<void> {
  const query = force ? "?force=true" : "";
  await client.request(`${client.baseUrl}/accounts/${encode(code)}${query}`, {
    method: "DELETE",
  });
}

/** GET /accounts/{code}: the account plus its account-scoped limits. */
async function fetchAccountState(
  client: ApiClient,
  code: string,
  signal?: AbortSignal,
): Promise<{ account: Account; limits: Limit[] }> {
  const v = await client.request(`${client.baseUrl}/accounts/${encode(code)}`, {
    signal,
  });
  const o = isObject(v) ? v : {};
  return {
    account: normalizeAccount(pick(o, "account", "Account")),
    limits: normalizeLimitCollection(pick(o, "limits", "Limits")),
  };
}

/** POST /accounts/{code}/block. Returns the updated account. */
async function blockAccount(
  client: ApiClient,
  code: string,
  reason: string,
  missingAccount: MissingAccountPolicy,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(code)}/block?${missingAccountQuery(missingAccount)}`,
    {
      method: "POST",
      body: { reason },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

/** POST /accounts/{code}/unblock. Returns the updated account. */
async function unblockAccount(
  client: ApiClient,
  code: string,
  missingAccount: MissingAccountPolicy,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(code)}/unblock?${missingAccountQuery(missingAccount)}`,
    { method: "POST" },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

/** PUT /accounts/{code}/group. Returns the updated account. */
async function setAccountGroup(
  client: ApiClient,
  code: string,
  group: string,
  missingAccount: MissingAccountPolicy,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(code)}/group?${missingAccountQuery(missingAccount)}`,
    {
      method: "PUT",
      body: { group },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

/** PUT /accounts/{code}/currency. Returns the updated account. */
async function setAccountCurrency(
  client: ApiClient,
  code: string,
  currency: string,
  missingAsset: MissingAssetPolicy,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(code)}/currency${assetQuery(currency, missingAsset)}`,
    {
      method: "PUT",
      body: { currency },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

/** PUT /accounts/{code}/notes. Returns the updated account. */
async function setAccountNotes(
  client: ApiClient,
  code: string,
  notes: string,
): Promise<Account> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(code)}/notes`,
    {
      method: "PUT",
      body: { notes },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAccount(pick(o, "account", "Account"));
}

// --- Groups ---

/** GET /groups with server-side total. The synthetic default group is pinned
 *  first by the server on the first page and is excluded from `total`. */
async function fetchGroupsPage(
  client: ApiClient,
  input?: GroupListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<PagedResult<Group>> {
  const filters = listFiltersFromArg(input);
  const v = await client.request(
    `${client.baseUrl}/groups${groupListQuery(filters)}`,
    {
      signal: signalFromListArg(input, signal),
    },
  );
  const o = isObject(v) ? v : {};
  return {
    items: normalizeArray(pick(o, "groups", "Groups"), normalizeGroupRow),
    total: asInt(pick(o, "total", "Total")),
  };
}

/** GET /groups. */
async function fetchGroups(
  client: ApiClient,
  input?: GroupListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<Group[]> {
  return (await fetchGroupsPage(client, input, signal)).items;
}

/** POST /groups. */
async function createGroup(
  client: ApiClient,
  code: string,
  title: string,
  notes: string,
  currency: string,
  missingAsset: MissingAssetPolicy,
): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups${assetQuery(currency, missingAsset)}`,
    {
      method: "POST",
      body: { code, title, notes, currency },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** PUT /groups/{code}. Returns the updated group. */
async function updateGroup(
  client: ApiClient,
  oldCode: string,
  code: string,
  title: string,
): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups/${encode(oldCode)}`,
    {
      method: "PUT",
      body: { code, title },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** GET /groups/{code}: the group plus its member accounts. */
async function fetchGroupState(
  client: ApiClient,
  code: string,
  signal?: AbortSignal,
): Promise<{ group: Group; accounts: Account[] }> {
  const v = await client.request(`${client.baseUrl}/groups/${encode(code)}`, {
    signal,
  });
  if (!isObject(v) || !Array.isArray(v.accounts)) {
    throw new ApiError("Missing group members in the API response", "internal");
  }
  const group = normalizeGroup(v.group);
  group.accountCount = readCount(v.group, "accountCount");
  if (group.accountCount !== v.accounts.length) {
    throw new ApiError(
      "Inconsistent group member count in the API response",
      "internal",
    );
  }
  return { group, accounts: v.accounts.map(normalizeAccount) };
}

/** PUT /groups/{code}/currency. Returns the updated group. */
async function setGroupCurrency(
  client: ApiClient,
  code: string,
  currency: string,
  missingAsset: MissingAssetPolicy,
): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups/${encode(code)}/currency${assetQuery(currency, missingAsset)}`,
    {
      method: "PUT",
      body: { currency },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** PUT /groups/-/default/currency. Returns the default group row. */
async function setDefaultGroupCurrency(
  client: ApiClient,
  currency: string,
  missingAsset: MissingAssetPolicy,
): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups/-/default/currency${assetQuery(currency, missingAsset)}`,
    {
      method: "PUT",
      body: { currency },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** PUT /groups/{code}/notes. Returns the updated group. */
async function setGroupNotes(
  client: ApiClient,
  code: string,
  notes: string,
): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups/${encode(code)}/notes`,
    {
      method: "PUT",
      body: { notes },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** POST /groups/{code}/block. Returns the updated group. */
async function blockGroup(
  client: ApiClient,
  code: string,
  reason: string,
): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups/${encode(code)}/block`,
    {
      method: "POST",
      body: { reason },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** POST /groups/{code}/unblock. Returns the updated group. */
async function unblockGroup(client: ApiClient, code: string): Promise<Group> {
  const v = await client.request(
    `${client.baseUrl}/groups/${encode(code)}/unblock`,
    {
      method: "POST",
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeGroup(pick(o, "group", "Group"));
}

/** DELETE /groups/{code}. Returns 204; throws ApiError on failure. */
async function deleteGroup(client: ApiClient, code: string): Promise<void> {
  await client.request(`${client.baseUrl}/groups/${encode(code)}`, {
    method: "DELETE",
  });
}

// --- Assets ---

function normalizeAsset(v: unknown): Asset {
  const o = isObject(v) ? v : {};
  return {
    code: asString(pick(o, "code", "Code", "id", "Id", "ID")),
    title: asString(pick(o, "title", "Title")),
    assetClass: asString(pick(o, "assetClass", "AssetClass", "asset_class")),
  };
}

/** GET /assets with server-side filtering and sorting. */
async function fetchAssetsPage(
  client: ApiClient,
  filtersOrSignal?: AssetListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<PagedResult<Asset>> {
  const filters = listFiltersFromArg(filtersOrSignal);
  const params = new URLSearchParams();
  appendListFilter(params, "code", filters?.code);
  appendListFilter(params, "codeMatch", filters?.codeMatch, "contains");
  appendListFilter(params, "class", filters?.class);
  appendListFilter(params, "classMatch", filters?.classMatch, "contains");
  appendListFilter(params, "sort", filters?.sort);
  appendListFilter(params, "order", filters?.order);
  appendListFilter(params, "limit", filters?.limit);
  appendListFilter(params, "offset", filters?.offset);
  const query = params.toString();
  const v = await client.request(
    `${client.baseUrl}/assets${query ? `?${query}` : ""}`,
    { signal: signalFromListArg(filtersOrSignal, signal) },
  );
  const o = isObject(v) ? v : {};
  return normalizePagedResult(o, "assets", "Assets", normalizeAsset);
}

async function fetchAssets(
  client: ApiClient,
  filtersOrSignal?: AssetListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<Asset[]> {
  const page = await fetchAssetsPage(client, filtersOrSignal, signal);
  return page.items;
}

/** POST /assets. */
async function createAsset(
  client: ApiClient,
  code: string,
  title: string,
  assetClass: string,
): Promise<Asset> {
  const v = await client.request(`${client.baseUrl}/assets`, {
    method: "POST",
    body: { code, title, assetClass },
  });
  const o = isObject(v) ? v : {};
  return normalizeAsset(pick(o, "asset", "Asset"));
}

/** PUT /assets/{code}. Renames the asset code and updates its title and class;
 *  returns the updated asset. */
async function updateAsset(
  client: ApiClient,
  oldCode: string,
  code: string,
  title: string,
  assetClass: string,
): Promise<Asset> {
  const v = await client.request(
    `${client.baseUrl}/assets/${encode(oldCode)}`,
    {
      method: "PUT",
      body: { code, title, assetClass },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAsset(pick(o, "asset", "Asset"));
}

/** DELETE /assets/{code}. Returns 204; throws ApiError on failure. */
async function deleteAsset(client: ApiClient, code: string): Promise<void> {
  await client.request(`${client.baseUrl}/assets/${encode(code)}`, {
    method: "DELETE",
  });
}

// --- Asset classes ---

function normalizeAssetClass(v: unknown): AssetClass {
  const o = isObject(v) ? v : {};
  return {
    code: asString(pick(o, "code", "Code", "id", "Id", "ID")),
    title: asString(pick(o, "title", "Title")),
    notes: asString(pick(o, "notes", "Notes")),
    assetCount: asInt(pick(o, "assetCount", "AssetCount", "asset_count")),
  };
}

/** GET /asset-classes with server-side filtering and sorting. */
async function fetchAssetClassesPage(
  client: ApiClient,
  filtersOrSignal?: AssetClassListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<PagedResult<AssetClass>> {
  const filters = listFiltersFromArg(filtersOrSignal);
  const params = new URLSearchParams();
  appendListFilter(params, "code", filters?.code);
  appendListFilter(params, "codeMatch", filters?.codeMatch, "contains");
  appendListFilter(params, "notes", filters?.notes);
  appendListFilter(params, "notesMatch", filters?.notesMatch, "contains");
  appendListFilter(params, "sort", filters?.sort);
  appendListFilter(params, "order", filters?.order);
  appendListFilter(params, "limit", filters?.limit);
  appendListFilter(params, "offset", filters?.offset);
  const query = params.toString();
  const v = await client.request(
    `${client.baseUrl}/asset-classes${query ? `?${query}` : ""}`,
    { signal: signalFromListArg(filtersOrSignal, signal) },
  );
  const o = isObject(v) ? v : {};
  return normalizePagedResult(
    o,
    "assetClasses",
    "AssetClasses",
    normalizeAssetClass,
  );
}

async function fetchAssetClasses(
  client: ApiClient,
  filtersOrSignal?: AssetClassListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<AssetClass[]> {
  const page = await fetchAssetClassesPage(client, filtersOrSignal, signal);
  return page.items;
}

/** POST /asset-classes. */
async function createAssetClass(
  client: ApiClient,
  code: string,
  title: string,
  notes: string,
): Promise<AssetClass> {
  const v = await client.request(`${client.baseUrl}/asset-classes`, {
    method: "POST",
    body: { code, title, notes },
  });
  const o = isObject(v) ? v : {};
  return normalizeAssetClass(pick(o, "assetClass", "AssetClass"));
}

/** PUT /asset-classes/{code}. Renames the class code (cascading to the assets'
 *  class link) and updates its title and notes; returns the updated class. */
async function updateAssetClass(
  client: ApiClient,
  oldCode: string,
  code: string,
  title: string,
  notes: string,
): Promise<AssetClass> {
  const v = await client.request(
    `${client.baseUrl}/asset-classes/${encode(oldCode)}`,
    {
      method: "PUT",
      body: { code, title, notes },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeAssetClass(pick(o, "assetClass", "AssetClass"));
}

/** DELETE /asset-classes/{code}. Returns 204; throws ApiError on failure. */
async function deleteAssetClass(
  client: ApiClient,
  code: string,
  force = false,
): Promise<void> {
  const query = force ? "?force=true" : "";
  await client.request(
    `${client.baseUrl}/asset-classes/${encode(code)}${query}`,
    { method: "DELETE" },
  );
}

// --- Balances (Spot Funds) ---

export interface BalancesFilter {
  account?: string;
  asset?: string;
}

function balanceListQuery(filter: BalanceListFilters = {}): string {
  const params = new URLSearchParams();
  appendListFilter(params, "account", filter.account);
  appendListFilter(params, "groupCode", filter.groupCode);
  appendListFilter(params, "asset", filter.asset);
  appendListFilter(params, "availableMode", filter.availableMode, "all");
  appendListFilter(params, "availableMin", filter.availableMin);
  appendListFilter(params, "availableMax", filter.availableMax);
  appendListFilter(params, "heldMode", filter.heldMode, "all");
  appendListFilter(params, "heldMin", filter.heldMin);
  appendListFilter(params, "heldMax", filter.heldMax);
  appendListFilter(params, "incomingMode", filter.incomingMode, "all");
  appendListFilter(params, "incomingMin", filter.incomingMin);
  appendListFilter(params, "incomingMax", filter.incomingMax);
  appendListFilter(
    params,
    "averageEntryPriceMode",
    filter.averageEntryPriceMode,
    "all",
  );
  appendListFilter(params, "averageEntryPriceMin", filter.averageEntryPriceMin);
  appendListFilter(params, "averageEntryPriceMax", filter.averageEntryPriceMax);
  appendListFilter(
    params,
    "averageEntryPriceCurrency",
    filter.averageEntryPriceCurrency,
  );
  appendListFilter(params, "realizedPnlMode", filter.realizedPnlMode, "all");
  appendListFilter(params, "realizedPnlMin", filter.realizedPnlMin);
  appendListFilter(params, "realizedPnlMax", filter.realizedPnlMax);
  appendListFilter(params, "realizedPnlCurrency", filter.realizedPnlCurrency);
  appendListFilter(params, "updatedAtMode", filter.updatedAtMode, "all");
  appendListFilter(params, "updatedAfter", filter.updatedAfter);
  appendListFilter(params, "updatedBefore", filter.updatedBefore);
  appendListFilter(params, "sort", filter.sort);
  appendListFilter(params, "order", filter.order);
  appendListFilter(params, "limit", filter.limit);
  appendListFilter(params, "offset", filter.offset);
  const query = params.toString();
  return query === "" ? "" : `?${query}`;
}

/** GET /balances with server-side total. */
async function fetchBalancesPage(
  client: ApiClient,
  filter: BalanceListFilters = {},
  signal?: AbortSignal,
): Promise<PagedResult<Balance>> {
  const v = await client.request(
    `${client.baseUrl}/balances${balanceListQuery(filter)}`,
    { signal },
  );
  const o = isObject(v) ? v : {};
  return {
    items: normalizeArray(pick(o, "balances", "Balances"), normalizeBalance),
    total: asInt(pick(o, "total", "Total")),
  };
}

/** GET /balances, optionally filtered by account and/or asset. */
async function fetchBalances(
  client: ApiClient,
  filter: BalancesFilter = {},
  signal?: AbortSignal,
): Promise<Balance[]> {
  return (await fetchBalancesPage(client, filter, signal)).items;
}

export interface AdjustmentBody {
  shortProceeds?: AdjustmentRequest["shortProceeds"];
  id?: string;
  type: AdjustmentType;
  asset: string;
  realizedPnl?: string;
  averageEntryPrice?: string;
  balance?: { mode: string; value: string };
  held?: { mode: string; value: string };
  incoming?: { mode: string; value: string };
  balanceBounds?: { lower?: string; upper?: string };
  heldBounds?: { lower?: string; upper?: string };
  incomingBounds?: { lower?: string; upper?: string };
}

export interface BalanceRealizedPnlBody {
  asset: string;
  realizedPnl: string;
}

/** PUT /accounts/{code}/balances/realized-pnl. */
async function setBalanceRealizedPnl(
  client: ApiClient,
  accountCode: string,
  body: BalanceRealizedPnlBody,
  missingAccount: MissingAccountPolicy,
  missingAsset: MissingAssetPolicy,
): Promise<Balance> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(accountCode)}/balances/realized-pnl?${missingAccountQuery(missingAccount)}&missingAsset=${missingAsset}`,
    {
      method: "PUT",
      body,
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeBalance(pick(o, "balance", "Balance"));
}

/** POST /accounts/{code}/adjustments. */
async function createAdjustment(
  client: ApiClient,
  accountCode: string,
  body: AdjustmentBody,
  missingAccount: MissingAccountPolicy,
  missingAsset: MissingAssetPolicy,
): Promise<Adjustment | null> {
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(accountCode)}/adjustments?${missingAccountQuery(missingAccount)}&missingAsset=${missingAsset}`,
    {
      method: "POST",
      body,
    },
  );
  if (v === undefined) {
    return null;
  }
  const o = isObject(v) ? v : {};
  return normalizeAdjustment(pick(o, "adjustment", "Adjustment"));
}

export interface AdjustmentsFilter {
  source?: string;
  limit?: number;
}

/** GET /accounts/{code}/adjustments, newest first. */
async function fetchAccountAdjustments(
  client: ApiClient,
  accountCode: string,
  filter: AdjustmentsFilter = {},
  signal?: AbortSignal,
): Promise<Adjustment[]> {
  const params = new URLSearchParams();
  if (filter.source) {
    params.set("source", filter.source);
  }
  if (filter.limit !== undefined) {
    params.set("limit", String(filter.limit));
  }
  const query = params.size > 0 ? `?${params.toString()}` : "";
  const v = await client.request(
    `${client.baseUrl}/accounts/${encode(accountCode)}/adjustments${query}`,
    { signal },
  );
  const o = isObject(v) ? v : {};
  return normalizeArray(
    pick(o, "adjustments", "Adjustments"),
    normalizeAdjustment,
  );
}

export interface GlobalAdjustmentsFilter extends PageRequest {
  id?: string;
  account?: string;
  accountMatch?: TextMatchMode;
  asset?: string;
  assetMatch?: TextMatchMode;
  source?: string;
  type?: AdjustmentType;
  status?: string;
  atMode?: string;
  atMin?: string;
  atMax?: string;
  sort?: string;
  order?: SortOrder;
}

function appendPagedListParams(
  params: URLSearchParams,
  filter: PageRequest & { sort?: string; order?: SortOrder },
) {
  appendListFilter(params, "sort", filter.sort);
  appendListFilter(params, "order", filter.order);
  appendListFilter(params, "limit", filter.limit);
  appendListFilter(params, "offset", filter.offset);
}

function normalizePagedResult<T>(
  source: Json,
  key: string,
  fallbackKey: string,
  normalize: (value: unknown) => T,
): PagedResult<T> {
  return {
    items: normalizeArray(pick(source, key, fallbackKey), normalize),
    total: asInt(pick(source, "total", "Total")),
  };
}

function adjustmentListQuery(filter: GlobalAdjustmentsFilter = {}): string {
  const params = new URLSearchParams();
  appendListFilter(params, "id", filter.id);
  appendListFilter(params, "account", filter.account);
  appendListFilter(params, "asset", filter.asset);
  appendListFilter(params, "source", filter.source);
  appendListFilter(params, "type", filter.type);
  appendListFilter(params, "status", filter.status, "all");
  appendListFilter(params, "atMode", filter.atMode, "all");
  appendListFilter(params, "atMin", filter.atMin);
  appendListFilter(params, "atMax", filter.atMax);
  appendPagedListParams(params, filter);
  return params.size > 0 ? `?${params.toString()}` : "";
}

/** GET /adjustments with server-side total and offset paging. */
async function fetchAdjustmentsPage(
  client: ApiClient,
  filter: GlobalAdjustmentsFilter = {},
  signal?: AbortSignal,
): Promise<PagedResult<Adjustment>> {
  const v = await client.request(
    `${client.baseUrl}/adjustments${adjustmentListQuery(filter)}`,
    { signal },
  );
  if (!isObject(v) || !Array.isArray(v.adjustments)) {
    throw new ApiError(
      "Invalid or missing adjustments in the API response",
      "internal",
    );
  }
  return {
    items: v.adjustments.map(normalizeAdjustment),
    total: readCount(v, "total"),
  };
}

/** GET /adjustments, newest first. */
async function fetchAdjustments(
  client: ApiClient,
  filter: GlobalAdjustmentsFilter = {},
  signal?: AbortSignal,
): Promise<Adjustment[]> {
  const page = await fetchAdjustmentsPage(client, filter, signal);
  return page.items;
}

// --- Orders / Trading ---

interface CreateOrderFields {
  account: string;
  baseAsset: string;
  quoteAsset: string;
  side: string;
  amountKind: string;
  amountValue: string;
  price?: string;
}

export interface CreateOrderBody extends CreateOrderFields {
  mode: "immediate" | "drop_copy" | "hold";
  id?: string;
}

function normalizeAlertFailure(v: unknown): AlertFailure {
  if (
    !isObject(v) ||
    (v.step !== "publish" && v.step !== "close") ||
    typeof v.message !== "string"
  ) {
    throw new ApiError("Invalid alertFailure in the API response", "internal");
  }
  return { step: v.step, message: v.message };
}

function requireOrderId(value: unknown): string {
  if (typeof value !== "string" || value === "") {
    throw new ApiError("Missing order id in the API response", "internal");
  }
  return value;
}

function normalizeSignedApproval(v: unknown): SignedApproval {
  if (!isObject(v)) {
    throw new ApiError(
      "Invalid order approval in the API response",
      "internal",
    );
  }
  return signedApprovalWithVerdict(v, normalizeVerdict(v.verdict));
}

function signedApprovalWithVerdict<V extends SignedApprovalResponse["verdict"]>(
  v: Record<string, unknown>,
  verdict: V,
) {
  const reviews = normalizeReviews(v.reviews);
  const reasons = v.reasons === undefined ? [] : normalizeReasons(v.reasons);
  requireDecisionDetails(verdict, reviews, reasons);
  return {
    ...(v.alertFailure !== undefined
      ? { alertFailure: normalizeAlertFailure(v.alertFailure) }
      : {}),
    signedApproval: requireSigningText(v.signedApproval),
    keyId: requireStringField(v, "keyId", "keyId"),
    id: requireOrderId(v.id),
    verdict,
    reviews,
    reasons,
  };
}

function normalizeVerdict(v: unknown): SignedApproval["verdict"] {
  if (v === "accept" || v === "reject" || v === "review") {
    return v;
  }
  throw new ApiError(
    `Order verdict ${JSON.stringify(v)} in the API response is unknown`,
    "internal",
  );
}

/** Only drop-copy returns a status instead of a pre-trade approval. */
export type SubmittedOrder =
  | { id: string; approval: SignedApproval; status?: never }
  | { id: string; status: string; approval?: never };

/** Submit an order and return its public id plus any signed approval. The
 *  drop-copy endpoint only accepts `missingAccount: "create"`; `"reject"`
 *  is a validation error there since a drop-copy report cannot be refused. */
async function submitOrder(
  client: ApiClient,
  body: CreateOrderBody,
  missingAccount: MissingAccountPolicy,
  signal?: AbortSignal,
): Promise<SubmittedOrder> {
  const dropCopy = body.mode === "drop_copy";
  const { mode, ...commonBody } = body;
  const requestBody = dropCopy ? commonBody : { ...commonBody, mode };
  const path = dropCopy ? "/orders/drop-copy/submit" : "/orders/submit";
  const v = await client.request(
    `${client.baseUrl}${path}?${missingAccountQuery(missingAccount)}`,
    {
      method: "POST",
      body: requestBody,
      signal,
    },
  );
  if (dropCopy) {
    if (!isObject(v) || typeof v.status !== "string" || v.status === "") {
      throw new ApiError(
        "Invalid drop-copy order status in the API response",
        "internal",
      );
    }
    return { id: requireOrderId(v.id), status: v.status };
  }
  const approval = normalizeSignedApproval(v);
  return { id: approval.id, approval };
}

/** Body of a paper or live venue send. */
type SendVenueOrderBody = Omit<CreateOrderBody, "mode"> & {
  destination: {
    connection?: string;
    venueAccount?: string;
    route: Record<string, string>;
  };
};

/** POST /orders/send-paper or /orders/send-live: the same body and result. */
async function sendVenueOrder(
  client: ApiClient,
  mode: TradingMode,
  body: SendVenueOrderBody,
  signal?: AbortSignal,
): Promise<VenueSendResult> {
  const v = await client.request(`${client.baseUrl}/orders/send-${mode}`, {
    method: "POST",
    body,
    signal,
  });
  const result: VenueSendResult = normalizeSignedApproval(v);
  if (isObject(v) && v.venueSend !== undefined) {
    if (result.verdict !== "accept") {
      throw new ApiError("Venue send requires an accepted order", "internal");
    }
    result.venueSend = normalizeVenueSendOutcome(v.venueSend);
  }
  return result;
}

/** Send a paper order without creating an account or fetching order detail. */
function sendPaperOrder(
  client: ApiClient,
  body: SendVenueOrderBody,
  signal?: AbortSignal,
): Promise<VenueSendResult> {
  return sendVenueOrder(client, "paper", body, signal);
}

/** Send a live order, with real money, the way sendPaperOrder sends a paper one. */
function sendLiveOrder(
  client: ApiClient,
  body: SendVenueOrderBody,
  signal?: AbortSignal,
): Promise<VenueSendResult> {
  return sendVenueOrder(client, "live", body, signal);
}

function normalizeCheckReject(v: unknown): CheckReject {
  if (!isObject(v)) {
    throw new ApiError("Invalid order reason in the API response", "internal");
  }
  return {
    code: requireStringField(v, "code", "code"),
    scope: requireStringField(v, "scope", "scope"),
    policy: requireStringField(v, "policy", "policy"),
    reason: requireStringField(v, "reason", "reason"),
    details: requireStringField(v, "details", "details"),
  };
}

function normalizeReasons(v: unknown): CheckReject[] {
  if (!Array.isArray(v)) {
    throw new ApiError("Invalid order reasons in the API response", "internal");
  }
  return v.map(normalizeCheckReject);
}

function requireDecisionDetails(
  verdict: SignedApprovalResponse["verdict"],
  reviews: ReviewMark[],
  rejects: CheckReject[],
) {
  if (
    (verdict === "review") !== reviews.length > 0 ||
    (verdict === "reject") !== rejects.length > 0
  ) {
    throw new ApiError(
      "Inconsistent order verdict in the API response",
      "internal",
    );
  }
}

function normalizeExecutionBlock(v: unknown): ExecutionBlock {
  if (!isObject(v)) {
    throw new ApiError("Invalid account block in the API response", "internal");
  }
  return {
    account: requireStringField(v, "account", "account"),
    policy: requireStringField(v, "policy", "policy"),
    code: requireStringField(v, "code", "code"),
    reason: requireStringField(v, "reason", "reason"),
    details: requireStringField(v, "details", "details"),
  };
}

function normalizeCheckResult(v: unknown): CheckResult {
  if (!isObject(v)) {
    throw new ApiError("Missing order check in the API response", "internal");
  }
  const verdict = normalizeVerdict(v.verdict);
  const reviews = normalizeReviews(v.reviews);
  const rejects = normalizeReasons(v.rejects);
  requireDecisionDetails(verdict, reviews, rejects);
  const wouldBlock =
    v.wouldBlock === null ? null : normalizeExecutionBlock(v.wouldBlock);
  const wouldDisplayPrice = requireStringField(
    v,
    "wouldDisplayPrice",
    "wouldDisplayPrice",
  );
  if (
    typeof v.passed !== "boolean" ||
    typeof v.held !== "boolean" ||
    v.passed !== (verdict !== "reject") ||
    v.held !==
      (verdict === "review" &&
        reviews.every((mark) => mark.mode === "review_with_hold")) ||
    (wouldBlock !== null && verdict !== "reject") ||
    (wouldDisplayPrice !== "") !== (verdict === "accept" || v.held)
  ) {
    throw new ApiError(
      "Inconsistent order check in the API response",
      "internal",
    );
  }
  return {
    verdict,
    held: v.held,
    passed: v.passed,
    reviews,
    rejects,
    wouldDisplayPrice,
    wouldBlock,
  };
}

export interface CheckOrderBody {
  account: string;
  baseAsset: string;
  quoteAsset: string;
  side: string;
  amountKind: string;
  amountValue: string;
  price?: string;
}

/** POST /orders/check - pre-trade dry-run; never mutates state. */
async function checkOrder(
  client: ApiClient,
  body: CheckOrderBody,
  signal?: AbortSignal,
): Promise<CheckResult> {
  const v = await client.request(`${client.baseUrl}/orders/check`, {
    method: "POST",
    body,
    signal,
  });
  return normalizeCheckResult(isObject(v) ? v.check : undefined);
}

export interface OrdersFilter {
  account?: string;
  source?: string;
  limit?: number;
}

function orderListQuery(filter: OrderListFilters = {}): string {
  const params = new URLSearchParams();
  appendListFilter(params, "account", filter.account);
  appendListFilter(params, "source", filter.source);
  appendListFilter(params, "venue", filter.venue);
  appendListFilter(params, "side", filter.side, "all");
  appendListFilter(params, "status", filter.status, "all");
  appendListFilter(params, "baseAsset", filter.baseAsset);
  appendListFilter(params, "quoteAsset", filter.quoteAsset);
  appendListFilter(params, "amountMode", filter.amountMode, "all");
  appendListFilter(params, "amountMin", filter.amountMin);
  appendListFilter(params, "amountMax", filter.amountMax);
  appendListFilter(params, "priceMode", filter.priceMode, "all");
  appendListFilter(params, "priceMin", filter.priceMin);
  appendListFilter(params, "priceMax", filter.priceMax);
  appendListFilter(params, "atMode", filter.atMode, "all");
  appendListFilter(params, "atMin", filter.atMin);
  appendListFilter(params, "atMax", filter.atMax);
  appendListFilter(params, "sort", filter.sort);
  appendListFilter(params, "order", filter.order);
  appendListFilter(params, "limit", filter.limit);
  appendListFilter(params, "offset", filter.offset);
  const query = params.toString();
  return query === "" ? "" : `?${query}`;
}

/** GET /orders with server-side total. */
async function fetchOrdersPage(
  client: ApiClient,
  filter: OrderListFilters = {},
  signal?: AbortSignal,
): Promise<PagedResult<Order>> {
  const v = await client.request(
    `${client.baseUrl}/orders${orderListQuery(filter)}`,
    { signal },
  );
  const o = isObject(v) ? v : {};
  return {
    items: normalizeArray(pick(o, "orders", "Orders"), normalizeOrder),
    total: asInt(pick(o, "total", "Total")),
  };
}

/** GET /orders, newest first. */
async function fetchOrders(
  client: ApiClient,
  filter: OrdersFilter = {},
  signal?: AbortSignal,
): Promise<Order[]> {
  return (await fetchOrdersPage(client, filter, signal)).items;
}

/** GET /orders/{id}: the order plus its per-event signed timeline and
 *  trades. Signatures are sourced per event (each event carries its own signed
 *  flag and alg); there is no order-level approval envelope. */
async function fetchOrderDetail(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<OrderDetail> {
  const v = await client.request(`${client.baseUrl}/orders/${encode(id)}`, {
    signal,
  });
  const o = isObject(v) ? v : {};
  const detail: OrderDetail = {
    order: normalizeOrder(pick(o, "order", "Order")),
    events: normalizeArray(pick(o, "events", "Events"), normalizeOrderEvent),
    trades: normalizeArray(pick(o, "trades", "Trades"), normalizeTrade),
  };
  if (o.venueOrder !== undefined) {
    detail.venueOrder = normalizeVenueOrder(o.venueOrder);
  }
  if (o.review !== undefined) {
    detail.review = normalizeOrderReview(o.review);
  } else if (detail.order.status === "awaiting_review") {
    throw new ApiError(
      "waiting order has no review in the API response",
      "internal",
    );
  }
  return detail;
}

function normalizeReviewMark(mark: unknown): ReviewMark {
  if (!isObject(mark) || !isReviewMarkMode(mark.mode)) {
    throw new ApiError(
      "Invalid review rule mode in the API response",
      "internal",
    );
  }
  return { ...normalizeCheckReject(mark), mode: mark.mode };
}

function normalizeReviews(reviews: unknown): ReviewMark[] {
  // The wire omits reviews when there are no marks.
  if (reviews === undefined) {
    return [];
  }
  if (!Array.isArray(reviews)) {
    throw new ApiError("Invalid reviews in the API response", "internal");
  }
  return reviews.map(normalizeReviewMark);
}

function normalizeOrderReview(v: unknown): OrderReview {
  if (!isObject(v)) {
    throw new ApiError("order review was not a JSON object", "internal");
  }
  const lastConfirm = v.lastConfirm;
  const destination = v.destination;
  if (
    typeof v.held !== "boolean" ||
    !Array.isArray(v.marks) ||
    (lastConfirm !== null &&
      (!isObject(lastConfirm) ||
        lastConfirm.verdict !== "reject" ||
        !Array.isArray(lastConfirm.reasons) ||
        lastConfirm.reasons.length === 0))
  ) {
    throw new ApiError("Invalid order review in the API response", "internal");
  }
  const marks = v.marks.map(normalizeReviewMark);
  if (
    !marks.length ||
    v.held !== marks.every((mark) => mark.mode === "review_with_hold")
  ) {
    throw new ApiError("Invalid order review in the API response", "internal");
  }
  let storedDestination: OrderReview["destination"] = null;
  if (destination !== null) {
    if (!isObject(destination) || !isObject(destination.route)) {
      throw new ApiError(
        "Invalid review destination in the API response",
        "internal",
      );
    }
    storedDestination = {
      connection: requireStringField(
        destination,
        "review destination connection",
        "connection",
      ),
      venueAccount: requireStringField(
        destination,
        "review destination venueAccount",
        "venueAccount",
      ),
      route: destination.route,
    };
  }
  return {
    held: v.held,
    marks,
    lastConfirm:
      lastConfirm === null
        ? null
        : {
            verdict: "reject",
            reasons: normalizeReasons(lastConfirm.reasons),
            at: requireStringField(lastConfirm, "review lastConfirm at", "at"),
          },
    destination: storedDestination,
  };
}

// asNullableString maps an absent/null wire value to null and any string to
// itself, so a null canonicalApproval stays distinct from an empty-string one.
function asNullableString(v: unknown): string | null {
  return typeof v === "string" ? v : null;
}

function requireSigningText(value: unknown): string {
  if (typeof value !== "string" || value.trim() === "") {
    throw new ApiError("Missing signing data in the API response", "internal");
  }
  return value;
}

function normalizePublicKeyMaterial(v: unknown): PublicKeyMaterial {
  if (
    !isObject(v) ||
    v.alg !== "ed25519" ||
    (v.format !== "pem-pkcs8" &&
      v.format !== "openssh" &&
      v.format !== "raw-base64")
  ) {
    throw new ApiError("Invalid public key in the API response", "internal");
  }
  return {
    keyId: requireSigningText(v.keyId),
    alg: v.alg,
    format: v.format,
    key: requireSigningText(v.key),
  };
}

function normalizeSignedApprovalResponse(
  v: unknown,
): SignedApprovalResponse | null {
  if (!isObject(v)) {
    return null;
  }
  // The submitted event precedes the decision, so it carries no verdict.
  return v.verdict === ""
    ? signedApprovalWithVerdict(v, "")
    : normalizeSignedApproval(v);
}

function normalizeEventReproductionESign(
  v: unknown,
  attestation: EventAttestation | null,
): EventReproductionESign {
  // noESign is current configuration. The event may predate a change to it.
  if (
    !isObject(v) ||
    typeof v.noESign !== "boolean" ||
    typeof v.signed !== "boolean" ||
    typeof v.alg !== "string" ||
    v.alg !== (attestation?.alg ?? "") ||
    v.signed !== (attestation?.signed ?? false)
  ) {
    throw new ApiError(
      "Invalid event signing state in the API response",
      "internal",
    );
  }
  return { alg: v.alg, noESign: v.noESign, signed: v.signed };
}

function normalizeSubmitMode(v: unknown): SubmitMode {
  if (v === "immediate" || v === "hold") {
    return v;
  }
  throw new ApiError("Invalid submit mode in the API response", "internal");
}

function normalizeEventAttestation(v: unknown): EventAttestation | null {
  if (v === null) {
    return null;
  }
  if (
    !isObject(v) ||
    typeof v.signed !== "boolean" ||
    (v.alg !== "none" && v.alg !== "ed25519") ||
    v.signed !== (v.alg === "ed25519") ||
    (v.alg === "none" && v.keyId !== "")
  ) {
    throw new ApiError(
      "Invalid event attestation in the API response",
      "internal",
    );
  }
  return {
    signedEnvelope: requireStringField(v, "signedEnvelope", "signedEnvelope"),
    keyId: v.alg === "none" ? "" : requireSigningText(v.keyId),
    alg: v.alg,
    requestType: requireSigningText(v.requestType),
    mode: normalizeSubmitMode(v.mode),
    issuedAt: requireStringField(v, "issuedAt", "issuedAt"),
    signed: v.signed,
  };
}

function normalizeAttestationResult(v: unknown): AttestationResult | null {
  if (!isObject(v)) {
    return null;
  }
  return {
    outcome: asString(pick(v, "outcome", "Outcome")),
    fillQuantity: asString(
      pick(v, "fillQuantity", "FillQuantity", "fill_quantity"),
    ),
    fillPrice: asString(pick(v, "fillPrice", "FillPrice", "fill_price")),
    fillLockPrice: asString(
      pick(v, "fillLockPrice", "FillLockPrice", "fill_lock_price"),
    ),
    commission: normalizeCommissionOptional(
      pick(v, "commission", "Commission"),
    ),
    leavesQuantity: asString(
      pick(v, "leavesQuantity", "LeavesQuantity", "leaves_quantity"),
    ),
    orderStatus: asString(
      pick(v, "orderStatus", "OrderStatus", "order_status"),
    ),
    blocks: normalizeArray(
      pick(v, "blocks", "Blocks"),
      normalizeExecutionBlock,
    ),
  };
}

function normalizeEventReproductionRequest(
  v: unknown,
): EventReproductionRequest | null {
  if (!isObject(v)) {
    return null;
  }
  return {
    requestType: asString(
      pick(v, "requestType", "RequestType", "request_type"),
    ),
    orderId: asString(pick(v, "orderId")),
    eventId: asString(pick(v, "eventId")),
    instrument: asString(pick(v, "instrument", "Instrument")),
    side: asString(pick(v, "side", "Side")),
    quantity: asString(pick(v, "quantity", "Quantity")),
    amountKind: asString(pick(v, "amountKind", "AmountKind", "amount_kind")),
    orderType: asString(pick(v, "orderType", "OrderType", "order_type")),
    limitPrice: asString(pick(v, "limitPrice", "LimitPrice", "limit_price")),
    priceCurrency: asString(
      pick(v, "priceCurrency", "PriceCurrency", "price_currency"),
    ),
    accountId: asString(pick(v, "accountId", "AccountId", "account_id")),
    verdict: asString(pick(v, "verdict", "Verdict")),
    executionReport: normalizeExecutionReportRequestRecord(
      pick(v, "executionReport", "ExecutionReport", "execution_report"),
    ),
    result: normalizeAttestationResult(pick(v, "result", "Result")),
  };
}

function normalizeAttestationReceipt(v: Json) {
  const { signed, signedAttestation = "", attestationKeyId = "" } = v;
  if (
    typeof signed !== "boolean" ||
    typeof signedAttestation !== "string" ||
    typeof attestationKeyId !== "string" ||
    signed !== (attestationKeyId !== "") ||
    (signed && !signedAttestation)
  ) {
    throw new ApiError(
      "Invalid attestation receipt in the API response",
      "internal",
    );
  }
  return { signed, signedAttestation, attestationKeyId };
}

function normalizeExecutionReportResponse(v: unknown): ExecutionReportResult {
  if (
    !isObject(v) ||
    typeof v.id !== "string" ||
    v.id === "" ||
    !isObject(v.result) ||
    !Array.isArray(v.result.blocks) ||
    !Array.isArray(v.result.outcomes)
  ) {
    throw new ApiError(
      "Invalid execution report in the API response",
      "internal",
    );
  }
  return {
    id: v.id,
    blocks: v.result.blocks.map(normalizeExecutionBlock),
    outcomes: v.result.outcomes.map(normalizeExecutionOutcome),
    ...normalizeAttestationReceipt(v),
  };
}

function normalizeOrderMutationResponse(
  v: unknown,
): OrderMutationResponse | null {
  if (!isObject(v)) {
    return null;
  }
  return {
    ...(v.alertFailure !== undefined
      ? { alertFailure: normalizeAlertFailure(v.alertFailure) }
      : {}),
    order: normalizeOrder(pick(v, "order", "Order")),
    ...normalizeAttestationReceipt(v),
  };
}

function normalizeEventReproductionResponse(
  v: unknown,
): EventReproductionResponse | null {
  if (!isObject(v)) {
    return null;
  }
  return {
    submitResponse: normalizeSignedApprovalResponse(
      pick(v, "submitResponse", "SubmitResponse", "submit_response"),
    ),
    executionReport:
      v.executionReport == null
        ? null
        : normalizeExecutionReportResponse(v.executionReport),
    confirm: normalizeOrderMutationResponse(pick(v, "confirm", "Confirm")),
    cancel: normalizeOrderMutationResponse(pick(v, "cancel", "Cancel")),
    reviewConfirm:
      v.reviewConfirm == null ? null : normalizeReviewDecision(v.reviewConfirm),
    reviewForce:
      v.reviewForce == null ? null : normalizeReviewDecision(v.reviewForce),
    reviewCancel: normalizeOrderMutationResponse(v.reviewCancel),
  };
}

/** GET /orders/{id}/events/{eventId}/reproduction: the
 *  controller-facing per-event reproduction bundle. Officer signs every
 *  engine-processed request, so each attested event has its own bundle. Signed
 *  artifacts (signedEnvelope, canonicalApproval, signature, publicKey.key) are returned
 *  verbatim and are never re-serialized here. */
async function fetchEventReproduction(
  client: ApiClient,
  id: string,
  eventId: string,
  signal?: AbortSignal,
): Promise<EventReproduction> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/events/${encode(eventId)}/reproduction`,
    { signal },
  );
  if (!isObject(v)) {
    throw new ApiError(
      "Invalid event reproduction in the API response",
      "internal",
    );
  }
  const o = v;
  const attestation = normalizeEventAttestation(o.attestation);
  const eSign = normalizeEventReproductionESign(o.eSign, attestation);
  const publicKey =
    o.publicKey === null ? null : normalizePublicKeyMaterial(o.publicKey);
  if (
    publicKey &&
    (publicKey.keyId !== attestation?.keyId || publicKey.format !== "pem-pkcs8")
  ) {
    throw new ApiError(
      "Inconsistent event public key in the API response",
      "internal",
    );
  }
  return {
    requestType: asString(o.requestType),
    event: normalizeOrderEvent(o.event),
    attestation,
    request: normalizeEventReproductionRequest(pick(o, "request", "Request")),
    response: normalizeEventReproductionResponse(
      pick(o, "response", "Response"),
    ),
    canonicalApproval: asNullableString(
      pick(o, "canonicalApproval", "CanonicalApproval", "canonical_approval"),
    ),
    publicKey,
    eSign,
    signature: asString(pick(o, "signature", "Signature")),
    reason: asString(pick(o, "reason", "Reason")),
  };
}

/** GET /signing/keys/{keyId}/public?format= - resolve one key's public material
 *  by id (rotation-safe: not the active key). Only public material is returned. */
async function fetchPublicKeyById(
  client: ApiClient,
  keyId: string,
  format: SigningKeyFormat,
  signal?: AbortSignal,
): Promise<PublicKeyMaterial> {
  const v = await client.request(
    `${client.baseUrl}/signing/keys/${encode(keyId)}/public?format=${encode(format)}`,
    { signal },
  );
  const material = normalizePublicKeyMaterial(v);
  if (material.keyId !== keyId || material.format !== format) {
    throw new ApiError("Unexpected public key in the API response", "internal");
  }
  return material;
}

/** Empty commission members are equivalent to an omitted commission. */
export type ExecutionReportCommissionBody =
  | Commission
  | { amount?: ""; currency?: "" }
  | null;

export interface ExecutionReportBody {
  id?: string;
  /** A fill is allowed only for `filled` or `partially_filled`. */
  quantity?: string;
  price?: string;
  /** Caller-reported open base quantity. Required and non-empty for `filled`
   *  or `partially_filled`; otherwise optional. Officer records a supplied
   *  value verbatim on the order, in the report event, and in the attestation.
   *  Empty means absent. For quantity orders, the SDK receives the stored base
   *  reserve. For volume orders, it receives the quote budget left after
   *  recorded trades, capped by the stored base reserve at the lock price. */
  leavesQuantity?: string;
  lockPrice?: string;
  /** A null or empty pair means no commission. Otherwise amount and currency
   *  must both be non-empty. Commission does not change leaves requirements. */
  commission?: ExecutionReportCommissionBody;
  status: string;
  force?: boolean;
}

function balanceChanges(v: Json) {
  return {
    balanceDelta: requireStringField(v, "balanceDelta", "balanceDelta"),
    balanceResult: requireStringField(v, "balanceResult", "balanceResult"),
    heldDelta: requireStringField(v, "heldDelta", "heldDelta"),
    heldResult: requireStringField(v, "heldResult", "heldResult"),
    incomingDelta: requireStringField(v, "incomingDelta", "incomingDelta"),
    incomingResult: requireStringField(v, "incomingResult", "incomingResult"),
    ...(v.realizedPnlHaltReason !== undefined
      ? {
          realizedPnlHaltReason: requireStringField(
            v,
            "realizedPnlHaltReason",
            "realizedPnlHaltReason",
          ),
        }
      : {}),
    ...(v.averageEntryPrice !== undefined
      ? {
          averageEntryPrice: requireStringField(
            v,
            "averageEntryPrice",
            "averageEntryPrice",
          ),
        }
      : {}),
  };
}

function normalizeExecutionOutcome(v: unknown): ExecutionOutcome {
  if (!isObject(v)) {
    throw new ApiError(
      "Invalid execution outcome in the API response",
      "internal",
    );
  }
  return {
    asset: requireStringField(v, "asset", "asset"),
    ...balanceChanges(v),
    realizedPnlDelta: requireStringField(
      v,
      "realizedPnlDelta",
      "realizedPnlDelta",
    ),
    realizedPnlResult: requireStringField(
      v,
      "realizedPnlResult",
      "realizedPnlResult",
    ),
  };
}

/** POST /orders/{id}/execution-reports. Returns the recorded result,
 *  including any engine blocks and balance outcomes, plus the attestation that
 *  proves what Officer recorded for this report. */
async function submitExecutionReport(
  client: ApiClient,
  id: string,
  body: ExecutionReportBody,
): Promise<ExecutionReportResult> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/execution-reports`,
    {
      method: "POST",
      body,
    },
  );
  return normalizeExecutionReportResponse(v);
}

/** POST /orders/{id}/cancel body: optional caller-reported leaves recorded
 *  verbatim and an optional reason. For quantity orders, the SDK receives the
 *  stored base reserve. For volume orders, it receives the quote budget left
 *  after recorded trades, capped by the stored base reserve at the lock price.
 *  */
export interface CancelOrderBody {
  /** Caller-reported open base quantity. Officer records a supplied value
   *  verbatim on the order, in the report event, and in the attestation. Empty
   *  means absent. For quantity orders, the SDK receives the stored base
   *  reserve. For volume orders, it receives the quote budget left after
   *  recorded trades, capped by the stored base reserve at the lock price. */
  leavesQuantity?: string;
  reason?: string;
}

function orderMutationResponseOrThrow(v: unknown): OrderMutationResponse {
  const mutation = normalizeOrderMutationResponse(v);
  if (mutation !== null) {
    return mutation;
  }
  // A 2xx with a non-object body is a contract violation; fail loud rather than
  // fabricate a resolved order the caller would render as truth.
  throw new ApiError(
    "order mutation response was not a JSON object",
    "internal",
  );
}

/** POST /orders/{id}/confirm. Authorizes the shortcut from Officer's recorded
 *  signed hold approval and returns the order plus its attestation. */
async function confirmOrder(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<OrderMutationResponse> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/confirm`,
    { method: "POST", signal },
  );
  return orderMutationResponseOrThrow(v);
}

async function confirmOrderReview(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<ConfirmOrderReviewResponse> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/review/confirm`,
    { method: "POST", signal },
  );
  return normalizeConfirmOrderReviewResponse(v);
}

async function forceOrderReview(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<ConfirmOrderReviewResponse> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/review/force`,
    { method: "POST", signal },
  );
  return normalizeConfirmOrderReviewResponse(v);
}

function normalizeConfirmOrderReviewResponse(
  v: unknown,
): ConfirmOrderReviewResponse {
  if (!isObject(v)) {
    throw new ApiError(
      "review confirmation response was not a JSON object",
      "internal",
    );
  }
  const decision = normalizeReviewDecision(v.decision);
  const result: ConfirmOrderReviewResponse = {
    order: normalizeOrder(v.order),
    decision,
    ...(v.alertFailure !== undefined
      ? { alertFailure: normalizeAlertFailure(v.alertFailure) }
      : {}),
  };
  if (v.venueSend !== undefined) {
    if (decision.verdict !== "accept") {
      throw new ApiError(
        "venueSend requires an accepted review decision in the API response",
        "internal",
      );
    }
    result.venueSend = normalizeVenueSendOutcome(v.venueSend);
  }
  return result;
}

function normalizeReviewDecision(
  decision: unknown,
): ConfirmOrderReviewResponse["decision"] {
  if (!isObject(decision)) {
    throw new ApiError(
      "review confirmation decision is missing or not an object in the API response",
      "internal",
    );
  }
  if (decision.verdict !== "accept" && decision.verdict !== "reject") {
    throw new ApiError(
      "Invalid review decision verdict in the API response",
      "internal",
    );
  }
  const reasons = normalizeReasons(decision.reasons);
  requireDecisionDetails(decision.verdict, [], reasons);
  const keyId = requireStringField(decision, "keyId", "keyId");
  if (
    typeof decision.signed !== "boolean" ||
    decision.signed !== (keyId !== "")
  ) {
    throw new ApiError(
      "Inconsistent review signature in the API response",
      "internal",
    );
  }
  return {
    verdict: decision.verdict,
    reasons,
    signedApproval: requireSigningText(decision.signedApproval),
    keyId,
    signed: decision.signed,
  };
}

async function cancelOrderReview(
  client: ApiClient,
  id: string,
  signal?: AbortSignal,
): Promise<OrderMutationResponse> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/review/cancel`,
    { method: "POST", signal },
  );
  return orderMutationResponseOrThrow(v);
}

/** POST /orders/{id}/cancel. Authorizes the shortcut from Officer's recorded
 *  signed hold approval and records the untouched-order cancellation. */
async function cancelOrder(
  client: ApiClient,
  id: string,
  body: CancelOrderBody,
  signal?: AbortSignal,
): Promise<OrderMutationResponse> {
  const v = await client.request(
    `${client.baseUrl}/orders/${encode(id)}/cancel`,
    { method: "POST", body, signal },
  );
  return orderMutationResponseOrThrow(v);
}

export interface TradesFilter extends PageRequest {
  id?: string;
  account?: string;
  baseAsset?: string;
  quoteAsset?: string;
  side?: "all" | Order["side"];
  source?: string;
  /** REST venue value: `any`, `none`, or `connection:<id>`. */
  venue?: string;
  atMode?: string;
  atMin?: string;
  atMax?: string;
  quantityMode?: RangeFilterMode;
  quantityMin?: string;
  quantityMax?: string;
  priceMode?: RangeFilterMode;
  priceMin?: string;
  priceMax?: string;
  lockPriceMode?: RangeFilterMode;
  lockPriceMin?: string;
  lockPriceMax?: string;
  sort?: string;
  order?: SortOrder;
}

function tradeListQuery(filter: TradesFilter = {}): string {
  const params = new URLSearchParams();
  appendListFilter(params, "id", filter.id);
  appendListFilter(params, "account", filter.account);
  appendListFilter(params, "baseAsset", filter.baseAsset);
  appendListFilter(params, "quoteAsset", filter.quoteAsset);
  appendListFilter(params, "side", filter.side, "all");
  appendListFilter(params, "source", filter.source);
  appendListFilter(params, "venue", filter.venue);
  appendListFilter(params, "atMode", filter.atMode, "all");
  appendListFilter(params, "atMin", filter.atMin);
  appendListFilter(params, "atMax", filter.atMax);
  appendListFilter(params, "quantityMode", filter.quantityMode, "all");
  appendListFilter(params, "quantityMin", filter.quantityMin);
  appendListFilter(params, "quantityMax", filter.quantityMax);
  appendListFilter(params, "priceMode", filter.priceMode, "all");
  appendListFilter(params, "priceMin", filter.priceMin);
  appendListFilter(params, "priceMax", filter.priceMax);
  appendListFilter(params, "lockPriceMode", filter.lockPriceMode, "all");
  appendListFilter(params, "lockPriceMin", filter.lockPriceMin);
  appendListFilter(params, "lockPriceMax", filter.lockPriceMax);
  appendPagedListParams(params, filter);
  return params.size > 0 ? `?${params.toString()}` : "";
}

/** GET /trades with server-side total and offset paging. */
async function fetchTradesPage(
  client: ApiClient,
  filter: TradesFilter = {},
  signal?: AbortSignal,
): Promise<PagedResult<Trade>> {
  const v = await client.request(
    `${client.baseUrl}/trades${tradeListQuery(filter)}`,
    { signal },
  );
  const o = isObject(v) ? v : {};
  return normalizePagedResult(o, "trades", "Trades", normalizeTrade);
}

/** GET /trades, newest first. */
async function fetchTrades(
  client: ApiClient,
  filter: TradesFilter = {},
  signal?: AbortSignal,
): Promise<Trade[]> {
  const page = await fetchTradesPage(client, filter, signal);
  return page.items;
}

// --- Limits / Policies ---

/** GET /limits: the unified, paged policy list, with server-side total. Rows
 *  arrive as typed policyDTOs and are flattened into the UI's `Limit` model. */
async function fetchPoliciesPage(
  client: ApiClient,
  input?: PolicyListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<PagedResult<Limit>> {
  const filters = listFiltersFromArg(input);
  const v = await client.request(
    `${client.baseUrl}/limits${policyListQuery(filters)}`,
    {
      signal: signalFromListArg(input, signal),
    },
  );
  const o = isObject(v) ? v : {};
  return {
    items: normalizeArray(pick(o, "policies", "Policies"), (row) =>
      policyToLimit(normalizePolicy(row)),
    ),
    total: asInt(pick(o, "total", "Total")),
  };
}

/** GET /limits: the unified, paged policy list. */
async function fetchLimits(
  client: ApiClient,
  input?: PolicyListFilters | AbortSignal,
  signal?: AbortSignal,
): Promise<Limit[]> {
  return (await fetchPoliciesPage(client, input, signal)).items;
}

async function writeLimit(
  client: ApiClient,
  method: "POST" | "PUT",
  limit: Limit,
  missingAccount: MissingAccountPolicy,
  missingAsset: MissingAssetPolicy,
): Promise<Limit> {
  const { path, body } = limitEndpointBody(
    client,
    limit,
    missingAccount,
    missingAsset,
  );
  const v = await client.request(path, { method, body });
  return normalizePutLimitResponse(limit.policy, v);
}

/** POST /limits/{policy}: add a typed barrier at an unused key. */
async function addLimit(
  client: ApiClient,
  limit: Limit,
  missingAccount: MissingAccountPolicy,
  missingAsset: MissingAssetPolicy,
): Promise<Limit> {
  if (limit.policy === "spot_funds_limit_mode") {
    throw new ApiError(
      "Spot Funds limit mode has no add operation; change it with putLimit.",
      "validation",
      400,
    );
  }
  return writeLimit(client, "POST", limit, missingAccount, missingAsset);
}

/** PUT /limits/{policy}: upsert a typed barrier. */
function putLimit(
  client: ApiClient,
  limit: Limit,
  missingAccount: MissingAccountPolicy,
  missingAsset: MissingAssetPolicy,
): Promise<Limit> {
  return writeLimit(client, "PUT", limit, missingAccount, missingAsset);
}

/** DELETE /limits identified by its target tuple. */
async function deleteLimit(
  client: ApiClient,
  target: LimitTarget,
): Promise<void> {
  const params = new URLSearchParams({
    policy: target.policy,
    scope: target.scope,
  });
  if (limitPolicyHasMode(target.policy)) {
    if (!isRuleMode(target.mode)) {
      throw new ApiError(
        "Limit delete target rule mode is missing or unknown",
        "validation",
      );
    }
    params.set("mode", target.mode);
  }
  if (target.account) {
    params.set("account", target.account);
  }
  if (target.accountGroup) {
    params.set("accountGroup", target.accountGroup);
  }
  if (target.asset) {
    params.set("asset", target.asset);
  }
  await client.request(`${client.baseUrl}/limits?${params.toString()}`, {
    method: "DELETE",
  });
}

// --- Audit ---

export interface AuditFilter extends PageRequest {
  id?: string;
  account?: string;
  accountMatch?: TextMatchMode;
  asset?: string;
  /** Exact account group code; selects a group's rows by identity. */
  group?: string;
  actor?: string;
  actorMatch?: TextMatchMode;
  source?: string;
  /** Action types to include. Undefined lets `category` select the action
   *  predicate; an empty array selects nothing. */
  actions?: string[];
  category?: string;
  atMode?: string;
  atMin?: string;
  atMax?: string;
}

// --- MCP access ---

function normalizeMcpCommand(v: unknown): McpCommand {
  const o = isObject(v) ? v : {};
  return {
    name: asString(pick(o, "name", "Name")),
    title: asString(pick(o, "title", "Title")),
    agentDescription: asString(
      pick(o, "agentDescription", "AgentDescription", "agent_description"),
    ),
    mutating: requireBooleanField(o, "mutating"),
    protective: requireBooleanField(o, "protective"),
    implemented: requireBooleanField(o, "implemented"),
    enabled: requireBooleanField(o, "enabled"),
  };
}

/** GET /mcp-access - returns the full MCP command catalogue. */
async function getMcpCommands(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<McpCommand[]> {
  const v = await client.request(`${client.baseUrl}/mcp-access`, { signal });
  const o = isObject(v) ? v : {};
  return normalizeArray(pick(o, "commands", "Commands"), normalizeMcpCommand);
}

/** PUT /mcp-access/{command} - enable or disable one MCP command. */
async function setMcpCommand(
  client: ApiClient,
  name: string,
  enabled: boolean,
): Promise<McpCommand> {
  const v = await client.request(
    `${client.baseUrl}/mcp-access/${encode(name)}`,
    {
      method: "PUT",
      body: { enabled },
    },
  );
  const o = isObject(v) ? v : {};
  return normalizeMcpCommand(pick(o, "command", "Command"));
}

// --- Audit ---

function auditListQuery(filter: AuditFilter = {}): string {
  const params = new URLSearchParams();
  appendListFilter(params, "id", filter.id);
  appendListFilter(params, "account", filter.account);
  appendListFilter(params, "asset", filter.asset);
  appendListFilter(params, "group", filter.group);
  appendListFilter(params, "actor", filter.actor);
  appendListFilter(params, "actorMatch", filter.actorMatch, "contains");
  appendListFilter(params, "source", filter.source);
  appendListFilter(params, "category", filter.category);
  appendListFilter(params, "atMode", filter.atMode, "all");
  appendListFilter(params, "atMin", filter.atMin);
  appendListFilter(params, "atMax", filter.atMax);
  if (filter.actions && filter.actions.length > 0) {
    params.set("actions", filter.actions.join(","));
  }
  appendPagedListParams(params, filter);
  return params.size > 0 ? `?${params.toString()}` : "";
}

/** GET /audit with server-side total and offset paging. */
async function fetchAuditPage(
  client: ApiClient,
  filter: AuditFilter = {},
  signal?: AbortSignal,
): Promise<PagedResult<AuditEntry>> {
  // An empty action selection matches nothing; skip the round-trip.
  if (filter.actions && filter.actions.length === 0) {
    return { items: [], total: 0 };
  }
  const v = await client.request(
    `${client.baseUrl}/audit${auditListQuery(filter)}`,
    { signal },
  );
  const o = isObject(v) ? v : {};
  return normalizePagedResult(o, "entries", "Entries", normalizeAudit);
}

/** GET /audit, newest first; the backend caps the limit at 1000. */
async function fetchAudit(
  client: ApiClient,
  limitOrFilter: number | AuditFilter,
  signal?: AbortSignal,
): Promise<AuditEntry[]> {
  const page = await fetchAuditPage(
    client,
    typeof limitOrFilter === "number"
      ? { limit: limitOrFilter }
      : limitOrFilter,
    signal,
  );
  return page.items;
}

function normalizeAuditActionGroup(v: unknown): AuditActionGroup {
  const o = isObject(v) ? v : {};
  return {
    category: asString(pick(o, "category", "Category")),
    actions: normalizeArray(pick(o, "actions", "Actions"), asString),
  };
}

/** GET /audit/actions - the audit action catalogue, grouped by category
 *  (control first, canonical order). */
async function fetchAuditActions(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<AuditActionGroup[]> {
  const v = await client.request(`${client.baseUrl}/audit/actions`, { signal });
  const o = isObject(v) ? v : {};
  return normalizeArray(pick(o, "groups", "Groups"), normalizeAuditActionGroup);
}

// --- Signing keys ---

function normalizeSigningKey(v: unknown): SigningKey {
  if (!isObject(v) || v.alg !== "ed25519" || typeof v.active !== "boolean") {
    throw new ApiError("Invalid signing key in the API response", "internal");
  }
  return {
    keyId: requireSigningText(v.keyId),
    alg: v.alg,
    fingerprint: requireSigningText(v.fingerprint),
    createdAt: requireSigningText(v.createdAt),
    active: v.active,
  };
}

export function normalizeSigningKeysStatus(v: unknown): SigningKeysStatus {
  if (
    !isObject(v) ||
    !Array.isArray(v.keys) ||
    !isObject(v.config) ||
    typeof v.config.noESign !== "boolean"
  ) {
    throw new ApiError(
      "Invalid signing configuration in the API response",
      "internal",
    );
  }
  const keys = v.keys.map(normalizeSigningKey);
  if (
    keys.filter((key) => key.active).length > 1 ||
    new Set(keys.map((key) => key.keyId)).size !== keys.length
  ) {
    throw new ApiError(
      "Ambiguous signing keys in the API response",
      "internal",
    );
  }
  return { keys, eSignEnabled: !v.config.noESign };
}

function normalizeSigningKeyResult(v: unknown): SigningKeyResult {
  const key = normalizeSigningKey(isObject(v) ? v.key : undefined);
  if (!key.active) {
    throw new ApiError("New signing key is inactive", "internal");
  }
  return { key };
}

/** GET /signing/keys - list all keys (including inactive) + global config. */
async function fetchSigningKeys(
  client: ApiClient,
  signal?: AbortSignal,
): Promise<SigningKeysStatus> {
  const [keysV, cfgV] = await Promise.all([
    client.request(`${client.baseUrl}/signing/keys`, { signal }),
    client.request(`${client.baseUrl}/signing/config`, { signal }),
  ]);
  return normalizeSigningKeysStatus({
    keys: isObject(keysV) ? keysV.keys : undefined,
    config: cfgV,
  });
}

/** POST /signing/keys/generate - create a new Ed25519 key pair. */
async function generateSigningKey(
  client: ApiClient,
): Promise<SigningKeyResult> {
  const v = await client.request(`${client.baseUrl}/signing/keys/generate`, {
    method: "POST",
  });
  return normalizeSigningKeyResult(v);
}

/** POST /signing/keys/import - import a BYOK private key. */
async function importSigningKey(
  client: ApiClient,
  key: string,
  format: SigningKeyFormat,
): Promise<SigningKeyResult> {
  const v = await client.request(`${client.baseUrl}/signing/keys/import`, {
    method: "POST",
    body: { key, format },
  });
  return normalizeSigningKeyResult(v);
}

/** GET /signing/keys/active/public?format= - export the active public key. */
async function exportPublicKey(
  client: ApiClient,
  format: SigningKeyFormat,
  signal?: AbortSignal,
): Promise<string> {
  const v = await client.request(
    `${client.baseUrl}/signing/keys/active/public?format=${encode(format)}`,
    { signal },
  );
  return requireSigningText(isObject(v) ? v.publicKey : undefined);
}

/** PUT /signing/config - toggle the global eSign flag. */
async function setESignEnabled(
  client: ApiClient,
  enabled: boolean,
): Promise<void> {
  await client.request(`${client.baseUrl}/signing/config`, {
    method: "PUT",
    body: { noESign: !enabled },
  });
}

/** Build the Pit Officer endpoint surface over an injected transport client. */
export function createOfficerApi(client: ApiClient) {
  const bind = <Args extends unknown[], Result>(
    fn: (client: ApiClient, ...args: Args) => Result,
  ) => {
    return (...args: Args) => fn(client, ...args);
  };

  return {
    fetchStatus: bind(fetchStatus),
    fetchHealth: bind(fetchHealth),
    fetchOverview: bind(fetchOverview),
    fetchTrading: bind(fetchTrading),
    createTradingConnection: bind(createTradingConnection),
    updateTradingConnectionSettings: bind(updateTradingConnectionSettings),
    fetchTestExecutionPolicy: bind(fetchTestExecutionPolicy),
    updateTestExecutionPolicy: bind(updateTestExecutionPolicy),
    setTradingConnectionEnabled: bind(setTradingConnectionEnabled),
    checkTradingConnection: bind(checkTradingConnection),
    upsertTradingInstrument: bind(upsertTradingInstrument),
    deleteTradingInstrument: bind(deleteTradingInstrument),
    deleteTradingConnection: bind(deleteTradingConnection),
    verifyTradingSymbol: bind(verifyTradingSymbol),
    searchTradingSymbols: bind(searchTradingSymbols),
    grantTradingAccess: bind(grantTradingAccess),
    revokeTradingAccess: bind(revokeTradingAccess),
    setTradingFeeAccount: bind(setTradingFeeAccount),
    clearTradingFeeAccount: bind(clearTradingFeeAccount),
    fetchTradingDestinations: bind(fetchTradingDestinations),
    fetchMarketData: bind(fetchMarketData),
    createMarketDataInstance: bind(createMarketDataInstance),
    updateMarketDataInstanceSettings: bind(updateMarketDataInstanceSettings),
    setMarketDataInstanceEnabled: bind(setMarketDataInstanceEnabled),
    deleteMarketDataInstance: bind(deleteMarketDataInstance),
    upsertMarketDataInstrument: bind(upsertMarketDataInstrument),
    setMarketDataInstrumentEnabled: bind(setMarketDataInstrumentEnabled),
    deleteMarketDataInstrument: bind(deleteMarketDataInstrument),
    restartMarketData: bind(restartMarketData),
    verifyMarketDataSymbol: bind(verifyMarketDataSymbol),
    searchMarketDataSymbols: bind(searchMarketDataSymbols),
    fetchServiceInfo: bind(fetchServiceInfo),
    fetchCredentialStorage: bind(fetchCredentialStorage),
    fetchServiceLogs: bind(fetchServiceLogs),
    restartService: bind(restartService),
    stopService: bind(stopService),
    exportBusinessCsv: bind(exportBusinessCsv),
    exportBackup: bind(exportBackup),
    restoreBackup: bind(restoreBackup),
    resetDatabase: bind(resetDatabase),
    listPreMigrationBackups: bind(listPreMigrationBackups),
    downloadPreMigrationBackup: bind(downloadPreMigrationBackup),
    deletePreMigrationBackup: bind(deletePreMigrationBackup),
    fetchAccountsPage: bind(fetchAccountsPage),
    fetchAccounts: bind(fetchAccounts),
    createAccount: bind(createAccount),
    updateAccount: bind(updateAccount),
    deleteAccount: bind(deleteAccount),
    fetchAccountState: bind(fetchAccountState),
    blockAccount: bind(blockAccount),
    unblockAccount: bind(unblockAccount),
    setAccountGroup: bind(setAccountGroup),
    setAccountCurrency: bind(setAccountCurrency),
    setAccountNotes: bind(setAccountNotes),
    fetchGroupsPage: bind(fetchGroupsPage),
    fetchGroups: bind(fetchGroups),
    createGroup: bind(createGroup),
    updateGroup: bind(updateGroup),
    fetchGroupState: bind(fetchGroupState),
    setGroupCurrency: bind(setGroupCurrency),
    setDefaultGroupCurrency: bind(setDefaultGroupCurrency),
    setGroupNotes: bind(setGroupNotes),
    blockGroup: bind(blockGroup),
    unblockGroup: bind(unblockGroup),
    deleteGroup: bind(deleteGroup),
    fetchAssetsPage: bind(fetchAssetsPage),
    fetchAssets: bind(fetchAssets),
    createAsset: bind(createAsset),
    updateAsset: bind(updateAsset),
    deleteAsset: bind(deleteAsset),
    fetchAssetClassesPage: bind(fetchAssetClassesPage),
    fetchAssetClasses: bind(fetchAssetClasses),
    createAssetClass: bind(createAssetClass),
    updateAssetClass: bind(updateAssetClass),
    deleteAssetClass: bind(deleteAssetClass),
    fetchBalancesPage: bind(fetchBalancesPage),
    fetchBalances: bind(fetchBalances),
    setBalanceRealizedPnl: bind(setBalanceRealizedPnl),
    createAdjustment: bind(createAdjustment),
    fetchAccountAdjustments: bind(fetchAccountAdjustments),
    fetchAdjustmentsPage: bind(fetchAdjustmentsPage),
    fetchAdjustments: bind(fetchAdjustments),
    submitOrder: bind(submitOrder),
    sendPaperOrder: bind(sendPaperOrder),
    sendLiveOrder: bind(sendLiveOrder),
    checkOrder: bind(checkOrder),
    fetchOrdersPage: bind(fetchOrdersPage),
    fetchOrders: bind(fetchOrders),
    fetchOrderDetail: bind(fetchOrderDetail),
    fetchEventReproduction: bind(fetchEventReproduction),
    submitExecutionReport: bind(submitExecutionReport),
    confirmOrder: bind(confirmOrder),
    confirmOrderReview: bind(confirmOrderReview),
    forceOrderReview: bind(forceOrderReview),
    cancelOrderReview: bind(cancelOrderReview),
    cancelOrder: bind(cancelOrder),
    fetchTradesPage: bind(fetchTradesPage),
    fetchTrades: bind(fetchTrades),
    fetchPoliciesPage: bind(fetchPoliciesPage),
    fetchLimits: bind(fetchLimits),
    addLimit: bind(addLimit),
    putLimit: bind(putLimit),
    deleteLimit: bind(deleteLimit),
    getMcpCommands: bind(getMcpCommands),
    setMcpCommand: bind(setMcpCommand),
    fetchAuditPage: bind(fetchAuditPage),
    fetchAudit: bind(fetchAudit),
    fetchAuditActions: bind(fetchAuditActions),
    fetchSigningKeys: bind(fetchSigningKeys),
    generateSigningKey: bind(generateSigningKey),
    importSigningKey: bind(importSigningKey),
    exportPublicKey: bind(exportPublicKey),
    fetchPublicKeyById: bind(fetchPublicKeyById),
    setESignEnabled: bind(setESignEnabled),
  } as const;
}

/** Same-origin log download URL for a host-provided API base URL. */
export function serviceLogsDownloadUrl(baseUrl: string): string {
  return `${baseUrl}/service/logs/download`;
}

export type OfficerApi = ReturnType<typeof createOfficerApi>;
