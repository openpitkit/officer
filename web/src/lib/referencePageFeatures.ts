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

import { createContext, useContext } from "react";

import {
  entryPermitted,
  scopedEntryPermitted,
  useAuth,
  useHasPermission,
  type EntryAccountScope,
  type EntryPermissions,
} from "@/framework/auth/auth-context";
import { getRoutes } from "@/framework/registries/routes";

/** A feature of the built-in reference pages that a host may not offer at all.
 *  Reads and actions are not listed here: each checks the route it calls
 *  through `useCan`. */
export type ReferencePageFeature =
  | "forceDelete"
  | "trading"
  | "csv"
  | "settings"
  | "maintenanceNotices"
  | "resetPnl"
  | "forceExecutionReport"
  | "apiDocs"
  // The browser keeps the add-order dialog's last submit and venue modes.
  | "submitModePreference"
  | "mcpGuide";

/** Permissions and optional desk-wide visibility required by a control. */
export type ReferencePageFeatureRule = EntryPermissions & {
  accountScope?: EntryAccountScope;
};

/** Rules for every reference feature. Use `false` for features the host
 *  omits. */
export type ReferencePageFeatures = Readonly<
  Record<ReferencePageFeature, ReferencePageFeatureRule | false>
>;

/** The standalone panel offers all reference features without extra rules. */
export const openReferencePageFeatures: ReferencePageFeatures = {
  forceDelete: {},
  trading: {},
  csv: {},
  settings: {},
  maintenanceNotices: {},
  resetPnl: {},
  forceExecutionReport: {},
  apiDocs: {},
  submitModePreference: {},
  mcpGuide: {},
};

/** Host declarations for the built-in reference pages. */
export const ReferencePageContext = createContext<ReferencePageFeatures | null>(
  null,
);

/** Evaluate reference controls and linked routes for the current caller. */
export function useReferencePageFeatures() {
  const rules = useContext(ReferencePageContext);
  const hasPermission = useHasPermission();
  const { visibility } = useAuth();
  if (rules === null) {
    throw new Error(
      "useReferencePageFeatures must be used within a ReferencePageContext.Provider",
    );
  }
  const features = Object.fromEntries(
    (Object.keys(openReferencePageFeatures) as ReferencePageFeature[]).map(
      (feature) => {
        const rule = rules[feature];
        return [
          feature,
          rule !== false &&
            scopedEntryPermitted(rule, hasPermission, visibility),
        ];
      },
    ),
  ) as Record<ReferencePageFeature, boolean>;

  return {
    ...features,
    hasPage: (id: string) =>
      getRoutes().some(
        (route) => route.id === id && entryPermitted(route, hasPermission),
      ),
  };
}
