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

import { createElement } from "react";

import {
  BUILT_IN_POLICY_FIELDS,
  type BuiltInPolicy,
} from "@/api/builtInPolicies";
import type { SpotFundsPnlPolicy } from "@/api/spotFundsPnlPolicies";
import type { Account, Group, Limit } from "@/api/types";
import {
  registerPolicy,
  registerRowAction,
  registerScope,
  type PolicyGroup,
} from "@/framework";
import { siteLink, type Article } from "@/lib/siteLinks";
import type { OfficerDefaultPageId } from "@/register";
import {
  AccountAuditAction,
  AccountDeleteAction,
  AccountPoliciesAction,
  AccountPositionsAction,
  AccountTradingAction,
  GroupDeleteAction,
  LimitDeleteAction,
  LimitEditAction,
  type AccountRowActionContext,
  type GroupRowActionContext,
  type LimitRowActionContext,
} from "@/pages/rowActions";

/** Register a built-in policy showing every field it has. */
function registerBuiltInPolicy(
  id: BuiltInPolicy,
  allowedScopes: string[],
  group: PolicyGroup | null,
  wikiUrl: string,
  article: Article,
): void {
  const fields = BUILT_IN_POLICY_FIELDS[id];
  registerPolicy({
    id,
    allowedScopes,
    kinds: fields.map((kind) => ({ kind })),
    catalog: {
      wikiUrl,
      article,
      group,
      fields: fields.map((key) => ({ key })),
    },
  });
}

/** Register the built-in vocabulary used by pages and validation. */
export function registerAppVocabulary(): void {
  registerScope("broker");
  registerScope("global");
  registerScope("asset");
  registerScope("account");
  registerScope("account_group");
  registerScope("account_asset");
  registerScope("underlying_asset");
  registerScope("settlement_asset");
  registerScope("account_underlying_asset");
  registerScope("account_settlement_asset");

  registerBuiltInPolicy(
    "rate_limit",
    ["broker", "asset", "account", "account_asset"],
    "orders",
    siteLink("wiki", "/Policies/", "ratelimitpolicy"),
    { slug: "order-size-and-rate", section: "too-many" },
  );
  registerBuiltInPolicy(
    "order_size_limit",
    [
      "broker",
      "underlying_asset",
      "settlement_asset",
      "account_underlying_asset",
      "account_settlement_asset",
    ],
    "orders",
    siteLink("wiki", "/Policies/", "ordersizelimitpolicy"),
    { slug: "order-size-and-rate", section: "extra-zero" },
  );
  registerBuiltInPolicy(
    "position_limit",
    ["account_asset"],
    "orders",
    siteLink("wiki", "/Spot-Funds/", "position-limit"),
    { slug: "positions-and-short-sales", section: "set-the-limit" },
  );
  for (const [id, anchor] of [
    ["spot_funds_pnl_bounds_kill_switch", "self-computed-pnl-kill-switch"],
    [
      "spot_funds_unrealized_pnl_bounds_kill_switch",
      "unrealized-and-total-pnl-bounds",
    ],
    [
      "spot_funds_total_pnl_bounds_kill_switch",
      "unrealized-and-total-pnl-bounds",
    ],
  ] satisfies [SpotFundsPnlPolicy, string][]) {
    registerBuiltInPolicy(
      id,
      ["global", "account_group", "account"],
      "pnl",
      siteLink("wiki", "/Spot-Funds/", anchor),
      { slug: "loss-limit", section: "three-kinds" },
    );
  }
  registerBuiltInPolicy(
    "spot_funds_limit_mode",
    ["global"],
    null,
    siteLink("wiki", "/Spot-Funds/", "funds-limit-mode"),
    { slug: "fund-check-modes" },
  );
}

/** Register the built-in row actions used by the default pages. */
export function registerAppRowActions(
  pages: readonly OfficerDefaultPageId[],
): void {
  if (pages.includes("accounts")) {
    registerRowAction<Account, AccountRowActionContext>({
      id: "account-positions",
      kind: "account",
      order: 10,
      render: (account, ctx) =>
        createElement(AccountPositionsAction, { account, ctx }),
    });
    registerRowAction<Account, AccountRowActionContext>({
      id: "account-trading",
      kind: "account",
      order: 20,
      render: (account, ctx) =>
        createElement(AccountTradingAction, { account, ctx }),
    });
    registerRowAction<Account, AccountRowActionContext>({
      id: "account-policies",
      kind: "account",
      order: 30,
      render: (account, ctx) =>
        createElement(AccountPoliciesAction, { account, ctx }),
    });
    registerRowAction<Account, AccountRowActionContext>({
      id: "account-audit",
      kind: "account",
      order: 40,
      render: (account, ctx) =>
        createElement(AccountAuditAction, { account, ctx }),
    });
    registerRowAction<Account, AccountRowActionContext>({
      id: "account-delete",
      kind: "account",
      order: 70,
      render: (account, ctx) =>
        createElement(AccountDeleteAction, { account, ctx }),
    });
    registerRowAction<Group, GroupRowActionContext>({
      id: "group-delete",
      kind: "group",
      order: 30,
      render: (group, ctx) => createElement(GroupDeleteAction, { group, ctx }),
    });
  }
  if (pages.includes("policies")) {
    registerRowAction<Limit, LimitRowActionContext>({
      id: "limit-edit",
      kind: "limit",
      order: 10,
      render: (limit, ctx) => createElement(LimitEditAction, { limit, ctx }),
    });
    registerRowAction<Limit, LimitRowActionContext>({
      id: "limit-delete",
      kind: "limit",
      order: 20,
      render: (limit, ctx) => createElement(LimitDeleteAction, { limit, ctx }),
    });
  }
}
