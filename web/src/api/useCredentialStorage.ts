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

import { useCallback } from "react";

import { fetchCredentialStorage } from "@/api/credentialStorage";
import type { CredentialStorage } from "@/api/types";
import {
  usePolling,
  type LoadState,
  type PollingResult,
} from "@/api/usePolling";
import { useApiClient } from "@/framework";

/**
 * Whether the loaded storage keeps keys of any kind in plain text: the
 * condition both the Service page notice and the sidebar plaque show under.
 */
export function storesPlaintextKeys(
  load: LoadState<CredentialStorage>,
): boolean {
  return (
    load.state === "ready" &&
    (load.data.plaintextTradingKeys || load.data.plaintextMarketDataKeys)
  );
}

/** Poll GET /credential-storage; not requested while `enabled` is false. */
export function useCredentialStorage(
  enabled = true,
): PollingResult<CredentialStorage> {
  const client = useApiClient();
  const fetcher = useCallback(
    (signal: AbortSignal) => fetchCredentialStorage(client, signal),
    [client],
  );
  return usePolling(fetcher, undefined, undefined, enabled);
}
