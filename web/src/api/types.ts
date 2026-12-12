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

// Normalized view of the control-plane types. The raw wire shape is normalized
// in api/client.ts so the UI does not depend on the JSON casing the Go handler
// emits.

import type {
  AdjustmentType,
  ReviewMarkMode,
  RuleMode,
  SpotFundsLimitMode,
} from "../framework/registries/vocabulary";

// --- Legacy types (status/health endpoint, kept for backward compatibility) ---

/** Health of a single node's engine adapter (mirrors engine.Health in Go). */
export interface EngineHealth {
  version: string;
  buildProfile: string;
  running: boolean;
}

/** Health of a single node's store (mirrors store.StoreHealth in Go). */
export interface StoreHealth {
  path: string;
  schemaVersion: number;
  reachable: boolean;
}

/** Health of the service's node (mirrors node.Health in Go). */
export interface NodeHealth {
  engine: EngineHealth;
  store: StoreHealth;
}

/** Service status (mirrors backend.Status in Go). */
export interface Status {
  node: NodeHealth;
  healthy: boolean;
}

/** Liveness response from GET /health. */
export interface Health {
  ok: boolean;
}

// --- Accounts ---

/** Tier an account's effective block came from. */
export type AccountBlockSource = "none" | "account" | "group";

/** An operator account (mirrors the accountDTO wire shape). */
export interface Account {
  status: "active" | "archived";
  code: string;
  title: string;
  currency?: string;
  effectiveCurrency?: string;
  currencyOrigin?: string;
  currencyCascade?: {
    account: string;
    group: string;
    default: string;
  };
  /**
   * Effective account or group block, independent of archive status.
   */
  blocked: boolean;
  /** Effective reason: the account's own when it is blocked, else its group's. */
  blockReason: string;
  /** Tier that produced the effective block. */
  blockSource: AccountBlockSource;
  /** The account's own latched block, independent of its group's. */
  accountBlocked: boolean;
  accountBlockReason: string;
  /** The block of the group the account currently belongs to. */
  groupBlocked: boolean;
  groupBlockReason: string;
  group: string;
  notes: string;
  pnl?: string;
  pnlHaltReason: string;
  /** Number of stored position rows, available on list rows only. */
  positionCount?: number;
  /**
   * Access to at least one trading connection, the account's own or its
   * group's, on GET /accounts list rows only.
   */
  venueAccess?: boolean;
}

/** Text pattern anchoring used by account/group list filters. */
export type TextMatchMode = "contains" | "starts_with" | "ends_with" | "exact";

/** Blocked-state account/group list filter. */
export type StatusListFilter = "all" | "active" | "blocked";

/** Aggregate count list filter. */
export type CountListFilter = "all" | "has" | "none";

/** Numeric position-count filter mode. */
export type PositionCountFilterMode =
  | "all"
  | "eq"
  | "neq"
  | "gt"
  | "gte"
  | "lt"
  | "lte"
  | "greater_than"
  | "less_than"
  | "between";

/** Sort direction accepted by list endpoints. */
export type SortOrder = "asc" | "desc";

/** Server-side page request. */
export interface PageRequest {
  limit?: number;
  offset?: number;
}

/** Server-side sort request. */
export interface SortSpec {
  sort?: string;
  order?: SortOrder;
}

/** Paged list response with total count before limit/offset. */
export interface PagedResult<T> {
  items: T[];
  total: number;
}

/** Filter options accepted by GET /accounts. */
export interface AccountListFilters extends PageRequest, SortSpec {
  code?: string;
  codeMatch?: TextMatchMode;
  status?: StatusListFilter;
  positionCountMode?: PositionCountFilterMode;
  positionCountMin?: string;
  positionCountMax?: string;
  blockReason?: string;
  blockReasonMatch?: TextMatchMode;
  /** Exact group selection (empty string = accounts with no group). */
  group?: string;
  /** REST venue value: `any`, `none`, or `connection:<id>`. */
  venue?: string;
}

// --- Assets ---

/** A tradable asset registered in the control plane (mirrors the assetDTO wire
 *  shape). */
export interface Asset {
  code: string;
  title: string;
  assetClass: string;
}

/** Filter options accepted by GET /assets. */
export interface AssetListFilters extends PageRequest, SortSpec {
  code?: string;
  codeMatch?: TextMatchMode;
  class?: string;
  classMatch?: TextMatchMode;
}

/** An asset class entry from the class dictionary (mirrors the assetClassDTO
 *  wire shape). */
export interface AssetClass {
  code: string;
  title: string;
  notes: string;
  assetCount: number;
}

/** Filter options accepted by GET /asset-classes. */
export interface AssetClassListFilters extends PageRequest, SortSpec {
  code?: string;
  codeMatch?: TextMatchMode;
  notes?: string;
  notesMatch?: TextMatchMode;
}

// --- Groups ---

/** An account group (mirrors the groupDTO wire shape). */
export interface Group {
  code: string;
  title: string;
  currency?: string;
  notes: string;
  blocked: boolean;
  blockReason: string;
  /** Member count on list rows and group detail responses. */
  accountCount?: number;
  /** Number of stored position rows, available on list rows only. */
  positionCount?: number;
  /**
   * Access of the group itself to at least one trading connection, on
   * GET /groups list rows only.
   */
  venueAccess?: boolean;
}

/** Filter options accepted by GET /groups. */
export interface GroupListFilters extends PageRequest, SortSpec {
  code?: string;
  codeMatch?: TextMatchMode;
  status?: StatusListFilter;
  positionCountMode?: PositionCountFilterMode;
  positionCountMin?: string;
  positionCountMax?: string;
  accountCountMode?: PositionCountFilterMode;
  accountCountMin?: string;
  accountCountMax?: string;
  notes?: string;
  notesMatch?: TextMatchMode;
  blockReason?: string;
  blockReasonMatch?: TextMatchMode;
  /** REST venue value: `any`, `none`, or `connection:<id>`. */
  venue?: string;
}

// --- Limits / Policies ---

