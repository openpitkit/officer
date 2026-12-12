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

import type { AuthContextValue, Permission, RouteId } from "./auth-context";

/**
 * The built-in default: no real user, every permission granted.
 * Stateless - it never reads browserStorage and never calls the API.
 * A host application replaces this by supplying its own AuthContextValue to
 * AuthProvider.
 */
export const allowAllAuth: AuthContextValue = {
  user: null,
  hasPermission: (() => true) satisfies (permission: Permission) => boolean,
  can: (() => true) satisfies (routeId: RouteId) => boolean,
  visibility: { all: true, accounts: [], accountGroups: [] },
};
