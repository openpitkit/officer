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

import {
  AccountModePanel,
  LocaleProvider,
  ShellErrorBoundary,
  setAccountScope,
  unregisterLocaleResources,
  useAccountMode,
  type AccountModeState,
} from "@openpit/officer-web";
import type { ComponentProps } from "react";

void LocaleProvider;
void ShellErrorBoundary;
unregisterLocaleResources("en", "host");
setAccountScope({ accounts: true, account: "", accountPnlReset: false });
// @ts-expect-error The argument must keep its required fields across the package boundary.
setAccountScope({ accounts: true, account: "" });

function onSaved(state: AccountModeState) {
  void state.features;
}
function useAccountModeProps(): ComponentProps<typeof AccountModePanel> {
  return { poll: useAccountMode(), restart: () => Promise.resolve(), onSaved };
}
void useAccountModeProps;