/** Typed wire shape for a rate-limit barrier. */
export interface RateLimit {
  mode: RuleMode;
  scope: string;
  account: string;
  asset: string;
  windowMs: number;
  maxOrders: number;
}

/** Typed wire shape for an order-size barrier. */
export interface OrderSizeLimit {
  mode: RuleMode;
  scope: string;
  account: string;
  asset: string;
  maxQuantity: string;
  maxNotional: string;
}

/** Typed wire shape for a self-computed SpotFunds P&L-bounds barrier. */
export interface SpotFundsPnlBoundsLimit {
  mode: RuleMode;
  scope: string;
  account: string;
  accountGroup: string;
  currency: string;
  lowerBound: string;
  upperBound: string;
}

/** Stored position ceilings for one account and asset, as exact decimals; an
 *  unset ceiling is empty. */
export interface PositionLimit {
  mode: RuleMode;
  scope: string;
  account: string;
  asset: string;
  maxPosition: string;
  maxShort: string;
}

/** Per-policy typed limits returned by the account-state and limit-list APIs.
 *  The Spot Funds P&L bounds are listed per axis: realized, unrealized, total. */
export interface AccountLimits {
  rateLimits: RateLimit[];
  orderSizeLimits: OrderSizeLimit[];
  positionLimits: PositionLimit[];
  spotFundsPnlBoundsLimits: SpotFundsPnlBoundsLimit[];
  spotFundsUnrealizedPnlBoundsLimits: SpotFundsPnlBoundsLimit[];
  spotFundsTotalPnlBoundsLimits: SpotFundsPnlBoundsLimit[];
}

/** All axes identifying a barrier; absent string axes are empty and mode is
 *  null for policies without a mode axis. */
export interface LimitTarget {
  mode: RuleMode | null;
  policy: string;
  scope: string;
  account: string;
  accountGroup: string;
  asset: string;
}

/** One risk-limit barrier in the UI's flat policy/value model. Values is an
 *  ordered kind -> value map.
 */
export interface Limit extends LimitTarget {
  values: Record<string, string>;
}

/** Discriminant of a policy row returned by the unified GET /limits list. */
export type PolicyKind =
  | "rate_limit"
  | "order_size_limit"
  | "position_limit"
  | "spot_funds_pnl_bounds_kill_switch"
  | "spot_funds_unrealized_pnl_bounds_kill_switch"
  | "spot_funds_total_pnl_bounds_kill_switch"
  | "spot_funds_limit_mode";

/** Rate-limit barrier values (window in ms, integer order cap). */
export interface PolicyRateValues {
  windowMs: number;
  maxOrders: number;
}

/** Order-size barrier values as exact decimal strings (empty when unset). */
export interface PolicyOrderSizeValues {
  maxQuantity: string;
  maxNotional: string;
}

/** P&L-bounds values: an asset code and optional exact decimal bounds. */
export interface PolicyPnlBoundsValues {
  currency: string;
  lowerBound: string;
  upperBound: string;
}

/** Funds-check mode of the Officer-level spot_funds_limit_mode policy. */
export interface PolicySpotFundsLimitModeValues {
  mode: SpotFundsLimitMode;
}

/** Exact position ceilings in a policy-list row; an unset one is empty. */
export interface PolicyPositionValues {
  maxPosition: string;
  maxShort: string;
}

/** Discriminated value carrier: exactly one member is present per `kind`. */
export interface PolicyValues {
  rate?: PolicyRateValues;
  orderSize?: PolicyOrderSizeValues;
  position?: PolicyPositionValues;
  spotFundsPnlBounds?: PolicyPnlBoundsValues;
  spotFundsLimitMode?: PolicySpotFundsLimitModeValues;
}

/** One policy row from the unified, paged GET /limits list (the policyDTO wire
 *  shape). The `kind` selects which member of `values` is populated. */
export interface Policy {
  mode: RuleMode | null;
  kind: PolicyKind;
  scope: string;
  account: string;
  accountGroup: string;
  asset: string;
  values: PolicyValues;
}

/** Policy-kind selector accepted by the GET /limits `policy` query param. */
export type PolicyFilter =
  | "all"
  | "rate"
  | "order_size"
  | "position"
  | "spot_funds_pnl_bounds"
  | "spot_funds_unrealized_pnl_bounds"
  | "spot_funds_total_pnl_bounds"
  | "spot_funds_limit_mode";

/** Filter options accepted by the unified, paged GET /limits list. */
export interface PolicyListFilters extends PageRequest, SortSpec {
  mode?: RuleMode;
  account?: string;
  accountGroup?: string;
  asset?: string;
  policy?: PolicyFilter;
}

// --- Balances ---

/** Adjustment amount mode. */
export type AdjustmentMode = "absolute" | "delta";

/** An amount field in an adjustment request/response. */
export interface AdjustmentAmount {
  mode: AdjustmentMode;
  value: string;
}

/** Bound pair (lower/upper, each optional). */
export interface BoundsPair {
  lower?: string;
  upper?: string;
}

/** Spot-funds balance for one (account, asset) pair. `available`, `held` and
 *  `incoming` are quantities of `asset`; `averageEntryPrice` and `realizedPnl`
 *  are denominated in `accountCurrency` instead. */
export interface Balance {
  /** Short-sale proceeds received in the named currency, kept apart from free
   *  money. `costBasis` is their signed cost in `accountCurrency`; empty means
   *  unknown, and "0" is a known zero. */
  shortProceeds: { currency: string; amount: string; costBasis: string }[];
  account: string;
  asset: string;
  available: string;
  held: string;
  incoming: string;
  averageEntryPrice: string;
  realizedPnl: string;
  realizedPnlHaltReason: string;
  /** Unrealized P&L in `accountCurrency`, calculated by the server when the
   *  list is read. The snapshot is never stored. On a balance list row, both
   *  unrealized P&L fields are empty for a non-position and exactly one is
   *  set for a position. */
  unrealizedPnl: string;
  /** Why the server could not calculate `unrealizedPnl`. */
  unrealizedPnlHaltReason: string;
  /** The assets without a quote to `accountCurrency`: the row's own asset, then
   *  the currencies of its proceeds. Filled only by the `missing_fx` halt. */
  unrealizedPnlMissingQuotes: string[];
  /** Asset code denominating `averageEntryPrice` and `realizedPnl`: the
   *  account's effective currency. One (account, asset) slot merges fills
   *  against every quote asset the asset trades against, so a single fill's
   *  quote asset never denominates these values. Empty when the account's
   *  currency cascade sets no tier, leaving both values without a unit - which
   *  is also what the engine reports as the `missing_account_currency` halt. */
  accountCurrency: string;
  /** An archived account refuses adjustments. */
  accountArchived: boolean;
  updatedAt: string;
}

