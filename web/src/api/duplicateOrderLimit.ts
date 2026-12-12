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

import { invalid, isRecord } from "@/api/decode";
import { usePolling } from "@/api/usePolling";
import { useApiClient, type ApiClient } from "@/framework";

const path = "/limits/duplicate-orders";

export type DuplicateOrderLimit =
  | { enabled: false }
  | { enabled: true; threshold: number; windowMs: number };

function integerInRange(
  value: unknown,
  min: number,
  max: number,
): value is number {
  return (
    typeof value === "number" &&
    Number.isSafeInteger(value) &&
    value >= min &&
    value <= max
  );
}

/** A threshold of one would reject the first attempt. */
export function isDuplicateThreshold(value: unknown): value is number {
  return integerInRange(value, 2, 2147483647);
}

function readDuplicateOrderLimit(value: unknown): DuplicateOrderLimit {
  if (isRecord(value)) {
    if (
      value.enabled === false &&
      !("threshold" in value) &&
      !("windowMs" in value)
    )
      return { enabled: false };
    if (
      value.enabled === true &&
      isDuplicateThreshold(value.threshold) &&
      integerInRange(value.windowMs, 1, 9223372036854)
    ) {
      return {
        enabled: true,
        threshold: value.threshold,
        windowMs: value.windowMs,
      };
    }
  }
  throw invalid(
    "Duplicate order limit",
    "body",
    "must be an explicit limit or disabled",
  );
}

/** Read the guard shared by all accounts. */
export async function fetchDuplicateOrderLimit(
  client: ApiClient,
  signal: AbortSignal,
) {
  return readDuplicateOrderLimit(
    await client.request(client.baseUrl + path, { signal }),
  );
}

/** Replace the guard and validate the effective setting returned by Officer. */
export async function putDuplicateOrderLimit(
  client: ApiClient,
  body: DuplicateOrderLimit,
) {
  return readDuplicateOrderLimit(
    await client.request(client.baseUrl + path, { method: "PUT", body }),
  );
}

/** Use the PUT response until a read started after that write succeeds. */
export function useDuplicateOrderLimit() {
  const client = useApiClient();
  const { load, reload, publish } = usePolling((signal) =>
    fetchDuplicateOrderLimit(client, signal),
  );
  const save = async (replacement: DuplicateOrderLimit) => {
    publish(await putDuplicateOrderLimit(client, replacement));
  };
  return { load, reload, save };
}
