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
  ClipboardCheck,
  LockKeyhole,
  NotebookPen,
  ShieldCheck,
} from "lucide-react";
import { useTranslation } from "react-i18next";

import type { SpotFundsLimitMode } from "@/api/types";
import { ChoiceCards } from "@/components/ChoiceCards";
import { useCan } from "@/framework";
import { SPOT_FUNDS_LIMIT_MODES } from "@/framework/registries/vocabulary";
import { articleLink } from "@/lib/siteLinks";

const MODE_ICONS = {
  enforce: ShieldCheck,
  review_with_hold: LockKeyhole,
  review_without_hold: ClipboardCheck,
  track_only: NotebookPen,
};

/** Where the article on the modes explains each one. */
const MODE_SECTIONS = {
  enforce: "check-funds",
  review_with_hold: "review-with-hold",
  review_without_hold: "review-without-hold",
  track_only: "accounting-without-blocking",
} as const;

/** The Spot Funds mode choice shared by the policy dialog and first-run setup;
 *  not rendered while the host denies `limits.spot-funds-limit-mode.put`. */
export function SpotFundsModeCards({
  label,
  value,
  stored,
  onChange,
  disabled = false,
}: {
  /** The accessible name of the group. */
  label: string;
  /** The selected mode, or null while none is chosen yet. */
  value: SpotFundsLimitMode | null;
  /** The mode the choice replaces, or null when none is stored. */
  stored: SpotFundsLimitMode | null;
  onChange: (mode: SpotFundsLimitMode) => void;
  disabled?: boolean;
}) {
  const { t, i18n } = useTranslation("policies");
  const can = useCan();
  if (!can("limits.spot-funds-limit-mode.put")) {
    return null;
  }
  return (
    <div className="flex flex-col gap-y-1.5">
      <ChoiceCards
        label={label}
        options={SPOT_FUNDS_LIMIT_MODES.map((mode) => ({
          value: mode,
          title: t(`spotFundsMode.modes.${mode}.title`),
          description: t(`spotFundsMode.modes.${mode}.description`),
          detailsHref: articleLink(i18n.language, {
            slug: "fund-check-modes",
            section: MODE_SECTIONS[mode],
          }),
          icon: MODE_ICONS[mode],
        }))}
        value={value}
        onChange={onChange}
        disabled={disabled}
      />
      <p role="status" className="text-xs text-muted-lt">
        {value === "enforce" &&
          stored !== null &&
          stored !== "enforce" &&
          t("spotFundsMode.returnToEnforceNote")}
      </p>
    </div>
  );
}
