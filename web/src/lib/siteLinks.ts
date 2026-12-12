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

import { DEFAULT_LOCALE } from "@/i18n/locales";

const SITES = {
  officer: "https://officer.openpit.dev",
  openpit: "https://openpit.dev",
  wiki: "https://wiki.openpit.dev",
} as const;

/**
 * Builds a site URL whose officer marker identifies visits from the panel.
 * Paths start with "/"; fragments are nonempty; neither contains "#".
 */
export function siteLink(
  site: keyof typeof SITES,
  path?: string,
  fragment?: string,
): string {
  if (path !== undefined && (!path.startsWith("/") || path.includes("#"))) {
    throw new TypeError('Site link path must start with "/" and contain no "#"');
  }
  if (fragment !== undefined && (fragment === "" || fragment.includes("#"))) {
    throw new TypeError('Site link fragment must be nonempty and contain no "#"');
  }
  const suffix = path === undefined ? "" : path;
  const marker = suffix.includes("?") ? "&officer" : "?officer";
  const hash = fragment === undefined ? "" : `#${fragment}`;
  return `${SITES[site]}${suffix}${marker}${hash}`;
}

/**
 * The "How it works" articles the panel links to, each with the sections it
 * links to: the anchors of the article's page.
 */
interface ArticleSections {
  balances: "own-record";
  "drop-copy": "report-a-trade" | "start-and-correct";
  "fund-check-modes":
    | "accounting-without-blocking"
    | "check-funds"
    | "review-with-hold"
    | "review-without-hold";
  "loss-limit": "missing-price" | "three-kinds";
  "operator-journal": never;
  "order-review": "ask-or-reject";
  "order-size-and-rate": "extra-zero" | "too-many";
  "positions-and-short-sales": "buy-back" | "set-the-limit";
  "pre-trade-checks": "three-answers" | "who-sends";
  prices: "what-for" | "where-from";
  "rest-and-mcp": "ai-agent";
}

/** An article of the site, or one of its sections. */
export type Article = {
  [Slug in keyof ArticleSections]: {
    slug: Slug;
    section?: ArticleSections[Slug];
  };
}[keyof ArticleSections];

/**
 * Builds the address of a "How it works" article of the Officer site in
 * `language`, a panel locale code: the site spells them the same way and
 * serves the default locale without a prefix.
 */
export function articleLink(
  language: string,
  { slug, section }: Article,
): string {
  const prefix = language === DEFAULT_LOCALE ? "" : `/${language}`;
  return siteLink("officer", `${prefix}/how-it-works/${slug}/`, section);
}
