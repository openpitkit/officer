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

import type { ApiErrorDependent } from "../../api/types";

/** Stable codes the backend maps from its domain sentinels. */
export type ApiErrorCode =
  | "validation"
  | "not_found"
  | "has_dependents"
  | "conflict"
  | "loosening_refused"
  | "accounts_not_managed"
  | "reserved_group"
  | "pnl_bound_currency_mismatch"
  | "venue_order_managed"
  | "unknown"
  | "limit_exists"
  | "currency_change_blocked"
  | "fee_account_required"
  | "non_release_archive"
  | "non_release_confirmation_required"
  | "trading_mapping_pending"
  | "trading_mode_mismatch"
  | "trading_access_notification_failed"
  | "trading_access_completion_failed"
  | "destination_ambiguous"
  | "no_destination"
  | "forbidden"
  | "upstream"
  | "terminal_order"
  | "approval_required"
  | "execution_report_required"
  | "precondition"
  | "too_large"
  | "engine_restarting"
  | "not_implemented"
  | "account_missing"
  | "asset_missing"
  | "unauthorized"
  | "invalid_password"
  | "invalid_recovery_code"
  | "current_password_invalid"
  | "wrong_token"
  | "host_not_allowed"
  | "origin_not_allowed"
  | "setup_complete"
  | "unsupported_media_type"
  | "too_many_attempts"
  | "setup_required"
  | "internal"
  | "network"
  | "signing";

/** A structured member error returned in an API Problem Details response. */
export interface ApiProblemError {
  code: string;
  pointer: string;
  constraint?: string;
}

/** A failed API call, carrying the HTTP status and decoded error code. */
export class ApiError extends Error {
  /** Facts returned by the currency guard that refused the request. */
  readonly currencyChangeReasons?: ApiCurrencyChangeReason[];
  readonly status?: number;
  readonly code: ApiErrorCode;
  readonly dependents?: ApiErrorDependent[];
  /** Exact server member pointers and constraints, when supplied. */
  readonly errors?: ApiProblemError[];
  /** The account code the request named, when `code` is "account_missing". */
  readonly account?: string;
  /** The asset code the request named, when `code` is "asset_missing". */
  readonly asset?: string;
  /**
   * Seconds until the next accepted attempt, from the response's
   * `Retry-After` header; undefined when the header is absent or unparseable.
   */
  readonly retryAfterSeconds?: number;

  constructor(
    message: string,
    code: ApiErrorCode,
    status?: number,
    dependents?: ApiErrorDependent[],
    account?: string,
    asset?: string,
    retryAfterSeconds?: number,
    errors?: ApiProblemError[],
    currencyChangeReasons?: ApiCurrencyChangeReason[],
  ) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.currencyChangeReasons = currencyChangeReasons;
    this.status = status;
    this.dependents = dependents;
    this.account = account;
    this.asset = asset;
    this.retryAfterSeconds = retryAfterSeconds;
    this.errors = errors?.map(({ code, pointer, constraint }) => ({
      code,
      pointer,
      constraint,
    }));
  }
}

/** A currency guard fact; financial values remain exact decimal strings. */
export interface ApiCurrencyChangeReason {
  account: string;
  kind: string;
  [field: string]: string;
}

/** Host-supplied transport and localization configuration. */
export interface ApiClientConfig {
  /** Base URL prefix for every endpoint. */
  baseUrl: string;
  /** Transport used for every request. Defaults to globalThis.fetch. */
  fetch?: typeof fetch;
  /** Static headers merged into every request. */
  headers?: Record<string, string>;
  /** Per-request headers, awaited on each call. */
  getHeaders?: () => Record<string, string> | Promise<Record<string, string>>;
  /** Error-message localization. Defaults to English framework fallbacks. */
  translate?: (key: string, params?: Record<string, unknown>) => string;
  /**
   * Called once for every failed response, from `request` and `requestBlob`,
   * whose decoded error code is "unauthorized": after the error is decoded and
   * before it is thrown. Not called for any other code, for a network failure,
   * or for an aborted request.
   */
  onUnauthorized?: () => void;
}

