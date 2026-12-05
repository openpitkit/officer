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

import { Star } from "lucide-react";
import { useTranslation } from "react-i18next";

import { ExternalLinkCard } from "@/components/ExternalLinkCard";
import { siteLink } from "@/lib/siteLinks";
import { cn } from "@/lib/utils";

const PRODUCT_LINKS = [
  { key: "website", href: siteLink("officer") },
  { key: "blog", href: "https://pitofficer.com/blog/?officer" },
  { key: "questions", href: siteLink("officer", "/questions/") },
  { key: "videoGuides", href: siteLink("officer", "/video-guides/") },
  {
    key: "issues",
    href: "https://github.com/openpitkit/officer/issues?officer",
  },
  {
    key: "discussions",
    href: "https://github.com/openpitkit/officer/discussions?officer",
  },
  { key: "openpit", href: siteLink("openpit") },
] as const;

/** Opens the Pit Officer repository where the user can star it. */
export function StarOfficerLink({ className }: { className?: string }) {
  const { t } = useTranslation();
  return (
    <ExternalLinkCard
      href="https://github.com/openpitkit/officer"
      label={t("actions.starOnGitHub")}
      icon={
        <Star
          aria-hidden="true"
          className="mr-2 inline-block h-3.5 w-3.5 align-text-bottom"
        />
      }
      className={className}
    />
  );
}

/**
 * Officer's sites, guides, community, and the OpenPit engine as link cards.
 */
export function ProductLinks({
  className,
  variant = "welcome",
}: {
  className?: string;
  variant?: "about" | "welcome";
}) {
  const { t } = useTranslation();
  const isAbout = variant === "about";
  const links = PRODUCT_LINKS.filter((link) => isAbout || link.key !== "blog");
  return (
    <div className={cn("grid gap-2 sm:grid-cols-2", className)}>
      {links.map((link) => (
        <ExternalLinkCard
          key={link.href}
          href={link.href}
          label={t(`about.links.${link.key}`)}
          className={
            isAbout && link.key === "website" ? "col-span-full" : undefined
          }
        />
      ))}
      {isAbout && <StarOfficerLink className="col-span-full" />}
    </div>
  );
}
