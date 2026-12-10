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

// Client-side mirrors of the backend's domain.Validate* rules. The backend is
// authoritative; these only catch obvious mistakes before a request goes out
// and drive the form hints. They must not diverge from the contract.

import { isBuiltInPolicyField } from "@/api/builtInPolicies";
import { isSpotFundsPnlPolicy } from "@/api/spotFundsPnlPolicies";
import type { Limit } from "@/api/types";
import {
  getAllowedScopes,
  getPolicyKinds,
  isPolicy,
  isScope,
  scopeHasAccount,
  scopeHasAsset,
  type Policy,
  type Scope,
} from "@/api/vocabulary";
import {
  isRuleMode,
  isSpotFundsLimitMode,
  limitPolicyHasMode,
} from "@/framework/registries/vocabulary";
import { isUnpaddedDecimalString } from "@/lib/numberStep";

const MAX_ACCOUNT_LEN = 64;
const MAX_ASSET_LEN = 32;
const MAX_ORDERS_CAP = 1e9;
const MAX_WINDOW_HOURS = 24;
const SPOT_FUNDS_LIMIT_MODE_POLICY = "spot_funds_limit_mode";

/**
 * A localizable validation failure. `key` names a key in the `validation`
 * namespace; `values` carries the i18next interpolation values. Callers render
 * it with `t(err.key, err.values)`. Returning a key instead of an English
 * string keeps these client-side mirrors language-agnostic - the rules and
 * thresholds stay here, the wording lives in the catalog.
 */
export type FieldError = {
  key: string;
  values?: Record<string, string | number>;
};

/** Validate an account id: non-empty, <= 64 chars, printable, no
 *  leading/trailing whitespace. Returns a {@link FieldError} or null. */
export function validateAccountID(id: string): FieldError | null {
  if (id.length === 0) {
    return { key: "account.required" };
  }
  if (id.length > MAX_ACCOUNT_LEN) {
    return { key: "account.tooLong", values: { max: MAX_ACCOUNT_LEN } };
  }
  if (id !== id.trim()) {
    return { key: "account.whitespace" };
  }
  // Printable: reject ASCII control characters and DEL.
  for (const ch of id) {
    const code = ch.codePointAt(0) ?? 0;
    if (code < 0x20 || code === 0x7f) {
      return { key: "account.printable" };
    }
  }
  return null;
}

/** Validate an asset symbol: non-empty, no whitespace, <= 32 chars. */
export function validateAsset(asset: string): FieldError | null {
  if (asset.length === 0) {
    return { key: "asset.required" };
  }
  if (asset.length > MAX_ASSET_LEN) {
    return { key: "asset.tooLong", values: { max: MAX_ASSET_LEN } };
  }
  if (/\s/.test(asset)) {
    return { key: "asset.whitespace" };
  }
  return null;
}

function validateAccountGroup(group: string): FieldError | null {
  if (group.length === 0) {
    return { key: "accountGroup.required" };
  }
  if (group.length > MAX_ACCOUNT_LEN) {
    return { key: "accountGroup.tooLong", values: { max: MAX_ACCOUNT_LEN } };
  }
  if (group !== group.trim()) {
    return { key: "accountGroup.whitespace" };
  }
  for (const ch of group) {
    const code = ch.codePointAt(0) ?? 0;
    if (code < 0x20 || code === 0x7f) {
      return { key: "accountGroup.printable" };
    }
  }
  return null;
}

/** True when a validated decimal string has at least one non-zero digit. The
 *  sign and decimal point carry no magnitude, so a value is zero iff every
 *  digit is "0". Works on the string directly to avoid float rounding on
 *  financial values. */
function isZeroDecimal(value: string): boolean {
  return !/[1-9]/.test(value);
}

function isPositiveDecimal(value: string): boolean {
  if (!isUnpaddedDecimalString(value)) {
    return false;
  }
  const trimmed = value.trim();
  return !trimmed.startsWith("-") && !isZeroDecimal(trimmed);
}

function isPositiveInteger(value: string): boolean {
  return /^\d+$/.test(value.trim()) && /[1-9]/.test(value.trim());
}

/** Compare two validated decimal strings without parsing to float, so exact
 *  financial values keep full precision. Returns a negative number when
 *  `a < b`, zero when equal, and a positive number when `a > b`. Inputs must
 *  already satisfy {@link isUnpaddedDecimalString}. */
