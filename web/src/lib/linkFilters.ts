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

import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { SortSpec } from "@/api/types";
import { parseStatusSet } from "./orderStatus";

type LinkIssue = { name: string; repeated: boolean; tab?: string };

/** Invalid values leave the controls editable but block the list until fixed. */
export class LinkFilters {
  readonly issues: LinkIssue[];
  private readonly params: URLSearchParams;
  private readonly tab?: string;

  constructor(params: URLSearchParams, issues: LinkIssue[] = [], tab?: string) {
    this.params = params;
    this.issues = issues;
    this.tab = tab;
  }

  forTab(tab: string) {
    return new LinkFilters(this.params, this.issues, tab);
  }

  private single(name: string): string | null {
    const values = this.params.getAll(name);
    if (values.length === 0) return null;
    if (values.length === 1) return values[0];
    this.issues.push({ name, repeated: true, tab: this.tab });
    return null;
  }

  /** Keep a neutral draft for an invalid link until the operator edits it. */
  one<const Value extends string, const Empty extends string | null>(
    name: string,
    values: readonly Value[],
    empty: Empty,
  ): Value | Empty {
    const raw = this.single(name);
    if (raw === null) return empty;
    const match = values.find((value) => value === raw);
    if (match !== undefined) return match;
    this.issues.push({ name, repeated: false, tab: this.tab });
    return empty;
  }

  /** A mode exclusive to another tab owns both operands on that tab alone. */
  range<Value extends string>(
    field: string,
    modes: readonly Value[],
    otherModes: readonly string[],
    empty: Value,
  ) {
    const name = field + "Mode";
    const raw = this.one(name, [...modes, ...otherModes], empty);
    const mode = modes.find((value) => value === raw);
    if (mode === undefined) return { mode: empty, min: "", max: "" };
    return {
      mode,
      min: this.params.get(field + "Min") ?? "",
      max: this.params.get(field + "Max") ?? "",
    };
  }

  sort(keys: ReadonlySet<string>, initial: SortSpec = {}): SortSpec {
    const sort = this.one("sort", [...keys], null);
    const order = this.one("order", ["asc", "desc"], "asc");
    if (this.issues.some(({ name }) => name === "sort" || name === "order"))
      return {};
    return sort === null ? initial : { sort, order };
  }

  /** The type control displays the original text of an unknown type. */
  adjustmentType(): string {
    const value = this.single("type");
    return value === null || value === "all" ? "" : value;
  }

  statuses() {
    const statuses = parseStatusSet(this.params.getAll("status").join(","));
    if (statuses !== undefined) return statuses;
    this.issues.push({ name: "status", repeated: false, tab: this.tab });
    return [];
  }
}

/** A link seeds the controls once. Only an explicit edit or reset clears an error. */
export function useLinkFilters<const Filters>(
  params: URLSearchParams,
  parse: (link: LinkFilters) => Filters,
) {
  const { t } = useTranslation("common");
  const [initial] = useState(() => {
    const link = new LinkFilters(params);
    const fields = parse(link);
    return { fields, issues: link.issues };
  });
  const [issues, setIssues] = useState(initial.issues);
  function forTab(tab?: string) {
    const applies = (issue: LinkIssue) =>
      tab === undefined || issue.tab === undefined || issue.tab === tab;
    const visible = issues.filter(applies);
    return {
      problem: visible.map(({ name, repeated }) =>
        repeated
          ? t("repeatedLinkFilter", { name })
          : t("unknownLinkFilter", { name }),
      ).join(" "),
      invalid: (name: string) => visible.some((issue) => issue.name === name),
      invalidSort: visible.some(({ name }) => name === "sort" || name === "order"),
      fix: (...names: string[]) =>
        setIssues((current) => current.filter((issue) =>
          !applies(issue) || !names.includes(issue.name))),
    };
  }
  return { ...initial.fields, ...forTab(), forTab, reset: () => setIssues([]) };
}
