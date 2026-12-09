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
      currency: "USD",
      lower_bound: "-1",
      upper_bound: "1",
      mode: "enforce",
    },
  };
}

// The path the client sends a limit write to; the request is not answered.
async function writePath(
  operation: "addLimit" | "putLimit",
  policy: string,
): Promise<string> {
  const request = vi.fn().mockRejectedValue(new Error("stop"));
  const client: ApiClient = {
    baseUrl: "/app/api/v1",
    request,
    requestBlob: vi.fn(),
  };
  await expect(
    createOfficerApi(client)[operation](limitOf(policy), "reject", "reject"),
  ).rejects.toThrow("stop");
  return String(request.mock.calls[0][0]);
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
