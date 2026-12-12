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

const PNL_FIELDS = ["currency", "lower_bound", "upper_bound"];

/** The value fields of each built-in policy. Its default registration shows
 *  them all and a write carries them all; a host's own registration may show
 *  fewer. */
export const BUILT_IN_POLICY_FIELDS = {
  rate_limit: ["max_orders", "window"],
  order_size_limit: ["max_quantity", "max_notional"],
  position_limit: ["max_position", "max_short"],
  spot_funds_pnl_bounds_kill_switch: PNL_FIELDS,
  spot_funds_unrealized_pnl_bounds_kill_switch: PNL_FIELDS,
  spot_funds_total_pnl_bounds_kill_switch: PNL_FIELDS,
  spot_funds_limit_mode: ["mode"],
};

/** The value fields that hold a decimal. The other ones are a count, a
 *  duration, a currency and a mode. */
export const DECIMAL_POLICY_FIELDS: ReadonlySet<string> = new Set([
  "max_quantity",
  "max_notional",
  "max_position",
  "max_short",
  "lower_bound",
  "upper_bound",
]);

export type BuiltInPolicy = keyof typeof BUILT_IN_POLICY_FIELDS;

/** Whether field is a value field of the built-in policy. */
export function isBuiltInPolicyField(policy: string, field: string): boolean {
  const fields: Partial<Record<string, string[]>> = BUILT_IN_POLICY_FIELDS;
  return fields[policy]?.includes(field) ?? false;
}
