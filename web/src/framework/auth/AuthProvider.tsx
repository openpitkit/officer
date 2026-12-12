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

import { useMemo, type ReactNode } from "react";

import { AuthContext, type AuthContextValue } from "./auth-context";

type AuthProviderProps = { children: ReactNode } & (
  | {
      value: AuthContextValue;
      user?: never;
      hasPermission?: never;
      can?: never;
      visibility?: never;
    }
  | (AuthContextValue & { value?: never })
);

/** Supply a complete auth value or all four auth fields. */
export function AuthProvider({
  children,
  value,
  user,
  hasPermission,
  can,
  visibility,
}: AuthProviderProps) {
  const contextValue = useMemo<AuthContextValue>(() => {
    const candidate =
      value === undefined ? { user, hasPermission, can, visibility } : value;
    const currentUser = candidate?.user;
    const permission = candidate?.hasPermission;
    const routeCheck = candidate?.can;
    const accountVisibility = candidate?.visibility;
    const missingUser = currentUser === undefined;
    const invalidPermission = typeof permission !== "function";
    const invalidCan = typeof routeCheck !== "function";
    const missingVisibility = accountVisibility == null;

    if (missingUser || invalidPermission || missingVisibility || invalidCan) {
      const invalidFields = [
        missingUser ? "user" : null,
        invalidPermission ? "hasPermission" : null,
        missingVisibility ? "visibility" : null,
        invalidCan ? "can" : null,
      ].filter(Boolean);
      throw new Error(
        `AuthProvider requires valid fields: ${invalidFields.join(", ")}`,
      );
    }

    return (
      value ?? {
        user: currentUser,
        hasPermission: permission,
        can: routeCheck,
        visibility: accountVisibility,
      }
    );
  }, [can, hasPermission, user, value, visibility]);

  return (
    <AuthContext.Provider value={contextValue}>{children}</AuthContext.Provider>
  );
}
