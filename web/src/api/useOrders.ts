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

import type { Order, OrderListFilters, PagedResult } from "@/api/types";
import { usePolling, type PollingResult } from "@/api/usePolling";
import { useCan, useOfficerApi } from "@/framework";

/** Poll GET /orders, optionally filtered by account and/or source. */
export function useOrders(
  account?: string,
  source?: string,
  limit?: number,
): PollingResult<Order[]> {
  const api = useOfficerApi();
  const fetcher = useCallback(
    (signal: AbortSignal) =>
      api.fetchOrders({ account, source, limit }, signal),
    [api, account, source, limit],
  );
  return usePolling(fetcher, 5000, JSON.stringify({ account, source, limit }));
}

/** Poll GET /orders with server-side total; not requested while the host
 *  denies `orders.list.get`. */
export function useOrdersPage(
  filters?: OrderListFilters,
): PollingResult<PagedResult<Order>> {
  const api = useOfficerApi();
  const can = useCan();
  const filterKey = useMemo(() => JSON.stringify(filters ?? {}), [filters]);
  const fetcher = useCallback(
    (signal: AbortSignal) => api.fetchOrdersPage(filters, signal),
    [api, filters],
  );
  return usePolling(fetcher, 5000, filterKey, can("orders.list.get"));
}
