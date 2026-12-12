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

import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  parseDuration,
  type DurationParts,
  type DurationUnit,
} from "@/framework/api/windowDuration";
import { NumberStepper } from "@/components/ui/number-stepper";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { isUnpaddedDecimalString, numberTextRefusal } from "@/lib/numberStep";

const DURATION_UNITS: DurationUnit[] = ["ms", "s", "m", "h"];

/** Assemble a Go-duration string from {amount, unit}. An amount that is not a
 *  number yields an empty string: joined with the unit, "1m" and "s" would read
 *  as a millisecond. */
function assembleDuration(parts: DurationParts): string {
  return isUnpaddedDecimalString(parts.amount)
    ? `${parts.amount}${parts.unit}`
    : "";
}

/** Edit a single-unit duration using the calling policy's validation. */
export function DurationPicker({
  id,
  value,
  onChange,
  validate,
  disabled,
}: {
  id: string;
  validate: (value: string) => string | null;
  disabled: boolean;
  value: string; // Go-duration string (may be empty)
  onChange: (goStr: string) => void;
}) {
  const { t } = useTranslation("policies");
  const { t: tc } = useTranslation();
  const [parts, setParts] = useState<DurationParts>(
    () => parseDuration(value) ?? { amount: "", unit: "s" },
  );
  useEffect(() => {
    // A local clear already matches the empty value and still has a unit.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setParts((current) => {
      if (assembleDuration(current) === value) return current;
      if (!value) return { amount: "", unit: "s" };
      return parseDuration(value) ?? current;
    });
  }, [value]);

  const update = (next: DurationParts) => {
    setParts(next);
    onChange(assembleDuration(next));
  };

  // The amount field shows its own refusal of a text it cannot read.
  const amountAccepted =
    parts.amount !== "" &&
    numberTextRefusal(parts.amount, { integerOnly: false, signed: false }) ===
      null;
  const durationError = amountAccepted
    ? validate(assembleDuration(parts))
    : null;
  const errorId = `${id}-error`;

  return (
    <div className="flex flex-col gap-y-1.5">
      <div className="flex gap-2">
        <NumberStepper
          id={id}
          disabled={disabled}
          min="1"
          value={parts.amount}
          spellCheck={false}
          className="w-28"
          inputClassName="aria-invalid:border-danger"
          aria-invalid={durationError ? true : undefined}
          aria-describedby={durationError ? errorId : undefined}
          placeholder={t("duration.amountPlaceholder")}
          onChange={(amount) => update({ ...parts, amount })}
          onClear={() => update({ ...parts, amount: "" })}
          clearLabel={tc("filters.clearField")}
        />
        <Select
          disabled={disabled}
          value={parts.unit}
          onValueChange={(v) => update({ ...parts, unit: v as DurationUnit })}
        >
          <SelectTrigger className="flex-1">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {DURATION_UNITS.map((v) => (
              <SelectItem key={v} value={v}>
                {t(`duration.unit.${v}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      {durationError && (
        <p id={errorId} className="text-[0.6875rem] text-[var(--danger)]">
          {t(durationError)}
        </p>
      )}
    </div>
  );
}
