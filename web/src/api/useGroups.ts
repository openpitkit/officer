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

import { useCallback, useMemo } from "react";

import type { Group, GroupListFilters, PagedResult } from "@/api/types";
import { usePolling, type PollingResult } from "@/api/usePolling";
import { useOfficerApi } from "@/framework";

/** Poll GET /groups. */
export function useGroups(filters?: GroupListFilters): PollingResult<Group[]> {
  const api = useOfficerApi();
  const filterKey = useMemo(() => JSON.stringify(filters ?? {}), [filters]);
  const fetcher = useCallback(
    (signal: AbortSignal) => api.fetchGroups(filters, signal),
    [api, filters],
  );
  return usePolling(fetcher, 5000, filterKey);
}

/** Poll GET /groups with server-side total. The synthetic default group is
 *  pinned first by the server on the first page and excluded from `total`. */
export function useGroupsPage(
  filters?: GroupListFilters,
  enabled = true,
): PollingResult<PagedResult<Group>> {
  const api = useOfficerApi();
  const filterKey = useMemo(() => JSON.stringify(filters ?? {}), [filters]);
  const fetcher = useCallback(
    (signal: AbortSignal) => api.fetchGroupsPage(filters, signal),
    [api, filters],
  );
  return usePolling(fetcher, 5000, filterKey, enabled);
}