/** The accepted side of a settled adjustment (mirrors adjustmentAcceptedDTO). */
export interface AdjustmentAccepted {
  /** The movement of the requested currency, empty when none was requested.
   *  `costBasis` is empty when it is unknown or no proceeds remain. */
  shortProceeds: {
    currency: string;
    delta: string;
    result: string;
    costBasis: string;
  }[];
  balanceDelta: string;
  balanceResult: string;
  heldDelta: string;
  heldResult: string;
  incomingDelta: string;
  incomingResult: string;
  averageEntryPrice?: string;
  realizedPnlResult?: { delta: string; result: string };
  realizedPnlHaltReason?: string;
}

/** The rejected side of an adjustment (mirrors adjustmentRejectedDTO). */
export interface AdjustmentRejected {
  code: string;
  scope: string;
  policy: string;
  reason: string;
  details: string;
}

/** What an adjustment books; declared with ADJUSTMENT_TYPES, its one source. */
export type { AdjustmentType };

/** The funds-check mode; declared with SPOT_FUNDS_LIMIT_MODES, its one source. */
export type { SpotFundsLimitMode };

/** The barrier mode, declared with RULE_MODES, its one source. */
export type { RuleMode };

/** The request body captured on an adjustment record. */
export interface AdjustmentRequest {
  /** One registered currency and its exact adjustment. `costBasis` states the
   *  cost of the whole resulting amount in the account currency. */
  shortProceeds?: {
    currency: string;
    amount: AdjustmentAmount;
    costBasis?: string;
  };
  id?: string;
  type: AdjustmentType;
  asset: string;
  balance?: AdjustmentAmount;
  held?: AdjustmentAmount;
  incoming?: AdjustmentAmount;
  balanceBounds?: BoundsPair;
  heldBounds?: BoundsPair;
  incomingBounds?: BoundsPair;
  averageEntryPrice?: string;
  realizedPnl?: string;
}

/** One balance adjustment record (mirrors adjustmentDTO). */
export interface Adjustment {
  id: string;
  account: string;
  at: string;
  principal?: string;
  /** Current display name of the principal in this history view. */
  principalTitle?: string;
  source: Source;
  asset: string;
  status: "accepted" | "rejected";
  request: AdjustmentRequest;
  accepted?: AdjustmentAccepted;
  rejected?: AdjustmentRejected;
}

// --- Orders / Trading ---

/** Source of an action: panel, REST API, MCP, or internal system. */
export type Source = "panel" | "api" | "mcp" | "system";

/** Side of an order. */
export type OrderSide = "buy" | "sell";

/** How the order amount is denominated. */
export type AmountKind = "quantity" | "volume";

/** Numeric range filter mode for exact decimal and time fields. */
export type RangeFilterMode =
  | "all"
  | "eq"
  | "neq"
  | "gt"
  | "gte"
  | "lt"
  | "lte"
  | "after"
  | "before"
  | "greater_than"
  | "less_than"
  | "between";

/** Filter options accepted by GET /orders. */
export interface OrderListFilters extends PageRequest, SortSpec {
  account?: string;
  source?: string;
  /** REST venue value: `any`, `none`, or `connection:<id>`. */
  venue?: string;
  side?: "all" | OrderSide;
  status?: string;
  baseAsset?: string;
  quoteAsset?: string;
  amountMode?: RangeFilterMode;
  amountMin?: string;
  amountMax?: string;
  priceMode?: RangeFilterMode;
  priceMin?: string;
  priceMax?: string;
  atMode?: RangeFilterMode;
  atMin?: string;
  atMax?: string;
}

/** Filter options accepted by GET /balances. */
export interface BalanceListFilters extends PageRequest, SortSpec {
  account?: string;
  groupCode?: string;
  asset?: string;
  availableMode?: RangeFilterMode;
  availableMin?: string;
  availableMax?: string;
  heldMode?: RangeFilterMode;
  heldMin?: string;
  heldMax?: string;
  incomingMode?: RangeFilterMode;
  incomingMin?: string;
  incomingMax?: string;
  averageEntryPriceMode?: RangeFilterMode;
  averageEntryPriceMin?: string;
  averageEntryPriceMax?: string;
  /** Asset the average-entry-price bounds are expressed in. Required whenever
   *  the mode is not `all`: the column is denominated per row, so only rows in
   *  this currency are compared and the rest are excluded, never converted. */
  averageEntryPriceCurrency?: string;
  realizedPnlMode?: RangeFilterMode;
  realizedPnlMin?: string;
  realizedPnlMax?: string;
  /** Asset the realized-P&L bounds are expressed in. Required whenever the
   *  mode is not `all` or the list is sorted by `realizedPnl`; see
   *  `averageEntryPriceCurrency`. */
  realizedPnlCurrency?: string;
  updatedAtMode?: RangeFilterMode;
  updatedAfter?: string;
  updatedBefore?: string;
}

/** An order record. */
export interface Commission {
  amount: string;
  currency: string;
}

/** Audit-safe execution-report input captured before Officer enriches it with
 *  order-derived values or normalizes the persisted result. The opaque engine
 *  lock is deliberately excluded. */
export interface ExecutionReportRequestRecord {
  id: string;
  baseAsset: string;
  quoteAsset: string;
  fillQuantity: string;
  fillPrice: string;
  leavesQuantity: string;
  lockPrice: string;
  commission: Commission | null;
  order: string;
  account: string;
  side: string;
  orderStatus: string;
  force: boolean;
}

