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

import type { ShieldCheck } from "lucide-react";
import { useId, type ReactNode } from "react";

import { DetailsLink } from "@/components/DetailsLink";

/**
 * One section of the welcome, set off by a rule above it: an icon and a
 * heading with the link to the page that explains it, then its content.
 */
export function Section({
  children,
  detailsHref,
  icon: Icon,
  label,
}: {
  children: ReactNode;
  /** The page that explains the section. */
  detailsHref?: string;
  icon: typeof ShieldCheck;
  label: string;
}) {
  const titleId = useId();
  return (
    <section className="border-t border-border pt-4">
      <div className="mb-2 flex items-center gap-2">
        <Icon className="h-4 w-4 text-accent" />
        <h3 id={titleId} className="mr-auto text-sm font-bold text-text">
          {label}
        </h3>
        {detailsHref !== undefined && (
          <DetailsLink href={detailsHref} titleId={titleId} />
        )}
      </div>
      {children}
    </section>
  );
}
