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

import { accountScope } from "@/lib/accountScope";

/**
 * The digits a P&L value is shown with: as received while accounts are shown,
 * without the zeros that end its fraction in single-account mode. A text that
 * is not a plain decimal comes back as it is.
 */
export function pnlDigits(value: string): string {
  if (accountScope().showsAccounts) {
    return value;
  }
  return value.replace(/^([+-]?\d+)(?:\.0+|(\.\d*[1-9])0+)$/, "$1$2");
}

/** The reasons of a refused currency change whose `value` is a P&L amount. */
const PNL_REASON_KEYS = new Set([
  "errors:currencyChange.realized_pnl",
  "errors:currencyChange.account_pnl",
]);

/** The parameters of a translated API message, with a P&L amount among them
 *  given its shown digits. */
export function withPnlDigits(
  key: string,
  params?: Record<string, unknown>,
): Record<string, unknown> | undefined {
  return PNL_REASON_KEYS.has(key) && typeof params?.value === "string"
    ? { ...params, value: pnlDigits(params.value) }
    : params;
}