export interface Order {
  id: string;
  account: string;
  at: string;
  principal?: string;
  /** Current display name on reads. Order mutations omit this field. */
  principalTitle?: string;
  /**
   * Trading connection the order is linked to, on GET /orders list rows only.
   * Absent when the order has no venue link.
   */
  venueConnection?: string;
  source: Source;
  baseAsset: string;
  quoteAsset: string;
  side: OrderSide;
  amountKind: AmountKind;
  amountValue: string;
  commissionSubtotals: Commission[];
  /** Remaining open base quantity persisted from stored order/report data. */
  leavesQuantity: string;
  price: string;
  status: string;
  /** Human-readable pre-trade lock price, as an exact decimal string. */
  displayPrice: string;
  /** Whether this order was submitted through the drop-copy operation. */
  dropCopy: boolean;
  /** Whether the order carries a persisted Ed25519-signed approval envelope. */
  signed: boolean;
}

/** An event on an order's lifecycle.
 * Reject fields are present on rejected events and account-blocking fill events.
 */
export interface OrderEvent {
  id: string;
  order: string;
  at: string;
  type: string;
  source: Source;
  principal?: string;
  /** Current display name on reads. Order mutations omit this field. */
  principalTitle?: string;
  rejectCode?: string;
  rejectScope?: string;
  rejectPolicy?: string;
  rejectReason?: string;
  rejectDetails?: string;
  fillQuantity?: string;
  fillPrice?: string;
  fillLockPrice?: string;
  leavesQuantity?: string;
  orderStatus?: string;
  executionReport?: ExecutionReportRequestRecord;
  commission?: Commission;
  /** Whether this event carries a persisted Ed25519-signed attestation. */
  signed: boolean;
  /** The attestation's algorithm ("ed25519" | "none"); empty when unattested. */
  alg?: string;
}

/** A completed trade derived from a fill. */
export interface Trade {
  id: string;
  order: string;
  account: string;
  at: string;
  principal?: string;
  /** Current display name of the principal in this history view. */
  principalTitle?: string;
  /**
   * Trading connection the order is linked to, on GET /trades list rows only.
   * Absent when the order has no venue link.
   */
  venueConnection?: string;
  source: Source;
  baseAsset: string;
  quoteAsset: string;
  side: OrderSide;
  quantity: string;
  price: string;
  lockPrice: string;
  commission?: Commission;
}

/** One pre-trade check reject entry (mirrors the checkRejectDTO wire shape). */
export interface CheckReject {
  code: string;
  scope: string;
  policy: string;
  reason: string;
  details: string;
}

/** Would-be account block from a pre-trade check. */
export type CheckWouldBlock = ExecutionBlock;

/** Result of a POST /orders/check dry-run (mirrors the checkDTO wire shape). */
export interface CheckResult {
  verdict: SignedApproval["verdict"];
  /** True when a submission with this review verdict would reserve funds. */
  held: boolean;
  passed: boolean;
  rejects: CheckReject[];
  reviews: ReviewMark[];
  wouldDisplayPrice: string;
  wouldBlock: CheckWouldBlock | null;
}

/** One account block the engine recorded while settling an execution report. */
export interface ExecutionBlock {
  account: string;
  code: string;
  policy: string;
  reason: string;
  details: string;
}

/** One per-asset balance effect of a fill, tagged with its asset so the base
 *  and quote legs of a spot fill can be told apart. All values are exact
 *  decimal strings passed through verbatim. */
export interface ExecutionOutcome {
  asset: string;
  balanceDelta: string;
  balanceResult: string;
  heldDelta: string;
  heldResult: string;
  incomingDelta: string;
  incomingResult: string;
  realizedPnlDelta: string;
  realizedPnlResult: string;
  realizedPnlHaltReason?: string;
  averageEntryPrice?: string;
}

/** Result of POST /orders/{id}/execution-reports: the recorded result,
 *  including any account blocks and per-asset outcomes, plus the attestation
 *  proving what Officer recorded. The attestation fields are empty when
 *  attestation was skipped or ran under eSign-off. */
export interface ExecutionReportResult {
  id: string;
  blocks: ExecutionBlock[];
  outcomes: ExecutionOutcome[];
  signedAttestation: string;
  attestationKeyId: string;
  signed: boolean;
}

/** An alert operation failed after the order operation succeeded. */
export interface AlertFailure {
  step: "publish" | "close";
  message: string;
}

export interface SignedApproval {
  alertFailure?: AlertFailure;
  signedApproval: string;
  keyId: string;
  id: string;
  verdict: "accept" | "reject" | "review";
  reasons: CheckReject[];
  reviews: ReviewMark[];
}

// --- Dashboard / Overview ---

/** One activity entry from GET /overview. */
export interface ActivityEntry {
  source: Source;
  at: string;
  kind: string;
  ref: string;
  /** The audit detail of an audit row, or the summary of an order or an
   *  adjustment (from the wire `summary*` fields). */
  summary: AuditDetail;
}

/** Response from GET /overview. */
export interface Overview {
  counts: {
    accounts: number;
    accountsActive: number;
    groups: number;
    groupsActive: number;
    limits: number;
    ordersActive: number;
    ordersToday: number;
    ordersTotal: number;
  };
  activity: ActivityEntry[];
}

// --- Trading connections ---

/** Venue environment used by a trading connection. */
export type TradingMode = "paper" | "live";

/** `connecting` awaits the first stream report. `running` sends and
 *  receives venue updates; `degraded` sends while its venue stream is failing
 *  and reconnecting; `unavailable` cannot reach the venue and refuses sends;
 *  `stopped` has no worker, so it does not send either. */
export type TradingConnectionState =
  | "connecting"
  | "running"
  | "degraded"
  | "unavailable"
  | "stopped";

