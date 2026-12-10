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

import { describe, expect, it, vi } from "vitest";

import { BUILT_IN_POLICY_FIELDS } from "@/api/builtInPolicies";
import type { Limit } from "@/api/types";
import type { ApiClient } from "./createApiClient";
import { createOfficerApi, limitRouteId } from "./officerApi";

// Every policy with the path segment under /limits that serves it.
const SEGMENTS: [string, string][] = [
  ["rate_limit", "rate"],
  ["order_size_limit", "order-size"],
  ["position_limit", "position"],
  ["spot_funds_pnl_bounds_kill_switch", "spot-funds-pnl-bounds"],
  [
    "spot_funds_unrealized_pnl_bounds_kill_switch",
    "spot-funds-unrealized-pnl-bounds",
  ],
  ["spot_funds_total_pnl_bounds_kill_switch", "spot-funds-total-pnl-bounds"],
];

function limitOf(policy: string): Limit {
  return {
    policy,
    mode: policy === "spot_funds_limit_mode" ? null : "reject",
    scope: "global",
    account: "",
    accountGroup: "",
    asset: "",
    values: {
      window: "1m",
      max_orders: "20",
      max_quantity: "1",
      max_position: "1",
      max_short: "1",
      currency: "USD",
      lower_bound: "-1",
      upper_bound: "1",
      mode: "enforce",
    },
  };
}

// The request the client sends for a limit write; it is not answered.
async function writeRequest(
  operation: "addLimit" | "putLimit",
  limit: Limit,
): Promise<unknown[]> {
  const request = vi.fn().mockRejectedValue(new Error("stop"));
  const client: ApiClient = {
    baseUrl: "/app/api/v1",
    request,
    requestBlob: vi.fn(),
  };
  await expect(
    createOfficerApi(client)[operation](limit, "reject", "reject"),
  ).rejects.toThrow("stop");
  return request.mock.calls[0];
}

async function writePath(
  operation: "addLimit" | "putLimit",
  policy: string,
): Promise<string> {
  return String((await writeRequest(operation, limitOf(policy)))[0]);
}

describe("limitRouteId", () => {
  it.each([
    ["rate_limit", "post", "limits.rate.post"],
    ["rate_limit", "put", "limits.rate.put"],
    ["order_size_limit", "post", "limits.order-size.post"],
    ["order_size_limit", "put", "limits.order-size.put"],
    ["position_limit", "post", "limits.position.post"],
    ["position_limit", "put", "limits.position.put"],
    [
      "spot_funds_pnl_bounds_kill_switch",
      "post",
      "limits.spot-funds-pnl-bounds.post",
    ],
    [
      "spot_funds_pnl_bounds_kill_switch",
      "put",
      "limits.spot-funds-pnl-bounds.put",
    ],
    [
      "spot_funds_unrealized_pnl_bounds_kill_switch",
      "post",
      "limits.spot-funds-unrealized-pnl-bounds.post",
    ],
    [
      "spot_funds_unrealized_pnl_bounds_kill_switch",
      "put",
      "limits.spot-funds-unrealized-pnl-bounds.put",
    ],
    [
      "spot_funds_total_pnl_bounds_kill_switch",
      "post",
      "limits.spot-funds-total-pnl-bounds.post",
    ],
    [
      "spot_funds_total_pnl_bounds_kill_switch",
      "put",
      "limits.spot-funds-total-pnl-bounds.put",
    ],
    ["spot_funds_limit_mode", "put", "limits.spot-funds-limit-mode.put"],
  ] as const)("maps %s %s to %s", (policy, method, id) => {
    expect(limitRouteId(policy, method)).toBe(id);
  });

  it("has no add route for the Spot Funds limit mode", () => {
    expect(limitRouteId("spot_funds_limit_mode", "post")).toBeUndefined();
  });

  it("has no route for an unknown policy", () => {
    expect(limitRouteId("no_such_policy", "post")).toBeUndefined();
    expect(limitRouteId("no_such_policy", "put")).toBeUndefined();
  });

  it.each(SEGMENTS)(
    "shares the %s segment with the request path",
    async (policy, segment) => {
      expect(await writePath("addLimit", policy)).toBe(
        `/app/api/v1/limits/${segment}`,
      );
      expect(limitRouteId(policy, "post")).toBe(`limits.${segment}.post`);
      expect(await writePath("putLimit", policy)).toBe(
        `/app/api/v1/limits/${segment}`,
      );
      expect(limitRouteId(policy, "put")).toBe(`limits.${segment}.put`);
    },
  );

  it("shares the Spot Funds limit mode segment with the request path", async () => {
    expect(await writePath("putLimit", "spot_funds_limit_mode")).toBe(
      "/app/api/v1/limits/spot-funds-limit-mode",
    );
  });
});

