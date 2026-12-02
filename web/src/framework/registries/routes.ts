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

import type { ComponentType, ReactElement } from "react";

import type { EntryPermissions } from "../auth/auth-context";
import { createOrderedRegistry } from "./store";

/**
 * Routes are structural extension points: register adds, re-registering the
 * same id replaces, and unregister removes. Visibility predicates belong to
 * render consumers; route removal is the structural hide/remove API.
 */
export interface RouteEntry extends EntryPermissions {
  id: string;
  path: string;
  order: number;
  Component?: ComponentType;
  element?: ReactElement;
  end?: boolean;
  redirectTo?: string;
}

const routes = createOrderedRegistry<RouteEntry>();

export function registerRoute(entry: RouteEntry): void {
  routes.register(entry);
}

export function unregisterRoute(id: string): void {
  routes.unregister(id);
}

export function getRoutes(): readonly RouteEntry[] {
  return routes.get();
}

export function resetRoutes(): void {
  routes.reset();
}