/** Trading venue capabilities advertised by Officer. */
export interface TradingProvider {
  /** Accepts orders sized in the quote asset. */
  volumeOrders: boolean;
  executionPolicy: boolean;
  type: string;
  title: string;
  /** Whether the provider supports selecting a venue account. */
  venueAccounts: boolean;
  verifiesSymbols: boolean;
  searchesSymbols: boolean;
  /** The venue charges fees not tied to orders, such as Alpaca FEE/CFEE. */
  unlinkedFees: boolean;
  /** Whether the provider supports live mode only. */
  liveOnly: boolean;
}

/** Mapping from a venue symbol to an Officer asset pair. */
export interface TradingInstrument {
  externalSymbol: string;
  baseAsset: string;
  quoteAsset: string;
  enabled: boolean;
}

/** Grant of connection access to an Officer account or account group.
 *  Exactly one of `account` and `accountGroup` names the grantee; the other is
 *  empty.
 */
export interface TradingAccessGrant {
  /** Granted account code; empty for a group grant. */
  account: string;
  /** Granted account group code; empty for an account grant. */
  accountGroup: string;
  /** Bound venue-side account; empty when none. */
  venueAccount: string;
  /** Current group of the granted account; empty for a group grant and for
   *  an account outside any group. */
  group: string;
}

/** Grantee named by a connection access grant or revoke: exactly one account
 *  or exactly one account group, never both and never neither. */
export type TradingAccessSubject =
  | { account: string; accountGroup?: never }
  | { accountGroup: string; account?: never };

/** Configured venue connection with instrument mappings and access bindings. */
export interface TradingConnection {
  /** Absent when the connection's provider metadata is unavailable. */
  executionPolicy?: boolean;
  id: string;
  provider: string;
  label: string;
  mode: TradingMode;
  enabled: boolean;
  /** Identity reported by the venue, such as the Alpaca account id. */
  venueIdentity: string;
  state: TradingConnectionState;
  error?: string;
  /** Operator-facing diagnostics of the connection, oldest first (the last is
   *  the latest), kept after the connection recovers; empty when there are
   *  none. Same shape market-data instances carry. */
  diagnostics: Diagnostic[];
  /** Presence flags only; credential values are write-only. */
  secrets: Record<string, boolean>;
  /** Non-secret provider settings: IB host, port, clientId; OKX site; OpenAlgo url, wsUrl. */
  settings?: Record<string, unknown>;
  instruments: TradingInstrument[];
  access: TradingAccessGrant[];
  /** Officer account for unlinked fees; need not be bound; empty when unset. */
  feeAccount: string;
}

/** Current trading providers and connections. */
export interface TradingSnapshot {
  providers: TradingProvider[];
  connections: TradingConnection[];
}

/** Execution requested for matching orders; the server validates it. */
export type TestExecutionMode = "execute" | "split" | "reject_even" | "rest";

/** Market-order price side selection; limit orders keep their limit price. */
export type TestPriceVariant = "normal" | "best" | "worst";

/** A finite delay requires seconds; infinite rest has no automatic execution. */
export type TestExecutionWait =
  | { kind: "finite"; seconds?: number }
  | { kind: "infinite" };

/** One rule in the whole policy replacement, using Officer asset-code masks. */
export interface TestExecutionRule {
  mask: { baseAsset: string; quoteAsset: string };
  mode: TestExecutionMode;
  priceVariant?: TestPriceVariant;
  /** Percent of each fill's trade value as a decimal string; absent is none. */
  commissionPercent?: string;
  fills?: number;
  wait?: TestExecutionWait;
}

/** Ordered display list, with no matching priority implied by its order. */
export interface TestExecutionPolicy {
  rules: TestExecutionRule[];
}

/** Authoritative policy returned by GET and PUT, with its persisted revision. */
export interface TestExecutionPolicyState extends TestExecutionPolicy {
  connection: string;
  revision: string;
}

/** How stored credentials sit at rest, decided by the core for the whole
 *  installation. Both plaintext flags are false while credentials are sealed. */
export interface FrameworkCredentialStorage {
  /** Credentials written now are sealed under the master key. */
  credentialsSealed: boolean;
  /** Not sealed, and at least one trading connection holds a key. */
  plaintextTradingKeys: boolean;
  /** Not sealed, and at least one market-data source holds a key. */
  plaintextMarketDataKeys: boolean;
}

/** Officer's credential storage, including its seal report. */
export interface CredentialStorage extends FrameworkCredentialStorage {
  /**
   * When sealing re-encrypted the stored values, an RFC 3339 timestamp; null
   * when it never did.
   */
  sealedAt: string | null;
  /**
   * How many non-empty stored values that sealing re-encrypted from plain
   * text; 0 when nothing stored had been exposed.
   */
  resealedSecrets: number;
}

/** A raw copy of the database Officer wrote beside it before a migration. */
export interface PreMigrationBackup {
  /** Exact file name; identifies the copy in download and delete requests. */
  name: string;
  /** RFC 3339 UTC time the copy was written. */
  createdAt: string;
  sizeBytes: number;
}

/** Venue identity and status returned by a connection check. */
export interface TradingConnectionCheck {
  venueIdentity: string;
  venueStatus: string;
}

/** Provider support, existence and tradability of a venue symbol. */
export interface TradingSymbolVerification {
  supported: boolean;
  exists: boolean;
  tradable: boolean;
  details?: string;
}

/** Venue symbol and optional metadata returned by a provider search. */
export interface TradingSymbolMatch {
  symbol: string;
  name?: string;
  class?: string;
  exchange?: string;
  /** Venue base asset of a currency pair; set with quoteAsset, from the catalogue only. */
  baseAsset?: string;
  /** Venue quote asset of a currency pair; set with baseAsset, from the catalogue only. */
  quoteAsset?: string;
  tradable: boolean;
}

/** Provider search capability and matching venue symbols. */
export interface TradingSymbolSearch {
  supported: boolean;
  matches: TradingSymbolMatch[];
}

/** Trading destination accessible to an Officer account. */
export interface TradingDestination {
  /** Accepts orders sized in the quote asset. */
  volumeOrders: boolean;
  connection: string;
  label: string;
  provider: string;
  mode: TradingMode;
  enabled: boolean;
  venueAccount: string;
  state: TradingConnectionState;
  error?: string;
}

