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

import { ShieldCheck, TerminalSquare } from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import { DetailsLink } from "@/components/DetailsLink";
import { ProductLinks } from "@/components/ProductLinks";
import { Section } from "@/components/welcome/Section";
import { articleLink } from "@/lib/siteLinks";

const USE_CASES = [
  { key: "dropCopy", article: "drop-copy" },
  { key: "preTrade", article: "pre-trade-checks" },
  { key: "surfaces", article: "rest-and-mcp" },
  { key: "operations", article: "operator-journal" },
] as const;

/**
 * What Officer is, with links to its website, guides and the OpenPit engine,
 * then the ways it can be used, each with the article that explains it.
 */
export function WelcomeIntro() {
  const { t, i18n } = useTranslation();
  const id = useId();

  return (
    <>
      <Section icon={ShieldCheck} label={t("welcome.sections.product")}>
        <p>{t("welcome.product.copy")}</p>
        <ProductLinks className="mt-3" />
      </Section>

      <Section icon={TerminalSquare} label={t("welcome.sections.uses")}>
        <div className="grid gap-2 sm:grid-cols-2">
          {USE_CASES.map(({ key, article }) => (
            <div
              key={key}
              className="flex flex-col gap-1 rounded-card border border-border bg-surface-2 p-3"
            >
              <div
                id={`${id}-${key}-title`}
                className="text-xs font-bold text-text"
              >
                {t(`welcome.useCases.${key}.title`)}
              </div>
              <p className="text-xs">{t(`welcome.useCases.${key}.copy`)}</p>
              <DetailsLink
                href={articleLink(i18n.language, { slug: article })}
                titleId={`${id}-${key}-title`}
              />
            </div>
          ))}
        </div>
      </Section>
    </>
  );
}
