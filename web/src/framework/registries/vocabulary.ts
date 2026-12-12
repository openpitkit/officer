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

import type { TFunction } from "i18next";

import { isSpotFundsPnlPolicy } from "../../api/spotFundsPnlPolicies";
import { articleLink, type Article } from "../../lib/siteLinks";

export type Policy = string;
export type Scope = string;

/** Semantic groups of policies available for selection. */
export type PolicyGroup = "orders" | "pnl" | "approval";

export interface KindSpec {
  kind: string;
}

export interface PolicyField {
  key: string;
}

export interface PolicyCatalogEntry {
  id: string;
  group: PolicyGroup | null;
  wikiUrl: string;
  /** The article of the Officer site on the policy, linked instead of
   *  `wikiUrl`. */
  article?: Article;
  fields: PolicyField[];
}

export interface PolicyRegistration {
  id: string;
  allowedScopes: string[];
  kinds: KindSpec[];
  catalog: {
    group: PolicyGroup | null;
    wikiUrl: string;
    /** The article of the Officer site on the policy, linked instead of
     *  `wikiUrl`. */
    article?: Article;
    fields: PolicyField[];
  };
}

const scopes = new Map<string, number>();
const policies = new Map<
  string,
  { policy: PolicyRegistration; sequence: number }
>();
let nextScopeSequence = 0;
let nextPolicySequence = 0;

export function registerScope(id: string): void {
  const existing = scopes.get(id);
  scopes.set(id, existing ?? nextScopeSequence++);
}

export function unregisterScope(id: string): void {
  scopes.delete(id);
}

export function registerPolicy(policy: PolicyRegistration): void {
  const existing = policies.get(policy.id);
  policies.set(policy.id, {
    policy,
    sequence: existing?.sequence ?? nextPolicySequence++,
  });
}

export function unregisterPolicy(id: string): void {
  policies.delete(id);
}

export function getScopes(): string[] {
  return Array.from(scopes.entries())
    .sort((left, right) => left[1] - right[1])
    .map(([id]) => id);
}

export function getPolicies(): string[] {
  return Array.from(policies.values())
    .sort((left, right) => left.sequence - right.sequence)
    .map(({ policy }) => policy.id);
}

export function getAllowedScopes(policyId: string): string[] {
  return [...(policies.get(policyId)?.policy.allowedScopes ?? [])];
}

export function getPolicyKinds(policyId: string): KindSpec[] {
  return [...(policies.get(policyId)?.policy.kinds ?? [])];
}

export function getPolicyCatalogEntry(
  id: string,
): PolicyCatalogEntry | undefined {
  const entry = policies.get(id)?.policy.catalog;
  if (!entry) {
    return undefined;
  }
  return {
    id,
    group: entry.group,
    wikiUrl: entry.wikiUrl,
    article: entry.article,
    fields: [...entry.fields],
  };
}

export function isPolicy(value: string): value is Policy {
  return policies.has(value);
}

/** Whether the policy's barrier key includes a rule mode. */
export function limitPolicyHasMode(policy: string): boolean {
  return (
    policy === "rate_limit" ||
    policy === "order_size_limit" ||
    policy === "position_limit" ||
    isSpotFundsPnlPolicy(policy)
  );
}

export function isScope(value: string): value is Scope {
  return scopes.has(value);
}

export function scopeHasAccount(scope: string): boolean {
  return (
    scope === "account" ||
    scope === "account_asset" ||
    scope === "account_underlying_asset" ||
    scope === "account_settlement_asset"
  );
}

export function scopeHasAsset(scope: string): boolean {
  return (
    scope === "asset" ||
    scope === "account_asset" ||
    scope === "underlying_asset" ||
    scope === "settlement_asset" ||
    scope === "account_underlying_asset" ||
    scope === "account_settlement_asset"
  );
}

/** Every adjustment type, in the order the panel offers them. */
export const ADJUSTMENT_TYPES = [
  "venue_fee",
  "deposit",
  "withdrawal",
  "correction",
] as const;