function compareDecimal(a: string, b: string): number {
  const sign = (value: string): number => {
    const t = value.trim();
    if (isZeroDecimal(t)) {
      return 0;
    }
    return t.startsWith("-") ? -1 : 1;
  };
  const signA = sign(a);
  const signB = sign(b);
  if (signA !== signB) {
    return signA - signB;
  }
  if (signA === 0) {
    return 0;
  }
  return signA * compareMagnitude(a, b);
}

/** Compare the magnitudes of two validated decimal strings, ignoring sign.
 *  Returns -1, 0, or 1. */
function compareMagnitude(a: string, b: string): number {
  const split = (value: string): [string, string] => {
    const t = value.trim().replace(/^[+-]/, "");
    const dot = t.indexOf(".");
    if (dot < 0) {
      return [t, ""];
    }
    return [t.slice(0, dot), t.slice(dot + 1)];
  };
  const [intA, fracA] = split(a);
  const [intB, fracB] = split(b);
  const trimLeadZeros = (s: string): string => s.replace(/^0+/, "");
  const wholeA = trimLeadZeros(intA);
  const wholeB = trimLeadZeros(intB);
  if (wholeA.length !== wholeB.length) {
    return wholeA.length < wholeB.length ? -1 : 1;
  }
  if (wholeA !== wholeB) {
    return wholeA < wholeB ? -1 : 1;
  }
  const width = Math.max(fracA.length, fracB.length);
  const padA = fracA.padEnd(width, "0");
  const padB = fracB.padEnd(width, "0");
  if (padA === padB) {
    return 0;
  }
  return padA < padB ? -1 : 1;
}

/** Parse a Go duration string ("1s", "500ms", "2h30m") into seconds, or null
 *  when it is not a well-formed, strictly-positive duration. */
