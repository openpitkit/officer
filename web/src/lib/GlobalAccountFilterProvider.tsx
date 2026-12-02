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

import { useMemo, useState, type ReactNode } from "react";

import { GlobalAccountFilterContext } from "./globalAccountFilter";

/** Keep an account filter within the lifetime of the host's current workspace. */
export function GlobalAccountFilterProvider({
  children,
  requireListedAccount = false,
}: {
  children: ReactNode;
  requireListedAccount?: boolean;
}) {
  const [account, setAccount] = useState("");
  const value = useMemo(
    () => ({ account, setAccount, requireListedAccount }),
    [account, requireListedAccount],
  );
  return (
    <GlobalAccountFilterContext.Provider value={value}>
      {children}
    </GlobalAccountFilterContext.Provider>
  );
}