/** What an adjustment books (mirrors domain.AdjustmentType): a fee or charge a
 *  trading venue booked, a deposit, a withdrawal, or a manual correction of
 *  the books. Every adjustment carries one; there is no default. Derived from
 *  ADJUSTMENT_TYPES so the union and the list cannot drift apart. */
export type AdjustmentType = (typeof ADJUSTMENT_TYPES)[number];

/** Every Spot Funds limit mode, in the order the panel offers them. */
export const SPOT_FUNDS_LIMIT_MODES = [
  "enforce",
  "review_without_hold",
  "review_with_hold",
  "track_only",
] as const;

/** The value of the Officer-level spot_funds_limit_mode policy (mirrors
 *  domain.SpotFundsLimitMode): enforce refuses an order the funds cannot
 *  cover, review modes defer the order to an operator, and track_only
 *  accounts without refusing on funds. No mode checks the holdings of a sale
 *  under a position barrier's maxShort, or the funds for the part of a buy
 *  within the open short that the asset's positive incoming, usually from open
 *  buys, does not cover yet. */
export type SpotFundsLimitMode = (typeof SPOT_FUNDS_LIMIT_MODES)[number];

/** True when value is one of SPOT_FUNDS_LIMIT_MODES. */
export function isSpotFundsLimitMode(
  value: unknown,
): value is SpotFundsLimitMode {
  return (
    typeof value === "string" &&
    (SPOT_FUNDS_LIMIT_MODES as readonly string[]).includes(value)
  );
}

/** Every rule mode, in the order the panel offers them. */
export const RULE_MODES = [
  "reject",
  "review_without_hold",
  "review_with_hold",
] as const;

/** The mode of a barrier, mirroring domain.RuleMode. */
export type RuleMode = (typeof RULE_MODES)[number];

/** True when value is one of RULE_MODES. */
export function isRuleMode(value: unknown): value is RuleMode {
  return (
    typeof value === "string" &&
    (RULE_MODES as readonly string[]).includes(value)
  );
}

/** Every mode that can produce a review mark. */
export const REVIEW_MARK_MODES = [
  "review_without_hold",
  "review_with_hold",
] as const;

/** The mode of a review mark, derived from REVIEW_MARK_MODES so the union and
 *  the list cannot drift apart. Reject mode never produces a review mark. */
export type ReviewMarkMode = (typeof REVIEW_MARK_MODES)[number];

/** True when value is one of REVIEW_MARK_MODES. */
export function isReviewMarkMode(value: unknown): value is ReviewMarkMode {
  return (
    typeof value === "string" &&
    (REVIEW_MARK_MODES as readonly string[]).includes(value)
  );
}

export function adjustmentTypeLabel(t: TFunction, id: AdjustmentType): string {
  return t(`domain:adjustmentType.${id}`);
}

/** The shared domain label for a barrier or review mark's rule mode. */
export function ruleModeLabel(t: TFunction, mode: RuleMode): string {
  return t(`domain:ruleMode.${mode}`);
}

export function kindHint(t: TFunction, policy: string, kind: string): string {
  return t(`domain:kindHint.${policy}.${kind}`);
}

export function policyCatalogLabel(t: TFunction, id: string): string {
  return t(`domain:policy.${id}.label`);
}

export function policyCatalogDescription(t: TFunction, id: string): string {
  return t(`domain:policy.${id}.description`);
}

/** The page that explains a policy, in `language` where it is an article. */
export function policyDetailsHref(
  { article, wikiUrl }: PolicyCatalogEntry,
  language: string,
): string {
  return article === undefined ? wikiUrl : articleLink(language, article);
}

export function policyFieldHint(
  t: TFunction,
  policyId: string,
  fieldKey: string,
): string {
  return t(`domain:policyField.${policyId}.${fieldKey}.hint`, {
    defaultValue: "",
  });
}

export function resetVocabulary(): void {
  scopes.clear();
  policies.clear();
  nextScopeSequence = 0;
  nextPolicySequence = 0;
}
