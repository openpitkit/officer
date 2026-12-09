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

import type { RouteId } from "@/framework";

/** Whether the host lets the venue access dialog grant access to a subject
 *  of this kind. An account's grant waits for its group (see
 *  `VenueAccessDialogProps.group`), which the host reads with `accounts.get`:
 *  without that read the grant could never be offered, so it needs both
 *  routes. A group needs only the grant. */
export function canGrantVenueAccess(
  subjectKind: "account" | "group",
  can: (routeId: RouteId) => boolean,
): boolean {
  return (
    can("trading.access.put") &&
    (subjectKind === "group" || can("accounts.get"))
  );
}

/** Whether the host lets the dialog revoke a subject's own grant. */
export function canRevokeVenueAccess(
  can: (routeId: RouteId) => boolean,
): boolean {
  return can("trading.access.delete");
}

/** Whether the dialog would offer at least one action: the one rule every
 *  place that opens it is shown by. */
export function canOfferVenueAccess(
  subjectKind: "account" | "group",
  can: (routeId: RouteId) => boolean,
): boolean {
  return canGrantVenueAccess(subjectKind, can) || canRevokeVenueAccess(can);
}