/** JSON request options shared by all endpoint methods. */
export interface RequestOptions {
  method?: string;
  body?: unknown;
  signal?: AbortSignal;
}

/** Injectable Pit Officer API transport. */
export interface ApiClient {
  readonly baseUrl: string;
  request(path: string, opts?: RequestOptions): Promise<unknown>;
  requestBlob(
    path: string,
    opts: {
      method?: string;
      body?: unknown;
      signal?: AbortSignal;
      accept: string;
      fallbackFilename: string;
    },
  ): Promise<{ blob: Blob; filename: string }>;
}

type Json = Record<string, unknown>;

function isObject(v: unknown): v is Json {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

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

function asInt(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function asCode(v: unknown): ApiErrorCode {
  switch (v) {
    case "validation":
    case "not_found":
    case "has_dependents":
    case "conflict":
    case "loosening_refused":
    case "accounts_not_managed":
    case "reserved_group":
    case "pnl_bound_currency_mismatch":
    case "venue_order_managed":
    case "limit_exists":
    case "currency_change_blocked":
    case "fee_account_required":
    case "non_release_archive":
    case "non_release_confirmation_required":
    case "trading_mapping_pending":
    case "trading_mode_mismatch":
    case "trading_access_notification_failed":
    case "trading_access_completion_failed":
    case "destination_ambiguous":
    case "no_destination":
    case "forbidden":
    case "upstream":
    case "terminal_order":
    case "approval_required":
    case "execution_report_required":
    case "precondition":
    case "too_large":
    case "engine_restarting":
    case "not_implemented":
    case "account_missing":
    case "asset_missing":
    case "unauthorized":
    case "invalid_password":
    case "invalid_recovery_code":
    case "current_password_invalid":
    case "wrong_token":
    case "host_not_allowed":
    case "origin_not_allowed":
    case "setup_complete":
    case "unsupported_media_type":
    case "too_many_attempts":
    case "setup_required":
    case "internal":
    case "signing":
      return v;
    default:
      return typeof v === "string" && v.length > 0 ? "unknown" : "internal";
  }
}

function defaultTranslate(
  key: string,
  params?: Record<string, unknown>,
): string {
  const codeMessages: Record<string, string> = {
    validation: "The request was rejected as invalid.",
    not_found: "The requested resource was not found.",
    has_dependents: "The resource has dependent rows.",
    conflict: "The request conflicts with the current state.",
    loosening_refused: "This caller may tighten risk controls only.",
    accounts_not_managed: "You cannot manage accounts or groups in this mode.",
    reserved_group: "The default account group is reserved.",
    pnl_bound_currency_mismatch:
      "The P&L limit currency does not match the account currency.",
    venue_order_managed: "The trading connection manages this order.",
    trading_access_notification_failed:
      "Access was saved, but the warning could not be delivered. Check access and alerts before retrying.",
    trading_access_completion_failed:
      "Access was saved, but the operation did not finish. Check access, alerts and service status before retrying.",
    unknown: "The service returned an unrecognized error code.",
    limit_exists:
      "This policy already exists. Edit the existing policy instead.",
    currency_change_blocked:
      "The currency change is blocked by the following account state.",
    fee_account_required: "A fee account is required.",
    non_release_archive:
      "This archive was made by a non-release build whose data is disposable. A release build cannot restore it.",
    non_release_confirmation_required:
      "Enabling trading in a non-release build requires your confirmation in the panel.",
    trading_mapping_pending:
      "The instrument mapping cannot change until the venue order outcome is known.",
    trading_mode_mismatch: "The connection uses a different trading mode.",
    destination_ambiguous: "Multiple trading destinations match the request.",
    no_destination: "No trading destination is available.",
    forbidden: "Access is denied.",
    upstream: "An upstream service is unreachable or refused the request.",
    terminal_order: "The order is in a terminal status.",
    approval_required:
      "This order has no verifiable pre-trade approval recorded by Officer at submit, so the confirm/cancel shortcut is unavailable. Submit a complete execution report through the order workflow.",
    execution_report_required:
      "This order already has execution-report activity. Submit a complete execution report through the order workflow.",
    precondition: "A precondition for the request was not met.",
    too_large: "The request body exceeds the allowed size limit.",
    engine_restarting:
      "The risk engine is restarting; retry after it finishes.",
    not_implemented: "The requested operation is not implemented.",
    account_missing: "The account does not exist.",
    asset_missing: "The asset does not exist.",
    unauthorized: "The session or access token is missing or invalid.",
    invalid_password: "The password is incorrect.",
    invalid_recovery_code: "The recovery code is incorrect or has expired.",
    current_password_invalid: "The current password is incorrect.",
    wrong_token: "The token is not valid for this interface.",
    host_not_allowed:
      "The Host header names a host this service does not answer to.",
    origin_not_allowed: "Browser requests from another origin are not allowed.",
    setup_complete: "First-run setup is already complete.",
    unsupported_media_type: "The request body is not JSON.",
    too_many_attempts: "Too many attempts; try again later.",
    setup_required: "First-run setup is not complete.",
    internal: "The service encountered an internal error.",
    network: "Could not reach the service.",
    signing: "The signing operation was rejected.",
  };
  if (key.startsWith("errors:code.")) {
    return (
      codeMessages[key.slice("errors:code.".length)] ?? codeMessages.internal
    );
  }
  if (key.startsWith("errors:currencyChange.")) {
    const template =
      currencyChangeMessages[key.slice("errors:currencyChange.".length)];
    return template.replace(/\{\{(\w+)\}\}/g, (_match, field: string) =>
      String(params?.[field]),
    );
  }
  if (key === "errors:http") {
    return `request to ${String(params?.path ?? "")} failed with HTTP ${String(
      params?.status ?? "",
    )}`;
  }
  if (key === "errors:network") {
    return `network error contacting ${String(params?.path ?? "")}: ${String(
      params?.detail ?? "",
    )}`;
  }
  if (key === "errors:invalidJson") {
    return `response from ${String(params?.path ?? "")} was not valid JSON`;
  }
  return key;
}

function defaultMessage(
  code: ApiErrorCode,
  translate: ApiClientConfig["translate"],
): string {
  return (translate ?? defaultTranslate)(`errors:code.${code}`);
}

function clientOwnedMessage(code: ApiErrorCode): boolean {
  return (
    code === "loosening_refused" ||
    code === "accounts_not_managed" ||
    code === "reserved_group" ||
    code === "limit_exists" ||
    code === "currency_change_blocked" ||
    code === "trading_mapping_pending" ||
    code === "terminal_order" ||
    code === "approval_required" ||
    code === "execution_report_required" ||
    code === "non_release_archive" ||
    code === "non_release_confirmation_required" ||
    code === "too_large"
  );
}

function asDependents(v: unknown): ApiErrorDependent[] | undefined {
  if (!Array.isArray(v)) return undefined;
  return v
    .filter(isObject)
    .map((o) => ({
      kind: asString(pick(o, "kind", "Kind")),
      count: asInt(pick(o, "count", "Count")),
    }))
    .filter((dep) => dep.kind.length > 0 && dep.count > 0);
}

function asEntityCode(v: unknown): string | undefined {
  const s = asString(v);
  return s.length > 0 ? s : undefined;
}

/**
 * Reads a `Retry-After` value (RFC 9110 section 10.2.3): delta-seconds as is,
 * or an IMF-fixdate as whole seconds from now, rounded up and never below 0.
 * An absent or unparseable value is undefined. A date must round-trip through
 * `toUTCString`, which prints IMF-fixdate, because `Date.parse` alone also
 * accepts strings that are no date at all.
 */
function asRetryAfterSeconds(value: string | null): number | undefined {
  if (value === null) return undefined;
  if (/^\d+$/.test(value)) return Number(value);
  const at = Date.parse(value);
  if (Number.isNaN(at) || new Date(at).toUTCString() !== value) {
    return undefined;
  }
  return Math.max(0, Math.ceil((at - Date.now()) / 1000));
}

async function toApiError(
  res: Response,
  requestPath: string,
  translate: ApiClientConfig["translate"],
): Promise<ApiError> {
  let code = asCode(undefined);
  let serverCode = "";
  let bodyMessage = "";
  let dependents: ApiErrorDependent[] | undefined;
  let account: string | undefined;
  let asset: string | undefined;
  let errors: ApiProblemError[] | undefined;
  let currencyReasons: unknown;
  try {
    const body = (await res.json()) as unknown;
    if (isObject(body)) {
      const err = pick(body, "error", "Error");
      if (isObject(err)) {
        serverCode = asString(pick(err, "code", "Code"));
        code = asCode(serverCode);
        bodyMessage = asString(pick(err, "message", "Message"));
        dependents = asDependents(pick(err, "dependents", "Dependents"));
        account = asEntityCode(pick(err, "account", "Account"));
        asset = asEntityCode(pick(err, "asset", "Asset"));
        currencyReasons = err.reasons;
      } else if (err === undefined && typeof body.detail === "string") {
        bodyMessage = body.detail;
        if (Array.isArray(body.errors)) {
          errors = body.errors.filter(
            (error): error is ApiProblemError =>
              isObject(error) &&
              typeof error.code === "string" &&
              typeof error.pointer === "string" &&
              (error.constraint === undefined ||
                typeof error.constraint === "string"),
          );
        }
      }
    }
  } catch {
    /* No JSON body; infer the code from the status and use a localized message. */
  }
  if (!serverCode) {
    if (res.status === 400) {
      code = "validation";
    } else if (res.status === 404) {
      code = "not_found";
    } else if (res.status === 409) {
      code = "conflict";
    } else if (res.status === 422) {
      code = "precondition";
    } else if (res.status === 413) {
      code = "too_large";
    } else if (res.status === 503) {
      code = "engine_restarting";
    } else if (res.status === 501) {
      code = "not_implemented";
    }
  }
  const t = translate ?? defaultTranslate;
  let message = clientOwnedMessage(code)
    ? defaultMessage(code, t)
    : bodyMessage.length > 0
      ? bodyMessage
      : code === "internal"
        ? t("errors:http", { path: requestPath, status: res.status })
        : defaultMessage(code, t);
  if (code === "unknown") {
    message = `${serverCode}: ${message}`;
  }
  let reasons: ApiCurrencyChangeReason[] | undefined;
  if (code === "currency_change_blocked" && currencyReasons !== undefined) {
    reasons = decodeCurrencyChangeReasons(currencyReasons, t);
    message = [
      message,
      ...reasons.map((reason) => {
        const key =
          reason.kind === "pnl_limit"
            ? `pnl_limit_${reason.scope}`
            : reason.kind;
        return t(`errors:currencyChange.${key}`, {
          ...reason,
          value:
            reason.kind === "account_pnl_halt" ||
            reason.kind === "balance_pnl_halt"
              ? t(`errors:currencyChange.halt_${reason.value}`)
              : reason.value,
          axis:
            reason.kind === "pnl_limit"
              ? t(`errors:currencyChange.axis_${reason.axis}`)
              : reason.axis,
          lowerBound: reason.lowerBound || t("errors:currencyChange.unbounded"),
          upperBound: reason.upperBound || t("errors:currencyChange.unbounded"),
        });
      }),
    ].join("\n");
  }
  return new ApiError(
    message,
    code,
    res.status,
    dependents,
    account,
    asset,
    asRetryAfterSeconds(res.headers.get("Retry-After")),
    errors,
    reasons,
  );
}

const currencyChangeMessages: Record<string, string> = {
  available: "Account {{account}}: available {{asset}} balance = {{value}}.",
  held: "Account {{account}}: held {{asset}} balance = {{value}}.",
  short_proceeds:
    "Account {{account}}: short proceeds for {{asset}} = {{value}} {{currency}}.",
  incoming: "Account {{account}}: incoming {{asset}} balance = {{value}}.",
  average_entry_price:
    "Account {{account}}: average entry price for {{asset}} = {{value}}.",
  realized_pnl: "Account {{account}}: realized P&L for {{asset}} = {{value}}.",
  account_pnl: "Account {{account}}: accumulated P&L = {{value}}.",
  balance_pnl_halt:
    "Account {{account}}: P&L calculation for {{asset}} is stopped (reason: {{value}}).",
  account_pnl_halt:
    "Account {{account}}: P&L calculation is stopped (reason: {{value}}).",
  active_order:
    "Account {{account}}: active order {{order}}, status {{status}}.",
  pnl_limit_account:
    "Account {{account}}: account {{axis}} P&L limit in {{currency}}, lower bound {{lowerBound}}, upper bound {{upperBound}}.",
  pnl_limit_account_group:
    "Account {{account}}: group {{group}} {{axis}} P&L limit in {{currency}}, lower bound {{lowerBound}}, upper bound {{upperBound}}.",
  pnl_limit_global:
    "Account {{account}}: global {{axis}} P&L limit in {{currency}}, lower bound {{lowerBound}}, upper bound {{upperBound}}.",
  axis_realized: "realized",
  axis_unrealized: "unrealized",
  axis_total: "total",
  unbounded: "not set",
  invalid: "The server returned invalid currency-change diagnostics.",
  halt_missing_fx: "a required FX quote is unavailable",
  halt_missing_account_currency: "the account currency is not set",
  halt_missing_initial_pnl: "an authoritative initial P&L value is unavailable",
  halt_missing_cost_basis:
    "the position cost basis or the cost of its short proceeds is unavailable",
  halt_arithmetic_overflow:
    "exact arithmetic exceeded the supported numeric range",
};

function decodeCurrencyChangeReasons(
  value: unknown,
  t: NonNullable<ApiClientConfig["translate"]>,
): ApiCurrencyChangeReason[] {
  const required: Record<string, string[]> = {
    available: ["asset", "value"],
    held: ["asset", "value"],
    incoming: ["asset", "value"],
    short_proceeds: ["asset", "currency", "value"],
    average_entry_price: ["asset", "value"],
    realized_pnl: ["asset", "value"],
    account_pnl: ["value"],
    balance_pnl_halt: ["asset", "value"],
    account_pnl_halt: ["value"],
    active_order: ["order", "status"],
    pnl_limit: ["axis", "scope", "currency"],
  };
  if (
    !Array.isArray(value) ||
    value.some((item: unknown) => {
      if (
        !isObject(item) ||
        typeof item.account !== "string" ||
        typeof item.kind !== "string" ||
        !Object.hasOwn(required, item.kind) ||
        Object.values(item).some((field) => typeof field !== "string")
      ) {
        return true;
      }
      if (
        required[item.kind].some(
          (field) => typeof item[field] !== "string" || item[field] === "",
        )
      ) {
        return true;
      }
      if (
        (item.kind === "account_pnl_halt" ||
          item.kind === "balance_pnl_halt") &&
        ![
          "missing_fx",
          "missing_account_currency",
          "missing_initial_pnl",
          "missing_cost_basis",
          "arithmetic_overflow",
        ].includes(String(item.value))
      ) {
        return true;
      }
      return (
        item.kind === "pnl_limit" &&
        (!["realized", "unrealized", "total"].includes(String(item.axis)) ||
          !["account", "account_group", "global"].includes(
            String(item.scope),
          ) ||
          (item.scope === "account_group" && typeof item.group !== "string"))
      );
    })
  ) {
    throw new ApiError(t("errors:currencyChange.invalid"), "internal");
  }
  return value as ApiCurrencyChangeReason[];
}

function filenameFromDisposition(value: string | null): string {
  if (!value) {
    return "";
  }
  const encoded = /(?:^|;)\s*filename\*=UTF-8''([^;]+)/i.exec(value);
  if (encoded) {
    try {
      return decodeURIComponent(encoded[1]);
    } catch {
      return encoded[1];
    }
  }
  const quoted = /(?:^|;)\s*filename="([^"]+)"/i.exec(value);
  if (quoted) {
    return quoted[1];
  }
  const bare = /(?:^|;)\s*filename=([^;]+)/i.exec(value);
  return bare ? bare[1].trim() : "";
}