/** Venue linkage and send tracking for an Officer order. */
export interface VenueOrder {
  connection: string;
  venueAccount: string;
  /** Provider-defined route fields, preserved as strings. */
  route: Record<string, string>;
  clientOrderId: string;
  /** Absent until the venue has acknowledged the order. */
  venueOrderId?: string;
  /** Whether Officer has attempted to send the order to the venue. */
  sendAttempted: boolean;
  /** When the order was linked to the connection, not when it was sent. */
  createdAt: string;
}

/** Result of sending an approved paper order to its venue. */
export interface VenueSendOutcome {
  /**
   * Acknowledged: the venue accepted the order and returned its id.
   * Refused: definitive venue refusal; Officer recorded it cancelled with
   * leaves 0. Unknown: the outcome could not be established;
   * GET /orders/{id} is authoritative.
   */
  status: "acknowledged" | "refused" | "unknown";
  error?: string;
  venueOrder?: VenueOrder;
}

/** Officer order with its events, trades and optional venue linkage. */
export interface OrderDetail {
  order: Order;
  events: OrderEvent[];
  trades: Trade[];
  venueOrder?: VenueOrder;
  review?: OrderReview;
}

/** Engine rule mark explaining why an order awaits an operator decision. */
export interface ReviewMark extends CheckReject {
  mode: ReviewMarkMode;
}

/** Review history and the stored trading destination of a waiting order. */
export interface OrderReview {
  held: boolean;
  marks: ReviewMark[];
  lastConfirm: {
    verdict: "reject";
    reasons: CheckReject[];
    at: string;
  } | null;
  destination: {
    connection: string;
    venueAccount: string;
    route: Record<string, unknown>;
  } | null;
}

/** Recorded review decision and, for accepted trading orders, send outcome. */
export interface ConfirmOrderReviewResponse {
  alertFailure?: AlertFailure;
  order: Order;
  decision: {
    verdict: "accept" | "reject";
    reasons: CheckReject[];
    signedApproval: string;
    keyId: string;
    signed: boolean;
  };
  venueSend?: VenueSendOutcome;
}

/** Pre-trade approval and optional outcome of a paper or live order send. */
export interface VenueSendResult extends SignedApproval {
  /** Absent when pre-trade validation rejects the order. */
  venueSend?: VenueSendOutcome;
}

// --- Market data ---

export interface MarketDataProvider {
  type: string;
  title: string;
}

export interface MarketDataQuote {
  asOf: string;
  receivedAt: string;
  mark: string;
  bid: string;
  ask: string;
}

export interface MarketDataInstrument {
  instanceId: string;
  externalSymbol: string;
  baseAsset: string;
  quoteAsset: string;
  /** Operator-set manual mark price (exact decimal string); empty when none.
   *  Applies only to bring-your-own (manual) instruments. */
  manualPrice: string;
  enabled: boolean;
  /** Whether the currently applied runtime emits the synthetic reverse pair. */
  syntheticInverse: boolean;
  stale: boolean;
  /** Elapsed milliseconds between the two most recent ticks of this quote, as
   *  observed by the running manager. Undefined until a second tick has arrived
   *  since the last (re)subscribe. A fixed measurement, not an age. */
  updateIntervalMs?: number;
  quote?: MarketDataQuote;
  inverseQuote?: MarketDataQuote;
}

export interface DiagnosticAction {
  type: string;
  target?: string;
}

export interface Diagnostic {
  level: "info" | "warn" | "error";
  code: string;
  kind: string;
  title: string;
  detail: string;
  remediation?: string;
  instrument?: string;
  actions: DiagnosticAction[];
  at: string;
}

/** Provider help links exposed by a feed instance. */
export interface MarketDataReferences {
  docsUrl?: string;
  symbolsUrl?: string;
}

export interface MarketDataInstance {
  id: string;
  provider: string;
  label: string;
  settings?: Record<string, unknown>;
  secrets?: Record<string, boolean>;
  enabled: boolean;
  state: string;
  error?: string;
  /** Whether the provider can verify external-symbol existence (gates the
   *  verify button without making a call). */
  verifiesSymbols: boolean;
  /** Whether the provider can search its catalogue for matching symbols (gates
   *  the live-search control without making a call). */
  searchesSymbols: boolean;
  instruments: MarketDataInstrument[];
  diagnostics: Diagnostic[];
  references?: MarketDataReferences;
}

/** Outcome of POST /market-data/instances/{id}/verify-symbol. */
export interface MarketDataSymbolVerification {
  /** False when the provider cannot verify symbols. */
  supported: boolean;
  /** Whether the external symbol exists in the provider's catalogue. */
  exists: boolean;
  /** Case-folded catalogue variant the operator likely meant, when present. */
  suggestion?: string;
  /** Optional provider metadata for the matched symbol. */
  details?: string;
}

/** One resolved contract from a symbol search (mirrors the wire DTO). */
export interface MarketDataSymbolMatch {
  symbol: string;
  name?: string;
  /** Provider base asset of a currency pair; set with quoteAsset, from the catalogue only. */
  baseAsset?: string;
  /** Provider quote asset of a currency pair; set with baseAsset, from the catalogue only. */
  quoteAsset?: string;
  secType: string;
  exchange?: string;
  primaryExchange?: string;
  currency?: string;
  conId?: string;
  lastTradeDateOrContractMonth?: string;
  strike?: string;
  right?: string;
  multiplier?: string;
  localSymbol?: string;
  tradingClass?: string;
}

/** Outcome of POST /market-data/instances/{id}/search-symbols. */
export interface MarketDataSymbolSearch {
  /** False when the provider cannot search symbols. */
  supported: boolean;
  matches: MarketDataSymbolMatch[];
}

export interface MarketDataStatus {
  providers: MarketDataProvider[];
  instances: MarketDataInstance[];
  freshnessSeconds: number;
  restartRequired: boolean;
}

// --- Service info ---

