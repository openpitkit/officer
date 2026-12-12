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

// Auth types, context, and hooks are kept apart from the provider component so
// the provider file exports only a component (Fast Refresh).

import { createContext, useContext } from "react";

/** A permission identifier. This package declares none. */
export type Permission = string;

/**
 * An Officer HTTP route id as the server registers it, for example
 * `orders.cancel.post`. This package declares none.
 */
export type RouteId = string;

/** Rights required to display an entry. Both conditions apply when supplied. */
export interface EntryPermissions {
  permission?: Permission;
  anyPermission?: readonly Permission[];
}

/** Check an entry against the host's effective permission predicate. */
export function entryPermitted(
  entry: EntryPermissions,
  hasPermission: (right: Permission) => boolean,
): boolean {
  return (
    (entry.permission === undefined || hasPermission(entry.permission)) &&
    (entry.anyPermission === undefined ||
      entry.anyPermission.some(hasPermission))
  );
}

/**
 * Effective account visibility supplied by the host. The framework gates on
 * `all` and forwards the lists unchanged to widgets. When `all` is false,
 * account selectors accept only server-listed values for the global pin.
 */
export interface AccountVisibility {
  readonly all: boolean;
  readonly accounts: readonly string[];
  readonly accountGroups: readonly string[];
}

/** Account visibility required by an entry. */
export type EntryAccountScope = "visible" | "all";

/** Check an entry's permissions and its requirement for desk-wide data. */
export function scopedEntryPermitted(
  entry: EntryPermissions & { accountScope?: EntryAccountScope },
  hasPermission: (right: Permission) => boolean,
  visibility: AccountVisibility,
): boolean {
  return (
    entryPermitted(entry, hasPermission) &&
    (entry.accountScope !== "all" || visibility.all)
  );
}

/**
 * The current user. Deliberately thin: the built-in default has no real users.
 */
export interface User {
  id?: string;
  name?: string;
  permissions?: readonly Permission[];
}

/**
 * Keep `user`, `hasPermission` and `can` stable while the caller and rights
 * stay the same. A new object or function identity starts a fresh account filter
 * scope and remounts its children.
 */
export interface AuthContextValue {
  /** Effective account visibility for the current session. */
  visibility: AccountVisibility;
  /** The current user, or null when anonymous. */
  user: User | null;
  /** Whether the current user may perform the given permission. */
  hasPermission: (permission: Permission) => boolean;
  /**
   * Whether the current caller may call the given Officer route. An element
   * that calls a denied route is not rendered, and a page does not send a
   * request to a denied route.
   */
  can: (routeId: RouteId) => boolean;
}

export const AuthContext = createContext<AuthContextValue | null>(null);

/** Access the current auth strategy. */
export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthProvider");
  }
  return ctx;
}

/** Access the current user, or null for the built-in default. */
export function useUser(): User | null {
  return useAuth().user;
}

/** Access the current permission predicate. */
export function useHasPermission(): (permission: Permission) => boolean {
  return useAuth().hasPermission;
}

/** Access the current route predicate. */
export function useCan(): (routeId: RouteId) => boolean {
  return useAuth().can;
}