function fetchFor(config: ApiClientConfig): typeof fetch {
  return config.fetch ?? globalThis.fetch.bind(globalThis);
}

async function requestHeaders(
  config: ApiClientConfig,
  accept: string,
  body: unknown,
): Promise<Record<string, string>> {
  return {
    Accept: accept,
    ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
    ...config.headers,
    ...((await config.getHeaders?.()) ?? {}),
  };
}

/** Create an API client using host-provided transport configuration. */
export function createApiClient(config: ApiClientConfig): ApiClient {
  const translate = config.translate ?? defaultTranslate;

  async function failure(
    res: Response,
    requestPath: string,
  ): Promise<ApiError> {
    const err = await toApiError(res, requestPath, translate);
    if (err.code === "unauthorized") {
      config.onUnauthorized?.();
    }
    return err;
  }

  async function request(
    requestPath: string,
    opts: RequestOptions = {},
  ): Promise<unknown> {
    const { method = "GET", body, signal } = opts;
    const headers = await requestHeaders(config, "application/json", body);
    const payload = body === undefined ? undefined : JSON.stringify(body);

    let res: Response;
    try {
      res = await fetchFor(config)(requestPath, {
        method,
        headers,
        body: payload,
        signal,
      });
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") {
        throw err;
      }
      throw new ApiError(
        translate("errors:network", {
          path: requestPath,
          detail: err instanceof Error ? err.message : String(err),
        }),
        "network",
      );
    }

    if (!res.ok) {
      throw await failure(res, requestPath);
    }
    if (res.status === 204) {
      return undefined;
    }

    try {
      return (await res.json()) as unknown;
    } catch {
      throw new ApiError(
        translate("errors:invalidJson", { path: requestPath }),
        "internal",
        res.status,
      );
    }
  }

  async function requestBlob(
    requestPath: string,
    opts: {
      method?: string;
      body?: unknown;
      signal?: AbortSignal;
      accept: string;
      fallbackFilename: string;
    },
  ): Promise<{ blob: Blob; filename: string }> {
    const { method = "GET", body, signal, accept, fallbackFilename } = opts;
    const headers = await requestHeaders(config, accept, body);
    const payload = body === undefined ? undefined : JSON.stringify(body);

    let res: Response;
    try {
      res = await fetchFor(config)(requestPath, {
        method,
        headers,
        body: payload,
        signal,
      });
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") {
        throw err;
      }
      throw new ApiError(
        translate("errors:network", {
          path: requestPath,
          detail: err instanceof Error ? err.message : String(err),
        }),
        "network",
      );
    }

    if (!res.ok) {
      throw await failure(res, requestPath);
    }
    const filename = filenameFromDisposition(
      res.headers.get("Content-Disposition"),
    );
    const blob = await res.blob();
    return { blob, filename: filename || fallbackFilename };
  }

  return {
    baseUrl: config.baseUrl,
    request,
    requestBlob,
  };
}
