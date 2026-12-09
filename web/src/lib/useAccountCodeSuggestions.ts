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

import { useCan, useOfficerApi } from "@/framework";
import { useCodeSuggestions } from "@/lib/useCodeSuggestions";

/** Account codes starting with the debounced query. `failed` is true after a
 *  lookup error, until the next lookup succeeds. The query is trimmed before
 *  the debounce, so a whitespace-only edit does not restart it. */
export function useAccountCodeSuggestions(
  query: string,
  enabled: boolean,
  activeOnly = false,
): { codes: string[]; failed: boolean } {
  const { fetchAccounts } = useOfficerApi();
  const can = useCan();
  const fetchActive = useCallback(
    async (...args: Parameters<typeof fetchAccounts>) =>
      (await fetchAccounts(...args)).filter((row) => row.status === "active"),
    [fetchAccounts],
  );
  return useCodeSuggestions(
    query.trim(),
    enabled && can("accounts.list.get"),
    activeOnly ? fetchActive : fetchAccounts,
  );
}