/** Response from GET /service. */
export interface ServiceInfo {
  name: string;
  engineVersion: string;
  engineBuildProfile: string;
  /** Whether Officer was built for an official release tag,
   *  independent of the SDK profile. */
  release: boolean;
  /** Whether the engine was built from a clean source tree. Absent until the
   *  SDK exposes a precise dirty-sources flag. */
  buildClean?: boolean;
  database: {
    path: string;
    reachable: boolean;
  };
}

/** Response from GET /service/logs: the captured log tail, oldest line first. */
export interface ServiceLogs {
  lines: string[];
  count: number;
}

// --- Backup / restore ---

export type BackupSection =
  | "accounts_groups"
  | "positions"
  | "risk_limits"
  | "market_data_settings"
  | "general_settings"
  | "activity_history"
  | "trading"
  | "audit_log";

export type RestoreMode = "replace_all" | "overwrite" | "insert_missing";

export interface BackupEntitySelector {
  all?: boolean;
  accounts?: string[];
  groups?: string[];
}

export interface BackupScope {
  all?: boolean;
  sections?: BackupSection[];
  accounts?: BackupEntitySelector;
  positions?: BackupEntitySelector;
}

export interface RealmLabel {
  code: string;
  title?: string;
}

export interface BackupManifest {
  formatVersion: number;
  createdAt: string;
  source: string;
  realm: RealmLabel;
  sections: BackupSection[];
}

export interface BackupData {
  assetClasses?: Record<string, unknown>[];
  assets?: Record<string, unknown>[];
  principals?: Record<string, unknown>[];
  groups?: Record<string, unknown>[];
  defaultGroupCurrency?: string;
  accounts?: Record<string, unknown>[];
  balances?: Record<string, unknown>[];
  rateLimits?: Record<string, unknown>[];
  orderSizeLimits?: Record<string, unknown>[];
  spotFundsPnlBoundsLimits?: Record<string, unknown>[];
  spotFundsUnrealizedPnlBoundsLimits?: Record<string, unknown>[];
  spotFundsTotalPnlBoundsLimits?: Record<string, unknown>[];
  adjustments?: Record<string, unknown>[];
  orders?: Record<string, unknown>[];
  orderEvents?: Record<string, unknown>[];
  executionReports?: Record<string, unknown>[];
  executionReportEvents?: Record<string, unknown>[];
  trades?: Record<string, unknown>[];
  audit?: Record<string, unknown>[];
  marketDataInstances?: Record<string, unknown>[];
  marketDataInstruments?: Record<string, unknown>[];
  signingKeys?: Record<string, unknown>[];
  settings?: Record<string, unknown>[];
  mcpAccess?: Record<string, boolean>;
}

export type BackupCredentialForm = "plaintext" | "sealed";

export interface BackupArchive {
  credentialForm: BackupCredentialForm;
  manifest: BackupManifest;
  data: BackupData;
}

export interface BackupRestoreSummary {
  applied: Partial<Record<BackupSection, number>>;
  skipped: Partial<Record<BackupSection, number>>;
  marketDataCredentialsUnavailable?: string[];
  tradingCredentialsUnavailable?: string[];
  tradingDisabledNonRelease?: string[];
  restartRequired: boolean;
}

// --- Business CSV export ---

export type BusinessCsvEntity =
  | "account_groups"
  | "accounts"
  | "positions"
  | "orders"
  | "trades";

export type BusinessCsvDelimiter = "comma" | "semicolon" | "tab" | "pipe";

export interface BusinessCsvExportFilters {
  groupCode?: string | null;
  account?: string;
  asset?: string;
  source?: Source;
}

// --- MCP access ---

/** One entry from GET /mcp-access (mirrors the mcpCommandDTO wire shape). */
export interface McpCommand {
  name: string;
  title: string;
  agentDescription: string;
  mutating: boolean;
  protective: boolean;
  implemented: boolean;
  enabled: boolean;
}

// --- Signing keys ---

/** Public-key export format. */
export type SigningKeyFormat = "pem-pkcs8" | "openssh" | "raw-base64";

/** One signing key entry (mirrors the signingKeyDTO wire shape). PrivateKey is
 *  never present in any DTO. */
export interface SigningKey {
  alg: "ed25519";
  keyId: string;
  fingerprint: string;
  createdAt: string;
  active: boolean;
}

/** GET /signing/keys response: list of known public keys + global config. */
export interface SigningKeysStatus {
  keys: SigningKey[];
  eSignEnabled: boolean;
}

/** Generate and import return metadata. Export fetches the key separately. */
export interface SigningKeyResult {
  key: SigningKey;
}

// --- Per-event attestation / reproduction ---

/** Signing algorithm used in the attestation envelope. */
export type ApprovalAlg = "ed25519" | "none";

/** The trading request an attestation binds. Every attested event carries
 *  exactly one of these. */
export type AttestationRequestType =
  | "submit"
  | "execution_report"
  | "confirm"
  | "cancel"
  | "review_confirm"
  | "review_cancel"
  | "review_force";

/** Identified public-key material (never private): the key resolved by a keyId,
 *  paired with its export format. Mirrors the reproduction bundle's publicKey and
 *  the GET /signing/keys/{keyId}/public body. */
export interface PublicKeyMaterial {
  /** UUID of the signing key this material was resolved by. */
  keyId: string;
  alg: "ed25519";
  /** Export format of `key` (pem-pkcs8 | openssh | raw-base64). */
  format: SigningKeyFormat;
  /** The public key encoded in `format`. */
  key: string;
}

/** Mode selected when submitting an order. */
export type SubmitMode = "immediate" | "hold";

/** The persisted signed-attestation envelope metadata for one order event: the
 *  exact base64url envelope plus its own fields. Bound 1:1 to the event
 *  it attested. */
export interface EventAttestation {
  /** Base64url-encoded signed envelope JSON: { approval, signature, keyId, alg }. */
  signedEnvelope: string;
  /** UUID of the signing key, or empty string when alg is "none". */
  keyId: string;
  alg: ApprovalAlg;
  /** The trading request this attestation binds. */
  requestType: string;
  /**
   * The original submit mode of the order this attestation belongs to.
   * Execution-report attestations signed by Officer 0.3.1 and earlier carry
   * `immediate` whatever the order's mode.
   */
  mode: SubmitMode;
  /** RFC3339Nano timestamp at which the envelope was issued. May be empty. */
  issuedAt: string;
  /** Whether the envelope carries a real cryptographic signature. */
  signed: boolean;
}