describe("built-in policy fields", () => {
  // Each field with a value and the property and value a write sends for it.
  const WIRE: Record<string, [string, string, string | number]> = {
    window: ["1m", "windowMs", 60_000],
    max_orders: ["20", "maxOrders", 20],
    max_quantity: ["2", "maxQuantity", "2"],
    max_notional: ["3", "maxNotional", "3"],
    max_position: ["4", "maxPosition", "4"],
    max_short: ["5", "maxShort", "5"],
    currency: ["USD", "currency", "USD"],
    lower_bound: ["-6", "lowerBound", "-6"],
    upper_bound: ["7", "upperBound", "7"],
    mode: ["track_only", "mode", "track_only"],
  };

  it.each(Object.entries(BUILT_IN_POLICY_FIELDS))(
    "writes exactly the fields of %s",
    async (policy, fields) => {
      const limit = {
        ...limitOf(policy),
        values: Object.fromEntries(
          fields.map((field) => [field, WIRE[field][0]]),
        ),
      };
      const [, options] = await writeRequest("putLimit", limit);
      const { body } = options as { body: Record<string, unknown> };
      const key = ["scope", "account", "accountGroup", "asset"];
      const sent = Object.entries(body).filter(([name]) => !key.includes(name));
      expect(Object.fromEntries(sent)).toEqual({
        ...(limit.mode === null ? {} : { mode: limit.mode }),
        ...Object.fromEntries(fields.map((field) => WIRE[field].slice(1))),
      });
    },
  );
});

describe("position ceilings", () => {
  const client = (answer: unknown): ApiClient => ({
    baseUrl: "/app/api/v1",
    request: vi.fn().mockResolvedValue(answer),
    requestBlob: vi.fn(),
  });
  const key = { mode: "reject", scope: "account_asset", account: "acc-1" };

  it.each([
    ["10.50", ""],
    ["", "0"],
    ["10.50", "4"],
  ])("reads a row holding %j and %j", async (maxPosition, maxShort) => {
    const values = { max_position: maxPosition, max_short: maxShort };
    const page = await createOfficerApi(
      client({
        policies: [
          {
            ...key,
            kind: "position_limit",
            asset: "AAPL",
            values: { position: { maxPosition, maxShort } },
          },
        ],
        total: 1,
      }),
    ).fetchPoliciesPage({ policy: "position" });
    expect(page.items.map((limit) => limit.values)).toEqual([values]);

    const state = await createOfficerApi(
      client({
        account: {
          status: "active",
          code: "acc-1",
          blocked: false,
          blockSource: "none",
          blockReason: "",
          accountBlocked: false,
          accountBlockReason: "",
          groupBlocked: false,
          groupBlockReason: "",
        },
        limits: {
          positionLimits: [{ ...key, asset: "AAPL", maxPosition, maxShort }],
        },
      }),
    ).fetchAccountState("acc-1");
    expect(state.limits.map((limit) => limit.values)).toEqual([values]);
  });
});
