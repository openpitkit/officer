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

import type { LucideIcon } from "lucide-react";
import { useId } from "react";

import { DetailsLink } from "@/components/DetailsLink";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

/** One option of `ChoiceCards`. */
export interface ChoiceCard<Choice extends string> {
  value: Choice;
  title: string;
  /** What choosing it means, under the title. */
  description: string;
  /**
   * The page that explains the option, linked under the description. Opening
   * it selects nothing, and it stays open to a disabled card.
   */
  detailsHref?: string;
  icon: LucideIcon;
  /** A mark under the description, such as "Recommended". */
  badge?: string;
  /**
   * Why the option cannot be chosen now. The card stays in the group,
   * disabled, with this reason under its description.
   */
  unavailable?: string;
}

/**
 * A radio group of cards, for a choice whose options carry consequences the
 * operator compares side by side; `Segmented` stays for short peer options.
 * Each card is a native radio input, so the arrow keys move the selection as
 * in any radio group.
 */
export function ChoiceCards<Choice extends string>({
  label,
  options,
  value,
  onChange,
  disabled = false,
}: {
  /** The accessible name of the group. */
  label: string;
  options: readonly ChoiceCard<Choice>[];
  /** The selected option, or null while nothing is chosen yet. */
  value: Choice | null;
  onChange: (value: Choice) => void;
  disabled?: boolean;
}) {
  const name = useId();
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className="grid gap-3 sm:grid-cols-2"
    >
      {options.map((option) => {
        const checked = option.value === value;
        const titleId = `${name}-${option.value}-title`;
        const descriptionId = `${name}-${option.value}-description`;
        const badgeId = `${name}-${option.value}-badge`;
        const unavailableId = `${name}-${option.value}-unavailable`;
        const Icon = option.icon;
        const off = disabled || option.unavailable !== undefined;
        // Opacity on the whole card would dim its link, which still works.
        const dimsWhole = disabled && option.detailsHref === undefined;
        const dimsText =
          option.unavailable !== undefined || (disabled && !dimsWhole);
        return (
          <label
            key={option.value}
            className={cn(
              "flex flex-col gap-1.5 rounded-card border px-4 py-3 transition-[background-color,border-color] duration-[180ms]",
              "has-[input:focus-visible]:ring-2 has-[input:focus-visible]:ring-ring has-[input:focus-visible]:ring-offset-2 has-[input:focus-visible]:ring-offset-bg",
              checked
                ? "border-accent bg-accent-dim shadow-[inset_0_0_0_1px_var(--accent)]"
                : "border-border bg-surface",
              off
                ? "cursor-not-allowed"
                : "cursor-pointer hover:border-border-hover",
              dimsWhole && "opacity-50",
              !checked && !off && "hover:bg-card-hover-bg",
            )}
          >
            <input
              type="radio"
              name={name}
              value={option.value}
              checked={checked}
              disabled={off}
              onChange={() => onChange(option.value)}
              aria-labelledby={titleId}
              aria-describedby={[
                descriptionId,
                option.badge === undefined ? null : badgeId,
                option.unavailable === undefined ? null : unavailableId,
              ]
                .filter((id) => id !== null)
                .join(" ")}
              className="sr-only"
            />
            <span
              className={cn(
                "flex items-center gap-2.5",
                dimsText && "opacity-50",
              )}
            >
              <span
                aria-hidden="true"
                className={cn(
                  "grid h-[15px] w-[15px] shrink-0 place-items-center rounded-full border-[1.5px]",
                  checked ? "border-accent" : "border-muted",
                )}
              >
                {checked && (
                  <span className="h-[7px] w-[7px] rounded-full bg-accent" />
                )}
              </span>
              <span id={titleId} className="text-sm font-bold text-text">
                {option.title}
              </span>
              <Icon
                aria-hidden="true"
                className={cn(
                  "ml-auto h-[18px] w-[18px] shrink-0",
                  checked ? "text-accent" : "text-muted-lt",
                )}
              />
            </span>
            <span className="flex flex-col gap-1.5 pl-[25px]">
              <span
                id={descriptionId}
                className={cn(
                  "text-xs text-muted-lt",
                  dimsText && "opacity-50",
                )}
              >
                {option.description}
              </span>
              {option.detailsHref !== undefined && (
                <DetailsLink href={option.detailsHref} titleId={titleId} />
              )}
              {option.badge !== undefined && (
                <Badge id={badgeId} variant="ok" className="w-fit">
                  {option.badge}
                </Badge>
              )}
              {option.unavailable !== undefined && (
                <Badge id={unavailableId} variant="warn" className="w-fit">
                  {option.unavailable}
                </Badge>
              )}
            </span>
          </label>
        );
      })}
    </div>
  );
}