export function parseGoDurationSeconds(value: string): number | null {
  const text = value.trim();
  if (text.length === 0 || text === "0") {
    return null;
  }
  const unit: Record<string, number> = {
    ns: 1e-9,
    us: 1e-6,
    µs: 1e-6,
    ms: 1e-3,
    s: 1,
    m: 60,
    h: 3600,
  };
  const re = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g;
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

/** Validate one kind/value pair for a policy. Returns a {@link FieldError} or
 *  null. */
export function validateKindValue(
  policy: Policy,
  kind: string,
  value: string,
): FieldError | null {
  if (!getPolicyKinds(policy).some((spec) => spec.kind === kind)) {
    return { key: "kind.notAllowed", values: { kind, policy } };
  }
  switch (kind) {
    case "max_orders": {
      if (!isPositiveInteger(value)) {
        return { key: "kind.maxOrders.integer" };
      }
      if (parseInt(value, 10) > MAX_ORDERS_CAP) {
        return { key: "kind.maxOrders.cap" };
      }
      return null;
    }
    case "window": {
      const secs = parseGoDurationSeconds(value);
      if (secs === null) {
        return { key: "kind.window.duration" };
      }
      if (secs > MAX_WINDOW_HOURS * 3600) {
        return { key: "kind.window.cap" };
      }
      return null;
    }
    case "max_quantity":
    case "max_notional": {
      if (!isPositiveDecimal(value)) {
        return { key: "kind.positiveDecimal", values: { kind } };
      }
      return null;
    }
    case "max_position":
    case "max_short": {
      if (!isUnpaddedDecimalString(value) || value.trim().startsWith("-")) {
        return { key: "kind.nonNegativeDecimal", values: { kind } };
      }
      return null;
    }
    case "lower_bound":
    case "upper_bound": {
      if (!isUnpaddedDecimalString(value)) {
        return { key: "kind.decimal", values: { kind } };
      }
      return null;
    }
    case "currency":
      return validateAsset(value);
    case "mode":
      return isSpotFundsLimitMode(value) ? null : { key: "kind.mode" };
    default:
      return { key: "kind.unknown", values: { kind } };
  }
}

/**
 * Validate a full barrier against the cross-layer vocabulary: policy, scope,
 * the account/asset axes, and the per-policy kind set. Returns the first
 * {@link FieldError}, or null when the barrier is well-formed. Only an empty
 * value is unset; whitespace is refused text. A field of the policy that its
 * registration hides is accepted only as stored in `source`, the barrier being
 * edited, and in any spelling, since the server accepted it.
 */
export function validateLimit(
  limit: Limit,
  source: Limit | null = null,
): FieldError | null {
  if (!isPolicy(limit.policy)) {
    return { key: "limit.unknownPolicy", values: { policy: limit.policy } };
  }
  const policy: Policy = limit.policy;
  if (limitPolicyHasMode(policy)) {
    if (!isRuleMode(limit.mode)) {
      return { key: "limit.ruleModeInvalid" };
    }
  } else if (limit.mode !== null) {
    return { key: "limit.policyNoMode", values: { policy } };
  }
  const isSpotFundsPnl = isSpotFundsPnlPolicy(policy);

  if (!isScope(limit.scope)) {
    return { key: "limit.unknownScope", values: { scope: limit.scope } };
  }
  const scope: Scope = limit.scope;

  if (!getAllowedScopes(policy).includes(scope)) {
    return { key: "limit.scopeNotAllowed", values: { scope, policy } };
  }

  if (scopeHasAccount(scope)) {
    const err = validateAccountID(limit.account);
    if (err) {
      return err;
    }
  } else if (limit.account.length > 0) {
    return { key: "limit.scopeNoAccount", values: { scope } };
  }

  if (scopeHasAsset(scope)) {
    const err = validateAsset(limit.asset);
    if (err) {
      return err;
    }
  } else if (limit.asset.length > 0) {
    return { key: "limit.scopeNoAsset", values: { scope } };
  }

  if (isSpotFundsPnl) {
    const accountGroup = limit.accountGroup.trim();
    if (scope === "account_group") {
      const err = validateAccountGroup(accountGroup);
      if (err) {
        return err;
      }
    } else if (accountGroup.length > 0) {
      return { key: "limit.scopeNoAccountGroup", values: { scope } };
    }
  } else {
    if (limit.accountGroup.trim().length > 0) {
      return { key: "limit.policyNoAccountGroup", values: { policy } };
    }
  }

  const kinds = Object.keys(limit.values).filter((k) => limit.values[k] !== "");

  if (policy === "rate_limit") {
    if (!kinds.includes("max_orders") || !kinds.includes("window")) {
      return { key: "limit.rateLimitRequires" };
    }
  } else if (policy === "order_size_limit") {
    if (kinds.length === 0) {
      return { key: "limit.orderSizeRequires" };
    }
    const isUnderlyingScope =
      scope === "underlying_asset" || scope === "account_underlying_asset";
    const isSettlementScope =
      scope === "settlement_asset" || scope === "account_settlement_asset";
    if (isUnderlyingScope && !kinds.includes("max_quantity")) {
      return { key: "limit.orderSizeUnderlyingRequires" };
    }
    if (isUnderlyingScope && kinds.includes("max_notional")) {
      return { key: "limit.orderSizeUnderlyingNoNotional" };
    }
    if (isSettlementScope && !kinds.includes("max_notional")) {
      return { key: "limit.orderSizeSettlementRequires" };
    }
    if (isSettlementScope && kinds.includes("max_quantity")) {
      return { key: "limit.orderSizeSettlementNoQuantity" };
    }
  } else if (policy === "position_limit") {
    if (!kinds.includes("max_position") && !kinds.includes("max_short")) {
      return { key: "limit.positionRequires" };
    }
  } else if (isSpotFundsPnl) {
    if ((limit.values.currency ?? "").trim() === "") {
      return { key: "limit.pnlCurrencyRequired", values: { policy } };
    }
    const hasBound =
      kinds.includes("lower_bound") || kinds.includes("upper_bound");
    if (!hasBound) {
      return { key: "limit.pnlRequires", values: { policy } };
    }
  } else if (policy === SPOT_FUNDS_LIMIT_MODE_POLICY) {
    if ((limit.values.mode ?? "").trim() === "") {
      return { key: "limit.modeRequired" };
    }
  }

  const registered = getPolicyKinds(policy);
  for (const kind of kinds) {
    if (
      source?.values[kind] === limit.values[kind] &&
      isBuiltInPolicyField(policy, kind) &&
      !registered.some((spec) => spec.kind === kind)
    ) {
      continue;
    }
    const err = validateKindValue(policy, kind, limit.values[kind]);
    if (err) {
      return err;
    }
  }

  // pnl: when both bounds are present, lower <= upper. Compared as exact
  // decimal strings so high-precision bounds keep full precision. A hidden
  // bound in a spelling the panel cannot compare is left to the server.
  if (
    isSpotFundsPnl &&
    kinds.includes("lower_bound") &&
    kinds.includes("upper_bound")
  ) {
    const lower = limit.values["lower_bound"];
    const upper = limit.values["upper_bound"];
    if (
      isUnpaddedDecimalString(lower) &&
      isUnpaddedDecimalString(upper) &&
      compareDecimal(lower, upper) > 0
    ) {
      return { key: "limit.pnlBoundOrder" };
    }
  }

  return null;
}
