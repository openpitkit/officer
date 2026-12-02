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

import type { ComponentType } from "react";
import {
  scopedEntryPermitted,
  useAuth,
  useHasPermission,
  type AccountVisibility,
  type EntryAccountScope,
  type EntryPermissions,
} from "../auth/auth-context";

import { createOrderedRegistry } from "./store";

/**
 * Dashboard widgets are ordered extension points. Register adds or replaces by
 * id, and unregister structurally removes an entry from future snapshots.
 */
export interface WidgetEntry<Props = object> extends EntryPermissions {
  id: string;
  order: number;
  /** A widget consuming desk-wide totals requires unrestricted visibility. */
  accountScope?: EntryAccountScope;
  Component: ComponentType<Props & { visibility: AccountVisibility }>;
}

const widgets = createOrderedRegistry<WidgetEntry<object>>();

export function registerWidget<Props>(entry: WidgetEntry<Props>): void {
  widgets.register(entry as WidgetEntry<object>);
}

export function unregisterWidget(id: string): void {
  widgets.unregister(id);
}

export function getWidgets(): readonly WidgetEntry<object>[] {
  return widgets.get();
}

/** Select the registered widgets the current caller may see. */
export function usePermittedWidgets(ids?: readonly string[]) {
  const hasPermission = useHasPermission();
  const { visibility } = useAuth();
  return getWidgets().filter(
    (entry) =>
      (ids === undefined || ids.includes(entry.id)) &&
      scopedEntryPermitted(entry, hasPermission, visibility),
  );
}

export function resetWidgets(): void {
  widgets.reset();
}