/** The exact POST /orders/submit response a robot / agent received (submit). */
export interface SignedApprovalResponse {
  alertFailure?: AlertFailure;
  /** Signed approval envelope, base64url, verbatim. */
  signedApproval: string;
  /** Signing key UUID, or empty string under eSign-off. */
  keyId: string;
  /** The order's opaque public handle. */
  id: string;
  /** Signed pre-trade verdict, or empty when the event has none, as the
   *  submitted event does. */
  verdict: SignedApproval["verdict"] | "";
  /** Structured reject reasons; empty on accept. */
  reasons: CheckReject[];
  /** Ordered review marks; empty when no review is required. */
  reviews: ReviewMark[];
}

/** One engine-recorded account block bound in the attestation payload result. */
export type AttestationBlock = ExecutionBlock;

/** The recorded result section bound in the attestation payload, present for
 *  request types carrying a result beyond the submit verdict. */
export interface AttestationResult {
  outcome: string;
  fillQuantity: string;
  fillPrice: string;
  fillLockPrice: string;
  commission?: Commission;
  leavesQuantity: string;
  orderStatus: string;
  blocks: AttestationBlock[];
}

/** The request bound in the attestation payload, reconstructed for reproduction
 *  from the decoded envelope: the request type, its material params, and the
 *  recorded result section when present. Carries no private material. */
export interface EventReproductionRequest {
  requestType: string;
  orderId: string;
  eventId: string;
  instrument: string;
  side: string;
  quantity: string;
  amountKind: string;
  orderType: string;
  limitPrice: string;
  priceCurrency: string;
  accountId: string;
  verdict: string;
  executionReport?: ExecutionReportRequestRecord;
  result: AttestationResult | null;
}

/** Reproduction carries the signed blocks. Per-asset outcomes appear only
 *  in the original live response. */
export type ExecutionReportResponse = ExecutionReportResult;

/** The confirm / cancel facet of a reproduction response: the resolved order plus
 *  the signed attestation the robot received verbatim. */
export interface OrderMutationResponse {
  alertFailure?: AlertFailure;
  order: Order;
  signedAttestation: string;
  attestationKeyId: string;
  signed: boolean;
}

/** One reconstructed response facet with the original envelope. Execution
 *  reports omit per-asset outcomes. Review approval and force return only
 *  the decision. Alert failures are not part of the attestation. */
export interface EventReproductionResponse {
  submitResponse: SignedApprovalResponse | null;
  executionReport: ExecutionReportResponse | null;
  confirm: OrderMutationResponse | null;
  cancel: OrderMutationResponse | null;
  reviewConfirm: ConfirmOrderReviewResponse["decision"] | null;
  reviewForce: ConfirmOrderReviewResponse["decision"] | null;
  reviewCancel: OrderMutationResponse | null;
}

/** The signing-mode facet of a reproduction bundle: the global eSign-off flag
 *  plus this event's own envelope alg and whether it carries a real signature. */
export interface EventReproductionESign {
  /** Envelope alg for this event ("ed25519" | "none"); empty when unattested. */
  alg: string;
  /** Whether the global eSign-off flag is set. */
  noESign: boolean;
  /** Whether this event carries a real Ed25519 signature. */
  signed: boolean;
}

/** The controller-facing reproduction bundle for one order-history event's
 *  attestation. The response is reconstructed from recorded state. The envelope,
 *  canonicalApproval and signature retain their exact bytes and
 *  must never be re-serialized client-side. */
export interface EventReproduction {
  /** The trading request the attestation binds; empty when unattested. */
  requestType: string;
  /** The event body, identical to GET /orders/{id}. */
  event: OrderEvent;
  /** Persisted attestation metadata (signed envelope verbatim), or null when unattested. */
  attestation: EventAttestation | null;
  /** The request bound in the attestation payload, or null when unattested. */
  request: EventReproductionRequest | null;
  /** The reconstructed response, or null when unavailable. */
  response: EventReproductionResponse | null;
  /** The exact signed bytes (canonical JSON), or null when absent/undecodable. */
  canonicalApproval: string | null;
  /** Public key resolved rotation-safe by the attestation's keyId; null under
   *  "none". */
  publicKey: PublicKeyMaterial | null;
  /** Signing mode facet. */
  eSign: EventReproductionESign;
  /** Base64 envelope signature; empty under alg "none". */
  signature: string;
  /** Explains a null attestation; empty otherwise. */
  reason: string;
}

// --- Audit ---

/** One ` name=value` pair of an audit detail's tail. */
export interface AuditDetailField {
  name: string;
  value: string;
}

/** An audit detail line as the server wrote it: the English `text`, and the
 *  template `code`, `params` and `fields` tail it was rendered from. An empty
 *  `code` is an action recorded without a detail. */
export interface AuditDetail {
  text: string;
  code: string;
  params: Record<string, string>;
  fields: AuditDetailField[];
}

/** One audit-log entry (mirrors the auditDTO wire shape; the wire `detail*`
 *  fields are folded into `detail`). */
export interface AuditEntry {
  id: string;
  at: string;
  actor: string;
  actorTitle: string;
  action: string;
  account: string;
  accountTitle: string;
  /**
   * Account group the action targeted, empty when it targeted none. It is the
   * structured handle for selecting a group's rows; the free-form `detail`
   * text is not, since another entity's code can appear inside it.
   */
  group: string;
  detail: AuditDetail;
  source: Source;
}

/** One dependent row kind that blocks a destructive delete. */
export interface ApiErrorDependent {
  kind: string;
  count: number;
}

/** One category of the audit action catalogue (mirrors the wire shape from
 *  GET /audit/actions). Category is a stable key (e.g. "control", "trading"),
 *  control first in canonical order; labels stay in i18n. */
export interface AuditActionGroup {
  category: string;
  actions: string[];
}
