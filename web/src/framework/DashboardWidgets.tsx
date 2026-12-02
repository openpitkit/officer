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

import { getWidgets } from "./registries/widgets";
import {
  entryPermitted,
  useAuth,
  type AccountVisibility,
} from "./auth/auth-context";

const unrestricted: AccountVisibility = {
  all: true,
  accounts: [],
  accountGroups: [],
};

export function DashboardWidgets<Props extends object = object>({
  ids,
  props,
}: {
  ids?: readonly string[];
  props?: Props;
}) {
  const idSet = ids ? new Set(ids) : null;
  const { hasPermission, visibility = unrestricted } = useAuth();
  return (
    <>
      {getWidgets()
        .filter((entry) => idSet === null || idSet.has(entry.id))
        .filter(
          (entry) =>
            entryPermitted(entry, hasPermission) &&
            (entry.accountScope !== "all" || visibility.all),
        )
        .map((entry) => {
          const Component = entry.Component;
          return (
            <Component
              key={entry.id}
              {...(props ?? {})}
              visibility={visibility}
            />
          );
        })}
    </>
  );
}
