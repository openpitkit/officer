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

/** Reference catalogs, operations and destinations available to this host's caller. */
export interface ReferencePageFeatures {
  accounts: boolean;
  groups: boolean;
  assets: boolean;
  classes: boolean;
  manage: boolean;
  forceDelete: boolean;
  trading: boolean;
  csv: boolean;
  settings: boolean;
  maintenanceNotices: boolean;
  resetPnl: boolean;
  audit: boolean;
  hasPage: (id: string) => boolean;
}

export const ReferencePageContext = createContext<ReferencePageFeatures>({
  accounts: true,
  groups: true,
  assets: true,
  classes: true,
  manage: true,
  forceDelete: true,
  trading: true,
  csv: true,
  settings: true,
  maintenanceNotices: true,
  resetPnl: true,
  audit: true,
  hasPage: () => true,
});

export function useReferencePageFeatures(): ReferencePageFeatures {
  return useContext(ReferencePageContext);
}
